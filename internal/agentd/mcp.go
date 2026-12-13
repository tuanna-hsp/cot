package agentd

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/tuanna-hsp/cot/internal/proto"
)

var secretRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// mcpServers turns the user's MCP servers into ACP's form, with ${NAME} in env
// and header values filled in from the session's secrets. It leaves out, with
// a reason, servers that need a secret the user lacks or a transport the
// harness lacks. The values stay in memory: they go only to the harness.
func mcpServers(in []proto.MCPServer, secrets map[string]string, http bool) ([]any, []string) {
	out := []any{}
	var skipped []string
	for _, m := range in {
		var missing []string
		fill := func(kv []proto.NameValue) []map[string]string {
			list := []map[string]string{}
			for _, x := range kv {
				v := secretRef.ReplaceAllStringFunc(x.Value, func(ref string) string {
					name := secretRef.FindStringSubmatch(ref)[1]
					val, ok := secrets[name]
					if !ok {
						missing = append(missing, name)
					}
					return val
				})
				list = append(list, map[string]string{"name": x.Name, "value": v})
			}
			return list
		}
		var srv map[string]any
		switch m.Type {
		case "stdio":
			args := m.Args
			if args == nil {
				args = []string{}
			}
			srv = map[string]any{"name": m.Name, "command": m.Command, "args": args, "env": fill(m.Env)}
		case "http":
			if !http {
				skipped = append(skipped, fmt.Sprintf("%s: this agent cannot connect to MCP servers by URL", m.Name))
				continue
			}
			srv = map[string]any{"type": "http", "name": m.Name, "url": m.URL, "headers": fill(m.Headers)}
		default:
			skipped = append(skipped, fmt.Sprintf("%s: unknown type %q", m.Name, m.Type))
			continue
		}
		if len(missing) > 0 {
			skipped = append(skipped, fmt.Sprintf("%s: it needs the secret %s; add it in Settings → Secrets", m.Name, strings.Join(missing, ", ")))
			continue
		}
		out = append(out, srv)
	}
	return out, skipped
}
