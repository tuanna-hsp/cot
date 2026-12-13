package service

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/proto"
	"github.com/tuanna-hsp/cot/internal/store"
)

// Skills are playbooks that agents load when a task calls for one. Global
// ones are for everyone and only admins change them; each user also has their
// own, which replace a global one of the same name. Cot writes them into a
// sandbox each time its agent starts.

const (
	maxSkillBody = 64 << 10
	maxSkillDesc = 1024
	maxSkills    = 100 // per scope
)

// The agents' own rule for names, which also keeps them safe as paths.
var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// SkillReq names a skill, and its content when setting one.
type SkillReq struct {
	Scope       string `json:"scope"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

// ListSkills lists the global skills and the actor's own.
func (s *Service) ListSkills(ctx context.Context, actor *store.User) ([]*store.Skill, error) {
	if err := authz.Can(actor, authz.ReadShared, authz.Resource{}); err != nil {
		return nil, err
	}
	return s.Store.ListSkills(ctx, actor.ID)
}

// skillScope checks that the actor may change skills there, and returns the
// owner id that the scope stores.
func skillScope(actor *store.User, scope string) (string, error) {
	switch scope {
	case store.SkillPersonal:
		if actor == nil {
			return "", authz.Can(nil, authz.CredentialsManage, authz.Resource{})
		}
		return actor.ID, authz.Can(actor, authz.CredentialsManage, authz.Resource{Owner: actor.ID})
	case store.SkillGlobal:
		return "", authz.Can(actor, authz.SkillsShared, authz.Resource{})
	}
	return "", invalid("a skill is %s or %s", store.SkillGlobal, store.SkillPersonal)
}

// SetSkill adds or replaces a skill. Sessions get it when their agent next
// starts.
func (s *Service) SetSkill(ctx context.Context, actor *store.User, req SkillReq) (*store.Skill, error) {
	owner, err := skillScope(actor, req.Scope)
	if err != nil {
		return nil, err
	}
	req.Description = strings.TrimSpace(req.Description)
	switch {
	case len(req.Name) > 64 || !skillName.MatchString(req.Name):
		return nil, invalid("a name has lowercase letters, digits and single hyphens, up to 64 characters, such as release-notes")
	case req.Description == "" || len(req.Description) > maxSkillDesc || strings.ContainsAny(req.Description, "\r\n"):
		return nil, invalid("the description is one line of up to %d characters; it tells the agent when to use the skill", maxSkillDesc)
	case strings.TrimSpace(req.Body) == "" || len(req.Body) > maxSkillBody:
		return nil, invalid("the instructions must be 1 character to %d KB of text", maxSkillBody>>10)
	case strings.ContainsRune(req.Body, 0) || !utf8.ValidString(req.Body) || !utf8.ValidString(req.Description):
		return nil, invalid("a skill must be text")
	}
	all, err := s.Store.ListSkills(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, x := range all {
		if x.Scope == req.Scope && x.Name != req.Name {
			n++
		}
	}
	if n >= maxSkills {
		return nil, invalid("there are already %d skills here; delete one first", maxSkills)
	}
	x := &store.Skill{Scope: req.Scope, OwnerID: owner, Name: req.Name, Description: req.Description, Body: req.Body, UpdatedBy: actor.ID}
	if err := s.Store.PutSkill(ctx, x); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, actor.ID, "skill.set", "skill", req.Scope+"/"+req.Name, nil)
	return x, nil
}

// DeleteSkill removes a skill.
func (s *Service) DeleteSkill(ctx context.Context, actor *store.User, req SkillReq) error {
	owner, err := skillScope(actor, req.Scope)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteSkill(ctx, req.Scope, owner, req.Name); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "skill.delete", "skill", req.Scope+"/"+req.Name, nil)
	return nil
}

// userSkills is what a user's sessions get: the global skills, with their own
// in place of any of the same name.
func (s *Service) userSkills(ctx context.Context, userID string) ([]*store.Skill, error) {
	all, err := s.Store.ListSkills(ctx, userID)
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	var out []*store.Skill
	for _, x := range all {
		if i, ok := at[x.Name]; ok {
			if x.Scope == store.SkillPersonal {
				out[i] = x
			}
			continue
		}
		at[x.Name] = len(out)
		out = append(out, x)
	}
	return out, nil
}

// skillFile is a skill as the agents read it.
func skillFile(x *store.Skill) string {
	desc, _ := json.Marshal(x.Description) // a JSON string is a YAML string
	return "---\nname: " + x.Name + "\ndescription: " + string(desc) + "\n---\n\n" + strings.TrimRight(x.Body, "\n") + "\n"
}

// installSkills writes the owner's skills into every skills directory of the
// sandbox's agents and removes the ones Cot wrote before that are gone. A list
// in each directory says which are Cot's, so skills that the environment
// brings stay, unless one of the user's has the same name.
const installSkillsScript = `set -e
mkdir -p "$HOME/.claude"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tar -x -C "$tmp"
for d in "$@"; do
  [ -d "$(dirname "$d")" ] || continue
  mkdir -p "$d"
  if [ -f "$d/.cot-skills" ]; then
    while read -r n; do case "$n" in ''|*/*|.*) ;; *) rm -rf "$d/$n" ;; esac; done < "$d/.cot-skills"
  fi
  cp -R "$tmp/." "$d/"
  ls "$tmp" > "$d/.cot-skills"
done
`

func (s *Service) installSkills(ctx context.Context, owner *store.User, x *store.Sandbox, sessionID string) {
	skills, err := s.userSkills(ctx, owner.ID)
	if err != nil {
		s.Log.Warn("list skills", "user", owner.ID, "err", err)
		return
	}
	var dirs []string
	for _, h := range s.Harnesses.List() {
		if h.SkillsDir != "" {
			dirs = append(dirs, h.SkillsDir)
		}
	}
	if len(dirs) == 0 {
		return
	}
	res, err := s.execAsDevWith(ctx, x, skillsTar(skills), installSkillsScript, dirs...)
	if err == nil && res.Exit == 0 {
		return
	}
	s.Log.Warn("install skills", "sandbox", x.Name, "exit", res.Exit, "stderr", strings.TrimSpace(res.Stderr), "err", err)
	s.record(ctx, sessionID, proto.KindSystemNotice, proto.TextPayload{Level: "warn",
		Text: "Your skills could not be copied into this session, so the agent does not have them. Send a message to try again; if it keeps failing, the log of cotd says why."})
}

// skillsTar is the skills as the archive that installSkillsScript reads.
func skillsTar(skills []*store.Skill) string {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, k := range skills {
		f := skillFile(k)
		_ = tw.WriteHeader(&tar.Header{Name: k.Name + "/", Typeflag: tar.TypeDir, Mode: 0o755})
		_ = tw.WriteHeader(&tar.Header{Name: k.Name + "/SKILL.md", Mode: 0o644, Size: int64(len(f))})
		_, _ = tw.Write([]byte(f))
	}
	_ = tw.Close()
	return buf.String()
}
