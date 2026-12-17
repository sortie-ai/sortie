package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/pricing"
	"github.com/sortie-ai/sortie/internal/prompt"
)

const debounceInterval = 50 * time.Millisecond

// ValidateFunc is a caller-supplied validation function invoked after
// [config.NewServiceConfig] succeeds and before config promotion.
//
// If it returns a non-nil error the new config is rejected and the
// last-known-good config is retained. Implementations must be safe for
// concurrent use and must treat the supplied [config.ServiceConfig] as
// read-only.
type ValidateFunc func(config.ServiceConfig) error

// ManagerOption configures optional behavior on [NewManager].
type ManagerOption func(*Manager)

// WithValidateFunc sets a validation callback that gates config
// promotion. See [ValidateFunc] for the contract.
func WithValidateFunc(fn ValidateFunc) ManagerOption {
	return func(m *Manager) { m.validateFunc = fn }
}

// AdvisoryFunc computes advisories from a loaded configuration beyond
// those [config.NewServiceConfig] and the manager's own load-time
// checks record. See [WithAdvisoryFunc].
type AdvisoryFunc func(config.ServiceConfig) []config.Advisory

// WithAdvisoryFunc sets the function the manager calls once per load,
// on the configuration after its dispatch configuration is set, to
// record further advisories. A nil fn, the default, adds nothing.
func WithAdvisoryFunc(fn AdvisoryFunc) ManagerOption {
	return func(m *Manager) { m.advisoryFunc = fn }
}

// WithAgentKindProbe sets the agent-kind registry probe used by
// dispatch-rule validation at workflow load time. The probe receives
// an agent kind string and returns true when the kind is currently
// registered. Callers wire the closure to the registry pointer; the
// workflow package never imports the registry package itself.
//
// When the probe is nil (the default), the dispatch builder treats
// every agent kind as registered. The orchestrator's startup
// preflight still rejects unknown kinds as a defense-in-depth gate.
func WithAgentKindProbe(probe func(kind string) bool) ManagerOption {
	return func(m *Manager) { m.agentKindProbe = probe }
}

// WithRetiredAgents sets the lookup the manager passes to every
// configuration load, so a workflow naming a retired agent kind loads
// converted onto its replacement kind. Callers wire the closure to the
// retirement registry; the workflow package never imports the registry
// package itself. A nil lookup, the default, converts nothing.
func WithRetiredAgents(lookup config.RetiredAgentLookup) ManagerOption {
	return func(m *Manager) { m.retiredAgents = lookup }
}

// WithLiteralSettings sets the lookup the manager passes to every configuration
// load. Callers wire it to the agent registry; this package never imports the
// registry. A nil lookup, the default, resolves every key.
func WithLiteralSettings(lookup config.LiteralSettingsLookup) ManagerOption {
	return func(m *Manager) { m.literalSettings = lookup }
}

// LoadStatus is the outcome of the workflow file's recent loads.
type LoadStatus struct {
	// LastLoadAt is when the latest load ended, whether it succeeded or failed.
	LastLoadAt time.Time
	// LastSuccessAt is when a load last succeeded and promoted its configuration.
	LastSuccessAt time.Time
	// ConsecutiveFailures counts the loads that failed since LastSuccessAt.
	ConsecutiveFailures int
	// FailingSince is when the first of those loads ended; zero while ConsecutiveFailures is 0.
	FailingSince time.Time
	// LastError is the latest load's error, nil when it succeeded.
	LastError error
}

// Manager watches a workflow file for changes and maintains the current
// effective configuration. The latest config and prompt template are
// available via [Manager.Config] and [Manager.PromptTemplate]. Safe for
// concurrent use.
type Manager struct {
	path            string
	logger          *slog.Logger
	validateFunc    ValidateFunc
	agentKindProbe  func(kind string) bool
	retiredAgents   config.RetiredAgentLookup
	literalSettings config.LiteralSettingsLookup
	advisoryFunc    AdvisoryFunc

	// promoteMu serializes every writer of currentRates, from the read of
	// the rates in force through the swap, so a landed table never replaces
	// the rates of a newer configuration and a reload never drops a landed
	// table. Lock order: promoteMu, then mu, then the downloader's own lock.
	promoteMu  sync.Mutex
	downloader *pricing.Downloader // guarded by promoteMu

	mu                   sync.RWMutex
	currentConfig        config.ServiceConfig
	currentPrompt        *prompt.Template
	currentTemplateIndex map[string]*prompt.Template
	currentRates         *pricing.Rates
	lastLoadErr          error
	loadStatus           LoadStatus
	loadNotifier         func()
	loadGeneration       uint64
	promotedDigest       [sha256.Size]byte

	watcher *fsnotify.Watcher
	done    chan struct{}
	stopped sync.Once
	wg      sync.WaitGroup
	started atomic.Bool
}

// NewManager creates a [Manager] for the workflow file at path. It
// performs a synchronous initial load; if the file cannot be loaded or
// the config is invalid, NewManager returns an error so the caller can
// fail startup. The logger is used for reload diagnostics. Options are
// applied after construction; see [WithValidateFunc].
func NewManager(path string, logger *slog.Logger, opts ...ManagerOption) (*Manager, error) {
	if logger == nil {
		logger = slog.Default()
	}

	m := &Manager{
		path:   path,
		logger: logger,
		done:   make(chan struct{}),
	}
	for _, o := range opts {
		o(m)
	}

	digest := m.contentDigest()
	cfg, tmpl, index, rates, err := m.loadPipeline()
	if err != nil {
		return nil, err
	}

	if m.validateFunc != nil {
		if err := m.validateFunc(cfg); err != nil {
			return nil, err
		}
	}

	m.currentConfig = cfg
	m.currentPrompt = tmpl
	m.currentTemplateIndex = index
	m.currentRates = rates
	m.mu.Lock()
	m.recordLoadLocked(nil)
	m.countPromotionLocked(digest)
	m.mu.Unlock()
	return m, nil
}

// Config returns the current effective [config.ServiceConfig]. If the
// most recent reload failed, this returns the last successfully loaded
// config. Safe for concurrent use.
func (m *Manager) Config() config.ServiceConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.currentConfig
}

// Rates returns the [pricing.Rates] promoted with the current
// configuration. If the most recent reload failed, this returns the rates
// of the last successful load; it is never nil after [NewManager]
// succeeds. Safe for concurrent use.
func (m *Manager) Rates() *pricing.Rates {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.currentRates
}

// PromptTemplate returns the current compiled prompt template. If the
// most recent reload failed, this returns the last successfully parsed
// template. Safe for concurrent use.
func (m *Manager) PromptTemplate() *prompt.Template {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.currentPrompt
}

// PromptTemplateByID returns the parsed prompt template registered
// under id. The empty-string key returns the WORKFLOW.md body
// template. Returns nil when the id is unknown. Safe for concurrent
// use.
func (m *Manager) PromptTemplateByID(id string) *prompt.Template {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.currentTemplateIndex == nil {
		if id == "" {
			return m.currentPrompt
		}
		return nil
	}
	if tmpl, ok := m.currentTemplateIndex[id]; ok {
		return tmpl
	}
	return nil
}

// FilePath returns the base filename of the workflow file (e.g.
// "WORKFLOW.md"). The full directory path is stripped to avoid
// exposing sensitive directory structure.
func (m *Manager) FilePath() string {
	return filepath.Base(m.path)
}

// WorkflowAbsPath returns the absolute path to the workflow file.
// The returned value is immutable after construction.
func (m *Manager) WorkflowAbsPath() string {
	return m.path
}

// LastLoadError returns the error from the most recent reload attempt,
// or nil if the last reload succeeded. Safe for concurrent use.
func (m *Manager) LastLoadError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.lastLoadErr
}

// LoadStatus returns the outcome of the recent loads. Safe for
// concurrent use.
func (m *Manager) LoadStatus() LoadStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.loadStatus
}

// LoadGeneration returns how many times the manager has promoted workflow
// file content that differed from the content in force, the initial load
// included. A failed or rejected load, or one that reads unchanged content,
// leaves it unchanged. Safe for concurrent use.
func (m *Manager) LoadGeneration() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.loadGeneration
}

// contentDigest returns the digest of the workflow file as it is now. An
// unreadable file yields the digest of nothing, and its load fails anyway.
func (m *Manager) contentDigest() [sha256.Size]byte {
	raw, _ := os.ReadFile(m.path) //nolint:gosec // G304: path is the user-configured workflow file location
	return sha256.Sum256(raw)
}

// countPromotionLocked advances the load generation when digest differs from
// the one last promoted. The caller MUST hold m.mu for writing.
func (m *Manager) countPromotionLocked(digest [sha256.Size]byte) {
	if m.loadGeneration > 0 && digest == m.promotedDigest {
		return
	}
	m.promotedDigest = digest
	m.loadGeneration++
}

// recordLoadLocked records one load outcome next to lastLoadErr. The
// caller MUST hold m.mu for writing.
func (m *Manager) recordLoadLocked(err error) {
	now := time.Now()
	m.loadStatus.LastLoadAt = now
	m.loadStatus.LastError = err
	if err == nil {
		m.loadStatus.LastSuccessAt = now
		m.loadStatus.ConsecutiveFailures = 0
		m.loadStatus.FailingSince = time.Time{}
		return
	}
	if m.loadStatus.ConsecutiveFailures == 0 {
		m.loadStatus.FailingSince = now
	}
	m.loadStatus.ConsecutiveFailures++
}

func (m *Manager) currentLogger() *slog.Logger {
	m.mu.RLock()
	l := m.logger
	m.mu.RUnlock()
	return l
}

// SetLogger replaces the logger used for reload diagnostics and watcher
// errors. Safe for concurrent use; the file-watcher goroutine may be
// running. A nil argument is treated as [slog.Default]. After return,
// all subsequent log calls from the watcher use the new logger.
func (m *Manager) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	m.mu.Lock()
	m.logger = logger
	m.mu.Unlock()
}

// SetLoadNotifier registers a function the watcher calls after each load it
// records, whether the load succeeded or failed. The function runs after the
// manager lock is released, so [Manager.Config] and [Manager.LoadStatus]
// already return that load's outcome. [Manager.Reload] does not call it, and
// loads recorded before registration notify nothing. A nil argument clears
// the notifier. Safe for concurrent use; the file-watcher goroutine may be
// running.
func (m *Manager) SetLoadNotifier(notify func()) {
	m.mu.Lock()
	m.loadNotifier = notify
	m.mu.Unlock()
}

func (m *Manager) notifyLoad() {
	m.mu.RLock()
	notify := m.loadNotifier
	m.mu.RUnlock()
	if notify != nil {
		notify()
	}
}

// Reload synchronously re-reads the workflow file, parses config and
// prompt, and swaps the effective values. On error the previous config
// is retained and the error is returned. This supports the orchestrator's
// defensive re-validation before dispatch. Safe for concurrent use.
func (m *Manager) Reload() error {
	_, err := m.load()
	return err
}

// load runs one reload under the promotion mutex and records its outcome.
// rejected reports that the validation callback, not the load, returned err.
// The mutex is released before the caller logs or notifies.
func (m *Manager) load() (rejected bool, err error) {
	m.promoteMu.Lock()
	defer m.promoteMu.Unlock()

	digest := m.contentDigest()
	cfg, tmpl, index, rates, err := m.loadPipeline()
	if err != nil {
		m.recordFailure(err)
		return false, err
	}

	if m.validateFunc != nil {
		if err := m.validateFunc(cfg); err != nil {
			m.recordFailure(err)
			return true, err
		}
	}

	m.mu.Lock()
	m.currentConfig = cfg
	m.currentPrompt = tmpl
	m.currentTemplateIndex = index
	m.currentRates = rates
	m.lastLoadErr = nil
	m.recordLoadLocked(nil)
	m.countPromotionLocked(digest)
	m.mu.Unlock()

	if m.downloader != nil {
		m.downloader.Want(rates.Downloads())
	}
	return false, nil
}

func (m *Manager) recordFailure(err error) {
	m.mu.Lock()
	m.lastLoadErr = err
	m.recordLoadLocked(err)
	m.mu.Unlock()
}

// SetDownloader attaches the downloader whose tables the rates take from now
// on, puts its kept tables in force for the current configuration, and tells
// it which downloads to keep fresh. It MUST be called at most once, before
// the downloader's Run starts, and never blocks on the network.
func (m *Manager) SetDownloader(d *pricing.Downloader) {
	m.promoteMu.Lock()
	defer m.promoteMu.Unlock()
	m.downloader = d
	d.Want(m.promoteDownloaded().Downloads())
}

// RefreshRates puts the tables the downloader holds in force for the current
// configuration. It does nothing before [Manager.SetDownloader]. It never
// re-reads the workflow file or a replace_file table and never changes the
// configuration, the prompt, the load status, or the load notifier. Safe for
// concurrent use.
func (m *Manager) RefreshRates() {
	m.promoteMu.Lock()
	defer m.promoteMu.Unlock()
	if m.downloader == nil {
		return
	}
	m.promoteDownloaded()
}

// promoteDownloaded swaps in the current rates with the downloader's tables
// and returns them. The caller MUST hold promoteMu and have set the
// downloader. The tables are looked up outside mu because a first lookup
// reads a file.
func (m *Manager) promoteDownloaded() *pricing.Rates {
	m.mu.RLock()
	rates := m.currentRates
	m.mu.RUnlock()

	rates = rates.WithDownloaded(m.downloader.Table)

	m.mu.Lock()
	m.currentRates = rates
	m.mu.Unlock()
	return rates
}

// Start begins watching the workflow file for changes. It spawns a
// background goroutine that listens for filesystem events and reloads
// the config on change. The goroutine exits when ctx is cancelled or
// [Manager.Stop] is called. Start must be called at most once.
//
// The watcher monitors the parent directory rather than the file itself
// so that atomic-rename saves (vim, sed -i) are detected via Create
// events. This does not detect Kubernetes ConfigMap symlink swaps; the
// orchestrator's defensive re-validation before dispatch covers that gap.
func (m *Manager) Start(ctx context.Context) error {
	if !m.started.CompareAndSwap(false, true) {
		return fmt.Errorf("start called more than once")
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	dir := filepath.Dir(m.path)
	if err := w.Add(dir); err != nil {
		w.Close() //nolint:errcheck,gosec // best-effort cleanup on startup failure
		return err
	}

	m.watcher = w
	m.wg.Add(1)
	go m.watch(ctx)
	return nil
}

// Stop stops the filesystem watcher and waits for the background
// goroutine to exit. Safe to call multiple times.
func (m *Manager) Stop() {
	m.stopped.Do(func() { close(m.done) })
	m.wg.Wait()
}

func (m *Manager) watch(ctx context.Context) {
	// wg.Done runs after watcher.Close (LIFO defer order), so by the
	// time Stop()'s wg.Wait() returns the watcher is already closed.
	// Ownership of m.watcher belongs exclusively to this goroutine from
	// the moment Start() returns.
	defer m.wg.Done()
	defer m.watcher.Close() //nolint:errcheck // best-effort cleanup in defer

	targetName := filepath.Base(m.path)
	timer := time.NewTimer(0)
	if !timer.Stop() {
		<-timer.C
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-m.done:
			return
		case event, ok := <-m.watcher.Events:
			if !ok {
				return
			}
			if filepath.Base(event.Name) != targetName {
				continue
			}
			if !event.Has(fsnotify.Write) && !event.Has(fsnotify.Create) {
				continue
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(debounceInterval)
		case err, ok := <-m.watcher.Errors:
			if !ok {
				return
			}
			m.currentLogger().Error("workflow watcher error", slog.Any("error", err))
		case <-timer.C:
			m.reload()
		}
	}
}

func (m *Manager) reload() {
	logger := m.currentLogger()
	rejected, err := m.load()
	switch {
	case rejected:
		logger.Error("workflow reload rejected by validation",
			slog.Any("error", err), slog.String("path", m.path))
	case err != nil:
		logger.Error("workflow reload failed", slog.Any("error", err), slog.String("path", m.path))
	default:
		logger.Info("workflow reloaded", slog.String("path", m.path))
	}
	m.notifyLoad()
}

// loadPipeline runs the full Load -> NewServiceConfig -> dispatch
// build -> partials -> Parse pipeline. Returns the parsed service config, the
// body template, and the per-template index keyed by resolved
// absolute path (empty key holds the body template), and the price rates.
// On any error the caller retains the previous values and surfaces the
// error via [Manager.LastLoadError].
func (m *Manager) loadPipeline() (config.ServiceConfig, *prompt.Template, map[string]*prompt.Template, *pricing.Rates, error) {
	wf, err := Load(m.path)
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	cfg, err := config.NewServiceConfig(wf.Config,
		config.WithRetiredAgents(m.retiredAgents),
		config.WithLiteralSettings(m.literalSettings))
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	probe := m.agentKindProbe
	if probe == nil {
		// Permissive default: callers without an orchestrator
		// dependency (dryrun, tests) accept any agent kind. The
		// startup preflight rejects unknown kinds as a second gate.
		probe = func(string) bool { return true }
	}

	dispatchCfg, err := config.BuildDispatchConfig(wf.Config, filepath.Dir(m.path), probe, cfg.Agent.Kind)
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}
	cfg.SetDispatch(dispatchCfg)
	if err := config.ValidateNextRequiresHandoff(dispatchCfg, cfg.Tracker.HandoffState); err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	partials, err := loadPartials(dispatchCfg.Partials)
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	tmpl, err := prompt.ParseWithPartials(wf.PromptTemplate, m.path, wf.FrontMatterLines, partials)
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	index, err := loadPerRuleTemplates(dispatchCfg, tmpl, partials)
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	m.mu.RLock()
	inForce := m.currentRates
	m.mu.RUnlock()
	var downloaded func(pricing.Download) *pricing.Table
	if m.downloader != nil {
		downloaded = m.downloader.Table
	}
	rates, rateAdvisories, err := pricing.LoadRates(cfg, pricing.LoadInput{
		WorkflowDir: filepath.Dir(m.path),
		IsKind:      probe,
		InForce:     inForce,
		Downloaded:  downloaded,
	})
	if err != nil {
		return config.ServiceConfig{}, nil, nil, nil, err
	}

	if m.advisoryFunc != nil {
		cfg.AddAdvisories(m.advisoryFunc(cfg)...)
	}
	cfg.AddAdvisories(rateAdvisories...)

	return cfg, tmpl, index, rates, nil
}

// loadPartials reads and compiles every partial of the dispatch config.
// It returns a nil [*prompt.Partials] when the config selects none.
func loadPartials(selected []config.DispatchPartial) (*prompt.Partials, error) {
	if len(selected) == 0 {
		return nil, nil
	}
	files := make([]prompt.PartialFile, 0, len(selected))
	for _, p := range selected {
		raw, err := os.ReadFile(p.Path) //nolint:gosec // path was resolved and validated by BuildDispatchConfig
		if err != nil {
			return nil, &prompt.TemplateError{
				Kind:   prompt.ErrTemplateParse,
				Source: p.Path,
				Err:    fmt.Errorf("read partial: %w", err),
			}
		}
		if hasFrontMatterMarker(raw) {
			return nil, &prompt.TemplateError{
				Kind:   prompt.ErrTemplateParse,
				Source: p.Path,
				Err:    fmt.Errorf("partials must not carry front matter"),
			}
		}
		files = append(files, prompt.PartialFile{
			Path: p.Path,
			Name: p.Name,
			Body: string(bytes.TrimPrefix(raw, []byte(utf8BOM))),
		})
	}
	return prompt.ParsePartials(files)
}

// loadPerRuleTemplates reads and parses every unique per-rule
// template referenced by the dispatch config. The returned index is
// keyed by resolved absolute path; the empty-string key holds the
// already-parsed body template. Every template compiles against partials.
func loadPerRuleTemplates(dispatchCfg config.DispatchConfig, body *prompt.Template, partials *prompt.Partials) (map[string]*prompt.Template, error) {
	index := map[string]*prompt.Template{"": body}

	unique := make(map[string]struct{})
	for _, rule := range dispatchCfg.Rules {
		if rule.Selection.TemplateID == "" {
			continue
		}
		unique[rule.Selection.TemplateID] = struct{}{}
	}
	if dispatchCfg.Default.TemplateID != "" {
		unique[dispatchCfg.Default.TemplateID] = struct{}{}
	}

	for absPath := range unique {
		bodyBytes, err := os.ReadFile(absPath) //nolint:gosec // path was resolved and validated by BuildDispatchConfig
		if err != nil {
			return nil, &prompt.TemplateError{
				Kind:   prompt.ErrTemplateParse,
				Source: absPath,
				Err:    fmt.Errorf("read per-rule template: %w", err),
			}
		}
		if hasFrontMatterMarker(bodyBytes) {
			return nil, &prompt.TemplateError{
				Kind:   prompt.ErrTemplateParse,
				Source: absPath,
				Err:    fmt.Errorf("per-rule templates must not carry front matter"),
			}
		}
		parsed, err := prompt.ParseWithPartials(string(bodyBytes), absPath, 0, partials)
		if err != nil {
			return nil, err
		}
		index[absPath] = parsed
	}

	return index, nil
}

// hasFrontMatterMarker reports whether the byte buffer starts with
// the YAML front matter delimiter, after skipping a leading UTF-8 BOM
// and any whitespace. The BOM is stripped first because Windows editors
// frequently prepend it to UTF-8 files, and a delimiter check on the
// raw bytes would otherwise miss the front matter on those inputs.
func hasFrontMatterMarker(b []byte) bool {
	trimmed := bytes.TrimPrefix(b, []byte(utf8BOM))
	trimmed = bytes.TrimLeft(trimmed, " \t\r\n")
	return bytes.HasPrefix(trimmed, []byte("---"))
}
