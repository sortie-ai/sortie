// Package discord implements [domain.TextNotifier] for a Discord channel
// webhook. It posts the operator rendering of a notification, or an operator
// template's text, as the message content. Every mention is off unless the
// entry's allowed_mentions lists the users and roles that may ping.
//
// The webhook token is part of the URL, so it appears only in the endpoint
// handed to [notifyhttp.NewClient], which keeps the URL out of every error
// it returns. The package imports no logger. A text longer than the content
// limit is cut, never rejected or split.
package discord

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/notifyhttp"
	"github.com/sortie-ai/sortie/internal/notify/render"
	"github.com/sortie-ai/sortie/internal/registry"
	"github.com/sortie-ai/sortie/internal/typeutil"
)

var _ domain.TextNotifier = (*notifier)(nil)

// maxContentLength is the content limit in UTF-16 code units. Discord names
// no unit, and a UTF-16 count cut at a rune boundary is accepted whether
// Discord counts code points or UTF-16 code units.
const maxContentLength = 2000

// maxMentionIDs is Discord's limit on each of the users and roles lists.
const maxMentionIDs = 100

func init() {
	registry.Notifiers.RegisterWithMeta("discord", newNotifier, registry.NotifierMeta{SendsText: true})
}

// notifier is immutable after construction, so Send is safe for
// concurrent use.
type notifier struct {
	client   *notifyhttp.Client
	mentions allowedMentions
}

// executeWebhookRequest is the whole JSON body.
type executeWebhookRequest struct {
	Content         string          `json:"content"`
	AllowedMentions allowedMentions `json:"allowed_mentions"`
}

// allowedMentions is the allowed_mentions member of the body. Discord
// rejects parse beside users or roles, and a null parse does not turn mention
// parsing off, so omitzero drops a nil list and writes a non-nil empty one
// as [].
type allowedMentions struct {
	Parse []string `json:"parse,omitzero"`
	Users []string `json:"users,omitzero"`
	Roles []string `json:"roles,omitzero"`
}

// newNotifier constructs a discord [domain.Notifier] from the entry's
// pass-through config. It requires a non-empty webhook_url, makes no
// network call, and puts no field value in an error.
func newNotifier(config map[string]any) (domain.Notifier, error) {
	endpoint, err := typeutil.RequiredString(config, "webhook_url")
	if err != nil {
		return nil, fmt.Errorf("discord notifier: %w", err)
	}
	mentions, err := mentionsFrom(config)
	if err != nil {
		return nil, fmt.Errorf("discord notifier: %w", err)
	}
	return &notifier{client: notifyhttp.NewClient(endpoint), mentions: mentions}, nil
}

// mentionsFrom reads allowed_mentions: an absent key turns every mention off,
// a present one allows exactly the users and roles it lists. An error never
// holds an id, because an id may identify a person.
func mentionsFrom(config map[string]any) (allowedMentions, error) {
	raw := config["allowed_mentions"]
	if raw == nil {
		return allowedMentions{Parse: []string{}}, nil
	}
	entry, ok := raw.(map[string]any)
	if !ok {
		return allowedMentions{}, fmt.Errorf("allowed_mentions: expected mapping, got %s", typeutil.DescribeYAMLType(raw))
	}
	for key := range entry {
		if key != "users" && key != "roles" {
			return allowedMentions{}, fmt.Errorf("allowed_mentions: unknown key %q; valid: users, roles", key)
		}
	}
	users, err := mentionIDs(entry, "users")
	if err != nil {
		return allowedMentions{}, err
	}
	roles, err := mentionIDs(entry, "roles")
	if err != nil {
		return allowedMentions{}, err
	}
	if users == nil && roles == nil {
		return allowedMentions{Parse: []string{}}, nil
	}
	return allowedMentions{Users: users, Roles: roles}, nil
}

// mentionIDs reads one list. An absent list yields nil and an empty one a
// non-nil empty slice.
func mentionIDs(entry map[string]any, key string) ([]string, error) {
	raw := entry[key]
	if raw == nil {
		return nil, nil
	}
	seq, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("allowed_mentions.%s: expected sequence, got %s", key, typeutil.DescribeYAMLType(raw))
	}
	if len(seq) > maxMentionIDs {
		return nil, fmt.Errorf("allowed_mentions.%s: at most %d ids are allowed", key, maxMentionIDs)
	}
	ids := make([]string, 0, len(seq))
	for i, elem := range seq {
		id, err := mentionID(elem)
		if err != nil {
			return nil, fmt.Errorf("allowed_mentions.%s[%d]: %w", key, i, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// mentionID returns one id as a decimal string. A non-numeric id would make
// Discord reject every request to the webhook, so it is refused here.
func mentionID(elem any) (string, error) {
	switch v := elem.(type) {
	case string:
		id := strings.TrimSpace(v)
		if id == "" || strings.ContainsFunc(id, func(r rune) bool { return r < '0' || r > '9' }) {
			return "", fmt.Errorf("an id must be one or more ASCII digits")
		}
		return id, nil
	case int:
		return nonNegativeID(int64(v))
	case int64:
		return nonNegativeID(v)
	case uint64:
		return strconv.FormatUint(v, 10), nil
	default:
		return "", fmt.Errorf("expected string or integer, got %s", typeutil.DescribeYAMLType(elem))
	}
}

func nonNegativeID(v int64) (string, error) {
	if v < 0 {
		return "", fmt.Errorf("an id must not be negative")
	}
	return strconv.FormatInt(v, 10), nil
}

func (n *notifier) Send(ctx context.Context, notification domain.Notification) error {
	return n.SendText(ctx, notification, render.Notification(notification).Operator)
}

// SendText posts text cut to the content limit. A non-2xx response or a
// transport failure yields a classified error that omits the URL.
func (n *notifier) SendText(ctx context.Context, _ domain.Notification, text string) error {
	return n.client.PostJSON(ctx, executeWebhookRequest{
		Content:         render.TruncateUTF16(text, maxContentLength),
		AllowedMentions: n.mentions,
	})
}
