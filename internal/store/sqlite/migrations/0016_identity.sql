CREATE TABLE principals (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL,
    is_admin    INTEGER NOT NULL CHECK (is_admin IN (0, 1)),
    created_at  TEXT NOT NULL,
    disabled_at TEXT
);

CREATE TABLE api_keys (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    principal_id INTEGER NOT NULL REFERENCES principals (id),
    name         TEXT NOT NULL,
    key_prefix   TEXT NOT NULL UNIQUE,
    key_hash     TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    created_by   INTEGER REFERENCES principals (id),
    expires_at   TEXT,
    revoked_at   TEXT,
    revoked_by   INTEGER REFERENCES principals (id),
    last_used_at TEXT
);

CREATE INDEX api_keys_by_principal ON api_keys (principal_id, id);

CREATE TABLE project_access (
    principal_id INTEGER NOT NULL REFERENCES principals (id),
    project_id   INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    role         TEXT NOT NULL CHECK (role IN ('read', 'write')),
    created_at   TEXT NOT NULL,
    created_by   INTEGER REFERENCES principals (id),
    PRIMARY KEY (principal_id, project_id)
);

CREATE INDEX project_access_by_project ON project_access (project_id);
