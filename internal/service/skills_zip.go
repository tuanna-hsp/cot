package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/store"
)

// A skill can bring files beside SKILL.md, such as scripts, references and
// templates. Those come as a zip, the form that the agents' own skills are
// shared in.

const (
	MaxSkillZip    = 10 << 20 // as uploaded
	maxSkillFiles  = 500
	maxSkillUnzip  = 20 << 20 // all files together
	maxSkillPath   = 200
	skillEntryName = "SKILL.md"
)

// SkillUpload is a zipped skill for a scope.
type SkillUpload struct {
	Scope   string `json:"scope"`
	Archive []byte `json:"archive"` // base64 in JSON
}

// UploadSkill adds or replaces a skill, files and all, from a zip with
// SKILL.md at its top or in its one folder.
func (s *Service) UploadSkill(ctx context.Context, actor *store.User, req SkillUpload) (*store.Skill, error) {
	owner, err := skillScope(actor, req.Scope)
	if err != nil {
		return nil, err
	}
	x, err := readSkillZip(req.Archive)
	if err != nil {
		return nil, err
	}
	x.Scope, x.OwnerID = req.Scope, owner
	return x, s.putSkill(ctx, actor, x, false)
}

type zipFile struct {
	path string
	f    *zip.File
}

// readSkillZip checks a zipped skill and turns it into a skill whose Archive
// holds the files beside SKILL.md.
func readSkillZip(b []byte) (*store.Skill, error) {
	if len(b) == 0 {
		return nil, invalid("choose a .zip file with a SKILL.md in it")
	}
	if len(b) > MaxSkillZip {
		return nil, invalid("the zip is larger than %d MB; leave out what the agent does not need", MaxSkillZip>>20)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, invalid("that is not a zip file: %v", err)
	}
	var files []zipFile
	var total uint64
	for _, f := range zr.File {
		p := strings.ReplaceAll(f.Name, `\`, "/") // some Windows tools
		if strings.HasPrefix(p, "__MACOSX/") || path.Base(p) == ".DS_Store" || strings.HasSuffix(p, "/") {
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, invalid("%s is a link or a special file; a skill can only have regular files", p)
		}
		if err := checkSkillPath(p); err != nil {
			return nil, err
		}
		total += f.UncompressedSize64
		if len(files) >= maxSkillFiles || total > maxSkillUnzip {
			return nil, invalid("a skill has at most %d files and %d MB unzipped", maxSkillFiles, maxSkillUnzip>>20)
		}
		files = append(files, zipFile{p, f})
	}

	// SKILL.md is at the top, or in a folder that holds everything.
	prefix := ""
	if !hasPath(files, skillEntryName) {
		if len(files) > 0 {
			if i := strings.IndexByte(files[0].path, '/'); i > 0 {
				prefix = files[0].path[:i+1]
			}
		}
		for _, f := range files {
			if prefix == "" || !strings.HasPrefix(f.path, prefix) {
				return nil, invalid("the zip needs a %s at its top, or in a folder that holds all of its files", skillEntryName)
			}
		}
		if !hasPath(files, prefix+skillEntryName) {
			return nil, invalid("the zip needs a %s at its top, or in a folder that holds all of its files", skillEntryName)
		}
	}

	x := &store.Skill{Files: []store.SkillFile{}}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, zf := range files {
		rel := strings.TrimPrefix(zf.path, prefix)
		data, err := readZipFile(zf.f, maxSkillUnzip)
		if err != nil {
			return nil, invalid("%s could not be unzipped: %v", zf.path, err)
		}
		if rel == skillEntryName {
			if err := parseSkillMD(x, string(data), strings.TrimSuffix(prefix, "/")); err != nil {
				return nil, err
			}
			continue
		}
		mode := int64(0o644)
		if zf.f.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: rel, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
		x.Files = append(x.Files, store.SkillFile{Path: rel, Size: int64(len(data))})
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if len(x.Files) > 0 {
		x.Archive = buf.Bytes()
	}
	return x, checkSkill(x)
}

func hasPath(files []zipFile, p string) bool {
	for _, f := range files {
		if f.path == p {
			return true
		}
	}
	return false
}

func checkSkillPath(p string) error {
	bad := len(p) > maxSkillPath || !utf8.ValidString(p) || strings.HasPrefix(p, "/")
	for _, part := range strings.Split(p, "/") {
		bad = bad || part == "" || part == "." || part == ".."
	}
	for _, r := range p {
		bad = bad || unicode.IsControl(r)
	}
	if bad {
		return invalid("the zip has a file with a path that cannot be used: %q", p)
	}
	return nil
}

// readZipFile reads at most limit bytes, whatever the zip says its size is.
func readZipFile(f *zip.File, limit int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("larger than %d MB", limit>>20)
	}
	return b, err
}

var frontKey = regexp.MustCompile(`^([A-Za-z0-9_-]+):[ \t]*(.*)$`)

// parseSkillMD reads SKILL.md's front matter and instructions. Name and
// description are what Cot needs; it keeps the other keys as written. The name
// defaults to the folder's.
func parseSkillMD(x *store.Skill, text, folder string) error {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return invalid("%s must start with front matter: a line ---, then name: and description:, then ---", skillEntryName)
	}
	front, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		if front, ok = strings.CutSuffix(rest, "\n---"); !ok {
			return invalid("the front matter of %s has no closing --- line", skillEntryName)
		}
	}
	x.Body = strings.TrimLeft(body, "\n")

	// Each key is a line at the left edge; indented lines continue it.
	type entry struct {
		key   string
		lines []string
	}
	var entries []*entry
	for _, line := range strings.Split(front, "\n") {
		if m := frontKey.FindStringSubmatch(line); m != nil {
			entries = append(entries, &entry{key: m[1], lines: []string{line}})
		} else if len(entries) > 0 {
			entries[len(entries)-1].lines = append(entries[len(entries)-1].lines, line)
		} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "#") {
			return invalid("the front matter of %s cannot be read at %q", skillEntryName, line)
		}
	}
	var other []string
	name := folder
	for _, e := range entries {
		switch e.key {
		case "name":
			name = scalar(e.lines)
		case "description":
			x.Description = scalar(e.lines)
		default:
			other = append(other, e.lines...)
		}
	}
	x.Name = name
	x.Frontmatter = strings.TrimRight(strings.Join(other, "\n"), "\n")
	if x.Description == "" {
		return invalid("%s needs a description: line that tells the agent when to use the skill", skillEntryName)
	}
	return nil
}

// scalar reads a YAML string value as one line: plain, quoted or folded.
func scalar(lines []string) string {
	v := strings.TrimSpace(frontKey.FindStringSubmatch(lines[0])[2])
	var more []string
	for _, l := range lines[1:] {
		if t := strings.TrimSpace(l); t != "" {
			more = append(more, t)
		}
	}
	if v != "" && strings.ContainsAny(v[:1], ">|") {
		return strings.Join(more, " ")
	}
	v = strings.Join(append([]string{v}, more...), " ")
	switch {
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		var s string
		if json.Unmarshal([]byte(v), &s) == nil {
			return s
		}
		return v[1 : len(v)-1]
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}
