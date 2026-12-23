ALTER TABLE events ADD COLUMN actor_id INTEGER REFERENCES principals (id);
