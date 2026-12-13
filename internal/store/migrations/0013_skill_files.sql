-- Skills can bring files beside SKILL.md (scripts, references, templates), and
-- front matter beyond name and description, as uploaded.
ALTER TABLE skills ADD COLUMN frontmatter TEXT NOT NULL DEFAULT ''; -- other keys, as written
ALTER TABLE skills ADD COLUMN files_json TEXT NOT NULL DEFAULT '[]'; -- their paths, for listing
ALTER TABLE skills ADD COLUMN files BLOB;                            -- a tar archive of them
