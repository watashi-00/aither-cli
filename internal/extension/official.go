package extension

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/watashi-00/aither-cli/internal/tokenurl"
)

// Official extensions live in the watashi-00/aither-extensions
// repository, one directory per extension at the repository root.
// There is no committed index: the CLI discovers extensions from the
// GitHub API itself.
//
// A released extension is a GitHub release tagged <name>-v<version>
// with two assets: <name>-<version>.tar.gz, holding manifest.lua at
// the archive root, and <name>-<version>.tar.gz.sha256, holding the
// tarball SHA-256. Install picks the highest released version of the
// requested name, verifies the checksum, and only then extracts.
//
// An extension with no release yet installs from main as a development
// snapshot: the CLI resolves the head commit of main through the API,
// downloads the codeload archive of that exact commit, and extracts
// <name>/ from it. The commit SHA is the anchor for that snapshot and
// is reported to the user; nothing is taken from a moving branch name.
const (
	OfficialOwner  = "watashi-00"
	OfficialRepo   = "aither-extensions"
	OfficialBranch = "main"

	// DefaultOfficialAPIBaseURL is the GitHub REST API root used to
	// list releases and repository contents.
	DefaultOfficialAPIBaseURL = "https://api.github.com"
	// DefaultOfficialCodeloadBaseURL serves commit archives for the
	// development snapshot fallback.
	DefaultOfficialCodeloadBaseURL = "https://codeload.github.com"

	// OfficialAPIBaseURLEnv overrides DefaultOfficialAPIBaseURL when
	// set, so tests and mirrors can point the CLI elsewhere.
	OfficialAPIBaseURLEnv = "AITHER_EXTENSIONS_API_BASE_URL"
	// OfficialCodeloadBaseURLEnv overrides
	// DefaultOfficialCodeloadBaseURL when set.
	OfficialCodeloadBaseURLEnv = "AITHER_EXTENSIONS_CODELOAD_BASE_URL"
)

const (
	maxOfficialAPIBytes       = 16 << 20
	maxOfficialArchiveBytes   = 64 << 20
	maxOfficialExtractedBytes = 128 << 20
	maxOfficialFiles          = 10000
	maxOfficialReleasePages   = 20
)

// OfficialEntry is one official extension as discovered from GitHub.
// Source is "release" when a release exists, with Version and Tag of
// the highest release, or "dev" when the extension only exists as a
// directory on main, with Version read from its manifest when it
// parses.
type OfficialEntry struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Source  string `json:"source"`
	Tag     string `json:"tag,omitempty"`
	Error   string `json:"error,omitempty"`
}

// InstallResult is one installed official extension. Source is
// "release", "dev", or "installed" for a dependency that was
// already present and satisfying. Tag and SHA256 describe a release
// install and Commit describes a development snapshot install.
// Dependencies lists the resolved dependency extensions in install
// order, dependencies before the extension that required them.
type InstallResult struct {
	Name             string          `json:"name"`
	Version          string          `json:"version"`
	Source           string          `json:"source"`
	Tag              string          `json:"tag,omitempty"`
	Commit           string          `json:"commit,omitempty"`
	SHA256           string          `json:"sha256,omitempty"`
	Path             string          `json:"path"`
	Files            []string        `json:"files,omitempty"`
	AlreadyInstalled bool            `json:"already_installed,omitempty"`
	Dependencies     []InstallResult `json:"dependencies,omitempty"`
	Status           Status          `json:"status"`
}

// OfficialClient talks to the GitHub API and codeload for the
// official extension repository. Token, when set, is sent to the API
// only, never to asset or archive downloads; it raises the API rate
// limit and is not needed for the public repository.
type OfficialClient struct {
	APIBaseURL      string
	CodeloadBaseURL string
	HTTPClient      *http.Client
	Token           string
}

// NewOfficialClient returns a client for the given base URLs. An
// empty base URL resolves from its environment variable, then the
// GitHub default. The token resolves from GH_TOKEN or GITHUB_TOKEN.
func NewOfficialClient(apiBaseURL, codeloadBaseURL string) *OfficialClient {
	token := ""
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			token = value
			break
		}
	}
	return &OfficialClient{
		APIBaseURL:      resolveBaseURL(apiBaseURL, OfficialAPIBaseURLEnv, DefaultOfficialAPIBaseURL),
		CodeloadBaseURL: resolveBaseURL(codeloadBaseURL, OfficialCodeloadBaseURLEnv, DefaultOfficialCodeloadBaseURL),
		HTTPClient:      &http.Client{Timeout: 5 * time.Minute},
		Token:           token,
	}
}

func resolveBaseURL(value, envName, fallback string) string {
	if strings.TrimSpace(value) == "" {
		value = os.Getenv(envName)
	}
	if strings.TrimSpace(value) == "" {
		value = fallback
	}
	return strings.TrimRight(strings.TrimSpace(value), "/")
}

func (c *OfficialClient) repoPath() string {
	return "/repos/" + OfficialOwner + "/" + OfficialRepo
}

// List discovers official extensions without any committed index:
// released extensions come from the releases API, keeping the highest
// version per name, and extensions without a release come from the
// contents API, one root directory holding a manifest.lua each.
func (c *OfficialClient) List(ctx context.Context) ([]OfficialEntry, error) {
	releases, err := c.releases(ctx)
	if err != nil {
		return nil, err
	}
	entriesByName := map[string]OfficialEntry{}
	for name, release := range bestReleases(releases) {
		entriesByName[name] = OfficialEntry{
			Name: name, Version: release.version, Source: "release", Tag: release.tag,
		}
	}
	devEntries, err := c.devEntries(ctx)
	if err != nil {
		return nil, err
	}
	for _, entry := range devEntries {
		if _, released := entriesByName[entry.Name]; !released {
			entriesByName[entry.Name] = entry
		}
	}
	entries := make([]OfficialEntry, 0, len(entriesByName))
	for _, entry := range entriesByName {
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

// Install installs the official extension name under dir/<name>/,
// resolving the dependencies its manifest declares in requires.
//
// When a release exists it downloads the highest version's tarball
// and SHA-256 sidecar and verifies the checksum before extracting.
// When no release exists it falls back to a development snapshot of
// main at its current head commit, extracted from the codeload
// archive of that commit. Dependencies resolve recursively from the
// same official repository: each candidate is downloaded, extracted
// into a staging directory with traversal, link, and size checks,
// and validated against every declared restriction and the runtime
// compatibility before anything is moved into place, so a missing,
// incompatible, or cyclic dependency installs nothing. A requirement
// names the full manifest name it needs; the final name segment only
// locates the official extension, so another namespace with the same
// final segment never satisfies it. Resolution backtracks over
// version choices when a chosen version's own requirements cannot be
// satisfied. A dependency already installed at a satisfying version
// is kept as is. An existing dir/<name> is refused unless force is
// set.
func (c *OfficialClient) Install(ctx context.Context, name, dir string, force bool) (InstallResult, error) {
	if err := validateOfficialName(name); err != nil {
		return InstallResult{}, err
	}
	if dir == "" {
		dir = "extensions"
	}
	if err := refuseExisting(filepath.Join(dir, name), force); err != nil {
		return InstallResult{}, err
	}
	resolver, err := newDependencyResolver(ctx, c, dir, force)
	if err != nil {
		return InstallResult{}, err
	}
	defer resolver.cleanup()
	return resolver.install(ctx, name)
}

// stagedExtension is one downloaded and validated extension still
// sitting in its staging directory, not yet moved into place.
type stagedExtension struct {
	name    string
	staging string
	target  string
	files   []string
	status  Status
	source  string
	tag     string
	commit  string
	sha256  string
}

func (staged *stagedExtension) result() InstallResult {
	return InstallResult{
		Name: staged.name, Version: staged.status.Manifest.Version,
		Source: staged.source, Tag: staged.tag, Commit: staged.commit,
		SHA256: staged.sha256, Path: staged.target,
		Files: staged.files, Status: staged.status,
	}
}

// stageRelease downloads a release tarball, verifies its checksum,
// and stages it. Nothing is installed yet.
func (c *OfficialClient) stageRelease(
	ctx context.Context, name string, release officialRelease, dir string,
) (*stagedExtension, error) {
	tarballName := fmt.Sprintf("%s-%s.tar.gz", name, release.version)
	tarballURL, err := release.assetURL(tarballName)
	if err != nil {
		return nil, err
	}
	checksumURL, err := release.assetURL(tarballName + ".sha256")
	if err != nil {
		return nil, err
	}
	sidecar, err := c.fetch(ctx, checksumURL, maxOfficialAPIBytes, false)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", tarballName+".sha256", err)
	}
	expected, err := parseChecksumSidecar(sidecar, tarballName)
	if err != nil {
		return nil, err
	}
	archive, err := c.fetch(ctx, tarballURL, maxOfficialArchiveBytes, false)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", tarballName, err)
	}
	sum := sha256.Sum256(archive)
	actual := hex.EncodeToString(sum[:])
	if actual != expected {
		return nil, fmt.Errorf(
			"SHA-256 mismatch for %s: sidecar %s, downloaded %s", tarballName, expected, actual)
	}
	staged, err := c.stageArchive(name, dir, archive, "",
		func(status Status) error {
			if status.Manifest.Version != release.version {
				return fmt.Errorf(
					"official extension %s release %s contains manifest version %s",
					name, release.tag, status.Manifest.Version)
			}
			return nil
		})
	if err != nil {
		return staged, err
	}
	staged.source = "release"
	staged.tag = release.tag
	staged.sha256 = actual
	return staged, nil
}

// stageDevSnapshot stages one extension directory from the codeload
// archive of a resolved head commit.
func (c *OfficialClient) stageDevSnapshot(
	name, dir, commit string, archive []byte,
) (*stagedExtension, error) {
	prefix := fmt.Sprintf("%s-%s/%s/", OfficialRepo, commit, name)
	staged, err := c.stageArchive(name, dir, archive, prefix, nil)
	if err != nil {
		return staged, err
	}
	staged.source = "dev"
	staged.commit = commit
	return staged, nil
}

// stageArchive extracts archive into a staging directory under dir,
// keeping only entries under prefix ("" keeps the archive root), and
// validates the staged manifest. Compatibility against the runtime
// is the caller's check, so dependency errors can name the
// restriction that pulled the extension in.
func (c *OfficialClient) stageArchive(
	name, dir string, archive []byte, prefix string,
	validate func(Status) error,
) (*stagedExtension, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(dir, ".aither-extension-"+name+"-*")
	if err != nil {
		return nil, err
	}
	staged := &stagedExtension{
		name: name, staging: staging, target: filepath.Join(dir, name),
	}
	files, err := extractTarGz(archive, staging, prefix)
	if err != nil {
		return staged, fmt.Errorf("extract official extension %s: %w", name, err)
	}
	if len(files) == 0 {
		return staged, fmt.Errorf(
			"official extension %s archive contains no files under %q", name, prefix)
	}
	status, err := CheckPath(staging, CurrentCompatibility)
	if err != nil {
		return staged, fmt.Errorf("installed manifest for %s is invalid: %w", name, err)
	}
	if status.Manifest.Name != name && !strings.HasSuffix(status.Manifest.Name, "."+name) {
		return staged, fmt.Errorf(
			"official extension %s contains manifest for %s", name, status.Manifest.Name)
	}
	if validate != nil {
		if err := validate(status); err != nil {
			return staged, err
		}
	}
	sort.Strings(files)
	staged.files = files
	staged.status = status
	return staged, nil
}

func refuseExisting(target string, force bool) error {
	if _, err := os.Stat(target); err == nil {
		if !force {
			return fmt.Errorf("%s already exists; pass --force to replace it", target)
		}
		return nil
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// officialRelease is one parsed <name>-v<version> release.
type officialRelease struct {
	name    string
	version string
	tag     string
	assets  map[string]string // asset name to download URL
}

func (release officialRelease) assetURL(assetName string) (string, error) {
	downloadURL, ok := release.assets[assetName]
	if !ok || downloadURL == "" {
		return "", fmt.Errorf(
			"official extension %s release %s has no %s asset",
			release.name, release.tag, assetName)
	}
	return downloadURL, nil
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	Draft   bool   `json:"draft"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// releases lists every non-draft release whose tag follows the
// <name>-v<version> contract. Other tags are not extension releases
// and are ignored.
func (c *OfficialClient) releases(ctx context.Context) ([]officialRelease, error) {
	var releases []officialRelease
	for page := 1; page <= maxOfficialReleasePages; page++ {
		endpoint := fmt.Sprintf("%s%s/releases?per_page=100&page=%d",
			c.APIBaseURL, c.repoPath(), page)
		var raw []githubRelease
		if err := c.getJSON(ctx, endpoint, &raw); err != nil {
			return nil, fmt.Errorf("list official extension releases: %w", err)
		}
		for _, entry := range raw {
			if entry.Draft {
				continue
			}
			name, version, ok := parseReleaseTag(entry.TagName)
			if !ok {
				continue
			}
			release := officialRelease{
				name: name, version: version, tag: entry.TagName,
				assets: map[string]string{},
			}
			for _, asset := range entry.Assets {
				if _, duplicate := release.assets[asset.Name]; duplicate {
					return nil, fmt.Errorf(
						"official extension %s release %s lists asset %s more than once",
						name, entry.TagName, asset.Name)
				}
				release.assets[asset.Name] = asset.BrowserDownloadURL
			}
			releases = append(releases, release)
		}
		if len(raw) < 100 {
			return releases, nil
		}
	}
	return nil, fmt.Errorf(
		"official extension repository has more than %d releases; refusing incomplete discovery",
		maxOfficialReleasePages*100)
}

// bestReleases keeps the highest stable version per extension name.
// A prerelease is listed only when the extension has no stable
// release, so publishing a beta does not silently replace the stable
// install for every user.
func bestReleases(releases []officialRelease) map[string]officialRelease {
	best := map[string]officialRelease{}
	for _, release := range releases {
		current, ok := best[release.name]
		if !ok || preferredRelease(release, current) {
			best[release.name] = release
		}
	}
	return best
}

func isPrerelease(version string) bool {
	_, prerelease := splitVersion(version)
	return prerelease != ""
}

func preferredRelease(candidate, current officialRelease) bool {
	if isPrerelease(candidate.version) != isPrerelease(current.version) {
		return !isPrerelease(candidate.version)
	}
	comparison := compareVersions(candidate.version, current.version)
	return comparison > 0 ||
		(comparison == 0 && candidate.tag > current.tag)
}

// parseReleaseTag splits a <name>-v<version> tag. The last split
// whose suffix is a semantic version wins, so a name may itself end
// in a version-like segment.
func parseReleaseTag(tag string) (name, version string, ok bool) {
	for index := len(tag) - 2; index > 0; index-- {
		if tag[index:index+2] != "-v" {
			continue
		}
		candidateName, candidateVersion := tag[:index], tag[index+2:]
		if validateOfficialName(candidateName) == nil &&
			versionPattern.MatchString(candidateVersion) {
			return candidateName, candidateVersion, true
		}
	}
	return "", "", false
}

// compareVersions orders semantic versions: numeric core first, a
// release above its prereleases, prerelease identifiers per semver,
// build metadata ignored.
func compareVersions(a, b string) int {
	coreA, prereleaseA := splitVersion(a)
	coreB, prereleaseB := splitVersion(b)
	for i := 0; i < 3; i++ {
		if comparison := compareNumericIdentifier(coreA[i], coreB[i]); comparison != 0 {
			return comparison
		}
	}
	switch {
	case prereleaseA == "" && prereleaseB == "":
		return 0
	case prereleaseA == "":
		return 1
	case prereleaseB == "":
		return -1
	}
	partsA := strings.Split(prereleaseA, ".")
	partsB := strings.Split(prereleaseB, ".")
	for i := 0; i < len(partsA) && i < len(partsB); i++ {
		if partsA[i] == partsB[i] {
			continue
		}
		numericA := isNumericIdentifier(partsA[i])
		numericB := isNumericIdentifier(partsB[i])
		switch {
		case numericA && numericB:
			if comparison := compareNumericIdentifier(partsA[i], partsB[i]); comparison != 0 {
				return comparison
			}
		case numericA:
			return -1 // numeric identifiers rank below alphanumeric
		case numericB:
			return 1
		default:
			return strings.Compare(partsA[i], partsB[i])
		}
	}
	switch {
	case len(partsA) < len(partsB):
		return -1
	case len(partsA) > len(partsB):
		return 1
	default:
		return 0
	}
}

func splitVersion(version string) ([3]string, string) {
	version, _, _ = strings.Cut(version, "+")
	core, prerelease, _ := strings.Cut(version, "-")
	var numbers [3]string
	for i, part := range strings.Split(core, ".") {
		if i < 3 {
			numbers[i] = part
		}
	}
	return numbers, prerelease
}

func isNumericIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func compareNumericIdentifier(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

type githubContent struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

// devCatalog is the extensions discovered on main, with the parsed
// manifest of each one whose manifest.lua could be read. Dependency
// resolution needs the manifest, not just the listed version, to
// check restrictions before downloading the snapshot archive.
type devCatalog struct {
	entries   []OfficialEntry
	manifests map[string]Manifest
}

// devEntries discovers extensions on main through the contents API:
// a root directory is an extension when it holds a manifest.lua. The
// manifest content comes back base64-encoded in the same response,
// so the listed version needs no second host.
func (c *OfficialClient) devEntries(ctx context.Context) ([]OfficialEntry, error) {
	catalog, err := c.devCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return catalog.entries, nil
}

func (c *OfficialClient) devCatalog(ctx context.Context) (*devCatalog, error) {
	endpoint := fmt.Sprintf("%s%s/contents?ref=%s",
		c.APIBaseURL, c.repoPath(), url.QueryEscape(OfficialBranch))
	var root []githubContent
	if err := c.getJSON(ctx, endpoint, &root); err != nil {
		var apiErr *githubAPIError
		if errors.As(err, &apiErr) && apiErr.status == http.StatusNotFound {
			// Empty repository: no dev extensions.
			return &devCatalog{manifests: map[string]Manifest{}}, nil
		}
		return nil, fmt.Errorf("list official extension directories: %w", err)
	}
	catalog := &devCatalog{manifests: map[string]Manifest{}}
	for _, item := range root {
		if item.Type != "dir" || validateOfficialName(item.Name) != nil {
			continue
		}
		manifest, found, err := c.devManifest(ctx, item.Name)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		entry := OfficialEntry{Name: item.Name, Source: "dev"}
		if len(manifest) == 0 {
			entry.Error = "manifest.lua could not be read through the contents API"
		} else if parsed, err := Parse(manifest); err == nil {
			entry.Version = parsed.Version
			catalog.manifests[item.Name] = parsed
		} else {
			entry.Error = err.Error()
		}
		catalog.entries = append(catalog.entries, entry)
	}
	sort.Slice(catalog.entries, func(i, j int) bool {
		return catalog.entries[i].Name < catalog.entries[j].Name
	})
	return catalog, nil
}

func (catalog *devCatalog) entry(name string) (OfficialEntry, bool) {
	for _, entry := range catalog.entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return OfficialEntry{}, false
}

func (c *OfficialClient) devManifest(ctx context.Context, name string) ([]byte, bool, error) {
	endpoint := fmt.Sprintf("%s%s/contents/%s/manifest.lua?ref=%s",
		c.APIBaseURL, c.repoPath(), url.PathEscape(name), url.QueryEscape(OfficialBranch))
	var content githubContent
	if err := c.getJSON(ctx, endpoint, &content); err != nil {
		var apiErr *githubAPIError
		if errors.As(err, &apiErr) && apiErr.status == http.StatusNotFound {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s/manifest.lua: %w", name, err)
	}
	if content.Type != "file" {
		return nil, false, nil
	}
	if content.Encoding != "base64" {
		// The directory still counts as an extension; only the
		// listed version is unavailable.
		return nil, true, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(
		strings.NewReplacer("\n", "", "\r", "").Replace(content.Content))
	if err != nil {
		return nil, true, nil
	}
	return decoded, true, nil
}

var commitSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// headCommit resolves the head commit of main. The development
// snapshot is anchored to this SHA, never to the branch name.
func (c *OfficialClient) headCommit(ctx context.Context) (string, error) {
	endpoint := fmt.Sprintf("%s%s/commits/%s",
		c.APIBaseURL, c.repoPath(), url.PathEscape(OfficialBranch))
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := c.getJSON(ctx, endpoint, &commit); err != nil {
		return "", fmt.Errorf("resolve %s head commit: %w", OfficialBranch, err)
	}
	sha := strings.ToLower(strings.TrimSpace(commit.SHA))
	if !commitSHAPattern.MatchString(sha) {
		return "", fmt.Errorf("resolve %s head commit: malformed SHA %q", OfficialBranch, commit.SHA)
	}
	return sha, nil
}

func parseChecksumSidecar(content []byte, tarballName string) (string, error) {
	fields := strings.Fields(string(content))
	if len(fields) == 0 || len(fields[0]) != 64 {
		return "", fmt.Errorf("SHA-256 sidecar for %s is malformed", tarballName)
	}
	if _, err := hex.DecodeString(fields[0]); err != nil {
		return "", fmt.Errorf("SHA-256 sidecar for %s is malformed", tarballName)
	}
	if len(fields) > 1 {
		listed := strings.TrimPrefix(fields[1], "*")
		if listed != tarballName {
			return "", fmt.Errorf(
				"SHA-256 sidecar names %s, not %s", listed, tarballName)
		}
	}
	return strings.ToLower(fields[0]), nil
}

var officialNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validateOfficialName(name string) error {
	if !officialNamePattern.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf(
			"invalid official extension name %q: use the short name from extension list --official", name)
	}
	return nil
}

// extractTarGz extracts a gzipped tar archive into dest, keeping only
// entries under prefix and stripping it. Absolute paths, traversal,
// links, devices, duplicate files, and oversized content are
// refused; file modes from the archive are never preserved.
func extractTarGz(archive []byte, dest, prefix string) ([]string, error) {
	gzipReader, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("read tarball: %w", err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)

	var files []string
	seen := map[string]bool{}
	var extracted int64
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tarball: %w", err)
		}
		relative, keep, err := archiveRelativePath(header.Name, prefix)
		if err != nil {
			return nil, err
		}
		if !keep {
			continue
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if relative == "" {
				continue
			}
			if err := os.MkdirAll(filepath.Join(dest, filepath.FromSlash(relative)), 0o755); err != nil {
				return nil, err
			}
		case tar.TypeReg, tar.TypeRegA:
			if relative == "" {
				return nil, fmt.Errorf("archive entry %q has no install path", header.Name)
			}
			if seen[relative] {
				return nil, fmt.Errorf("archive lists %s more than once", relative)
			}
			seen[relative] = true
			if len(seen) > maxOfficialFiles {
				return nil, fmt.Errorf("archive holds more than %d files", maxOfficialFiles)
			}
			if header.Size < 0 || extracted+header.Size > maxOfficialExtractedBytes {
				return nil, fmt.Errorf(
					"archive extracts to more than %d bytes", maxOfficialExtractedBytes)
			}
			destination := filepath.Join(dest, filepath.FromSlash(relative))
			if err := ensureWithin(dest, destination); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
				return nil, err
			}
			content, err := io.ReadAll(io.LimitReader(tarReader, header.Size+1))
			if err != nil {
				return nil, fmt.Errorf("read %s from tarball: %w", header.Name, err)
			}
			if int64(len(content)) != header.Size {
				return nil, fmt.Errorf("tarball entry %s is truncated", header.Name)
			}
			extracted += header.Size
			if err := os.WriteFile(destination, content, 0o644); err != nil {
				return nil, err
			}
			files = append(files, relative)
		default:
			return nil, fmt.Errorf(
				"archive entry %q has unsupported type %q: only files and directories install",
				header.Name, string(header.Typeflag))
		}
	}
	return files, nil
}

// archiveRelativePath maps an archive entry to its install path.
// Entries outside prefix are skipped, but unsafe paths are refused
// wherever they appear in the archive.
func archiveRelativePath(name, prefix string) (relative string, keep bool, err error) {
	if name == "" || strings.Contains(name, `\`) || strings.HasPrefix(name, "/") {
		return "", false, fmt.Errorf("archive entry %q is not a safe relative path", name)
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == ".." {
			return "", false, fmt.Errorf("archive entry %q escapes the extension directory", name)
		}
	}
	cleaned := path.Clean(name)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false, fmt.Errorf("archive entry %q escapes the extension directory", name)
	}
	if prefix != "" {
		trimmedPrefix := strings.TrimSuffix(prefix, "/")
		if cleaned == trimmedPrefix {
			return "", true, nil
		}
		if !strings.HasPrefix(cleaned, prefix) {
			return "", false, nil
		}
		relative = strings.TrimPrefix(cleaned, prefix)
	} else {
		relative = cleaned
	}
	if relative == "." {
		relative = ""
	}
	return relative, true, nil
}

func ensureWithin(dest, destination string) error {
	relative, err := filepath.Rel(dest, destination)
	if err != nil {
		return err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("archive entry escapes the extension directory: %s", destination)
	}
	return nil
}

type githubAPIError struct {
	status  int
	message string
}

func (e *githubAPIError) Error() string {
	if e.status == http.StatusForbidden || e.status == http.StatusTooManyRequests {
		return fmt.Sprintf("GitHub API returned HTTP %d: %s (rate limit or access; set GH_TOKEN to raise the limit)",
			e.status, e.message)
	}
	return fmt.Sprintf("GitHub API returned HTTP %d: %s", e.status, e.message)
}

func (c *OfficialClient) getJSON(ctx context.Context, endpoint string, target any) error {
	content, err := c.fetch(ctx, endpoint, maxOfficialAPIBytes, true)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(content, target); err != nil {
		return fmt.Errorf("decode GitHub API response: %w", err)
	}
	return nil
}

// fetch downloads rawURL with a size limit. The token is only sent
// when api is set, so credentials never reach asset or archive hosts,
// and only over TLS or to a loopback address: an overridden API base
// URL on plain http to a remote host must not receive it in clear
// text.
func (c *OfficialClient) fetch(ctx context.Context, rawURL string, limit int64, api bool) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid download URL %q", rawURL)
	}
	if api && c.Token != "" {
		if err := tokenurl.Check(rawURL); err != nil {
			return nil, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "aither-cli")
	if api {
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if c.Token != "" {
			request.Header.Set("Authorization", "Bearer "+c.Token)
		}
	}
	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := tokenurl.GuardRedirects(client).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		var payload struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &payload)
		message := payload.Message
		if message == "" {
			message = strings.TrimSpace(string(body))
		}
		if message == "" {
			message = response.Status
		}
		if api {
			return nil, &githubAPIError{status: response.StatusCode, message: message}
		}
		return nil, fmt.Errorf("GET %s: %s", parsed.Path, response.Status)
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("GET %s exceeds %d bytes", parsed.Path, limit)
	}
	return content, nil
}
