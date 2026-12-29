package storage

import "time"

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
)

// AuditEvent is one action in the audit trail. Nothing changes or deletes it, so
// it has to make sense once the record it describes is gone. It holds no secret,
// no hash, no name, and no subject of an external identity.
type AuditEvent struct {
	At          time.Time
	Attribution // an empty Actor means that no caller acted
	Action      string
	PrincipalID string // principal acted on, or owner of the thing acted on
	ObjectID    string // scope of a role binding, or public ID of an API token
	Detail      string // role or purpose
}
