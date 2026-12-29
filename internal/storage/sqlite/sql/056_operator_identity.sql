CREATE TABLE scopes (
    id TEXT PRIMARY KEY
);

CREATE TABLE auth_state (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    mode            TEXT    NOT NULL,
    legacy_trust    INTEGER NOT NULL,
    access_revision INTEGER NOT NULL,
    access_digest   TEXT    NOT NULL
);

CREATE TABLE principals (
    id          TEXT    PRIMARY KEY,
    kind        TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    name_key    TEXT    NOT NULL,
    disabled_at TEXT    NOT NULL,
    declared    INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_principals_name ON principals (kind, name_key);

CREATE TABLE role_bindings (
    principal_id TEXT    NOT NULL,
    scope_id     TEXT    NOT NULL,
    role         TEXT    NOT NULL,
    declared     INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_role_bindings_principal ON role_bindings (principal_id, scope_id);

CREATE TABLE external_identities (
    issuer       TEXT NOT NULL CHECK (issuer <> ''),
    subject      TEXT NOT NULL CHECK (subject <> ''),
    principal_id TEXT NOT NULL,
    PRIMARY KEY (issuer, subject)
);

ALTER TABLE attention_acknowledgements ADD COLUMN actor TEXT NOT NULL DEFAULT '';
ALTER TABLE attention_acknowledgements ADD COLUMN on_behalf_of TEXT;

CREATE TABLE passwords (
    principal_id    TEXT    PRIMARY KEY,
    hash            TEXT    NOT NULL,
    failures        INTEGER NOT NULL,
    last_failure_at TEXT    NOT NULL
);

CREATE TABLE single_use_tokens (
    token_hash   TEXT PRIMARY KEY,
    purpose      TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    used_at      TEXT NOT NULL
);
CREATE UNIQUE INDEX idx_single_use_tokens_unused ON single_use_tokens (principal_id) WHERE used_at = '';

CREATE TABLE auth_sessions (
    id_hash      TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL,
    method       TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    last_used_at TEXT NOT NULL,
    expires_at   TEXT NOT NULL
);

CREATE TABLE api_tokens (
    id           TEXT    PRIMARY KEY,
    principal_id TEXT    NOT NULL,
    name         TEXT    NOT NULL,
    prefix       TEXT    NOT NULL,
    token_hash   TEXT    NOT NULL,
    role_cap     TEXT    NOT NULL,
    expires_at   TEXT    NOT NULL,
    last_used_at TEXT    NOT NULL,
    revoked_at   TEXT    NOT NULL,
    declared     INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_api_tokens_live_hash ON api_tokens (token_hash) WHERE revoked_at = '';

-- An event without a caller holds NULL, because '' would match a filter by a caller whose ID is missing.
CREATE TABLE audit_events (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    at           TEXT NOT NULL,
    actor        TEXT CHECK (actor <> ''),
    on_behalf_of TEXT,
    action       TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    object_id    TEXT NOT NULL,
    detail       TEXT NOT NULL
);
CREATE INDEX idx_audit_events_actor ON audit_events (actor, id);

INSERT INTO scopes (id) VALUES ('root');

-- A recorded version means that an earlier release created this store, because a new store records its versions after the last statement.
INSERT INTO auth_state (id, mode, legacy_trust, access_revision, access_digest)
VALUES (1, 'off', EXISTS (SELECT 1 FROM schema_migrations), 0, '');
