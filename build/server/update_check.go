package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The update check is opt-in: only ARTEX_UPDATE_CHECK=1 (or true/on/yes) lets
// the backend ask the public GitHub releases API for the latest ARTEX tag.
// Unset, it makes no request at all and the UI shows no banner.
const updateCheckDefaultRepo = "alex-milla/ARTEX-BT"
const updateCheckInterval = 24 * time.Hour

// updateRepoProvider is wired by New() to the configured repository. Keeping it
// a function avoids a dependency from this file to Server and lets tests pin it.
var updateRepoProvider = func() string { return updateCheckDefaultRepo }

func updateCheckEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ARTEX_UPDATE_CHECK"))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// updateCheck caches the last check (time + latest tag) in memory. A failed
// check also stamps the time, so it is not retried within the same 24 h.
type updateCheck struct {
	enabled   bool
	fetch     func(context.Context) (string, error)
	mu        sync.Mutex
	checkedAt time.Time
	tag       string
}

var updates = &updateCheck{enabled: updateCheckEnabled(), fetch: fetchLatestRelease}

// reset drops the cached check so a repository change takes effect at once.
func (u *updateCheck) reset() {
	u.mu.Lock()
	u.checkedAt = time.Time{}
	u.tag = ""
	u.mu.Unlock()
}

// newerVersion returns the latest release tag when it is newer than current,
// fetching it at most once per updateCheckInterval; "" otherwise.
func (u *updateCheck) newerVersion(ctx context.Context, now time.Time, current string) string {
	if !u.enabled {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.checkedAt.IsZero() || now.Sub(u.checkedAt) >= updateCheckInterval {
		u.checkedAt = now
		u.tag = ""
		if tag, err := u.fetch(ctx); err == nil {
			u.tag = tag
		}
	}
	if u.tag != "" && updateAvailable(current, u.tag) {
		return u.tag
	}
	return ""
}

// fetchLatestRelease sends only a generic User-Agent: no cookies, no host or
// user identifiers.
func fetchLatestRelease(ctx context.Context) (string, error) {
	repo := strings.TrimSpace(updateRepoProvider())
	if repo == "" {
		repo = updateCheckDefaultRepo
	}
	if !updateRepoRE.MatchString(repo) {
		return "", errors.New("update check: invalid repository")
	}
	checkURL := "https://api.github.com/repos/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checkURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "artex-update-check")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("update check: " + resp.Status)
	}
	var body struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	return body.TagName, nil // "" shows nothing: parseVersion rejects it
}

// versionLess reports whether a < b, comparing the numeric segments of each
// ("v2.2.0" is [2 2 0], "v0.0.15.1-BT" is [0 0 15 1]) and treating a missing
// trailing segment as zero ("2.2" == "2.2.0"). A version without a leading
// number (for example "dev") never compares as older.
func versionLess(a, b string) bool {
	pa, oka := parseVersion(a)
	pb, okb := parseVersion(b)
	if !oka || !okb {
		return false
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		x, y := 0, 0
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// updateAvailable reports whether latest is something to install over current.
// Besides versionLess it keeps a non-standard tag from leaving the Install
// button disabled: when either tag is not numeric and the tags differ, it
// offers the update. 0.0.15.1-BT over 0.0.15-BT is the regression this covers.
func updateAvailable(current, latest string) bool {
	if strings.HasPrefix(current, "dev") {
		return true
	}
	if versionLess(current, latest) {
		return true
	}
	if _, ok := parseVersion(current); !ok {
		return tagsDiffer(current, latest)
	}
	if _, ok := parseVersion(latest); !ok {
		return tagsDiffer(current, latest)
	}
	return false
}

// tagsDiffer compares tags ignoring case, surrounding space and a leading v.
func tagsDiffer(a, b string) bool {
	norm := func(s string) string {
		return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "v")
	}
	return norm(a) != norm(b)
}

// maxVersionSegments bounds a numeric version (major.minor.patch.hotfix...).
const maxVersionSegments = 6

func parseVersion(s string) ([]int, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	if len(parts) > maxVersionSegments {
		return nil, false
	}
	out := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out[i] = n
	}
	return out, true
}
