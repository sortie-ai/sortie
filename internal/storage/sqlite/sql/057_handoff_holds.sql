CREATE TABLE handoff_holds (
    issue_id         TEXT    NOT NULL,
    condition        TEXT    NOT NULL,
    target           TEXT    NOT NULL,
    identifier       TEXT    NOT NULL,
    display_id       TEXT    NOT NULL DEFAULT '',
    issue_title      TEXT    NOT NULL DEFAULT '',
    issue_url        TEXT    NOT NULL DEFAULT '',
    held_state       TEXT    NOT NULL DEFAULT '',
    pr_number        INTEGER NOT NULL,
    pr_owner         TEXT    NOT NULL,
    pr_repo          TEXT    NOT NULL,
    pr_branch        TEXT    NOT NULL,
    pushed_sha       TEXT    NOT NULL DEFAULT '',
    previous_head    TEXT    NOT NULL DEFAULT '',
    started_at       TEXT    NOT NULL,
    clock_started_at TEXT    NOT NULL,
    fixes_used       INTEGER NOT NULL DEFAULT 0,
    rule_name        TEXT    NOT NULL DEFAULT '',
    stage_previous   TEXT    NOT NULL DEFAULT '',
    end_reason       TEXT    NOT NULL DEFAULT '',
    announced        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (issue_id, condition)
);

ALTER TABLE issue_outcomes ADD COLUMN checks_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE issue_outcomes ADD COLUMN checks_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE issue_outcomes ADD COLUMN checks_named  TEXT NOT NULL DEFAULT '[]';
ALTER TABLE issue_outcomes ADD COLUMN checks_text   TEXT NOT NULL DEFAULT '';
ALTER TABLE issue_outcomes ADD COLUMN checks_need_person INTEGER NOT NULL DEFAULT 0;
ALTER TABLE reaction_escalations ADD COLUMN hold_label TEXT NOT NULL DEFAULT '';
