## 16. Reference Algorithms

### 16.1 Service Startup

```text
function start_service(once_mode):
  configure_logging()
  chosen_setup_token = take_from_own_environment("SORTIE_SETUP_TOKEN")   // no hook or agent inherits it
  start_observability_outputs()
  start_workflow_watch(on_change=reload_and_reapply_workflow)

  validation = validate_dispatch_config()
  if validation is not ok:
    log_validation_error(validation)
    fail_startup(validation)

  database_file = resolve_database_file(create_if_missing=true)
  if acquire_store_guard(database_file) is refused:       // before anything reads or migrates the store (Section 19.4)
    fail_startup(refusal)
  remove_setup_file_of_an_earlier_start()                 // a failure is a warning; startup continues

  open_or_create_sqlite_db()
  run_schema_migrations()
  // Section 15.8: every start, with or without the block and an HTTP port. A relative secret_file starts at the directory of the workflow file.
  reconcile_access_declaration(cfg.access)               // one transaction, not cancelled by a stop signal; an error fails startup
  remove_from_own_environment(variables_named_by(cfg.access))   // also for a block that was not applied; before any hook or agent starts
  host_socket = listen_on_host_socket()                   // early, so a command that connects now waits; null on Windows, and after a failure, which is a warning
  load_rate_layers()                                     // token_rates, the operator table, the last good fetched table beside the database, the embedded table
  price_unrecorded_runs_once()                           // rows written before costs were recorded, under the rates in force now; a failure is logged, startup continues, and the next start retries
  start_price_table_fetch_unless_disabled(refresh_every=24h)  // on unless price_table.fetch is false; a failure never blocks startup

  persisted_retries = sqlite.load_retry_entries()
  persisted_holds = sqlite.list_handoff_holds()          // handoff holds (Section 7.3); a failure is logged and none are held
  sqlite.delete_all_live_passes()                        // a failure is logged; startup continues

  state = {
    poll_interval_ms: get_config_poll_interval_ms(),
    max_concurrent_agents: get_config_max_concurrent_agents(),
    running: {},
    claimed: set(),
    retry_attempts: {},
    completed: set(),
    handoff_holds: by_issue_id(persisted_holds),
    blocker_round: set(),                                  // runtime-only (Section 8.2)
    agent_totals: {input_tokens: 0, output_tokens: 0, total_tokens: 0, seconds_running: 0},
    usage_windows: {}
  }

  for entry in persisted_retries:
    state = reconstruct_retry_timer(state, entry)        // an entry already due keeps a slot (Section 8.4)

  startup_terminal_workspace_cleanup()

  http_listener = bind_http_port()                        // none for port 0 or a taken default port; a taken port that the operator chose fails startup
  certificate = null
  if http_listener != null and server_tls_is_configured():
    certificate = keep_certificate()                      // Section 15.8: reads both files now and every minute; never fails startup
  setup_link = null
  if http_listener != null or host_socket != null:
    build_authenticator_chain_and_accounts()
  if http_listener != null:
    warn_if_exposed_without_credentials()
    keep_authentication_state_while_off()                 // Section 15.8: SQLite alone; a failed read fails startup
    setup_link = start_setup(chosen_setup_token)          // Section 15.8: null once an administrator exists or on a store with the marker; an error fails startup
  else if chosen_setup_token is set:
    log_warn("SORTIE_SETUP_TOKEN has no effect without an HTTP port")

  // Null without --once. Owned by the event loop, like state.
  once = null
  if once_mode:
    once = {polled: false, poll_failed: false, interrupted: false, candidates: {}, deferred: {}, outcomes: {}}  // deferred: issue_id -> slot or tick; outcomes: issue_id -> (identifier, run outcome)
    if cfg.agent.max_sessions == 0 and cfg.agent.max_tokens == 0 and cfg.agent.max_cost_usd == 0:
      log_warn("--once keeps starting sessions for an issue until it leaves the active states because agent.max_sessions, agent.max_tokens, and agent.max_cost_usd are all 0; set one of them to cap the run")

  if http_listener != null or host_socket != null:
    serve_each_listener()                                 // with a certificate the HTTP listener speaks TLS alone; the host socket never does
  if setup_link != null and standard_error_is_a_terminal():
    print_to_standard_error(setup_link)                   // never through the logger

  schedule_tick(delay_ms=0)

  event_loop(state, once)
  shut_down_server()                                      // closes both listeners and removes the socket file
  close_store()
  release_store_guard()                                   // after the store is closed
  return once_result(once)                               // the exit status is decided from it (Section 8.1)

function event_loop(state, once):
  loop:
    event = wait_for_next_event()

    if event is shutdown_request:
      if once != null:
        once.interrupted = true
      shutdown(state)
      return

    if event is retry_timer(issue_id):
      identifier = state.retry_attempts[issue_id].identifier or ""   // read before the handler pops the entry
      state, released = on_retry_timer(issue_id, state, release_held=(once != null))
      if released and issue_id not in once.outcomes:
        once.outcomes[issue_id] = (identifier, stopped)
    else if event is worker_exit(issue_id, reason, worker_result):
      state, outcome = on_worker_exit(issue_id, reason, worker_result, state)    // outcome: the run outcome of the attempt it recorded, empty when no running entry existed
      if once != null and outcome != "":
        once.outcomes[issue_id] = (worker_result.identifier, outcome)
    else:
      state = handle_event(state, event)                 // tick, agent update, reaction continuation, and the rest, unchanged

    // A pending shutdown request wins over the settled check, so an interruption is never reported as a settled run.
    if once != null and no_shutdown_requested() and once_settled(state, once):
      shutdown(state)
      return

function once_settled(state, once):
  return once.polled and once.deferred is empty
    and state.running is empty and state.claimed is empty and state.retry_attempts is empty   // pending reactions do not count

function shutdown(state):                                 // the one body both exits share
  mark_draining()
  stop_tick_timer()
  drain_running_workers(state)                            // each drained exit goes through on_worker_exit and records its outcome in once mode
  stop_event_retry()
  drain_triage_runs()
  drain_tracker_ops()                                     // delivers the final comments and notifications before the process exits
  cancel_retry_timers()
```

### 16.2 Poll-and-Dispatch Tick

```text
on_tick(state, once):
  # Preflight forces a defensive reload, so it runs before every step
  # that reads config, not only before dispatch.
  validation = validate_dispatch_config()
  state = apply_config_to_state(state, current_config())
  report_new_advisories(current_config().advisories() + worker_config().advisories())

  state = reconcile_running_issues(state, skip_reactions=(once != null))   // once mode runs no reaction or label-command step on any path

  state.sweep_tick_counter += 1
  if state.sweep_tick_counter >= sweep_every_n_ticks:
    state.sweep_tick_counter = 0
    sweep_workspaces(state)

  # Runs whether or not validation passed, so the figures and the hold
  # edges stay current; reads nothing while no ceiling is above 0.
  spend_hold = evaluate_spend_ceiling(state, now())    // Section 8.4: none, daily_spend_ceiling, weekly_spend_ceiling, or monthly_spend_ceiling

  if validation is not ok:
    log_validation_error(validation)
    if once != null and not once.polled:
      once.polled = true
      once.poll_failed = true                            // a later tick keeps once.deferred and tries again
    notify_observers()
    schedule_tick(state.poll_interval_ms)
    return state

  if once != null and once.polled and once.deferred is empty:
    notify_observers()                                   // nothing waits for a later tick: fetch nothing, dispatch nothing
    schedule_tick(state.poll_interval_ms)
    return state

  issues = tracker.fetch_candidate_issues()
  if issues failed:
    log_tracker_error()
    if once != null and not once.polled and not cancelled_by_shutdown(error):
      once.polled = true
      once.poll_failed = true
    notify_observers()
    schedule_tick(state.poll_interval_ms)
    return state

  sorted = sort_for_dispatch(issues, current_config().dispatch)   // candidate order entry, priority rank, created_at, identifier (Section 8.2)
  check_priority_names(current_config().dispatch)                 // warns about written names the tracker does not have, once for each set

  # Also re-evaluates an issue it already holds that has a pending fix reaction
  # (ci, review, bot-review, merge-conflict) not waiting as "issue_state".
  # It adds no issue with a handoff hold, except one whose queued run a budget
  # gate refused.
  state = rebuild_budget_exhausted(state, sorted)
  # A release by a person's gesture moves the park from state.parked to
  # state.park_releases and keeps its persisted row; a release by a worker
  # exit that observed work deletes the row (Section 14.2). A state that would
  # release a park is confirmed first (confirmed_park_state, below).
  # A person's release of the park of a held issue also removes the hold and
  # resets its count of CI fixes.
  state = refresh_parked_issues(state, sorted)
  state = park_exhausted_absences(state, sorted)

  # The first tick dispatches every candidate and remembers their IDs. A later
  # tick dispatches only the candidates of that poll still waiting in
  # once.deferred, evaluated against this fetch; a deferred ID this fetch did
  # not return is dropped, and a candidate it returns that the poll did not is
  # never dispatched.
  if once != null:
    if not once.polled:
      once.candidates = ids(sorted)
    sorted = once.dispatch_input(sorted)

  wake_capacity_waiting_retries(state)
  kept = kept_slots(state)                               // taken once for the pass
  pass = {round: state.blocker_round, evaluated: false, left_unread: false}

  for issue in sorted:
    if no_available_slots(state, kept):                  // global slots, or SSH places, beyond the kept ones
      if once != null:
        once.defer_from(issue, sorted, slot)            // this candidate and every later one wait for capacity
      break

    # Refuses an issue with a handoff hold, and, after a hold ended outside the
    # active states, one that no direct read has shown active since and no
    # listing has lacked (Section 8.2).
    # Skips an issue whose state has no slot beyond the kept ones. Reads
    # blockers under the rule of Section 8.2, which marks the pass evaluated,
    # adds an issue found not ready to pass.round, and holds the ready issues
    # behind an unread one with earlier_issue_unread.
    if should_dispatch(issue, state, kept, pass):
      # A candidate that failed a gate of its own keeps that reason; this
      # one passed them all and only the hold keeps it from starting.
      if spend_hold != none:
        record_candidate_hold(state, issue, spend_hold)        // counts the reason; logs nothing
        if once != null:
          once.drop(issue.id)                            // the run does not wait for the window to reset
          once.outcomes[issue.id] = (issue.identifier, stopped)
        continue
      issue, dispatch_read, dispatchable = hold_for_stage_hop(issue, state)   // Section 16.4
      if not dispatchable:
        pass.round.add(issue.id)                         // a check of its own holds it, so it takes no further read
        if once != null:
          once.defer(issue.id, tick)                     // evaluated again on the next tick
        continue
      # Right after rule resolution and before the adapter lookup.
      # The model is the one the dispatch is configured with, not the runtime's
      # default when the settings name none.
      (agent_kind, template_id, rule_name) = resolve_rule(issue, state.dispatch_cfg, hop_route_of(state, issue.id), state.default_agent_kind, state.default_template_id)
      model = configured_model(state.cfg, (agent_kind, rule_name))
      held, hold = usage_limit_gate(state, agent_kind, model, own_retry=false, grace=state.poll_interval_ms, now())
      if held:
        record_candidate_hold(state, issue, usage_limit, hold)   // the candidate takes no slot; later candidates are still evaluated
        pass.round.add(issue.id)                         // so one agent's issues do not take every blocker read
        if once != null:
          once.drop(issue.id)                            // the run does not wait for the reset
        continue
      # An issue with a pending park release reads its comments once its
      # agent kind, template, and attempt settings pass (Section 16.4), then
      # the record of the comments Sortie posted on it. A failed read of
      # either holds the issue and keeps the release, so no run starts on a
      # partial view.
      release = state.park_releases[issue.id]
      posted = []
      if release != null:
        comments, err = tracker.fetch_issue_comments(issue.id)
        if err != null:
          release_host(issue.id)
          hold(issue, park_comments_unread)
          pass.round.add(issue.id)
          if once != null:
            once.defer(issue.id, tick)                   // the next tick reads again
          continue
        posted, err = store.list_posted_comments(issue.id)   // after the comment read
        if err != null:
          release_host(issue.id)
          hold(issue, park_comments_unread)
          pass.round.add(issue.id)
          if once != null:
            once.defer(issue.id, tick)                   // the next tick reads again
          continue
        issue.comments = comments                        // every other field stays the candidate's
        dispatch_read = comments                         // the later read of the two wins the handover
      # The seed holds the pull request's review comments no run of the
      # issue was given, per configured kind without a triage block; nil
      # dispatches as before.
      seed = fresh_run_seed(issue, state)
      # A candidate that holds a standing escalation is read against the
      # handoff state before it is claimed (Section 16.3).
      state = end_outside_handoff(state, issue.id, issue.state)
      # An issue whose agent kind, template, or attempt settings are refused
      # joins pass.round too. The "issue dispatched" record carries the
      # issue's order entry and priority name (Section 13.1).
      state = dispatch_issue(issue, state, attempt=null, continuation_context=seed, release=release, posted=posted, dispatch_read=dispatch_read)
      if release != null and issue.id in state.running:
        consume_park_release(state, issue.id)            // deletes the pending release and its row
      if once != null:
        once.dispatched(issue.id)                        // an agent kind, template, or attempt setting dispatch_issue refuses drops the ID and records failed
    else if once != null:
      // No slot for the issue's state: defer(slot). Blocker read failed or
      // not made, for the issue or one before it: defer(tick). Ineligible,
      // blocked, or blockers incomplete: drop; no later tick dispatches it.
      once.note_skip(issue, skip_reason)

  # No session can free a slot once nothing runs and no retry keeps one.
  if once != null and state.running is empty and kept_slots(state) is empty:
    once.drop_slot_waiters()

  if pass.evaluated and not pass.left_unread:
    state.blocker_round = set()                          // the round ends

  # Reached only when the candidate fetch succeeded; §13.7.2 states the rule.
  state = prune_acknowledgements(state)

  if once != null:
    once.polled = true                                   // set once a tick has reached the dispatch loop

  notify_observers()
  schedule_tick(state.poll_interval_ms)
  return state
```

The poll tick and the wake leave a kept slot free. The event loop also runs the wake after worker exits.

```text
function kept_slots(state):                               // total, and by lowercased issue state where known
  return count of state.retry_attempts entries that keep a slot

function wake_capacity_waiting_retries(state):
  taken = kept_slots(state)
  for entry in retries waiting for a free slot, earliest due first:
    if a slot is free for the entry's state beyond the running sessions and taken:
      taken.add(entry.state)
      make_retry_due_now(state, entry)                    // the entry keeps its slot until the fire
```

The release pass judges each park by a confirmed state, so a listing that trails Sortie's own state change does not read as a person moving the issue:

```text
function confirmed_park_state(park, issue_id, listed_state):
  if listed_state is empty or park.parked_state is empty or listed_state equals park.parked_state, case-insensitively:
    return listed_state
  read, err = tracker.fetch_issue_by_id(issue_id)
  if err:
    return ""                                        # an empty state releases nothing
  return read.state
```

### 16.3 Reconcile Active Runs

```text
function reconcile_running_issues(state):
  state = return_dropped_watches(state)
  state = reconcile_stalled_runs(state)

  read_ids = keys(state.running) and keys(state.stage_hops) plus the issue IDs of state.pending_reactions and state.handoff_holds
  if read_ids is empty:
    state = reconcile_ci_status(state)
    state = reconcile_review_comments(state)
    return state

  read_started_at = now()                              // kept as taken, so reads compare by elapsed time
  refreshed = tracker.fetch_issue_states_and_labels_by_ids(read_ids)
  if refreshed failed:
    log_debug("keep workers running")
    state = reconcile_handoff_holds(state, listed=null)
    state = defer_elsewhere(state, covers=(pending -> pending.wait == "issue_state"))
    state = reconcile_ci_status(state)
    state = reconcile_review_comments(state)
    return state

  for issue in refreshed:
    entry = state.running[issue.id]
    if entry is absent:
      if issue.state in terminal_states:
        release_issue_runtime_state(state, issue.id)   # removes a handoff hold too
      continue
    if issue.state is empty:                           // the issue reads no configured state
      if confirm_no_state(entry.no_state_observed):    // sets an unset flag and returns false; true when already set
        state = terminate_running_issue(state, issue.id, cleanup_workspace=false)
      else:
        log_info("deferred stop for issue without a state label")
      continue
    entry.no_state_observed = false
    if issue.state in terminal_states:
      state = terminate_running_issue(state, issue.id, cleanup_workspace=true)
    else if issue.state in active_states:
      record_issue_read(entry, issue, read_started_at)
    else:
      state = terminate_running_issue(state, issue.id, cleanup_workspace=false)

  state = reconcile_handoff_holds(state, listed=refreshed)   # also when reactions are skipped
  state = defer_elsewhere(state, covers=(pending ->
      pending.issue_id in refreshed
      and refreshed[pending.issue_id].state is not handoff_state   // every state, when none is configured
      and not issue_is_driven(state, pending.issue_id)))           // running, retrying, claimed, parked, or held
  state = reconcile_ci_status(state)
  state = reconcile_review_comments(state)
  return state
```

A fix kind is `ci`, `review`, `bot-review`, or `merge-conflict`. The watch of a scheduled fix waits in `state.queued_watches` (Section 7.3):

```text
function return_dropped_watches(state):
  for key, watch in state.queued_watches:
    if watch.issue_id in state.running or the retry slot of watch.issue_id holds a retry of watch.kind:
      continue
    forget_queued_fix(state, watch.issue_id, watch.kind)
    if key not in state.pending_reactions:
      watch.head_recorded_at = zero           // an unchanged head is not someone else's push
      watch.watch_restarted_at = now
      state.pending_reactions[key] = watch
      log_info("watch restored", watch.kind)
  return state

function forget_queued_fix(state, issue_id, kind):
  watch = state.queued_watches.pop(reaction_key(issue_id, kind))
  if watch is present and watch.fix_unstarted:
    watch.fix_unstarted = false
    give back one of state.reaction_attempts for (issue_id, kind), not below zero

function defer_elsewhere(state, covers):
  for key, pending in state.pending_reactions where pending.kind is a fix kind:
    if pending.escalated_at is set or now < pending.pending_retry_at or not covers(pending):
      continue
    pending.pending_retry_at = now + poll_interval_ms
    pending.watch_restarted_at = pending.pending_retry_at
    delete(state.pending_reactions, key)
    hold_reaction(state, key, pending, "issue_state")          // no forge call
  return state

function reaction_hold(state, issue_id):
  if issue_id in state.parked:
    return "parked", true
  if issue_id in state.budget_exhausted:
    return "budget", true
  return "", false

function hold_reaction(state, key, pending, wait):
  if pending.held_since is zero or pending.wait not in ("issue_state", "parked", "budget"):
    pending.held_since = now                   // scheduling a fix zeroes it
  if retention_days > 0 and now - pending.held_since > retention_days:
    end the watch as an elapsed watch window does, and log_warn with wait
    return
  pending.wait = wait
  state.pending_reactions[key] = pending

function mark_holds(state, issue_id, kind, subject, marked):
  end = state.fix_ends[reaction_key(issue_id, kind)]
  if end is absent:
    return marked                              // the stored dispatched mark decides
  if end.subject is known and subject != end.subject:
    return false
  return issue_id in state.running or now - end.at < recording_lag   // one minute
```

A handoff hold keeps back one handoff (Section 7.3). The hold pass runs on every tick:

```text
function reconcile_handoff_holds(state, listed):        # listed is null after a failed batch read
  for issue_id, hold in state.handoff_holds:
    if issue_id in state.running:
      continue                                          # its exit deals with a person's move
    if hold_handoff is off, or ci_provider or scm_adapter is nil, or once mode:
      if a failed handoff write still backs off:
        continue
      if handoff_state is not empty:
        end_handoff_hold(state, hold, "switched_off")
      else:
        remove_handoff_hold(state, issue_id)
      continue
    if listed is not null and (issue_id not in listed or listed[issue_id].state != hold.held_state):
      read, err = tracker.fetch_issue_by_id(issue_id)
      if err is not_found:
        release_issue_runtime_state(state, issue_id)    # as for a terminal issue
        continue
      if err:
        continue
      if hold.held_state is empty and read.state in active_states:
        hold.held_state = read.state
      else if read.state != hold.held_state:            # an empty state counts at the second reading in a row
        apply_person_move(state, hold, read.state)
        continue
    if now >= hold.clock_started_at + hold_timeout_ms and issue_id not in state.parked:
      cancel the queued run of a fix kind, if any
    if no run is queued and the issue has no ci watch, pending or in state.queued_watches:
      create the ci watch, due now, from the issue's latest successful run and the hold's pull request
      state.reaction_attempts[reaction_key(issue_id, "ci")] = hold.fixes_used
      if the stored ci head is marked and triage has not handled it:
        note in state.fix_ends that its fix ended now

  # A deleted issue clears the escalation of a closed pull request (Section 11A.7).
  for every standing ci escalation with trigger "pull_request_closed" whose issue is not running:
    if listed is not null and issue_id not in listed and tracker.fetch_issue_by_id(issue_id) is not_found:
      release_issue_runtime_state(state, issue_id)
  return state

function end_handoff_hold(state, hold, reason):          # reasons and texts in Section 11A
  read, err = tracker.fetch_issue_by_id(hold.issue_id)
  if err is not_found:
    release_issue_runtime_state(state, hold.issue_id)
    return
  if err:
    look again later
    return
  if read.state in terminal_states:
    record_terminal_outcome(state, hold.issue_id, read.state)   # also resets the stage hop count
    release_issue_runtime_state(state, hold.issue_id)
    return
  if read.state != hold.held_state and not (hold.held_state is empty and read.state in active_states):
    apply_person_move(state, hold, read.state)
    return
  save hold.end_reason = reason                          # a write that fails after it took effect keeps its reason
  err = tracker.transition_issue(hold.issue_id, handoff_state)
  if err is not_found:
    release_issue_runtime_state(state, hold.issue_id)
    return
  if err is refused:                                     # authentication or payload error
    announce(state, hold, "write_refused")
  if err:
    look again later                                     # repeated without an agent run
    return
  finish_handoff_hold(state, hold, reason)

function finish_handoff_hold(state, hold, reason):
  if ci_provider and scm_adapter exist and the issue has no ci watch, pending or in state.queued_watches:
    create the ci watch, with nothing noted in state.fix_ends
  record the outcome handed_off with reason, its text, the commit, and the named checks
  reset_stage_hop(state, hold.issue_id, "handoff")
  if reason != "moved":
    metrics.inc_handoff_transitions("success")
    release the issue's park
  if reason needs a person:
    announce(state, hold, reason)
  if reason in ("passed", "optional_not_passed"):
    remove_hold_label(state, hold.issue_id)
  if reason == "merged":
    drop the ci watch
  else if reason needs a person:
    let an escalation stand on the ci watch
  start merge_completion when it is configured
  remove_handoff_hold(state, hold.issue_id)
  state.budget_exhausted.remove(hold.issue_id)

function announce(state, hold, reason):
  if hold.announced:
    return
  hold.announced = true
  if ci_failure escalation is "label" and the issue does not carry escalation_label:
    store escalation_label as the issue's hold_label, and add the label
  publish escalation.ci_failure, case "handoff"

function apply_person_move(state, hold, read_state):
  cancel the queued run of a fix kind, if any
  if read_state == handoff_state:
    reason = hold.end_reason or "moved"
    finish_handoff_hold(state, hold, reason)
    if reason == "moved":
      store the hold's commit as the ci head, mark it, and drop the ci entry of state.fix_ends
      the ci watch reads no earlier than recording_lag after the issue's last run ended
  else if read_state in terminal_states:
    record_terminal_outcome(state, hold.issue_id, read_state)
    release_issue_runtime_state(state, hold.issue_id)
  else if read_state in active_states:
    remove_handoff_hold(state, hold.issue_id)             # the watches wait until the next run starts
    reset the count of CI fixes
  else:
    remove_handoff_hold(state, hold.issue_id)
    reset the count of CI fixes
    remove the ci watch and the watch of the canceled run
    give back the try of a run that never started
```

```text
function record_issue_read(entry, read, started_at):
  if started_at is not after entry.issue_read_at:
    return                                             // an older read never replaces a newer one
  if not trails_own_transition(entry, read.state):
    entry.issue.state = read.state
  if the entry awaits a written state and read.state equals it, case-insensitively:
    the entry awaits nothing                           // the tracker has caught up
  entry.issue.labels = read.labels
  entry.issue_read_at = started_at                     // zero while the entry holds the dispatch read

function read_keeps_run(entry, state):
  if state is empty:
    return false
  if state in active_states:
    return true
  return state equals tracker.handoff_state (case-insensitive) and entry.reaction_kind is a known kind

function on_issue_read(state, msg):                    // the event loop's handling of the worker's post-transition read
  entry = state.running[msg.issue_id]
  if entry is absent or entry.dispatch_id != msg.dispatch_id or entry.pending_cleanup:
    return                                             // dropped without a log
  if not read_keeps_run(entry, msg.read.state):
    return                                             // only reconciliation stops a run
  record_own_transition(entry, msg.read, msg.started_at)

function record_own_transition(entry, written, started_at):   // written: the state the transition wrote, with the labels read after it
  shown = entry.issue.state equals written.state, case-insensitively
  if entry.issue.state equals the state the issue had before the transition, case-insensitively:
    entry.issue.state = written.state                  // also when a newer read, recorded first, still holds it
  record_issue_read(entry, written, started_at)        // changes nothing when a newer read is recorded: it keeps its labels and instant
  if not shown:
    the entry awaits written.state                     // the report is not a read showing it
```

After dispatch, `record_issue_read` and `record_own_transition` are the only writers of the entry's state and labels. A read queued ahead of its run's exit is applied before the exit identity is built. The entry also holds `dispatch_labels`, a copy of the dispatch read's labels that no later read changes.

`trails_own_transition(entry, state)` is true when the entry awaits a written state and `state` equals the state the issue had before the transition, case-insensitively. The entry therefore keeps the written state while a search that trails Sortie's own write still returns the old one. Any other state is accepted, and once a read recorded on the entry has shown the written state, every read is accepted again. `resolve_terminal_observation` returns reconciliation's terminal observation, else the worker's per-turn observation unless it trails the run's own transition, else the state the entry holds, and a park a worker exit takes records what it returns. A refresh after a turn never ends the wait, because only the last one reaches the entry, at the exit. The rule changes nothing about which reads stop a run.

The refresh also reads every issue that holds a stage hop record (§8.5), and a hop record decides a no-state reading through `confirm_no_state` on its own flag: the first reading keeps the record, its count, and its hold, and the second resets it with the `not_active` trigger. A reading in a configured state clears the flag, and an issue missing from the response leaves every flag as it is. A run that ends before the second reading takes the exit disposition of its last configured state, because the exit reads the entry's issue snapshot, which a no-state reading never updates.

For an issue the refresh reads in a non-terminal state while Sortie does not drive it, and which holds a standing escalation, the refresh ends each standing escalation of the issue and drops its entry and counter (§8.5 Part B). The dispatch loop of Section 16.2 applies the same reading to a candidate that holds a standing escalation before it claims the candidate, because the release of a park can dispatch the issue on the tick that releases it.

```text
function end_outside_handoff(state, issue_id, listed_state):
  escalated = [entry for entry in state.pending_reactions of issue_id if entry.escalated_at is set]
  if handoff_state is empty or escalated is empty:
    return state
  if listed_state is not empty:
    clear no_state_observed on every entry of escalated
    if listed_state equals handoff_state, case-insensitively:
      return state
  if issue_id in state.running, state.retry_attempts, state.claimed, state.parked, or state.handoff_holds:
    return state

  # A search can trail Sortie's own handoff write, so a listing never decides alone.
  read, err = tracker.fetch_issue_by_id(issue_id)
  if err:
    return state                                      # never a no-state reading
  if read.state is empty:
    confirmed = [confirm_no_state(entry.no_state_observed) for entry in escalated]
    if not all(confirmed):
      return state
  else:
    clear no_state_observed on every entry of escalated
    if read.state equals handoff_state, case-insensitively, or read.state in terminal_states:
      return state

  for entry in escalated:
    end_escalation(entry)                             # the record keeps its subject
    delete(state.pending_reactions, entry.key)
    delete(state.reaction_attempts, entry.key)
    if entry.kind == "bot-review":
      delete(state.reaction_reported_comments, entry.key)
  return state
```

The CI pass, without its watch window, triage, and retry-slot checks (Section 11A.4). The retry-slot check also covers an active run, as in the review pass below. The watch of a held issue is checked by the rules of Section 11A instead, with no watch window:

```text
function reconcile_ci_status(state):
  if ci_provider is nil:
    return state

  for key, pending in state.pending_reactions where pending.kind == "ci":
    delete(state.pending_reactions, key)

    if now < pending.pending_retry_at:
      state.pending_reactions[key] = pending
      continue

    # Every re-enqueue below first backs off pending.pending_retry_at.
    if pending.issue_id in state.handoff_holds:
      check_held_head(state, key, pending)               # Section 11A
      continue
    pr, err = scm_adapter.get_mergeability(pending.pull_request)
    if pr.closed and not pr.merged and pending.escalation_trigger == "pull_request_closed":
      state.pending_reactions[key] = pending             # reads no head and no check, and starts nothing (Section 11A.7)
      continue
    if err is not_found or pr.merged or pr.closed:
      end_escalation(pending)
      delete(state.reaction_attempts, key)
      continue                                           # the watch ends
    head = pr.head_sha
    if err or head is empty:
      state.pending_reactions[key] = pending
      continue
    stored_head, dispatched, err = store.get_reaction_fingerprint(pending.issue_id, "ci")
    if err:
      stored_head, dispatched = head, false              # a failed read is not a head change
    marked = false
    if stored_head != head:
      err = store.upsert_reaction_fingerprint(pending.issue_id, "ci", head)   # clears the mark
      if err:
        state.pending_reactions[key] = pending
        continue
      start a new feedback epoch for head (Section 11A.9)
    else if pending.escalated_at is not set:             # a new head is never held
      marked = mark_holds(state, pending.issue_id, "ci", head, dispatched)
    # Ahead of the status read, so a held head costs none. With hold_handoff on, or while
    # a hold_label is stored, it is read anyway, so that the label can still be removed.
    if marked and not hold_handoff and the issue has no stored hold_label:
      state.pending_reactions[key] = pending
      continue
    if hold_handoff:
      checks, err = ci_provider.fetch_pull_request_checks(pr, head, ignore_checks)
      result.status = fold_checks(checks).reaction_status()   # only a required check makes it failing
    else:
      result, err = ci_provider.fetch_ci_status(pending.pull_request, head, ignore_checks)

    if err:
      log_warn("CI status fetch failed, will retry next tick")
      state.pending_reactions[key] = pending
      continue

    switch result.status:
      case "passing":
        delete(state.reaction_attempts, key)
        end_escalation(pending)            # a passing verdict ends a standing escalation
        remove_hold_label(state, pending.issue_id)       # the label the end of a hold set (Section 11A)
        state.pending_reactions[key] = pending           # the watch goes on for a later head
      case "pending":
        state.pending_reactions[key] = pending
      case "failing":
        if marked:
          state.pending_reactions[key] = pending
          continue
        if pending.escalated_at is set:
          if pending.escalation_trigger == "budget_exhausted" and not fixes_spent(state, pending):
            end_escalation(pending)
          else:
            state.pending_reactions[key] = pending   # a standing escalation dispatches nothing
            continue
        wait, held = reaction_hold(state, pending.issue_id)
        if held:
          pending.watch_restarted_at = pending.pending_retry_at   # the window is measured from here
          hold_reaction(state, key, pending, wait)     # "parked" or "budget"; runs no triage, records no run
          continue
        handle_ci_failure(state, pending, result)

  return state
```

```text
function reconcile_review_comments(state):
  if scm_adapter is nil:
    return state

  now = utc_now()

  for key, pending in state.pending_reactions where pending.kind == "review":
    delete(state.pending_reactions, key)
    data = pending.kind_data  # ReviewReactionData
    rkey = reaction_key(pending.issue_id, "review")

    # Watch window; a spent counter survives the drop. The cached
    # handed-off set is dropped at any counter value, its rows are kept.
    # watch_start is watch_restarted_at when a retry-slot deferral, a hold, or
    # the return of a dropped fix's watch set it, else created_at. A standing escalation is never
    # aged out.
    if review_config.watch_window_ms > 0 and pending.escalated_at is not set and now - watch_start(pending) > review_config.watch_window_ms:
      cancel_triage(pending)
      if state.reaction_attempts[rkey] < review_config.max_continuation_turns:
        delete(state.reaction_attempts, rkey)
      delete(state.handed_off_comments, rkey)
      log_warn("review watch window elapsed, dropping")
      continue

    # Poll throttle
    if now < pending.pending_retry_at:
      state.pending_reactions[key] = pending
      continue

    # An unfinished triage run makes this pass's fetch redundant
    if pending.triage is set and not triage_finished(pending.triage):
      pending.pending_retry_at = now
      state.pending_reactions[key] = pending
      continue

    # Fetch, then drop allowlisted authors and the outdated comments that do
    # not reach a run (Section 11B.4 step g)
    actionable, err = fetch_actionable_comments(state, pending.issue_id, "review", data)
    if err is a failed store read:
      pending.pending_retry_at = now + poll_interval
      state.pending_reactions[key] = pending
      log_warn("failed to read stored comment state, deferring")
      continue
    if err:
      pending.pending_attempts++
      pending.pending_retry_at = now + backoff(pending.pending_attempts)
      state.pending_reactions[key] = pending
      log_warn("review fetch failed, retrying with backoff")
      continue

    # Debounce timestamp
    max_time = max(c.submitted_at for c in actionable)

    if len(actionable) == 0:
      if pending.escalated_at is set:
        end_escalation(pending)
        delete(state.reaction_attempts, rkey)
      cancel_triage(pending)
      pending.pending_retry_at = now + poll_interval
      state.pending_reactions[key] = pending
      continue

    # Fingerprint from the sorted actionable comment IDs
    fingerprint = sha256(sorted(c.id for c in actionable))

    # Dedup via reaction_fingerprints table
    store.upsert_reaction_fingerprint(pending.issue_id, "review", fingerprint)
    stored_fp, dispatched = store.get_reaction_fingerprint(pending.issue_id, "review")
    if mark_holds(state, pending.issue_id, "review", fingerprint, stored_fp == fingerprint and dispatched):
      pending.pending_retry_at = now + poll_interval
      state.pending_reactions[key] = pending
      continue

    # Handed-off check, also when the fingerprint read failed. A comment is
    # new when it is outside the handed-off set and the running turn's IDs;
    # created_at stays untouched
    if not loaded(state.handed_off_comments[rkey]):
      ids, err = store.list_reaction_handoffs(pending.issue_id, "review")
      if err:
        log_warn("failed to load handed-off comments, deferring")
        pending.pending_retry_at = now + poll_interval
        state.pending_reactions[key] = pending
        continue
      state.handed_off_comments[rkey] = set(ids)
    # A standing escalation dispatches nothing. A budget escalation ends
    # when no comment is new; a triage escalation ends when the set the
    # command judged changed (Section 11B.4)
    if pending.escalated_at is set:
      if pending.escalation_trigger == "budget_exhausted":
        ends = not any(is_new_comment(state, pending.issue_id, "review", c) for c in actionable)
      else:
        ends = fingerprint != pending.escalation_subject
      if not ends:
        pending.pending_retry_at = now + poll_interval
        state.pending_reactions[key] = pending
        continue
      end_escalation(pending)
      delete(state.reaction_attempts, rkey)

    if not any(is_new_comment(state, pending.issue_id, "review", c) for c in actionable):
      if all(c.id in state.handed_off_comments[rkey] for c in actionable):
        store.mark_reaction_dispatched(pending.issue_id, "review")
      pending.pending_retry_at = now + poll_interval
      state.pending_reactions[key] = pending
      continue

    # Debounce
    if max_time is set and now - max_time < debounce_ms:
      pending.pending_retry_at = max_time + debounce_ms
      state.pending_reactions[key] = pending
      continue

    # A park or a budget ceiling holds the reaction until it ends
    wait, held = reaction_hold(state, pending.issue_id)
    if held:
      pending.pending_retry_at = now + poll_interval   # not the next poll, unlike a retry-slot deferral
      pending.watch_restarted_at = pending.pending_retry_at   # an interval past the window cannot expire the watch first
      hold_reaction(state, key, pending, wait)      # waits as "parked" or "budget"
      continue

    # Retry slot arbitration (Section 7.5)
    if retry_slot_incumbent(state, pending.issue_id) is not nil or fix_waits_for_run(state, pending.issue_id):
      pending.watch_restarted_at = now
      state.pending_reactions[key] = pending
      continue

    # Continuation budget; a set reaching this point holds a new comment
    turn_count = state.reaction_attempts[rkey]
    # The escalation keeps the entry pending with the escalation recorded
    if turn_count >= review_config.max_continuation_turns:
      escalate_review_failure(state, pending, turn_count)
      continue

    review_context = build_review_template_map(actionable)

    # Triage gate, above the dispatch counter
    verdict = triage_gate(state, pending, review_config.triage, review_context)
    if verdict == "handled":
      delete(state.fix_ends, rkey)                  # the answer keeps its mark
    if verdict in ("wait", "handled"):
      pending.pending_retry_at = now + poll_interval
      state.pending_reactions[key] = pending
      continue
    if verdict == "escalate":
      escalate_review_failure(state, pending, turn_count)
      continue

    # The fingerprint is marked dispatched by the retry handler, after the
    # scheduled retry fires and dispatch succeeds
    schedule_retry(state, pending.issue_id, pending.attempt, {
      identifier: pending.identifier,
      delay_type: continuation,
      keeps_slot: true,                 # every reaction fix and label command does (Section 8.4)
      continuation_context: {"review_comments": review_context},
      reaction_kind: "review",
      continuation_target: the pull request of pending     # every retry and the run of this fix carry it
    })
    state.reaction_attempts[rkey]++
    pending.fix_unstarted = true
    pending.held_since = zero
    state.queued_watches[rkey] = pending           # the watch waits here until the run starts or the fix is dropped
    # The comments join the handed-off set when the run exits normally,
    # not here (Section 16.6)

  return state
```

```text
function fix_waits_for_run(state, issue_id):            // Section 7.5
  return handoff_state is not empty and issue_id in state.running
```

The bot review and merge conflict passes apply `mark_holds` to their own subject and `reaction_hold` ahead of their retry-slot arbitration, each setting its next check one of its own poll intervals ahead (Sections 11D and 11E). Every pass that schedules a fix of a fix kind counts the try and moves its entry to `state.queued_watches` as the review pass does.

### 16.4 Dispatch One Issue

```text
function dispatch_issue(issue, state, attempt, release, posted, dispatch_read):
  (agent_kind, template_id, rule_name) = resolve_rule(
    issue, state.dispatch_cfg, hop_route_of(state, issue.id),
    state.default_agent_kind, state.default_template_id
  )
  // The lineage holds the stage.previous pair, the chain identifier, and the
  // pass dispatch time. A dispatch no hop reached starts a chain; a retry
  // passes the lineage it froze instead (Section 16.6).
  stage_lineage = with_chain_id(fresh_lineage(state, issue.id, rule_name))

  // The selection is frozen per claim; the settings are resolved for every attempt.
  attempt_settings = resolve_attempt_settings(state.cfg, (agent_kind, rule_name), ssh_host)
  if attempt_settings.refusals is not empty:
    release_host(issue.id)
    log_error("agent settings refused")
    return state

  // A release hands the run its park context and, when the selection still
  // names the kind and template the parked run used, its session. The worker
  // renders the context as `park` on turn 1 and on no later turn.
  park_context = null
  resume_session_id = null
  if release != null:
    park_context = park_context_of(release, issue.comments, posted)
    resume_session_id = resume_session_for(release.session_id,
      (release.agent_kind, release.template_id), (agent_kind, template_id))

  worker = spawn_worker(
    fn -> run_agent_attempt(issue, attempt, attempt_settings.settings, parent_orchestrator_pid, park_context, resume_session_id, dispatch_read) end
  )

  if worker spawn failed:
    return schedule_retry(state, issue.id, next_attempt(attempt), {
      identifier: issue.identifier,
      error: "failed to spawn agent"
    })

  state.running[issue.id] = {
    worker_handle,
    monitor_handle,
    identifier: issue.identifier,
    issue,
    dispatch_id,                                         // minted per dispatch, never reused
    events: register_event_buffer(state, dispatch_id),   // bounded buffer of the run's retained agent events (Section 13.9)
    agent_kind,
    template_id,
    rule_name,
    stage_lineage,
    rule_settings_applied: attempt_settings.settings.rule_name != "",
    configured_model: attempt_settings.settings.model,
    configured_effort: attempt_settings.settings.effort,
    session_id: null,
    agent_pid: null,
    last_agent_message: null,
    last_agent_event: null,
    last_agent_timestamp: null,
    agent_input_tokens: 0,
    agent_output_tokens: 0,
    agent_total_tokens: 0,
    last_reported_input_tokens: 0,
    last_reported_output_tokens: 0,
    last_reported_total_tokens: 0,
    retry_attempt: normalize_attempt(attempt),
    started_at: now_utc()
  }
  entry = state.running[issue.id]
  if entry.stage_lineage.dispatched_at is zero:
    entry.stage_lineage.dispatched_at = entry.started_at   // the first run of a pass dates the pass
  mark_stage_hop_dispatched(state, issue.id)
  record_running_pass(issue.id, entry)                   // only with a rule, a chain, and no reaction kind; a failure is logged

  state.claimed.add(issue.id)
  state.retry_attempts.remove(issue.id)
  return state
```

The `resolve_rule` call takes the hop route first, then the stage labels, and then evaluates the rules without a stage label in order, returning the first match:

```text
function resolve_rule(issue, dispatch_cfg, hop, default_agent_kind, default_template_id):
  // The hop route names the rule the issue's latest hop advanced to. It
  // wins while the issue carries the target's stage label, so a leftover
  // label of a downstream stage cannot pull the issue past its target.
  if hop.target_rule is set and issue.labels contains hop.target_label (case-insensitive):
    rule = dispatch_cfg.rule_named(hop.target_rule)
    if rule exists:
      return selection_of(rule)

  staged = [rule for rule in dispatch_cfg.rules
            if rule.stage is set and issue.labels contains rule.stage (case-insensitive)]
  if staged is not empty:
    // The most downstream candidate: one that no other candidate reaches by
    // following next links forward from it. The lowest list index breaks ties.
    return selection_of(most_downstream(staged))

  for rule in dispatch_cfg.rules:
    if rule.stage is set:
      continue                                      // a staged rule never matches here
    if rule is catch_all or rule.match succeeds for issue:
      return selection_of(rule)

  return dispatch_cfg.default, then the workflow-wide defaults

function hop_route_of(state, issue_id):
  record = state.stage_hops[issue_id]
  return {record.target_rule, record.target_label} if record exists else {}
```

See §5.3.9 for match semantics and stage labels. The resolved triple is recorded on `RunningEntry` and rides through retries and reaction-driven continuations. Each retry timer selects again from the configuration in force and keeps the recorded triple while that configuration still launches it (`on_retry_timer` in §16.6; §5.3.9).

`resolve_attempt_settings` lays the frozen rule's settings block over the top-level block of the frozen kind (§5.3.9) and returns the resolved block, the usage-reporting disposition of the frozen kind, the rule name and the stage label that hooks receive (§9.4), and the error-severity settings checks the block fails. The disposition derives from the sources the kind attaches, so neither the settings block nor the launch mode changes it. It runs on the event loop once per attempt, from the configuration snapshot the dispatching lane already holds, and the worker receives the result by value. The first dispatch, every retry, and every reaction continuation resolve it the same way (§8.4).

A poll tick holds an issue that carries a stage hop record until a read shows the hop's target label, so a candidate listing that lags the label write cannot send the issue back to the stage it just left. The hold runs after the issue is admitted as a candidate and before `resolve_rule`:

```text
function hold_for_stage_hop(issue, state):
  hop = state.stage_hops[issue.id]
  if hop is absent or hop.target_observed:
    return issue, null, dispatchable
  if issue.labels contains hop.target_label:
    mark_observed(state, issue.id)
    return issue, null, dispatchable
  read, err = tracker.fetch_issue_by_id(issue.id)
  if err:
    log_warn("stage hop target read failed, holding issue")
    return issue, null, held                             // retried next tick
  if read.state is empty:
    log_info("stage hop target read shows no state, holding issue")   // the record stays; reconciliation decides on the second reading
    return issue, null, held
  if is_terminal_state(read.state):
    reset_stage_hop(state, issue.id, "terminal")
    return issue, null, held
  if not is_active_state(read.state):
    reset_stage_hop(state, issue.id, "not_active")
    return issue, null, held
  mark_observed(state, issue.id)
  if read.labels does not contain hop.target_label:
    log_info("stage hop target label absent, hold released")
  issue.labels = read.labels                             // routing uses the fresher read
  return issue, read.comments, dispatchable             // an empty list when the read found no comment; null when no read ran

function mark_observed(state, issue_id):
  state.stage_hops[issue_id].target_observed = true
  persist_stage_hop_observed(issue_id)                   // a failure is logged; the runtime value stands
```

The hold reads at most once per hop and only when the listing lacks the target label, and a dispatch that follows the read carries the read's comments to the worker (below). A held issue the listing omits is never read here; reconciliation reads it every tick (§16.3). The retry lane needs no hold, because a made hop leaves the issue with no queued retry. The dispatch records the frozen stage lineage the render reads: `fresh_lineage(state, issue_id, rule_name)` returns the hop's source rule, outcome, chain identifier, and pass dispatch time when the issue holds a hop record whose target is `rule_name`, and an empty lineage otherwise, and `with_chain_id(lineage)` fills an empty chain identifier with a fresh random value that is never a dispatch or session identifier. A retry that keeps its frozen rule reuses the lineage it froze, an empty chain from a row written before chains were recorded included, and with it the pass dispatch time; a retry routed afresh computes it as a poll tick does. Every worker prompt render passes the pair with `stage.current`, which is the rule name when the rule carries a stage label and empty otherwise (§12.1).

A dispatch hands the worker the comments it already read, so the first turn of a run with the comment feed on reuses them instead of reading again. The retry timer hands over the comments of its `fetch_issue_by_id` read, the park release hands over the result of its `fetch_issue_comments` read, and the stage-hop hold hands over the comments of its read. When the park-release and stage-hop reads run in the same tick, the park-release read is handed over, because it runs later. A handover carries the fact that the read ran, an empty list included, and every other poll-tick dispatch hands over nothing. The handover is not a template input, so with the feed off nothing reads it.

The dispatch records the pass dispatch time on the lineage as its own start when the lineage holds none, so the first run of a pass dates the pass and every later run of it keeps that time. It then marks the issue's hop record dispatched, which ends the issue's listing between stages, the interval from the hop until a run of the issue is dispatched (§13.7.2). Poll-tick dispatches and retry dispatches both pass through this step. A poll-tick dispatch whose lineage the hop record supplies reads, before the mark, whether the record's `run_dispatched` was still false, and records that as its run's `first_after_hop`; a retry dispatch records false:

```text
function mark_stage_hop_dispatched(state, issue_id):
  hop = state.stage_hops[issue_id]
  if hop is absent or hop.run_dispatched:
    return
  hop.run_dispatched = true
  persist_stage_hop_dispatched(issue_id)                 // a failure is logged; the runtime value stands
```

### 16.5 Worker Attempt (Workspace + Prompt + Agent)

```text
function run_agent_attempt(issue, attempt, settings, orchestrator_channel, dispatch_read):
  // Every after_run call below passes SORTIE_RUN_OUTCOME. run_outcome(worker_ctx,
  // kind, err, declared) groups the status the exit that follows the hook
  // reports into succeeded, stopped, failed, or cancelled (Section 8.1), with
  // the ceiling-stop cause read from worker_ctx. It is decided before the
  // handoff evidence verdict, so a handoff the policy later withholds still
  // reads succeeded here.
  cfg = current_config()
  turn_timeout_ms = cfg.agent.turn_timeout_ms  // snapshot at attempt start; bounds every turn below, including the self-review phase's turns (not re-read per turn)

  // The comment feed reads its configuration from this attempt-start snapshot
  // for every boundary, the self-review phase's included, never from the
  // configuration re-read before that phase. It is off, with no tracker or
  // store call, unless the switch is on and the orchestrator supplied both
  // the report callback and the given-comment store. dispatch_read is the
  // comment read the dispatch already made, or null when it made none. Every
  // exit below, fail_worker, exit_cancelled, and exit_normal alike, first
  // calls feed.finish(session_id) so rows still waiting for a session
  // identifier are reported once, before the exit result is sent.
  feed = null
  if cfg.comment_feed.enabled and report_callback is present and given_comment_store is present:
    feed = new_comment_feed(cfg.comment_feed, issue.id,
      tracker_source(tracker, dispatch_read, posting_register, given_comment_store),
      given_comment_store,
      report=(rows) -> send(orchestrator_channel, {comments_given, issue.id, dispatch_id, rows}))

  // Dispatch-time in-progress transition (non-fatal). A run of an issue with a handoff hold makes none.
  if cfg.tracker.in_progress_state is configured and the issue had no handoff hold at dispatch:
    if issue.state == cfg.tracker.in_progress_state (case-insensitive):
      log_debug("issue already in in-progress state, skipping transition")
      metrics.inc_dispatch_transitions("skipped")
    else:
      result = tracker.transition_issue(issue.id, cfg.tracker.in_progress_state)
      if result failed:
        log_warn("dispatch in-progress transition failed", issue.id, error)
        metrics.inc_dispatch_transitions("error")
      else:
        log_info("dispatch in-progress transition succeeded", issue.id)
        metrics.inc_dispatch_transitions("success")
        // The run continues on every outcome of this read, and the worker's local issue keeps the dispatch read.
        // Some trackers answer the read from a search that trails the write, so
        // the written state stands and the read supplies the labels alone.
        read_started_at = now()
        reads, read_err = tracker.fetch_issue_states_and_labels_by_ids([issue.id])
        written = {state: cfg.tracker.in_progress_state, labels: issue.labels}
        if read_err:
          log_warn("issue read after in-progress transition failed", issue.id, read_err)
        else if reads[issue.id] is present:
          written.labels = reads[issue.id].labels
        send(orchestrator_channel, {issue_read, issue.id, dispatch_id, written, read_started_at})

  workspace = workspace_manager.create_for_issue(issue.identifier)
  if workspace failed:
    fail_worker("workspace error")

  if run_hook("before_run", workspace.path) failed:
    fail_worker("before_run hook error")

  // Credential-verification step (§10.9): a separate session, one fixed
  // request, stopped, before the working session starts, unless the
  // process-lifetime cache holds a fresh proof of the same agent setup.
  // The key digests the setup and never reaches a log, an event, or an error.
  key, keyed = verification_key(agent_kind, settings)
  skipped = false
  if keyed and verification_cache.fresh(key, now()):
    log_info("agent credential verification skipped", proven_at)
    verify_result = zero usage  // no verification event, no request count, a zero offset
    skipped = true
  else:
    notify("verifying the agent credential")
    verify_result, verify_err = agent_adapter.verify_credential(workspace=workspace.path, settings=settings.passthrough)
    fold verify_result into the run's usage mirror
    offset = the mirror's componentwise watermark
    if verify_err failed:
      if keyed and worker_ctx is not done:
        verification_cache.evict(key)  // a failure is never cached
      run_hook_best_effort("after_run", workspace.path, {
        SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_kind_at_ending(worker_ctx, worker_ctx is done), verify_err)
      })
      fail_worker("agent session start error", verify_err)
    log_info("agent credential verified", duration_ms)
    if keyed:
      verification_cache.record(key, now())

  // Every later fail_worker with an error exit evicts the key when keyed and
  // either no working turn of this run has succeeded or the error carries
  // kind credential_unverified. A cancelled run evicts nothing.
  proven = false

  session = agent_adapter.start_session(workspace=workspace.path, settings=settings.passthrough)
  if session failed:
    run_hook_best_effort("after_run", workspace.path, {
      SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_kind_at_ending(worker_ctx, worker_ctx is done), "agent session startup error")
    })
    fail_worker("agent session startup error")

  // The conversation identity of the comment feed's record. It moves only when
  // the runtime reports its session identifier, and stays empty until then for a
  // kind that assigns the identifier on its first turn; rows wait for it.
  accepted_session_id = session.id

  if skipped:
    // A skipped run has no verification request to mark its local usage as
    // measured, so a kind whose derived usage arrival is "none" reports unmeasured.
    run_measured_locally = false

  max_turns = config.agent.max_turns
  turn_number = 1
  pending_reason = ""  // set once a post-turn read admits a recognized value
  pending_statement = empty  // the statement of the read that set pending_reason; empty whenever pending_reason is

  while true:
    if worker_ctx is done:
      // Applies to every cancellation source reaching this point, not only
      // the ceiling's own stop: without it, a persistent-session kind would
      // start a runtime turn on an already-cancelled worker context.
      agent_adapter.stop_session(session)
      run_hook_best_effort("after_run", workspace.path, {
        SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_cancelled)
      })
      exit_cancelled()

    # Boundary: select what the conversation has not been given. A failed
    # read sends the turn without comments and never fails it.
    selection = empty
    if feed != null:
      selection, err = feed.select(conversation(accepted_session_id, session.carried_history))
      if err != null:
        log_warn("issue comment feed read failed", turn_number, err)
        selection = empty

    # The render of this turn takes the feed views of the selection it is given,
    # so place_comment_block can render it with the views empty and filled.
    # Whether park.comments comes from the feed depends on feed != null, never
    # on the selection's content: with the feed off it stays the window.
    render_turn = (sel) ->
      feed_views = comment_feed_views(sel)         // new and earlier, each element with replacing
      if reaction_kind != "":
        # a reaction run gets the operator's branch for its continuation key
        # or the key's built-in prompt, on every turn
        prompt = build_reaction_turn_prompt(workflow_template, issue, attempt, turn_number, max_turns, continuation_context, feed_views)
        if turn_number == 1:
          presented = the IDs of every comment continuation_context carries, per review kind
      else if turn_number == 1:
        park_view = the run's park hand-over, absent on any other run
        if park_view is present and feed != null:
          park_view.comments = sel.earlier followed by sel.new
        # presented holds, per review kind, the comment IDs this render showed
        # the agent; a new run keeps a seeded render only when it contains
        # every line of the unseeded one, in order
        prompt, presented = render_first_turn_prompt(workflow_template, issue, attempt, max_turns, continuation_context, park_view, feed_views)
      else:
        prompt = build_turn_prompt(workflow_template, issue, attempt, turn_number, max_turns, feed_views)
      return prompt
    // The block follows the placed render and precedes the text turn 1 appends
    // afterwards (tool advertisement, runtime status suffix); placed holds the
    // comments that changed the prompt, empty when selection is empty.
    prompt, placed = place_comment_block(render_turn, selection)
    cancelled_at_ending = worker_ctx is done  // read immediately after the call, before any teardown below
    if prompt failed:
      agent_adapter.stop_session(session)
      run_hook_best_effort("after_run", workspace.path, {
        SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_kind_at_ending(worker_ctx, cancelled_at_ending), "prompt error")
      })
      fail_worker(exit_kind_at_ending(worker_ctx, cancelled_at_ending), "prompt error")

    // The turn has started with the prompt. Report what it delivered, empty
    // lists included, whatever the turn's outcome; a turn that never starts
    // reports nothing, so the next boundary selects the comments again.
    last_prompt_at = now()
    if feed != null:
      feed.delivered(accepted_session_id, last_prompt_at, "next_prompt", placed)

    // The derived turn context bounds only this call; worker_ctx itself is
    // never replaced and keeps flowing to every consumer below.
    turn_result, turn_err = agent_adapter.run_turn(
      ctx=with_timeout(worker_ctx, turn_timeout_ms),
      session=session,
      prompt=prompt,
      issue=issue,
      on_message=(msg) -> send(orchestrator_channel, {agent_update, issue.id, msg})
    )
    cancelled_at_ending = worker_ctx is done  // one read serves both exits below
    // An outcome the adapter reports cancelled, after the derived context
    // expired and with worker_ctx still live, is reclassified as a
    // turn_timeout error; any other report stands.
    // A worker_ctx that is already done (stall detection, terminal-state
    // reconciliation, shutdown) keeps its own cancellation disposition
    // instead, whatever the derived context is doing.

    if turn_result failed:
      agent_adapter.stop_session(session)  // on worker_ctx, never the derived turn context
      run_hook_best_effort("after_run", workspace.path, {
        SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_kind_at_ending(worker_ctx, cancelled_at_ending), turn_err)
      })
      fail_worker(exit_kind_at_ending(worker_ctx, cancelled_at_ending), turn_err)

    // A turn proves the setup when it returned no error and ended as
    // completed; a turn that returned no error with another ending does not.
    if turn_err == null AND turn_result.exit_reason == turn_completed:
      proven = true
      if keyed:
        verification_cache.record(key, now())

    status = read_sortie_status(workspace.path)  // token, plus the statement when the token is recognized
    if status.token in ["blocked", "needs-human-review", "no-change-needed"]:
      pending_reason = status.token
      pending_statement = status.statement
      break  // leaves the loop; the phase and teardown below run regardless of which value this is

    // run_ctx, not worker_ctx: an in-flight ceiling stop does not interrupt
    // this refresh. Stall detection, a tracker state change, and shutdown
    // still cancel run_ctx itself, which does interrupt it.
    refreshed_issue = tracker.fetch_issue_states_by_ids(ctx=run_ctx, [issue.id])
    cancelled_at_ending = worker_ctx is done
    if refreshed_issue failed:
      agent_adapter.stop_session(session)
      run_hook_best_effort("after_run", workspace.path, {
        SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_kind_at_ending(worker_ctx, cancelled_at_ending), "issue state refresh error")
      })
      fail_worker(exit_kind_at_ending(worker_ctx, cancelled_at_ending), "issue state refresh error")

    if refreshed_issue[0] is present and refreshed_issue[0].state is not empty:
      issue = refreshed_issue[0]
      observed_issue_state = issue.state               # carried into the exit report
    // an empty state keeps the last state read: reconciliation alone stops a run whose issue lost its state label

    if issue.state is not active:
      break

    if turn_number >= max_turns:
      break

    turn_number = turn_number + 1

  // Self-review phase (between turn loop exit and session teardown). The gate
  // that already admits an exhausted turn budget also admits pending_reason
  // when it is empty or names the completion signal or the no-change
  // declaration; a pending "blocked" reason skips the phase. A "blocked"
  // signal the phase itself reports becomes the run's soft-stop reason
  // whichever admission the gate granted. A stop request that cuts the
  // phase short or keeps it from starting once it was otherwise admitted
  // ends the run as a ceiling stop rather than falling through to the
  // normal exit below; any other cancellation of the phase keeps the
  // normal exit.
  review_metadata = null
  phase_err = null
  phase_cut = false
  review_cfg = current_config()  // re-read for dynamic reload; NOT the source of turn_timeout_ms or of the comment feed's configuration
  signal_admits = pending_reason == "" OR pending_reason == "needs-human-review" OR pending_reason == "no-change-needed"
  admitted = review_cfg.self_review.enabled AND issue.state is active AND deps.Posture.DrivesIssueState() AND signal_admits
  if admitted AND worker_ctx is not done:
    if pending_reason != "":
      log_info("agent signaled a status admitting self-review, entering the phase", issue.id, pending_reason)
      remove_sortie_status(workspace.path)  // consume on entry, before the phase's first read
    review_metadata, phase_signal, phase_statement, cancelled_at_ending, phase_err = run_self_review_loop(
      session, workspace, issue, review_cfg.self_review, agent_adapter, orchestrator_channel,
      turn_timeout_ms=turn_timeout_ms,  // the attempt-start snapshot, bounding both phase turns
      prepare_prompt=feed_prepare(feed)  // null with the feed off; otherwise selects and places the block on each review and fix prompt, then reports the placed comments as the turn starts
    )
    if phase_signal == "blocked":
      pending_reason = "blocked"
      pending_statement = phase_statement  // replaces the pending one; the other in-phase values discard theirs
    // The phase's own verification commands and review turn are what can
    // falsify a no-change declaration. It stands only where the phase
    // recorded exactly one iteration ending on a "pass" verdict with no
    // failing verification result; any other outcome retracts it.
    if pending_reason == "no-change-needed" AND review_metadata != null:
      if any result in review_metadata.iterations[*].verification_results has exit_code != 0 OR timed_out:
        log_info("no-change declaration retracted", cause="verification", command, exit_code, timed_out)
        pending_reason = ""
        pending_statement = empty
      else if review_metadata.total_iterations != 1 OR review_metadata.final_verdict != "pass":
        log_info("no-change declaration retracted", cause="phase_unconfirmed", iterations=review_metadata.total_iterations, final_verdict=review_metadata.final_verdict)
        pending_reason = ""
        pending_statement = empty
    phase_cut = phase_err == null AND cancelled_at_ending
  else if admitted:
    phase_cut = true  // worker_ctx was already done at the gate
  else if pending_reason != "":
    log_info("agent signaled status, exiting worker", issue.id, pending_reason)

  self_review_status = "disabled"
  if review_metadata != null:
    if review_metadata.final_verdict == "pass":
      self_review_status = "passed"
    else if review_metadata.cap_reached:
      self_review_status = "cap_reached"
    else:
      self_review_status = "error"

  // A phase turn's deadline expiry is the only self-review failure that
  // ends the attempt: a diff-generation failure, a verification-command
  // failure, a verdict parse failure, and a "blocked" status all keep the
  // degrade-not-fail disposition above and fall through to the normal exit
  // below. The derivation of self_review_status above runs unconditionally,
  // on both the failure exit and the normal exit, so either teardown call
  // carries the phase's real status rather than the "disabled" value a
  // phase that never ran would leave behind.
  if phase_err != null:
    agent_adapter.stop_session(session)  // on worker_ctx, never the derived turn context
    run_hook_best_effort("after_run", workspace.path, {
      SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_kind_at_ending(worker_ctx, cancelled_at_ending), phase_err),
      SORTIE_SELF_REVIEW_STATUS: self_review_status,
      SORTIE_SELF_REVIEW_SUMMARY_PATH: workspace.path + "/.sortie/review_summary.md"
    })
    fail_worker(exit_kind_at_ending(worker_ctx, cancelled_at_ending), phase_err, review_metadata=review_metadata)

  if phase_cut AND cancellation_cause(worker_ctx) == ceiling_stop:
    agent_adapter.stop_session(session)
    run_hook_best_effort("after_run", workspace.path, {
      SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_cancelled),
      SORTIE_SELF_REVIEW_STATUS: self_review_status,
      SORTIE_SELF_REVIEW_SUMMARY_PATH: workspace.path + "/.sortie/review_summary.md"
    })
    exit_cancelled(review_metadata=review_metadata)

  agent_adapter.stop_session(session)
  run_hook_best_effort("after_run", workspace.path, {
    SORTIE_RUN_OUTCOME: run_outcome(worker_ctx, exit_normal, declared=pending_reason),
    SORTIE_SELF_REVIEW_STATUS: self_review_status,
    SORTIE_SELF_REVIEW_SUMMARY_PATH: workspace.path + "/.sortie/review_summary.md"
  })

  exit_normal(soft_stop=pending_reason != "", soft_stop_reason=pending_reason, soft_stop_statement=pending_statement, handed_off_comments=presented)
```

`place_comment_block` decides whether the template placed the pending comments by comparing a render with the feed views empty and one with them filled (Section 12.1). A render reports `builtin` when it substituted a built-in prompt for the template's output. The self-review review and fix turns call it with a render that ignores its argument, so the two renders match and the block is appended:

```text
function place_comment_block(render, selection):
  if selection.new is empty and selection.earlier is empty:
    return render(selection), []                      // one render, nothing placed
  emptied, _, emptied_err = render(empty_selection)
  filled, filled_builtin, err = render(selection)     // rendered last, so presented matches the prompt sent
  if err != null:
    return failed, []
  placed = selection.earlier followed by selection.new
  if not filled_builtin and filled is not blank and (emptied_err != null or filled != emptied):
    return filled, placed                             // the template placed the comments
  return filled + "\n\n" + comment_block(selection), placed
```

### 16.6 Worker Exit and Retry Handling

A worker reports the comments each turn delivered through a message on the orchestrator's event channel. The event loop applies every report a worker queued before its exit result ahead of that result, in the normal loop and in the shutdown drain, so a run's last turn is recorded before its exit disposition runs:

```text
function apply_comments_given(report, state):
  entry = state.running[report.issue_id]
  if entry is absent or entry.dispatch_id != report.dispatch_id:
    log_debug("comments report for a run that is not running, dropped")
    return
  // A pending cleanup does not prevent the write: the agent received the prompt.
  err = sqlite.record_given_comments(report.issue_id, report.rows)
  if err != null:
    log_error("failed to record given comments", conversation, count, err)
```

```text
on_worker_exit(issue_id, reason, worker_result, state):
  // Every comments_given report this worker queued has been applied above.
  running_entry = state.running.remove(issue_id)
  if running_entry.cancel_func is not null:
    running_entry.cancel_func()  // also cancels the worker context nested under it
  state = add_runtime_seconds_to_totals(state, running_entry)

  status = status_for_exit(reason)
  run_error = worker_result.error

  // A stop request the run's own cancellation confirms gets its own
  // status, distinct from a stall, terminal-state, or shutdown cancel.
  if reason == cancelled AND worker_result.stopped_by_ceiling AND running_entry.ceiling_stop_request is not null:
    status = "budget_stopped"
    if running_entry.ceiling_stop_request.reason == token_budget:
      // uncached_tokens: the entry's total tokens less its cache-read tokens, floored at zero
      run_error = token_ceiling_stop_error(running_entry.issue_tokens_completed + uncached_tokens(running_entry), running_entry.ceiling_stop_request.budget_tokens)
    else:  // money_budget
      run_error = money_ceiling_stop_error(issue_cost(running_entry), running_entry.ceiling_stop_request.budget_usd)
    report_ceiling_stop(log, metrics, running_entry.ceiling_stop_request)
  else if reason == cancelled AND cancel_cause(worker_result) is not null:
    // The reason the orchestrator cancelled the run: stall detection, a terminal
    // or inactive tracker state, or shutdown. It replaces any error the worker
    // reported while the cancellation landed.
    run_error = cancel_cause(worker_result)

  # A provider usage-limit refusal. The status is usage_limited only for an
  # accepted reset on a run known to have done no work: no turn with
  # unaccounted spend, no output token, and either a measured token figure or a
  # runtime known to show every model request it makes in a turn. A missing
  # figure alone is never read as zero. Every other refusal records the status
  # above and counts toward agent.max_sessions.
  refused = reason == error and run_error is a usage_limit error
  reset, limit, waits = usage_limit_reset(run_error, now()) if refused else (none, none, false)   // accepts an instant after now, capped at 7 days; the only validation of an agent-reported instant
  no_work = waits and worker_result.unaccounted_turns == 0 and running_entry.agent_output_tokens == 0
      and (running_entry.token_figure_measured or limit.shows_requests)
  if no_work:
    status = "usage_limited"

  handoff_path = false
  evidence_withheld = false
  evidence_work_observed = false
  absence_parked = false
  stage_hop_made = false
  # Judged once, for every exit kind. The withheld-handoff read, the handoff
  # verification read, and a written terminal target also set it.
  terminal = is_terminal_state(resolve_terminal_observation(running_entry, worker_result),
      cfg.tracker.terminal_states)

  # A normal exit resolves the conditions of its handoff disposition
  # here, ahead of the persist, because a withheld handoff is what
  # decides the status this run records. The persist still precedes any
  # retry the dispositions schedule, and those dispositions are still
  # taken in order below; this pass only reads what they will test.
  if reason == normal:
    # The resolved observation feeds the terminal test and the state a park
    # records. The active test reads the state the entry holds, because the most
    # common non-active state at a normal exit is the handoff state
    # itself, applied by the agent through its own tracker calls.
    observation = resolve_terminal_observation(running_entry, worker_result)
    is_active = is_active_state(running_entry.issue.state, cfg.tracker.active_states)
    drives_state = dispatch_drives_issue_state(running_entry)
    blocked_soft_stop = is_blocked_soft_stop(running_entry, worker_result)
    handoff_path = cfg.tracker.handoff_state is not empty and is_active
        and not blocked_soft_stop and drives_state

    # The evidence verdict is a fifth condition on the handoff path, read
    # only where those four already select it and no terminal observation
    # suppresses the exit. It can withhold a handoff write and can never
    # cause one (Section 11.5). Under `off` no verdict is computed at all
    # and the four-condition decision stands.
    policy = worker_result.handoff_evidence_policy  # frozen at dispatch
    if handoff_path and not terminal and policy != "off":
      # evaluate_handoff_evidence tests a stood no-change declaration first,
      # ahead of any workspace inspection: a declared run always yields
      # "work observed" here, under every policy value this branch reaches,
      # and runs no Git subprocess to get there.
      evidence = evaluate_handoff_evidence(worker_result)
      absence = evidence.verdict == "absence of work observed"
      undeterminable = evidence.verdict == "evidence not determinable"
      evidence_withheld = absence or (undeterminable and policy == "strict")

      # Before recording an absence failure, re-read the issue's state
      # once, gated the same way the permit path's own pre-write read is
      # gated below. A terminal result routes this exit to disposition 2
      # instead of the withheld path: no failure record, no failure
      # comment, no retry, no absence count.
      if evidence_withheld and cfg.tracker.terminal_states and tracker_adapter:
        verified, verify_err = tracker_adapter.fetch_issue_states_by_ids([issue_id])
        if verify_err:
          log_warn("withheld handoff verification read failed, recording withheld handoff",
                    verify_err, observation_source)
        elif issue_id in verified and is_terminal_state(verified[issue_id], cfg.tracker.terminal_states):
          log_info("withheld handoff suppressed for terminal issue",
                    verified[issue_id], "verified", cfg.tracker.handoff_state,
                    policy, evidence.verdict, evidence.reason, worker_result.turns_completed)
          observation = verified[issue_id]
          observation_source = "verified"
          terminal = true
          evidence_withheld = false

      if evidence_withheld:
        # A withheld handoff is an unsuccessful run even though the agent
        # process exited normally, so the persisted status is failed with
        # the verdict named as its cause (Section 19.2).
        metrics.inc_handoff_transitions("withheld")
        status = "failed"
        run_error = handoff_evidence_failure(policy, evidence.verdict)
      elif evidence.verdict == "work observed":
        evidence_work_observed = true

  # A session that failed to start, without a startup_failed event from its
  # adapter, gets one from Sortie whose message is the start error. A start
  # that ended in cancellation gets none.
  if worker_result.startup_error is not null and reason == error
      and not running_entry.events.has_startup_failed:
    retain_event(running_entry, startup_failed(worker_result.startup_error))

  # A normal exit on the handoff path reads the issue before the row is written,
  # in place of the read before the handoff write (Section 7.3).
  hold = null
  if handoff_path and not evidence_withheld and not terminal:
    hold = plan_handoff_hold(state, running_entry, worker_result)

  # The retained events are stored with the run's row in one transaction, and so
  # is the handoff hold of a run on a rule without next.
  # When only the events fail to store, the row stays and the events are held
  # in memory for a bounded retry off the event loop (Section 13.9).
  events_result = sqlite.persist_run_attempt_with_events(running_entry, status, run_error, running_entry.events,
      hold=(hold if the rule of the run has no next else null))
  if events_result is events_failed:
    log_warn("failed to persist run events")
    hold_events_for_retry(running_entry.dispatch_id, running_entry.events)
  release_event_buffer(state, running_entry.dispatch_id)   // after the write, whatever it returned

  # A run of kind K on model M that exits normally proves the window open: it
  # clears the kind-wide hold of K and the hold of K on M, each only when the
  # run started after the hold began. A failed store write is logged and the
  # clear stands in memory.
  if reason == normal:
    clear_usage_limit_holds(state, running_entry)

  # The absence sequence is reconstructed from run_history rather than
  # from a verdict column (Section 19.2), so both steps below follow the
  # row written above: the reset marks that row as the end of the previous
  # sequence, and the count reads only what follows the last reset. Work
  # observed clears the sequence at once, ahead of the tracker write the
  # handoff disposition may still attempt, so a failed write cannot
  # restore the old count.
  if evidence_work_observed:
    sqlite.reset_handoff_absence_sequence(issue_id)
  elif evidence_withheld:
    absences = sqlite.consecutive_handoff_absences(issue_id)
    ceiling = cfg.agent.max_consecutive_absences
    log_warn("handoff withheld by evidence policy", evidence.verdict, absences)
    if absences >= ceiling:
      # The sequence stops at the ceiling: parking cancels the retry,
      # releases the claim, and holds the issue out of dispatch until a
      # later tick observes a release (Section 14.2).
      # The park records the session, template, last-prompt moment, and stop
      # statement of this run; the session and template only when the run had
      # no reaction kind and ended normally, so the first run after a release
      # resumes a trustworthy session (Section 14.2).
      park_issue(state, issue_id, reason="handoff_absence")
      remove_handoff_hold(state, issue_id)
      absence_parked = true

  if reason == normal:
    state.completed.add(issue_id)  # bookkeeping only
    # The comments the first prompt presented join the handed-off set, in
    # the cache and as rows, ahead of the reaction seeding below
    for kind, ids in worker_result.handed_off_comments:
      if kind == running_entry.reaction_kind and (blocked_soft_stop or evidence_withheld):
        continue                                   # they stay new for a later fix
      record_handed_off_comments(state, issue_id, kind, ids)
    was_claimed = issue_id in state.claimed
    claim_protected_for_incumbent = false

    # Exactly one of six dispositions applies, evaluated in this order;
    # the first match wins and overrides every later one.

    # Disposition 1: the agent reported itself blocked through a soft
    # stop. Blocked work has nowhere to continue to. Where the dispatch
    # drives issue state, park the issue instead of merely releasing the
    # claim, so it stays out of dispatch until a later tick observes a
    # release (Section 14.2). Parking ends the issue's hop count.
    if blocked_soft_stop:
      if drives_state:
        remove_handoff_hold(state, issue_id)
        park_issue(state, issue_id, reason="agent_blocked")
      else:
        cancel_retry(state, issue_id)
        state.claimed.remove(issue_id)
      restore_reaction(state, running_entry, worker_result, stopped_blocked=true, terminal)
      delete_live_pass(issue_id, "running")           // a failure is logged
      notify_observers()
      return state

    # Disposition 2: the freshest tracker observation (reconciliation's
    # observation, else the worker's own per-turn observation, else the state
    # the entry holds) reports a terminal state. Overwriting a
    # terminal decision with the handoff state would undo it, so no
    # handoff, retry, or reaction follows.
    if terminal:
      cancel_retry(state, issue_id)
      state.claimed.remove(issue_id)
      remove_handoff_hold(state, issue_id)
      reset_stage_hop(state, issue_id, "terminal")
      log_info("handoff suppressed for terminal issue", observation)
      restore_reaction(state, running_entry, worker_result, stopped_blocked=false, terminal)
      delete_live_pass(issue_id, "running")           // a failure is logged
      notify_observers()
      return state

    # Disposition 3: a handoff state is configured, the issue is still
    # active, and the dispatch drives issue state. The evidence verdict
    # resolved above decides which arm runs: a verdict that permits the
    # write performs the handoff transition (Section 11.5), and one that
    # withholds it makes no tracker write at all.
    if handoff_path and evidence_withheld:
      # A withheld verdict makes no tracker transition and leaves the
      # issue in its active state. The exit is a failure even though the
      # agent process exited normally, so it takes the ordinary
      # exponential-backoff failure lane under the same retry-slot
      # arbitration, not the short continuation lane. Parking at the
      # ceiling above already cancelled the sequence and released the
      # claim, so nothing further is scheduled for it here.
      if not absence_parked and retry_slot_incumbent(state, issue_id) is nil:
        state = schedule_retry(state, issue_id, next_attempt_from(running_entry), {
          identifier: running_entry.identifier,
          error: format("worker exited: %run_error")
        })

    elif handoff_path:
      # The target is resolved once, ahead of the write and every log record
      # this arm emits: a stood declaration selects cfg.tracker.no_change_state
      # where that field is configured, and cfg.tracker.handoff_state otherwise.
      declared = worker_result.soft_stop and worker_result.soft_stop_reason == "no-change-needed"
      target = cfg.tracker.no_change_state if (declared and cfg.tracker.no_change_state) else cfg.tracker.handoff_state

      # The terminal test and verification read of Section 11.5 run once and
      # serve both the hop and the handoff write. A terminal result keeps the
      # existing suppression and ends the issue's hop count.
      verification = hold.verification if hold is not null else verify_exit_state(issue_id, observation)
      if verification.terminal:
        terminal = true
        reset_stage_hop(state, issue_id, "terminal")
      else:
        hop = advance_stage(state, running_entry, worker_result, declared)
        if hop.result != "":
          // run_id is the id of the row this exit appended; it is 0 when the append failed
          report_stage_hop(state, running_entry, run_id, hop)
        stage_hop_made = hop.made

      if stage_hop_made:
        remove_handoff_hold(state, issue_id)             # a made hop writes no handoff, held issue or not
        # The hop released the retry, the reactions, and the claim, and
        # wrote no tracker state. The issue stays active on its new stage
        # label, so the next poll tick dispatches the next rule.
        pass
      else if hold is not null:
        # No transition, handed_off outcome, or handoff metric. A queued fix or label
        # command keeps the slot and claim, else any retry is canceled, as is the stall retry
        # of this run whatever its kind; the stage hop count stays.
        if the rule of the run has next:
          save_handoff_hold(hold)                        # the hop was not made
        end any standing ci escalation of the issue
        if hold is new:
          publish handoff.held
        if retry_slot_incumbent(state, issue_id) is a fix or a label command, not a stall retry:
          claim_protected_for_incumbent = true
        else:
          cancel_retry(state, issue_id)
          state.claimed.remove(issue_id)
      else:
        result = perform_handoff_transition(issue_id, target, verification)
        if result.ok:
          terminal = is_terminal_state(target, cfg.tracker.terminal_states)
          reset_stage_hop(state, issue_id, "handoff")
          if retry_slot_incumbent(state, issue_id) is nil:
            state.claimed.remove(issue_id)
          else:
            claim_protected_for_incumbent = true  # incumbent kept, claim stays
        elif is_soft_stop(running_entry, worker_result):
          state.claimed.remove(issue_id)
        elif retry_slot_incumbent(state, issue_id) is nil:
          state = schedule_retry(state, issue_id, 1, {
            identifier: running_entry.identifier,
            delay_type: continuation,
            keeps_slot: true,
            session_id: worker_result.session_id or running_entry.session_id
          })
        else:
          claim_protected_for_incumbent = true  # deferred to incumbent, claim stays

    # Disposition 4: any other soft stop. An unrecognized soft-stop
    # reason is logged before taking this path.
    elif is_soft_stop(running_entry, worker_result):
      if is_unrecognized_soft_stop(running_entry, worker_result):
        log_warn("unrecognized soft-stop reason", issue_id, running_entry.soft_stop_reason)
      cancel_retry(state, issue_id)
      state.claimed.remove(issue_id)

    # Disposition 5: the issue is still active and the dispatch drives
    # issue state. Schedule the continuation retry (attempt 1) so the
    # next tick can re-check whether the issue needs another session.
    elif is_active and drives_state:
      if retry_slot_incumbent(state, issue_id) is nil:
        state = schedule_retry(state, issue_id, 1, {
          identifier: running_entry.identifier,
          delay_type: continuation,
          keeps_slot: true,
          session_id: worker_result.session_id or running_entry.session_id
        })
      # else: the retry slot (Section 7.5) is occupied, so this exit
      # defers to the incumbent instead of scheduling a continuation.

    # Disposition 6: otherwise the issue is no longer active. The slot is
    # consulted before the cancellation, so an incumbent is never
    # destroyed by the very step that is meant to leave it alone.
    else:
      # An active label-command dispatch also lands here and keeps its
      # issue's hop count.
      if not is_active:
        reset_stage_hop(state, issue_id, "not_active")
      if retry_slot_incumbent(state, issue_id) is nil:
        cancel_retry(state, issue_id)
        state.claimed.remove(issue_id)
      else:
        # An incumbent occupies the retry slot, so the claim stays to
        # protect it: the retry of a stalled run, or, with no handoff state
        # configured, a fix queued during the run (Section 7.5), since the
        # issue may have left the active states while it was queued.
        claim_protected_for_incumbent = true

    # A reaction entry is enqueued only when the issue was claimed at the
    # moment of exit, the exit either took the handoff disposition or
    # left the issue still claimed, and the exit was not suppressed by a
    # terminal observation (already returned above, at disposition 2). A
    # claim retained solely to protect a foreign retry-slot incumbent
    # counts as released for this predicate, so protecting an incumbent
    # never widens which reaction kinds this exit seeds. A label-command
    # dispatch never satisfies this predicate: it always takes
    # disposition 6, and its retained claim counts as released here
    # exactly as an ordinary released claim would. An exit that made a stage
    # hop seeds no reaction of any kind: the hop released the previous
    # stage's reactions and the next stage owns the issue.
    #
    # A reaction continuation other than a label review, a label-fix run
    # included, runs while the issue sits in the handoff state and releases its
    # claim, and its push may give the pull request a new head. When it was
    # claimed, did not stop blocked, and is neither terminal nor hopped, it
    # also seeds the head watches: ci, review, bot-review, merge-conflict, and
    # merge. The predicate above alone seeds the label-command and
    # merge-completion kinds.
    still_claimed = (issue_id in state.claimed) and not claim_protected_for_incumbent
    enqueue_allowed = was_claimed and not stage_hop_made and not terminal and (handoff_path or still_claimed)
    reaction_exit = was_claimed and not stage_hop_made and not terminal and not blocked_soft_stop
        and running_entry.reaction_kind is a known kind other than "label-review"
    if enqueue_allowed or reaction_exit:
      scm = read_scm_metadata(workspace_path) if workspace_path is not empty else nil
      # For the run's own fix kind, a pull request the workspace does not
      # name is taken from the run's continuation target.

      # CI is rewritten on every exit so it always carries the ref the
      # latest run pushed.
      if ci_provider is not nil and scm is not nil and scm.branch is not empty:
        rkey = reaction_key(issue_id, "ci")
        cancel_triage(state.pending_reactions[rkey])   # the replaced entry's run, if any
        state.pending_reactions[rkey] = {
          issue_id, identifier, display_id, attempt,
          kind: "ci", branch: scm.branch, sha: scm.sha
        }

      # Review is created only when not already present, preserving
      # in-progress debounce state.
      if scm_adapter is not nil and scm is not nil and scm.pr_number > 0
          and scm.owner is not empty and scm.repo is not empty:
        rkey = reaction_key(issue_id, "review")
        if rkey not in state.pending_reactions:
          state.pending_reactions[rkey] = {
            issue_id, identifier, display_id, attempt,
            kind: "review",
            pr_number: scm.pr_number, owner: scm.owner, repo: scm.repo,
            branch: scm.branch, sha: scm.sha
          }

      # Every other configured reaction kind (bot-review, merge,
      # merge-conflict, label-review, label-fix, merge-completion) records
      # its own pending entry, created only when one is not already
      # present, when the workspace SCM metadata satisfies that kind's
      # field requirements.
      for kind in configured_reaction_kinds(cfg) - {"ci", "review"}:
        if hold is not null and kind == "merge-completion":
          continue                                       # it works only in the handoff state
        if not enqueue_allowed and kind not in ("bot-review", "merge-conflict", "merge"):
          continue
        rkey = reaction_key(issue_id, kind)
        if rkey not in state.pending_reactions and scm is not nil
            and satisfies_field_requirements(scm, kind):
          state.pending_reactions[rkey] = {
            issue_id, identifier, display_id, attempt, kind
          }
  else:
    # session.failed is published as for any failed exit, except that a
    # refused exit of a run dispatched with usage_limit_notified publishes
    # none. The first refusal of an episode publishes; a retry inside the
    # episode publishes no session.started either.
    if waits:
      key = (running_entry.agent_kind, limit.model_only, running_entry.configured_model if limit.model_only else "")
      hold = record_usage_limit_hold(state, key, reset, now())   // saved when it changed
      if once != null:
        state.claimed.remove(issue_id)                 // the next run meets the persisted hold
        log_warn("worker run refused by usage limit, releasing claim", reset)
      elif retry_slot_incumbent(state, issue_id) is nil:
        attempt = next_attempt_from(running_entry)
        state = schedule_retry(state, issue_id, attempt, {
          identifier: running_entry.identifier,
          error: format("worker exited: %reason"),
          session_id: worker_result.unstarted_resume_id,
          due_at: max(hold.resets_at, now() + backoff_delay(attempt)),
          trigger: "usage_limit",
          usage_limit_notified: true
        })
      # else: an incumbent retry takes usage_limit_notified: true
    elif reason == error and not is_retryable(run_error):
      # No retry. A token limit parks the issue of a run that drives issue
      # state, and a refusal, an input request, or an unknown outcome parks the
      # issue of a run with no reaction kind, unless the issue is observed in a
      # terminal state. The park cancels any pending retry and releases the
      # claim (Section 14.2). Under --once a launch failure is not retryable.
      observation = resolve_terminal_observation(running_entry, worker_result)
      # turn_token_limit, agent_refused, input_required, outcome_unknown, or nil
      park_reason = park_reason_for(run_error)
      if park_reason is not nil and dispatch_drives_issue_state(running_entry)
          and (running_entry.reaction_kind is nil or park_reason == "turn_token_limit")
          and not is_terminal_state(observation, cfg.tracker.terminal_states):
        park_issue(state, issue_id, reason=park_reason)   # a queued fix it cancels returns on the next tick
      else:
        state.claimed.remove(issue_id)
    elif retry_slot_incumbent(state, issue_id) is nil:
      state = schedule_retry(state, issue_id, next_attempt_from(running_entry), {
        identifier: running_entry.identifier,
        error: format("worker exited: %reason"),
        session_id: worker_result.unstarted_resume_id,
        usage_limit_notified: refused                  // a refusal with no usable reset keeps the ordinary backoff
      })
    # else: the retry slot (Section 7.5) is occupied, so this exit defers
    # to the incumbent instead of scheduling a backoff retry.

  # After the exit has parked the issue and filled the retry slot.
  if not stage_hop_made:
    restore_reaction(state, running_entry, worker_result, stopped_blocked=false, terminal)

  # A person's move is applied after the watch is back.
  if the exit's read showed a held issue moved:
    apply_person_move(state, state.handoff_holds[issue_id], read_state)

  // After the run's row, its hop result, and any retry row the exit saved,
  // on every exit kind, so a finished pass never reads as still in its stage.
  delete_live_pass(issue_id, "running")                 // a failure is logged
  notify_observers()
  return state
```

A fix kind's watch is away only while its own fix is queued or running (Section 7.3). `restore_reaction` is what gives it back at the end of a run, on every exit kind unless the run made a stage hop. A label-fix run has no fix kind of its own, so this function only dates the fixes that ended earlier, and the seeding of a normal exit above restarts its head watches.

```text
function restore_reaction(state, entry, result, stopped_blocked, terminal):
  if terminal:
    delete the issue's entries of state.reaction_attempts, state.reaction_reported_comments,
        state.queued_watches, and state.fix_ends
    return
  own = entry.reaction_kind if it is a fix kind, else empty
  for every entry of the issue in state.fix_ends:
    entry.at = now                                       // any run may push
  if own is empty:
    return
  fingerprint, marked, err = stored fingerprint of (issue_id, own) and its dispatched mark
  if err:
    state.fix_ends[reaction_key(issue_id, own)] = {at: now, subject: unknown}
  else if marked:                                        // an unmarked one was stored during the run
    state.fix_ends[reaction_key(issue_id, own)] = {at: now, subject: fingerprint}
  rkey = reaction_key(issue_id, own)
  if rkey not in state.pending_reactions:
    seed it as a normal exit does, taking the pull request from the workspace file,
        else from entry.continuation_target; record the watch activity
  if the retry slot holds a retry of own:
    move state.pending_reactions[rkey] to state.queued_watches[rkey]
    return
  if stopped_blocked:
    give back one of state.reaction_attempts[rkey], not below zero
  if issue_id in state.parked and marked:
    lift the stored dispatched mark of (issue_id, own) and keep the fingerprint
```

`plan_handoff_hold` decides whether a handoff is held, and on which read:

```text
function plan_handoff_hold(state, entry, result):
  held = state.handoff_holds[entry.issue_id]
  declared = result.soft_stop and result.soft_stop_reason == "no-change-needed"
  target = no_change_state if (declared and no_change_state is set) else handoff_state
  if not (hold_handoff and ci_provider and scm_adapter exist and not once mode)
      or (held is null and (target != handoff_state or .sortie/scm.json names no pull request with number, owner, repository, and branch)):
    remove_handoff_hold(state, entry.issue_id)
    return null                                          # the exit takes the ordinary path; with hold_handoff on, one Info record says why

  read, err = tracker.fetch_issue_by_id(entry.issue_id)
  if err is not_found:
    remove_handoff_hold(state, entry.issue_id)
    return no write, release the claim, start no reaction
  if not err and read.state in terminal_states:
    remove_handoff_hold(state, entry.issue_id)
    return the ordinary suppression for a terminal issue
  if not err and read.state == handoff_state:
    if held is null:
      record the outcome with reason "moved" and start the reactions as after a handoff
    else:
      apply it as a person's move, after the watch is back
    return no write
  if err or (read.state in active_states and (held is null or held.held_state is empty or read.state == held.held_state)):
    return the hold, new or updated from the run          # fields in Section 19.2
  if held is not null:
    apply it as a person's move, after the watch is back
  return no write, release the claim, start no reaction
```

An exit off the handoff path reads a held issue again when its run recorded the issue outside the active states, and records the outcome `moved` for an issue not yet held only when its run was dispatched in another state than the handoff state, recorded the issue in the handoff state, and left a pull request.

A made hop replaces the handoff write. The hop runs on the event loop, synchronously, like the write it replaces:

```text
function advance_stage(state, entry, result, declared) -> decision:
  source = cfg.dispatch.rule_named(entry.rule_name)
  if source is absent or source.next is empty:
    return no_decision                                 // no next, or a reload removed it
  target = cfg.dispatch.rule_named(source.next)
  if target is absent or target.stage is empty:
    return no_decision                                 // no hop due: no warning, no result, no event

  count = state.stage_hops[issue_id].count, or 0
  ceiling = cfg.dispatch.max_consecutive_hops
  if count + 1 > ceiling:
    log_warn("stage hop not made", reason="ceiling")
    return decision("ceiling", source, target, entry.stage_lineage.chain_id, hop_count=count)   // the handoff write follows

  err = tracker.add_label(issue_id, target.stage)
  if err:
    missing = stage_labels_the_dispatch_read_showed_and_a_fresh_read_lacks(entry)
    log_warn("stage hop not made", reason="add_failed", missing)
    return decision("failed", source, target, entry.stage_lineage.chain_id, hop_count=count)    // the handoff write follows

  state.stage_hops[issue_id] = {
    count: count + 1, source_rule: source.name, target_rule: target.name,
    target_label: target.stage,
    previous_outcome: "no_change" if declared else "succeeded",
    source_dispatch_id: entry.dispatch_id, target_observed: false, run_dispatched: false,
    chain_id: entry.stage_lineage.chain_id,
    dispatched_at: entry.stage_lineage.dispatched_at,
    display_identifier: entry.issue.display_id,
    issue_title: entry.issue.title, issue_url: entry.issue.url,
    issue_type: entry.issue.issue_type, issue_state: entry.issue.state,
    issue_labels: labels_after_hop(entry.dispatch_labels, cfg.dispatch.rules, target.stage)
  }
  persist_stage_hop(state.stage_hops[issue_id])        // a failure is logged; the runtime record stands

  // Cancel the previous stage's follow-ups: the handoff hold, the queued retry and its row,
  // the pending reactions and queued watches, their attempt counters, ended
  // fixes, and comment caches, and the claim. The next dispatch is the poll tick's.
  release_issue_runtime_state(state, issue_id)

  left = []
  for label in configured_stage_labels(cfg.dispatch):  // list order, deduplicated case-insensitively
    if label equals target.stage or entry.dispatch_labels does not contain label:
      continue                                         // only labels the dispatch read showed
    err = tracker.remove_label(issue_id, label)
    if err: left.append(label)
  if left is empty:
    log_info("stage hop made")
    return decision("advanced", source, target, entry.stage_lineage.chain_id, hop_count=count + 1)
  log_warn("stage hop made, stage labels left on the issue", left)
  return decision("partial", source, target, entry.stage_lineage.chain_id, hop_count=count + 1)

function report_stage_hop(state, entry, run_id, hop):
  if run_id > 0 and record_run_stage_result(run_id, hop.target_rule, hop.result) fails:
    log_error("failed to persist stage hop result")    // the row keeps empty decision fields; the hop stands
  type = "stage.advanced" if hop.made else "stage.not_advanced"
  event = stage_event(type, entry, hop)                // reason is hop.result on stage.not_advanced only
  deliver_detached(route(event))                       // on a failed tracker_comment send: log_warn("stage event comment failed")
```

`labels_after_hop` returns the labels the removal loop below leaves on the issue: the dispatch read's labels in order, without each stage label of the configured rules other than `target.stage`, followed by `target.stage` lowercased when no kept label matches it. The hop reads `entry.dispatch_labels` and never `entry.issue.labels`, so a stage label added during the run is neither removed nor recorded. The record is written before the removals run, so a removal that fails leaves a stage label on the issue that the record lacks until a run is dispatched.

`advance_stage` returns a decision whose result is `advanced`, `partial`, `failed`, `ceiling`, or empty when no hop was due, and `made` holds for `advanced` and `partial`. The exit calls `report_stage_hop` for every non-empty result: for a hop not made it records the result and routes the event before the handoff write, and for a made hop after the label removals.

The hop leaves the issue in its active tracker state with the target's stage label added and the source's label removed, does not increment `sortie_handoff_transitions_total`, and writes no state; the next dispatch performs the in-progress transition like any dispatch. A run that never reaches the handoff arm (a blocked soft stop, a terminal exit, a withheld verdict, an abnormal exit, a label-command dispatch, or an unset handoff state) never reaches `advance_stage`.

```text
on_retry_timer(issue_id, state, release_held=false):
  // reports true as a second result only where it released a retry the spend ceiling or a usage-limit hold held; every other return reports false
  // every schedule_retry here records the trigger "timer"
  // a fire an operator request brought forward puts the retry back at retry_entry.attempt and the due time the request replaced (§8.4), in place of the attempt number and delay each put-back below sets
  retry_entry = state.retry_attempts.pop(issue_id)
  if missing:
    return state

  # After the parked and handoff-absence gates, before the budget gates (§8.4).
  # Touches no persisted entry and no claim, increments no retry counter, and
  # keeps the attempt number, error, and continuation fields.
  spend_hold = evaluate_spend_ceiling(state, now())
  if spend_hold != none:
    if release_held:                             // --once: the run does not wait for the window to reset
      state.claimed.remove(issue_id)                   // the persisted retry entry stays as it is for the next process
      log_warn("retry held by spend ceiling, releasing claim", reason=spend_hold, attempt=retry_entry.attempt)
      return state, true
    log_debug("retry held by spend ceiling, rechecking")
    return rearm_retry(state, issue_id, retry_entry.attempt, state.poll_interval_ms, retry_entry, hold_rearmed=true)

  issue, err = tracker.fetch_issue_by_id(issue_id)
  if err:
    return schedule_retry(state, issue_id, retry_entry.attempt + 1, {
      identifier: retry_entry.identifier,
      error: "retry issue fetch failed",
      session_id: retry_entry.session_id
    })

  if issue is null or lacks an ID, identifier, or title:
    state.claimed.remove(issue_id)
    forget_queued_fix(state, issue_id, retry_entry.reaction_kind)   // no watch returns for an issue that is gone
    return state

  if issue.state is empty:                             // decided before the required-field check and any stage hop routing
    if confirm_no_state(retry_entry.no_state_observed):
      log_info("issue without a state label, releasing claim")
      state.claimed.remove(issue_id)
      delete_retry_entry(issue_id)
      return state
    log_info("deferred retry for issue without a state label")
    // the same attempt number, delayed by the failure backoff of §8.4
    return schedule_retry_after_backoff(state, issue_id, retry_entry.attempt, {
      identifier: retry_entry.identifier,
      error: "issue without a state label",
      session_id: retry_entry.session_id,              // continuation context and reaction kind ride along
      no_state_observed: true
    })

  if available_slots(state) == 0:
    if retry_entry.hold_rearmed:                         // a held retry keeps its attempt number until a slot frees; the same holds when no SSH host is free
      return rearm_retry(state, issue_id, retry_entry.attempt, state.poll_interval_ms, retry_entry, hold_rearmed=true)
    // a full slot is no failed attempt: recheck one poll interval ahead at the same attempt;
    // a worker exit or a poll tick that finds a slot free makes the entry due at once (waits_for_capacity)
    return schedule_retry(state, issue_id, retry_entry.attempt, {
      identifier: issue.identifier,
      error: "no available orchestrator slots",
      session_id: retry_entry.session_id,
      delay_ms: state.poll_interval_ms,
      waits_for_capacity: true
    })

  frozen = (retry_entry.agent_kind, retry_entry.template_id, retry_entry.rule_name)
  selection = retry_selection(state.cfg, template_held, frozen, issue, hop_route_of(state, issue_id))
  if selection != frozen:
    log_info("retry dispatching on the selection the configuration in force gives it")

  # After the selection settles the agent kind and before the adapter lookup.
  # A fire an operator request brought forward is not gated here; the spend
  # gate above still holds it. The gate runs on the configured model of the
  # selection, so a retry routed to another model of a held kind passes a
  # model hold.
  if retry_entry.due_before_request is empty:
    model = configured_model(state.cfg, selection)
    held, hold, release_at = usage_limit_gate(state, selection.agent_kind, model,
      own_retry=(retry_entry.origin_trigger == "usage_limit"), grace=state.poll_interval_ms, now())
    if held:
      release_host(issue_id)
      if release_held:                                 // --once: the run does not wait for the reset
        state.claimed.remove(issue_id)                 // the persisted retry entry stays as it is for the next process
        return state, true
      log_debug("retry held by usage limit, rechecking at release")
      return rearm_retry(state, issue_id, retry_entry.attempt, release_at, retry_entry, hold_rearmed=true)
  lineage = retry_entry.stage_lineage
  if selection.rule_name != frozen.rule_name:
    lineage = fresh_lineage(state, issue_id, selection.rule_name)
  lineage = with_chain_id(lineage)                     // an empty carried chain is replaced
  resume_session_id = retry_entry.session_id
  if selection.agent_kind != frozen.agent_kind or selection.template_id != frozen.template_id:
    resume_session_id = null

  if agent_adapter(selection.agent_kind) is unavailable:
    return schedule_retry(state, issue_id, retry_entry.attempt + 1, {
      identifier: issue.identifier,
      error: "retry agent kind unavailable",
      session_id: retry_entry.session_id
    })

  attempt_settings = resolve_attempt_settings(state.cfg, selection, ssh_host)
  if attempt_settings.refusals is not empty:
    log_error("retry agent settings refused")
    return schedule_retry(state, issue_id, retry_entry.attempt + 1, {
      identifier: issue.identifier,
      error: "retry agent settings refused",
      session_id: retry_entry.session_id
    })
  if selection.rule_name == frozen.rule_name and retry_entry.rule_settings_applied and attempt_settings.settings.rule_name == "":
    log_info("rule settings no longer present, attempt runs on the kind's top-level settings")

  state = dispatch_issue(issue, state, attempt=retry_entry.attempt,
    resume_session_id=resume_session_id, selection=selection,
    attempt_settings=attempt_settings, stage_lineage=lineage, dispatch_read=issue.comments)
  if the run was dispatched and retry_entry.reaction_kind == "ci" and issue_id in state.handoff_holds:
    save the hold with fixes_used = the CI fixes the issue has used
  if the run was dispatched and retry_entry.reaction_kind is not empty:
    store.mark_reaction_dispatched(issue_id, retry_entry.reaction_kind)   // scheduling a fix marks nothing
    if retry_entry.reaction_kind is a fix kind:
      delete its entry of state.queued_watches and state.pending_reactions, cancelling its triage run
  return state
```

A changed settings result never clears `resume_session_id`; only a changed kind or template does.

`rearm_retry` arms the retry timer for the entry's own fields at the instant the caller passes, one poll interval ahead for a spend hold and the hold's release instant for a usage-limit hold, with the attempt number and error the caller passes. It writes no persisted entry, deletes none, and counts no retry. While a spend window holds, a retry whose timer fires, a pull request reaction continuation included, therefore returns to the retry slot unchanged except for its due time, and the first fire after the hold ends dispatches with the attempt number the retry had. The entry carries `hold_rearmed` only until a fire takes any other path.

`retry_selection` keeps the frozen triple, with a retired kind replaced by its replacement kind, while the kind is still reachable through `agent.kind`, `dispatch.default.agent`, or a rule and the template is still held, and otherwise returns `resolve_rule` over the configuration in force, passing the issue's hop route (§5.3.9, §8.4). A retry that finds its issue terminal or no longer active ends the issue's hop count. A retry that finds its issue in no state never touches the hop record.

