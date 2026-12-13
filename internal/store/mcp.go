package store

import (
	"context"
	"encoding/json"
)

// MCPServer is an MCP server that agents connect to in each session.
type MCPServer struct {
	Scope   string `json:"scope"` // SkillGlobal or SkillPersonal
	OwnerID string `json:"-"`
	Name    string `json:"name"`
	MCPSpec
	UpdatedBy string `json:"updated_by"`
	UpdatedAt string `json:"updated_at"`
}

// MCPSpec is how to reach an MCP server: a program (stdio) or a URL (http).
type MCPSpec struct {
	Type    string      `json:"type"`
	Command string      `json:"command,omitempty"`
	Args    []string    `json:"args,omitempty"`
	Env     []NameValue `json:"env,omitempty"`
	URL     string      `json:"url,omitempty"`
	Headers []NameValue `json:"headers,omitempty"`
}

// NameValue is an environment variable or an HTTP header.
type NameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// PutMCPServer adds or replaces an MCP server.
func (s *Store) PutMCPServer(ctx context.Context, x *MCPServer) error {
	x.UpdatedAt = now()
	spec, err := json.Marshal(x.MCPSpec)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO mcp_servers (scope, owner_id, name, spec, updated_by, updated_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT (scope, owner_id, name) DO UPDATE SET spec=excluded.spec, updated_by=excluded.updated_by, updated_at=excluded.updated_at`,
		x.Scope, x.OwnerID, x.Name, string(spec), x.UpdatedBy, x.UpdatedAt)
	return mapErr(err)
}

// DeleteMCPServer removes an MCP server.
func (s *Store) DeleteMCPServer(ctx context.Context, scope, ownerID, name string) error {
	r, err := s.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE scope=? AND owner_id=? AND name=?`, scope, ownerID, name)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePersonalMCPServers removes all of a user's own MCP servers.
func (s *Store) DeletePersonalMCPServers(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE scope='personal' AND owner_id=?`, userID)
	return err
}

// ListMCPServers lists the global MCP servers and the user's own, global ones
// first.
func (s *Store) ListMCPServers(ctx context.Context, userID string) ([]*MCPServer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope, owner_id, name, spec, updated_by, updated_at FROM mcp_servers
		WHERE scope = 'global' OR owner_id = ? ORDER BY scope, name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*MCPServer{}
	for rows.Next() {
		var x MCPServer
		var spec string
		if err := rows.Scan(&x.Scope, &x.OwnerID, &x.Name, &spec, &x.UpdatedBy, &x.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(spec), &x.MCPSpec); err != nil {
			return nil, err
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}
