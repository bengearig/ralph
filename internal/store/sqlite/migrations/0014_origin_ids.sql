CREATE TABLE origin_ids (
    kind            TEXT NOT NULL,
    entity_id       INTEGER NOT NULL,
    origin_store_id TEXT NOT NULL,
    origin_display  INTEGER NOT NULL,
    PRIMARY KEY (kind, entity_id, origin_store_id)
);

CREATE INDEX origin_ids_by_display ON origin_ids (origin_store_id, kind, origin_display);
