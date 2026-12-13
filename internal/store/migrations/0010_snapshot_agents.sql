-- The agents found in a snapshot, as a JSON list ('' = not known).
ALTER TABLE snapshots ADD COLUMN agents_json TEXT NOT NULL DEFAULT '';
