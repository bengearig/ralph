CREATE TABLE imports (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id     INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    path           TEXT NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('pending', 'done', 'skipped', 'deferred')),
    content        TEXT NOT NULL,
    content_hash   TEXT NOT NULL,
    size           INTEGER NOT NULL,
    last_done_hash TEXT NOT NULL DEFAULT '',
    note           TEXT NOT NULL DEFAULT '',
    queued_at      TEXT NOT NULL,
    processed_at   TEXT NOT NULL DEFAULT '',
    UNIQUE (project_id, path)
);

CREATE TABLE import_documents (
    import_id   INTEGER NOT NULL REFERENCES imports (id) ON DELETE CASCADE,
    document_id INTEGER NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    relation    TEXT NOT NULL CHECK (relation IN ('created', 'updated', 'decision')),
    created_at  TEXT NOT NULL,
    PRIMARY KEY (import_id, document_id, relation)
);

CREATE INDEX import_documents_by_document ON import_documents (document_id);
