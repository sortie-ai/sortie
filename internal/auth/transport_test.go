package auth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

type recordLines chan string

func (l recordLines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

type stalledTokenReads struct {
	IdentityReader
	running *atomic.Bool
}

func (s stalledTokenReads) GetAPIToken(ctx context.Context, _ [sha256.Size]byte, _ time.Time) (storage.APIToken, bool, error) {
	s.running.Store(true)
	defer s.running.Store(false)
	<-ctx.Done()
	return storage.APIToken{}, false, ctx.Err()
}

func TestChainTransportDecision(t *testing.T) {
	t.Parallel()

	const (
		public   = "sortie.example.com"
		proxy    = "10.0.0.1:50000"
		loopback = "127.0.0.1:50000"
		gateway  = "172.17.0.1:50000"
		secured  = "__Host-sortie_session_443"
		plain    = "sortie_session_80"
	)
	forwardedProto := func(value string) http.Header { return http.Header{"X-Forwarded-Proto": {value}} }
	forwarded := func(lines ...string) http.Header { return http.Header{"Forwarded": lines} }
	type transportCase struct {
		name         string
		optOut       bool
		peer         string
		host         string
		tls          bool
		header       http.Header
		wantReport   string
		wantAccepted bool
		wantCookie   string
	}

	tests := []transportCase{
		{name: "listed https", peer: proxy, host: public, header: forwarded(`for=192.0.2.1;Proto="HTTPS", for=10.0.0.1`), wantReport: reportHTTPS, wantAccepted: true, wantCookie: secured},
		{name: "listed mapped peer", peer: "[::ffff:10.0.0.1]:50000", host: public, header: forwardedProto("https"), wantReport: reportHTTPS, wantAccepted: true, wantCookie: secured},
		{name: "listed zoned peer", peer: "[fe80::1%eth0]:50000", host: public, header: forwardedProto("https"), wantReport: reportHTTPS, wantAccepted: true, wantCookie: secured},
		{name: "listed lines that differ under loopback", peer: proxy, host: "localhost", header: forwarded("proto=https", "proto=http"), wantReport: reportOther, wantCookie: plain},
		{name: "listed headers that differ over TLS", peer: proxy, host: public, tls: true, header: http.Header{"X-Forwarded-Proto": {"https"}, "Forwarded": {"proto=http"}}, wantReport: reportOther, wantCookie: secured},
		{name: "listed two schemes in one line", peer: proxy, host: public, header: forwardedProto("https,http"), wantReport: reportOther, wantCookie: secured},
		{name: "listed unclosed quote with opt-out", optOut: true, peer: proxy, host: public, tls: true, header: forwarded(`for="192.0.2.1;proto=https`), wantReport: reportOther, wantAccepted: true, wantCookie: plain},
		{name: "listed parameter without a name", peer: proxy, host: public, header: forwarded("proto=https;=http"), wantReport: reportOther, wantCookie: secured},
		{name: "listed parameter without a value", peer: proxy, host: public, header: forwarded("proto=https;for="), wantReport: reportOther, wantCookie: secured},
		{name: "listed proto inside quotes over TLS", peer: proxy, host: public, tls: true, header: forwarded(`for="192.0.2.1;proto=https"`), wantReport: reportNone, wantAccepted: true, wantCookie: secured},
		{name: "listed empty header", peer: proxy, host: public, header: forwardedProto(""), wantReport: reportNone, wantCookie: secured},
		{name: "unlisted reports https", host: public, header: forwardedProto("https"), wantReport: reportHTTPS, wantCookie: secured},
		{name: "peer without an address", peer: "@", host: public, header: forwardedProto("https"), wantReport: reportHTTPS, wantCookie: secured},
		{name: "unlisted reports http over TLS", host: public, tls: true, header: forwardedProto("http"), wantReport: reportOther, wantAccepted: true, wantCookie: secured},
		{name: "unlisted plain with opt-out", optOut: true, host: public, wantReport: reportNone, wantAccepted: true, wantCookie: plain},
	}
	for _, peer := range []string{loopback, gateway} {
		for _, host := range []string{"localhost", "127.0.0.1", "[::1]"} {
			tests = append(tests, transportCase{name: peer + " under " + host, peer: peer, host: host, wantReport: reportNone, wantAccepted: true, wantCookie: plain})
		}
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			chain := NewChain(nil, nil, Settings{
				TrustedProxies:         []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fe80::/10")},
				AllowInsecureTransport: tt.optOut,
			}, slog.New(slog.DiscardHandler))
			r := requestFor(tt.host)
			if tt.peer != "" {
				r.RemoteAddr = tt.peer
			}
			if tt.header != nil {
				r.Header = tt.header
			}
			if tt.tls {
				r.TLS = &tls.ConnectionState{}
			}

			report := peerReport(headerReports(r.Header))
			accepted, _ := chain.judgeTransport(r)
			cookie, secure := chain.cookieForm(r)

			if report != tt.wantReport {
				t.Errorf("peerReport(headerReports(%q)) = %q, want %q", r.Header, report, tt.wantReport)
			}
			if accepted != tt.wantAccepted {
				t.Errorf("judgeTransport(%s) accepted = %t, want %t", tt.name, accepted, tt.wantAccepted)
			}
			if wantSecure := strings.HasPrefix(tt.wantCookie, "__Host-"); cookie != tt.wantCookie || secure != wantSecure {
				t.Errorf("cookieForm(%s) = %q, %t, want %q, %t", tt.name, cookie, secure, tt.wantCookie, wantSecure)
			}
		})
	}
}

func TestLogRefusedCredential(t *testing.T) {
	t.Parallel()

	ctx := waittest.Context(t)
	store := newAdminStore(t)
	first := newServiceToken(t, store, storage.RoleViewer, "")
	second := newAPIToken(APITokenPrefix)
	other := storage.APIToken{ID: "other-id", PrincipalID: "bot-id", Name: "cd", Prefix: APITokenPrefix, Hash: sha256.Sum256([]byte(second))}
	if err := store.CreateAPIToken(ctx, other, [sha256.Size]byte{}, accountsEpoch, storage.Attribution{Actor: "ada-id"}); err != nil {
		t.Fatalf("CreateAPIToken(other-id) = %v, want nil", err)
	}
	records := make(recordLines, 3)
	chain := NewChain(store, store, Settings{}, slog.New(slog.NewTextHandler(records, nil)))
	t.Cleanup(chain.Close)
	now := accountsEpoch
	chain.now = func() time.Time { return now }
	refuse := func(token string) {
		t.Helper()
		r := bearerRequest("sortie.example.com", token)
		r.Header.Set("X-Forwarded-Proto", "zebra-scheme")
		r.Header.Set("Forwarded", "for=zebra-client")
		refused, found := chain.RefusesCredential(r, RequireViewer, "")
		if !found {
			t.Fatal("RefusesCredential(token over plain HTTP) = false, want true")
		}
		chain.LogRefusedCredential(refused)
	}

	refuse(first)
	firstRecord := waittest.Receive(t, records, "record of the first token")
	now = now.Add(time.Second)
	refuse(second)
	secondRecord := waittest.Receive(t, records, "record of the second token")
	now = now.Add(time.Minute - time.Second)
	refuse(second)
	chain.Close()

	if extra := len(records); extra != 0 {
		t.Errorf("records after a repeat within a minute = %d more, want 0", extra)
	}
	if !strings.Contains(firstRecord, " token_id=token-id ") {
		t.Errorf("first record = %q, want token_id=token-id", firstRecord)
	}
	if !strings.Contains(secondRecord, " token_id=other-id ") {
		t.Errorf("second record = %q, want token_id=other-id", secondRecord)
	}
	secrets := []string{"zebra"}
	for _, token := range []string{first, second} {
		digest := sha256.Sum256([]byte(token))
		secrets = append(secrets, strings.TrimPrefix(token, APITokenPrefix), hex.EncodeToString(digest[:]), fmt.Sprint(digest))
	}
	logged := strings.ToLower(firstRecord + secondRecord)
	for _, secret := range secrets {
		if strings.Contains(logged, strings.ToLower(secret)) {
			t.Errorf("log = %q, want it without %q", logged, secret)
		}
	}
	tokens, err := store.ListAPITokens(ctx, "bot-id")
	if err != nil || len(tokens) != 2 {
		t.Fatalf("ListAPITokens(bot-id) = %d tokens, %v, want 2, nil", len(tokens), err)
	}
	for _, token := range tokens {
		if !token.LastUsedAt.IsZero() {
			t.Errorf("LastUsedAt of %q = %v, want zero", token.ID, token.LastUsedAt)
		}
	}
}

func TestRefusedCredentialDoesNotWait(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		var running atomic.Bool
		chain := NewChain(stalledTokenReads{running: &running}, nil, Settings{}, slog.New(slog.DiscardHandler))
		start := time.Now()

		refused, found := chain.RefusesCredential(bearerRequest("sortie.example.com", unknownToken), RequireViewer, "")
		if !found {
			t.Fatal("RefusesCredential(token over plain HTTP) = false, want true")
		}
		chain.LogRefusedCredential(refused)

		if waited := time.Since(start); waited != 0 {
			t.Errorf("LogRefusedCredential() returned after %v, want 0s", waited)
		}
		synctest.Wait()
		if !running.Load() {
			t.Error("token lookup running after LogRefusedCredential() = false, want true")
		}
		chain.Close()
		if running.Load() {
			t.Error("token lookup running after Close() = true, want false")
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("Close() returned after %v, want 0s", waited)
		}
	})
}
