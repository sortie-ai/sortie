package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

const reactionRecoveryMaxCandidates = 200

var _ storage.RunHistoryStore = (*Store)(nil)

// AppendRunHistory inserts a completed run attempt. The input ID is
// ignored; the returned record has the database-assigned ID. It does not
// write [storage.RunHistory.ModelUsage] or [storage.RunHistory.ReportedAmounts].
func (s *Store) AppendRunHistory(ctx context.Context, run storage.RunHistory) (storage.RunHistory, error) {
	return insertRunHistory(ctx, s.db, run)
}

// statementExecer is the part of *sql.DB and *sql.Tx that runs a statement.
type statementExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func nullFloat(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func nullIfEmpty(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

// unratedColumn encodes cost's unrated classes for the unrated_classes column.
func unratedColumn(cost storage.ModelCost) sql.NullString {
	if cost.CostStatus == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: strings.Join(cost.UnratedClasses, ","), Valid: true}
}

// insertRunModelUsage inserts one run_model_usage row per part for runID.
func insertRunModelUsage(ctx context.Context, ex statementExecer, runID int64, parts map[string]storage.ModelTokens, costs map[string]storage.ModelCost) error {
	for model, tokens := range parts {
		cost := costs[model]
		if _, err := ex.ExecContext(ctx,
			`INSERT INTO run_model_usage
				(run_id, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
				 estimated_cost_usd, cost_status, price_source, price_table_version, unrated_classes)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, model, tokens.InputTokens, tokens.OutputTokens, tokens.CacheReadTokens, tokens.CacheWriteTokens,
			nullFloat(cost.EstimatedCostUSD), nullIfEmpty(cost.CostStatus), cost.PriceSource, cost.PriceTableVersion,
			unratedColumn(cost),
		); err != nil {
			return fmt.Errorf("append run model usage for run %d model %q: %w", runID, model, err)
		}
	}
	return nil
}

// QueryRunModelUsage returns the run_model_usage rows of runIDs keyed by run
// ID, each run's rows ordered by model; a run without rows has no key. It
// holds one statement and closes it before returning, so callers pass one
// page of IDs after their own read has closed.
func (s *Store) QueryRunModelUsage(ctx context.Context, runIDs []int64) (map[int64][]storage.RunModelPart, error) {
	parts := make(map[int64][]storage.RunModelPart)
	if len(runIDs) == 0 {
		return parts, nil
	}

	args := make([]any, len(runIDs))
	for i, id := range runIDs {
		args[i] = id
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(runIDs)), ",")
	query := fmt.Sprintf( //nolint:gosec // placeholders is "?,?,..." built from len(runIDs); values remain bound parameters
		`SELECT run_id, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
			estimated_cost_usd, cost_status, unrated_classes, price_source
		FROM run_model_usage
		WHERE run_id IN (%s)
		ORDER BY run_id, model`, placeholders)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query run model usage: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	for rows.Next() {
		var runID int64
		var part storage.RunModelPart
		var cost sql.NullFloat64
		var status, unrated sql.NullString
		if err := rows.Scan(&runID, &part.Model, &part.Tokens.InputTokens, &part.Tokens.OutputTokens,
			&part.Tokens.CacheReadTokens, &part.Tokens.CacheWriteTokens, &cost, &status, &unrated, &part.PriceSource); err != nil {
			return nil, fmt.Errorf("scan run model usage: %w", err)
		}
		if cost.Valid {
			part.EstimatedCostUSD = &cost.Float64
		}
		part.CostStatus = status.String
		part.UnratedRecorded = unrated.Valid
		if unrated.String != "" {
			part.UnratedClasses = strings.Split(unrated.String, ",")
		}
		parts[runID] = append(parts[runID], part)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query run model usage: %w", err)
	}
	return parts, nil
}

// insertRunHistory inserts run through ex, so the plain append and the
// append that stores events in the same transaction share one column list.
func insertRunHistory(ctx context.Context, ex statementExecer, run storage.RunHistory) (storage.RunHistory, error) {
	errVal := sql.NullString{}
	if run.Error != nil {
		errVal = sql.NullString{String: *run.Error, Valid: true}
	}

	wfVal := sql.NullString{}
	if run.WorkflowFile != "" {
		wfVal = sql.NullString{String: run.WorkflowFile, Valid: true}
	}

	dispIDVal := sql.NullString{}
	if run.DisplayID != "" {
		dispIDVal = sql.NullString{String: run.DisplayID, Valid: true}
	}

	reviewMetaVal := sql.NullString{}
	if run.ReviewMetadata != nil {
		reviewMetaVal = sql.NullString{String: *run.ReviewMetadata, Valid: true}
	}

	skillsVal := sql.NullString{}
	if run.Skills != nil {
		skillsVal = sql.NullString{String: *run.Skills, Valid: true}
	}

	usageProvenanceVal, usageCompletenessVal := sql.NullString{}, sql.NullString{}
	if run.UsageCompleteness != "" {
		usageProvenanceVal = sql.NullString{String: run.UsageProvenance, Valid: true}
		usageCompletenessVal = sql.NullString{String: run.UsageCompleteness, Valid: true}
	}

	triggerVal := sql.NullString{}
	if run.Trigger != nil {
		triggerVal = sql.NullString{String: *run.Trigger, Valid: true}
	}

	dispatchIDVal := sql.NullString{}
	if run.DispatchID != nil {
		dispatchIDVal = sql.NullString{String: *run.DispatchID, Valid: true}
	}

	res, err := ex.ExecContext(ctx,
		`INSERT INTO run_history
			(issue_id, identifier, display_identifier, attempt, agent_adapter, workspace, started_at, completed_at, status, error, workflow_file, turns_completed, review_metadata, rule_name, template_id, input_tokens, output_tokens, total_tokens, cache_read_tokens, cache_write_tokens, tokens_measured, unaccounted_turns, configured_model, configured_effort, reported_model, stage_previous, stage_previous_outcome, chain_id, stage_target, stage_result, issue_title, issue_url, dispatched_at, last_prompt_at, trigger, reaction_kind, session_id, ssh_host, first_after_hop, dispatch_id, agent_blocked, estimated_cost_usd, cost_status, declared_outcome, agent_text, skills, usage_provenance, usage_completeness)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.IssueID, run.Identifier, dispIDVal, run.Attempt, run.AgentAdapter,
		run.Workspace, run.StartedAt, run.CompletedAt, run.Status, errVal, wfVal,
		run.TurnsCompleted, reviewMetaVal, run.RuleName, run.TemplateID,
		run.InputTokens, run.OutputTokens, run.TotalTokens, run.CacheReadTokens, run.CacheWriteTokens, run.TokensMeasured,
		run.UnaccountedTurns, run.ConfiguredModel, run.ConfiguredEffort, run.ReportedModel,
		run.StagePrevious, run.StagePreviousOutcome, run.ChainID, run.StageTarget, run.StageResult,
		run.IssueTitle, run.IssueURL, run.DispatchedAt, run.LastPromptAt,
		triggerVal, run.ReactionKind, run.SessionID, run.SSHHost, run.FirstAfterHop,
		dispatchIDVal, run.AgentBlocked,
		nullFloat(run.EstimatedCostUSD), nullIfEmpty(run.CostStatus),
		run.DeclaredOutcome, run.AgentText, skillsVal,
		usageProvenanceVal, usageCompletenessVal,
	)
	if err != nil {
		return storage.RunHistory{}, fmt.Errorf("append run history for %q: %w", run.IssueID, err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return storage.RunHistory{}, fmt.Errorf("append run history last insert id: %w", err)
	}
	run.ID = id
	return run, nil
}

// QueryRunHistoryByIssue returns all entries for the issue, ordered by id
// descending. Returns an empty non-nil slice when none exist.
func (s *Store) QueryRunHistoryByIssue(ctx context.Context, issueID string) ([]storage.RunHistory, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, issue_id, identifier, display_identifier, attempt, agent_adapter, workspace,
			started_at, completed_at, status, error, workflow_file, turns_completed, review_metadata, rule_name, template_id,
			input_tokens, output_tokens, total_tokens, cache_read_tokens, cache_write_tokens, tokens_measured, unaccounted_turns,
			configured_model, configured_effort, reported_model, skills
		FROM run_history
		WHERE issue_id = ?
		ORDER BY id DESC`, issueID)
	if err != nil {
		return nil, fmt.Errorf("query run history by issue %q: %w", issueID, err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	entries := []storage.RunHistory{}
	for rows.Next() {
		var r storage.RunHistory
		var errVal, wfVal, dispIDVal, reviewMetaVal, skillsVal sql.NullString
		if err := rows.Scan(
			&r.ID, &r.IssueID, &r.Identifier, &dispIDVal, &r.Attempt, &r.AgentAdapter,
			&r.Workspace, &r.StartedAt, &r.CompletedAt, &r.Status, &errVal, &wfVal,
			&r.TurnsCompleted, &reviewMetaVal, &r.RuleName, &r.TemplateID,
			&r.InputTokens, &r.OutputTokens, &r.TotalTokens, &r.CacheReadTokens, &r.CacheWriteTokens, &r.TokensMeasured,
			&r.UnaccountedTurns, &r.ConfiguredModel, &r.ConfiguredEffort, &r.ReportedModel, &skillsVal,
		); err != nil {
			return nil, fmt.Errorf("scan run history: %w", err)
		}
		if errVal.Valid {
			r.Error = new(errVal.String)
		}
		if wfVal.Valid {
			r.WorkflowFile = wfVal.String
		}
		if dispIDVal.Valid {
			r.DisplayID = dispIDVal.String
		}
		if reviewMetaVal.Valid {
			r.ReviewMetadata = new(reviewMetaVal.String)
		}
		if skillsVal.Valid {
			r.Skills = new(skillsVal.String)
		}
		entries = append(entries, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query run history by issue: %w", err)
	}
	return entries, nil
}

// reactionRecoveryRunColumns is the column list of the queries that load a
// run row for rebuilding a pending reaction, read by [scanRecoveryRun].
const reactionRecoveryRunColumns = `r.id, r.issue_id, r.identifier, r.display_identifier, r.attempt, r.agent_adapter,
			r.workspace, r.started_at, r.completed_at, r.status, r.error, r.workflow_file,
			r.turns_completed, r.review_metadata, r.rule_name, r.template_id,
			r.input_tokens, r.output_tokens, r.total_tokens, r.cache_read_tokens, r.cache_write_tokens, r.tokens_measured,
			r.unaccounted_turns, r.configured_model, r.configured_effort, r.reported_model,
			r.stage_previous, r.stage_previous_outcome, r.chain_id,
			r.issue_title, r.issue_url, r.dispatched_at, r.skills`

// scanRecoveryRun reads one row selected with [reactionRecoveryRunColumns].
func scanRecoveryRun(rows *sql.Rows) (storage.RunHistory, error) {
	var run storage.RunHistory
	var errVal, wfVal, dispIDVal, reviewMetaVal, skillsVal sql.NullString
	if err := rows.Scan(
		&run.ID, &run.IssueID, &run.Identifier, &dispIDVal, &run.Attempt, &run.AgentAdapter,
		&run.Workspace, &run.StartedAt, &run.CompletedAt, &run.Status, &errVal, &wfVal,
		&run.TurnsCompleted, &reviewMetaVal, &run.RuleName, &run.TemplateID,
		&run.InputTokens, &run.OutputTokens, &run.TotalTokens, &run.CacheReadTokens, &run.CacheWriteTokens, &run.TokensMeasured,
		&run.UnaccountedTurns, &run.ConfiguredModel, &run.ConfiguredEffort, &run.ReportedModel,
		&run.StagePrevious, &run.StagePreviousOutcome, &run.ChainID,
		&run.IssueTitle, &run.IssueURL, &run.DispatchedAt, &skillsVal,
	); err != nil {
		return storage.RunHistory{}, err
	}
	if errVal.Valid {
		run.Error = new(errVal.String)
	}
	if wfVal.Valid {
		run.WorkflowFile = wfVal.String
	}
	if dispIDVal.Valid {
		run.DisplayID = dispIDVal.String
	}
	if reviewMetaVal.Valid {
		run.ReviewMetadata = new(reviewMetaVal.String)
	}
	if skillsVal.Valid {
		run.Skills = new(skillsVal.String)
	}
	return run, nil
}

// LoadLatestSuccessfulRunsForReactionRecovery returns at most limit latest
// successful rows, one per issue, for rows with non-empty workspace and
// completed_at >= completedAfter, ordered by descending id. limit is
// clamped to the recovery maximum. Returns an empty non-nil slice when
// none qualify.
func (s *Store) LoadLatestSuccessfulRunsForReactionRecovery(ctx context.Context, completedAfter time.Time, limit int) ([]storage.RunHistory, error) {
	if limit <= 0 {
		limit = 1
	}
	if limit > reactionRecoveryMaxCandidates {
		limit = reactionRecoveryMaxCandidates
	}

	rows, err := s.db.QueryContext(ctx,
		`WITH latest AS (
			SELECT issue_id, MAX(id) AS latest_id
			FROM run_history
			WHERE status = 'succeeded'
			  AND workspace <> ''
			  AND completed_at >= ?
			GROUP BY issue_id
		), bounded AS (
			SELECT latest_id
			FROM latest
			ORDER BY latest_id DESC
			LIMIT ?
		)
		SELECT `+reactionRecoveryRunColumns+`
		FROM run_history AS r
		JOIN bounded ON bounded.latest_id = r.id
		ORDER BY r.id DESC`, completedAfter.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, fmt.Errorf("load recovery runs: %w", err)
	}
	return collectRecoveryRuns(rows)
}

// LoadLatestSuccessfulRunsForIssues returns, for each given issue, its
// latest successful row with a non-empty workspace, whatever its age,
// ordered by descending id. Returns an empty non-nil slice, without a
// query, when issueIDs is empty.
func (s *Store) LoadLatestSuccessfulRunsForIssues(ctx context.Context, issueIDs []string) ([]storage.RunHistory, error) {
	if len(issueIDs) == 0 {
		return []storage.RunHistory{}, nil
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(issueIDs)), ",")
	args := make([]any, len(issueIDs))
	for i, id := range issueIDs {
		args[i] = id
	}

	query := fmt.Sprintf( //nolint:gosec // placeholders is "?,?,..." built from len(issueIDs); the column list is a constant
		`WITH latest AS (
			SELECT MAX(id) AS latest_id
			FROM run_history
			WHERE status = 'succeeded'
			  AND workspace <> ''
			  AND issue_id IN (%s)
			GROUP BY issue_id
		)
		SELECT %s
		FROM run_history AS r
		JOIN latest ON latest.latest_id = r.id
		ORDER BY r.id DESC`,
		placeholders, reactionRecoveryRunColumns,
	)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load latest runs for issues: %w", err)
	}
	return collectRecoveryRuns(rows)
}

// collectRecoveryRuns drains rows selected with [reactionRecoveryRunColumns]
// and closes them.
func collectRecoveryRuns(rows *sql.Rows) ([]storage.RunHistory, error) {
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	entries := []storage.RunHistory{}
	for rows.Next() {
		run, err := scanRecoveryRun(rows)
		if err != nil {
			return nil, fmt.Errorf("load recovery runs: %w", err)
		}
		entries = append(entries, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load recovery runs: %w", err)
	}
	return entries, nil
}

// QueryRunHistory returns the rows matching every non-zero field of f,
// ordered by id descending, or an empty non-nil slice when none match. A row
// whose completed_at does not parse as a timestamp never matches a completion
// bound, and an outcome whose observed_at does not parse never matches an
// ending bound.
func (s *Store) QueryRunHistory(ctx context.Context, f storage.RunHistoryFilter) ([]storage.RunHistory, error) {
	var conds []string
	var args []any
	if f.IssueID != "" {
		conds = append(conds, "issue_id = ?")
		args = append(args, f.IssueID)
	}
	if f.Identifier != "" {
		conds = append(conds, "identifier = ?")
		args = append(args, f.Identifier)
	}
	if f.RuleName != nil {
		conds = append(conds, "rule_name = ?")
		args = append(args, *f.RuleName)
	}
	if f.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, f.Status)
	}
	if f.StageTarget != "" {
		conds = append(conds, "stage_target = ?")
		args = append(args, f.StageTarget)
	}
	if f.CompletedSince != nil {
		conds = append(conds, "unixepoch(completed_at, 'subsec') >= unixepoch(?, 'subsec')")
		args = append(args, f.CompletedSince.UTC().Format(time.RFC3339Nano))
	}
	if f.CompletedBefore != nil {
		conds = append(conds, "unixepoch(completed_at, 'subsec') < unixepoch(?, 'subsec')")
		args = append(args, f.CompletedBefore.UTC().Format(time.RFC3339Nano))
	}
	if f.EndedSince != nil {
		conds = append(conds, "issue_id IN (SELECT issue_id FROM issue_outcomes WHERE unixepoch(observed_at, 'subsec') >= unixepoch(?, 'subsec'))")
		args = append(args, f.EndedSince.UTC().Format(time.RFC3339Nano))
	}
	if f.EndedBefore != nil {
		conds = append(conds, "issue_id IN (SELECT issue_id FROM issue_outcomes WHERE unixepoch(observed_at, 'subsec') < unixepoch(?, 'subsec'))")
		args = append(args, f.EndedBefore.UTC().Format(time.RFC3339Nano))
	}
	if f.HasDispatchID {
		conds = append(conds, "dispatch_id <> ''")
	}
	if f.BeforeID > 0 {
		conds = append(conds, "id < ?")
		args = append(args, f.BeforeID)
	}

	query := `SELECT id, issue_id, identifier, display_identifier, attempt, agent_adapter, workspace,
			started_at, completed_at, status, error, workflow_file, turns_completed, review_metadata, rule_name, template_id,
			input_tokens, output_tokens, total_tokens, cache_read_tokens, cache_write_tokens, tokens_measured, unaccounted_turns,
			configured_model, configured_effort, reported_model,
			chain_id, stage_previous, stage_previous_outcome, stage_target, stage_result,
			issue_title, issue_url, dispatched_at,
			trigger, reaction_kind, session_id, ssh_host, dispatch_id,
			estimated_cost_usd, cost_status, declared_outcome, agent_text, skills,
			usage_completeness, usage_provenance
		FROM run_history`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ") //nolint:gosec // conds holds only fixed predicates with ? placeholders; values are bound via args
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, max(f.Limit, 1))

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query run history: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	entries := []storage.RunHistory{}
	for rows.Next() {
		var r storage.RunHistory
		var errVal, wfVal, dispIDVal, reviewMetaVal, skillsVal, triggerVal, reactionVal, sessionVal, hostVal, dispatchIDVal, costStatusVal sql.NullString
		var completenessVal, provenanceVal sql.NullString
		var costVal sql.NullFloat64
		if err := rows.Scan(
			&r.ID, &r.IssueID, &r.Identifier, &dispIDVal, &r.Attempt, &r.AgentAdapter,
			&r.Workspace, &r.StartedAt, &r.CompletedAt, &r.Status, &errVal, &wfVal,
			&r.TurnsCompleted, &reviewMetaVal, &r.RuleName, &r.TemplateID,
			&r.InputTokens, &r.OutputTokens, &r.TotalTokens, &r.CacheReadTokens, &r.CacheWriteTokens, &r.TokensMeasured,
			&r.UnaccountedTurns, &r.ConfiguredModel, &r.ConfiguredEffort, &r.ReportedModel,
			&r.ChainID, &r.StagePrevious, &r.StagePreviousOutcome, &r.StageTarget, &r.StageResult,
			&r.IssueTitle, &r.IssueURL, &r.DispatchedAt,
			&triggerVal, &reactionVal, &sessionVal, &hostVal, &dispatchIDVal,
			&costVal, &costStatusVal, &r.DeclaredOutcome, &r.AgentText, &skillsVal,
			&completenessVal, &provenanceVal,
		); err != nil {
			return nil, fmt.Errorf("scan run history: %w", err)
		}
		if errVal.Valid {
			r.Error = new(errVal.String)
		}
		if wfVal.Valid {
			r.WorkflowFile = wfVal.String
		}
		if dispIDVal.Valid {
			r.DisplayID = dispIDVal.String
		}
		if reviewMetaVal.Valid {
			r.ReviewMetadata = new(reviewMetaVal.String)
		}
		if skillsVal.Valid {
			r.Skills = new(skillsVal.String)
		}
		if triggerVal.Valid {
			r.Trigger = new(triggerVal.String)
		}
		r.ReactionKind = reactionVal.String
		r.SessionID = sessionVal.String
		r.SSHHost = hostVal.String
		r.OriginRecorded = sessionVal.Valid
		if dispatchIDVal.Valid {
			r.DispatchID = new(dispatchIDVal.String)
		}
		if costVal.Valid {
			r.EstimatedCostUSD = new(costVal.Float64)
		}
		r.CostStatus = costStatusVal.String
		r.UsageCompleteness = completenessVal.String
		r.UsageProvenance = provenanceVal.String
		entries = append(entries, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query run history: %w", err)
	}
	return entries, nil
}

// QueryIssueGroups returns the issues whose runs match f, each with the id of
// its newest matching run, newest first, or an empty non-nil slice when none
// match. With BeforeID set it skips every issue that has a matching run at or
// above it, so a traversal serves each issue once.
//
// The selection is one streamed statement that stops once it holds the page,
// and no other read runs while it is open: the store holds one connection, so
// a nested read would wait on it forever.
func (s *Store) QueryIssueGroups(ctx context.Context, f storage.IssueGroupFilter) ([]storage.IssueGroup, error) {
	// A nil chosen leaves every issue in, and an empty one leaves none.
	var chosen []string
	if f.IssueKey != "" {
		ids, err := s.issueIDsByKey(ctx, f.IssueKey)
		if err != nil {
			return nil, err
		}
		chosen = ids
	}
	if search := storage.ParseIssueSearch(f.Search, f.Text); !search.IsZero() {
		found, err := s.issueIDsBySearch(ctx, search)
		if err != nil {
			return nil, err
		}
		if chosen != nil {
			found = slices.DeleteFunc(found, func(id string) bool { return !slices.Contains(chosen, id) })
		}
		chosen = found
	}
	if chosen != nil && len(chosen) == 0 {
		return []storage.IssueGroup{}, nil
	}
	return s.streamIssueGroups(ctx, f, chosen)
}

// issueIDsByKey returns the issues with a run whose identifier or
// display_identifier equals key, and closes its statement before it returns.
func (s *Store) issueIDsByKey(ctx context.Context, key string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT issue_id FROM run_history WHERE identifier = ?
		UNION
		SELECT issue_id FROM run_history WHERE display_identifier = ?`, key, key)
	if err != nil {
		return nil, fmt.Errorf("query issue groups: resolve key: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("query issue groups: scan issue id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query issue groups: resolve key: %w", err)
	}
	return ids, nil
}

// issueIDsBySearch returns the issues with a run that search matches, and
// closes its statement before it returns.
func (s *Store) issueIDsBySearch(ctx context.Context, search storage.IssueSearch) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT issue_id, identifier, COALESCE(display_identifier, ''), issue_title FROM run_history`)
	if err != nil {
		return nil, fmt.Errorf("query issue groups: search: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	ids := []string{}
	found := map[string]struct{}{}
	for rows.Next() {
		var id string
		var run storage.IssueSearchText
		if err := rows.Scan(&id, &run.Identifier, &run.DisplayIdentifier, &run.Title); err != nil {
			return nil, fmt.Errorf("query issue groups: scan search: %w", err)
		}
		if _, dup := found[id]; dup || !search.Matches(run) {
			continue
		}
		found[id] = struct{}{}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query issue groups: search: %w", err)
	}
	return ids, nil
}

// issueGroupRunPredicates returns the fixed predicates of f's rule, status,
// and stage on the run_history table aliased as alias, with their bound values.
func issueGroupRunPredicates(alias string, f storage.IssueGroupFilter) ([]string, []any) {
	var conds []string
	var args []any
	if f.RuleName != nil {
		conds = append(conds, alias+".rule_name = ?")
		args = append(args, *f.RuleName)
	}
	if f.Status != "" {
		conds = append(conds, alias+".status = ?")
		args = append(args, f.Status)
	}
	if f.StageTarget != "" {
		conds = append(conds, alias+".stage_target = ?")
		args = append(args, f.StageTarget)
	}
	return conds, args
}

// streamIssueGroups reads matching runs newest first and stops, closing its
// statement, once it holds the page of distinct issues. chosen, when non-nil,
// limits the runs to those issues.
func (s *Store) streamIssueGroups(ctx context.Context, f storage.IssueGroupFilter, chosen []string) ([]storage.IssueGroup, error) {
	conds, args := issueGroupRunPredicates("r", f)
	if chosen != nil {
		// A search can choose more issues than SQLite takes bound values.
		list, err := json.Marshal(chosen)
		if err != nil {
			return nil, fmt.Errorf("query issue groups: encode issue ids: %w", err)
		}
		conds = append([]string{"r.issue_id IN (SELECT value FROM json_each(?))"}, conds...)
		args = append([]any{string(list)}, args...)
	}
	if f.BeforeID > 0 {
		subConds, subArgs := issueGroupRunPredicates("s", f)
		subConds = append([]string{"s.issue_id = r.issue_id"}, subConds...)
		subConds = append(subConds, "s.id >= ?")
		conds = append(conds, "r.id < ?",
			"NOT EXISTS (SELECT 1 FROM run_history AS s WHERE "+strings.Join(subConds, " AND ")+")")
		args = append(args, f.BeforeID)
		args = append(args, subArgs...)
		args = append(args, f.BeforeID)
	}

	query := "SELECT r.id, r.issue_id FROM run_history AS r"
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ") //nolint:gosec // conds holds only fixed predicates with ? placeholders; values are bound via args
	}
	query += " ORDER BY r.id DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query issue groups: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	limit := max(f.Limit, 1)
	groups := []storage.IssueGroup{}
	served := make(map[string]struct{}, limit)
	for len(groups) < limit && rows.Next() {
		var g storage.IssueGroup
		if err := rows.Scan(&g.NewestRunID, &g.IssueID); err != nil {
			return nil, fmt.Errorf("query issue groups: scan: %w", err)
		}
		if _, dup := served[g.IssueID]; dup {
			continue
		}
		served[g.IssueID] = struct{}{}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query issue groups: %w", err)
	}
	return groups, nil
}

// RecordRunStageResult sets the hop decision on the run_history row with the
// given id. It is a no-op, not an error, when no row has that id.
func (s *Store) RecordRunStageResult(ctx context.Context, runID int64, targetRule, result string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE run_history SET stage_target = ?, stage_result = ? WHERE id = ?`,
		targetRule, result, runID)
	if err != nil {
		return fmt.Errorf("record run stage result %d: %w", runID, err)
	}
	return nil
}

// countedSessionPredicate matches a run_history row the session ceiling counts.
// Every session count embeds it, so the ceiling and the figure served for the
// same issue cannot drift apart.
const countedSessionPredicate = `status <> 'usage_limited'`

// CountRunHistoryByIssue returns the number of entries for the issue, or
// (0, nil) when none exist. Rows with status "usage_limited" are not counted.
func (s *Store) CountRunHistoryByIssue(ctx context.Context, issueID string) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM run_history WHERE issue_id = ? AND `+countedSessionPredicate, issueID,
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count run history by issue %q: %w", issueID, err)
	}
	return count, nil
}

// workerRunPredicate excludes by name rather than listing what it includes, so a
// status added later counts as a worker session by default.
const workerRunPredicate = `status <> 'ci_failed'`

// CountWorkerRunsCompletedSince returns the number of worker-session rows
// for the issue with completed_at at or after since, or (0, nil) when none
// qualify. "ci_failed" rows are not counted.
func (s *Store) CountWorkerRunsCompletedSince(ctx context.Context, issueID string, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM run_history
		WHERE issue_id = ?
		  AND `+workerRunPredicate+`
		  AND completed_at >= ?`,
		issueID, since.UTC().Format(time.RFC3339),
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count worker runs completed since for issue %q: %w", issueID, err)
	}
	return count, nil
}

// RunLiveAt reports whether a worker session of the issue that has ended was
// live at the given time or ended at most endedWithin before it. A run still in
// progress has no row yet and is not seen.
func (s *Store) RunLiveAt(ctx context.Context, issueID string, at time.Time, endedWithin time.Duration) (bool, error) {
	var live bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM run_history
		WHERE issue_id = ?
		  AND `+workerRunPredicate+`
		  AND started_at <= ?
		  AND completed_at >= ?)`,
		issueID, at.UTC().Format(time.RFC3339), at.Add(-endedWithin).UTC().Format(time.RFC3339),
	).Scan(&live)
	if err != nil {
		return false, fmt.Errorf("query run live at for issue %q: %w", issueID, err)
	}
	return live, nil
}

// OutdatedCommentCutover returns when this database was upgraded to hand
// outdated comments to runs, in whole seconds.
func (s *Store) OutdatedCommentCutover(ctx context.Context) (time.Time, error) {
	var at string
	if err := s.db.QueryRowContext(ctx, `SELECT at FROM outdated_comment_cutover`).Scan(&at); err != nil {
		return time.Time{}, fmt.Errorf("query outdated comment cutover: %w", err)
	}
	cutover, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse outdated comment cutover %q: %w", at, err)
	}
	return cutover, nil
}

// QueryConsecutiveHandoffAbsenceCounts returns the handoff-absence failure
// count per requested issue since [Store.ResetHandoffAbsenceSequence] last
// ended that issue's sequence. Issues with no qualifying rows are omitted.
//
// Only a work-observed verdict resets the sequence; "succeeded" does not,
// because it is also recorded for outcomes carrying no verdict (a blocked
// soft stop, a run that does not drive issue state, an undeterminable run,
// every run under the off policy). Counting those as a reset would let an
// absence sequence alternate below the ceiling indefinitely.
func (s *Store) QueryConsecutiveHandoffAbsenceCounts(ctx context.Context, issueIDs []string) (map[string]int, error) {
	counts := make(map[string]int)
	if len(issueIDs) == 0 {
		return counts, nil
	}

	placeholders := strings.Repeat("?,", len(issueIDs))
	placeholders = placeholders[:len(placeholders)-1]

	args := make([]any, 0, len(issueIDs)+2)
	for _, id := range issueIDs {
		args = append(args, id)
	}
	args = append(args, len(storage.HandoffAbsenceErrorPrefix), storage.HandoffAbsenceErrorPrefix)

	query := fmt.Sprintf( //nolint:gosec // placeholders is built only from len(issueIDs); values remain bound parameters
		`SELECT r.issue_id, COUNT(*)
		 FROM run_history AS r
		 WHERE r.issue_id IN (%s)
		   AND r.status = 'failed'
		   AND substr(r.error, 1, ?) = ?
		   AND r.id > COALESCE((
		       SELECT reset.reset_run_id
		       FROM handoff_absence_resets AS reset
		       WHERE reset.issue_id = r.issue_id
		   ), 0)
		 GROUP BY r.issue_id`,
		placeholders,
	)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query consecutive handoff absences: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	for rows.Next() {
		var issueID string
		var count int
		if err := rows.Scan(&issueID, &count); err != nil {
			return nil, fmt.Errorf("scan consecutive handoff absences: %w", err)
		}
		counts[issueID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query consecutive handoff absences: %w", err)
	}
	return counts, nil
}

// ResetHandoffAbsenceSequence ends the issue's consecutive absence sequence
// at its most recent run, so [Store.QueryConsecutiveHandoffAbsenceCounts]
// reports zero until a further absence is recorded.
//
// The reset point is read from run_history inside the statement rather than
// supplied by the caller, so a work-observed run whose own history row could
// not be persisted still clears the absences before it.
func (s *Store) ResetHandoffAbsenceSequence(ctx context.Context, issueID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO handoff_absence_resets (issue_id, reset_run_id, updated_at)
		VALUES (?, COALESCE((SELECT MAX(id) FROM run_history WHERE issue_id = ?), 0), ?)
		ON CONFLICT (issue_id) DO UPDATE SET
			reset_run_id = excluded.reset_run_id,
			updated_at = excluded.updated_at`,
		issueID, issueID, now,
	)
	if err != nil {
		return fmt.Errorf("reset handoff absence sequence for %q: %w", issueID, err)
	}
	return nil
}

// QueryBudgetExhaustedIssues returns, for each candidate whose entry count
// meets or exceeds maxSessions, that count keyed by issue ID. Rows with
// status "usage_limited" are not counted. Returns an empty non-nil map when
// none qualify or candidateIDs is empty.
func (s *Store) QueryBudgetExhaustedIssues(ctx context.Context, candidateIDs []string, maxSessions int) (map[string]int, error) {
	if len(candidateIDs) == 0 {
		return map[string]int{}, nil
	}

	placeholders := strings.Repeat("?,", len(candidateIDs))
	placeholders = placeholders[:len(placeholders)-1]

	args := make([]any, 0, len(candidateIDs)+1)
	for _, id := range candidateIDs {
		args = append(args, id)
	}
	args = append(args, maxSessions)

	query := fmt.Sprintf( //nolint:gosec // placeholders is "?,?,..." built from len(candidateIDs); no user data in format string
		`SELECT issue_id, COUNT(*) FROM run_history WHERE issue_id IN (%s) AND %s GROUP BY issue_id HAVING COUNT(*) >= ?`,
		placeholders, countedSessionPredicate,
	)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query budget exhausted issues: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	exhausted := map[string]int{}
	for rows.Next() {
		var issueID string
		var count int
		if err := rows.Scan(&issueID, &count); err != nil {
			return nil, fmt.Errorf("scan budget exhausted issue: %w", err)
		}
		exhausted[issueID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query budget exhausted issues: %w", err)
	}
	return exhausted, nil
}

// LatestAgentRuns returns, per issue ID, the run_history row with the
// greatest id among the issue's rows whose agent_adapter is non-empty. An
// issue with no such row is absent; an empty slice runs no query. Only the
// columns that describe the dispatch and the run's outcome are filled: Status,
// Error, ReactionKind, SessionID, TemplateID, LastPromptAt, and AgentText. A NULL
// reaction_kind or session_id reads as empty and a NULL error as nil.
func (s *Store) LatestAgentRuns(ctx context.Context, issueIDs []string) (map[string]storage.RunHistory, error) {
	runs := map[string]storage.RunHistory{}
	if len(issueIDs) == 0 {
		return runs, nil
	}

	placeholders := strings.Repeat("?,", len(issueIDs))
	placeholders = placeholders[:len(placeholders)-1]

	args := make([]any, 0, len(issueIDs))
	for _, id := range issueIDs {
		args = append(args, id)
	}

	query := fmt.Sprintf( //nolint:gosec // placeholders is "?,?,..." built from len(issueIDs); no user data in format string
		`SELECT id, issue_id, rule_name, agent_adapter, configured_model, stage_previous, stage_previous_outcome, chain_id, dispatched_at, last_prompt_at,
			status, error, reaction_kind, session_id, template_id, agent_text
		FROM run_history
		WHERE id IN (
			SELECT MAX(id) FROM run_history
			WHERE issue_id IN (%s) AND agent_adapter <> ''
			GROUP BY issue_id
		)`,
		placeholders,
	)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query latest agent runs: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	for rows.Next() {
		var run storage.RunHistory
		var runError, reactionKind, sessionID sql.NullString
		if err := rows.Scan(&run.ID, &run.IssueID, &run.RuleName, &run.AgentAdapter, &run.ConfiguredModel,
			&run.StagePrevious, &run.StagePreviousOutcome, &run.ChainID, &run.DispatchedAt, &run.LastPromptAt,
			&run.Status, &runError, &reactionKind, &sessionID, &run.TemplateID, &run.AgentText); err != nil {
			return nil, fmt.Errorf("scan latest agent run: %w", err)
		}
		if runError.Valid {
			run.Error = &runError.String
		}
		run.ReactionKind = reactionKind.String
		run.SessionID = sessionID.String
		runs[run.IssueID] = run
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query latest agent runs: %w", err)
	}
	return runs, nil
}

// spentPredicate matches a run_history row that spent any tokens.
const spentPredicate = `(input_tokens > 0 OR output_tokens > 0 OR total_tokens > 0 OR cache_read_tokens > 0 OR cache_write_tokens > 0)`

// costAggregates is the select-list fragment that sums the recorded cost of an
// issue's rows. Both per-issue usage statements embed it, so the ceiling and
// the figure served for the same issue cannot drift apart. Its columns scan
// into RecordedCostUSD, PricedSessions, PartialSessions, and UnpricedSessions
// in that order.
const costAggregates = `COALESCE(SUM(CASE WHEN cost_status IN ('estimated', 'partial') THEN estimated_cost_usd ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN ` + spentPredicate + ` AND estimated_cost_usd IS NOT NULL THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN cost_status = 'partial' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN ` + spentPredicate + ` AND estimated_cost_usd IS NULL THEN 1 ELSE 0 END), 0)`

// usageAggregates is the select-list fragment that precedes costAggregates in
// the usage statements. Its columns scan into TotalTokens, UncachedTokens,
// Sessions, Runs, UnmeasuredSessions, StoppedInFlight, and UnaccountedTurns in
// that order.
const usageAggregates = `COALESCE(SUM(total_tokens), 0), COALESCE(SUM(MAX(total_tokens - cache_read_tokens, 0)), 0), COUNT(CASE WHEN ` + countedSessionPredicate + ` THEN 1 END), COUNT(*), SUM(CASE WHEN tokens_measured = 0 THEN 1 ELSE 0 END),
		SUM(CASE WHEN status = 'budget_stopped' THEN 1 ELSE 0 END), COALESCE(SUM(unaccounted_turns), 0)`

// TokenUsageByIssue returns the summed total_tokens and uncached tokens, session
// count, row count, unmeasured row count, and in-flight-stopped count across all rows
// for the issue, or the zero [storage.IssueTokenUsage] when the issue has no rows. An
// unmeasured row's token columns are zero, so a non-zero UnmeasuredSessions
// makes the totals a lower bound. The totals and the recorded cost aggregates
// come from one statement and describe the same rows.
func (s *Store) TokenUsageByIssue(ctx context.Context, issueID string) (storage.IssueTokenUsage, error) {
	var usage storage.IssueTokenUsage
	var unmeasured, stoppedInFlight, unaccounted sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(total_tokens), 0),
			COALESCE(SUM(MAX(total_tokens - cache_read_tokens, 0)), 0),
			COUNT(CASE WHEN `+countedSessionPredicate+` THEN 1 END),
			COUNT(*),
			SUM(CASE WHEN tokens_measured = 0 THEN 1 ELSE 0 END),
			SUM(CASE WHEN status = 'budget_stopped' THEN 1 ELSE 0 END),
			COALESCE(SUM(unaccounted_turns), 0),
			COALESCE(SUM(CASE WHEN tokens_measured = 1 THEN cache_read_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN tokens_measured = 1 THEN cache_write_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN tokens_measured = 1 THEN output_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN tokens_measured = 1 THEN input_tokens ELSE 0 END), 0),
			`+costAggregates+`
		FROM run_history WHERE issue_id = ?`, issueID,
	).Scan(&usage.TotalTokens, &usage.UncachedTokens, &usage.Sessions, &usage.Runs, &unmeasured, &stoppedInFlight, &unaccounted,
		&usage.CacheReadTokens, &usage.CacheWriteTokens, &usage.OutputTokens, &usage.InputTokens,
		&usage.RecordedCostUSD, &usage.PricedSessions, &usage.PartialSessions, &usage.UnpricedSessions)
	if err != nil {
		return storage.IssueTokenUsage{}, fmt.Errorf("token usage by issue %q: %w", issueID, err)
	}
	usage.UnmeasuredSessions = int(unmeasured.Int64)
	usage.StoppedInFlight = int(stoppedInFlight.Int64)
	usage.UnaccountedTurns = int(unaccounted.Int64)
	return usage, nil
}

// latestRunCompletionChunkSize caps identifiers per IN (...) query. The
// on-disk workspace directory count feeding this lookup is unbounded,
// unlike the tracker-page-bounded inputs of the other IN (...) queries
// here.
const latestRunCompletionChunkSize = 500

// LatestRunCompletionByIdentifier returns the most recent completed_at per
// identifier. Identifiers with no rows are omitted; an empty input returns
// an empty non-nil map without querying. Identifiers are queried in batches
// of at most [latestRunCompletionChunkSize] and merged.
func (s *Store) LatestRunCompletionByIdentifier(ctx context.Context, identifiers []string) (map[string]string, error) {
	result := make(map[string]string, len(identifiers))
	if len(identifiers) == 0 {
		return result, nil
	}

	for start := 0; start < len(identifiers); start += latestRunCompletionChunkSize {
		end := min(start+latestRunCompletionChunkSize, len(identifiers))
		chunk := identifiers[start:end]

		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]

		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}

		query := fmt.Sprintf( //nolint:gosec // placeholders is "?,?,..." built from len(chunk); no user data in format string
			`SELECT identifier, MAX(completed_at) FROM run_history WHERE identifier IN (%s) GROUP BY identifier`,
			placeholders,
		)

		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query latest run completion by identifier: %w", err)
		}

		scanErr := func() error {
			defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable
			for rows.Next() {
				var identifier, completedAt string
				if err := rows.Scan(&identifier, &completedAt); err != nil {
					return fmt.Errorf("scan latest run completion by identifier: %w", err)
				}
				result[identifier] = completedAt
			}
			return rows.Err()
		}()
		if scanErr != nil {
			return nil, fmt.Errorf("query latest run completion by identifier: %w", scanErr)
		}
	}

	return result, nil
}

// QueryTokenBudgetUsage returns one [storage.IssueTokenUsage] per candidate with at
// least one row; a candidate with no rows is absent, which the caller reads
// as zero on every count. An empty candidateIDs returns an empty non-nil map
// without querying. Comparing against a ceiling is the caller's job.
func (s *Store) QueryTokenBudgetUsage(ctx context.Context, candidateIDs []string) (map[string]storage.IssueTokenUsage, error) {
	usage := map[string]storage.IssueTokenUsage{}
	if len(candidateIDs) == 0 {
		return usage, nil
	}

	placeholders := strings.Repeat("?,", len(candidateIDs))
	placeholders = placeholders[:len(placeholders)-1]

	args := make([]any, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		args = append(args, id)
	}

	query := fmt.Sprintf( //nolint:gosec // placeholders is "?,?,..." built from len(candidateIDs); no user data in format string
		`SELECT issue_id, %s,
		%s
		FROM run_history WHERE issue_id IN (%s) GROUP BY issue_id`,
		usageAggregates, costAggregates, placeholders,
	)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query token budget usage: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	for rows.Next() {
		var issueID string
		var issueUsage storage.IssueTokenUsage
		var unmeasured, stoppedInFlight, unaccounted sql.NullInt64
		if err := rows.Scan(&issueID, &issueUsage.TotalTokens, &issueUsage.UncachedTokens, &issueUsage.Sessions, &issueUsage.Runs, &unmeasured, &stoppedInFlight, &unaccounted,
			&issueUsage.RecordedCostUSD, &issueUsage.PricedSessions, &issueUsage.PartialSessions, &issueUsage.UnpricedSessions); err != nil {
			return nil, fmt.Errorf("scan token budget usage: %w", err)
		}
		issueUsage.UnmeasuredSessions = int(unmeasured.Int64)
		issueUsage.StoppedInFlight = int(stoppedInFlight.Int64)
		issueUsage.UnaccountedTurns = int(unaccounted.Int64)
		usage[issueID] = issueUsage
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query token budget usage: %w", err)
	}
	return usage, nil
}

// UsageCompletedBetween returns the usage and recorded cost aggregates of the
// run_history rows whose completed_at lies in [since, until), or the zero
// [storage.IssueTokenUsage] when no row does.
func (s *Store) UsageCompletedBetween(ctx context.Context, since, until time.Time) (storage.IssueTokenUsage, error) {
	var usage storage.IssueTokenUsage
	var unmeasured, stoppedInFlight, unaccounted sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT `+usageAggregates+`,
		`+costAggregates+`
		FROM run_history WHERE completed_at >= ? AND completed_at < ?`,
		since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339),
	).Scan(&usage.TotalTokens, &usage.UncachedTokens, &usage.Sessions, &usage.Runs, &unmeasured, &stoppedInFlight, &unaccounted,
		&usage.RecordedCostUSD, &usage.PricedSessions, &usage.PartialSessions, &usage.UnpricedSessions)
	if err != nil {
		return storage.IssueTokenUsage{}, fmt.Errorf("usage completed between %s and %s: %w",
			since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339), err)
	}
	usage.UnmeasuredSessions = int(unmeasured.Int64)
	usage.StoppedInFlight = int(stoppedInFlight.Int64)
	usage.UnaccountedTurns = int(unaccounted.Int64)
	return usage, nil
}

// ListModelUse returns one element per distinct agent kind and model pair
// over every run_model_usage row, in no defined order. LastUsedAt compares
// completed_at as an instant, so differing UTC offsets order correctly. It
// scans both tables, so its cost grows with history. Returns an empty slice
// (not nil) when none exist.
func (s *Store) ListModelUse(ctx context.Context) ([]storage.ModelUse, error) {
	// With one max() aggregate SQLite fills the bare completed_at column from
	// the row that holds the maximum, which keeps the stored text, and its
	// nanoseconds, for the instant the comparison picked.
	rows, err := s.db.QueryContext(ctx, `
		SELECT run_history.agent_adapter, run_model_usage.model, COUNT(*),
			max(unixepoch(run_history.completed_at, 'subsec')), run_history.completed_at
		FROM run_model_usage
		JOIN run_history ON run_history.id = run_model_usage.run_id
		GROUP BY run_history.agent_adapter, run_model_usage.model`)
	if err != nil {
		return nil, fmt.Errorf("list model use: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	uses := []storage.ModelUse{}
	for rows.Next() {
		var use storage.ModelUse
		var latestEpoch sql.NullFloat64
		var latestText string
		if err := rows.Scan(&use.AgentKind, &use.Model, &use.Runs, &latestEpoch, &latestText); err != nil {
			return nil, fmt.Errorf("scan model use: %w", err)
		}
		if latestEpoch.Valid {
			if at, err := time.Parse(time.RFC3339Nano, latestText); err == nil {
				use.LastUsedAt = at.UTC()
			}
		}
		uses = append(uses, use)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list model use: %w", err)
	}
	return uses, nil
}

// ListReportedModels returns each distinct non-empty model a run reported or
// spent tokens on: the reported_model values of run_history and the model
// values of run_model_usage, each name once, in no defined order. It scans
// both tables, so its cost grows with history. Returns an empty slice (not
// nil) when none exist.
func (s *Store) ListReportedModels(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT reported_model FROM run_history WHERE reported_model != ''
		UNION
		SELECT model FROM run_model_usage WHERE model != ''`)
	if err != nil {
		return nil, fmt.Errorf("list reported models: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only query; close error is non-actionable

	models := []string{}
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, fmt.Errorf("scan reported model: %w", err)
		}
		models = append(models, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list reported models: %w", err)
	}
	return models, nil
}
