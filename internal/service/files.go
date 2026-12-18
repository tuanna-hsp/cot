package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tuanna-hsp/cot/internal/runner"
	"github.com/tuanna-hsp/cot/internal/store"
)

// MaxFile is the largest file the editor opens and saves, in bytes.
const MaxFile = 1 << 20

// File is a text file of a session. Version identifies its content; "" stands
// for a file that does not exist.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Version string `json:"version"`
}

const readFileScript = `[ -e "$1" ] || exit 3
[ -f "$1" ] || exit 4
[ "$(wc -c <"$1")" -le "$2" ] || exit 5
exec cat -- "$1"`

// MaxImage is the largest image of a session that the thread shows, in bytes.
const MaxImage = 10 << 20

// Base64, because the output of a command reaches cotd as JSON text.
const readImageScript = `[ -e "$1" ] || exit 3
[ -f "$1" ] || exit 4
[ "$(wc -c <"$1")" -le "$2" ] || exit 5
exec base64 -w0 -- "$1"`

// imageTypes are the images that browsers show and that run no scripts.
var imageTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// Saves stdin as $1 if the file still has checksum $2 ("" = does not exist).
// $3 is the checksum of the new content: a cut off transfer must not reach the
// file. Writing in place keeps the mode, links and the inode others watch.
const writeFileScript = `set -e
sum() { sha256sum | cut -d' ' -f1; }
tmp=$(mktemp); trap 'rm -f "$tmp"' EXIT
cat >"$tmp"
[ "$(sum <"$tmp")" = "$3" ] || exit 6
if [ -z "$2" ]; then
  if [ -e "$1" ] || [ -L "$1" ]; then exit 8; fi
  mkdir -p -- "$(dirname -- "$1")"
else
  [ -f "$1" ] || exit 3
  [ "$(sum <"$1")" = "$2" ] || exit 7
fi
cat -- "$tmp" >"$1"`

func version(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

// filePath makes a path absolute. It may lead anywhere: the owner can reach
// the same files in the terminal, as the same unprivileged user.
func filePath(e *store.Session, p string) (string, error) {
	if p == "" || strings.HasSuffix(p, "/") || strings.ContainsRune(p, 0) {
		return "", invalid("give the path of a file")
	}
	if !path.IsAbs(p) {
		p = path.Join(e.Cwd, p)
	}
	return path.Clean(p), nil
}

func fileErr(p string, res runner.ExecResult) error {
	msg := strings.TrimSpace(res.Stderr)
	if strings.Contains(msg, "Permission denied") {
		msg = "permission denied"
	}
	if msg == "" {
		msg = "exit code " + strconv.Itoa(res.Exit)
	}
	return invalid("%s: %s", p, msg)
}

// ReadFile returns one text file. It resumes a paused session.
func (s *Service) ReadFile(ctx context.Context, actor *store.User, id, p string) (*File, error) {
	e, x, err := s.resumed(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if p, err = filePath(e, p); err != nil {
		return nil, err
	}
	res, err := s.execAsDev(ctx, x, readFileScript, p, strconv.Itoa(MaxFile))
	if err != nil {
		return nil, err
	}
	switch res.Exit {
	case 0:
	case 3:
		return nil, fmt.Errorf("%w: there is no file %s", store.ErrNotFound, p)
	case 4:
		return nil, invalid("%s is not a file", p)
	case 5:
		return nil, invalid("%s is larger than 1 MB; open it in the terminal", p)
	default:
		return nil, fileErr(p, res)
	}
	if !utf8.ValidString(res.Stdout) || strings.ContainsRune(res.Stdout, 0) {
		return nil, invalid("%s is not a text file", p)
	}
	return &File{Path: p, Content: res.Stdout, Version: version(res.Stdout)}, nil
}

// WriteFile saves a text file and returns its new version. f.Version is the
// one the change is based on, so that work of the agent is never overwritten
// unseen. It resumes a paused session.
func (s *Service) WriteFile(ctx context.Context, actor *store.User, id string, f File) (*File, error) {
	e, x, err := s.resumed(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if f.Path, err = filePath(e, f.Path); err != nil {
		return nil, err
	}
	if len(f.Content) > MaxFile {
		return nil, invalid("files larger than 1 MB cannot be saved here; use the terminal")
	}
	next := version(f.Content)
	res, err := s.execAsDevWith(ctx, x, f.Content, writeFileScript, f.Path, f.Version, next)
	if err != nil {
		return nil, err
	}
	switch res.Exit {
	case 0:
	case 3:
		return nil, fmt.Errorf("%w: %s was deleted since you opened it", store.ErrConflict, f.Path)
	case 7:
		return nil, fmt.Errorf("%w: %s changed since you opened it", store.ErrConflict, f.Path)
	case 8:
		return nil, fmt.Errorf("%w: %s exists already", store.ErrConflict, f.Path)
	default:
		return nil, fileErr(f.Path, res)
	}
	go s.refreshTotals(id)
	return &File{Path: f.Path, Version: next}, nil
}

// ReadImage returns an image file of a session, so that the thread can show
// one the agent points to. Its type comes from its content, not its name. It
// resumes a paused session.
func (s *Service) ReadImage(ctx context.Context, actor *store.User, id, p string) (store.Image, error) {
	e, x, err := s.resumed(ctx, actor, id)
	if err != nil {
		return store.Image{}, err
	}
	if p, err = filePath(e, p); err != nil {
		return store.Image{}, err
	}
	res, err := s.execAsDev(ctx, x, readImageScript, p, strconv.Itoa(MaxImage))
	if err != nil {
		return store.Image{}, err
	}
	switch res.Exit {
	case 0:
	case 3:
		return store.Image{}, fmt.Errorf("%w: there is no file %s", store.ErrNotFound, p)
	case 4:
		return store.Image{}, invalid("%s is not a file", p)
	case 5:
		return store.Image{}, invalid("%s is larger than 10 MB; open it in the terminal", p)
	default:
		return store.Image{}, fileErr(p, res)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
	if err != nil {
		return store.Image{}, fmt.Errorf("read %s: %w", p, err)
	}
	mime := http.DetectContentType(data)
	if !imageTypes[mime] {
		return store.Image{}, invalid("%s is not a PNG, JPEG, GIF or WebP image", p)
	}
	return store.Image{MimeType: mime, Data: data}, nil
}
