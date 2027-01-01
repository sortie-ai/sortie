package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

type auditRecord struct {
	at          string
	actor       sql.NullString
	onBehalfOf  sql.NullString
	action      string
	principalID string
	objectID    string
	detail      string
}

func auditWant(actor, action, principalID, objectID, detail string) *storage.AuditEvent {
	return &storage.AuditEvent{
		Attribution: storage.Attribution{Actor: actor},
		Action:      action,
		PrincipalID: principalID,
		ObjectID:    objectID,
		Detail:      detail,
	}
}

func auditExec(ctx context.Context, t *testing.T, s *Store, query string) {
	t.Helper()
	if _, err := s.db.ExecContext(ctx, query); err != nil {
		t.Fatalf("ExecContext(%q) = %v, want nil", query, err)
	}
}

func auditQuery(ctx context.Context, t *testing.T, s *Store, query string, scan func(*sql.Rows) error) {
	t.Helper()
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("QueryContext(%q) = %v, want nil", query, err)
	}
	defer rows.Close() //nolint:errcheck // read-only query
	for rows.Next() {
		if err := scan(rows); err != nil {
			t.Fatalf("Scan(%q) = %v, want nil", query, err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("Err(%q) = %v, want nil", query, err)
	}
}

func auditEvents(ctx context.Context, t *testing.T, s *Store) []auditRecord {
	t.Helper()
	var events []auditRecord
	auditQuery(ctx, t, s,
		`SELECT at, actor, on_behalf_of, action, principal_id, object_id, detail FROM audit_events ORDER BY id`,
		func(rows *sql.Rows) error {
			var e auditRecord
			err := rows.Scan(&e.at, &e.actor, &e.onBehalfOf, &e.action, &e.principalID, &e.objectID, &e.detail)
			events = append(events, e)
			return err
		})
	return events
}

func auditDump(ctx context.Context, t *testing.T, s *Store) []string {
	t.Helper()
	var tables, dump []string
	auditQuery(ctx, t, s, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`,
		func(rows *sql.Rows) error {
			var name string
			err := rows.Scan(&name)
			tables = append(tables, name)
			return err
		})
	for _, table := range tables {
		var lines []string
		auditQuery(ctx, t, s, `SELECT * FROM `+table, func(rows *sql.Rows) error {
			columns, err := rows.Columns()
			if err != nil {
				return err
			}
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			err = rows.Scan(targets...)
			lines = append(lines, fmt.Sprintf("%s %#v", table, values))
			return err
		})
		slices.Sort(lines)
		dump = append(dump, lines...)
	}
	return dump
}

func TestIdentityAuditTrail(t *testing.T) {
	t.Parallel()

	const (
		serviceID = "p-svc"
		adminID   = "p-root"
		userID    = "p-two"

		serviceName = "Zqx-Service"
		adminName   = "Zqx-Admin"
		userName    = "Zqx-Person"
		tokenName   = "zqx-token-name"
		password    = "zqx-password"
	)

	ctx := waittest.Context(t)
	s := mustOpenStore(t)
	host := storage.Attribution{Actor: storage.HostPrincipalID}
	byAdmin := storage.Attribution{Actor: adminID}
	byUser := storage.Attribution{Actor: userID}
	identity := []storage.ExternalIdentity{{Issuer: "https://zqx-issuer.example", Subject: "zqx-subject"}}

	secrets := []string{"zqx"}
	secretHash := func(label string) [32]byte {
		h := identityHash("zqx-" + label)
		secrets = append(secrets, hex.EncodeToString(h[:]))
		return h
	}
	create := func(id, kind, name string, identities []storage.ExternalIdentity, by storage.Attribution) func(time.Time) error {
		return func(at time.Time) error {
			return s.CreatePrincipal(ctx, storage.Principal{ID: id, Kind: kind, Name: name}, "", identities, at, by)
		}
	}
	createWithRole := func(id, name, role string, by storage.Attribution) func(time.Time) error {
		return func(at time.Time) error {
			principal := storage.Principal{ID: id, Kind: storage.PrincipalUser, Name: name}
			return s.CreatePrincipal(ctx, principal, role, nil, at, by)
		}
	}
	bind := func(id, scope, role string, by storage.Attribution) func(time.Time) error {
		return func(at time.Time) error {
			return s.SaveRoleBinding(ctx, storage.RoleBinding{PrincipalID: id, ScopeID: scope, Role: role}, at, by)
		}
	}
	unbind := func(id string) func(time.Time) error {
		return func(at time.Time) error {
			return s.DeleteRoleBinding(ctx, id, storage.RootScopeID, at, byAdmin)
		}
	}
	offer := func(purpose, owner, label string, by storage.Attribution) func(time.Time) error {
		return func(at time.Time) error {
			token := storage.SingleUseToken{Hash: secretHash(label), Purpose: purpose, PrincipalID: owner, ExpiresAt: identityEpoch.Add(time.Hour)}
			return s.ReplaceSingleUseToken(ctx, token, at, by)
		}
	}
	exchangeSetup := func(at time.Time) error {
		admin := storage.Principal{ID: adminID, Name: adminName}
		return s.ExchangeSetupToken(ctx, secretHash("setup-2"), admin, argonHash(password), at)
	}
	signIn := func(label, passwordHash string) func(time.Time) error {
		return func(at time.Time) error {
			session := storage.AuthSession{IDHash: secretHash(label), PrincipalID: userID, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}
			return s.CreateAuthSession(ctx, session, passwordHash, [sha256.Size]byte{})
		}
	}
	signInOver := func(label, replaced string, lifetime time.Duration) func(time.Time) error {
		return func(at time.Time) error {
			session := storage.AuthSession{IDHash: secretHash(label), PrincipalID: userID, CreatedAt: at, ExpiresAt: at.Add(lifetime)}
			return s.CreateAuthSession(ctx, session, argonHash(password), secretHash(replaced))
		}
	}
	signOut := func(at time.Time) error {
		return s.DeleteAuthSession(ctx, secretHash("session-1"), at, byUser)
	}
	createToken := func(id string) func(time.Time) error {
		return func(at time.Time) error {
			token := storage.APIToken{ID: id, PrincipalID: userID, Name: tokenName, Hash: secretHash(id)}
			return s.CreateAPIToken(ctx, token, [sha256.Size]byte{}, at, byUser)
		}
	}
	revoke := func(owner string) func(time.Time) error {
		return func(at time.Time) error {
			return s.RevokeAPIToken(ctx, owner, "tok-1", at, storage.Attribution{Actor: owner})
		}
	}
	disable := func(id string) func(time.Time) error {
		return func(at time.Time) error { return s.DisablePrincipal(ctx, id, at, byAdmin) }
	}

	setMode := func(mode string) func(time.Time) error {
		return func(at time.Time) error { return s.SetAuthMode(ctx, mode, at, host) }
	}
	modeChanged := func(mode string) *storage.AuditEvent {
		return auditWant(storage.HostPrincipalID, storage.AuditAuthModeChanged, "", "", mode)
	}
	declareAdmin := func(at time.Time) error {
		binding := storage.RoleBinding{PrincipalID: "p-three", ScopeID: storage.RootScopeID, Role: storage.RoleAdmin, Declared: true}
		return s.SaveRoleBinding(ctx, binding, at, byAdmin)
	}

	boundForParty := auditWant(adminID, storage.AuditRoleBindingSaved, userID, storage.RootScopeID, storage.RoleOperator)
	boundForParty.OnBehalfOf = "party-7"

	tests := []struct {
		name         string
		call         func(at time.Time) error
		wantErr      error
		wantAnyErr   bool
		want         *storage.AuditEvent
		silentChange bool
	}{
		{name: "create service by host", call: create(serviceID, storage.PrincipalService, serviceName, nil, host),
			want: auditWant(storage.HostPrincipalID, storage.AuditPrincipalCreated, serviceID, "", "")},
		{name: "create with a bad name", call: create("p-bad", storage.PrincipalUser, "Zqx bad name", nil, host), wantErr: storage.ErrPrincipalName},
		{name: "bind admin before setup", call: bind(serviceID, storage.RootScopeID, storage.RoleAdmin, host), wantErr: storage.ErrSetupRequired},
		{name: "create admin before setup", call: createWithRole("p-early", "Zqx-Early", storage.RoleAdmin, host), wantErr: storage.ErrSetupRequired},
		{name: "turn authentication on before setup", call: setMode(storage.AuthModeOn), wantErr: storage.ErrSetupRequired},
		{name: "turn authentication off while off", call: setMode(storage.AuthModeOff)},
		{name: "set an unknown mode", call: setMode("paused"), wantAnyErr: true},
		{name: "store first setup token without actor", call: offer(storage.PurposeSetup, "", "setup-1", storage.Attribution{}), silentChange: true},
		{name: "store setup token by host", call: offer(storage.PurposeSetup, "", "setup-2", host),
			want: auditWant(storage.HostPrincipalID, storage.AuditSingleUseTokenIssued, "", "", storage.PurposeSetup)},
		{name: "store the same setup token", call: offer(storage.PurposeSetup, "", "setup-2", host)},
		{name: "exchange setup token", call: exchangeSetup,
			want: auditWant(adminID, storage.AuditSingleUseTokenExchanged, adminID, "", storage.PurposeSetup)},
		{name: "exchange setup token again", call: exchangeSetup, wantErr: storage.ErrTokenSpent},
		{name: "store a setup token after setup", call: offer(storage.PurposeSetup, "", "setup-3", host), wantErr: storage.ErrSetupComplete},
		{name: "create user with identity", call: create(userID, storage.PrincipalUser, userName, identity, byAdmin),
			want: auditWant(adminID, storage.AuditPrincipalCreated, userID, "", "")},
		{name: "create user with a role", call: createWithRole("p-three", "Zqx-Viewer", storage.RoleViewer, byAdmin),
			want: auditWant(adminID, storage.AuditPrincipalCreated, "p-three", storage.RootScopeID, storage.RoleViewer)},
		{name: "turn authentication off", call: setMode(storage.AuthModeOff), want: modeChanged(storage.AuthModeOff)},
		{name: "turn authentication off again", call: setMode(storage.AuthModeOff)},
		{name: "turn authentication on", call: setMode(storage.AuthModeOn), want: modeChanged(storage.AuthModeOn)},
		{name: "declare an administrator", call: declareAdmin,
			want: auditWant(adminID, storage.AuditRoleBindingSaved, "p-three", storage.RootScopeID, storage.RoleAdmin)},
		{name: "turn authentication off over a declared administrator", call: setMode(storage.AuthModeOff), wantErr: storage.ErrDeclaredAdministrator},
		{name: "disable the declared administrator", call: disable("p-three"),
			want: auditWant(adminID, storage.AuditPrincipalDisabled, "p-three", "", "")},
		{name: "turn authentication off past a disabled declared administrator", call: setMode(storage.AuthModeOff),
			want: modeChanged(storage.AuthModeOff)},
		{name: "turn authentication on again", call: setMode(storage.AuthModeOn), want: modeChanged(storage.AuthModeOn)},
		{name: "create with a linked identity", call: create("p-twin", storage.PrincipalUser, "Zqx-Twin", identity, byAdmin), wantErr: storage.ErrIdentityLinked},
		{name: "create with a taken name", call: create("p-twin", storage.PrincipalUser, strings.ToUpper(userName), nil, byAdmin), wantErr: storage.ErrNameTaken},
		{name: "create without actor", call: create("p-anon", storage.PrincipalUser, "Zqx-Anon", nil, storage.Attribution{}), wantAnyErr: true},
		{name: "bind operator on behalf of a party", want: boundForParty,
			call: bind(userID, storage.RootScopeID, storage.RoleOperator, storage.Attribution{Actor: adminID, OnBehalfOf: "party-7"})},
		{name: "save the same binding", call: bind(userID, storage.RootScopeID, storage.RoleOperator, byAdmin)},
		{name: "bind on an unknown scope", call: bind(userID, "nowhere", storage.RoleOperator, byAdmin), wantErr: storage.ErrUnknownScope},
		{name: "bind an unknown principal", call: bind("p-none", storage.RootScopeID, storage.RoleOperator, byAdmin), wantErr: storage.ErrUnknownPrincipal},
		{name: "unbind the last administrator", call: unbind(adminID), wantErr: storage.ErrLastAdministrator},
		{name: "unbind the operator", call: unbind(userID),
			want: auditWant(adminID, storage.AuditRoleBindingDeleted, userID, storage.RootScopeID, storage.RoleOperator)},
		{name: "unbind again", call: unbind(userID)},
		{name: "store invite", call: offer(storage.PurposeInvite, userID, "invite", byAdmin),
			want: auditWant(adminID, storage.AuditSingleUseTokenIssued, userID, "", storage.PurposeInvite)},
		{name: "exchange invite", want: auditWant(userID, storage.AuditSingleUseTokenExchanged, userID, "", storage.PurposeInvite),
			call: func(at time.Time) error {
				_, err := s.ExchangeInvite(ctx, secretHash("invite"), argonHash(password), at)
				return err
			}},
		{name: "count a failed sign-in", silentChange: true,
			call: func(at time.Time) error {
				_, err := s.CountFailedSignIn(ctx, userID, 0, at)
				return err
			}},
		{name: "clear failed sign-ins", silentChange: true,
			call: func(time.Time) error { return s.ClearFailedSignIns(ctx, userID) }},
		{name: "sign in", call: signIn("session-1", argonHash(password)),
			want: auditWant(userID, storage.AuditSignedIn, userID, "", "")},
		{name: "sign in with a replaced password", call: signIn("session-stale", argonHash("zqx-old-password")), wantErr: storage.ErrPasswordChanged},
		{name: "sign out", call: signOut, want: auditWant(userID, storage.AuditSignedOut, userID, "", "")},
		{name: "sign out again", call: signOut},
		{name: "create API token", call: createToken("tok-1"),
			want: auditWant(userID, storage.AuditAPITokenCreated, userID, "tok-1", "")},
		{name: "revoke naming another owner", call: revoke(adminID), wantErr: storage.ErrUnknownToken},
		{name: "revoke", call: revoke(userID), want: auditWant(userID, storage.AuditAPITokenRevoked, userID, "tok-1", "")},
		{name: "revoke again", call: revoke(userID)},
		{name: "sign in again", call: signIn("session-2", argonHash(password)),
			want: auditWant(userID, storage.AuditSignedIn, userID, "", "")},
		{name: "sign in briefly", call: signInOver("session-brief", "none", time.Second),
			want: auditWant(userID, storage.AuditSignedIn, userID, "", "")},
		{name: "sign in over a replaced and an expired session", call: signInOver("session-3", "session-2", time.Hour),
			want: auditWant(userID, storage.AuditSignedIn, userID, "", "")},
		{name: "create second API token", call: createToken("tok-2"),
			want: auditWant(userID, storage.AuditAPITokenCreated, userID, "tok-2", "")},
		{name: "disable with a live session and token", call: disable(userID),
			want: auditWant(adminID, storage.AuditPrincipalDisabled, userID, "", "")},
		{name: "disable again", call: disable(userID)},
		{name: "disable an unknown principal", call: disable("p-none"), wantErr: storage.ErrUnknownPrincipal},
		{name: "turn authentication on while on without an administrator", silentChange: true,
			call: func(at time.Time) error {
				if _, err := s.db.ExecContext(ctx, `UPDATE principals SET disabled_at = ?`, identityTime(at)); err != nil {
					return err
				}
				return setMode(storage.AuthModeOn)(at)
			}},
	}

	var errorTexts []string
	for i, tt := range tests {
		at := identityEpoch.Add(time.Duration(i+1) * time.Second)
		t.Run(tt.name, func(t *testing.T) {
			for _, insertFails := range []bool{true, false} {
				if insertFails {
					auditExec(ctx, t, s, `CREATE TRIGGER audit_refuse AFTER INSERT ON audit_events
						BEGIN SELECT RAISE(FAIL, 'audit insert refused'); END`)
				}
				tables, events := auditDump(ctx, t, s), auditEvents(ctx, t, s)

				err := tt.call(at)

				if insertFails {
					auditExec(ctx, t, s, `DROP TRIGGER audit_refuse`)
				}
				if err != nil {
					errorTexts = append(errorTexts, err.Error())
				}
				mustNotRecord := insertFails && tt.want != nil
				switch {
				case mustNotRecord || tt.wantAnyErr:
					if err == nil {
						t.Errorf("call(audit insert fails: %t) = nil, want an error", insertFails)
					}
				case !errors.Is(err, tt.wantErr):
					t.Errorf("call(audit insert fails: %t) = %v, want %v", insertFails, err, tt.wantErr)
				}

				var wantAdded []auditRecord
				if w := tt.want; w != nil && !insertFails {
					wantAdded = []auditRecord{{
						at:          at.Format("2006-01-02T15:04:05.000000Z"),
						actor:       sql.NullString{String: w.Actor, Valid: w.Actor != ""},
						onBehalfOf:  sql.NullString{String: w.OnBehalfOf, Valid: w.OnBehalfOf != ""},
						action:      w.Action,
						principalID: w.PrincipalID,
						objectID:    w.ObjectID,
						detail:      w.Detail,
					}}
				}
				if added := auditEvents(ctx, t, s)[len(events):]; !slices.Equal(added, wantAdded) {
					t.Errorf("events added(audit insert fails: %t) = %+v, want %+v", insertFails, added, wantAdded)
				}
				if tt.silentChange || len(wantAdded) > 0 {
					continue
				}
				if got := auditDump(ctx, t, s); !slices.Equal(got, tables) {
					t.Errorf("tables(audit insert fails: %t) =\n%s\nwant\n%s",
						insertFails, strings.Join(got, "\n"), strings.Join(tables, "\n"))
				}
			}
		})
	}

	texts := errorTexts
	for _, event := range auditEvents(ctx, t, s) {
		texts = append(texts, fmt.Sprintf("%+v", event))
	}
	for _, text := range texts {
		for _, secret := range secrets {
			if strings.Contains(strings.ToLower(text), secret) {
				t.Errorf("event or error text %q contains %q, want no name, hash, issuer, or subject", text, secret)
			}
		}
	}
}
