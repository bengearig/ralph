CREATE TABLE initiative_sources (
    initiative_id    INTEGER PRIMARY KEY REFERENCES initiatives (id) ON DELETE CASCADE,
    provider         TEXT NOT NULL,
    namespace        TEXT NOT NULL,
    repository       TEXT NOT NULL,
    issue_number     INTEGER NOT NULL,
    url              TEXT NOT NULL DEFAULT '',
    snapshot_hash    TEXT NOT NULL DEFAULT '',
    revision         TEXT NOT NULL DEFAULT '',
    checked_at       TEXT NOT NULL DEFAULT '',
    drift_flagged_at TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);
CREATE INDEX initiative_sources_issue ON initiative_sources (provider, namespace, repository, issue_number);
