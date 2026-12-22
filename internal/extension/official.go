package extension

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultOfficialBaseURL is the raw content root of the official
// extension repository. The index lives at <base>/index.json and each
// indexed file at <base>/<file path>.
const DefaultOfficialBaseURL = "https://raw.githubusercontent.com/watashi-00/aither-extensions/main"

// OfficialBaseURLEnv overrides DefaultOfficialBaseURL when set. It
// exists so tests and mirrors can point the CLI at another index
// without rebuilding.
const OfficialBaseURLEnv = "AITHER_EXTENSIONS_BASE_URL"

const (
	maxOfficialIndexBytes = 4 << 20
	maxOfficialFileBytes  = 16 << 20
)

// OfficialFile is one file of an official extension, addressed by its
// path inside the official repository and pinned by SHA-256.
type OfficialFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// OfficialEntry is one extension in the official index. Name is the
// short name users type; Package is the full manifest name.
type OfficialEntry struct {
	Name          string         `json:"name"`
	Package       string         `json:"package"`
	Version       string         `json:"version"`
	AitherVersion string         `json:"aither_version"`
	Compatibility int            `json:"compatibility"`
	Path          string         `json:"path"`
	Files         []OfficialFile `json:"files"`
}

// OfficialIndex is the index.json document at the repository root.
type OfficialIndex struct {
	Entries []OfficialEntry `json:"entries"`
}

// UnmarshalJSON accepts the documented {"entries": [...]} document
// and, defensively, a bare entry array.
func (index *OfficialIndex) UnmarshalJSON(content []byte) error {
	trimmed := strings.TrimSpace(string(content))
	if strings.HasPrefix(trimmed, "[") {
		var entries []OfficialEntry
		if err := json.Unmarshal(content, &entries); err != nil {
			return err
		}
		index.Entries = entries
		return nil
	}
	type plain OfficialIndex
	return json.Unmarshal(content, (*plain)(index))
}

// OfficialClient reads the official extension index and its files.
type OfficialClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewOfficialClient returns a client for baseURL. An empty baseURL
// resolves from OfficialBaseURLEnv, then DefaultOfficialBaseURL.
func NewOfficialClient(baseURL string) *OfficialClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = os.Getenv(OfficialBaseURLEnv)
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultOfficialBaseURL
	}
	return &OfficialClient{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTPClient: &http.Client{Timeout: 60 * time.Second},
	}
}

// List fetches and decodes the official index, sorted by short name.
func (c *OfficialClient) List(ctx context.Context) (OfficialIndex, error) {
	content, err := c.fetch(ctx, "index.json", maxOfficialIndexBytes)
	if err != nil {
		return OfficialIndex{}, fmt.Errorf("read official extension index: %w", err)
	}
	var index OfficialIndex
	if err := json.Unmarshal(content, &index); err != nil {
		return OfficialIndex{}, fmt.Errorf("decode official extension index: %w", err)
	}
	if index.Entries == nil {
		index.Entries = []OfficialEntry{}
	}
	sort.Slice(index.Entries, func(i, j int) bool {
		return index.Entries[i].Name < index.Entries[j].Name
	})
	return index, nil
}

// Resolve returns the entry with the given short name.
func (index OfficialIndex) Resolve(name string) (OfficialEntry, error) {
	for _, entry := range index.Entries {
		if entry.Name == name {
			return entry, nil
		}
	}
	available := make([]string, 0, len(index.Entries))
	for _, entry := range index.Entries {
		available = append(available, entry.Name)
	}
	if len(available) == 0 {
		return OfficialEntry{}, fmt.Errorf("official extension %q not found: the index is empty", name)
	}
	return OfficialEntry{}, fmt.Errorf(
		"official extension %q not found; available: %s", name, strings.Join(available, ", "))
}

// InstallResult is one installed official extension.
type InstallResult struct {
	Entry  OfficialEntry `json:"entry"`
	Path   string        `json:"path"`
	Files  []string      `json:"files"`
	Status Status        `json:"status"`
}

// Install resolves name in the official index and installs it under
// dir/<name>/. Every file is downloaded into a staging directory and
// verified against its indexed SHA-256 before anything is moved into
// place, and the staged manifest must pass CheckPath. A checksum
// mismatch, an invalid manifest, or any download failure therefore
// leaves no partial installation and keeps a previous installation
// untouched. An existing dir/<name> is refused unless force is set.
func (c *OfficialClient) Install(ctx context.Context, name, dir string, force bool) (InstallResult, error) {
	if err := validateOfficialName(name); err != nil {
		return InstallResult{}, err
	}
	if dir == "" {
		dir = "extensions"
	}
	target := filepath.Join(dir, name)
	if _, err := os.Stat(target); err == nil && !force {
		return InstallResult{}, fmt.Errorf("%s already exists; pass --force to replace it", target)
	} else if err != nil && !os.IsNotExist(err) {
		return InstallResult{}, err
	}

	index, err := c.List(ctx)
	if err != nil {
		return InstallResult{}, err
	}
	entry, err := index.Resolve(name)
	if err != nil {
		return InstallResult{}, err
	}
	planned, err := planInstall(entry)
	if err != nil {
		return InstallResult{}, err
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return InstallResult{}, err
	}
	staging, err := os.MkdirTemp(dir, ".aither-extension-"+name+"-*")
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(staging)

	for _, file := range planned {
		content, err := c.fetch(ctx, file.source, maxOfficialFileBytes)
		if err != nil {
			return InstallResult{}, fmt.Errorf("download %s: %w", file.source, err)
		}
		sum := sha256.Sum256(content)
		if actual := hex.EncodeToString(sum[:]); !strings.EqualFold(actual, file.sha256) {
			return InstallResult{}, fmt.Errorf(
				"SHA-256 mismatch for %s: index %s, downloaded %s",
				file.source, strings.ToLower(file.sha256), actual)
		}
		destination := filepath.Join(staging, filepath.FromSlash(file.relative))
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return InstallResult{}, err
		}
		if err := os.WriteFile(destination, content, 0o644); err != nil {
			return InstallResult{}, err
		}
	}

	status, err := CheckPath(staging, CurrentCompatibility)
	if err != nil {
		return InstallResult{}, fmt.Errorf("installed manifest for %s is invalid: %w", name, err)
	}
	if !status.Supported {
		return InstallResult{}, fmt.Errorf(
			"official extension %s declares compatibility %d, which runtime compatibility %d does not support",
			name, status.Manifest.Compatibility, CurrentCompatibility)
	}

	if _, err := os.Stat(target); err == nil {
		if !force {
			return InstallResult{}, fmt.Errorf("%s already exists; pass --force to replace it", target)
		}
		if err := os.RemoveAll(target); err != nil {
			return InstallResult{}, err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return InstallResult{}, err
	}
	if err := os.Rename(staging, target); err != nil {
		return InstallResult{}, err
	}
	// The manifest path recorded during validation points at staging.
	if absolute, err := filepath.Abs(filepath.Join(target, "manifest.lua")); err == nil {
		status.Manifest.Path = absolute
	} else {
		status.Manifest.Path = filepath.Join(target, "manifest.lua")
	}

	files := make([]string, 0, len(planned))
	for _, file := range planned {
		files = append(files, file.relative)
	}
	sort.Strings(files)
	return InstallResult{Entry: entry, Path: target, Files: files, Status: status}, nil
}

type plannedFile struct {
	source   string // path inside the official repository
	relative string // path inside the installed extension directory
	sha256   string
}

// planInstall validates an index entry and maps each indexed file to
// its installed location. Indexed paths are repository paths such as
// extensions/metrics/manifest.lua; the entry path prefix is stripped
// so the extension installs as manifest.lua, init.lua, and so on.
// Absolute paths and any path escaping the entry or the target
// directory are refused.
func planInstall(entry OfficialEntry) ([]plannedFile, error) {
	if err := validateOfficialName(entry.Name); err != nil {
		return nil, err
	}
	if len(entry.Files) == 0 {
		return nil, fmt.Errorf("official extension %s lists no files", entry.Name)
	}
	entryPath := ""
	if entry.Path != "" {
		cleaned, err := cleanRepoPath(entry.Path)
		if err != nil {
			return nil, fmt.Errorf("official extension %s has an invalid path %q", entry.Name, entry.Path)
		}
		entryPath = cleaned
	}
	planned := make([]plannedFile, 0, len(entry.Files))
	seen := map[string]bool{}
	hasManifest := false
	for _, file := range entry.Files {
		source, err := cleanRepoPath(file.Path)
		if err != nil {
			return nil, fmt.Errorf("official extension %s: %w", entry.Name, err)
		}
		if len(file.SHA256) != 64 {
			return nil, fmt.Errorf(
				"official extension %s file %s has a malformed SHA-256 %q",
				entry.Name, file.Path, file.SHA256)
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil {
			return nil, fmt.Errorf(
				"official extension %s file %s has a malformed SHA-256 %q",
				entry.Name, file.Path, file.SHA256)
		}
		relative := source
		if entryPath != "" {
			prefix := entryPath + "/"
			if !strings.HasPrefix(source, prefix) {
				return nil, fmt.Errorf(
					"official extension %s file %s is outside its indexed path %s",
					entry.Name, file.Path, entry.Path)
			}
			relative = strings.TrimPrefix(source, prefix)
		}
		if relative == "" || relative == "." {
			return nil, fmt.Errorf("official extension %s file %s has no install path", entry.Name, file.Path)
		}
		if seen[relative] {
			return nil, fmt.Errorf("official extension %s lists %s more than once", entry.Name, relative)
		}
		seen[relative] = true
		if relative == "manifest.lua" {
			hasManifest = true
		}
		planned = append(planned, plannedFile{source: source, relative: relative, sha256: file.SHA256})
	}
	if !hasManifest {
		return nil, fmt.Errorf("official extension %s lists no manifest.lua", entry.Name)
	}
	return planned, nil
}

func validateOfficialName(name string) error {
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("invalid official extension name %q: use the short name from extension list --official", name)
	}
	return nil
}

// cleanRepoPath normalizes a slash path from the index and refuses
// absolute paths and traversal outside the repository root.
func cleanRepoPath(raw string) (string, error) {
	if raw == "" || strings.Contains(raw, `\`) || strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("invalid file path %q", raw)
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("file path %q escapes the extension directory", raw)
	}
	return cleaned, nil
}

func (c *OfficialClient) fetch(ctx context.Context, repoPath string, limit int64) ([]byte, error) {
	segments := strings.Split(repoPath, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.BaseURL+"/"+strings.Join(segments, "/"), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "aither-cli")
	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("GET %s: %s", request.URL.Path, response.Status)
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("GET %s exceeds %d bytes", request.URL.Path, limit)
	}
	return content, nil
}
