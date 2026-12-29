CREATE TABLE outdated_comment_cutover (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    at TEXT    NOT NULL
);

INSERT INTO outdated_comment_cutover (id, at) VALUES (1, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
