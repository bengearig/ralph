CREATE TABLE milestone_claims (
    milestone_id INTEGER PRIMARY KEY REFERENCES milestones (id) ON DELETE CASCADE,
    holder       TEXT NOT NULL,
    host         TEXT NOT NULL,
    work         TEXT NOT NULL,
    principal_id INTEGER REFERENCES principals (id),
    started_at   TEXT NOT NULL
);
