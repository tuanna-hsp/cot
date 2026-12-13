package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/store"
)

func TestSkills(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	set := func(u *store.User, scope, name, desc, body string) error {
		_, err := e.svc.SetSkill(ctx, u, SkillReq{Scope: scope, Name: name, Description: desc, Body: body})
		return err
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(set(e.admin, "global", "release", "Cut a release", "Tag it."))
	must(set(e.admin, "global", "review", "Review a change", "Read the diff."))
	must(set(e.alice, "personal", "review", "Review my way", "Be brief."))
	must(set(e.bob, "personal", "notes", "Take notes", "In notes.md."))

	// Only admins change what everyone gets.
	for _, err := range []error{set(e.alice, "global", "x", "d", "b"),
		e.svc.DeleteSkill(ctx, e.alice, SkillReq{Scope: "global", Name: "release"})} {
		if !errors.Is(err, authz.ErrDenied) {
			t.Fatalf("member: %v", err)
		}
	}
	for _, n := range []string{"", "Review", "a_b", "-a", "a--b", "../x", strings.Repeat("a", 65)} {
		if err := set(e.alice, "personal", n, "d", "b"); !errors.Is(err, ErrInvalid) {
			t.Errorf("name %q: %v", n, err)
		}
	}
	for _, c := range [][2]string{{"", "b"}, {"two\nlines", "b"}, {"d", " \n"}, {"d", "a\x00b"}, {"d", strings.Repeat("x", maxSkillBody+1)}} {
		if err := set(e.alice, "personal", "x", c[0], c[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("description %q, body of %d bytes: %v", c[0], len(c[1]), err)
		}
	}

	// Alice gets the global ones with her own review in place of the shared
	// one, and never sees bob's.
	got, err := e.svc.userSkills(ctx, e.alice.ID)
	must(err)
	var names []string
	for _, k := range got {
		names = append(names, k.Scope+"/"+k.Name)
	}
	if strings.Join(names, " ") != "global/release personal/review" {
		t.Fatalf("alice gets %v", names)
	}
	list, err := e.svc.ListSkills(ctx, e.alice)
	must(err)
	for _, k := range list {
		if k.Name == "notes" {
			t.Fatal("alice sees bob's skill")
		}
	}
	// Bob cannot delete alice's: his personal scope is his own.
	if err := e.svc.DeleteSkill(ctx, e.bob, SkillReq{Scope: "personal", Name: "review"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob deleted alice's skill: %v", err)
	}
}

func TestSkillFile(t *testing.T) {
	f := skillFile(&store.Skill{Name: "release", Description: `Cut a "release": tag, notes`, Body: "Tag it.\n\n"})
	want := "---\nname: release\ndescription: \"Cut a \\\"release\\\": tag, notes\"\n---\n\nTag it.\n"
	if f != want {
		t.Fatalf("got %q", f)
	}
}

// TestInstallSkillsScript runs the script that writes skills into a sandbox.
func TestInstallSkillsScript(t *testing.T) {
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	home := t.TempDir()
	claude := filepath.Join(home, ".claude", "skills")
	codex := filepath.Join(home, "codex", "skills")    // its parent, the vault, is mounted
	missing := filepath.Join(home, "absent", "skills") // an agent whose vault is not there
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Dir(codex), 0o755))
	must(os.MkdirAll(filepath.Join(claude, "from-environment"), 0o755))
	run := func(skills ...*store.Skill) {
		t.Helper()
		cmd := exec.Command("sh", "-c", installSkillsScript, "sh", claude, codex, missing)
		cmd.Env = append(os.Environ(), "HOME="+home)
		cmd.Stdin = strings.NewReader(skillsTar(skills))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	has := func(dir, name string) bool {
		_, err := os.Stat(filepath.Join(dir, name, "SKILL.md"))
		return err == nil
	}

	run(&store.Skill{Name: "a", Description: "A", Body: "one"}, &store.Skill{Name: "b", Description: "B", Body: "two"})
	for _, d := range []string{claude, codex} {
		if !has(d, "a") || !has(d, "b") {
			t.Fatalf("%s lacks a skill", d)
		}
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("made a directory for an agent that is not there")
	}

	// a was deleted and b changed: a goes, the environment's own stays.
	run(&store.Skill{Name: "b", Description: "B", Body: "changed"})
	if has(claude, "a") || has(codex, "a") {
		t.Fatal("a deleted skill stayed")
	}
	if _, err := os.Stat(filepath.Join(claude, "from-environment")); err != nil {
		t.Fatal("removed a skill that the environment brought")
	}
	b, err := os.ReadFile(filepath.Join(codex, "b", "SKILL.md"))
	must(err)
	if !strings.Contains(string(b), "changed") {
		t.Fatalf("b was not updated: %s", b)
	}

	// No skills left: Cot's are removed.
	run()
	if has(claude, "b") {
		t.Fatal("the last skill stayed")
	}
}
