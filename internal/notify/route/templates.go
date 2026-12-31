package route

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/notify/render"
	"github.com/sortie-ai/sortie/internal/registry"
)

// CompileTemplates compiles the templates and locale of the entry at index.
// It returns a nil set when the entry carries neither key. A failure is a
// [*config.ConfigError] naming the offending field.
func CompileTemplates(index int, entry config.NotificationBackend, notifiers NotifierRegistry) (*render.Templates, error) {
	if entry.Templates == nil && entry.Locale == nil {
		return nil, nil
	}

	role, meta := render.RolePublic, registry.NotifierMeta{SendsText: true}
	if entry.Kind != domain.TrackerCommentKind {
		if _, err := lookupConstructor(index, entry.Kind, notifiers); err != nil {
			return nil, err
		}
		role = render.RoleOperator
		meta, _ = notifiers.Meta(entry.Kind)
	}

	set, err := render.Compile(templateSource(index, entry, role, meta), "")
	if err != nil {
		return nil, configError(err)
	}
	return set, nil
}

func templateSource(index int, entry config.NotificationBackend, role render.Role, meta registry.NotifierMeta) render.Source {
	return render.Source{
		Field:       fmt.Sprintf("notifications[%d]", index),
		Kind:        entry.Kind,
		Role:        role,
		SendsText:   meta.SendsText,
		Events:      entry.Events,
		Templates:   entry.Templates,
		Locale:      entry.Locale,
		EscapeValue: meta.EscapeValue,
	}
}

func configError(err error) error {
	if checkErr, ok := errors.AsType[*render.CheckError](err); ok {
		return &config.ConfigError{Field: checkErr.Field, Message: checkErr.Message}
	}
	return err
}

// TemplateAdvisories reports, for each entry whose templates compile, each
// session.stopped template that never shows the agent's statement. An entry
// that fails to compile yields none; validation reports it.
func TemplateAdvisories(entries []config.NotificationBackend, notifiers NotifierRegistry) []config.Advisory {
	var advisories []config.Advisory
	for i, entry := range entries {
		set, err := CompileTemplates(i, entry, notifiers)
		if err != nil || set == nil {
			continue
		}
		for _, warning := range set.Warnings() {
			advisories = append(advisories, config.Advisory{
				Check:   warning.Field + ".agent_text",
				Text:    warning.Field + " never shows the agent's statement; print agent_text or include sortie.default in the template",
				Message: "notification template omits the agent statement",
				Attrs:   []slog.Attr{slog.String("setting", warning.Field)},
			})
		}
	}
	return advisories
}

// AgentMessageNotifier returns notifier wrapped so that its agent.message
// text comes from the entry's template. A template the check rejects logs one
// warning and the destination keeps the built-in text. A nil logger falls
// back to [slog.Default].
func AgentMessageNotifier(index int, entry config.NotificationBackend, notifier domain.Notifier, meta registry.NotifierMeta, logger *slog.Logger) domain.Notifier {
	if entry.Templates == nil && entry.Locale == nil {
		return notifier
	}
	if logger == nil {
		logger = slog.Default()
	}

	source := templateSource(index, entry, render.RoleOperator, meta)
	set, err := render.Compile(source, domain.EventAgentMessage)
	if err != nil {
		logger.Warn("notification template rejected",
			slog.String("destination", source.Field),
			slog.Any("error", err))
		return notifier
	}
	return templatedNotifier{notifier: notifier, templates: set, logger: logger}
}

// templatedNotifier sends template text for the events its templates cover
// and the wrapped notifier's own text for every other event.
type templatedNotifier struct {
	notifier  domain.Notifier
	templates *render.Templates
	logger    *slog.Logger
}

func (t templatedNotifier) Send(ctx context.Context, n domain.Notification) error {
	return sendTo(ctx, t.notifier, t.templates, n, t.logger)
}

// sendTo delivers n through notifier with the template's text when templates
// cover n and the notifier sends text, and through Send otherwise.
func sendTo(ctx context.Context, notifier domain.Notifier, templates *render.Templates, n domain.Notification, logger *slog.Logger) error {
	if templates == nil {
		return notifier.Send(ctx, n)
	}
	textNotifier, ok := notifier.(domain.TextNotifier)
	if !ok {
		return notifier.Send(ctx, n)
	}
	text, templated := templates.Text(n, logger)
	if !templated {
		return notifier.Send(ctx, n)
	}
	return textNotifier.SendText(ctx, n, text)
}
