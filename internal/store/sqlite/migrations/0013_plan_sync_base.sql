CREATE TABLE plan_sync_base (
    project_id INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL,
    stable_id  TEXT NOT NULL,
    content    TEXT NOT NULL,
    synced_at  TEXT NOT NULL,
    PRIMARY KEY (project_id, kind, stable_id)
);
