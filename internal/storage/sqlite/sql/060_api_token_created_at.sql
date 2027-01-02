ALTER TABLE api_tokens ADD COLUMN created_at TEXT NOT NULL DEFAULT '';

-- A declaration can move a token to another account while the event keeps the first owner, so the id alone identifies the token.
UPDATE api_tokens SET created_at = e.at
FROM audit_events e
WHERE e.action = 'api_token_created' AND e.object_id = api_tokens.id;
