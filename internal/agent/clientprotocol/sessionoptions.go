package clientprotocol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/agent/agentcore"
	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/redact"
	"github.com/sortie-ai/sortie/internal/registry"
)

// selectOption decodes any select option from the raw payload the generated
// sessionConfigOption union keeps.
type selectOption struct {
	ID       sessionConfigId              `json:"id"`
	Category *sessionConfigOptionCategory `json:"category,omitempty"`
	sessionConfigSelect
}

const configOptionsKey = "config_options"

const configOptionsWrongType = "agent-client-protocol.config_options.wrong_type"

// configOptionsSetting reads the config_options map of the settings block:
// session option ids to the value ids to set. An absent or null key yields no
// entries; the first fault in id order is returned, so the verdict is stable
// across runs. A fault names the key and never a value.
func configOptionsSetting(settings map[string]any) (map[string]string, *settingFault) {
	raw, present := settings[configOptionsKey]
	if !present || raw == nil {
		return nil, nil
	}

	table, ok := raw.(map[string]any)
	if !ok {
		return nil, &settingFault{
			check:   configOptionsWrongType,
			message: "agent-client-protocol.config_options must be a mapping of session option ids to values",
		}
	}

	entries := make(map[string]string, len(table))
	for _, id := range slices.Sorted(maps.Keys(table)) {
		value, ok := table[id].(string)
		if !ok {
			return nil, &settingFault{
				check:   configOptionsWrongType,
				message: "agent-client-protocol.config_options." + id + " must be a string",
			}
		}
		entries[id] = value
	}
	return entries, nil
}

// setConfigOptionRequest is the value-id arm of session/set_config_option. The
// generator cannot emit the request, and the schema uses a type member only
// for boolean options, which this kind never sets.
type setConfigOptionRequest struct {
	SessionID sessionId            `json:"sessionId"`
	ConfigID  sessionConfigId      `json:"configId"`
	Value     sessionConfigValueId `json:"value"`
}

// selectReasoningOption returns the first select option, in sent order, whose
// category is thought_level. It never looks at the option id: ids are the
// runtime's choice and differ between runtimes.
func selectReasoningOption(options []sessionConfigOption) (selectOption, bool) {
	for _, option := range selectOptions(options) {
		if option.Category != nil && *option.Category == sessionConfigOptionCategoryThoughtLevel {
			return option, true
		}
	}
	return selectOption{}, false
}

// selectModelOption returns the first select option, in sent order, whose
// category is model. It never looks at the option id, as selectReasoningOption
// does not.
func selectModelOption(options []sessionConfigOption) (selectOption, bool) {
	for _, option := range selectOptions(options) {
		if option.Category != nil && *option.Category == sessionConfigOptionCategoryModel {
			return option, true
		}
	}
	return selectOption{}, false
}

func selectOptions(options []sessionConfigOption) []selectOption {
	var selects []selectOption
	for _, option := range options {
		if option.Type != sessionConfigOptionSelect {
			continue
		}
		var decoded selectOption
		if json.Unmarshal(option.Remainder, &decoded) != nil {
			continue
		}
		selects = append(selects, decoded)
	}
	return selects
}

// configOptionsOf reads the configOptions member of a session result. An
// absent, null or non-array member means no options, and an element that does
// not decode is skipped.
func configOptionsOf(result json.RawMessage) []sessionConfigOption {
	var envelope struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if json.Unmarshal(result, &envelope) != nil {
		return nil
	}
	var elems []json.RawMessage
	if json.Unmarshal(envelope.ConfigOptions, &elems) != nil {
		return nil
	}
	options := make([]sessionConfigOption, 0, len(elems))
	for _, elem := range elems {
		var option sessionConfigOption
		if json.Unmarshal(elem, &option) == nil {
			options = append(options, option)
		}
	}
	return options
}

func offeredValues(option selectOption) []string {
	var values []string
	for _, entry := range option.Options.Ungrouped {
		values = append(values, string(entry.Value))
	}
	for _, group := range option.Options.Grouped {
		for _, entry := range group.Options {
			values = append(values, string(entry.Value))
		}
	}
	return values
}

// excludedFromEntries reports whether an option belongs to the model or the
// reasoning level, which an operator entry never sets.
func excludedFromEntries(option selectOption) bool {
	if option.Category == nil {
		return false
	}
	return *option.Category == sessionConfigOptionCategoryModel || *option.Category == sessionConfigOptionCategoryThoughtLevel
}

// nextEntryTarget returns the first select option, in sent order, that a
// pending entry names and an entry may set.
func nextEntryTarget(options []sessionConfigOption, pending map[string]string) (selectOption, bool) {
	for _, option := range selectOptions(options) {
		if _, named := pending[string(option.ID)]; named && !excludedFromEntries(option) {
			return option, true
		}
	}
	return selectOption{}, false
}

// advertised lists the ids of the select options an entry may name, in sent
// order, so an operator can correct a misspelled id.
func advertised(options []sessionConfigOption) string {
	var ids []string
	for _, option := range selectOptions(options) {
		if !excludedFromEntries(option) {
			ids = append(ids, string(option.ID))
		}
	}
	return strings.Join(ids, ", ")
}

// setSessionOption sets one select option to value and returns the option
// list in force afterwards. It is the only sender of session/set_config_option.
// Every outcome that leaves the value unapplied goes to report and returns the
// list unchanged; only a lost connection or the end of the start's own context
// returns an error.
func setSessionOption(ctx context.Context, state *sessionState, sessionID sessionId, option selectOption, value string, current []sessionConfigOption, report func(agentcore.NotAppliedReason, ...slog.Attr)) ([]sessionConfigOption, *domain.AgentError) {
	offered := offeredValues(option)
	if !slices.Contains(offered, value) {
		report(agentcore.NotAppliedNotOffered, slog.String("offered", strings.Join(offered, ", ")))
		return current, nil
	}

	bound := agentcore.ReadTimeout(state.agentConfig)
	callCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()

	req := setConfigOptionRequest{SessionID: sessionID, ConfigID: option.ID, Value: sessionConfigValueId(value)}
	resp, err := state.conn.Call(callCtx, methodSessionSetConfigOption, req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && callCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			report(agentcore.NotAppliedNoAnswer, slog.Int64("read_timeout_ms", bound.Milliseconds()))
			return current, nil
		}
		return current, translateCallError(state, err, callCtx, ctx)
	}
	if resp.Error != nil {
		report(agentcore.NotAppliedRejected, slog.String("agent_error", fmt.Sprintf("%d: %s", resp.Error.Code, quoteJSONRPCError(resp.Error))))
		return current, nil
	}

	updated := configOptionsOf(resp.Result)
	if updated == nil {
		return current, nil
	}
	for _, listed := range selectOptions(updated) {
		if listed.ID == option.ID && string(listed.CurrentValue) != value {
			report(agentcore.NotAppliedOtherValue, slog.String("current", string(listed.CurrentValue)))
			break
		}
	}
	return updated, nil
}

// logHeldOptions names the runtime-private options a continued session holds
// at a value no entry set. Only the runtime's own categories qualify: other
// options always hold a value and would log on every continuation.
func logHeldOptions(logger *slog.Logger, current []sessionConfigOption, entries map[string]string) {
	for _, option := range selectOptions(current) {
		if option.Category == nil || !strings.HasPrefix(string(*option.Category), "_") || option.CurrentValue == "" {
			continue
		}
		if _, named := entries[string(option.ID)]; named {
			continue
		}
		logger.Info("continued session keeps the agent's session option",
			slog.String("agent_kind", kindName),
			slog.String("option", string(option.ID)),
			slog.String("current", string(option.CurrentValue)),
		)
	}
}

// modelFailure builds the start failure for a configured model the session did
// not confirm. It reads the outcome from the reason and the detail attributes
// setSessionOption reports, so the message and the warning records of the other
// options carry the same facts.
func modelFailure(model, optionID string, reason agentcore.NotAppliedReason, detail []slog.Attr) *domain.AgentError {
	subject := kindName + "." + registry.ModelKey + " " + strconv.Quote(model)
	detailText := func(key string) string {
		for _, attr := range detail {
			if attr.Key == key {
				return attr.Value.String()
			}
		}
		return ""
	}

	switch reason {
	case agentcore.NotAppliedNotOffered:
		offered := redact.Truncate(detailText("offered"), messageTruncateLimit)
		return &domain.AgentError{
			Kind:    domain.ErrResponseError,
			Message: subject + " is not offered by the agent's model option " + strconv.Quote(optionID) + ", which offers " + offered,
		}
	case agentcore.NotAppliedRejected:
		return &domain.AgentError{
			Kind:    domain.ErrResponseError,
			Message: subject + " was refused by the agent with error " + detailText("agent_error"),
		}
	case agentcore.NotAppliedNoAnswer:
		return &domain.AgentError{
			Kind:    domain.ErrResponseTimeout,
			Message: subject + " got no answer from the agent within " + detailText("read_timeout_ms") + " ms",
		}
	default:
		current := detailText("current")
		if current == "" {
			return &domain.AgentError{
				Kind:    domain.ErrResponseError,
				Message: subject + " was not applied, because the agent's answer lists no current model",
			}
		}
		return &domain.AgentError{
			Kind:    domain.ErrResponseError,
			Message: subject + " was not applied, because the agent reports " + strconv.Quote(current) + " as its current model",
		}
	}
}

// applyModel sets the configured model on the session's model option and
// returns the option list in force afterwards. A model the session does not
// confirm fails the start, because a run that silently uses another model
// misstates its cost and the usage-limit hold that follow the model. A session
// that lists no model option starts with a warning and runs the model its
// launch selects.
func applyModel(ctx context.Context, state *sessionState, logger *slog.Logger, sessionID sessionId, current []sessionConfigOption, continued bool) ([]sessionConfigOption, *domain.AgentError) {
	model := state.configuredModel
	target, found := selectModelOption(current)

	if model == "" {
		if continued && found && target.CurrentValue != "" {
			logger.Info("continued session keeps the agent's model",
				slog.String("agent_kind", kindName),
				slog.String("option", string(target.ID)),
				slog.String("current", string(target.CurrentValue)),
			)
		}
		return current, nil
	}
	if !found {
		agentcore.WarnModelNotApplied(logger, kindName, model, agentcore.NotAppliedNoOption)
		return current, nil
	}

	// No fallback list: an answer without its own list must not pass on the
	// opening list, which may already show the configured model as current.
	var failure *domain.AgentError
	updated, err := setSessionOption(ctx, state, sessionID, target, model, nil, func(reason agentcore.NotAppliedReason, detail ...slog.Attr) {
		failure = modelFailure(model, string(target.ID), reason, detail)
	})
	if err != nil {
		return current, err
	}
	if failure == nil {
		failure = unconfirmedModel(model, target.ID, updated)
	}
	if failure != nil {
		return current, failure
	}
	return updated, nil
}

// unconfirmedModel fails a set the answer does not confirm: an answer that
// lists no model option under the target's id, or lists it at another value,
// leaves the model that runs unknown.
func unconfirmedModel(model string, optionID sessionConfigId, updated []sessionConfigOption) *domain.AgentError {
	for _, listed := range selectOptions(updated) {
		if listed.ID == optionID {
			if string(listed.CurrentValue) == model {
				return nil
			}
			return modelFailure(model, string(optionID), agentcore.NotAppliedOtherValue, []slog.Attr{slog.String("current", string(listed.CurrentValue))})
		}
	}
	return modelFailure(model, string(optionID), agentcore.NotAppliedOtherValue, nil)
}

// applySessionOptions sets every config_options entry, then the model, then
// effort, before the session's first prompt. The model follows the entries
// because a named agent an entry selects can carry a model of its own, and it
// precedes effort because a model change can change the levels the session
// offers. Each answer's option list replaces the one before it for every later
// check, because setting one option can change what another lists. An entry or
// a level that stays unapplied is a warning. A model the session does not
// confirm, a lost connection and the end of the start's own context return an
// error.
func applySessionOptions(ctx context.Context, state *sessionState, effort string, sessionID sessionId, opened json.RawMessage, continued bool) *domain.AgentError {
	logger := logging.WithSession(state.logger, string(sessionID))
	current := configOptionsOf(opened)
	pending := maps.Clone(state.configOptions)

	for {
		option, found := nextEntryTarget(current, pending)
		if !found {
			break
		}
		id, value := string(option.ID), pending[string(option.ID)]
		delete(pending, id)

		var err *domain.AgentError
		current, err = setSessionOption(ctx, state, sessionID, option, value, current, func(reason agentcore.NotAppliedReason, detail ...slog.Attr) {
			agentcore.WarnSessionOptionNotApplied(logger, kindName, id, value, reason, detail...)
		})
		if err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(pending)) {
		agentcore.WarnSessionOptionNotApplied(logger, kindName, id, pending[id], agentcore.NotAppliedNoOption,
			slog.String("advertised", advertised(current)))
	}

	if continued {
		logHeldOptions(logger, current, state.configOptions)
	}

	current, modelErr := applyModel(ctx, state, logger, sessionID, current, continued)
	if modelErr != nil {
		return modelErr
	}

	target, found := selectReasoningOption(current)
	if effort == "" {
		if continued && found && target.CurrentValue != "" {
			logger.Info("continued session keeps the agent's reasoning level",
				slog.String("agent_kind", kindName),
				slog.String("option", string(target.ID)),
				slog.String("current", string(target.CurrentValue)),
			)
		}
		return nil
	}

	reportEffort := func(reason agentcore.NotAppliedReason, detail ...slog.Attr) {
		if reason != agentcore.NotAppliedNoOption {
			detail = append([]slog.Attr{slog.String("option", string(target.ID))}, detail...)
		}
		agentcore.WarnEffortNotApplied(logger, kindName, effort, reason, detail...)
	}
	if !found {
		reportEffort(agentcore.NotAppliedNoOption, slog.String("advertised", advertised(current)))
		return nil
	}
	_, err := setSessionOption(ctx, state, sessionID, target, effort, current, reportEffort)
	return err
}
