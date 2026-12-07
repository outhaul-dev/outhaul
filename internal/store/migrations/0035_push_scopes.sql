-- A push key or push token can be limited to chosen apps. scoped stays 1 when
-- those apps are deleted, so a credential made for one app never becomes good
-- for every app. Rows that exist keep working on every app their owner may use.
ALTER TABLE push_keys ADD COLUMN scoped INTEGER NOT NULL DEFAULT 0;
ALTER TABLE push_tokens ADD COLUMN scoped INTEGER NOT NULL DEFAULT 0;

CREATE TABLE push_key_apps (
    key_id INTEGER NOT NULL REFERENCES push_keys(id) ON DELETE CASCADE,
    app_id INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    PRIMARY KEY (key_id, app_id)
);
CREATE INDEX push_key_apps_app ON push_key_apps(app_id);

CREATE TABLE push_token_apps (
    token_id INTEGER NOT NULL REFERENCES push_tokens(id) ON DELETE CASCADE,
    app_id   INTEGER NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    PRIMARY KEY (token_id, app_id)
);
CREATE INDEX push_token_apps_app ON push_token_apps(app_id);
