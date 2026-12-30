-- The arr-mcp instance a request belongs to, such as radarr/Kids. service stays
-- the type, so that one title cannot be requested once per instance.
ALTER TABLE requests ADD COLUMN instance TEXT NOT NULL DEFAULT '';
