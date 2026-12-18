package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	pngenc "image/png"
	"strings"
	"testing"

	"github.com/tuanna-hsp/cot/internal/store"
)

func TestEditFiles(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	s := g.start(StartSessionReq{Title: "Edit", Repos: []RepoPick{{Repo: "acme/app"}}})
	s = waitStatus(t, g.env, s.ID, store.SessionIdle)
	write := func(p, content, version string) (*File, error) {
		return g.svc.WriteFile(ctx, g.alice, s.ID, File{Path: p, Content: content, Version: version})
	}

	// A new file, with a name and content a shell could trip over.
	name, text := `a dir/it's $(new) -n.txt`, "one\r\n$(two) `three`\n\ttab, ünï, no newline"
	f, err := write(name, text, "")
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != "/home/dev/app/"+name {
		t.Fatalf("path: %s", f.Path)
	}
	got, err := g.svc.ReadFile(ctx, g.alice, s.ID, name)
	if err != nil || got.Content != text || got.Version != f.Version {
		t.Fatalf("read back: %+v %v", got, err)
	}
	if _, err := write(name, "x", ""); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("creating over an existing file: %v", err)
	}

	// Saving keeps the mode and follows links.
	g.sh(`printf 'echo 1\n' >run.sh; chmod 755 run.sh; ln -s run.sh link.sh`, "app")
	f, err = g.svc.ReadFile(ctx, g.alice, s.ID, "link.sh")
	if err != nil {
		t.Fatal(err)
	}
	next, err := write("link.sh", "echo 2\n", f.Version)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.sh(`./run.sh; [ -L link.sh ] && echo link`, "app"); got != "2\nlink" {
		t.Fatalf("after saving: %q", got)
	}

	// The agent changed or deleted it meanwhile: nothing is lost.
	g.sh(`echo 'echo agent' >run.sh`, "app")
	if _, err := write("run.sh", "mine", next.Version); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("overwrote a newer file: %v", err)
	}
	if got := g.sh(`./run.sh`, "app"); got != "agent" {
		t.Fatalf("the newer file is gone: %q", got)
	}
	g.sh(`rm run.sh`, "app")
	if _, err := write("run.sh", "mine", next.Version); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a deleted file came back: %v", err)
	}

	g.sh(`printf 'a\0b' >bin; head -c 1048577 /dev/zero | tr '\0' x >big; printf '\377\376' >latin`, "app")
	for p, want := range map[string]string{"bin": "not a text file", "latin": "not a text file", "big": "larger than", "a dir": "not a file", "": "path", "a dir/": "path"} {
		if _, err := g.svc.ReadFile(ctx, g.alice, s.ID, p); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", p, err)
		}
	}
	if _, err := g.svc.ReadFile(ctx, g.alice, s.ID, "none"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing file: %v", err)
	}
	if _, err := write("big", strings.Repeat("x", MaxFile+1), ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("too large: %v", err)
	}

	// Others do not learn that the session exists.
	for _, u := range []*store.User{g.bob, g.admin} {
		if _, err := g.svc.ReadFile(ctx, u, s.ID, name); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s reads: %v", u.ID, err)
		}
		if _, err := g.svc.WriteFile(ctx, u, s.ID, File{Path: "x"}); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s writes: %v", u.ID, err)
		}
	}
}

func TestReadImage(t *testing.T) {
	g := newGitEnv(t)
	ctx := context.Background()
	s := g.start(StartSessionReq{Title: "Images", Repos: []RepoPick{{Repo: "acme/app"}}})
	s = waitStatus(t, g.env, s.ID, store.SessionIdle)

	var png bytes.Buffer
	if err := pngenc.Encode(&png, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	// Every byte value must survive the trip, and the name does not matter.
	g.sh(`mkdir -p shots && printf '%s' '`+base64.StdEncoding.EncodeToString(png.Bytes())+`' | base64 -d >"shots/it's a.png" && cp "shots/it's a.png" shots/renamed.txt`, "app")
	for _, p := range []string{"shots/it's a.png", "/home/dev/app/shots/renamed.txt"} {
		i, err := g.svc.ReadImage(ctx, g.alice, s.ID, p)
		if err != nil || i.MimeType != "image/png" || !bytes.Equal(i.Data, png.Bytes()) {
			t.Fatalf("%s: %s %d bytes, %v", p, i.MimeType, len(i.Data), err)
		}
	}

	g.sh(`printf '<svg xmlns="http://www.w3.org/2000/svg"/>' >a.svg; printf '<html><script>x</script>' >fake.png; head -c 10485761 /dev/zero >big.png`, "app")
	for p, want := range map[string]string{"a.svg": "not a PNG", "fake.png": "not a PNG", "big.png": "larger than", "shots": "not a file", "": "path"} {
		if _, err := g.svc.ReadImage(ctx, g.alice, s.ID, p); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", p, err)
		}
	}
	if _, err := g.svc.ReadImage(ctx, g.alice, s.ID, "none.png"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing file: %v", err)
	}
	for _, u := range []*store.User{g.bob, g.admin} {
		if _, err := g.svc.ReadImage(ctx, u, s.ID, "shots/renamed.txt"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s reads: %v", u.ID, err)
		}
	}
}

func TestBuiltinSkills(t *testing.T) {
	mine := &store.Skill{Name: "cot-show-images", Body: "mine"}
	got := withBuiltinSkills([]*store.Skill{mine})
	if len(got) != 1 || got[0] != mine {
		t.Fatalf("a user's skill must win over the built-in one: %v", got)
	}
	got = withBuiltinSkills(nil)
	if len(got) != 1 || !strings.Contains(got[0].Body, "![") {
		t.Fatalf("built-in skills: %v", got)
	}
}
