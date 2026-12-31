package main

import (
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/registry"
)

var notifierMinimalConfigs = map[string]map[string]any{
	"discord":  {"webhook_url": "https://discord.com/api/webhooks/1/test-token"},
	"slack":    {"webhook_url": "https://hooks.slack.com/services/T000/B000/xxxx"},
	"telegram": {"bot_token": "123456:test-token", "chat_id": -1001234567890},
	"webhook":  {"url": "https://example.com/hook"},
}

func TestNotifierTextSupportMatchesMetadata(t *testing.T) {
	t.Parallel()

	kinds := registry.Notifiers.Kinds()
	if len(kinds) == 0 {
		t.Fatal("registry.Notifiers.Kinds() returned no kinds, want the built-in notifiers main.go blank-imports")
	}

	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			cfg, ok := notifierMinimalConfigs[kind]
			if !ok {
				t.Fatalf("notifier kind %q has no minimal config in notifierMinimalConfigs, want one so its text support is checked", kind)
			}
			ctor, err := registry.Notifiers.Get(kind)
			if err != nil {
				t.Fatalf("registry.Notifiers.Get(%q) = %v, want a constructor", kind, err)
			}
			notifier, err := ctor(cfg)
			if err != nil {
				t.Fatalf("construct %q notifier with %v: %v", kind, cfg, err)
			}
			meta, _ := registry.Notifiers.Meta(kind)

			_, isText := notifier.(domain.TextNotifier)

			if isText != meta.SendsText {
				t.Errorf("%q notifier implements domain.TextNotifier = %v, want %v (Meta.SendsText)", kind, isText, meta.SendsText)
			}
		})
	}
}
