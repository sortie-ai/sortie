// Package server implements Sortie's embedded HTTP server for
// observability and operational control. Start with [New] to construct
// a server and [Server.ListenAndServe] to begin accepting connections.
package server

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/orchestrator"
	"github.com/sortie-ai/sortie/internal/pricing"
	"github.com/sortie-ai/sortie/internal/server/ui"
)

// SnapshotFunc returns the orchestrator's last published runtime state, with
// the time-derived fields computed at the call. It never blocks and is safe to
// call from any goroutine. The result shares slices and maps with other reads,
// so callers must not modify it.
type SnapshotFunc func() orchestrator.RuntimeSnapshotResult

// RefreshFunc signals the orchestrator to perform an immediate
// poll+reconciliation cycle. Returns true if the signal was accepted,
// false if it was coalesced (channel already has a pending signal).
type RefreshFunc func() bool

// RetryNowFunc makes the scheduled retry of the issue with the given
// identifier due now; ctx is the request's context and by is its caller.
type RetryNowFunc func(ctx context.Context, identifier string, by orchestrator.Caller) orchestrator.RetryNowResult

// AcknowledgeFunc records that a person has seen the attention item with the
// given ID; ctx is the request's context and by is its caller.
type AcknowledgeFunc func(ctx context.Context, itemID string, by orchestrator.Caller) orchestrator.AcknowledgeResult

// CheckNowFunc makes the next check of an issue's pending pull request
// reaction of the given kind due now; ctx is the request's context and by is
// its caller.
type CheckNowFunc func(ctx context.Context, identifier, kind string, by orchestrator.Caller) orchestrator.CheckNowResult

// RunEventsFunc returns a copy of a running run's retained events, oldest
// first, and false when no running run carries dispatchID.
type RunEventsFunc func(dispatchID string) ([]orchestrator.RunEvent, bool)

// RunEventsAfterFunc returns the events of a running run after cursor, and
// false when no running run carries dispatchID.
type RunEventsAfterFunc func(dispatchID string, cursor int64) (orchestrator.RunEventPage, bool)

// RunHistoryEntry is a server-layer view of a completed run attempt.
// Decoupled from persistence types to avoid leaking internal packages.
type RunHistoryEntry struct {
	// Identifier is the tracker-assigned issue identifier (e.g., "PROJ-123").
	Identifier string
	// DisplayID is the short display label that the JSON API reports.
	DisplayID string
	// Attempt is the one-based retry attempt number.
	Attempt int
	// Status is the terminal run outcome: "succeeded", "failed",
	// "cancelled", "ci_failed", "needs_person", "budget_stopped", or "usage_limited".
	Status string
	// WorkflowFile is the path to the workflow definition used.
	WorkflowFile string
	// StartedAt is the formatted start timestamp.
	StartedAt string
	// CompletedAt is the formatted completion timestamp.
	CompletedAt string
	// Error holds the error message when Status indicates failure.
	// Nil when no error occurred.
	Error *string
	// TurnsCompleted is the number of agent turns completed before exit.
	TurnsCompleted int
	// RuleName is the dispatch rule that routed the run; empty when none did.
	RuleName string
	// ChainID is the stage chain the run belongs to; empty for a run
	// recorded before chains existed.
	ChainID string
	// StagePrevious is the rule whose hop led to the run; empty when none
	// did.
	StagePrevious string
	// StageTarget is the rule the run's hop decision targeted; empty when
	// the run reached none.
	StageTarget string
	// StageResult is the result of the run's hop decision; empty when
	// StageTarget is.
	StageResult string
	// ID is the run's identifier in run history; it grows with every
	// recorded run and is the paging key.
	ID int64
	// IssueID is the tracker-assigned issue ID.
	IssueID string
	// IssueTitle is the title as recorded, unmasked.
	IssueTitle string
	// IssueURL is the tracker link as recorded, unmasked.
	IssueURL string
	// AgentKind is the agent adapter kind that ran the session.
	AgentKind string
	// ConfiguredModel is the model the dispatch rule configured.
	ConfiguredModel string
	// ConfiguredEffort is the reasoning effort the dispatch rule configured.
	ConfiguredEffort string
	// ReportedModel is the model the agent reported using.
	ReportedModel string
	// DispatchedAt is the dispatch timestamp as stored; empty when unrecorded.
	DispatchedAt string
	// Tokens holds the run's token figures; meaningful only when
	// TokensMeasured is true.
	Tokens domain.TokenUsage
	// TokensMeasured is false when the agent reported no usage.
	TokensMeasured bool
	// UsageCompleteness is "complete", "lower_bound", or "unmeasured".
	UsageCompleteness string
	// UsageProvenance lists the run's usage sources, live strategy first; nil
	// when the run was recorded before provenance was kept.
	UsageProvenance []UsagePair
	// VendorAmounts lists the amounts the run reported in a unit other than US
	// dollars; nil when the run was recorded before provenance was kept.
	VendorAmounts []VendorAmount
	// UnmeasuredCause is why the run has no token figure; empty unless
	// UsageCompleteness is "unmeasured".
	UnmeasuredCause string
	// UnmeasuredUnits lists the units the run reported, ascending; empty
	// unless UnmeasuredCause is "amounts_only".
	UnmeasuredUnits []string
	// EstimatedCostUSD and CostStatus are the cost recorded when the run
	// finished. CostStatus is empty when the run was recorded without one.
	EstimatedCostUSD *float64
	CostStatus       string
	// StagePreviousOutcome is the outcome of the run that led to this one.
	StagePreviousOutcome string
	// ReviewMetadata is the self-review JSON as recorded; nil when
	// self-review did not run.
	ReviewMetadata *string
	// Skills is the JSON array of the run's skill calls as recorded; nil when
	// the run recorded none.
	Skills *string
	// OriginRecorded is false for a run recorded before the origin fields
	// existed; Trigger, ReactionKind, SessionID, and SSHHost are then unknown.
	OriginRecorded bool
	// Trigger is what started the retry that dispatched the run; empty for
	// none, nil when the run's retry never stored it.
	Trigger *string
	// ReactionKind is the dispatching retry's reaction kind; empty for none.
	ReactionKind string
	// SessionID is the agent session the run used; empty when it started none.
	SessionID string
	// SSHHost is the SSH worker the run executed on; empty for a local run.
	SSHHost string
	// DispatchID keys the run's retained events: empty on the recorded CI
	// result, nil for a run recorded before the dispatch ID existed.
	DispatchID *string
	// DeclaredOutcome and AgentText are as stored, empty when none.
	// AgentText is masked when recorded and again by the server at serve time.
	DeclaredOutcome string
	AgentText       string
	// ModelUsage is the run's per-model spend ordered by model; empty when
	// the run recorded none.
	ModelUsage []RunModelUsage
}

// RunModelUsage is one model's part of a finished run's spend.
type RunModelUsage struct {
	// Model is the model name as recorded; empty when the agent reported none.
	Model string
	// Tokens.TotalTokens is InputTokens plus OutputTokens, as for a run.
	Tokens domain.TokenUsage
	// EstimatedCostUSD and CostStatus are the cost recorded for the part.
	// CostStatus is empty when the part was recorded without a price.
	EstimatedCostUSD *float64
	CostStatus       string
	// UnratedClasses names the token classes that had no rate; empty when
	// none did or when UnratedRecorded is false.
	UnratedClasses []string
	// UnratedRecorded is false for a part recorded without a price or priced
	// before the classes were recorded.
	UnratedRecorded bool
	// PriceSource names where the part's price came from; empty when none is
	// recorded.
	PriceSource string
}

// UsagePair is one source a run's usage was read from and the strategy that
// read it.
type UsagePair struct {
	Source, Strategy string
}

// VendorAmount is an amount a run reported in a unit other than US dollars.
// Model is empty when the source attributed it to no model.
type VendorAmount struct {
	Unit, Model string
	Amount      float64
	LowerBound  bool
}

// UnitAmount is the sum of one unit's amounts over an issue's runs.
type UnitAmount struct {
	Unit       string
	Amount     float64
	LowerBound bool
}

// IssueProvenance is what an issue's recorded runs say about the origin of
// their figures. UnmeasuredCause is empty when no run is unmeasured, and
// AgentPricedUSD is nil when no share was priced from an agent-reported
// amount. AgentPricedModels holds an empty name for an unknown model.
type IssueProvenance struct {
	UnmeasuredCause   string
	UnmeasuredUnits   []string
	VendorAmounts     []UnitAmount
	AgentPricedUSD    *float64
	AgentPricedModels []string
}

// RunHistoryQuery selects completed runs; a zero field matches every run.
type RunHistoryQuery struct {
	IssueID, Identifier, Status, StageTarget string
	// RuleName nil matches every run; a pointer to "" selects the runs that
	// record no rule name.
	RuleName *string
	// Since keeps runs completed at or after it.
	Since *time.Time
	// Until keeps runs completed before it.
	Until *time.Time
	// EndedSince keeps runs of issues whose outcome was observed at or after it.
	EndedSince *time.Time
	// EndedUntil keeps runs of issues whose outcome was observed before it.
	EndedUntil *time.Time
	// HasDispatchID keeps runs whose dispatch ID is a non-empty string.
	HasDispatchID bool
	// BeforeID keeps runs recorded before this run ID; 0 starts at the newest.
	BeforeID int64
	// Limit is the most runs returned.
	Limit int
}

// IssueGroupQuery selects the issues of run history by issue; a zero field
// matches every run.
type IssueGroupQuery struct {
	// IssueKey keeps the issues with a run whose identifier or display
	// identifier equals it.
	IssueKey, Status, StageTarget string
	// Search keeps the issues with a run that holds each of its words, as
	// letters in order, in its identifier, display identifier, or title,
	// ignoring letter case.
	Search string
	// Text keeps the issues with a run where one of those three contains it
	// as a whole, ignoring letter case. With Search set, the same run must
	// meet both.
	Text string
	// RuleName nil matches every run; a pointer to "" selects the runs that
	// record no rule name.
	RuleName *string
	// BeforeID continues after the group whose newest matching run has this
	// ID; 0 starts at the newest group.
	BeforeID int64
	// Limit is the most groups returned.
	Limit int
}

// IssueGroupKey is one issue with a matching run and the ID of its newest
// matching run.
type IssueGroupKey struct {
	IssueID     string
	NewestRunID int64
}

// IssueOutcome is how an issue's latest work ended, as the orchestrator
// observed it. State is empty for a merged outcome; MergeReactionKind,
// PRNumber, and PRRepository are set only for a merged outcome. The Checks
// fields are set only for a handoff that ended a handoff hold.
type IssueOutcome struct {
	// Kind is "handed_off", "merged", or "terminal".
	Kind string
	// ObservedAt is when the outcome was observed, as stored.
	ObservedAt string
	// State is the tracker state a handoff wrote or a terminal read found,
	// unmasked.
	State string
	// MergeReactionKind is the reaction kind that observed the merge.
	MergeReactionKind string
	// PRNumber is the merged pull request number.
	PRNumber int
	// PRRepository is the merged pull request's owner/repo, unmasked.
	PRRepository string
	ChecksReason string
	ChecksCommit string
	// ChecksNamed is not masked.
	ChecksNamed []string
	// ChecksText is not masked.
	ChecksText       string
	ChecksNeedPerson bool
}

// PassRef names one pass of one issue and when its first run was dispatched.
type PassRef struct {
	IssueID      string
	ChainID      string
	DispatchedAt time.Time // zero for an undated pass
}

// PassKey keys a pass in a PassActivities result.
type PassKey struct {
	IssueID string
	ChainID string
}

// KindActivity sums what one reaction kind recorded in one pass.
type KindActivity struct {
	Watched       bool
	Continuations int
	Acted         bool // an action row exists
	Escalated     bool
}

// PassActivity is what the reactions recorded in one pass. Recorded is false
// for a pass without a chain identifier or a dispatch time, or dispatched
// before reaction activity was first recorded; Kinds is then empty.
type PassActivity struct {
	Recorded bool
	Kinds    map[string]KindActivity // keyed by reaction kind
}

// IssueRunTotals is one issue's spend over all of its runs.
type IssueRunTotals struct {
	// Usage counts runs and prices spend per agent kind.
	Usage orchestrator.SnapshotIssueUsage
	// Tokens sums each token class over the measured runs.
	Tokens domain.TokenUsage
	// Provenance is what the runs say about the origin of the figures above.
	Provenance IssueProvenance
}

// RunHistoryReader reads persisted run history. Runs come newest first, and
// an implementation is safe for concurrent use.
type RunHistoryReader interface {
	QueryRuns(ctx context.Context, q RunHistoryQuery) ([]RunHistoryEntry, error)
	// QueryIssueGroups returns the issues whose runs match q, ordered by their
	// newest matching run, newest first.
	QueryIssueGroups(ctx context.Context, q IssueGroupQuery) ([]IssueGroupKey, error)
	IssueTotals(ctx context.Context, issueID string) (IssueRunTotals, error)
	// IssueOutcomes returns the outcome of each listed issue that has one,
	// keyed by issue ID.
	IssueOutcomes(ctx context.Context, issueIDs []string) (map[string]IssueOutcome, error)
	// PassActivities returns what the reactions recorded in each listed
	// pass, keyed by issue and chain. A listed pass without records maps to
	// a PassActivity with no Kinds.
	PassActivities(ctx context.Context, passes []PassRef) (map[PassKey]PassActivity, error)
	// RunEvents returns one run's stored events ascending by seq: all when
	// newest is 0, else the newest up to newest. It returns an empty non-nil
	// slice when the run has none, and an error for a row that does not
	// decode.
	RunEvents(ctx context.Context, dispatchID string, newest int) ([]orchestrator.RunEvent, error)
}

// DBPingFunc checks whether the SQLite database is accessible.
// Returns nil on success, an error on failure. Called on each
// GET /readyz request.
type DBPingFunc func(ctx context.Context) error

// Params holds construction-time dependencies for [New].
type Params struct {
	// Auth resolves the caller of every request. Required.
	Auth *auth.Chain

	// Accounts carries out sign-in, the administration of users, service
	// accounts, and API tokens, and setup. When nil, the routes under
	// /api/v1/auth/, /api/v1/users, /api/v1/service-accounts, and /host/ are
	// not registered.
	Accounts *auth.Accounts

	// SnapshotFn returns the current runtime state. Called on each
	// GET /api/v1/state, GET /api/v1/runs/issues, and
	// GET /api/v1/{identifier}.
	SnapshotFn SnapshotFunc

	// WorkflowShapeFn returns the effective workflow shape. Called on
	// each GET /api/v1/state; nil omits config.
	WorkflowShapeFn func() orchestrator.WorkflowShape

	// HealthFn returns the health of Sortie's own checks. Called on each
	// GET /api/v1/state; nil omits health.
	HealthFn func() orchestrator.SnapshotHealth

	// RefreshFn signals an immediate poll+reconciliation cycle.
	// Called on POST /api/v1/refresh.
	RefreshFn RefreshFunc

	// RetryNowFn makes an issue's scheduled retry due now. Called on
	// POST /api/v1/retries/{identifier}/run; nil answers 503.
	RetryNowFn RetryNowFunc

	// AcknowledgeFn records that a person has seen an attention item. Called
	// on POST /api/v1/attention/{id}/acknowledge; nil answers 503.
	AcknowledgeFn AcknowledgeFunc

	// CheckNowFn makes the next check of a pending pull request reaction due
	// now. Called on POST /api/v1/reactions/{identifier}/{kind}/check; nil
	// answers 503.
	CheckNowFn CheckNowFunc

	// Logger is the structured logger for request and error logging.
	Logger *slog.Logger

	// Addr is the TCP address to listen on (e.g. "127.0.0.1:8080").
	Addr string

	// GetCertificate answers each TLS handshake. When set, Serve speaks TLS
	// alone. ServeHost never does.
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)

	// Version is the build version string that the JSON API reports.
	Version string

	// StartedAt is the time the process started, used to compute
	// uptime in the JSON API.
	StartedAt time.Time

	// MetricsRegistry is an optional Prometheus registry for the
	// /metrics endpoint. When non-nil, New registers a handler at
	// GET /metrics that serves the Prometheus text exposition format.
	// Obtain via [PromMetrics.Registry]. When nil, /metrics is
	// not registered.
	MetricsRegistry *prometheus.Registry

	// DBPingFn checks database accessibility for /readyz.
	// When nil, the database check always reports "pass".
	DBPingFn DBPingFunc

	// PreflightFn returns the result of the most recent dispatch
	// preflight validation. Called on each GET /readyz request.
	// When nil, the preflight check always reports "pass".
	PreflightFn func() bool

	// WorkflowLoadedFn returns whether the workflow file has been
	// successfully loaded at least once. Called on each GET /readyz.
	// When nil, the workflow check always reports "pass".
	WorkflowLoadedFn func() bool

	// RunHistory reads persisted run history. When nil, GET /api/v1/runs
	// answers 503, GET /api/v1/{identifier} serves live detail with a null
	// history.
	RunHistory RunHistoryReader

	// RunEventsFn returns a running run's retained events. When nil, the
	// run-events route and recent_events serve running runs from the store
	// only, which holds none.
	RunEventsFn RunEventsFunc

	// RunEventsAfterFn reads running runs for the change stream. When nil,
	// the stream reads every run from the store only.
	RunEventsAfterFn RunEventsAfterFunc

	// Stats computes the run statistics report. Called on each
	// GET /api/v1/stats; nil answers 503.
	Stats StatsFunc

	// StatsSpan computes the report of one stretch of time. Called on each
	// GET /api/v1/stats/span; nil answers 503.
	StatsSpan SpanFunc

	// ModelUse lists the agent kind and model pairs with a recorded run.
	// Called on each GET /api/v1/prices; nil answers 503.
	ModelUse ModelUseFunc

	// ConfiguredModelsFn lists the agent kind and model pairs the workflow
	// configures. When nil, GET /api/v1/prices lists only models with a
	// recorded run.
	ConfiguredModelsFn func() []orchestrator.ConfiguredModel

	// RatesFn returns the rates the next recorded run gets. When nil,
	// GET /api/v1/prices serves every model unpriced and the fetched and
	// embedded tables off.
	RatesFn func() *pricing.Rates

	// PriceDownloads reports the state of the price table downloads. When
	// nil, GET /api/v1/prices reads an enabled download as not loaded.
	PriceDownloads *pricing.Downloader

	// WorkflowLoadFn returns when the latest workflow load ended and its
	// error, nil when it succeeded. When nil, GET /api/v1/prices reports no
	// load failure.
	WorkflowLoadFn func() (endedAt time.Time, err error)

	// MaskErrorFn masks an error text before GET /api/v1/prices serves it.
	// When nil, the route serves no error text.
	MaskErrorFn func(string) string
}

// Server is the embedded HTTP server for the JSON API, the dashboard
// application's assets, and metrics endpoints. Every route states the access
// it requires of its caller. Construct via [New]. Safe for concurrent use
// after construction.
type Server struct {
	httpServer      *http.Server
	mux             *http.ServeMux
	access          map[string]auth.Access // keyed by mux pattern; written only by [Server.handle]
	chain           *auth.Chain
	accounts        *auth.Accounts
	handler         http.Handler
	logger          *slog.Logger
	snapshotFn      SnapshotFunc
	refreshFn       RefreshFunc
	retryNowFn      RetryNowFunc
	acknowledgeFn   AcknowledgeFunc
	checkNowFn      CheckNowFunc
	workflowShapeFn func() orchestrator.WorkflowShape
	healthFn        func() orchestrator.SnapshotHealth
	version         string
	startedAt       time.Time

	drainingFlag     atomic.Bool
	dbPingFn         DBPingFunc
	preflightFn      func() bool
	workflowLoadedFn func() bool
	runHistory       RunHistoryReader
	runEventsFn      RunEventsFunc
	runEventsAfterFn RunEventsAfterFunc
	stats            StatsFunc
	statsSpan        SpanFunc

	modelUse           ModelUseFunc
	configuredModelsFn func() []orchestrator.ConfiguredModel
	ratesFn            func() *pricing.Rates
	priceDownloads     *pricing.Downloader
	workflowLoadFn     func() (time.Time, error)
	maskErrorFn        func(string) string

	changes *changeFeed
	timing  streamTiming

	// [http.Server.TLSConfig] cannot answer this, because net/http fills it in
	// when either listener starts to serve.
	servesTLS bool
}

// Compile-time assertion: Server satisfies orchestrator.Observer.
var _ orchestrator.Observer = (*Server)(nil)

// New creates a [Server] with all API routes registered on an internal
// [http.ServeMux]. The server refuses a state-changing request that a page on
// another origin sent, then a caller that [Params.Auth] does not admit to the
// route. It panics when SnapshotFn, RefreshFn, or Auth is nil. Does not start
// listening; call [Server.ListenAndServe].
func New(params Params) *Server {
	if params.SnapshotFn == nil {
		panic("server.New: SnapshotFn must not be nil")
	}
	if params.RefreshFn == nil {
		panic("server.New: RefreshFn must not be nil")
	}
	if params.Auth == nil {
		panic("server.New: Auth must not be nil")
	}

	logger := params.Logger
	if logger == nil {
		logger = slog.Default()
	}

	s := &Server{
		mux:              http.NewServeMux(),
		access:           make(map[string]auth.Access),
		chain:            params.Auth,
		accounts:         params.Accounts,
		logger:           logger,
		snapshotFn:       params.SnapshotFn,
		refreshFn:        params.RefreshFn,
		retryNowFn:       params.RetryNowFn,
		acknowledgeFn:    params.AcknowledgeFn,
		checkNowFn:       params.CheckNowFn,
		workflowShapeFn:  params.WorkflowShapeFn,
		healthFn:         params.HealthFn,
		version:          params.Version,
		startedAt:        params.StartedAt,
		dbPingFn:         params.DBPingFn,
		preflightFn:      params.PreflightFn,
		workflowLoadedFn: params.WorkflowLoadedFn,
		runHistory:       params.RunHistory,
		runEventsFn:      params.RunEventsFn,
		runEventsAfterFn: params.RunEventsAfterFn,
		stats:            params.Stats,
		statsSpan:        params.StatsSpan,

		modelUse:           params.ModelUse,
		configuredModelsFn: params.ConfiguredModelsFn,
		ratesFn:            params.RatesFn,
		priceDownloads:     params.PriceDownloads,
		workflowLoadFn:     params.WorkflowLoadFn,
		maskErrorFn:        params.MaskErrorFn,
		changes:            newChangeFeed(),
		timing: streamTiming{
			heartbeat:      15 * time.Second,
			signalInterval: time.Second,
			frameDeadline:  2 * time.Second,
		},
	}

	// Method-specific pattern so non-GET methods receive the default
	// 405 response from Go's ServeMux.
	s.handle("GET /{$}", auth.AllowAnyone, handleRoot)
	s.handle("GET /favicon.ico", auth.AllowAnyone, handleFavicon)
	s.handle("GET /ui/", auth.AllowAnyone, ui.Handler().ServeHTTP)

	// Method-specific patterns ensure non-GET methods receive the
	// default 405 response from Go's ServeMux.
	s.handle("GET /livez", auth.AllowAnyone, s.handleLivez)
	s.handle("GET /readyz", auth.AllowAnyone, s.handleReadyz)

	// Method-agnostic patterns with internal method checking ensure
	// 405 responses use JSON error envelopes instead of the default
	// plain-text body from Go's ServeMux.
	s.handle("/api/v1/state", auth.RequireViewer, s.routeState)
	s.handle("/api/v1/runs", auth.RequireViewer, s.routeRuns)
	s.handle("/api/v1/runs/issues", auth.RequireViewer, s.routeIssueGroups)
	s.handle("/api/v1/runs/{dispatch_id}/events", auth.RequireViewer, s.routeRunEvents)
	s.handle("/api/v1/stats", auth.RequireViewer, s.routeStats)
	s.handle("/api/v1/stats/span", auth.RequireViewer, s.routeStatsSpan)
	s.handle("/api/v1/prices", auth.RequireViewer, s.routePrices)
	s.handle("/api/v1/refresh", auth.RequireOperator, s.routeRefresh)
	s.handle("/api/v1/retries/{identifier}/run", auth.RequireOperator, s.routeRetryNow)
	s.handle("/api/v1/attention/{id}/acknowledge", auth.RequireOperator, s.routeAcknowledge)
	s.handle("/api/v1/reactions/{identifier}/{kind}/check", auth.RequireOperator, s.routeCheckNow)
	s.handle(eventsPattern, auth.RequireViewer, s.routeEvents)
	s.handle("/api/v1/{identifier}", auth.RequireViewer, s.routeIssueDetail)

	if params.Accounts != nil {
		s.handleIdentityRoutes()
	}

	if params.MetricsRegistry != nil {
		s.handle("GET /metrics", auth.AllowAnyoneWhileOff, promhttp.InstrumentMetricHandler(
			params.MetricsRegistry,
			promhttp.HandlerFor(params.MetricsRegistry, promhttp.HandlerOpts{}),
		).ServeHTTP)
	}

	s.handler = s.guarded()

	s.httpServer = &http.Server{
		Addr:              params.Addr,
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		BaseContext:       baseContext,
		ErrorLog:          slog.NewLogLogger(serverErrorHandler{logger.Handler()}, slog.LevelInfo),
	}
	if params.GetCertificate != nil {
		s.servesTLS = true
		// Certificates stays empty, or a client that names no server gets its
		// first entry forever. The host socket may serve first, and without h2
		// net/http would then set up no HTTP/2 for either listener.
		s.httpServer.TLSConfig = &tls.Config{
			GetCertificate: params.GetCertificate,
			NextProtos:     []string{"h2", "http/1.1"},
		}
	}
	s.httpServer.RegisterOnShutdown(s.changes.close)

	return s
}

// handleIdentityRoutes registers what [New] and [HostHandler] both serve, so a
// command meets the same rules with and without a running server.
func (s *Server) handleIdentityRoutes() {
	s.handle(signInPattern, auth.AllowAnyone, s.routeSignIn)
	s.handle(exchangePattern, auth.AllowAnyone, s.routeExchange)
	s.handle("/api/v1/auth/sign-out", auth.RequireCredential, s.routeSignOut)
	s.handle("/api/v1/auth/tokens", auth.RequireSession, s.routeAPITokens(s.signedInTokenOwner))
	s.handle("/api/v1/auth/tokens/{token_id}/revoke", auth.RequireSession, s.routeAPITokenRevoke(s.signedInTokenOwner))
	s.handle("/api/v1/users", auth.RequireAdmin, s.routeUsers)
	s.handle("/api/v1/users/{id}/role", auth.RequireAdmin, s.routeUserRole)
	s.handle("/api/v1/users/{id}/invite", auth.RequireAdmin, s.routeUserInvite)
	s.handle("/api/v1/users/{id}/reset", auth.RequireAdmin, s.routeUserReset)
	s.handle("/api/v1/users/{id}/disable", auth.RequireAdmin, s.routeUserDisable)
	s.handle("/api/v1/service-accounts", auth.RequireAdmin, s.routeServiceAccounts)
	s.handle("/api/v1/service-accounts/{id}/role", auth.RequireAdmin, s.routeServiceAccountRole)
	s.handle("/api/v1/service-accounts/{id}/disable", auth.RequireAdmin, s.routeServiceAccountDisable)
	s.handle("/api/v1/service-accounts/{id}/tokens", auth.RequireAdmin, s.routeAPITokens(serviceAccountTokenOwner))
	s.handle("/api/v1/service-accounts/{id}/tokens/{token_id}/revoke", auth.RequireAdmin, s.routeAPITokenRevoke(serviceAccountTokenOwner))
	s.handle("/host/setup-link", auth.RequireHost, s.routeSetupLink)
	s.handle("/host/authentication/on", auth.RequireHost, s.routeAuthenticationOn)
	s.handle("/host/authentication/off", auth.RequireHost, s.routeAuthenticationOff)
	s.handle("/host/users/{id}/tokens", auth.RequireHost, s.routeAPITokens(userTokenOwner))
	s.handle("/host/users/{id}/tokens/{token_id}/revoke", auth.RequireHost, s.routeAPITokenRevoke(userTokenOwner))
}

func (s *Server) guarded() http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(s.crossOriginForbidden))
	return protection.Handler(http.HandlerFunc(s.gate))
}

// HostHandler returns a handler that serves the identity and host routes alone
// and resolves every request as the host. It is only for a caller that already
// controls the host, and must never be given a network listener. A nil logger
// means [slog.Default].
func HostHandler(chain *auth.Chain, accounts *auth.Accounts, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		mux:      http.NewServeMux(),
		access:   make(map[string]auth.Access),
		chain:    chain,
		accounts: accounts,
		logger:   logger,
		changes:  newChangeFeed(),
	}
	s.handleIdentityRoutes()
	handler := s.guarded()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(auth.WithHostPeer(r.Context())))
	})
}

// Private, so that only [Server.ServeHost] can mark a connection as the host's.
type hostListener struct{ net.Listener }

func baseContext(ln net.Listener) context.Context {
	if _, isHost := ln.(hostListener); isHost {
		return auth.WithHostPeer(context.Background())
	}
	return context.Background()
}

// Handler returns what the server serves, the cross-origin and access checks
// included.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// ListenAndServe starts the HTTP listener. Blocks until the server is
// shut down or an unrecoverable error occurs. Returns
// [http.ErrServerClosed] on graceful shutdown. It speaks TLS alone when
// [Params.GetCertificate] is set.
func (s *Server) ListenAndServe() error {
	if s.servesTLS {
		return s.httpServer.ListenAndServeTLS("", "")
	}
	return s.httpServer.ListenAndServe()
}

// Serve accepts connections on the provided [net.Listener]. Use this
// instead of [Server.ListenAndServe] when the listener is pre-bound
// (e.g. to discover the actual port for ephemeral port 0). It speaks TLS alone
// when [Params.GetCertificate] is set.
func (s *Server) Serve(ln net.Listener) error {
	if s.servesTLS {
		return s.httpServer.ServeTLS(ln, "", "")
	}
	return s.httpServer.Serve(ln)
}

// ServeHost accepts connections on ln and serves every one of them as the host,
// so ln must admit no caller but one who controls the host. It blocks as
// [Server.Serve] does, and [Server.Shutdown] closes both listeners.
func (s *Server) ServeHost(ln net.Listener) error {
	return s.httpServer.Serve(hostListener{ln})
}

// Shutdown gracefully shuts down the server without interrupting
// in-flight requests. Sets the draining flag as defense-in-depth
// before delegating to [http.Server.Shutdown]. Every open event stream
// ends as soon as shutdown begins, so its connection stops counting as
// active.
func (s *Server) Shutdown(ctx context.Context) error {
	s.drainingFlag.Store(true)
	return s.httpServer.Shutdown(ctx)
}

// SetDraining marks the server as draining. After this call, /livez
// and /readyz return 503. The listener remains open so K8s probes
// receive HTTP responses rather than connection refused. Safe to call
// from any goroutine.
func (s *Server) SetDraining() {
	s.drainingFlag.Store(true)
}

// OnStateChange satisfies [orchestrator.Observer] and tells every open event
// stream that something the API serves has changed. It performs no I/O,
// never blocks, and waits on nothing, so it is safe for concurrent use from
// any goroutine, before [Server.Serve] and after [Server.Shutdown].
func (s *Server) OnStateChange() {
	s.changes.publish()
}

// serverErrorHandler gives each line of [http.Server.ErrorLog] its level, which
// [slog.NewLogLogger] fixes for all of them.
type serverErrorHandler struct{ slog.Handler }

func (h serverErrorHandler) Handle(ctx context.Context, record slog.Record) error {
	// A TCP health check ends one handshake each time it connects.
	if strings.HasPrefix(record.Message, "http: TLS handshake error") {
		record.Level = slog.LevelDebug
		// The logger asked Enabled about its fixed level alone.
		if !h.Enabled(ctx, record.Level) {
			return nil
		}
	}
	return h.Handler.Handle(ctx, record)
}

func (h serverErrorHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return serverErrorHandler{h.Handler.WithAttrs(attrs)}
}

func (h serverErrorHandler) WithGroup(name string) slog.Handler {
	return serverErrorHandler{h.Handler.WithGroup(name)}
}

// handleRoot redirects to the dashboard application. The header is written
// directly because [http.Redirect] adds a body to GET responses, and the
// status is 302 so that browsers do not cache a redirect that may change.
func handleRoot(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Location", "/ui/")
	w.WriteHeader(http.StatusFound)
}
