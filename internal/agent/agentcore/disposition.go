package agentcore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/sortie-ai/sortie/internal/agent/procutil"
	"github.com/sortie-ai/sortie/internal/agent/sshutil"
	"github.com/sortie-ai/sortie/internal/domain"
)

// zeroWorkMessageStem is the shared diagnostic stem every adapter's
// zero-work row uses, so an operator can grep one string across the whole
// agent family.
const zeroWorkMessageStem = "agent exited without producing output"

// workUnobservableMessage is the fixed message for the row selected when
// an adapter reported no work evidence at all. Unlike zeroWorkMessageStem
// it carries no WorkDetail suffix, because there is no signal name to
// report: the adapter constructed no observer.
const workUnobservableMessage = "agent exited with no result and this kind offers no output signal"

// turnInputRequiredMessageStem is the shared diagnostic stem every
// adapter's human-input-required row uses, so an operator can grep one
// string across the whole agent family.
const turnInputRequiredMessageStem = "agent asked for a decision only a person can make"

// incompleteMessageStem is the shared diagnostic stem every adapter's
// incomplete-turn row uses, so an operator can grep one string across the
// whole agent family.
const incompleteMessageStem = "agent stopped without reporting the task complete"

// TerminalReport is the adapter-normalized end-of-turn report for one turn:
// what the runtime said about the outcome, or what the adapter determined
// when it aborted the turn itself.
type TerminalReport uint8

const (
	// TerminalAbsent means neither the runtime nor the adapter has an
	// outcome to report, so the disposition rests on the process exit and
	// the work evidence.
	TerminalAbsent TerminalReport = iota

	// TerminalSuccess means the runtime, or the adapter on its behalf,
	// reported that the turn completed successfully.
	TerminalSuccess

	// TerminalFailure means the runtime, or the adapter on its behalf,
	// reported that the turn ended in failure.
	TerminalFailure

	// TerminalCancelled means the orchestrator initiated the turn's
	// cancellation, through context cancellation or StopSession.
	TerminalCancelled

	// TerminalHumanInputRequired means the runtime asked for a decision
	// only a person could give and the shared posture ends the attempt.
	// An adapter reports it after classifying the request; it never
	// decides the consequence itself.
	TerminalHumanInputRequired

	// TerminalIncomplete means the runtime ended the turn without the
	// task-completion report its own protocol defines, so the turn
	// stopped short of the work it was given. An adapter whose runtime
	// publishes no such report MUST NOT report this value.
	TerminalIncomplete
)

// WorkReport is the adapter-normalized evidence that the model produced
// something during this turn.
type WorkReport uint8

const (
	// WorkUnobservable means the runtime exposes no per-turn work signal
	// the adapter can read.
	WorkUnobservable WorkReport = iota

	// WorkAbsent means the adapter observed a per-turn work signal and it
	// reported nothing produced.
	WorkAbsent

	// WorkPresent means the adapter observed a per-turn work signal and it
	// reported something produced.
	WorkPresent
)

// TokenLimitMessage is the message of a turn that a token limit ended.
const TokenLimitMessage = "turn token limit reached"

// TurnEvidence is everything the shared decision needs to know about how
// one turn ended. Adapters populate it from their own wire format; it has
// no adapter-shaped field, so an adapter that cannot express its situation
// in these fields has found a gap in the shared contract rather than a
// reason to decide the disposition itself.
type TurnEvidence struct {
	// Terminal is the runtime's end-of-turn report, or the adapter's own
	// determination when it aborted the turn. An adapter MUST NOT report
	// TerminalSuccess or TerminalFailure for a turn whose runtime produced
	// no end-of-turn report and whose process exited 0; that combination
	// belongs to the rows keyed on ExitObserved, ExitCode, and Work. An
	// adapter MUST report TerminalIncomplete only when its runtime
	// publishes a task-completion report and the turn ended without one.
	Terminal TerminalReport

	// TerminalErrorKind classifies a TerminalFailure. Ignored for every
	// other Terminal value. The zero value selects domain.ErrTurnFailed.
	TerminalErrorKind domain.AgentErrorKind

	// UsageLimit carries the refusal's reset instant and model scope. It
	// is read only when TerminalErrorKind is domain.ErrUsageLimit; nil
	// then means the runtime reported neither.
	UsageLimit *domain.UsageLimit

	// TerminalMessage describes the outcome in the runtime's own words, or
	// in the adapter's when the adapter ended the turn. Carried onto both
	// the emitted event and the returned error for a cancelled, failed,
	// successful, or human-input-required terminal report. May be empty.
	//
	// On the human-input-required report and the incomplete report
	// alone, the field is appended after the shared message stem rather
	// than used as the whole message, and it MUST be a compile-time
	// constant string that never interpolates stderr, stdout, a file
	// path, or any other runtime value, for the same reason WorkDetail
	// must be.
	TerminalMessage string

	// Cause is the underlying Go error the adapter recovered, copied onto
	// domain.AgentError.Err so the unwrap chain survives. Nil when the
	// adapter has no underlying error.
	Cause error

	// ExitObserved reports whether this turn had its own process exit to
	// observe. False for adapters whose subprocess outlives the turn.
	ExitObserved bool

	// ExitCode is the turn's process exit code. Meaningful only when
	// ExitObserved is true.
	ExitCode int

	// WaitErr is the turn's own wait error, nil for exit 0. It becomes
	// the Err of the non-zero-exit row's error, so an exit by a signal
	// names the signal. Meaningful only when ExitObserved is true.
	WaitErr error

	// Work is the per-turn work evidence. Consulted only when the runtime
	// reported no terminal outcome.
	Work WorkReport

	// WorkDetail names the signal the adapter looked for and did not find,
	// for the operator's benefit. Appended to both messages of the
	// zero-work row. May be empty. MUST be a compile-time constant string;
	// it MUST NOT interpolate stderr, stdout, a file path, or any other
	// runtime value.
	WorkDetail string

	// EarlyExit is the report for a turn whose runtime exited before
	// responding, built only by [EarlyExit.Report], else nil. Consulted
	// only when Terminal is TerminalAbsent and ExitObserved is true, and
	// only as a report this package itself built; any other value is
	// ignored and a later row decides.
	EarlyExit *domain.AgentError
}

// DispositionRow identifies the decision-table row that produced a
// TurnDisposition. It exists so a caller can attach a per-row side effect,
// and so a test can assert which rule fired, without re-deriving the
// decision.
type DispositionRow uint8

const (
	// RowTerminalCancelled is the row selected when Terminal is
	// TerminalCancelled.
	RowTerminalCancelled DispositionRow = iota + 1

	// RowTerminalFailure is the row selected when Terminal is
	// TerminalFailure.
	RowTerminalFailure

	// RowTerminalSuccess is the row selected when Terminal is
	// TerminalSuccess.
	RowTerminalSuccess

	// RowNoExitObserved is the row selected when Terminal is
	// TerminalAbsent and no process exit was observed.
	RowNoExitObserved

	// RowNonZeroExit is the row selected when Terminal is TerminalAbsent,
	// a process exit was observed, and the exit code is non-zero.
	RowNonZeroExit

	// RowZeroWork is the row selected when Terminal is TerminalAbsent, the
	// process exited 0, and Work is WorkAbsent.
	RowZeroWork

	// RowWorkPresent is the row selected when Terminal is TerminalAbsent,
	// the process exited 0, and Work is WorkPresent.
	RowWorkPresent

	// RowHumanInputRequired is the row selected when Terminal is
	// TerminalHumanInputRequired.
	RowHumanInputRequired

	// RowTerminalIncomplete is the row selected when Terminal is
	// TerminalIncomplete.
	RowTerminalIncomplete

	// RowWorkUnobservable is the row selected when Terminal is
	// TerminalAbsent, the process exited 0, and the adapter reported no
	// work evidence at all.
	RowWorkUnobservable

	// RowExitedBeforeOutput is the row selected when Terminal is
	// TerminalAbsent, a process exit was observed, and EarlyExit carries
	// a report this package itself built for a runtime that exited
	// before responding.
	RowExitedBeforeOutput
)

// TurnDisposition is the normalized outcome of one turn.
type TurnDisposition struct {
	// Row is the decision-table row that matched.
	Row DispositionRow

	// ExitReason is the normalized event type for the turn.
	ExitReason domain.AgentEventType

	// ErrorKind is empty when and only when ExitReason is
	// domain.EventTurnCompleted.
	ErrorKind domain.AgentErrorKind

	// EventMessage is the description carried on the emitted terminal
	// event. May be empty.
	EventMessage string

	// ErrorMessage is the description carried on the returned
	// domain.AgentError. Empty when and only when ErrorKind is empty.
	ErrorMessage string
}

// TurnMeta carries the per-turn values the finalizer copies onto the
// terminal event and the TurnResult without interpreting them.
type TurnMeta struct {
	// SessionID is the adapter's current session identifier.
	SessionID string

	// Usage is the session's run-cumulative token usage snapshot.
	Usage domain.TokenUsage

	// UsageByModel is Usage's per-model split, or nil.
	UsageByModel map[string]domain.TokenUsage

	// UsageMeasured reports whether the adapter has observed at least one
	// usage measurement for the session by the end of this turn.
	UsageMeasured bool

	// APIDurationMS is the LLM API response wait time in milliseconds for
	// this turn, or 0 when unavailable.
	APIDurationMS int64
}

// DecideTurn returns the normalized disposition for one agent turn. It is
// pure: no I/O, no logging, no emission, no state. Every TurnEvidence value
// maps to exactly one of eleven rows, evaluated in order and returned on the
// first match.
//
// A positive terminal report is authoritative: when Terminal is
// TerminalCancelled, TerminalFailure, or TerminalSuccess, DecideTurn does
// not consult Work. Work is consulted only to fill the gap left by a
// runtime that reported no terminal outcome and whose process exited 0.
func DecideTurn(ev TurnEvidence) TurnDisposition {
	switch ev.Terminal {
	case TerminalCancelled:
		message := ev.TerminalMessage
		if message == "" {
			message = "turn cancelled"
		}
		return TurnDisposition{
			Row:          RowTerminalCancelled,
			ExitReason:   domain.EventTurnCancelled,
			ErrorKind:    domain.ErrTurnCancelled,
			EventMessage: message,
			ErrorMessage: message,
		}
	case TerminalHumanInputRequired:
		message := turnInputRequiredMessageStem
		if ev.TerminalMessage != "" {
			message += ": " + ev.TerminalMessage
		}
		return TurnDisposition{
			Row:          RowHumanInputRequired,
			ExitReason:   domain.EventTurnInputRequired,
			ErrorKind:    domain.ErrTurnInputRequired,
			EventMessage: message,
			ErrorMessage: message,
		}
	case TerminalFailure:
		kind := ev.TerminalErrorKind
		if kind == "" {
			kind = domain.ErrTurnFailed
		}
		message := ev.TerminalMessage
		if message == "" {
			message = "turn failed"
		}
		return TurnDisposition{
			Row:          RowTerminalFailure,
			ExitReason:   domain.EventTurnFailed,
			ErrorKind:    kind,
			EventMessage: message,
			ErrorMessage: message,
		}
	case TerminalIncomplete:
		message := incompleteMessageStem
		if ev.TerminalMessage != "" {
			message += ": " + ev.TerminalMessage
		}
		return TurnDisposition{
			Row:          RowTerminalIncomplete,
			ExitReason:   domain.EventTurnFailed,
			ErrorKind:    domain.ErrTurnIncomplete,
			EventMessage: message,
			ErrorMessage: message,
		}
	case TerminalSuccess:
		return TurnDisposition{
			Row:          RowTerminalSuccess,
			ExitReason:   domain.EventTurnCompleted,
			EventMessage: ev.TerminalMessage,
		}
	}

	if !ev.ExitObserved {
		return TurnDisposition{
			Row:          RowNoExitObserved,
			ExitReason:   domain.EventTurnFailed,
			ErrorKind:    domain.ErrPortExit,
			EventMessage: "runtime reported no turn outcome",
			ErrorMessage: "runtime reported no turn outcome",
		}
	}

	if ev.EarlyExit != nil {
		var earlyExitErr *EarlyExitError
		if errors.As(ev.EarlyExit, &earlyExitErr) || errors.Is(ev.EarlyExit, sshutil.ErrConnectionFailed) {
			return TurnDisposition{
				Row:          RowExitedBeforeOutput,
				ExitReason:   domain.EventTurnFailed,
				ErrorKind:    ev.EarlyExit.Kind,
				EventMessage: ev.EarlyExit.Message,
				ErrorMessage: ev.EarlyExit.Message,
			}
		}
	}

	if ev.ExitCode != 0 {
		return TurnDisposition{
			Row:          RowNonZeroExit,
			ExitReason:   domain.EventTurnFailed,
			ErrorKind:    domain.ErrPortExit,
			EventMessage: "non-zero exit",
			ErrorMessage: fmt.Sprintf("exit code %d", ev.ExitCode),
		}
	}

	switch ev.Work {
	case WorkAbsent:
		message := zeroWorkMessageStem
		if ev.WorkDetail != "" {
			message += ": " + ev.WorkDetail
		}
		return TurnDisposition{
			Row:          RowZeroWork,
			ExitReason:   domain.EventTurnFailed,
			ErrorKind:    domain.ErrTurnFailed,
			EventMessage: message,
			ErrorMessage: message,
		}
	case WorkUnobservable:
		return TurnDisposition{
			Row:          RowWorkUnobservable,
			ExitReason:   domain.EventTurnFailed,
			ErrorKind:    domain.ErrTurnFailed,
			EventMessage: workUnobservableMessage,
			ErrorMessage: workUnobservableMessage,
		}
	}

	return TurnDisposition{
		Row:        RowWorkPresent,
		ExitReason: domain.EventTurnCompleted,
	}
}

// FinalizeTurn applies DecideTurn to ev, emits the matching terminal event
// through emit, logs a warn message when the decision selects RowZeroWork,
// RowWorkUnobservable, RowHumanInputRequired, or RowTerminalIncomplete, and
// returns the paired TurnResult and error. The returned *domain.AgentError
// is nil if and only if the disposition is domain.EventTurnCompleted.
//
// spend is the turn's evidence for the shared spend rule: FinalizeTurn
// sets the result's SpendUnaccounted, SpendCoverable, and CoversSession
// from it and leaves Usage and UsageMeasured as meta carries them. The
// terminal event and the result carry the turn's reported amounts.
//
// FinalizeTurn panics when emit is nil. It substitutes slog.Default() when
// logger is nil. It is not idempotent, because it emits; callers MUST call
// it at most once per turn.
func FinalizeTurn(
	emit func(domain.AgentEvent),
	logger *slog.Logger,
	ev TurnEvidence,
	meta TurnMeta,
	spend TurnSpend,
) (domain.TurnResult, *domain.AgentError) {
	if emit == nil {
		panic("agentcore: FinalizeTurn: emit must be non-nil")
	}
	if logger == nil {
		logger = slog.Default()
	}

	disposition := DecideTurn(ev)

	emitTerminal := func(event domain.AgentEvent) {
		event.ReportedAmounts = spend.amounts
		emit(event)
	}

	switch disposition.ExitReason {
	case domain.EventTurnCompleted:
		EmitTurnCompleted(emitTerminal, disposition.EventMessage, meta.APIDurationMS, meta.Usage, meta.UsageByModel)
	case domain.EventTurnFailed:
		EmitTurnFailed(emitTerminal, disposition.EventMessage, meta.APIDurationMS, meta.Usage, meta.UsageByModel)
	case domain.EventTurnCancelled:
		EmitTurnCancelled(emitTerminal, disposition.EventMessage, meta.Usage, meta.UsageByModel)
	case domain.EventTurnInputRequired:
		EmitTurnInputRequired(emitTerminal, disposition.EventMessage, meta.Usage, meta.UsageByModel)
	}

	if disposition.Row == RowZeroWork {
		logger.Warn("agent exited without producing output, treating as failure")
	}
	if disposition.Row == RowWorkUnobservable {
		logger.Warn("agent exited with no result and this kind offers no output signal, treating as failure")
	}
	if disposition.Row == RowHumanInputRequired {
		logger.Warn("agent asked for a decision only a person can make, ending the attempt")
	}
	if disposition.Row == RowTerminalIncomplete {
		logger.Warn("agent stopped without reporting the task complete, treating as failure")
	}

	result := domain.TurnResult{
		SessionID:     meta.SessionID,
		Usage:         meta.Usage,
		UsageMeasured: meta.UsageMeasured,
		ExitReason:    disposition.ExitReason,
	}
	spend.applyTo(&result, disposition.ExitReason == domain.EventTurnCompleted)

	if disposition.ErrorKind == "" {
		return result, nil
	}
	if disposition.Row == RowExitedBeforeOutput {
		return result, ev.EarlyExit
	}
	cause := ev.Cause
	if disposition.Row == RowNonZeroExit {
		cause = ev.WaitErr
	}
	agentErr := &domain.AgentError{
		Kind:    disposition.ErrorKind,
		Message: disposition.ErrorMessage,
		Err:     cause,
	}
	if disposition.ErrorKind == domain.ErrUsageLimit {
		agentErr.UsageLimit = &domain.UsageLimit{}
		if ev.UsageLimit != nil {
			*agentErr.UsageLimit = *ev.UsageLimit
		}
	}
	return result, agentErr
}

// CancelledOutcome reports whether a turn's result and error say the
// turn was cancelled: the result's exit reason is a cancellation, err is
// a [domain.AgentError] of kind [domain.ErrTurnCancelled], or err matches
// [context.Canceled] or [context.DeadlineExceeded].
func CancelledOutcome(result domain.TurnResult, err error) bool {
	if result.ExitReason == domain.EventTurnCancelled {
		return true
	}
	if agentErr, ok := errors.AsType[*domain.AgentError](err); ok && agentErr.Kind == domain.ErrTurnCancelled {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// SessionStartCancelledError returns the cancellation a session start
// reports when its own context ended and a launch refused to start for
// it: a [domain.AgentError] of kind [domain.ErrTurnCancelled] whose cause
// is ctx's error. It returns nil unless startErr is a
// [procutil.StartError] with Cancelled set and ctx is done, so a launch
// bounded by a deadline of its own keeps its caller's report.
func SessionStartCancelledError(ctx context.Context, startErr error) *domain.AgentError {
	start, ok := errors.AsType[*procutil.StartError](startErr)
	if !ok || !start.Cancelled || ctx.Err() == nil {
		return nil
	}
	return &domain.AgentError{
		Kind:    domain.ErrTurnCancelled,
		Message: "session start cancelled",
		Err:     ctx.Err(),
	}
}
