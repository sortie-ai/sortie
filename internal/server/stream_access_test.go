package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/waittest"
)

type stallingReads struct {
	auth.AccountStore
	stalled atomic.Bool
}

func (s *stallingReads) GetAPIToken(ctx context.Context, hash [sha256.Size]byte, now time.Time) (storage.APIToken, bool, error) {
	if s.stalled.Load() {
		<-ctx.Done()
		return storage.APIToken{}, false, ctx.Err()
	}
	return s.AccountStore.GetAPIToken(ctx, hash, now)
}

type streamAccessWriter struct {
	frameTime time.Duration
	header    http.Header
	third     chan struct{}

	mu                sync.Mutex
	buffered, flushed bytes.Buffer
	begun             []time.Time
}

func (w *streamAccessWriter) Header() http.Header              { return w.header }
func (w *streamAccessWriter) WriteHeader(int)                  {}
func (w *streamAccessWriter) SetWriteDeadline(time.Time) error { return nil }

func (w *streamAccessWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	w.buffered.Write(p)
	w.begun = append(w.begun, time.Now())
	if len(w.begun) == 3 {
		close(w.third)
	}
	w.mu.Unlock()
	time.Sleep(w.frameTime)
	return len(p), nil
}

func (w *streamAccessWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushed.Write(w.buffered.Bytes())
	w.buffered.Reset()
}

func (w *streamAccessWriter) sent() (flushed string, unflushed int, begun []time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushed.String(), w.buffered.Len(), w.begun
}

type streamAccess struct {
	identityFixture
	admin *http.Cookie
	stall *stallingReads
	logs  *identityLog
}

func newStreamAccess(t *testing.T) streamAccess {
	t.Helper()
	a := streamAccess{stall: &stallingReads{}, logs: &identityLog{}}
	logger := slog.New(slog.NewTextHandler(a.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	a.identityFixture = identitySeeded(t, logger, func(p *identityParts) {
		p.settings.TrustNetwork = true
		a.stall.AccountStore, p.reads = p.reads, a.stall
	})
	a.admin = a.session(t, "admin", identityAdminID, "password", time.Now())
	return a
}

func (a streamAccess) turnOff(t *testing.T) {
	t.Helper()
	by := storage.Attribution{Actor: identityAdminID}
	identityMust(t, a.store.SetAuthMode(t.Context(), storage.AuthModeOff, time.Now(), by))
}

func (a streamAccess) posting(t *testing.T, path string, cookie *http.Cookie) func() {
	t.Helper()
	return func() { a.call(t, "POST "+path, "", http.StatusNoContent, "", cookie) }
}

func (a streamAccess) tokenStream(t *testing.T, members ...string) (r *http.Request, accountID, tokenID string) {
	t.Helper()
	accountID = a.serviceAccount(t, a.admin, "ci")
	body := identityBody(append([]string{"name", "ci"}, members...)...)
	rec := a.call(t, "POST "+identityTokens(accountID), body, http.StatusCreated, "", a.admin)
	var issued issuedAPITokenResponse
	identityMust(t, json.Unmarshal(rec.Body.Bytes(), &issued))
	return identityBearerRequest(t, "GET /api/v1/events", issued.Token), accountID, issued.ID
}

type servedStream struct {
	w             *streamAccessWriter
	cancel        context.CancelFunc
	done          chan struct{}
	opened, ended time.Time
}

func (a streamAccess) serve(t *testing.T, r *http.Request, frameTime time.Duration) *servedStream {
	t.Helper()
	ctx, cancel := context.WithCancel(r.Context())
	s := &servedStream{
		w:      &streamAccessWriter{frameTime: frameTime, header: http.Header{}, third: make(chan struct{})},
		cancel: cancel,
		done:   make(chan struct{}),
		opened: time.Now(),
	}
	go func() {
		defer close(s.done)
		a.handler.ServeHTTP(s.w, r.WithContext(ctx))
		s.ended = time.Now()
	}()
	t.Cleanup(func() {
		cancel()
		waittest.Receive(t, s.done, "end of the canceled stream")
	})
	return s
}

func (a streamAccess) end(t *testing.T, s *servedStream) (after time.Duration, reason string) {
	t.Helper()
	// Longer than waittest.HangGuard, because a token may expire minutes of fake time after the open.
	if _, ok := waittest.ReceiveWithin(s.done, 10*waittest.HangGuard); !ok {
		t.Fatalf("stream still open after %v", 10*waittest.HangGuard)
	}
	_, record, _ := strings.Cut(a.logs.String(), `msg="event stream closed"`)
	_, reason, _ = strings.Cut(record, " reason=")
	reason, _, _ = strings.Cut(reason, " ")
	return s.ended.Sub(s.opened), reason
}

func (a streamAccess) failedReads() int {
	return strings.Count(a.logs.String(), `msg="failed to read authentication state"`)
}

type streamScene struct {
	stream         *http.Request
	change, verify func()
}

func streamRequest(t *testing.T, cookies ...*http.Cookie) *http.Request {
	t.Helper()
	return identityRequest(t, "GET /api/v1/events", "", cookies...)
}

func TestStreamAccessEnds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		arrange     func(*testing.T, streamAccess) streamScene
		after       time.Duration
		reason      string
		failedReads int
	}{
		{
			name: "own sign-out",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				return streamScene{stream: streamRequest(t, a.admin), change: a.posting(t, "/api/v1/auth/sign-out", a.admin)}
			},
			reason: streamEndAccessEnded,
		},
		{
			name: "user disabled",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				a.user(t, "vic")
				viewer := a.session(t, "viewer", "id-vic", "password", time.Now())
				return streamScene{stream: streamRequest(t, viewer), change: a.posting(t, "/api/v1/users/id-vic/disable", a.admin)}
			},
			reason: streamEndAccessEnded,
		},
		{
			name: "token revoked",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				r, account, token := a.tokenStream(t)
				return streamScene{stream: r, change: a.posting(t, identityTokens(account)+"/"+token+"/revoke", a.admin)}
			},
			reason: streamEndAccessEnded,
		},
		{
			name: "service account disabled",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				r, account, _ := a.tokenStream(t)
				return streamScene{stream: r, change: a.posting(t, "/api/v1/service-accounts/"+account+"/disable", a.admin)}
			},
			reason: streamEndAccessEnded,
		},
		{
			name: "personal token after a password reset",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				a.user(t, "vic")
				a.password(t, "vic")
				viewer := a.session(t, "viewer", "id-vic", "password", time.Now())
				rec := a.call(t, "POST /api/v1/auth/tokens", identityBody("name", "ci"), http.StatusCreated, "", viewer)
				var issued issuedAPITokenResponse
				identityMust(t, json.Unmarshal(rec.Body.Bytes(), &issued))
				reset := a.link(t, a.admin, "id-vic", "reset")
				r := identityBearerRequest(t, "GET /api/v1/events", issued.Token)
				return streamScene{stream: r, change: func() { a.exchange(t, reset, identityPassword, http.StatusNoContent, "") }}
			},
			reason: streamEndAccessEnded,
		},
		{
			name: "authentication turned on for a network caller",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				a.turnOff(t)
				return streamScene{stream: streamRequest(t), change: func() {
					r := identityRequest(t, "POST /host/authentication/on", "")
					a.expect(t, r.WithContext(auth.WithHostPeer(r.Context())), http.StatusNoContent, "")
				}}
			},
			reason: streamEndAccessEnded,
		},
		{
			name: "token expired",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				opened := time.Now()
				r, account, _ := a.tokenStream(t, "expires_at", opened.Add(100*time.Second).Format(time.RFC3339))
				return streamScene{stream: r, verify: func() {
					tokens, err := a.store.ListAPITokens(t.Context(), account)
					identityMust(t, err)
					if got := tokens[0].LastUsedAt.Sub(opened); got != time.Minute {
						t.Errorf("stored last use of the token = %v after the open, want %v", got, time.Minute)
					}
				}}
			},
			after:  105 * time.Second,
			reason: streamEndAccessEnded,
		},
		{
			name: "role binding deleted in the store",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				r, account, _ := a.tokenStream(t)
				return streamScene{stream: r, change: func() {
					db, err := sql.Open("sqlite", a.path)
					identityMust(t, err)
					defer func() { _ = db.Close() }()
					_, err = db.ExecContext(t.Context(), "DELETE FROM role_bindings WHERE principal_id = ?", account)
					identityMust(t, err)
				}}
			},
			after:  15 * time.Second,
			reason: streamEndAccessEnded,
		},
		{
			name: "session idle past its timeout",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				idle := a.session(t, "idle", identityAdminID, "password", time.Now().Add(20*time.Second-12*time.Hour))
				return streamScene{stream: streamRequest(t, idle)}
			},
			after:  30 * time.Second,
			reason: streamEndAccessEnded,
		},
		{
			name: "reads block",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				r, _, _ := a.tokenStream(t)
				return streamScene{stream: r, change: func() { a.stall.stalled.Store(true) }}
			},
			after:       16 * time.Second,
			reason:      streamEndAccessUnverified,
			failedReads: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				a := newStreamAccess(t)
				scene := tt.arrange(t, a)
				s := a.serve(t, scene.stream, 0)
				synctest.Wait()
				select {
				case <-s.done:
					t.Fatalf("stream ended at the open: %s", a.logs)
				default:
				}
				if scene.change != nil {
					scene.change()
				}

				after, reason := a.end(t, s)

				if after != tt.after || reason != tt.reason {
					t.Errorf("stream ended after %v with reason %q, want %v with %q", after, reason, tt.after, tt.reason)
				}
				if got := a.failedReads(); got != tt.failedReads {
					t.Errorf("failed read records = %d, want %d: %s", got, tt.failedReads, a.logs)
				}
				if scene.verify != nil {
					scene.verify()
				}
			})
		})
	}
}

func TestStreamAccessStaysOpen(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		arrange     func(*testing.T, streamAccess) streamScene
		failedReads int
	}{
		{
			name: "another user disabled",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				a.user(t, "vic")
				return streamScene{stream: streamRequest(t, a.admin), change: a.posting(t, "/api/v1/users/id-vic/disable", a.admin)}
			},
		},
		{
			name: "reads fail while the start state says off",
			arrange: func(t *testing.T, a streamAccess) streamScene {
				a.turnOff(t)
				identityMust(t, a.chain.KeepStartState(t.Context()))
				return streamScene{stream: streamRequest(t), change: func() { identityMust(t, a.reads.Close()) }}
			},
			failedReads: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				a := newStreamAccess(t)
				scene := tt.arrange(t, a)
				s := a.serve(t, scene.stream, 0)
				synctest.Wait()
				scene.change()

				waittest.Never(t, s.done, 31*time.Second, "end of the stream")

				flushed, _, _ := s.w.sent()
				if got := strings.Count(flushed, "event: heartbeat\n"); got != 2 {
					t.Errorf("heartbeats in 31s = %d, want 2", got)
				}
				s.cancel()
				if _, reason := a.end(t, s); reason != streamEndClientGone {
					t.Errorf("end reason = %q, want %q", reason, streamEndClientGone)
				}
				if got := a.failedReads(); got != tt.failedReads {
					t.Errorf("failed read records = %d, want %d: %s", got, tt.failedReads, a.logs)
				}
			})
		})
	}
}

func TestStreamAccessCatchUp(t *testing.T) {
	t.Parallel()

	const events = 40
	tests := []struct {
		name   string
		expiry time.Duration
		within time.Duration
	}{
		{name: "token revoked", within: 5 * time.Second},
		{name: "token expired", expiry: 20 * time.Second, within: 20 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				a := newStreamAccess(t)
				src := &runSource{}
				src.add(runA, bulkEvents(1, events)...)
				a.server.runEventsAfterFn = src.after
				var members []string
				if tt.expiry > 0 {
					members = []string{"expires_at", time.Now().Add(tt.expiry).Format(time.RFC3339)}
				}
				r, account, token := a.tokenStream(t, members...)
				r.URL.RawQuery = "run=" + runA
				s := a.serve(t, r, 1900*time.Millisecond)
				accessEnded := s.opened.Add(tt.expiry)
				if tt.expiry == 0 {
					waittest.Receive(t, s.w.third, "third frame")
					accessEnded = time.Now()
					a.posting(t, identityTokens(account)+"/"+token+"/revoke", a.admin)()
				}

				_, reason := a.end(t, s)

				flushed, unflushed, begun := s.w.sent()
				if reason != streamEndAccessEnded {
					t.Errorf("end reason = %q, want %q", reason, streamEndAccessEnded)
				}
				if got := begun[len(begun)-1].Sub(accessEnded); got > tt.within {
					t.Errorf("last write began %v after access ended, want at most %v", got, tt.within)
				}
				if got := strings.Count(flushed, "event: agent_event\n"); got == 0 || got >= events {
					t.Errorf("agent events delivered = %d, want some and fewer than %d", got, events)
				}
				if unflushed != 0 {
					t.Errorf("unflushed bytes at return = %d, want 0", unflushed)
				}
			})
		})
	}
}
