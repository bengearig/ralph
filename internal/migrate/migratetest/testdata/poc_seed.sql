-- A plan as the proof of concept stores it: gaps where rows were deleted, sequences above the largest ID, no card data.

INSERT INTO initiatives (id, slug, title, brief, created_at, updated_at, archived_at, parent_card, sprint) VALUES
    (1, 'reach-parity', 'Reach parity', 'Bring the new build to parity.
Second line with "double" and ''single'' quotes, and non-ASCII: café, naïve, 日本語, 🚀.', '2026-03-01T09:00:00Z', '2026-03-05T12:30:45.123456789Z', '', '', ''),
    (3, 'legacy-work', 'Legacy work', '', '2026-03-02T10:00:00Z', '2026-04-01T08:00:00Z', '2026-04-01T08:00:00Z', '', '');

INSERT INTO milestones (id, initiative_id, slug, title, description, position, created_at, updated_at, branch, base_commit, head_commit, pr_provider, pr_namespace, pr_repository, pr_number) VALUES
    (1, 1, 'first-steps', 'First steps', 'The first group of tasks.', 1, '2026-03-01T09:05:00Z', '2026-03-06T10:00:00Z', 'ralph/M-1-first-steps', '1111111111111111111111111111111111111111', '2222222222222222222222222222222222222222', 'github', 'bengearig', 'ralph-cli', 7),
    (2, 1, 'second-steps', 'Second steps', '', 2, '2026-03-01T09:06:00Z', '2026-03-06T10:01:00Z', '', '', '', '', '', '', 0),
    (4, 3, 'old-cleanup', 'Old cleanup', 'Branch recorded, no pull request yet.', 1, '2026-03-02T10:05:00Z', '2026-03-03T11:00:00Z', 'ralph/M-4-old-cleanup', '3333333333333333333333333333333333333333', '', '', '', '', 0);

INSERT INTO milestone_dependencies (milestone_id, depends_on_id, created_at) VALUES
    (2, 1, '2026-03-01T09:07:00Z'),
    (4, 1, '2026-03-02T10:06:00Z'),
    (4, 2, '2026-03-02T10:07:00.5Z');

INSERT INTO tasks (id, milestone_id, title, description, acceptance_criteria, status, position, failure_count, blocked_reason, created_at, updated_at, commit_hash) VALUES
    (1, 1, 'Write the reader', 'Read the database.', 'Tests pass.', 'DONE', 1, 1, '', '2026-03-01T09:10:00Z', '2026-03-02T09:10:00Z', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'),
    (2, 1, 'Write the mapper', 'Map "rows" to a snapshot.', '1. Maps.
2. Refuses.', 'DONE', 2, 0, '', '2026-03-01T09:11:00Z', '2026-03-02T09:11:00Z', 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'),
    (3, 1, 'Drop the idea', '', '', 'CANCELLED', 3, 0, '', '2026-03-01T09:12:00Z', '2026-03-02T09:12:00Z', ''),
    (4, 2, 'Run the loop', 'Held by a loop that is gone.', 'It ran.', 'IN_PROGRESS', 1, 2, '', '2026-03-03T09:00:00Z', '2026-03-04T09:00:00Z', ''),
    (5, 2, 'Choose a driver', 'Pick one.', 'Chosen.', 'BLOCKED', 2, 3, 'needs a decision: "which driver?"
asked on 2026-03-04', '2026-03-03T09:01:00Z', '2026-03-04T09:01:00Z', 'cccccccccccccccccccccccccccccccccccccccc'),
    (6, 2, 'Plan the cutover', 'Ready to run.', 'Planned.', 'TODO', 3, 0, '', '2026-03-03T09:02:00Z', '2026-03-04T09:02:00Z', ''),
    (7, 2, 'Think about search', '', '', 'PROPOSED', 4, 0, '', '2026-03-03T09:03:00Z', '2026-03-03T09:03:00Z', ''),
    (9, 4, 'Remove the old code', 'Délétion — vérifiée.', 'Gone.', 'DONE', 1, 0, '', '2026-03-02T10:10:00Z', '2026-03-03T10:10:00Z', 'dddddddddddddddddddddddddddddddddddddddd');

INSERT INTO task_notes (id, task_id, kind, body, created_at) VALUES
    (1, 1, 'NOTE', 'PROPOSED → TODO: described', '2026-03-01T09:20:00Z'),
    (2, 1, 'ITERATION', 'Wrote the reader; "tests" remain.
Next: run them.', '2026-03-01T15:00:00Z'),
    (3, 5, 'KICKBACK', 'TODO → PROPOSED: needs re-articulation', '2026-03-04T09:01:00Z'),
    (5, 4, 'NOTE', 'IN_PROGRESS: started 🚀', '2026-03-04T09:00:00.25Z'),
    (6, 9, 'NOTE', 'Done', '2026-03-03T10:10:00Z');

INSERT INTO documents (id, initiative_id, origin_initiative_id, kind, slug, title, body, created_at, updated_at, archived_at) VALUES
    (1, NULL, NULL, 'decision', 'project-conventions', 'Project conventions', 'Project-wide text.', '2026-03-01T08:00:00Z', '2026-03-01T08:30:00Z', ''),
    (2, 1, NULL, 'architecture', 'overall-design', 'Overall design', 'Initiative text with "quotes",
newlines and ünïcödé.', '2026-03-01T09:30:00Z', '2026-03-01T09:31:00Z', ''),
    (3, 3, NULL, 'note', 'old-notes', 'Old notes', 'Archived with its initiative.', '2026-03-02T10:30:00Z', '2026-04-01T08:00:00Z', '2026-04-01T08:00:00Z'),
    (4, NULL, 3, 'reference', 'promoted-reference', 'Promoted reference', 'Promoted to the project from the legacy initiative.', '2026-03-02T10:40:00Z', '2026-03-10T10:40:00Z', ''),
    (6, 1, NULL, 'design', 'long-design', 'Long design', replace(hex(zeroblob(4000)), '00', 'lorem ipsum '), '2026-03-05T09:00:00Z', '2026-03-05T09:00:00Z', '');

INSERT INTO imports (id, path, status, content, content_hash, size, last_done_hash, note, queued_at, processed_at) VALUES
    (1, 'docs/design.md', 'done', '# Design
Done content.', 'hash-design', 22, 'hash-design', 'integrated', '2026-03-01T08:00:00Z', '2026-03-01T08:30:00Z'),
    (2, 'docs/queued.md', 'pending', 'Waiting.', 'hash-queued', 8, '', '', '2026-03-06T08:00:00Z', ''),
    (3, 'docs/skipped.md', 'skipped', 'Not relevant.', 'hash-skipped', 13, '', 'not relevant', '2026-03-06T08:01:00Z', '2026-03-06T08:05:00Z'),
    (4, 'docs/later.md', 'deferred', 'Edited since.', 'hash-later-2', 13, 'hash-later-1', 'wait for the cutover', '2026-03-06T08:02:00Z', '2026-03-06T08:06:00Z'),
    (6, 'docs/second.md', 'done', 'Second.', 'hash-second', 7, 'hash-second', '', '2026-03-07T08:00:00Z', '2026-03-07T08:10:00Z');

INSERT INTO import_documents (import_id, document_id, relation, created_at) VALUES
    (1, 1, 'created', '2026-03-01T08:30:00Z'),
    (1, 1, 'decision', '2026-03-01T08:30:00Z'),
    (1, 2, 'updated', '2026-03-01T09:31:00Z'),
    (6, 4, 'updated', '2026-03-07T08:10:00Z'),
    (6, 6, 'created', '2026-03-07T08:10:01Z');

INSERT INTO store_meta (key, value) VALUES
    ('store_id', '0192f3a0-7b1e-7c3d-9a4b-5c6d7e8f9a0b'),
    ('note', 'café');

UPDATE sqlite_sequence SET seq = 4 WHERE name = 'initiatives';
UPDATE sqlite_sequence SET seq = 6 WHERE name = 'milestones';
UPDATE sqlite_sequence SET seq = 12 WHERE name = 'tasks';
UPDATE sqlite_sequence SET seq = 9 WHERE name = 'task_notes';
UPDATE sqlite_sequence SET seq = 8 WHERE name = 'documents';
UPDATE sqlite_sequence SET seq = 9 WHERE name = 'imports';
