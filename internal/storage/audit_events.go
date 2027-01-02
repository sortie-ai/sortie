package storage

import (
	"context"
	"time"
)

// Actions of an AuditEvent.
const (
	AuditPrincipalCreated        = "principal_created"
	AuditPrincipalDisabled       = "principal_disabled"
	AuditRoleBindingSaved        = "role_binding_saved"
	AuditRoleBindingDeleted      = "role_binding_deleted"
	AuditSingleUseTokenIssued    = "single_use_token_issued"
	AuditSingleUseTokenExchanged = "single_use_token_exchanged"
	AuditSignedIn                = "signed_in"
	AuditSignedOut               = "signed_out"
	AuditAPITokenCreated         = "api_token_created"
	AuditAPITokenRevoked         = "api_token_revoked"
	AuditAttentionAcknowledged   = "attention_acknowledged"
	AuditRetryRequested          = "retry_run_requested"
	AuditReactionCheckRequested  = "reaction_check_requested"
	AuditAuthModeChanged         = "auth_mode_changed"
	AuditAccessRevisionChanged   = "access_revision_changed"
	AuditPrincipalEnabled        = "principal_enabled"
	AuditAPITokenChanged         = "api_token_changed"
)

// AuditEvent is one action in the audit trail. Nothing changes or deletes it, so
// it has to make sense once the record it describes is gone. It holds no secret,
// no hash, no name, and no subject of an external identity.
type AuditEvent struct {
	At          time.Time
	Attribution // an empty Actor means that no caller acted
	Action      string
	PrincipalID string // principal acted on, or owner of the thing acted on
	ObjectID    string // scope of a role binding, public ID of an API token, or issue of an operator action
	Detail      string // role, purpose, authentication mode, access revision, reaction kind, or attention item kind
}

// RequestedActionStore records what a caller asked the event loop for. Each
// method commits everything or nothing and refuses an event without a time or
// an Actor.
type RequestedActionStore interface {
	// SaveRequestedRetry saves entry as [RetryEntryStore.SaveRetryEntry] does,
	// together with e.
	SaveRequestedRetry(ctx context.Context, entry RetryEntry, e AuditEvent) error
	// RecordRequest appends e for an action whose change no row holds.
	RecordRequest(ctx context.Context, e AuditEvent) error
}
