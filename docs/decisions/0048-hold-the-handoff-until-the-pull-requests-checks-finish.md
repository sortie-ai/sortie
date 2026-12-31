---
status: accepted
date: 2026-12-31
decision-makers: Serghei Iakovlev
---

# Hold the Handoff Until the Pull Request's Checks Finish

## Context and Problem Statement

The orchestrator moved an issue to `tracker.handoff_state` as soon as the agent's run ended, while the checks of the commit it had just pushed were still running. Reviewers opened pull requests that were about to fail, saw the issue go back to work for a CI fix, and had to return later. The tracker's reports counted CI time as review time.

A wait for CI can last hours. It must not occupy an agent slot, start the agent a second time, or be forgotten at a restart. "CI passed" is also not one fact on a forge: checks register late, a workflow that waits for approval reports nothing, and a merge conflict keeps workflows from starting.

## Decision Drivers

1. **The handoff state means that a person's work can start.**
2. **No issue is stranded.** Every wait ends, and the issue shows why it ended without a pass.
3. **No setup in the tracker.** Adding a status can require an administrator, and some trackers have a fixed set.
4. **No unproven green.** An unknown result is never reported as a pass.
5. **Existing deployments do not change.**

## Considered Options

- A separate tracker state for the wait
- A held handoff, recorded by the orchestrator
- A draft pull request until the checks pass

## Decision Outcome

Chosen option: **a held handoff, recorded by the orchestrator**, because it needs no setup in the tracker, and its worst failure is an extra agent run instead of an issue that nobody watches.

- `reactions.ci_failure.hold_handoff` turns the hold on. It is off by default.
- The run ends and frees its slot. The issue stays in its current state. A durable record holds the handoff, keeps the issue out of dispatch, and survives a restart.
- The hold ends when every check on the pushed commit, or on a later one, has finished. The checks that the base branch requires decide a pass. If it requires none, or the list cannot be read, every check is required. Checks named in `ignore_checks` do not count.
- A failed check starts a CI fix without moving the issue.
- A pass, or a pull request without checks, hands the issue off. A reached limit, used-up fixes, a conflict that nothing will resolve, a closed pull request, or unreadable checks also hand it off, with the escalation label and a comment that gives the reason.
- A move by a person ends the hold and is never undone.
- The orchestrator removes the label it set for a hold once the required checks pass, unless a park or another escalation of the issue uses that label.

The checks are a quality signal. They are not a security boundary, because an agent that can push can also change what the checks test.

This decision changes parts of earlier ones:

- ADR-0007: the orchestrator may write the handoff state after the run has ended. It repeats a failed delayed write and starts no agent run for it.
- ADR-0017: the handoff write happens when a run is done and its conditions hold. The set of orchestrator-written states stays the same.
- ADR-0022: the orchestrator may remove an escalation label that it set for a hold. It never removes one that a park uses.
- ADR-0024: a push by someone else does not renew the CI fix budget of a hold.
- ADR-0026: a held issue is restored from its record, whatever its tracker state.
- ADR-0028: a run of a held issue that declares `no-change-needed` does not move the issue to `tracker.no_change_state`, because the checks have not passed yet. The hold decides where the issue goes.

### Considered Options in Detail

**A separate tracker state.** It shows the wait on the board and measures it separately. Rejected on drivers 2 and 3: after a downgrade, or with the setting and the record both gone, issues stay in a state that nothing watches. It can be added later as an optional display of the hold.

**A draft pull request.** It keeps the forge from calling reviewers early. Rejected because the issue still needs the hold, drafts are not available in every repository, and CI that skips drafts would never report. It can be added later on top of the hold.

## Consequences

### Positive

- The review column holds issues whose checks have finished, with an explanation on each one that did not pass.
- A CI fix no longer moves the issue back and forth.
- Further conditions can hold the same handoff later without a new mechanism.

### Negative

- During the wait the tracker shows the issue as work in progress. The dashboard and an opt-in comment show the reason.
- A lost database causes one extra agent run per held issue.
- A slow optional check delays the handoff.
- A required check that waits for a person holds the issue until the limit, unless it is named in `ignore_checks`.
- With the hold on, a failed optional check no longer starts a fix after the handoff.
