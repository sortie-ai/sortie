package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/blockers"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/notify/route"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/workflow"
)

const (
	defaultServerPort = 7678
	defaultServerHost = "127.0.0.1"
)

// workflowValidate is the shared promotion-validation hook every
// [workflow.Manager] the program constructs wires through
// [workflow.WithValidateFunc]. It adds the server authentication and TLS keys,
// the access declaration, and the notification destination check to the
// orchestrator's own rules, so a reload with a wrong key, a destination that
// cannot be constructed, or a template that fails the template check is rejected
// and the previous configuration stays in force.
var workflowValidate workflow.ValidateFunc = func(cfg config.ServiceConfig) error {
	trackerMeta, _ := registry.Trackers.Meta(cfg.Tracker.Kind)
	if err := orchestrator.ValidateConfigForPromotion(cfg, trackerMeta); err != nil {
		return err
	}
	if _, err := resolveServerAuth(cfg.ExtensionSection("server")); err != nil {
		return err
	}
	if _, err := resolveServerTLS(cfg.ExtensionSection("server")); err != nil {
		return err
	}
	if _, err := resolveAccess(cfg); err != nil {
		return err
	}
	return route.CheckDestinations(cfg.Notifications.Backends, registry.Notifiers)
}

// workflowAdvisories is the shared advisory hook every [workflow.Manager]
// the program constructs wires through [workflow.WithAdvisoryFunc], so a
// workflow reaching a deprecated agent kind, an effort setting on a kind
// that forwards none, a rule that changes the model but keeps an inherited
// effort level, or a stage chain needing more runs than agent.max_sessions
// allows draws the same advisory on every load path. It also reports each
// deprecated notification setting the workflow relies on and each
// notification template that omits the agent's statement.
var workflowAdvisories workflow.AdvisoryFunc = func(cfg config.ServiceConfig) []config.Advisory {
	advisories := orchestrator.AgentKindDeprecations(cfg, registry.Agents.Meta)
	advisories = append(advisories, orchestrator.AgentKindEffortAdvisories(cfg, registry.Agents.Meta)...)
	advisories = append(advisories, orchestrator.DispatchRuleEffortAdvisories(cfg)...)
	advisories = append(advisories, orchestrator.StageChainAdvisories(cfg)...)
	advisories = append(advisories, route.Advisories(cfg)...)
	return append(advisories, route.TemplateAdvisories(cfg.Notifications.Backends, registry.Notifiers)...)
}

// A variable, so that a test can answer for a writer that is no terminal.
var isTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && isTerminalFile(f)
}

type bootParams struct {
	args   []string
	stdout io.Writer
	stderr io.Writer
}

type bootResult struct {
	logger          *slog.Logger
	cfg             config.ServiceConfig
	mgr             *workflow.Manager
	path            string
	preflightParams orchestrator.PreflightParams
	trackerAdapter  domain.TrackerAdapter
	blockerResolver orchestrator.BlockerResolver
	serverPort      int
	serverHost      string
	serverAuth      auth.Settings
	serverTLS       serverTLS
	access          *auth.Declaration // nil without an access declaration
	serverEnabled   bool
	portIsImplicit  bool
	dryRun          bool
	once            bool
	onceResultPath  string
	effectiveLevel  slog.Level
	effectiveFormat logging.Format
}

func boot(ctx context.Context, p bootParams) (bootResult, int) {
	action := interceptShortFlags(p.args)
	if action == "help" {
		printHelp(p.stdout)
		return bootResult{}, 0
	}
	if action == "version" {
		fmt.Fprint(p.stdout, versionBanner()) //nolint:errcheck // stdout write failure is unrecoverable
		return bootResult{}, 0
	}

	if len(p.args) > 0 && p.args[0] == "validate" {
		return bootResult{}, runValidate(ctx, p.args[1:], p.stdout, p.stderr)
	}
	if len(p.args) > 0 && p.args[0] == "stats" {
		return bootResult{}, runStats(ctx, p.args[1:], p.stdout, p.stderr)
	}
	if len(p.args) > 0 && p.args[0] == "admin" {
		return bootResult{}, runAdmin(ctx, p.args[1:], p.stdout, p.stderr)
	}
	if len(p.args) > 0 && p.args[0] == "mcp-server" {
		return bootResult{}, runMCPServer(ctx, p.args[1:], p.stdout, p.stderr)
	}

	fs := flag.NewFlagSet("sortie", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	logFormat := fs.String("log-format", "", `Log output format: "text", "json" (default "text")`)
	logLevel := fs.String("log-level", "", `Log verbosity: "debug", "info", "warn", "error" (default "info")`)
	dryRun := fs.Bool("dry-run", false, "Run one poll cycle without spawning agents or writing to the database, then exit")
	once := fs.Bool("once", false, "Poll once, finish the issues found, then exit")
	onceResult := fs.String("once-result", "", "With --once, write each issue's latest outcome to this JSON file")
	port := fs.Int("port", defaultServerPort, "HTTP server port (0 to disable)")
	host := fs.String("host", defaultServerHost, "HTTP server bind address (IP address)")
	envFile := fs.String("env-file", "", "Path to .env file for config overrides")
	showVersion := fs.Bool("version", false, "Print program's version information and quit")
	dumpVersion := fs.Bool("dumpversion", false, "Print the version of the program and don't do anything else")

	if err := fs.Parse(p.args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printHelp(p.stdout)
			return bootResult{}, 0
		}
		fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
		return bootResult{}, 1
	}

	if *dumpVersion {
		fmt.Fprintln(p.stdout, Version) //nolint:errcheck // stdout write failure is unrecoverable
		return bootResult{}, 0
	}
	if *showVersion {
		fmt.Fprint(p.stdout, versionBanner()) //nolint:errcheck // stdout write failure is unrecoverable
		return bootResult{}, 0
	}

	if *once && *dryRun {
		fmt.Fprintln(p.stderr, "sortie: --once and --dry-run cannot be used together") //nolint:errcheck // stderr write failure is unrecoverable
		return bootResult{}, 1
	}

	if *onceResult != "" && !*once {
		fmt.Fprintln(p.stderr, "sortie: --once-result requires --once") //nolint:errcheck // stderr write failure is unrecoverable
		return bootResult{}, 1
	}

	path, err := resolveWorkflowPath(fs.Args())
	if err != nil {
		fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
		return bootResult{}, 1
	}

	if *envFile != "" {
		config.SetDotEnvPath(*envFile)
		if abs, err := filepath.Abs(*envFile); err == nil {
			if err := os.Setenv("SORTIE_ENV_FILE", abs); err != nil {
				fmt.Fprintf(p.stderr, "sortie: setting SORTIE_ENV_FILE: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
				return bootResult{}, 1
			}
		}
	}

	var portFlagSet, hostFlagSet, logLevelSet, logFormatSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "port":
			portFlagSet = true
		case "host":
			hostFlagSet = true
		case "log-level":
			logLevelSet = true
		case "log-format":
			logFormatSet = true
		}
	})

	effectiveLevel := slog.LevelInfo
	if logLevelSet {
		lvl, err := logging.ParseLevel(*logLevel)
		if err != nil {
			fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
			return bootResult{}, 1
		}
		effectiveLevel = lvl
	}
	effectiveFormat := logging.FormatText
	if logFormatSet {
		parsedFmt, err := logging.ParseFormat(*logFormat)
		if err != nil {
			fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
			return bootResult{}, 1
		}
		effectiveFormat = parsedFmt
	}
	logger := logging.Setup(p.stderr, effectiveLevel, effectiveFormat)
	redact.AddEnviron(os.Environ())

	mgr, err := workflow.NewManager(path, logger,
		workflow.WithValidateFunc(workflowValidate),
		workflow.WithAgentKindProbe(registry.Agents.Has),
		workflow.WithRetiredAgents(registry.RetiredAgentOf),
		workflow.WithLiteralSettings(registry.LiteralSettingsOf),
		workflow.WithAdvisoryFunc(workflowAdvisories))
	if err != nil {
		fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
		return bootResult{}, 1
	}
	if err := mgr.Start(ctx); err != nil {
		fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
		return bootResult{}, 1
	}
	mgrStarted := true
	defer func() {
		if mgrStarted {
			mgr.Stop()
		}
	}()

	preflightParams := orchestrator.PreflightParams{
		ReloadWorkflow:  mgr.Reload,
		ConfigFunc:      mgr.Config,
		TrackerRegistry: registry.Trackers,
		AgentRegistry:   registry.Agents,
		RatesFunc:       mgr.Rates,
	}
	validation := orchestrator.ValidateDispatchConfig(preflightParams)
	if !validation.OK() {
		logger.Error("dispatch preflight failed", slog.Any("error", validation))
		return bootResult{}, 1
	}

	cfg := mgr.Config()

	var needResetup bool
	if !logLevelSet {
		lvl, err := resolveLogLevel("", false, cfg.ExtensionSection("logging"))
		if err != nil {
			fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
			return bootResult{}, 1
		}
		if lvl != slog.LevelInfo {
			effectiveLevel = lvl
			needResetup = true
		}
	}
	if !logFormatSet {
		resolvedFmt, err := resolveLogFormat("", false, cfg.ExtensionSection("logging"))
		if err != nil {
			fmt.Fprintf(p.stderr, "sortie: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
			return bootResult{}, 1
		}
		if resolvedFmt != logging.FormatText {
			effectiveFormat = resolvedFmt
			needResetup = true
		}
	}
	if needResetup {
		logger = logging.Setup(p.stderr, effectiveLevel, effectiveFormat)
		redact.AddEnviron(os.Environ())
		mgr.SetLogger(logger)
	}

	serverPort, serverEnabled, portErr := resolveServerPort(*port, portFlagSet, cfg.ExtensionSection("server"))
	if portErr != nil {
		logger.Error("server port configuration error", slog.Any("error", portErr))
		return bootResult{}, 1
	}
	serverHost, hostErr := resolveServerHost(*host, hostFlagSet, cfg.ExtensionSection("server"))
	if hostErr != nil {
		logger.Error("server host configuration error", slog.Any("error", hostErr))
		return bootResult{}, 1
	}
	serverAuth, authErr := resolveServerAuth(cfg.ExtensionSection("server"))
	if authErr != nil {
		logger.Error("server authentication configuration error", slog.Any("error", authErr))
		return bootResult{}, 1
	}
	tlsFiles, tlsErr := resolveServerTLS(cfg.ExtensionSection("server"))
	if tlsErr != nil {
		logger.Error("server TLS configuration error", slog.Any("error", tlsErr))
		return bootResult{}, 1
	}
	access, accessErr := resolveAccess(cfg)
	if accessErr != nil {
		logger.Error("access configuration error", slog.Any("error", accessErr))
		return bootResult{}, 1
	}

	trackerCtor, err := registry.Trackers.Get(cfg.Tracker.Kind)
	if err != nil {
		logger.Error("unknown tracker kind", slog.String("kind", cfg.Tracker.Kind), slog.Any("error", err))
		return bootResult{}, 1
	}
	trackerCfgMap := trackerConfigMap(cfg.Tracker)
	trackerCfgMap["user_agent"] = "sortie/" + Version
	config.MergeAdapterExtensions(trackerCfgMap, cfg, cfg.Tracker.Kind)
	trackerAdapter, err := trackerCtor(trackerCfgMap)
	if err != nil {
		logger.Error("failed to construct tracker adapter", slog.Any("error", err))
		return bootResult{}, 1
	}
	trackerAdapter.SetTrackerStates(func() domain.TrackerStates {
		current := mgr.Config()
		return domain.TrackerStates{
			Active:      current.Tracker.ActiveStates,
			Terminal:    current.Tracker.TerminalStates,
			Handoff:     current.Tracker.HandoffState,
			InProgress:  current.Tracker.InProgressState,
			OrderLabels: current.Dispatch.WrittenLabelNames(),
		}
	})

	trackerMeta, _ := registry.Trackers.Meta(cfg.Tracker.Kind)
	resolver := blockers.NewResolver(trackerAdapter, trackerMeta.BlockerSource, logger)

	// resolver is a *blockers.Resolver; assign it into the interface
	// field only through this typed variable so a nil resolver stays a
	// nil BlockerResolver interface value rather than a non-nil
	// interface wrapping a nil pointer.
	var blockerResolver orchestrator.BlockerResolver
	if resolver != nil {
		blockerResolver = resolver
	}

	// Transfer ownership of mgr to the caller; suppress the deferred Stop.
	mgrStarted = false

	return bootResult{
		logger:          logger,
		cfg:             cfg,
		mgr:             mgr,
		path:            path,
		preflightParams: preflightParams,
		trackerAdapter:  trackerAdapter,
		blockerResolver: blockerResolver,
		serverPort:      serverPort,
		serverHost:      serverHost,
		serverAuth:      serverAuth,
		serverTLS:       tlsFiles,
		access:          access,
		serverEnabled:   serverEnabled,
		portIsImplicit:  !portFlagSet && !hasServerPortExtension(cfg.ExtensionSection("server")),
		dryRun:          *dryRun,
		once:            *once,
		onceResultPath:  *onceResult,
		effectiveLevel:  effectiveLevel,
		effectiveFormat: effectiveFormat,
	}, 0
}
