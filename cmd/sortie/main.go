// Package main is the entry point for the Sortie orchestration service.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/notify/route"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/pricing"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/runstats"
	"github.com/sortie-ai/sortie/internal/server"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/tool/trackerapi"
	"github.com/sortie-ai/sortie/internal/workspace"

	// Import adapter packages for their init-time registrations.
	_ "github.com/sortie-ai/sortie/internal/agent/claude"
	_ "github.com/sortie-ai/sortie/internal/agent/clientprotocol"
	_ "github.com/sortie-ai/sortie/internal/agent/codex"
	_ "github.com/sortie-ai/sortie/internal/agent/mock"
	_ "github.com/sortie-ai/sortie/internal/notify/discord"
	_ "github.com/sortie-ai/sortie/internal/notify/slack"
	_ "github.com/sortie-ai/sortie/internal/notify/telegram"
	_ "github.com/sortie-ai/sortie/internal/notify/webhook"
	_ "github.com/sortie-ai/sortie/internal/scm/gitea"
	_ "github.com/sortie-ai/sortie/internal/scm/github"
	_ "github.com/sortie-ai/sortie/internal/scm/gitlab"
	_ "github.com/sortie-ai/sortie/internal/tracker/file"
	_ "github.com/sortie-ai/sortie/internal/tracker/jira"
	_ "github.com/sortie-ai/sortie/internal/tracker/linear"
)

// exitCodeWorkFailed is the exit status of a --once run whose work did not
// succeed. It differs from the 1 that startup failures return, so a CI job
// can tell the two apart.
const exitCodeWorkFailed = 2

// onceExitCode maps the result of a --once run to the process exit status.
// An interruption outranks a failed poll, which outranks failed work.
func onceExitCode(res orchestrator.OnceResult) int {
	switch {
	case res.Interrupted:
		return exitCodeWorkFailed
	case res.PollFailed:
		return 1
	case len(res.NotSucceeded) > 0:
		return exitCodeWorkFailed
	}
	return 0
}

// serverShutdownTimeout controls how long [run] waits for the HTTP server
// to drain active connections on graceful shutdown. Overridden in tests to
// exercise the shutdown-error path without a 5-second wait.
var serverShutdownTimeout = 5 * time.Second

// startupDone, when set, is called once startup has finished and the
// orchestrator is about to run. Tests set it to stop [run] without a deadline.
var startupDone func()

// abandonCh is created by main before [run] is called, and the signal
// goroutine closes it on a second interrupt so every in-flight shutdown
// wait ends at once. Every path through main gets a live channel,
// including validate, resolve, and --dry-run; those construct no
// orchestrator, so nothing ever reads it. It stays nil only for a
// caller that invokes [run] directly, which is what tests do, and a
// receive on a nil channel blocks forever, so an unwired abort never
// fires.
var abandonCh chan struct{}

// buildAgentAdapterCache eagerly constructs every registered agent
// adapter so dispatch-rule routing can resolve any referenced kind
// without per-issue construction. The workflow default kind reuses
// the already-constructed adapter to avoid double-initialization.
// Adapter resolution and construction failures for non-default kinds
// are logged at warn level and skipped, so a missing or misconfigured
// optional adapter does not block startup; the dispatch builder's
// preflight probe rejects unknown kinds before they reach this cache,
// and any rule that references a skipped kind surfaces as an unknown
// agent kind at dispatch time. If log is nil, [slog.Default] is used.
func buildAgentAdapterCache(cfg config.ServiceConfig, defaultAdapter domain.AgentAdapter, log *slog.Logger) map[string]domain.AgentAdapter {
	if log == nil {
		log = slog.Default()
	}
	cache := map[string]domain.AgentAdapter{
		cfg.Agent.Kind: defaultAdapter,
	}
	for _, kind := range registry.Agents.Kinds() {
		if _, exists := cache[kind]; exists {
			continue
		}
		ctor, err := registry.Agents.Get(kind)
		if err != nil {
			log.Warn("skipping agent adapter cache entry, registry lookup failed",
				slog.String("kind", kind),
				slog.Any("error", err),
			)
			continue
		}
		adapter, err := ctor()
		if err != nil {
			log.Warn("skipping agent adapter cache entry, construction failed",
				slog.String("kind", kind),
				slog.Any("error", err),
			)
			continue
		}
		cache[kind] = adapter
	}
	return cache
}

// makeAgentAdapterByKind returns the closure passed into
// [orchestrator.OrchestratorParams.AgentAdapterByKind] and the retry
// timer params. The returned function reads from cache for O(1)
// lookup and returns a wrapped *[registry.RegistryError] for unknown
// kinds so callers can detect the missing-adapter category. The
// Available list on the returned error is sorted for stable diagnostic
// output, matching the contract of [registry.Registry.Get].
func makeAgentAdapterByKind(cache map[string]domain.AgentAdapter) func(kind string) (domain.AgentAdapter, error) {
	return func(kind string) (domain.AgentAdapter, error) {
		if adapter, ok := cache[kind]; ok {
			return adapter, nil
		}
		return nil, &registry.RegistryError{
			Dimension: "agent",
			Kind:      kind,
			Available: slices.Sorted(maps.Keys(cache)),
		}
	}
}

// scmReactionKind pairs an SCM reaction kind's WORKFLOW.md key with its
// activation state and configured provider for the shared-provider check.
type scmReactionKind struct {
	name     string
	active   bool
	provider string
}

// Kind identifiers shared by the roster, the wiring switches, and the
// provider-conflict diagnostic. Their values are operator-facing, appearing
// in the conflict log and in the sortie validate diagnostic, and MUST NOT
// change.
const (
	scmKindReviewComments  = "review_comments"
	scmKindAutoMerge       = "auto_merge"
	scmKindBotReview       = "bot_review"
	scmKindMergeConflicts  = "merge_conflicts"
	scmKindLabelCommands   = "label_commands"
	scmKindMergeCompletion = "merge_completion"
	scmKindCIFailure       = "ci_failure"
)

// scmProviderConflict reports the active SCM reaction kinds and their
// distinct providers. A single SCMAdapter is shared by all active SCM
// reaction reconcile passes, so every active kind must name the same
// provider. The caller treats more than one distinct provider as fatal.
//
// The returned kinds slice lists the names of every active kind in the
// input order; the providers slice lists the distinct non-empty provider
// values, also in first-seen order. When fewer than two providers are
// returned there is no conflict.
func scmProviderConflict(kinds []scmReactionKind) (activeKinds, distinctProviders []string) {
	for _, k := range kinds {
		if !k.active {
			continue
		}
		activeKinds = append(activeKinds, k.name)
		if !slices.Contains(distinctProviders, k.provider) {
			distinctProviders = append(distinctProviders, k.provider)
		}
	}
	return activeKinds, distinctProviders
}

// activeSCMReactionKinds builds the roster of every SCM-backed reaction
// kind, including the ci_failure reaction's resolved CI feedback kind, for
// the shared-provider check both the startup path and sortie validate
// consume. A single SCMAdapter is shared by all active SCM reaction
// reconcile passes, so every active kind in the roster must name the same
// provider. The startup path also uses this result to decide whether an
// SCM adapter is constructed at all and, when one is, which provider it is
// constructed from.
//
// The returned slice always has seven entries, active or not; the caller
// filters by the active field. Every entry with active == true carries a
// non-empty provider. This invariant, combined with scmProviderConflict
// recording a provider only for an entry it has accepted as active, makes
// it safe for a caller to read the first value scmProviderConflict returns
// as the selected provider once it has confirmed at least one kind is
// active: that value belongs to an active reaction and is never empty.
// activeSCMReactionKinds performs no registry lookup, no adapter
// construction, and no I/O.
func activeSCMReactionKinds(cfg config.ServiceConfig) []scmReactionKind {
	reviewRC := cfg.Reactions[scmKindReviewComments]
	autoMergeRC := cfg.Reactions[scmKindAutoMerge]
	botReviewRC := cfg.Reactions[scmKindBotReview]
	mergeConflictRC := cfg.Reactions[scmKindMergeConflicts]
	mergeCompletionRC := cfg.Reactions[scmKindMergeCompletion]
	labelReviewActive := labelReviewCommandActive(cfg)
	labelFixActive := labelFixCommandActive(cfg)

	return []scmReactionKind{
		{name: scmKindReviewComments, active: reviewRC.Provider != "", provider: reviewRC.Provider},
		{name: scmKindAutoMerge, active: autoMergeRC.Provider != "", provider: autoMergeRC.Provider},
		{name: scmKindBotReview, active: botReviewRC.Provider != "", provider: botReviewRC.Provider},
		{name: scmKindMergeConflicts, active: mergeConflictRC.Provider != "", provider: mergeConflictRC.Provider},
		{name: scmKindLabelCommands, active: labelReviewActive || labelFixActive, provider: cfg.LabelCommands.Provider},
		{name: scmKindMergeCompletion, active: mergeCompletionRC.Provider != "", provider: mergeCompletionRC.Provider},
		{name: scmKindCIFailure, active: cfg.CIFeedback.Kind != "", provider: cfg.CIFeedback.Kind},
	}
}

// labelReviewCommandActive reports whether the review label command is
// active. label_commands parses through its own dedicated field, never the
// Reactions map; it activates when a provider and a review label are set.
func labelReviewCommandActive(cfg config.ServiceConfig) bool {
	return cfg.LabelCommands.Provider != "" && cfg.LabelCommands.ReviewLabel != ""
}

// labelFixCommandActive reports whether the fix label command is active.
// The fix command activates independently when a provider and a fix label
// are set; a fix-only configuration is valid and still constructs the SCM
// adapter and joins the provider-conflict check.
func labelFixCommandActive(cfg config.ServiceConfig) bool {
	return cfg.LabelCommands.Provider != "" && cfg.LabelCommands.FixLabel != ""
}

// modelUseSource serves the HTTP server's model usage from the store, so the
// server imports no storage package.
func modelUseSource(store storage.RunHistoryStore) server.ModelUseFunc {
	return func(ctx context.Context) ([]server.ModelUse, error) {
		uses, err := store.ListModelUse(ctx)
		if err != nil {
			return nil, err
		}
		served := make([]server.ModelUse, 0, len(uses))
		for _, use := range uses {
			served = append(served, server.ModelUse(use))
		}
		return served, nil
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)

	abandonCh = make(chan struct{})

	// Log the signal that triggers shutdown. signal.NotifyContext
	// cancels ctx but discards the signal identity, so a parallel
	// channel captures it for operator diagnostics. The buffer holds
	// two: signal.Notify sends without blocking, and a buffer of one
	// would drop the second interrupt whenever the goroutine is
	// between receives, which is exactly the moment it arrives.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go handleSignals(sigCh, abandonCh)

	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	signal.Stop(sigCh)
	// Closing is safe only after signal.Stop returns, which guarantees
	// the channel receives no further signals. It lets handleSignals
	// drain and return rather than parking on a receive for the life of
	// the process.
	close(sigCh)
	os.Exit(code)
}

// handleSignals reports shutdown progress and gives a repeated interrupt
// an effect. The first signal only records that shutdown began: the
// cancellation that starts it already reached the orchestrator through
// the notified context. The second closes abandon, which ends every
// in-flight shutdown wait at once. Later signals are ignored, because
// the channel is already closed and there is nothing further to give up.
// Returns when sigCh is closed.
//
// It reads the default logger on each signal instead of capturing one,
// because it starts before the configured handler is installed.
func handleSignals(sigCh <-chan os.Signal, abandon chan struct{}) {
	received := 0
	for sig := range sigCh {
		received++
		switch received {
		case 1:
			slog.Info("signal received, initiating shutdown",
				slog.String("signal", sig.String()),
				slog.Int("pid", os.Getpid()),
			)
		case 2:
			slog.Warn("second signal received, abandoning in-flight shutdown work",
				slog.String("signal", sig.String()),
				slog.Int("pid", os.Getpid()),
			)
			close(abandon)
		}
	}
}

func listenHost(dir hostaccess.Dir, logger *slog.Logger) net.Listener {
	ln, err := dir.Listen(logger)
	switch {
	// Some file systems answer with the same error elsewhere, where the
	// operator has to learn of it.
	case runtime.GOOS == "windows" && errors.Is(err, errors.ErrUnsupported):
		return nil
	case err != nil:
		logger.Warn("host socket is unavailable; sortie admin cannot reach this Sortie until the error is fixed and Sortie restarted",
			slog.String("socket", dir.SocketPath()),
			slog.Any("error", err),
		)
		return nil
	}
	logger.Info("host socket listening", slog.String("socket", dir.SocketPath()))
	return ln
}

func serveUntilShutdown(serve func(net.Listener) error, ln net.Listener, logger *slog.Logger) {
	if err := serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("http server error", slog.Any("error", err))
	}
}

func listeningAttrs(addr net.Addr, isTLS bool, settings auth.Settings) []any {
	transport := "http"
	if isTLS {
		transport = "https"
	}
	attrs := []any{slog.String("addr", addr.String()), slog.String("transport", transport)}
	if len(settings.TrustedProxies) > 0 {
		attrs = append(attrs, slog.Any("trusted_proxies", settings.TrustedProxies))
	}
	if settings.AllowInsecureTransport {
		attrs = append(attrs, slog.Bool("allow_insecure_transport", true))
	}
	if settings.MetricsAnonymous {
		attrs = append(attrs, slog.Bool("metrics_anonymous", true))
	}
	return attrs
}

// printSetupLink writes the link straight to stderr, because the logger never
// carries a setup token.
func printSetupLink(stderr io.Writer, link, chosenToken string) {
	terms := "It works once, and the next start replaces it."
	// The next start may keep a chosen token.
	if chosenToken != "" && strings.HasSuffix(link, "#"+chosenToken) {
		terms = "It works once."
	}
	fmt.Fprintf(stderr, "No administrator exists. Create one with this link. %s\n%s\n", terms, link) //nolint:errcheck // stderr write failure is unrecoverable
}

// placeSecretFiles puts each relative secret file of d under workflowDir.
func placeSecretFiles(d *auth.Declaration, workflowDir string) {
	if d == nil {
		return
	}
	for _, account := range d.Accounts {
		for i := range account.Tokens {
			if token := &account.Tokens[i]; token.File != "" {
				token.File = fromWorkflowDir(token.File, workflowDir)
			}
		}
	}
}

func run(ctx context.Context, args []string, stdout io.Writer, stderr io.Writer) int {
	startedAt := time.Now()
	br, code := boot(ctx, bootParams{args: args, stdout: stdout, stderr: stderr})
	if code != 0 || br.mgr == nil {
		return code
	}
	defer br.mgr.Stop()
	if closer, ok := br.trackerAdapter.(io.Closer); ok {
		defer closer.Close() //nolint:errcheck // best-effort cleanup at shutdown
	}

	// Hooks and agents inherit the environment as it is when they start.
	chosenToken := os.Getenv(setupTokenEnv)
	os.Unsetenv(setupTokenEnv) //nolint:errcheck,gosec // fails only for a malformed name, and this one is a constant

	logAttrs := []any{
		slog.String("version", Version),
		slog.String("workflow_path", br.path),
	}
	if br.serverEnabled && !br.dryRun {
		logAttrs = append(logAttrs, slog.String("server_addr", net.JoinHostPort(br.serverHost, strconv.Itoa(br.serverPort))))
	}
	if br.effectiveLevel != slog.LevelInfo {
		logAttrs = append(logAttrs, slog.String("log_level", br.effectiveLevel.String()))
	}
	if br.effectiveFormat != logging.FormatText {
		logAttrs = append(logAttrs, slog.String("log_format", string(br.effectiveFormat)))
	}
	if br.dryRun {
		br.logger.Info("sortie dry-run starting", logAttrs...)
		return runDryRun(ctx, br.cfg, br.logger, br.trackerAdapter, br.blockerResolver)
	}
	br.logger.Info("sortie starting", logAttrs...)

	workflowDir := filepath.Dir(br.path)
	dbPath := resolveDBPath(br.cfg.DBPath, workflowDir)
	br.logger.Info("database path resolved", slog.String("db_path", dbPath))
	// The lock belongs to the file behind every link, which has to exist for
	// two spellings of its path to meet on one lock.
	databaseFile, err := sqlite.ResolveFile(dbPath, true)
	if err != nil {
		br.logger.Error("failed to open database", slog.Any("error", err))
		return 1
	}
	holder := coordinatorHolder(br)
	ownership, err := ownStore(ctx, databaseFile, &holder, storeLockWait, br.logger)
	if err != nil {
		if ctx.Err() == nil {
			reportRefusedStart(ctx, stderr, br, databaseFile, err)
		}
		return 1
	}
	defer ownership.Release()

	// A setup file beside a running Sortie must hold a token that this one
	// accepts, so the file of an earlier start goes before the store opens.
	hostDir := hostaccess.DirFor(databaseFile)
	if err := hostDir.RemoveSetupFile(); err != nil {
		br.logger.Warn("failed to remove the setup file",
			slog.String("setup_file", hostDir.SetupFilePath()),
			slog.Any("error", err),
		)
	}
	store, ok := openStore(ctx, dbPath, br.logger)
	if !ok {
		return 1
	}
	defer store.Close() //nolint:errcheck // best-effort cleanup at shutdown

	// A stop signal during startup must reach the normal shutdown instead of
	// failing these calls as a broken database.
	startCtx := context.WithoutCancel(ctx)
	placeSecretFiles(br.access, workflowDir)
	if err := auth.ReconcileDeclaration(startCtx, store, br.access, br.logger); err != nil {
		br.logger.Error("failed to apply the access declaration", slog.Any("error", err))
		return 1
	}
	// No agent, hook, or other child process may inherit a declared secret.
	for _, name := range br.access.Variables() {
		os.Unsetenv(name) //nolint:errcheck,gosec // fails only for a malformed name, and resolveAccess admits none
	}

	// The socket comes this early so that a command that connects while the
	// start still talks to the tracker waits in the listen queue.
	hostListener := listenHost(hostDir, br.logger)
	if hostListener != nil {
		defer hostListener.Close() //nolint:errcheck // ends the wait of a queued command when the start fails
	}

	downloader := pricing.NewDownloader(dbPath, br.logger)
	br.mgr.SetDownloader(downloader)

	startupRates := br.mgr.Rates()
	// A failed fill must not stop the start: the earlier rows read unpriced
	// and the next start fills them again.
	if recorded, err := store.RecordUnrecordedRunCosts(ctx, func(run storage.UnrecordedRun) storage.RunCostRecord {
		return recordedCostOf(run, startupRates)
	}); err != nil {
		br.logger.Error("failed to record costs of earlier runs", slog.Any("error", err))
	} else if recorded > 0 {
		br.logger.Info("recorded costs of earlier runs", slog.Int("runs", recorded))
	}

	pendingRetries, err := store.LoadRetryEntriesForRecovery(ctx, time.Now().UnixMilli())
	if err != nil {
		br.logger.Error("failed to load retry entries", slog.Any("error", err))
		return 1
	}

	if err := store.DeleteAllLivePasses(ctx); err != nil {
		br.logger.Error("failed to clear live passes", slog.Any("error", err))
	}

	var totals orchestrator.AgentTotals
	metrics, found, err := store.LoadAggregateMetrics(ctx, "agent_totals")
	if err != nil {
		br.logger.Warn("failed to load agent totals, using zero values", slog.Any("error", err))
	} else if found {
		totals = orchestrator.AgentTotals{
			InputTokens:        metrics.InputTokens,
			OutputTokens:       metrics.OutputTokens,
			TotalTokens:        metrics.TotalTokens,
			CacheReadTokens:    metrics.CacheReadTokens,
			CacheWriteTokens:   metrics.CacheWriteTokens,
			SecondsRunning:     metrics.SecondsRunning,
			UnmeasuredSessions: metrics.UnmeasuredSessions,
		}
	}

	state := orchestrator.NewState(
		br.cfg.Polling.IntervalMS,
		br.cfg.Agent.MaxConcurrentAgents,
		br.cfg.Agent.MaxTokens,
		br.cfg.Agent.MaxConcurrentByState,
		totals,
	)
	state.TokenWarningThreshold = br.cfg.Agent.TokenWarningThreshold()
	state.MaxSessions = br.cfg.Agent.MaxSessions
	state.MaxCostUSD = br.cfg.Agent.MaxCostUSD
	orchestrator.PopulateRetries(state, pendingRetries, br.logger)

	usageLimitHolds, err := store.LoadUsageLimitHolds(ctx)
	if err != nil {
		br.logger.Error("failed to load usage limit holds, starting with none", slog.Any("error", err))
	} else {
		orchestrator.PopulateUsageLimitHolds(state, usageLimitHolds)
	}

	parkedRows, err := store.ListParkedIssues(ctx)
	if err != nil {
		br.logger.Warn("failed to load park records, starting with none", slog.Any("error", err))
	} else {
		orchestrator.PopulateParked(state, parkedRows, br.logger)
	}

	handoffHoldRows, err := store.ListHandoffHolds(ctx)
	if err != nil {
		br.logger.Error("failed to load handoff holds, starting with none", slog.Any("error", err))
	} else {
		orchestrator.PopulateHandoffHolds(state, handoffHoldRows, br.logger)
	}

	stageHopRows, err := store.ListStageHops(ctx)
	if err != nil {
		br.logger.Warn("failed to load stage hop records, starting with none", slog.Any("error", err))
	} else {
		orchestrator.PopulateStageHops(state, stageHopRows, br.logger)
	}

	budgetHoldNoticeRows, err := store.ListBudgetHoldNotices(ctx)
	if err != nil {
		br.logger.Warn("failed to load budget hold notices, starting with none", slog.Any("error", err))
	} else {
		orchestrator.PopulateBudgetHoldNotices(state, budgetHoldNoticeRows, br.logger)
	}

	attentionAcknowledgementRows, err := store.ListAttentionAcknowledgements(ctx)
	if err != nil {
		br.logger.Warn("failed to load attention acknowledgements, starting with none", slog.Any("error", err))
	} else {
		orchestrator.PopulateAttentionAcknowledgements(state, attentionAcknowledgementRows, br.logger)
	}

	agentCtor, err := registry.Agents.Get(br.cfg.Agent.Kind)
	if err != nil {
		br.logger.Error("unknown agent kind", slog.String("kind", br.cfg.Agent.Kind), slog.Any("error", err))
		return 1
	}
	agentAdapter, err := agentCtor()
	if err != nil {
		br.logger.Error("failed to construct agent adapter", slog.Any("error", err))
		return 1
	}
	if closer, ok := agentAdapter.(io.Closer); ok {
		defer closer.Close() //nolint:errcheck // best-effort cleanup at shutdown
	}

	agentAdapterCache := buildAgentAdapterCache(br.cfg, agentAdapter, br.logger)
	defer func() {
		for kind, adapter := range agentAdapterCache {
			if kind == br.cfg.Agent.Kind {
				// Already closed via the top-level defer.
				continue
			}
			if closer, ok := adapter.(io.Closer); ok {
				if cerr := closer.Close(); cerr != nil {
					br.logger.Warn("agent adapter close failed",
						slog.String("kind", kind),
						slog.Any("error", cerr),
					)
				}
			}
		}
	}()
	agentAdapterByKind := makeAgentAdapterByKind(agentAdapterCache)

	keys, err := workspace.ListWorkspaceKeys(br.cfg.Workspace.Root)
	if err != nil {
		br.logger.Warn("failed to list workspace keys, skipping cleanup", slog.Any("error", err))
	} else if len(keys) > 0 {
		states, fetchErr := br.trackerAdapter.FetchIssueStatesByIdentifiers(ctx, keys)
		if fetchErr != nil {
			br.logger.Warn("failed to fetch issue states for workspace cleanup", slog.Any("error", fetchErr))
		} else {
			terminalSet := make(map[string]struct{}, len(br.cfg.Tracker.TerminalStates))
			for _, s := range br.cfg.Tracker.TerminalStates {
				terminalSet[strings.ToLower(s)] = struct{}{}
			}
			var toClean []string
			for _, key := range keys {
				if st, ok := states[key]; ok {
					if _, terminal := terminalSet[strings.ToLower(st)]; terminal {
						toClean = append(toClean, key)
					}
				}
			}
			if len(toClean) > 0 {
				workspace.CleanupTerminal(ctx, workspace.CleanupTerminalParams{
					Root:          br.cfg.Workspace.Root,
					Identifiers:   toClean,
					BeforeRemove:  br.cfg.Hooks.BeforeRemove,
					HookTimeoutMS: br.cfg.Hooks.TimeoutMS,
					Logger:        br.logger,
				})
			}
		}
	}

	br.logger.Info("sortie started")

	var orchMetrics domain.Metrics
	var promMetrics *server.PromMetrics

	toolRegistry := domain.NewToolRegistry()
	if br.cfg.Tracker.Project != "" {
		toolRegistry.Register(trackerapi.New(br.trackerAdapter, br.cfg.Tracker.Project))
	}

	var ciProvider domain.CIStatusProvider
	if br.cfg.CIFeedback.Kind != "" {
		ciCtor, ciErr := registry.CIProviders.Get(br.cfg.CIFeedback.Kind)
		if ciErr != nil {
			br.logger.Error("unknown CI provider kind",
				slog.String("kind", br.cfg.CIFeedback.Kind),
				slog.Any("error", ciErr),
			)
			return 1
		}
		adapterCfgMap := make(map[string]any)
		config.MergeAdapterExtensions(adapterCfgMap, br.cfg, br.cfg.CIFeedback.Kind)
		if br.cfg.CIFeedback.Kind == br.cfg.Tracker.Kind {
			mergeTrackerCredentials(adapterCfgMap, br.cfg.Tracker)
		}
		ciProvider, ciErr = ciCtor(br.cfg.CIFeedback.MaxLogLines, adapterCfgMap)
		if ciErr != nil {
			br.logger.Error("failed to construct CI provider",
				slog.String("kind", br.cfg.CIFeedback.Kind),
				slog.Any("error", ciErr),
			)
			return 1
		}
		br.logger.Info("CI feedback enabled",
			slog.String("kind", br.cfg.CIFeedback.Kind),
			slog.Int("max_retries", br.cfg.CIFeedback.MaxRetries),
			slog.String("escalation", br.cfg.CIFeedback.Escalation),
		)
	}

	var scmAdapter domain.SCMAdapter
	var scmProvider string
	var reviewConfig orchestrator.ReviewReactionConfig
	var autoMergeConfig orchestrator.AutoMergeReactionConfig
	var autoMergeConfigured bool
	var botReviewConfig orchestrator.BotReviewReactionConfig
	var botReviewConfigured bool
	var mergeConflictConfig orchestrator.MergeConflictReactionConfig
	var mergeConflictConfigured bool
	var labelReviewConfig orchestrator.LabelReviewReactionConfig
	var labelReviewConfigured bool
	var labelFixConfig orchestrator.LabelFixReactionConfig
	var labelFixConfigured bool
	var mergeCompletionConfig orchestrator.MergeCompletionReactionConfig
	var mergeCompletionConfigured bool

	reviewRC := br.cfg.Reactions[scmKindReviewComments]
	autoMergeRC := br.cfg.Reactions[scmKindAutoMerge]
	botReviewRC := br.cfg.Reactions[scmKindBotReview]
	mergeConflictRC := br.cfg.Reactions[scmKindMergeConflicts]
	mergeCompletionRC := br.cfg.Reactions[scmKindMergeCompletion]

	activeSCMKinds := activeSCMReactionKinds(br.cfg)
	activeKindNames, activeProviders := scmProviderConflict(activeSCMKinds)
	if len(activeProviders) > 1 {
		conflictAttrs := []any{
			slog.String("kinds", strings.Join(activeKindNames, ", ")),
			slog.String("providers", strings.Join(activeProviders, ", ")),
		}
		if slices.Contains(activeKindNames, scmKindCIFailure) {
			conflictAttrs = append(conflictAttrs, slog.String("reason",
				"reactions.ci_failure now resolves the pull request's head through the SCM provider, so its provider must be the same forge as every other active SCM-backed reaction"))
		}
		br.logger.Error("unsupported: active SCM reaction kinds must use the same provider", conflictAttrs...)
		return 1
	}

	reviewActive := slices.Contains(activeKindNames, scmKindReviewComments)
	autoMergeActive := slices.Contains(activeKindNames, scmKindAutoMerge)
	botReviewActive := slices.Contains(activeKindNames, scmKindBotReview)
	mergeConflictActive := slices.Contains(activeKindNames, scmKindMergeConflicts)
	mergeCompletionActive := slices.Contains(activeKindNames, scmKindMergeCompletion)
	labelReviewActive := labelReviewCommandActive(br.cfg)
	labelFixActive := labelFixCommandActive(br.cfg)

	if len(activeKindNames) > 0 {
		provider := activeProviders[0]
		scmProvider = provider
		scmCtor, scmErr := registry.SCMAdapters.Get(provider)
		if scmErr != nil {
			br.logger.Error("unknown SCM adapter kind",
				slog.String("kind", provider),
				slog.Any("error", scmErr),
			)
			return 1
		}
		adapterCfgMap := make(map[string]any)
		config.MergeAdapterExtensions(adapterCfgMap, br.cfg, provider)
		if provider == br.cfg.Tracker.Kind {
			mergeTrackerCredentials(adapterCfgMap, br.cfg.Tracker)
		}
		if reviewActive {
			for k, v := range reviewRC.Extra {
				if _, exists := adapterCfgMap[k]; !exists {
					adapterCfgMap[k] = v
				}
			}
		}
		if autoMergeActive {
			for k, v := range autoMergeRC.Extra {
				if _, exists := adapterCfgMap[k]; !exists {
					adapterCfgMap[k] = v
				}
			}
		}
		if botReviewActive {
			for k, v := range botReviewRC.Extra {
				if _, exists := adapterCfgMap[k]; !exists {
					adapterCfgMap[k] = v
				}
			}
		}
		if mergeConflictActive {
			for k, v := range mergeConflictRC.Extra {
				if _, exists := adapterCfgMap[k]; !exists {
					adapterCfgMap[k] = v
				}
			}
		}
		// merge_completion's Extra keys (target_state, poll_interval_ms)
		// are orchestrator settings, not adapter settings, so unlike the
		// sibling blocks above, its Extra map is never merged in, matching
		// the label_commands precedent.
		scmAdapter, scmErr = scmCtor(adapterCfgMap)
		if scmErr != nil {
			br.logger.Error("failed to construct SCM adapter",
				slog.String("kind", provider),
				slog.Any("error", scmErr),
			)
			return 1
		}

		if reviewActive {
			reviewConfig, scmErr = orchestrator.BuildReviewReactionConfig(reviewRC)
			if scmErr != nil {
				br.logger.Error("invalid review reaction config", slog.Any("error", scmErr))
				return 1
			}
			br.logger.Info("review comment routing enabled",
				slog.String("kind", reviewRC.Provider),
				slog.Int("max_continuation_turns", reviewConfig.MaxContinuationTurns),
				slog.Int("poll_interval_ms", reviewConfig.PollIntervalMS),
			)
		}

		if autoMergeActive {
			autoMergeConfig, scmErr = orchestrator.BuildAutoMergeReactionConfig(autoMergeRC)
			if scmErr != nil {
				br.logger.Error("invalid auto_merge reaction config", slog.Any("error", scmErr))
				return 1
			}
			autoMergeConfigured = true

			passed, _, preflightErr := orchestrator.RunAutoMergePreflight(ctx, scmAdapter, autoMergeConfig.DeleteBranch, br.logger)
			state.AutoMergePreflightFailed = !passed
			if preflightErr != nil && orchestrator.IsAutoMergePreflightTransportClass(preflightErr) {
				state.AutoMergePreflightRetryDueAt = time.Now().UTC().Add(orchestrator.AutoMergePreflightRetryDelay)
			}

			br.logger.Info("auto_merge reaction enabled",
				slog.String("provider", autoMergeRC.Provider),
				slog.String("strategy", string(autoMergeConfig.Strategy)),
				slog.Bool("require_ci", autoMergeConfig.RequireCI),
				slog.Bool("delete_branch", autoMergeConfig.DeleteBranch),
				slog.Int("poll_interval_ms", autoMergeConfig.PollIntervalMS),
				slog.Int("max_retries", autoMergeConfig.MaxRetries),
			)
		}

		if botReviewActive {
			botReviewConfig, scmErr = orchestrator.BuildBotReviewReactionConfig(botReviewRC)
			if scmErr != nil {
				br.logger.Error("invalid bot_review reaction config", slog.Any("error", scmErr))
				return 1
			}
			botReviewConfigured = true

			br.logger.Info("bot review routing enabled",
				slog.String("provider", botReviewRC.Provider),
				slog.Int("max_continuation_turns", botReviewConfig.MaxContinuationTurns),
				slog.Int("poll_interval_ms", botReviewConfig.PollIntervalMS),
			)
		}

		if mergeConflictActive {
			mergeConflictConfig, scmErr = orchestrator.BuildMergeConflictReactionConfig(mergeConflictRC)
			if scmErr != nil {
				br.logger.Error("invalid merge_conflicts reaction config", slog.Any("error", scmErr))
				return 1
			}
			mergeConflictConfigured = true

			br.logger.Info("merge conflict reaction enabled",
				slog.String("provider", mergeConflictRC.Provider),
				slog.Int("poll_interval_ms", mergeConflictConfig.PollIntervalMS),
				slog.Int("max_retries", mergeConflictConfig.MaxRetries),
			)
		}

		if labelReviewActive {
			labelReviewConfig = orchestrator.BuildLabelReviewReactionConfig(br.cfg.LabelCommands)
			labelReviewConfigured = true

			br.logger.Info("label review reaction enabled",
				slog.String("provider", br.cfg.LabelCommands.Provider),
				slog.String("review_label", br.cfg.LabelCommands.ReviewLabel),
				slog.Int("poll_interval_ms", labelReviewConfig.PollIntervalMS),
			)
		}

		if labelFixActive {
			labelFixConfig = orchestrator.BuildLabelFixReactionConfig(br.cfg.LabelCommands)
			labelFixConfigured = true

			br.logger.Info("label fix reaction enabled",
				slog.String("provider", br.cfg.LabelCommands.Provider),
				slog.String("fix_label", br.cfg.LabelCommands.FixLabel),
				slog.Int("poll_interval_ms", labelFixConfig.PollIntervalMS),
			)

			// Advisory only: the preflight logs a warning when the token
			// lacks the content-write scope the fix session needs, but never
			// gates detection or dispatch, so the result is discarded.
			_, _, _ = orchestrator.RunLabelFixScopePreflight(ctx, scmAdapter, br.logger)
		}

		if mergeCompletionActive {
			var mcErr error
			mergeCompletionConfig, mcErr = orchestrator.BuildMergeCompletionReactionConfig(mergeCompletionRC, br.cfg.Tracker)
			if mcErr != nil {
				br.logger.Error("invalid merge_completion reaction config", slog.Any("error", mcErr))
				return 1
			}
			mergeCompletionConfigured = true

			br.logger.Info("merge completion reaction enabled",
				slog.String("provider", mergeCompletionRC.Provider),
				slog.String("target_state", mergeCompletionConfig.TargetState),
				slog.Int("poll_interval_ms", mergeCompletionConfig.PollIntervalMS),
			)
		}
	}

	recoveryEnabled := br.cfg.Tracker.HandoffState != "" && (ciProvider != nil || scmAdapter != nil)
	recoveryOutcome := orchestrator.PendingReactionRecoveryResult{}
	var recoveryErr error
	recoveryNow := time.Now().UTC()
	recoveryLookback := orchestrator.PendingReactionRecoveryLookback
	recoveryParams := orchestrator.PendingReactionRecoveryParams{
		Store:                             store,
		WorkspaceRoot:                     br.cfg.Workspace.Root,
		TrackerAdapter:                    br.trackerAdapter,
		HandoffState:                      br.cfg.Tracker.HandoffState,
		TerminalStates:                    br.cfg.Tracker.TerminalStates,
		CIProvider:                        ciProvider,
		SCMAdapter:                        scmAdapter,
		AutoMergeReactionConfigured:       autoMergeConfigured,
		ReviewReactionConfigured:          reviewActive,
		BotReviewReactionConfigured:       botReviewConfigured,
		MergeConflictReactionConfigured:   mergeConflictConfigured,
		LabelReviewReactionConfigured:     labelReviewConfigured,
		LabelFixReactionConfigured:        labelFixConfigured,
		MergeCompletionReactionConfigured: mergeCompletionConfigured,
		RecoveryLookback:                  recoveryLookback,
		MaxCandidates:                     orchestrator.PendingReactionRecoveryMaxCandidates,
		NowFunc: func() time.Time {
			return recoveryNow
		},
		Logger: br.logger,
	}
	runRecovery := func(ctx context.Context, state *orchestrator.State, now time.Time) (orchestrator.PendingReactionRecoveryResult, error) {
		runs, err := store.LoadLatestSuccessfulRunsForReactionRecovery(ctx, now.Add(-recoveryLookback), orchestrator.PendingReactionRecoveryMaxCandidates)
		if err != nil {
			return orchestrator.PendingReactionRecoveryResult{}, err
		}
		params := recoveryParams
		params.NowFunc = func() time.Time { return now }
		return orchestrator.RecoverPendingReactions(ctx, state, runs, params)
	}
	// A failed startup pass is retried on each tick until it succeeds, so
	// one failed read does not leave the handoff pull requests unwatched
	// for the process lifetime.
	var pendingRecovery orchestrator.PendingReactionRecoveryFunc
	if recoveryEnabled {
		recoveryOutcome, recoveryErr = runRecovery(ctx, state, recoveryNow)
		if recoveryErr != nil && ctx.Err() == nil {
			pendingRecovery = func(ctx context.Context, state *orchestrator.State) (orchestrator.PendingReactionRecoveryResult, error) {
				return runRecovery(ctx, state, time.Now().UTC())
			}
		}
	}
	recoveryLogAttrs := []any{
		slog.Bool("enabled", recoveryEnabled),
		slog.Int("candidates", recoveryOutcome.Candidates),
		slog.Int("cap_skipped", recoveryOutcome.CapSkipped),
		slog.Int("state_checked", recoveryOutcome.StateChecked),
		slog.Int("review_recovered", recoveryOutcome.ReviewRecovered),
		slog.Int("ci_recovered", recoveryOutcome.CIRecovered),
		slog.Int("auto_merge_recovered", recoveryOutcome.AutoMergeRecovered),
		slog.Int("bot_review_recovered", recoveryOutcome.BotReviewRecovered),
		slog.Int("merge_conflict_recovered", recoveryOutcome.MergeConflictRecovered),
		slog.Int("label_review_recovered", recoveryOutcome.LabelReviewRecovered),
		slog.Int("label_fix_recovered", recoveryOutcome.LabelFixRecovered),
		slog.Int("merge_completion_recovered", recoveryOutcome.MergeCompletionRecovered),
		slog.Int("stale_skipped", recoveryOutcome.StaleSkipped),
		slog.Int("skipped", recoveryOutcome.Skipped),
	}
	if recoveryErr != nil {
		recoveryLogAttrs = append(recoveryLogAttrs, slog.Bool("success", false), slog.Bool("retrying", pendingRecovery != nil), slog.Any("error", recoveryErr))
		br.logger.Warn("pending reaction recovery failed", recoveryLogAttrs...)
	} else {
		recoveryLogAttrs = append(recoveryLogAttrs, slog.Bool("success", true))
		br.logger.Info("pending reaction recovery completed", recoveryLogAttrs...)
	}

	restored, restoreErr := orchestrator.RestoreReactionEscalations(ctx, state, store, recoveryParams)
	restoreLogAttrs := []any{
		slog.Int("applied", restored.Applied),
		slog.Int("rebuilt", restored.Rebuilt),
		slog.Int("ended", restored.Ended),
	}
	if restoreErr != nil {
		br.logger.Error("reaction escalation restore failed", append(restoreLogAttrs, slog.Any("error", restoreErr))...)
	} else {
		br.logger.Info("reaction escalation restore completed", restoreLogAttrs...)
	}

	// Attempt to bind the HTTP server before constructing metrics so
	// that graceful degradation on an implicit default port conflict
	// skips Prometheus collector creation entirely.
	var ln net.Listener
	serverEnabled := br.serverEnabled
	if serverEnabled {
		addr := net.JoinHostPort(br.serverHost, strconv.Itoa(br.serverPort))
		var listenErr error
		ln, listenErr = (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if listenErr != nil {
			if br.portIsImplicit {
				br.logger.Warn("http server listen failed; running without HTTP server",
					slog.String("addr", addr),
					slog.Any("error", listenErr),
				)
				serverEnabled = false
			} else {
				br.logger.Error("http server listen failed",
					slog.String("addr", addr),
					slog.Any("error", listenErr),
				)
				return 1
			}
		}
	}

	if ln != nil {
		defer ln.Close() //nolint:errcheck // the server has closed it after a normal run
	}

	var certificate *server.Certificate
	// Left nil without a certificate, because a method value of a nil pointer
	// is not nil.
	var certificateHealth func() orchestrator.SnapshotCertificate
	if ln != nil && br.serverTLS.certFile != "" {
		// A --once run returns while ctx lives on.
		keepCtx, stopKeeping := context.WithCancel(ctx)
		defer stopKeeping()
		certificate = server.KeepCertificate(keepCtx,
			fromWorkflowDir(br.serverTLS.certFile, workflowDir),
			fromWorkflowDir(br.serverTLS.keyFile, workflowDir),
			br.logger)
		certificateHealth = certificate.Health
	}

	var chain *auth.Chain
	var accounts *auth.Accounts
	if serverEnabled || hostListener != nil {
		// The writing handle has one connection, so a read of the
		// authentication state on it would wait behind any open transaction.
		states, err := openStoreReadOnly(startCtx, dbPath)
		if err != nil {
			br.logger.Error("failed to open database for authentication", slog.Any("error", err))
			return 1
		}
		defer states.Close() //nolint:errcheck // best-effort cleanup at shutdown
		settings := auth.AccountSettings{
			PublicURL:  br.serverAuth.PublicURL,
			HostSocket: hostListener != nil,
			SetupFile:  hostDir,
			Logger:     br.logger,
		}
		if serverEnabled {
			settings.ListenerURL = listenerURL(br.serverHost, br.serverPort, br.serverTLS.certFile != "")
		}
		chain = auth.NewChain(states, store, br.serverAuth, br.logger)
		// Deferred after states.Close, so that no lookup meets a closed handle.
		defer chain.Close()
		accounts = auth.NewAccounts(chain, states, store, settings)
	}

	// Without a port nobody could open a setup link, so no token is made.
	var setupLink string
	switch {
	case serverEnabled:
		if err := chain.WarnAtStart(startCtx, ln.Addr()); err != nil {
			br.logger.Error("failed to read authentication state", slog.Any("error", err))
			return 1
		}
		if err := chain.KeepStartState(startCtx); err != nil {
			br.logger.Error("failed to read authentication state", slog.Any("error", err))
			return 1
		}
		setupLink, err = accounts.StartSetup(startCtx, chosenToken)
		if err != nil {
			br.logger.Error("failed to prepare setup", slog.Any("error", err))
			return 1
		}
		promMetrics = server.NewPromMetrics(Version, runtime.Version())
		orchMetrics = promMetrics
	case chosenToken != "":
		br.logger.Warn("SORTIE_SETUP_TOKEN has no effect here, because Sortie serves no HTTP port")
	}
	if ms, ok := br.trackerAdapter.(domain.MetricsSetter); ok && orchMetrics != nil {
		ms.SetMetrics(orchMetrics)
	}

	// sessionToolFunc builds the per-session tool registry the worker
	// renders into the first-turn advertisement, so the advertised set
	// matches the set the MCP sidecar serves over tools/list. It captures
	// the session-invariant gating inputs and receives the late-bound
	// inputs (issue id, workspace path) at call time. The read-only
	// store the builder opens to make the database-backed tools
	// constructible is closed before the registry is returned: the worker
	// reads only tool metadata, never executing the tools, so the
	// connection is not needed beyond construction.
	//
	// The money ceiling and the notification entries come from the live
	// configuration, so a reload that sets agent.max_cost_usd or changes an
	// agent.message subscriber changes what the next session advertises.
	sessionToolFunc := func(ctx context.Context, issueID, workspacePath string) (*domain.ToolRegistry, error) {
		sessionTools, err := BuildSessionToolRegistry(ctx, br.logger, SessionToolParams{
			TrackerAdapter:        br.trackerAdapter,
			Project:               br.cfg.Tracker.Project,
			DBPath:                dbPath,
			MaxTokens:             br.cfg.Agent.MaxTokens,
			MaxCostUSD:            br.mgr.Config().Agent.MaxCostUSD,
			MaxSessions:           br.cfg.Agent.MaxSessions,
			TokenWarningThreshold: br.mgr.Config().Agent.TokenWarningThreshold(),
			Notifications:         br.mgr.Config().Notifications.Backends,
			IssueID:               issueID,
			WorkspacePath:         workspacePath,
		})
		if err != nil {
			return nil, err
		}
		if sessionTools.Store != nil {
			sessionTools.Store.Close() //nolint:errcheck,gosec // best-effort close after construction; tools are never executed in this path
		}
		return sessionTools.Registry, nil
	}

	o := orchestrator.NewOrchestrator(orchestrator.OrchestratorParams{
		State:                             state,
		Logger:                            br.logger,
		TrackerAdapter:                    br.trackerAdapter,
		TrackerKind:                       br.cfg.Tracker.Kind,
		TrackerProject:                    br.cfg.Tracker.Project,
		Router:                            route.NewRouter(br.trackerAdapter, store, registry.Notifiers, br.logger),
		AgentAdapter:                      agentAdapter,
		AgentAdapterByKind:                agentAdapterByKind,
		WorkflowManager:                   br.mgr,
		Store:                             store,
		PreflightParams:                   br.preflightParams,
		Metrics:                           orchMetrics,
		ToolRegistry:                      toolRegistry,
		SessionToolRegistryFunc:           sessionToolFunc,
		WorkflowFileFunc:                  br.mgr.FilePath,
		DBPath:                            dbPath,
		CIProvider:                        ciProvider,
		SCMAdapter:                        scmAdapter,
		SCMProvider:                       scmProvider,
		ReviewConfig:                      reviewConfig,
		ReviewConfigured:                  reviewActive,
		AutoMergeConfig:                   autoMergeConfig,
		AutoMergeReactionConfigured:       autoMergeConfigured,
		BotReviewConfig:                   botReviewConfig,
		BotReviewConfigured:               botReviewConfigured,
		MergeConflictConfig:               mergeConflictConfig,
		MergeConflictReactionConfigured:   mergeConflictConfigured,
		LabelReviewConfig:                 labelReviewConfig,
		LabelReviewReactionConfigured:     labelReviewConfigured,
		LabelFixConfig:                    labelFixConfig,
		LabelFixReactionConfigured:        labelFixConfigured,
		MergeCompletionConfig:             mergeCompletionConfig,
		MergeCompletionReactionConfigured: mergeCompletionConfigured,
		BlockerResolver:                   br.blockerResolver,
		AbandonCh:                         abandonCh,
		Rates:                             startupRates,
		Once:                              br.once,
		PendingReactionRecovery:           pendingRecovery,
		CertificateFunc:                   certificateHealth,
	})

	var srv *server.Server
	if serverEnabled || hostListener != nil {
		addr := net.JoinHostPort(br.serverHost, strconv.Itoa(br.serverPort))
		stats := statsSource{
			dbPath:       dbPath,
			workflowPath: br.path,
			stages:       func() runstats.Stages { return dispatchStages(br.mgr.Config().Dispatch) },
			running:      func() []runstats.RunningSession { return runningSessions(o.RunningTurns()) },
		}
		params := server.Params{
			SnapshotFn:       o.SnapshotFunc(),
			RefreshFn:        o.RefreshFunc(),
			RetryNowFn:       o.RetryNowFunc(),
			AcknowledgeFn:    o.AcknowledgeFunc(),
			CheckNowFn:       o.CheckNowFunc(),
			WorkflowShapeFn:  o.WorkflowShape,
			HealthFn:         o.Health,
			Auth:             chain,
			Accounts:         accounts,
			Logger:           br.logger,
			Addr:             addr,
			Version:          Version,
			StartedAt:        startedAt,
			DBPingFn:         func(ctx context.Context) error { return store.Ping(ctx) },
			PreflightFn:      o.PreflightOK,
			WorkflowLoadedFn: func() bool { return br.mgr.Config().Tracker.Kind != "" },
			RunHistory:       runHistoryReader{store: store},
			RunEventsFn:      o.RunEvents,
			RunEventsAfterFn: o.RunEventsAfter,
			Stats:            stats.report,
			StatsSpan:        stats.span,

			ModelUse:           modelUseSource(store),
			ConfiguredModelsFn: o.ConfiguredModels,
			RatesFn:            br.mgr.Rates,
			PriceDownloads:     downloader,
			WorkflowLoadFn: func() (time.Time, error) {
				status := br.mgr.LoadStatus()
				return status.LastLoadAt, status.LastError
			},
			MaskErrorFn: o.MaskError,
		}
		if promMetrics != nil {
			params.MetricsRegistry = promMetrics.Registry()
		}
		if certificate != nil {
			params.GetCertificate = certificate.Get
		}
		srv = server.New(params)
		o.AddObserver(srv)
		br.mgr.SetLoadNotifier(srv.OnStateChange)

		if serverEnabled {
			br.logger.Info("http server listening", listeningAttrs(ln.Addr(), certificate != nil, br.serverAuth)...)
			go serveUntilShutdown(srv.Serve, ln, br.logger)
		}
		if hostListener != nil {
			go serveUntilShutdown(srv.ServeHost, hostListener, br.logger)
		}
	}

	if srv != nil {
		drainSrv := srv
		go func() {
			<-ctx.Done()
			drainSrv.SetDraining()
		}()
	}

	if setupLink != "" && isTerminal(stderr) {
		printSetupLink(stderr, setupLink, chosenToken)
	}
	if startupDone != nil {
		startupDone()
	}
	go downloader.Run(ctx, br.mgr.RefreshRates)
	if br.once && br.cfg.Agent.MaxSessions == 0 && br.cfg.Agent.MaxTokens == 0 && br.cfg.Agent.MaxCostUSD == 0 {
		br.logger.Warn("--once keeps starting sessions for an issue until it leaves the active states because agent.max_sessions, agent.max_tokens, and agent.max_cost_usd are all 0; set one of them to cap the run")
	}
	o.Run(ctx)

	if srv != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), serverShutdownTimeout)
		defer shutdownCancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			br.logger.Error("http server shutdown error", slog.Any("error", err))
		}
	}

	br.logger.Info("shutting down")
	if !br.once {
		return 0
	}

	res := o.OnceResult()
	exitCode := onceExitCode(res)
	br.logger.Info("once run finished",
		slog.Int("issues", res.Issues),
		slog.Int("not_succeeded", len(res.NotSucceeded)),
		slog.Int("not_run", res.NotRun),
		slog.Bool("interrupted", res.Interrupted),
		slog.Bool("poll_failed", res.PollFailed),
		slog.Int("exit_code", exitCode),
	)
	if br.onceResultPath != "" {
		if err := writeOnceResult(br.onceResultPath, res); err != nil {
			br.logger.Error("failed to write once result file", slog.Any("error", err))
		}
	}
	return exitCode
}

type onceResultFile struct {
	Issues []onceResultIssue `json:"issues"`
}

type onceResultIssue struct {
	Identifier string `json:"identifier"`
	Outcome    string `json:"outcome"`
}

// writeOnceResult replaces the file at path with the latest outcome of every
// issue in res.
func writeOnceResult(path string, res orchestrator.OnceResult) error {
	file := onceResultFile{Issues: make([]onceResultIssue, 0, len(res.Outcomes))}
	for _, recorded := range res.Outcomes {
		file.Issues = append(file.Issues, onceResultIssue{
			Identifier: recorded.Identifier,
			Outcome:    string(recorded.Outcome),
		})
	}
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}
