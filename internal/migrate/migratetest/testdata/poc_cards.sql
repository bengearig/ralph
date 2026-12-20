-- Card data: records of every kind plus a parent card and a sprint on one initiative of poc_seed.sql.

INSERT INTO cards (kind, entity_id, provider, card_key, url, content_hash, last_error, attempted_at, synced_at, parent_key) VALUES
    ('initiative', 1, 'jira', 'PROJ-100', 'https://example.atlassian.net/browse/PROJ-100', 'h-init', '', '2026-03-05T12:00:00Z', '2026-03-05T12:00:01Z', ''),
    ('milestone', 1, 'jira', 'PROJ-101', 'https://example.atlassian.net/browse/PROJ-101', 'h-ms', '', '2026-03-05T12:01:00Z', '2026-03-05T12:01:01Z', 'PROJ-100'),
    ('task', 1, 'jira', '', '', 'h-task', 'jira: 400 bad request', '2026-03-05T12:02:00Z', '', ''),
    ('task', 2, 'jira', 'PROJ-103', 'https://example.atlassian.net/browse/PROJ-103', 'h-task2', '', '2026-03-05T12:03:00Z', '2026-03-05T12:03:02Z', 'PROJ-101');

UPDATE initiatives SET parent_card = 'PROJ-1', sprint = 'Sprint 42' WHERE id = 1;
