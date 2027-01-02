package auth

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
	"github.com/sortie-ai/sortie/internal/waittest"
)

const (
	revised  = storage.AuditAccessRevisionChanged
	made     = storage.AuditPrincipalCreated
	enabled  = storage.AuditPrincipalEnabled
	disabled = storage.AuditPrincipalDisabled
	bound    = storage.AuditRoleBindingSaved
	issued   = storage.AuditAPITokenCreated
	changed  = storage.AuditAPITokenChanged
	revoked  = storage.AuditAPITokenRevoked
	modeOn   = storage.AuditAuthModeChanged

	unsetSecret = "?"
)

var byHost = storage.Attribution{Actor: storage.HostPrincipalID}

type roles = map[string]Role

func must(t *testing.T, err error, doing string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s = %v, want nil", doing, err)
	}
}

type accessFixture struct {
	store      *sqlite.Store
	db         *sql.DB
	dir        string
	logs       bytes.Buffer
	values     map[string]string
	remembered map[string]tokenRow
	last       *Declaration
	lastEvent  int
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	ctx := waittest.Context(t)
	f := &accessFixture{dir: t.TempDir(), values: map[string]string{}, remembered: map[string]tokenRow{}}
	path := filepath.Join(f.dir, "sortie.db")
	store, err := sqlite.Open(ctx, path)
	must(t, err, "Open")
	t.Cleanup(func() { store.Close() }) //nolint:errcheck // test teardown
	must(t, store.Migrate(ctx), "Migrate")
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	must(t, err, "sql.Open")
	t.Cleanup(func() { db.Close() }) //nolint:errcheck // test teardown
	f.store, f.db = store, db
	return f
}

func (f *accessFixture) value(label string) string {
	if f.values[label] == "" {
		f.values[label] = GenerateServiceAccountToken()
	}
	return f.values[label]
}

func splitToken(spec string) (name, label, roleCap string) {
	name, label, _ = strings.Cut(spec, "=")
	label, roleCap, _ = strings.Cut(label, "/")
	return name, label, roleCap
}

func (f *accessFixture) reconcile(t *testing.T, d *Declaration) string {
	t.Helper()
	ctx := waittest.Context(t)
	f.last = d
	f.logs.Reset()
	err := ReconcileDeclaration(ctx, f.store, d, slog.New(slog.NewJSONHandler(&f.logs, nil)))
	must(t, err, "ReconcileDeclaration")
	var actions string
	err = f.db.QueryRowContext(ctx, `SELECT COALESCE(group_concat(action, ' ' ORDER BY id), ''), COALESCE(MAX(id), ?2)
		FROM audit_events WHERE actor = ?1 AND id > ?2`, storage.SystemPrincipalID, f.lastEvent).Scan(&actions, &f.lastEvent)
	must(t, err, "read audit events")
	return actions
}

type tokenRow struct {
	id, principalID, account, name, roleCap, expiresAt, lastUsedAt, createdAt, issuedAt string
}

func (f *accessFixture) row(t *testing.T, label string) tokenRow {
	t.Helper()
	hash := sha256.Sum256([]byte(f.value(label)))
	var r tokenRow
	err := f.db.QueryRowContext(waittest.Context(t), `SELECT t.id, p.id, p.name, t.name, t.role_cap, t.expires_at, t.last_used_at
		, t.created_at, (SELECT at FROM audit_events WHERE action = ? AND object_id = t.id) FROM api_tokens t JOIN principals p ON p.id = t.principal_id WHERE t.token_hash = ?`, issued, hex.EncodeToString(hash[:])).
		Scan(&r.id, &r.principalID, &r.account, &r.name, &r.roleCap, &r.expiresAt, &r.lastUsedAt, &r.createdAt, &r.issuedAt)
	must(t, err, "read token row of "+label)
	if r.createdAt != r.issuedAt {
		t.Errorf("row(%s) created_at = %q, want %q, the time of its creation event", label, r.createdAt, r.issuedAt)
	}
	return r
}

func (f *accessFixture) rowCount(t *testing.T) (n int) {
	t.Helper()
	err := f.db.QueryRowContext(waittest.Context(t), `SELECT (SELECT COUNT(*) FROM principals) +
		(SELECT COUNT(*) FROM role_bindings) + (SELECT COUNT(*) FROM api_tokens) + (SELECT COUNT(*) FROM audit_events)`).Scan(&n)
	must(t, err, "count rows")
	return n
}

type accessStep func(*testing.T, *accessFixture)

type entrySpec struct {
	name   string
	role   Role
	tokens []string
}

func entry(name string, role Role, tokens ...string) entrySpec {
	return entrySpec{name, role, tokens}
}

type startSpec struct {
	revision int64
	entries  []entrySpec
}

func start(revision int64, entries ...entrySpec) startSpec {
	return startSpec{revision, entries}
}

func (s startSpec) declaration(t *testing.T, f *accessFixture) *Declaration {
	t.Helper()
	if s.revision == 0 {
		return nil
	}
	d := &Declaration{Revision: s.revision}
	for _, e := range s.entries {
		account := DeclaredAccount{Name: e.name, Role: e.role}
		for _, spec := range e.tokens {
			name, label, roleCap := splitToken(spec)
			token := DeclaredToken{Name: name, Variable: "SORTIE_TEST_ACCESS_NEVER_SET"}
			token.RoleCap, _ = ParseRole(roleCap)
			if label != unsetSecret {
				token.Variable, token.File = "", filepath.Join(f.dir, label)
				must(t, os.WriteFile(token.File, []byte(f.value(label)+"\n"), 0o600), "WriteFile")
			}
			account.Tokens = append(account.Tokens, token)
		}
		d.Accounts = append(d.Accounts, account)
	}
	return d
}

func (s startSpec) adds(events ...string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		if got, want := f.reconcile(t, s.declaration(t, f)), strings.Join(events, " "); got != want {
			t.Errorf("ReconcileDeclaration(revision %d, %v) added events %q, want %q", s.revision, s.entries, got, want)
		}
	}
}

func (s startSpec) isSkipped(applied int64) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		before := f.rowCount(t)
		s.adds()(t, f)
		if after := f.rowCount(t); after != before {
			t.Errorf("rows after revision %d = %d, want %d", s.revision, after, before)
		}
		var record struct {
			Revision int64 `json:"revision"`
			Applied  int64 `json:"applied_revision"`
		}
		if err := json.Unmarshal(f.logs.Bytes(), &record); err != nil {
			t.Fatalf("Unmarshal(%q) = %v, want one record", f.logs.String(), err)
		}
		if record.Revision != s.revision || record.Applied != applied {
			t.Errorf("record revisions = %d, %d, want %d, %d", record.Revision, record.Applied, s.revision, applied)
		}
	}
}

func grantsOnly(want roles) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		for label := range want {
			f.value(label)
		}
		chain := NewChain(f.store, f.store, Settings{}, nil)
		for label, value := range f.values {
			p, _, err := chain.Resolve(bearerRequest("localhost", value), RequireViewer, false)
			if err != nil && !errors.Is(err, ErrTokenNotValid) {
				t.Fatalf("Resolve(%s) = %v, want nil or %v", label, err, ErrTokenNotValid)
			}
			if p.Role != want[label] {
				t.Errorf("Resolve(%s) role = %q, want %q", label, p.Role, want[label])
			}
		}
	}
}

func byHand(role string, expiresAt time.Time, tokens ...string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		ctx := waittest.Context(t)
		p := storage.Principal{ID: "bot-id", Kind: storage.PrincipalService, Name: "bot"}
		must(t, f.store.CreatePrincipal(ctx, p, role, nil, accountsEpoch, byHost), "CreatePrincipal")
		for _, spec := range tokens {
			name, label, roleCap := splitToken(spec)
			token := storage.APIToken{
				ID: label + "-id", PrincipalID: p.ID, Name: name, Prefix: APITokenPrefix,
				Hash: sha256.Sum256([]byte(f.value(label))), RoleCap: roleCap, ExpiresAt: expiresAt,
			}
			must(t, f.store.CreateAPIToken(ctx, token, [sha256.Size]byte{}, accountsEpoch, byHost), "CreateAPIToken "+label)
		}
	}
}

func disableByHand() accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		must(t, f.store.DisablePrincipal(waittest.Context(t), "bot-id", time.Now(), byHost), "DisablePrincipal")
	}
}

func revokeByHand(label string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		r := f.row(t, label)
		must(t, f.store.RevokeAPIToken(waittest.Context(t), r.principalID, r.id, time.Now(), byHost), "RevokeAPIToken")
	}
}

func remember(labels ...string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		for _, label := range labels {
			f.remembered[label] = f.row(t, label)
		}
	}
}

func sameRow(label, account, name, roleCap string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		want := f.remembered[label]
		got := f.row(t, label)
		want.account, want.name, want.roleCap, want.expiresAt = account, name, roleCap, ""
		want.principalID = got.principalID
		if got != want {
			t.Errorf("token row of %s = %+v, want %+v", label, got, want)
		}
	}
}

func hostTurnsModeOff() accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		ctx := waittest.Context(t)
		state, err := f.store.GetAuthState(ctx)
		if err != nil || state.Mode != storage.AuthModeOn {
			t.Fatalf("GetAuthState() = mode %q, %v, want %q, nil", state.Mode, err, storage.AuthModeOn)
		}
		must(t, f.store.SetAuthMode(ctx, storage.AuthModeOff, time.Now(), byHost), "SetAuthMode(off) by the host")
	}
}

func hostIssuesSetupLink(label string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		token := storage.SingleUseToken{Purpose: storage.PurposeSetup, Hash: sha256.Sum256([]byte(f.value(label)))}
		must(t, f.store.ReplaceSingleUseToken(waittest.Context(t), token, time.Now(), byHost), "ReplaceSingleUseToken")
	}
}

func setupLinkIsSpent(label string) accessStep {
	return func(t *testing.T, f *accessFixture) {
		t.Helper()
		_, valid, err := f.store.GetSingleUseToken(waittest.Context(t), sha256.Sum256([]byte(f.value(label))), time.Now())
		if valid || err != nil {
			t.Errorf("GetSingleUseToken(%s) = valid %t, %v, want false, nil", label, valid, err)
		}
	}
}

func TestReconcileDeclaration(t *testing.T) {
	t.Parallel()

	const viewer, operator, admin = RoleViewer, RoleOperator, RoleAdmin
	bot := func(tokens ...string) entrySpec { return entry("bot", viewer, tokens...) }
	first := start(5, bot("ci=t1")).adds(revised, made, issued)
	rotated := start(5, bot("ci=t2")).adds(issued, revoked)
	removed := start(5).adds(disabled)
	older := start(5, bot("ci=t1"))
	newer := start(5, bot("ci=t1", "extra=t2"), entry("second", viewer, "ci=t3"))
	unshifted := start(5, entry("bot", operator, "current=t2", "previous=t1/viewer"))
	shifted := start(5, entry("bot", operator, "current=t3", "previous=t2/viewer"))
	noBlock := startSpec{}
	never, farOff := time.Time{}, time.Date(9000, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		steps []accessStep
		want  roles
	}{
		{"older block with a missing variable", []accessStep{first, rotated, start(4, bot("ci=?")).isSkipped(5)}, roles{"t2": viewer}},
		{"stale secret at the same revision", []accessStep{first, rotated, older.adds()}, roles{"t2": viewer}},
		{"secret rollback at a higher revision", []accessStep{first, rotated, start(6, bot("ci=t1")).adds(revised)}, roles{"t2": viewer}},
		{"stale secret with a narrower cap", []accessStep{
			start(5, entry("bot", operator, "ci=t1")).adds(revised, made, issued),
			start(5, entry("bot", operator, "ci=t2")).adds(issued, revoked),
			start(6, entry("bot", operator, "ci=t1/viewer")).adds(revised, changed),
		}, roles{"t2": viewer}},
		{"stale copy of two shifted entries", []accessStep{
			unshifted.adds(revised, made, issued, issued),
			shifted.adds(issued, changed, revoked),
			unshifted.adds(changed),
			grantsOnly(roles{"t2": operator, "t3": operator}),
			shifted.adds(changed),
		}, roles{"t2": viewer, "t3": operator}},
		{"removed account returns with its old token", []accessStep{first, removed, older.adds(enabled)}, nil},
		{"removed account returns with a new token", []accessStep{
			first, removed, start(5, bot("ci=t2")).adds(enabled, issued),
		}, roles{"t2": viewer}},
		{"values swapped between entries", []accessStep{
			start(5, entry("alpha", operator, "main=t1"), entry("beta", operator, "spare=t2/viewer")).
				adds(revised, made, made, issued, issued),
			grantsOnly(roles{"t1": operator, "t2": viewer}),
			remember("t1", "t2"),
			start(5, entry("alpha", operator, "main=t2"), entry("beta", operator, "spare=t1/viewer")).adds(changed, changed),
			sameRow("t1", "beta", "spare", "viewer"),
			sameRow("t2", "alpha", "main", ""),
		}, roles{"t1": viewer, "t2": operator}},
		{"value moved to a renamed entry", []accessStep{
			first, remember("t1"), start(5, bot("deploy=t1")).adds(changed), sameRow("t1", "bot", "deploy", ""),
		}, roles{"t1": viewer}},
		{"value moved to a renamed account", []accessStep{
			first, remember("t1"),
			start(5, entry("robot", viewer, "ci=t1")).adds(made, changed, disabled),
			sameRow("t1", "robot", "ci", ""),
		}, roles{"t1": viewer}},
		{"administrator revoked the declared token", []accessStep{
			first, revokeByHand("t1"), older.adds(), start(6, bot("ci=t1")).adds(revised),
		}, nil},
		{"store restored from an older backup", []accessStep{
			first, start(6, bot("ci=t2")).adds(revised, issued, revoked),
		}, roles{"t2": viewer}},
		{"older entries at the same revision", []accessStep{
			first, newer.adds(made, issued, issued), older.adds(disabled, revoked), newer.adds(enabled),
		}, roles{"t1": viewer}},
		{"no block", []accessStep{first, noBlock.adds()}, roles{"t1": viewer}},
		{"last account, an administrator, is removed", []accessStep{
			start(5, entry("bot", admin, "ci=t1")).adds(revised, made, issued, modeOn),
			grantsOnly(roles{"t1": admin}),
			removed,
			hostTurnsModeOff(),
		}, nil},
		{"setup link outlives no declared administrator", []accessStep{
			hostIssuesSetupLink("s1"),
			start(5, entry("bot", admin, "ci=t1")).adds(revised, made, issued, modeOn),
			removed,
			setupLinkIsSpent("s1"),
			hostIssuesSetupLink("s2"),
			start(5, entry("bot", admin, "ci=t2")).adds(enabled, issued),
			removed,
			setupLinkIsSpent("s2"),
		}, nil},
		{"hand-made account without a role", []accessStep{
			byHand("", never, "h1=h1", "h2=h2/viewer"),
			start(5, entry("bot", admin, "ci=t1")).adds(revised, bound, issued, revoked, revoked, modeOn),
		}, roles{"t1": admin}},
		{"hand-made viewer raised twice", []accessStep{
			byHand("viewer", never, "h=h"),
			start(5, entry("bot", operator, "ci=t1")).adds(revised, bound, issued, changed),
			grantsOnly(roles{"h": viewer, "t1": operator}),
			start(6, entry("bot", admin, "ci=t1")).adds(revised, bound, modeOn),
		}, roles{"h": viewer, "t1": admin}},
		{"hand-made operator lowered then raised", []accessStep{
			byHand("operator", never, "h=h"), remember("h"),
			start(5, bot("ci=t1")).adds(revised, bound, issued),
			sameRow("h", "bot", "h", ""),
			grantsOnly(roles{"h": viewer, "t1": viewer}),
			start(6, entry("bot", admin, "ci=t1")).adds(revised, bound, changed, modeOn),
		}, roles{"h": viewer, "t1": admin}},
		{"hand-issued cap below the old role stays", []accessStep{
			byHand("operator", never, "h=h/viewer"),
			start(5, entry("bot", admin, "ci=t1")).adds(revised, bound, issued, modeOn),
		}, roles{"h": viewer, "t1": admin}},
		{"takeover of a carried hand-issued token", []accessStep{
			byHand("operator", farOff, "old=h1", "other=h2"), remember("h1"),
			start(5, entry("bot", operator, "ci=h1/viewer")).adds(revised, bound, changed),
			sameRow("h1", "bot", "ci", "viewer"),
			grantsOnly(roles{"h1": viewer, "h2": operator}),
			start(5, entry("bot", operator, "ci=t1")).adds(issued, revoked),
			grantsOnly(roles{"t1": operator, "h2": operator}),
			removed,
		}, nil},
		{"takeover of an account disabled by hand", []accessStep{
			byHand("viewer", never, "old=h1", "other=h2"), disableByHand(),
			start(5, bot("ci=h1")).adds(revised, enabled, bound),
		}, nil},
		{"expired value is declared", []accessStep{
			byHand("viewer", accountsEpoch, "old=h1"), start(5, bot("ci=h1")).adds(revised, bound),
		}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAccessFixture(t)
			for _, step := range tt.steps {
				step(t, f)
			}

			grantsOnly(tt.want)(t, f)
			if got := f.reconcile(t, f.last); got != "" {
				t.Errorf("the last block applied again added events %q, want none", got)
			}
		})
	}
}
