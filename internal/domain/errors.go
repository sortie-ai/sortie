package domain

import (
	"errors"
	"fmt"
	"time"
)

// TrackerErrorKind enumerates the normalized error categories that
// tracker adapters map their native errors to. The orchestrator uses
// these categories to decide retry, skip, or fail behavior.
type TrackerErrorKind string

const (
	// ErrUnsupportedTrackerKind indicates the configured tracker kind
	// has no registered adapter.
	ErrUnsupportedTrackerKind TrackerErrorKind = "unsupported_tracker_kind"

	// ErrMissingTrackerAPIKey indicates the tracker API key is absent
	// after environment variable resolution.
	ErrMissingTrackerAPIKey TrackerErrorKind = "missing_tracker_api_key"

	// ErrMissingTrackerProject indicates the tracker project is absent
	// when required by the adapter.
	ErrMissingTrackerProject TrackerErrorKind = "missing_tracker_project"

	// ErrTrackerTransport indicates a network or transport failure.
	ErrTrackerTransport TrackerErrorKind = "tracker_transport_error"

	// ErrTrackerAuth indicates an authentication or authorization failure.
	ErrTrackerAuth TrackerErrorKind = "tracker_auth_error"

	// ErrTrackerAPI indicates a non-200 HTTP or API-level error that
	// may be transient (e.g. rate limiting, server errors).
	ErrTrackerAPI TrackerErrorKind = "tracker_api_error"

	// ErrTrackerNotFound indicates the requested resource does not exist
	// in the tracker (e.g. HTTP 404). Non-retryable.
	ErrTrackerNotFound TrackerErrorKind = "tracker_not_found"

	// ErrTrackerPayload indicates a malformed or unexpected response
	// structure from the tracker. A label write also returns it for a
	// blank label, a write the tracker rejects as invalid, and a write
	// the tracker acknowledges without applying.
	ErrTrackerPayload TrackerErrorKind = "tracker_payload_error"

	// ErrTrackerMissingCursor indicates a pagination integrity error
	// where the expected end cursor is absent.
	ErrTrackerMissingCursor TrackerErrorKind = "tracker_missing_end_cursor"
)

// TrackerError is a structured error returned by [TrackerAdapter]
// implementations. The Kind field enables the orchestrator to make
// category-based decisions (retry on transport, skip on auth, etc.)
// without inspecting error messages.
type TrackerError struct {
	// Kind is the normalized error category.
	Kind TrackerErrorKind

	// Message is an operator-friendly description of the failure.
	Message string

	// Err is the underlying error, if any.
	Err error

	// Status is the HTTP status code that produced this error, or 0
	// when the error did not come from an HTTP response.
	Status int
}

// Error returns a human-readable diagnostic including the error
// category and message.
func (e *TrackerError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("tracker: %s: %s: %v", e.Kind, e.Message, e.Err)
	}
	return fmt.Sprintf("tracker: %s: %s", e.Kind, e.Message)
}

// Unwrap returns the underlying error for use with [errors.Is] and
// [errors.As].
func (e *TrackerError) Unwrap() error {
	return e.Err
}

// IsNotFound reports whether err is a [*TrackerError] with Kind
// [ErrTrackerNotFound]. It unwraps the error chain, so it returns true
// even when the *TrackerError is wrapped by another error.
func IsNotFound(err error) bool {
	var te *TrackerError
	if !errors.As(err, &te) {
		return false
	}
	return te.Kind == ErrTrackerNotFound
}

// AgentErrorKind enumerates the normalized error categories that
// agent adapters map their native errors to. The orchestrator uses
// these categories to decide retry behavior.
type AgentErrorKind string

const (
	// ErrAgentNotFound indicates the configured agent command or
	// executable could not be located.
	ErrAgentNotFound AgentErrorKind = "agent_not_found"

	// ErrInvalidWorkspaceCwd indicates the workspace path provided to
	// the adapter is invalid or inaccessible.
	ErrInvalidWorkspaceCwd AgentErrorKind = "invalid_workspace_cwd"

	// ErrResponseTimeout indicates a request/response timeout during
	// startup or synchronous communication.
	ErrResponseTimeout AgentErrorKind = "response_timeout"

	// ErrTurnTimeout indicates the total turn duration exceeded the
	// configured turn_timeout_ms.
	ErrTurnTimeout AgentErrorKind = "turn_timeout"

	// ErrPortExit indicates the agent subprocess exited unexpectedly.
	ErrPortExit AgentErrorKind = "port_exit"

	// ErrResponseError indicates the agent returned a protocol-level
	// error response.
	ErrResponseError AgentErrorKind = "response_error"

	// ErrTurnFailed indicates the agent turn completed with a failure
	// status.
	ErrTurnFailed AgentErrorKind = "turn_failed"

	// ErrTurnCancelled indicates the agent turn was cancelled.
	ErrTurnCancelled AgentErrorKind = "turn_cancelled"

	// ErrTurnInputRequired indicates the agent requested user input,
	// which is a hard failure per policy.
	ErrTurnInputRequired AgentErrorKind = "turn_input_required"

	// ErrTurnIncomplete indicates the agent runtime ended the turn
	// without reporting the task complete, so the work stopped short.
	ErrTurnIncomplete AgentErrorKind = "turn_incomplete"

	// ErrTurnRefused indicates the agent declined to continue the
	// turn, and that the prompt and everything after it are excluded
	// from the next prompt, so a retry would resume a different
	// conversation.
	ErrTurnRefused AgentErrorKind = "turn_refused"

	// ErrTurnOutcomeUnknown indicates the runtime ended the turn with
	// an outcome this client could not interpret.
	ErrTurnOutcomeUnknown AgentErrorKind = "turn_outcome_unknown"

	// ErrTurnTokenLimit indicates the runtime ended the turn because a
	// token limit was reached. It is not retried, because Sortie cannot
	// know whether the next run fits, so a person decides.
	ErrTurnTokenLimit AgentErrorKind = "turn_token_limit"

	// ErrTurnRequestLimit indicates the runtime ended the turn because
	// its own budget for requests or turns within the session was
	// exhausted.
	ErrTurnRequestLimit AgentErrorKind = "turn_request_limit"

	// ErrCredentialUnverified indicates the runtime refused its
	// credential on any turn, or did not complete a
	// credential-verification request.
	ErrCredentialUnverified AgentErrorKind = "credential_unverified" //nolint:gosec // G101: an error-kind label, not a credential

	// ErrUsageLimit indicates the agent provider refused the turn
	// because an allowance of the account is exhausted. The error
	// carries a [UsageLimit].
	ErrUsageLimit AgentErrorKind = "usage_limit"
)

// UsageLimit is a provider usage-limit refusal in runtime-neutral form.
type UsageLimit struct {
	// ResetsAt is the UTC instant the runtime reported the exhausted
	// allowance reopens; zero when it reported none.
	ResetsAt time.Time

	// ModelOnly reports that the exhausted allowance covers only the
	// model the run used, not the account.
	ModelOnly bool

	// ShowsRequests reports that the runtime is known to show every
	// model request it makes in a turn, its own included, so a run with
	// no token figure and no unaccounted turn spent nothing.
	ShowsRequests bool
}

// AgentError is a structured error returned by [AgentAdapter]
// implementations. The Kind field enables the orchestrator to make
// category-based decisions (retry on timeout, fail on input required,
// etc.) without inspecting error messages.
type AgentError struct {
	// Kind is the normalized error category.
	Kind AgentErrorKind

	// Message is an operator-friendly description of the failure.
	Message string

	// Err is the underlying error, if any.
	Err error

	// UsageLimit is non-nil exactly when Kind is [ErrUsageLimit].
	UsageLimit *UsageLimit
}

// Error returns a human-readable diagnostic including the error
// category and message. The cause is left out when its text is the
// message, so a wrapper that restates its cause reads once.
func (e *AgentError) Error() string {
	if e.Err != nil && e.Err.Error() != e.Message {
		return fmt.Sprintf("agent: %s: %s: %v", e.Kind, e.Message, e.Err)
	}
	return fmt.Sprintf("agent: %s: %s", e.Kind, e.Message)
}

// Unwrap returns the underlying error for use with [errors.Is] and
// [errors.As].
func (e *AgentError) Unwrap() error {
	return e.Err
}

// BackoffStrategy classifies the recommended delay behavior when
// retrying after a specific error category.
type BackoffStrategy string

const (
	// BackoffNone indicates the error is not retryable. The orchestrator
	// should release the claim instead of scheduling a retry.
	BackoffNone BackoffStrategy = "none"

	// BackoffExponential indicates exponential-backoff retry using the
	// formula min(10000 * 2^(attempt-1), agent.max_retry_backoff_ms).
	BackoffExponential BackoffStrategy = "exponential"
)

// RetryClassification describes whether an error category is retryable
// and, if so, the recommended backoff strategy.
type RetryClassification struct {
	// Retryable is true when the error category represents a transient
	// or recoverable condition that may succeed on a subsequent attempt.
	Retryable bool

	// Backoff is the recommended delay strategy. Meaningful only when
	// Retryable is true; BackoffNone when Retryable is false.
	Backoff BackoffStrategy
}

// RetryClassification returns the default retry semantics for this
// tracker error kind. The orchestrator uses this to decide between
// exponential-backoff retry and releasing the claim.
func (k TrackerErrorKind) RetryClassification() RetryClassification {
	switch k {
	case ErrUnsupportedTrackerKind, ErrMissingTrackerAPIKey, ErrMissingTrackerProject:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTrackerAuth:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTrackerNotFound:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTrackerPayload:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTrackerTransport, ErrTrackerAPI, ErrTrackerMissingCursor:
		return RetryClassification{Retryable: true, Backoff: BackoffExponential}
	default:
		return RetryClassification{Retryable: true, Backoff: BackoffExponential}
	}
}

// LaunchFailure reports whether the agent could not be started on this host,
// so that every attempt fails until the setup is repaired.
func (k AgentErrorKind) LaunchFailure() bool {
	return k == ErrAgentNotFound || k == ErrInvalidWorkspaceCwd
}

// RetryClassification returns the default retry semantics for this
// agent error kind. The orchestrator uses this to decide between
// exponential-backoff retry and releasing the claim.
func (k AgentErrorKind) RetryClassification() RetryClassification {
	switch k {
	// Stall-induced cancellations are retried by the reconciliation path,
	// not by the generic retry classification. The exit handler for
	// cancelled workers should only perform bookkeeping.
	case ErrTurnCancelled:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTurnInputRequired:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTurnRefused, ErrTurnOutcomeUnknown:
		return RetryClassification{Backoff: BackoffNone}
	case ErrTurnTokenLimit:
		return RetryClassification{Backoff: BackoffNone}
	// A launch failure is retried so that the issue recovers on its own once
	// the host is repaired.
	case ErrAgentNotFound, ErrInvalidWorkspaceCwd, ErrResponseTimeout, ErrTurnTimeout, ErrPortExit, ErrResponseError, ErrTurnFailed, ErrTurnIncomplete, ErrTurnRequestLimit, ErrCredentialUnverified, ErrUsageLimit:
		return RetryClassification{Retryable: true, Backoff: BackoffExponential}
	default:
		return RetryClassification{Retryable: true, Backoff: BackoffExponential}
	}
}
