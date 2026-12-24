CREATE TABLE milestone_claims (
    milestone_id bigint PRIMARY KEY REFERENCES milestones (id) ON DELETE CASCADE,
    holder       text COLLATE "C" NOT NULL,
    host         text COLLATE "C" NOT NULL,
    work         text COLLATE "C" NOT NULL,
    principal_id bigint REFERENCES principals (id),
    started_at   text COLLATE "C" NOT NULL
);
