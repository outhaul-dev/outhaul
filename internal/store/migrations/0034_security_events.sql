-- The security log. account is the name as it was then, not a reference, so
-- an entry outlives the account. at is Unix milliseconds, so it compares.
CREATE TABLE security_events (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    at      INTEGER NOT NULL,
    kind    TEXT    NOT NULL,
    account TEXT    NOT NULL DEFAULT '',
    addr    TEXT    NOT NULL DEFAULT '',
    detail  TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX security_events_kind ON security_events(kind, id);
