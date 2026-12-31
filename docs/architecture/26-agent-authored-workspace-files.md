## 21. Agent-Authored Workspace Files

Agents may create files in the workspace that Sortie reads for orchestration decisions. This is an optional extension that enables richer agent-to-orchestrator communication beyond the event stream.

These files are the filesystem channel from the agent to the orchestrator: the agent writes, Sortie reads after the turn, and the signal changes orchestrator control flow (retry suppression, handoff, the review loop). They are distinct from the `notify_operator` tool (Section 10.4.5), which reaches a human operator on a configured channel in real time during the turn and changes no orchestrator state. An agent that wants to influence scheduling writes one of the files below; an agent that wants to inform a person calls `notify_operator`. Section 10.4.6 contrasts the two channels in full.

### 21.1 `.sortie/status`

An agent may write a `.sortie/status` file in the workspace root to signal progress or request specific orchestrator behavior. Sortie reads this file after each turn completes.

Recognized values:

- `blocked`: agent signals it cannot proceed without human intervention. The orchestrator treats this as a soft stop: it completes the current turn normally, suppresses continuation retries, and releases the issue claim. Where the dispatch drives issue state, it also parks the issue: it records a durable park and applies the parking label, and holds the issue out of dispatch until it observes a change in the issue's tracker state or the removal of a parking label it has confirmed reached the tracker (Section 14.2). Read after a coding turn, this value never enters the self-review phase (Section 7); it remains an immediate exit whether or not self-review is configured. Written during a phase turn instead, `blocked` ends the phase and gives the run this same disposition, distinguished from the coding-turn read by the phase's own tail work: the removal of the status file at the point the phase acts on it, the review-summary write, and the non-`disabled` `SORTIE_SELF_REVIEW_STATUS` value the `after_run` hook then receives (Section 13.8).
- `needs-human-review`: agent signals that work is complete and requires review. Like `blocked`, this value suppresses continuation retries and releases the issue claim. Unlike `blocked`, when `tracker.handoff_state` is configured, the issue is in an active tracker state, and the dispatch drives issue state, the orchestrator performs the handoff transition (Section 5.3.1), except that where the run's rule carries `next` and the hop is made, the exit adds the next rule's stage label in its place and the issue stays in its active state (Section 5.3.9). This ensures completed work moves to a review state in the tracker, or on to the next stage of its chain, maintaining tracker-as-source-of-truth semantics. If `tracker.handoff_state` is not configured, the issue becomes eligible for re-dispatch on future tracker polls under normal dispatch rules; unlike `blocked` in that deployment, no park is recorded, so the two values are still distinguishable. The transition is also subject to the run's `tracker.handoff_evidence` verdict (Section 7.3): a verdict that withholds it is checked once more against the tracker before the exit records it. Only when that check does not find the issue terminal does the withheld verdict leave the issue in its active state, keep the claim, and take the backoff failure path instead of releasing the claim; when it does find the issue terminal, the exit releases the claim instead. Where self-review is enabled and the phase's other gate conditions hold, this value first admits the run to the self-review phase (Section 7); the handoff transition and claim release described above happen once that phase ends, rather than at the read.
- `no-change-needed`: agent signals that the requested outcome already held before it began work and that it made no change to reach that outcome. Like `needs-human-review`, this value suppresses continuation retries, is admitted to the self-review phase on the same terms, and, once the phase ends, releases the issue claim. Unlike `needs-human-review`, the phase's own verification commands and review turn are what can falsify the declaration: it stands only where the phase recorded exactly one iteration ending on a `pass` verdict with no failing verification result, and any other outcome retracts it, returning the run to the disposition it would have taken had it exhausted its turn budget with no status file written. A stood declaration is treated as positive evidence: no absence verdict is computed, the run is recorded as `succeeded`, the consecutive absence count is not advanced and is instead reset, and a park held for consecutive absences is released. The transition target is `tracker.no_change_state` where that field is configured, and `tracker.handoff_state` otherwise; where no handoff path applies, the declaration changes no issue state. On a rule that carries `next`, a stood declaration hops like any other successful run and selects `tracker.no_change_state` only when the hop is not made; the next stage's template learns of the declaration from `stage.previous_outcome` (Section 12.1).

If the file is absent or contains an unrecognized value, it is ignored.

**Statement.** The lines after the first are the agent's statement: free text that gives its reason for the status. The whole file, token line included, has a 1024-byte budget, and a longer file is read to that bound and no further. A statement accompanies a recognized token only.

- **Capture.** The run keeps the statement of the read that produced the token ending the run. A recognized token read after a coding turn keeps its statement. A `blocked` read inside the self-review phase keeps its own statement in place of any pending one. A `needs-human-review` or `no-change-needed` read inside the phase is consumed and ignored with its statement, and a retracted `no-change-needed` declaration clears the statement with the token. The kept statement is empty whenever the run's soft-stop token is empty.
- **Publication.** Sortie masks every registered secret in the statement as written, normalizes it (it removes control characters, replaces invalid UTF-8, converts CR line endings, and drops an incomplete sequence left by a cut at the bound), masks every registered secret again, including a prefix of one that the cut left, and then publishes it only with the `session.stopped` event. A destination with no template for that event places it after Sortie's own text as written, a template places it where the template says, escaped on Slack when the template prints `agent_text` and as written when the template includes it through `sortie.default`, and the webhook carries it in its `agent_text` key (Sections 5.3.10, 10.4.7, 10.4.8, and 11.5). The same text is stored with the run and served on its run row, a `needs-human-review` run whose handoff the evidence verdict withheld included, whether or not any entry receives the event (Sections 4.1.5 and 13.7.2). It never becomes part of the event body, and `session.failed`, including a `needs-human-review` run whose handoff the evidence verdict withheld, carries none.
- **Absence.** A file that holds only the token, a statement made only of whitespace, and a statement that normalization empties are equivalent: the comment and the notifications are exactly those of a status without a reason, and nothing is added to them.
- **Masking scope.** Only registered secrets are masked. The injected status instructions ask the agent to name files by repository path and never to include credentials, but Sortie does not detect other sensitive content.

The `.sortie/status` file is not required for any core orchestration behavior. It is an advisory channel only.

The full protocol specification, including file format, parsing rules, read timing, cleanup obligations, versioning, security considerations, and design rationale, is in [agent-to-orchestrator-protocol.md](../agent-to-orchestrator-protocol.md).

### 21.2 `.sortie/review_verdict.json`

During the self-review phase, the agent writes a structured review verdict to `.sortie/review_verdict.json`. The orchestrator reads this file after each review turn to determine the next action.

JSON schema:

```json
{
  "verdict": "pass | iterate",
  "issues": [
    {
      "file": "path/to/file.go",
      "line": 42,
      "severity": "error | warning | info",
      "message": "Description of the issue"
    }
  ]
}
```

- `verdict` (string): `"pass"` ends the review loop; `"iterate"` requests a fix turn. Any other value is rejected as invalid.
- `issues` (array, optional): structured list of review findings for the fix prompt.

Safety rules:

- Maximum file size: 65536 bytes (64 KB). Oversized files are rejected.
- Symlink protection: the read goes through the workspace directory and `.sortie/` under Invariant 7. A link, a wrong entry type, or an entry replaced while it is being opened, at either directory or at the file, rejects the file with a warn record. This follows the same pattern as `.sortie/status` (Section 21.1).
- Missing or invalid verdict content on a non-final iteration is treated as `"iterate"`. Missing or invalid verdict content on the final iteration does not count as `"pass"`; the run ends with no final verdict recorded and `CapReached=true`.

