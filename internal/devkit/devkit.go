// Package devkit lists and downloads Aither development kits published
// to GitHub Packages for pull requests. A devkit version names its
// pull request and commit, and every download is checksum verified
// before it is installed on disk.
package devkit

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultOwner is the GitHub account that owns Aither and its
	// GitHub Packages namespace.
	DefaultOwner = "watashi-00"
	// DefaultRepository is the repository pull requests and devkit
	// packages belong to.
	DefaultRepository = "Aither"
)

// CatalogEntry is one downloadable devkit kind.
type CatalogEntry struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Platform    string `json:"platform,omitempty"`
	PackageType string `json:"package_type"`
	PackageName string `json:"package_name"`
	GroupID     string `json:"group_id,omitempty"`
	ArtifactID  string `json:"artifact_id,omitempty"`
}

// Catalog is the devkit set a pull request can publish. JavaScript
// native bundles are npm packages, one per platform. The Java devkit
// is one Maven artifact carrying every native platform.
func Catalog() []CatalogEntry {
	entries := make([]CatalogEntry, 0, 5)
	for _, platform := range []string{"linux-x64", "linux-arm64", "win32-x64", "darwin-arm64"} {
		entries = append(entries, CatalogEntry{
			ID:          "js-" + platform,
			Kind:        "js",
			Platform:    platform,
			PackageType: "npm",
			PackageName: "@watashi-00/aither-devkit-js-" + platform,
		})
	}
	entries = append(entries, CatalogEntry{
		ID:          "java",
		Kind:        "java",
		PackageType: "maven",
		PackageName: "io.github.watashi-00:aither-devkit-java",
		GroupID:     "io.github.watashi-00",
		ArtifactID:  "aither-devkit-java",
	})
	return entries
}

// PullRequest is the pull request a devkit version was built from.
type PullRequest struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	Author    string     `json:"author"`
	URL       string     `json:"url"`
	HeadSHA   string     `json:"head_sha"`
	HeadRef   string     `json:"head_ref"`
	UpdatedAt time.Time  `json:"updated_at"`
	MergedAt  *time.Time `json:"merged_at,omitempty"`
}

// Entry is one published devkit version joined with its pull request.
type Entry struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Platform    string    `json:"platform,omitempty"`
	PackageType string    `json:"package_type"`
	PackageName string    `json:"package_name"`
	Version     string    `json:"version"`
	BaseVersion string    `json:"base_version"`
	PRNumber    int       `json:"pr_number"`
	Commit      string    `json:"commit"`
	Author      string    `json:"author,omitempty"`
	PRTitle     string    `json:"pr_title,omitempty"`
	PRState     string    `json:"pr_state,omitempty"`
	PRURL       string    `json:"pr_url,omitempty"`
	HeadCommit  string    `json:"head_commit,omitempty"`
	Current     bool      `json:"current"`
	PublishedAt time.Time `json:"published_at"`
	PackageURL  string    `json:"package_url,omitempty"`
	Integrity   string    `json:"integrity,omitempty"`

	downloadURL string
	catalog     CatalogEntry
}

// Filter narrows a devkit listing. Version matches a substring of the
// full package version, so a base release, a pull request marker, or a
// commit prefix all work.
type Filter struct {
	PR      int
	Version string
	Query   string
	State   string
	Limit   int
}

// Result is one devkit listing. Warnings name package namespaces that
// do not exist yet instead of failing the whole listing.
type Result struct {
	Entries      []Entry       `json:"entries"`
	PullRequests []PullRequest `json:"pull_requests,omitempty"`
	Warnings     []string      `json:"warnings,omitempty"`
}

// Metadata is embedded in every devkit package by the publisher and
// verified against the selected version before installation.
type Metadata struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Platform    string `json:"platform,omitempty"`
	BaseVersion string `json:"base_version"`
	PRNumber    int    `json:"pr_number"`
	Commit      string `json:"commit"`
	Author      string `json:"author"`
}

var versionPattern = regexp.MustCompile(
	`^([0-9]+\.[0-9]+\.[0-9]+)-pr\.([0-9]+)\.([0-9a-fA-F]{7,40})$`)

// ParseVersion parses a devkit package version such as
// 0.7.0-pr.270.abcdef0 into base version, pull request, and commit.
func ParseVersion(version string) (base string, pr int, commit string, ok bool) {
	match := versionPattern.FindStringSubmatch(strings.TrimSpace(version))
	if match == nil {
		return "", 0, "", false
	}
	pr, err := strconv.Atoi(match[2])
	if err != nil || pr <= 0 {
		return "", 0, "", false
	}
	return match[1], pr, strings.ToLower(match[3]), true
}

func (f Filter) matches(entry Entry) bool {
	if f.PR > 0 && entry.PRNumber != f.PR {
		return false
	}
	switch f.State {
	case "", "all":
	case "open":
		if entry.PRState != "open" {
			return false
		}
	case "closed":
		if entry.PRState != "closed" && entry.PRState != "merged" {
			return false
		}
	default:
		return false
	}
	if f.Version != "" && !strings.Contains(entry.Version, f.Version) {
		return false
	}
	if f.Query != "" {
		haystack := strings.ToLower(strings.Join([]string{
			entry.ID, entry.Version, entry.Author, entry.PRTitle,
			strconv.Itoa(entry.PRNumber), entry.Commit,
		}, " "))
		if !strings.Contains(haystack, strings.ToLower(f.Query)) {
			return false
		}
	}
	return true
}

func sortEntries(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].PRNumber != entries[j].PRNumber {
			return entries[i].PRNumber > entries[j].PRNumber
		}
		if !entries[i].PublishedAt.Equal(entries[j].PublishedAt) {
			return entries[i].PublishedAt.After(entries[j].PublishedAt)
		}
		return entries[i].ID < entries[j].ID
	})
}

// SelectLatest returns the newest entry per devkit id from a filtered
// listing, in catalog order. It backs downloading one devkit or all
// devkits for a selected pull request and version.
func SelectLatest(entries []Entry, ids []string) ([]Entry, error) {
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	known := map[string]bool{}
	for _, catalog := range Catalog() {
		known[catalog.ID] = true
	}
	for id := range wanted {
		if !known[id] {
			return nil, fmt.Errorf("unknown devkit %q", id)
		}
	}
	sorted := append([]Entry(nil), entries...)
	// Newest means most recently published for each devkit, not the
	// highest pull request number in a broad selection.
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].PublishedAt.Equal(sorted[j].PublishedAt) {
			return sorted[i].PublishedAt.After(sorted[j].PublishedAt)
		}
		if sorted[i].PRNumber != sorted[j].PRNumber {
			return sorted[i].PRNumber > sorted[j].PRNumber
		}
		return sorted[i].Version > sorted[j].Version
	})
	selected := map[string]Entry{}
	for _, entry := range sorted {
		if len(wanted) > 0 && !wanted[entry.ID] {
			continue
		}
		if _, exists := selected[entry.ID]; !exists {
			selected[entry.ID] = entry
		}
	}
	var out []Entry
	for _, catalog := range Catalog() {
		if entry, ok := selected[catalog.ID]; ok {
			out = append(out, entry)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no published devkit matches the selection")
	}
	for id := range wanted {
		if _, ok := selected[id]; !ok {
			return nil, fmt.Errorf("devkit %s is not published for the selection", id)
		}
	}
	return out, nil
}
