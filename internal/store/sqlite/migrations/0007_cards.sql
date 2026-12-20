CREATE TABLE cards (
    kind         TEXT NOT NULL,
    entity_id    INTEGER NOT NULL,
    provider     TEXT NOT NULL,
    card_key     TEXT NOT NULL DEFAULT '',
    url          TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    last_error   TEXT NOT NULL DEFAULT '',
    attempted_at TEXT NOT NULL DEFAULT '',
    synced_at    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (kind, entity_id, provider)
);
