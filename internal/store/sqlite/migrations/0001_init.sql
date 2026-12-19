CREATE TABLE projects (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id  TEXT NOT NULL UNIQUE,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE repositories (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id   TEXT NOT NULL UNIQUE,
    project_id  INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    remote_url  TEXT NOT NULL DEFAULT '',
    base_branch TEXT NOT NULL,
    is_primary  INTEGER NOT NULL CHECK (is_primary IN (0, 1)),
    created_at  TEXT NOT NULL,
    UNIQUE (project_id, name)
);

CREATE UNIQUE INDEX repositories_one_primary ON repositories (project_id) WHERE is_primary = 1;

CREATE TABLE initiatives (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id   TEXT NOT NULL UNIQUE,
    project_id  INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    slug        TEXT NOT NULL,
    title       TEXT NOT NULL,
    brief       TEXT NOT NULL DEFAULT '',
    archived_at TEXT,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    UNIQUE (project_id, slug)
);

CREATE TABLE milestones (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id     TEXT NOT NULL UNIQUE,
    initiative_id INTEGER NOT NULL REFERENCES initiatives (id) ON DELETE CASCADE,
    repository_id INTEGER REFERENCES repositories (id),
    slug          TEXT NOT NULL,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    position      INTEGER NOT NULL CHECK (position >= 1),
    branch        TEXT NOT NULL DEFAULT '',
    base_commit   TEXT NOT NULL DEFAULT '',
    head_commit   TEXT NOT NULL DEFAULT '',
    pr_provider   TEXT NOT NULL DEFAULT '',
    pr_namespace  TEXT NOT NULL DEFAULT '',
    pr_repository TEXT NOT NULL DEFAULT '',
    pr_number     INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    UNIQUE (initiative_id, slug)
);

CREATE TABLE milestone_dependencies (
    milestone_id  INTEGER NOT NULL REFERENCES milestones (id) ON DELETE CASCADE,
    depends_on_id INTEGER NOT NULL REFERENCES milestones (id) ON DELETE CASCADE,
    created_at    TEXT NOT NULL,
    PRIMARY KEY (milestone_id, depends_on_id),
    CHECK (milestone_id <> depends_on_id)
);

CREATE TABLE tasks (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id           TEXT NOT NULL UNIQUE,
    milestone_id        INTEGER NOT NULL REFERENCES milestones (id) ON DELETE CASCADE,
    title               TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    acceptance_criteria TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL CHECK (status IN ('PROPOSED', 'TODO', 'IN_PROGRESS', 'BLOCKED', 'CANCELLED', 'DONE')),
    position            INTEGER NOT NULL CHECK (position >= 1),
    failure_count       INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    blocked_reason      TEXT NOT NULL DEFAULT '',
    commit_hash         TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL
);

CREATE INDEX tasks_by_milestone ON tasks (milestone_id, position);

CREATE TABLE task_notes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id  TEXT NOT NULL UNIQUE,
    task_id    INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('NOTE', 'KICKBACK', 'ITERATION')),
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX task_notes_by_task ON task_notes (task_id, id);

CREATE TABLE documents (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id            TEXT NOT NULL UNIQUE,
    project_id           INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    initiative_id        INTEGER REFERENCES initiatives (id) ON DELETE CASCADE,
    origin_initiative_id INTEGER REFERENCES initiatives (id) ON DELETE SET NULL,
    kind                 TEXT NOT NULL CHECK (kind IN ('brief', 'architecture', 'design', 'decision', 'reference', 'note')),
    slug                 TEXT NOT NULL,
    title                TEXT NOT NULL,
    body                 TEXT NOT NULL DEFAULT '',
    archived_at          TEXT,
    created_at           TEXT NOT NULL,
    updated_at           TEXT NOT NULL
);

CREATE UNIQUE INDEX documents_slug_in_scope ON documents (project_id, IFNULL(initiative_id, 0), slug);

CREATE TABLE store_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
