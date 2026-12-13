package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"sort"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/store"
)

// zipOf zips files; a name ending in "*" is executable, one ending in "@" a
// symbolic link.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		h := &zip.FileHeader{Name: strings.TrimRight(n, "*@"), Method: zip.Deflate}
		switch {
		case strings.HasSuffix(n, "*"):
			h.SetMode(0o755)
		case strings.HasSuffix(n, "@"):
			h.SetMode(fs.ModeSymlink | 0o777)
		default:
			h.SetMode(0o644)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, files[n])
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func archiveOf(t *testing.T, x *store.Skill) map[string]string {
	t.Helper()
	out := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(x.Archive))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		mode := ""
		if h.Mode&0o100 != 0 {
			mode = "*"
		}
		out[h.Name+mode] = string(b)
	}
}

func TestReadSkillZip(t *testing.T) {
	md := "---\nname: pdf\ndescription: >\n  Fill PDF forms,\n  and read them\nlicense: MIT\nallowed-tools:\n  - Bash\n---\n\n# PDF\nRun scripts/fill.py.\n"
	for _, prefix := range []string{"", "pdf/"} {
		x, err := readSkillZip(zipOf(t, map[string]string{
			prefix + "SKILL.md":                 md,
			prefix + "scripts/fill.py*":         "print(1)",
			prefix + "forms.md":                 "Forms",
			"__MACOSX/" + prefix + "._SKILL.md": "junk",
			prefix + ".DS_Store":                "junk",
		}))
		if err != nil {
			t.Fatalf("%q: %v", prefix, err)
		}
		if x.Name != "pdf" || x.Description != "Fill PDF forms, and read them" || x.Body != "# PDF\nRun scripts/fill.py.\n" {
			t.Fatalf("%q: %+v", prefix, x)
		}
		if x.Frontmatter != "license: MIT\nallowed-tools:\n  - Bash" {
			t.Fatalf("front matter %q", x.Frontmatter)
		}
		got := archiveOf(t, x)
		if len(got) != 2 || got["scripts/fill.py*"] != "print(1)" || got["forms.md"] != "Forms" || len(x.Files) != 2 {
			t.Fatalf("files %v %v", got, x.Files)
		}
		f := skillFile(x)
		if !strings.Contains(f, "description: \"Fill PDF forms, and read them\"\nlicense: MIT\nallowed-tools:\n  - Bash\n---\n") {
			t.Fatalf("SKILL.md as written: %q", f)
		}
	}

	// The folder names a skill whose front matter does not, and values can be quoted.
	x, err := readSkillZip(zipOf(t, map[string]string{"notes/SKILL.md": "---\r\ndescription: 'Take it''s notes'\r\n---\r\nBody"}))
	if err != nil || x.Name != "notes" || x.Description != "Take it's notes" || x.Archive != nil || len(x.Files) != 0 {
		t.Fatalf("%+v %v", x, err)
	}

	for what, files := range map[string]map[string]string{
		"no SKILL.md":           {"README.md": "x"},
		"two folders":           {"a/SKILL.md": "---\ndescription: d\n---\nb", "b/x": "y"},
		"climbs out":            {"SKILL.md": "---\nname: a\ndescription: d\n---\nb", "../x": "y"},
		"absolute":              {"SKILL.md": "---\nname: a\ndescription: d\n---\nb", "/etc/x": "y"},
		"a link":                {"SKILL.md": "---\nname: a\ndescription: d\n---\nb", "x@": "/etc/passwd"},
		"no front matter":       {"SKILL.md": "# Hi"},
		"unclosed front matter": {"SKILL.md": "---\nname: a\ndescription: d\n"},
		"no description":        {"SKILL.md": "---\nname: a\n---\nb"},
		"bad name":              {"SKILL.md": "---\nname: My Skill\ndescription: d\n---\nb"},
		"no name":               {"SKILL.md": "---\ndescription: d\n---\nb"},
		"no instructions":       {"SKILL.md": "---\nname: a\ndescription: d\n---\n"},
	} {
		if _, err := readSkillZip(zipOf(t, files)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := readSkillZip([]byte("not a zip")); !errors.Is(err, ErrInvalid) {
		t.Errorf("not a zip: %v", err)
	}
	if _, err := readSkillZip(make([]byte, MaxSkillZip+1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("too big: %v", err)
	}
	// What a zip says about sizes is not trusted.
	big := zipOf(t, map[string]string{"SKILL.md": "---\nname: a\ndescription: d\n---\nb", "x": strings.Repeat("0", maxSkillUnzip+1)})
	if _, err := readSkillZip(big); !errors.Is(err, ErrInvalid) {
		t.Errorf("unzips too big: %v", err)
	}
}

func TestUploadSkill(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	z := zipOf(t, map[string]string{"SKILL.md": "---\nname: pdf\ndescription: PDFs\nlicense: MIT\n---\nUse it.", "run.sh*": "echo"})
	if _, err := e.svc.UploadSkill(ctx, e.alice, SkillUpload{Scope: "global", Archive: z}); err == nil {
		t.Fatal("a member uploaded a skill for everyone")
	}
	if _, err := e.svc.UploadSkill(ctx, e.alice, SkillUpload{Scope: "personal", Archive: z}); err != nil {
		t.Fatal(err)
	}
	// Editing the text in the form keeps the files and front matter.
	if _, err := e.svc.SetSkill(ctx, e.alice, SkillReq{Scope: "personal", Name: "pdf", Description: "PDF files", Body: "Use it well."}); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.userSkills(ctx, e.alice.ID)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	x := got[0]
	if x.Description != "PDF files" || x.Frontmatter != "license: MIT" || len(x.Files) != 1 || archiveOf(t, x)["run.sh*"] != "echo" {
		t.Fatalf("%+v", x)
	}
	// Uploading again replaces everything.
	z = zipOf(t, map[string]string{"SKILL.md": "---\nname: pdf\ndescription: PDFs\n---\nNew."})
	if _, err := e.svc.UploadSkill(ctx, e.alice, SkillUpload{Scope: "personal", Archive: z}); err != nil {
		t.Fatal(err)
	}
	got, _ = e.svc.userSkills(ctx, e.alice.ID)
	if got[0].Frontmatter != "" || len(got[0].Files) != 0 || got[0].Archive != nil {
		t.Fatalf("old files stayed: %+v", got[0])
	}
}
