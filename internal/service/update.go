package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tuanna-hsp/cot/internal/authz"
	"github.com/tuanna-hsp/cot/internal/store"
)

// ReleaseRepo is the GitHub repository that Cot's releases come from.
const ReleaseRepo = "tuanna-hsp/cot"

// ReleaseVersion matches the version of a release, such as v0.2.0.
var ReleaseVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// UpdateStatus says whether a newer release of Cot is out, and whether this
// cotd can install it itself.
type UpdateStatus struct {
	Version   string `json:"version"`
	Latest    string `json:"latest,omitempty"`
	URL       string `json:"url,omitempty"` // the latest release's page
	Available bool   `json:"available"`
	// CanUpdate: cotd runs the installer itself. Otherwise Command, on the box.
	CanUpdate bool   `json:"can_update"`
	Command   string `json:"command,omitempty"`
	Updating  string `json:"updating,omitempty"` // the version being installed
	Error     string `json:"error,omitempty"`
}

// updates caches the latest release, so that opening Settings does not ask
// GitHub each time.
type updates struct {
	mu       sync.Mutex
	latest   string
	url      string
	checked  time.Time
	updating string
	since    time.Time
}

const updateCheckEvery = time.Hour

func (s *Service) releasesAPI() string {
	if s.ReleasesAPI != "" {
		return strings.TrimSuffix(s.ReleasesAPI, "/")
	}
	return "https://api.github.com"
}

// UpdateCommand updates Cot on its box by hand.
func UpdateCommand(version string) string {
	return "curl -fsSL https://github.com/" + ReleaseRepo + "/releases/download/" + version + "/install.sh | sudo bash -s -- --yes --version " + version
}

// GetUpdate returns whether a newer release is out (admin only). check asks
// GitHub now rather than using the last answer.
func (s *Service) GetUpdate(ctx context.Context, actor *store.User, check bool) (*UpdateStatus, error) {
	if err := authz.Can(actor, authz.SystemUpdate, authz.Resource{}); err != nil {
		return nil, err
	}
	st := &UpdateStatus{Version: s.Version}
	if !ReleaseVersion.MatchString(s.Version) {
		return st, nil // built from source: git updates it
	}
	u := &s.updates
	u.mu.Lock()
	stale := check || u.latest == "" || time.Since(u.checked) > updateCheckEvery
	u.mu.Unlock()
	if stale {
		latest, url, err := s.latestRelease(ctx)
		if err != nil {
			st.Error = "Cot could not check for a new version: " + err.Error()
		} else {
			u.mu.Lock()
			u.latest, u.url, u.checked = latest, url, time.Now()
			u.mu.Unlock()
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	st.Latest, st.URL = u.latest, u.url
	st.Available = st.Latest != "" && newer(st.Latest, s.Version)
	st.CanUpdate = s.Updater != nil
	if st.Available && !st.CanUpdate {
		st.Command = UpdateCommand(st.Latest)
	}
	// An update that did not restart cotd within a few minutes failed.
	if u.updating != "" && u.updating != s.Version && time.Since(u.since) < 10*time.Minute {
		st.Updating = u.updating
	}
	return st, nil
}

// StartUpdate installs the latest release on this box (admin only). The
// installer restarts cotd when it is done.
func (s *Service) StartUpdate(ctx context.Context, actor *store.User) (*UpdateStatus, error) {
	st, err := s.GetUpdate(ctx, actor, true)
	if err != nil {
		return nil, err
	}
	switch {
	case st.Error != "":
		return nil, invalid("%s", st.Error)
	case !st.Available:
		return nil, invalid("Cot %s is the latest version", s.Version)
	case !st.CanUpdate:
		return nil, invalid("this cotd cannot update itself; on its machine, run: %s", st.Command)
	case st.Updating != "":
		return st, nil
	}
	if err := s.Updater(context.WithoutCancel(ctx), st.Latest); err != nil {
		return nil, fmt.Errorf("start the update to %s: %w", st.Latest, err)
	}
	s.Audit.Record(ctx, actor.ID, "system.update", "system", "cotd", map[string]any{"from": s.Version, "to": st.Latest})
	s.updates.mu.Lock()
	s.updates.updating, s.updates.since = st.Latest, time.Now()
	s.updates.mu.Unlock()
	st.Updating = st.Latest
	return st, nil
}

func (s *Service) latestRelease(ctx context.Context) (version, url string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.releasesAPI()+"/repos/"+ReleaseRepo+"/releases/latest", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("cannot reach GitHub (%v)", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub answered %s", res.Status)
	}
	var r struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&r); err != nil {
		return "", "", fmt.Errorf("GitHub's answer cannot be read")
	}
	if !ReleaseVersion.MatchString(r.TagName) {
		return "", "", fmt.Errorf("the latest release has no version, but %q", r.TagName)
	}
	return r.TagName, r.HTMLURL, nil
}

// newer reports whether release a is newer than b; both are like v1.2.3.
func newer(a, b string) bool {
	pa, pb := strings.Split(a[1:], "."), strings.Split(b[1:], ".")
	for i := range 3 {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}
