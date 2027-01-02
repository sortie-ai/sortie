package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/storage"
)

// Declaration is the checked form of the access declaration. A nil one stands
// for a configuration without it.
type Declaration struct {
	Revision int64
	Accounts []DeclaredAccount
}

// DeclaredAccount is a service account that the declaration names.
type DeclaredAccount struct {
	Name   string
	Role   Role
	Tokens []DeclaredToken
}

// DeclaredToken names its secret by Variable or by File and never holds it.
type DeclaredToken struct {
	Name     string
	RoleCap  Role // zero for no cap
	Variable string
	File     string
}

// Variables returns the environment variables that hold a secret of d.
func (d *Declaration) Variables() []string {
	if d == nil {
		return nil
	}
	var names []string
	for _, account := range d.Accounts {
		for _, token := range account.Tokens {
			if token.Variable != "" {
				names = append(names, token.Variable)
			}
		}
	}
	return names
}

func (t DeclaredToken) source() string {
	if t.File != "" {
		return "file " + t.File
	}
	return "variable " + t.Variable
}

// ReconcileDeclaration brings the store in line with d and logs what it did. It
// returns an error for a secret that cannot be used, or a store error.
func ReconcileDeclaration(ctx context.Context, store storage.AccessStore, d *Declaration, logger *slog.Logger) error {
	var (
		before  storage.AccessState
		planned accessPlan
	)
	now := time.Now()
	after, err := store.ReconcileAccess(ctx, now, func(state storage.AccessState) (storage.AccessChanges, error) {
		before = state
		if d == nil || d.Revision < state.AccessRevision {
			return storage.AccessChanges{}, nil
		}
		// A block that is not applied must not need its secrets.
		hashes, err := resolve(d)
		if err != nil {
			return storage.AccessChanges{}, err
		}
		planned = plan(state, d, hashes, now)
		return planned.AccessChanges, nil
	})
	if err != nil {
		return fmt.Errorf("reconcile access declaration: %w", err)
	}

	switch {
	case d == nil:
		warnWithoutDeclaration(ctx, logger, before.Accounts)
	case d.Revision < before.AccessRevision:
		logger.WarnContext(ctx, "access declaration is older than the applied one and was not applied; "+
			"deploy the current declaration, or raise access.revision to replace it with this one",
			slog.Int64("revision", d.Revision),
			slog.Int64("applied_revision", before.AccessRevision))
	default:
		logPlan(ctx, logger, planned)
	}
	if after.Mode == storage.AuthModeOn && !after.HasAdministrator {
		logger.ErrorContext(ctx, "no administrator remains and authentication stays on; run sortie admin setup-link on the host",
			slog.Any("error", storage.ErrSetupRequired))
	}
	return nil
}

func warnWithoutDeclaration(ctx context.Context, logger *slog.Logger, accounts []storage.ServiceAccount) {
	var ids []string
	for _, account := range accounts {
		if account.Declared && account.DisabledAt.IsZero() {
			ids = append(ids, account.ID)
		}
	}
	if len(ids) > 0 {
		logger.WarnContext(ctx, "configuration has no access block, and declared service accounts stay enabled; "+
			"declare an empty list with allow_empty to disable them",
			slog.Any("principal_ids", ids))
	}
}

func logPlan(ctx context.Context, logger *slog.Logger, planned accessPlan) {
	for _, refused := range planned.refused {
		logger.WarnContext(ctx, "declared token value was refused because its token has ended; "+
			"deliver the current value or generate a new one",
			slog.String("setting", refused.setting),
			slog.String("token_id", refused.tokenID),
			slog.Time("ended_at", refused.endedAt),
			slog.Any("kept_token_ids", refused.keptIDs))
	}
	for _, issued := range planned.handIssued {
		logger.WarnContext(ctx, "declared service account has tokens that were issued by hand; declare or revoke them",
			slog.String("setting", issued.setting),
			slog.String("principal_id", issued.principalID),
			slog.Any("token_ids", issued.tokenIDs))
	}
	if len(planned.Events) == 0 {
		return
	}
	counts := make(map[string]int)
	for _, event := range planned.Events {
		counts[event.Action]++
	}
	attrs := []slog.Attr{slog.Int64("revision", planned.Revision)}
	for _, action := range slices.Sorted(maps.Keys(counts)) {
		attrs = append(attrs, slog.Int(action, counts[action]))
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "access declaration applied", attrs...)
}

func accountSetting(account int) string {
	return fmt.Sprintf("access.service_accounts[%d]", account)
}

func tokenSetting(account, token int) string {
	return fmt.Sprintf("%s.tokens[%d]", accountSetting(account), token)
}

// resolve returns the hash of each declared secret, by account and token in the
// order of d, or one error that holds every fault. No fault quotes a value.
func resolve(d *Declaration) ([][][sha256.Size]byte, error) {
	hashes := make([][][sha256.Size]byte, len(d.Accounts))
	holders := make(map[[sha256.Size]byte]string)
	var faults []error
	for i, account := range d.Accounts {
		hashes[i] = make([][sha256.Size]byte, len(account.Tokens))
		for j, token := range account.Tokens {
			setting := tokenSetting(i, j)
			value, err := readSecret(token)
			if err != nil {
				faults = append(faults, fmt.Errorf("%s: %w", setting, err))
				continue
			}
			redact.Add(setting, value)
			hashes[i][j] = sha256.Sum256([]byte(value))
			holder := setting + " (" + token.source() + ")"
			if earlier, taken := holders[hashes[i][j]]; taken {
				faults = append(faults, fmt.Errorf("%s and %s hold the same value", earlier, holder))
				continue
			}
			holders[hashes[i][j]] = holder
		}
	}
	if err := errors.Join(faults...); err != nil {
		return nil, err
	}
	return hashes, nil
}

func readSecret(token DeclaredToken) (string, error) {
	var text string
	if token.File != "" {
		content, err := os.ReadFile(token.File)
		if err != nil {
			return "", fmt.Errorf("read secret file: %w", err)
		}
		text = string(content)
	} else {
		var set bool
		if text, set = os.LookupEnv(token.Variable); !set {
			return "", fmt.Errorf("variable %s is not set", token.Variable)
		}
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("%s is empty", token.source())
	}
	if !wellFormedAPIToken(text) || !strings.HasPrefix(text, APITokenPrefix+"_") {
		return "", fmt.Errorf("%s does not hold a service account token, which starts with %s_ "+
			"and is what sortie admin token generate prints", token.source(), APITokenPrefix)
	}
	return text, nil
}

// accessPlan is what a declaration changes and what its log records say.
type accessPlan struct {
	storage.AccessChanges
	refused    []refusedValue
	handIssued []handIssuedTokens
}

type refusedValue struct {
	setting string
	account int
	tokenID string
	endedAt time.Time
	keptIDs []string // tokens of the account that stay because of a refused value
}

type handIssuedTokens struct {
	setting     string
	principalID string
	tokenIDs    []string
}

type planner struct {
	state    storage.AccessState
	block    *Declaration
	now      time.Time
	accounts []plannedAccount // in the order of block.Accounts
	kept     map[string]bool  // token IDs
	disabled map[string]bool  // principal IDs
	result   accessPlan
}

type plannedAccount struct {
	id         string
	storedRole Role   // zero for a new account
	refused    bool   // an entry carries the value of an ended token
	created    []bool // by token entry, whether it made a new token
	keptIDs    []string
}

// plan returns the changes that bring state in line with block. hashes are
// those of [resolve], and now is the time of the start.
func plan(state storage.AccessState, block *Declaration, hashes [][][sha256.Size]byte, now time.Time) accessPlan {
	p := &planner{
		state:    state,
		block:    block,
		now:      now,
		accounts: make([]plannedAccount, len(block.Accounts)),
		kept:     make(map[string]bool),
		disabled: make(map[string]bool),
	}
	p.result.Mode, p.result.Revision = state.Mode, state.AccessRevision

	p.raiseRevision()
	p.declareAccounts()
	p.declareTokens(hashes)
	p.keepTokensBesideRefusedValues()
	p.capHandIssuedTokens()
	p.disableRemovedAccounts()
	p.revokeRemovedTokens()
	p.turnModeOn()

	for i := range p.result.refused {
		p.result.refused[i].keptIDs = p.accounts[p.result.refused[i].account].keptIDs
	}
	return p.result
}

func (p *planner) record(action, principalID, objectID, detail string) {
	p.result.Events = append(p.result.Events, storage.AuditEvent{
		At:          p.now,
		Attribution: storage.Attribution{Actor: storage.SystemPrincipalID},
		Action:      action,
		PrincipalID: principalID,
		ObjectID:    objectID,
		Detail:      detail,
	})
}

func (p *planner) raiseRevision() {
	if p.block.Revision > p.state.AccessRevision {
		p.result.Revision = p.block.Revision
		p.record(storage.AuditAccessRevisionChanged, "", "", strconv.FormatInt(p.block.Revision, 10))
	}
}

// Both the stored names and the declared ones have passed the name rule.
func nameKey(name string) string {
	key, _ := storage.PrincipalNameKey(name)
	return key
}

func (p *planner) declareAccounts() {
	stored := make(map[string]storage.ServiceAccount, len(p.state.Accounts))
	for _, account := range p.state.Accounts {
		stored[nameKey(account.Name)] = account
	}
	for i, entry := range p.block.Accounts {
		account := &p.accounts[i]
		account.created = make([]bool, len(entry.Tokens))
		account.keptIDs = []string{}
		found, exists := stored[nameKey(entry.Name)]
		if !exists {
			account.id = p.createAccount(entry)
			continue
		}
		account.id = found.ID
		account.storedRole, _ = ParseRole(found.Role)
		p.takeOverAccount(found, entry.Role)
	}
}

func (p *planner) bindRole(principalID string, role Role) {
	p.result.Bindings = append(p.result.Bindings, storage.RoleBinding{
		PrincipalID: principalID,
		ScopeID:     storage.RootScopeID,
		Role:        role.String(),
		Declared:    true,
	})
}

func (p *planner) createAccount(entry DeclaredAccount) (id string) {
	principal := storage.Principal{ID: rand.Text(), Kind: storage.PrincipalService, Name: entry.Name, Declared: true}
	p.result.Principals = append(p.result.Principals, principal)
	p.bindRole(principal.ID, entry.Role)
	p.record(storage.AuditPrincipalCreated, principal.ID, storage.RootScopeID, entry.Role.String())
	return principal.ID
}

func (p *planner) takeOverAccount(stored storage.ServiceAccount, role Role) {
	principal := stored.Principal
	if !principal.DisabledAt.IsZero() {
		principal.DisabledAt = time.Time{}
		p.record(storage.AuditPrincipalEnabled, principal.ID, "", "")
	}
	if !principal.Declared || stored.Role != role.String() {
		p.bindRole(principal.ID, role)
		p.record(storage.AuditRoleBindingSaved, principal.ID, storage.RootScopeID, role.String())
	}
	principal.Declared = true
	if principal != stored.Principal {
		p.result.Principals = append(p.result.Principals, principal)
	}
}

// endedAt returns when token stopped working, and false while it is live.
func (p *planner) endedAt(token storage.APIToken) (time.Time, bool) {
	at := token.RevokedAt
	expired := !token.ExpiresAt.IsZero() && !token.ExpiresAt.After(p.now)
	if expired && (at.IsZero() || token.ExpiresAt.Before(at)) {
		at = token.ExpiresAt
	}
	return at, !at.IsZero()
}

func (p *planner) changeToken(token storage.APIToken) {
	p.result.Tokens = append(p.result.Tokens, token)
	p.record(storage.AuditAPITokenChanged, token.PrincipalID, token.ID, token.RoleCap)
}

func (p *planner) revokeToken(token storage.APIToken) {
	token.RevokedAt = p.now
	p.result.Tokens = append(p.result.Tokens, token)
}

func (p *planner) declareTokens(hashes [][][sha256.Size]byte) {
	stored := make(map[[sha256.Size]byte]storage.APIToken, len(p.state.Tokens))
	for _, token := range p.state.Tokens {
		stored[token.Hash] = token
	}
	for i, account := range p.block.Accounts {
		for j, entry := range account.Tokens {
			row, exists := stored[hashes[i][j]]
			if !exists {
				p.createToken(i, j, hashes[i][j])
				continue
			}
			if at, ended := p.endedAt(row); ended {
				p.refuse(i, j, row.ID, at)
				continue
			}
			p.kept[row.ID] = true
			p.alignToken(row, p.accounts[i].id, entry)
		}
	}
}

func (p *planner) createToken(account, token int, hash [sha256.Size]byte) {
	entry := p.block.Accounts[account].Tokens[token]
	row := storage.APIToken{
		ID:          rand.Text(),
		PrincipalID: p.accounts[account].id,
		Name:        entry.Name,
		Prefix:      APITokenPrefix,
		Hash:        hash,
		RoleCap:     entry.RoleCap.String(),
		Declared:    true,
	}
	p.accounts[account].created[token] = true
	p.result.Tokens = append(p.result.Tokens, row)
	p.record(storage.AuditAPITokenCreated, row.PrincipalID, row.ID, "")
}

func (p *planner) refuse(account, token int, tokenID string, endedAt time.Time) {
	p.accounts[account].refused = true
	p.result.refused = append(p.result.refused, refusedValue{
		setting: tokenSetting(account, token),
		account: account,
		tokenID: tokenID,
		endedAt: endedAt,
	})
}

func (p *planner) alignToken(row storage.APIToken, ownerID string, entry DeclaredToken) {
	wanted := row
	wanted.PrincipalID = ownerID
	wanted.Name = entry.Name
	wanted.RoleCap = entry.RoleCap.String()
	wanted.ExpiresAt = time.Time{}
	wanted.Declared = true
	if wanted != row {
		p.changeToken(wanted)
	}
}

// A stale copy of a secret must not end the token that clients use now.
func (p *planner) keepTokensBesideRefusedValues() {
	for i, entry := range p.block.Accounts {
		account := &p.accounts[i]
		if !account.refused {
			continue
		}
		for _, token := range p.state.Tokens {
			if token.PrincipalID != account.id || !token.Declared || p.kept[token.ID] {
				continue
			}
			if _, ended := p.endedAt(token); ended {
				continue
			}
			j := slices.IndexFunc(entry.Tokens, func(t DeclaredToken) bool { return nameKey(t.Name) == nameKey(token.Name) })
			if j < 0 || account.created[j] {
				continue
			}
			p.kept[token.ID] = true
			account.keptIDs = append(account.keptIDs, token.ID)
			if roleCap := entry.Tokens[j].RoleCap.String(); token.RoleCap != roleCap {
				token.RoleCap = roleCap
				p.changeToken(token)
			}
		}
	}
}

// A token that the declaration does not carry never gains from a raised role.
func (p *planner) capHandIssuedTokens() {
	for i, entry := range p.block.Accounts {
		account := p.accounts[i]
		issued := handIssuedTokens{setting: accountSetting(i), principalID: account.id}
		for _, token := range p.state.Tokens {
			if token.PrincipalID != account.id || token.Declared || p.kept[token.ID] {
				continue
			}
			if _, ended := p.endedAt(token); ended {
				continue
			}
			// An empty cap means no cap, so no cap keeps a token without rights as it is.
			if account.storedRole == 0 {
				p.revokeToken(token)
				p.record(storage.AuditAPITokenRevoked, token.PrincipalID, token.ID, "")
				continue
			}
			issued.tokenIDs = append(issued.tokenIDs, token.ID)
			if account.storedRole >= entry.Role {
				continue
			}
			// An unknown cap parses to the zero Role, so it is already as low.
			if roleCap, _ := ParseRole(token.RoleCap); token.RoleCap != "" && roleCap <= account.storedRole {
				continue
			}
			token.RoleCap = account.storedRole.String()
			p.changeToken(token)
		}
		if len(issued.tokenIDs) > 0 {
			p.result.handIssued = append(p.result.handIssued, issued)
		}
	}
}

func (p *planner) disableRemovedAccounts() {
	declared := make(map[string]bool, len(p.accounts))
	for _, account := range p.accounts {
		declared[account.id] = true
	}
	for _, account := range p.state.Accounts {
		if !account.Declared || !account.DisabledAt.IsZero() || declared[account.ID] {
			continue
		}
		principal := account.Principal
		principal.DisabledAt = p.now
		p.disabled[principal.ID] = true
		p.result.Principals = append(p.result.Principals, principal)
		p.record(storage.AuditPrincipalDisabled, principal.ID, "", "")
		for _, token := range p.state.Tokens {
			if token.PrincipalID == principal.ID && token.RevokedAt.IsZero() && !p.kept[token.ID] {
				p.revokeToken(token)
			}
		}
	}
}

func (p *planner) revokeRemovedTokens() {
	for _, token := range p.state.Tokens {
		if !token.Declared || !token.RevokedAt.IsZero() || p.kept[token.ID] || p.disabled[token.PrincipalID] {
			continue
		}
		p.revokeToken(token)
		p.record(storage.AuditAPITokenRevoked, token.PrincipalID, token.ID, "")
	}
}

func (p *planner) turnModeOn() {
	administers := func(a DeclaredAccount) bool { return a.Role == RoleAdmin }
	if p.state.Mode == storage.AuthModeOff && slices.ContainsFunc(p.block.Accounts, administers) {
		p.result.Mode = storage.AuthModeOn
		p.record(storage.AuditAuthModeChanged, "", "", storage.AuthModeOn)
	}
}
