package service

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/harness"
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

// SetSkill adds or replaces a skill from the form. It keeps the files and
// front matter that an uploaded skill of that name brought. Sessions get it
// when their agent next starts.
func (s *Service) SetSkill(ctx context.Context, actor *store.User, req SkillReq) (*store.Skill, error) {
	owner, err := skillScope(actor, req.Scope)
	if err != nil {
		return nil, err
	}
	x := &store.Skill{Scope: req.Scope, OwnerID: owner, Name: req.Name, Description: strings.TrimSpace(req.Description), Body: req.Body}
	if err := checkSkill(x); err != nil {
		return nil, err
	}
	return x, s.putSkill(ctx, actor, x, true)
}

func checkSkill(x *store.Skill) error {
	switch {
	case len(x.Name) > 64 || !skillName.MatchString(x.Name):
		return invalid("a name has lowercase letters, digits and single hyphens, up to 64 characters, such as release-notes")
	case x.Description == "" || len(x.Description) > maxSkillDesc || strings.ContainsAny(x.Description, "\r\n"):
		return invalid("the description is one line of up to %d characters; it tells the agent when to use the skill", maxSkillDesc)
	case strings.TrimSpace(x.Body) == "" || len(x.Body) > maxSkillBody:
		return invalid("the instructions must be 1 character to %d KB of text", maxSkillBody>>10)
	case strings.ContainsRune(x.Body, 0) || !utf8.ValidString(x.Body) || !utf8.ValidString(x.Description):
		return invalid("a skill must be text")
	}
	return nil
}

// putSkill stores a checked skill. With keep, it takes the files and front
// matter of the one it replaces.
func (s *Service) putSkill(ctx context.Context, actor *store.User, x *store.Skill, keep bool) error {
	all, err := s.Store.ListSkills(ctx, actor.ID)
	if err != nil {
		return err
	}
	n := 0
	for _, o := range all {
		switch {
		case o.Scope != x.Scope:
		case o.Name != x.Name:
			n++
		case keep:
			x.Files, x.Archive, x.Frontmatter = o.Files, o.Archive, o.Frontmatter
		}
	}
	if n >= maxSkills {
		return invalid("there are already %d skills here; delete one first", maxSkills)
	}
	x.UpdatedBy = actor.ID
	if err := s.Store.PutSkill(ctx, x); err != nil {
		return err
	}
	s.Audit.Record(ctx, actor.ID, "skill.set", "skill", x.Scope+"/"+x.Name, map[string]any{"files": len(x.Files)})
	return nil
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
	fm := ""
	if x.Frontmatter != "" {
		fm = strings.TrimRight(x.Frontmatter, "\n") + "\n"
	}
	return "---\nname: " + x.Name + "\ndescription: " + string(desc) + "\n" + fm + "---\n\n" + strings.TrimRight(x.Body, "\n") + "\n"
}

// installSkills writes the owner's skills into the skills directory of the
// session's agent, and removes the ones Cot wrote before that are gone. Only
// that agent's: some agents also read the others' directories and would see
// each skill twice. A list in the directory says which are Cot's, so skills
// that the environment brings stay, unless one of the user's has the same
// name. A directory in a vault that is not mounted is skipped.
const installSkillsScript = `set -e
d=$1
case "$d" in
  ` + harness.AuthMountRoot + `/*) [ -d "$(dirname "$d")" ] || exit 0 ;;
esac
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
tar -x -C "$tmp"
mkdir -p "$d"
if [ -f "$d/.cot-skills" ]; then
  while read -r n; do case "$n" in ''|*/*|.*) ;; *) rm -rf "$d/$n" ;; esac; done < "$d/.cot-skills"
fi
cp -R "$tmp/." "$d/"
ls "$tmp" > "$d/.cot-skills"
`

func (s *Service) installSkills(ctx context.Context, owner *store.User, x *store.Sandbox, e *store.Session) {
	h, err := s.Harnesses.Get(e.HarnessID)
	if err != nil || h.SkillsDir == "" {
		return
	}
	skills, err := s.userSkills(ctx, owner.ID)
	if err != nil {
		s.Log.Warn("list skills", "user", owner.ID, "err", err)
		return
	}
	skills = withBuiltinSkills(skills)
	res, err := s.execAsDevWith(ctx, x, skillsTar(skills), installSkillsScript, h.SkillsDir)
	if err == nil && res.Exit == 0 {
		return
	}
	s.Log.Warn("install skills", "sandbox", x.Name, "exit", res.Exit, "stderr", strings.TrimSpace(res.Stderr), "err", err)
	s.record(ctx, e.ID, proto.KindSystemNotice, proto.TextPayload{Level: "warn",
		Text: "Your skills could not be copied into this session, so the agent does not have them. Send a message to try again; if it keeps failing, the log of cotd says why."})
}

// skillsTar is the skills, with their files, as the archive that
// installSkillsScript reads.
func skillsTar(skills []*store.Skill) string {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, k := range skills {
		f := skillFile(k)
		_ = tw.WriteHeader(&tar.Header{Name: k.Name + "/", Typeflag: tar.TypeDir, Mode: 0o755})
		_ = tw.WriteHeader(&tar.Header{Name: k.Name + "/SKILL.md", Mode: 0o644, Size: int64(len(f))})
		_, _ = tw.Write([]byte(f))
		tr := tar.NewReader(bytes.NewReader(k.Archive))
		for len(k.Archive) > 0 {
			h, err := tr.Next()
			if err != nil {
				break // io.EOF; Cot wrote the archive itself
			}
			h.Name = k.Name + "/" + h.Name
			_ = tw.WriteHeader(h)
			_, _ = io.Copy(tw, tr)
		}
	}
	_ = tw.Close()
	return buf.String()
}

// builtinSkills come with Cot. They tell agents what the session's page can
// do, which no agent knows by itself. A user's skill of the same name wins.
var builtinSkills = []*store.Skill{{
	Name:        "cot-show-images",
	Description: "Show the user an image, such as a screenshot, chart or diagram, in the Cot chat. Use when you made or found an image the user should see, or the user asks to see one.",
	Body: `The user talks to you in Cot's web page, which renders your replies as Markdown and shows images from this machine.

To show an image, save it as a PNG, JPEG, GIF or WebP file of at most 10 MB and put a Markdown image with its absolute path in your reply:

    ![Settings page in the dark theme](/tmp/screenshots/settings-dark.png)

- Use an absolute path, or one relative to the working directory. Do not use file:// URLs.
- Keep the file where it is: the page reads it every time the message is shown.
- Images from other web sites are not shown; link to them instead.
- Write a short description in the brackets, and say in text what the image shows.`,
}}

func withBuiltinSkills(skills []*store.Skill) []*store.Skill {
	have := map[string]bool{}
	for _, k := range skills {
		have[k.Name] = true
	}
	for _, k := range builtinSkills {
		if !have[k.Name] {
			skills = append(skills, k)
		}
	}
	return skills
}
