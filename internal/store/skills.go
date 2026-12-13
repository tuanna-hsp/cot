package store

import (
	"context"
	"encoding/json"
)

// Skill scopes.
const (
	SkillGlobal   = "global"
	SkillPersonal = "personal"
)

// Skill is a playbook that agents load when a task calls for it.
type Skill struct {
	Scope       string      `json:"scope"`
	OwnerID     string      `json:"-"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Body        string      `json:"body"`
	Files       []SkillFile `json:"files"`
	UpdatedBy   string      `json:"updated_by"`
	UpdatedAt   string      `json:"updated_at"`
	// Frontmatter holds the front matter lines other than name and
	// description, as uploaded.
	Frontmatter string `json:"-"`
	// Archive is a tar of the files beside SKILL.md, which Files lists.
	Archive []byte `json:"-"`
}

// SkillFile is one file beside SKILL.md.
type SkillFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// PutSkill adds or replaces a skill.
func (s *Store) PutSkill(ctx context.Context, x *Skill) error {
	x.UpdatedAt = now()
	if x.Files == nil {
		x.Files = []SkillFile{}
	}
	files, err := json.Marshal(x.Files)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO skills (scope, owner_id, name, description, body, frontmatter, files_json, files, updated_by, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT (scope, owner_id, name) DO UPDATE SET description=excluded.description, body=excluded.body,
		frontmatter=excluded.frontmatter, files_json=excluded.files_json, files=excluded.files,
		updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
		x.Scope, x.OwnerID, x.Name, x.Description, x.Body, x.Frontmatter, string(files), x.Archive, x.UpdatedBy, x.UpdatedAt)
	return mapErr(err)
}

// DeleteSkill removes a skill.
func (s *Store) DeleteSkill(ctx context.Context, scope, ownerID, name string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM skills WHERE scope=? AND owner_id=? AND name=?`, scope, ownerID, name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePersonalSkills removes all of a user's own skills.
func (s *Store) DeletePersonalSkills(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM skills WHERE scope='personal' AND owner_id=?`, userID)
	return err
}

// ListSkills lists the global skills and the user's own, global ones first.
func (s *Store) ListSkills(ctx context.Context, userID string) ([]*Skill, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope, owner_id, name, description, body, frontmatter, files_json, files, updated_by, updated_at FROM skills
		WHERE scope = 'global' OR owner_id = ? ORDER BY scope, name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Skill{}
	for rows.Next() {
		var x Skill
		var files string
		if err := rows.Scan(&x.Scope, &x.OwnerID, &x.Name, &x.Description, &x.Body, &x.Frontmatter, &files, &x.Archive, &x.UpdatedBy, &x.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(files), &x.Files); err != nil {
			return nil, err
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}
