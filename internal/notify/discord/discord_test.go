package discord

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
	"github.com/sortie-ai/sortie/internal/registry"
)

const operatorHeader = "[INFO] PROJ-1: session.started\nSortie session started."

type receivedRequest struct {
	method string
	body   []byte
}

func serve(t *testing.T, status int) (*httptest.Server, chan receivedRequest) {
	t.Helper()

	requests := make(chan receivedRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- receivedRequest{method: r.Method, body: body}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, requests
}

func TestNewNotifier_RejectsMissingWebhookURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config map[string]any
	}{
		{"webhook_url absent", map[string]any{}},
		{"webhook_url null", map[string]any{"webhook_url": nil}},
		{"webhook_url empty", map[string]any{"webhook_url": ""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := newNotifier(tt.config)

			const want = "discord notifier: webhook_url is required"
			if err == nil || err.Error() != want {
				t.Fatalf("newNotifier(%v) error = %v, want %q", tt.config, err, want)
			}
		})
	}
}

func snowflakes(n int) (ids []any, asJSON string) {
	quoted := make([]string, n)
	ids = make([]any, n)
	for i := range n {
		id := fmt.Sprint(100000000000000000 + i)
		ids[i], quoted[i] = id, `"`+id+`"`
	}
	return ids, "[" + strings.Join(quoted, ",") + "]"
}

func TestNotifier_Send(t *testing.T) {
	t.Parallel()

	hundredIDs, hundredJSON := snowflakes(100)

	tests := []struct {
		name         string
		status       int
		statement    string
		extra        map[string]any
		viaSendText  bool
		text         string
		wantContent  string
		wantMentions string
		wantErr      bool
	}{
		{name: "204 posts the rendering", status: http.StatusNoContent, wantContent: operatorHeader},
		{name: "404 returns an error", status: http.StatusNotFound, wantContent: operatorHeader, wantErr: true},
		{name: "2100 character statement is cut to 2000", status: http.StatusNoContent, statement: strings.Repeat("a", 2100), wantContent: (operatorHeader + "\n\n" + strings.Repeat("a", 2100))[:2000]},
		{name: "SendText with the operator text posts what Send posts", status: http.StatusNoContent, viaSendText: true, wantContent: operatorHeader},
		{name: "SendText cuts a 2100 character text to 2000", status: http.StatusNoContent, viaSendText: true, text: strings.Repeat("a", 2100), wantContent: strings.Repeat("a", 2000)},
		{
			name:         "null allowed_mentions keeps parse empty",
			extra:        map[string]any{"allowed_mentions": nil},
			wantContent:  operatorHeader,
			wantMentions: `{"parse":[]}`,
		},
		{
			name: "listed ids go out as decimal strings with no parse key",
			extra: map[string]any{"allowed_mentions": map[string]any{
				"users": []any{"111111111111111111", 222222222222222222, int64(333333333333333333), uint64(18446744073709551615)},
				"roles": []any{"444444444444444444"},
			}},
			wantContent:  operatorHeader,
			wantMentions: `{"users":["111111111111111111","222222222222222222","333333333333333333","18446744073709551615"],"roles":["444444444444444444"]}`,
		},
		{
			name:         "a padded string id goes out trimmed",
			extra:        map[string]any{"allowed_mentions": map[string]any{"users": []any{" \t555555555555555555\n "}}},
			wantContent:  operatorHeader,
			wantMentions: `{"users":["555555555555555555"]}`,
		},
		{
			name:         "a map with no lists keeps parse empty",
			extra:        map[string]any{"allowed_mentions": map[string]any{}},
			wantContent:  operatorHeader,
			wantMentions: `{"parse":[]}`,
		},
		{
			name:         "a list written empty goes out as an empty list",
			extra:        map[string]any{"allowed_mentions": map[string]any{"users": []any{}}},
			wantContent:  operatorHeader,
			wantMentions: `{"users":[]}`,
		},
		{
			name:         "an omitted list is absent",
			extra:        map[string]any{"allowed_mentions": map[string]any{"roles": []any{"666666666666666666"}}},
			wantContent:  operatorHeader,
			wantMentions: `{"roles":["666666666666666666"]}`,
		},
		{
			name:         "100 ids are accepted",
			extra:        map[string]any{"allowed_mentions": map[string]any{"roles": hundredIDs}},
			wantContent:  operatorHeader,
			wantMentions: `{"roles":` + hundredJSON + `}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv, requests := serve(t, cmp.Or(tt.status, http.StatusNoContent))
			config := map[string]any{"webhook_url": srv.URL}
			maps.Copy(config, tt.extra)
			n, err := newNotifier(config)
			if err != nil {
				t.Fatalf("newNotifier: %v", err)
			}
			textNotifier, ok := n.(domain.TextNotifier)
			if !ok {
				t.Fatalf("newNotifier(%v) = %T, want a domain.TextNotifier", config, n)
			}
			notification := domain.Notification{
				Envelope: domain.NotificationEnvelope{Identifier: "PROJ-1", EventType: domain.EventTypeSessionStarted},
				Message:  domain.NotificationMessage{Severity: "info", Facts: domain.SessionStartedFacts{}, AgentText: tt.statement},
			}

			var sendErr error
			if tt.viaSendText {
				sendErr = textNotifier.SendText(context.Background(), notification, cmp.Or(tt.text, render.Notification(notification).Operator))
			} else {
				sendErr = textNotifier.Send(context.Background(), notification)
			}

			if (sendErr != nil) != tt.wantErr {
				t.Fatalf("Send(status %d) error = %v, want error %t", tt.status, sendErr, tt.wantErr)
			}
			req := <-requests
			if req.method != http.MethodPost {
				t.Errorf("Send request method = %q, want %q", req.method, http.MethodPost)
			}
			var got struct {
				Content         string          `json:"content"`
				AllowedMentions json.RawMessage `json:"allowed_mentions"`
			}
			if err := json.Unmarshal(req.body, &got); err != nil {
				t.Fatalf("unmarshal request body %q: %v", req.body, err)
			}
			if got.Content != tt.wantContent {
				t.Errorf("Send content = %.80q, want %.80q", got.Content, tt.wantContent)
			}
			if want := cmp.Or(tt.wantMentions, `{"parse":[]}`); string(got.AllowedMentions) != want {
				t.Errorf("Send allowed_mentions = %.200s, want %.200s", got.AllowedMentions, want)
			}
		})
	}
}

func TestNewNotifier_RejectsInvalidAllowedMentions(t *testing.T) {
	t.Parallel()

	const (
		userID = "918273645501234567"
		roleID = "918273645501234568"
	)
	overLimit, _ := snowflakes(101)

	tests := []struct {
		name     string
		value    any
		wantName string
		ids      []string
	}{
		{"not a mapping", userID, "allowed_mentions", []string{userID}},
		{"a sequence instead of a mapping", []any{userID}, "allowed_mentions", []string{userID}},
		{"a key other than users and roles", map[string]any{"everyone": []any{userID}}, "allowed_mentions", []string{userID}},
		{"users not a sequence", map[string]any{"users": userID}, "allowed_mentions.users", []string{userID}},
		{"more than 100 ids", map[string]any{"users": overLimit}, "allowed_mentions.users", []string{"100000000000000000", "100000000000000100"}},
		{"a mention instead of an id", map[string]any{"users": []any{userID, "<@&" + roleID + ">"}}, "allowed_mentions.users[1]", []string{userID, roleID}},
		{"a role name", map[string]any{"roles": []any{"Release Managers"}}, "allowed_mentions.roles[0]", []string{"Release Managers"}},
		{"a blank string", map[string]any{"users": []any{userID, "  "}}, "allowed_mentions.users[1]", []string{userID}},
		{"a signed digit string", map[string]any{"roles": []any{"-" + roleID}}, "allowed_mentions.roles[0]", []string{roleID}},
		{"a negative integer", map[string]any{"roles": []any{-918273645501234568}}, "allowed_mentions.roles[0]", []string{roleID}},
		{"a bool", map[string]any{"users": []any{userID, userID, true}}, "allowed_mentions.users[2]", []string{userID}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := newNotifier(map[string]any{"webhook_url": "https://discord.example/api/webhooks/1/TOKEN", "allowed_mentions": tt.value})

			if err == nil {
				t.Fatalf("newNotifier(allowed_mentions=%v) error = nil, want a construction error", tt.value)
			}
			if !strings.Contains(err.Error(), tt.wantName) {
				t.Errorf("newNotifier(allowed_mentions=%v) error = %q, want it to name %q", tt.value, err, tt.wantName)
			}
			for _, id := range tt.ids {
				if strings.Contains(err.Error(), id) {
					t.Errorf("newNotifier(allowed_mentions=%v) error = %q, holds id %q", tt.value, err, id)
				}
			}
		})
	}
}

func TestRegisteredMeta_SendsTextWithoutEscaping(t *testing.T) {
	t.Parallel()

	meta, ok := registry.Notifiers.Meta("discord")

	if !ok || !meta.SendsText || meta.EscapeValue != nil {
		t.Errorf("Notifiers.Meta(discord) = %+v, %t, want SendsText and no EscapeValue", meta, ok)
	}
}
