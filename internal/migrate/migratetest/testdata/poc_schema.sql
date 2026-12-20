-- The proof of concept's final schema: its migrations 0001 to 0013 applied in order to an empty database.

CREATE TABLE schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
);

CREATE TABLE chunks (
    id            INTEGER PRIMARY KEY,
    owner_kind    TEXT NOT NULL CHECK (owner_kind IN ('initiative', 'milestone', 'task', 'document')),
    owner_id      INTEGER NOT NULL,
    initiative_id INTEGER,
    seq           INTEGER NOT NULL,
    text          TEXT NOT NULL,
    content_hash  TEXT NOT NULL,
    model         TEXT NOT NULL DEFAULT '',
    dims          INTEGER NOT NULL DEFAULT 0,
    embedding     BLOB,
    UNIQUE (owner_kind, owner_id, seq)
);

CREATE VIRTUAL TABLE chunks_fts USING fts5 (
    text,
    content = 'chunks',
    content_rowid = 'id',
    tokenize = 'porter unicode61'
);

CREATE TABLE "initiatives" (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    slug       TEXT NOT NULL UNIQUE,
    title      TEXT NOT NULL,
    brief      TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
, archived_at TEXT NOT NULL DEFAULT '', parent_card TEXT NOT NULL DEFAULT '', sprint TEXT NOT NULL DEFAULT '');

CREATE TABLE "milestones" (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    initiative_id INTEGER NOT NULL REFERENCES initiatives (id) ON DELETE CASCADE,
    slug          TEXT NOT NULL,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    position      INTEGER NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    branch        TEXT NOT NULL DEFAULT '',
    base_commit   TEXT NOT NULL DEFAULT '',
    head_commit   TEXT NOT NULL DEFAULT '', pr_provider TEXT NOT NULL DEFAULT '', pr_namespace TEXT NOT NULL DEFAULT '', pr_repository TEXT NOT NULL DEFAULT '', pr_number INTEGER NOT NULL DEFAULT 0,
    UNIQUE (initiative_id, slug)
);

CREATE TABLE "tasks" (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    milestone_id        INTEGER NOT NULL REFERENCES milestones (id) ON DELETE CASCADE,
    title               TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    acceptance_criteria TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL CHECK (status IN ('PROPOSED', 'TODO', 'IN_PROGRESS', 'BLOCKED', 'CANCELLED', 'DONE')),
    position            INTEGER NOT NULL,
    failure_count       INTEGER NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    blocked_reason      TEXT NOT NULL DEFAULT '',
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL,
    commit_hash         TEXT NOT NULL DEFAULT ''
);

CREATE TABLE "task_notes" (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id    INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('NOTE', 'KICKBACK', 'ITERATION')),
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE "documents" (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    initiative_id INTEGER REFERENCES initiatives (id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('brief', 'architecture', 'design', 'decision', 'reference', 'note')),
    slug          TEXT NOT NULL,
    title         TEXT NOT NULL,
    body          TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
, archived_at TEXT NOT NULL DEFAULT '', origin_initiative_id INTEGER REFERENCES initiatives (id) ON DELETE SET NULL);

CREATE TABLE cards (
    kind         TEXT    NOT NULL CHECK (kind IN ('initiative', 'milestone', 'task')),
    entity_id    INTEGER NOT NULL,
    provider     TEXT    NOT NULL,
    card_key     TEXT    NOT NULL DEFAULT '',
    url          TEXT    NOT NULL DEFAULT '',
    content_hash TEXT    NOT NULL DEFAULT '',
    last_error   TEXT    NOT NULL DEFAULT '',
    attempted_at TEXT    NOT NULL DEFAULT '',
    synced_at    TEXT    NOT NULL DEFAULT '', parent_key TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (kind, entity_id, provider)
);

CREATE TABLE imports (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    path           TEXT NOT NULL UNIQUE,
    status         TEXT NOT NULL CHECK (status IN ('pending','done','skipped','deferred')),
    content        TEXT NOT NULL,
    content_hash   TEXT NOT NULL,
    size           INTEGER NOT NULL,
    last_done_hash TEXT NOT NULL DEFAULT '',
    note           TEXT NOT NULL DEFAULT '',
    queued_at      TEXT NOT NULL,
    processed_at   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE import_documents (
    import_id   INTEGER NOT NULL REFERENCES imports (id) ON DELETE CASCADE,
    document_id INTEGER NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    relation    TEXT NOT NULL CHECK (relation IN ('created','updated','decision')),
    created_at  TEXT NOT NULL,
    PRIMARY KEY (import_id, document_id, relation)
);

CREATE TABLE milestone_dependencies (
    milestone_id  INTEGER NOT NULL REFERENCES milestones (id) ON DELETE CASCADE,
    depends_on_id INTEGER NOT NULL REFERENCES milestones (id) ON DELETE CASCADE,
    created_at    TEXT NOT NULL,
    PRIMARY KEY (milestone_id, depends_on_id),
    CHECK (milestone_id <> depends_on_id)
);

CREATE TABLE store_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);

CREATE INDEX chunks_model ON chunks (model);

CREATE INDEX chunks_initiative ON chunks (initiative_id);

CREATE INDEX tasks_milestone_position ON tasks (milestone_id, position);

CREATE INDEX tasks_status ON tasks (status);

CREATE INDEX task_notes_task ON task_notes (task_id, id);

CREATE UNIQUE INDEX documents_scope_slug ON documents (IFNULL(initiative_id, 0), slug);

CREATE INDEX milestone_dependencies_depends_on ON milestone_dependencies (depends_on_id);

CREATE TRIGGER chunks_ai AFTER INSERT ON chunks BEGIN
    INSERT INTO chunks_fts (rowid, text) VALUES (new.id, new.text);
END;

CREATE TRIGGER chunks_ad AFTER DELETE ON chunks BEGIN
    INSERT INTO chunks_fts (chunks_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;

CREATE TRIGGER chunks_au AFTER UPDATE OF text ON chunks BEGIN
    INSERT INTO chunks_fts (chunks_fts, rowid, text) VALUES ('delete', old.id, old.text);
    INSERT INTO chunks_fts (rowid, text) VALUES (new.id, new.text);
END;

CREATE TRIGGER initiatives_ad AFTER DELETE ON initiatives BEGIN
    DELETE FROM chunks WHERE owner_kind = 'initiative' AND owner_id = old.id;
END;

CREATE TRIGGER milestones_ad AFTER DELETE ON milestones BEGIN
    DELETE FROM chunks WHERE owner_kind = 'milestone' AND owner_id = old.id;
END;

CREATE TRIGGER tasks_ad AFTER DELETE ON tasks BEGIN
    DELETE FROM chunks WHERE owner_kind = 'task' AND owner_id = old.id;
END;

CREATE TRIGGER documents_ad AFTER DELETE ON documents BEGIN
    DELETE FROM chunks WHERE owner_kind = 'document' AND owner_id = old.id;
END;

INSERT INTO schema_migrations (version, applied_at) VALUES (1, '2026-01-01T00:00:01Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (2, '2026-01-01T00:00:02Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (3, '2026-01-01T00:00:03Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (4, '2026-01-01T00:00:04Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (5, '2026-01-01T00:00:05Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (6, '2026-01-01T00:00:06Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (7, '2026-01-01T00:00:07Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (8, '2026-01-01T00:00:08Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (9, '2026-01-01T00:00:09Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (10, '2026-01-01T00:00:10Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (11, '2026-01-01T00:00:11Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (12, '2026-01-01T00:00:12Z');
INSERT INTO schema_migrations (version, applied_at) VALUES (13, '2026-01-01T00:00:13Z');
