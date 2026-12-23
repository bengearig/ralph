CREATE TABLE card_jobs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('sync', 'reconcile')),
    params        TEXT NOT NULL,
    state         TEXT NOT NULL CHECK (state IN ('queued', 'running', 'done', 'failed')),
    report        TEXT NOT NULL DEFAULT '',
    error         TEXT NOT NULL DEFAULT '',
    requested_by  INTEGER REFERENCES principals (id),
    attempts      INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL,
    started_at    TEXT NOT NULL DEFAULT '',
    finished_at   TEXT NOT NULL DEFAULT '',
    claimed_until TEXT NOT NULL DEFAULT ''
);

CREATE INDEX card_jobs_by_project ON card_jobs (project_id, id);
CREATE INDEX card_jobs_unfinished ON card_jobs (project_id, id) WHERE state IN ('queued', 'running');
