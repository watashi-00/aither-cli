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
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func officialManifest(name, version string) string {
	return fmt.Sprintf(`return {
    name = %q,
    version = %q,
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    requires = {},
    provides = {}
}
`, name, version)
}

const officialInit = `return {
    initialize = function(runtime, config)
        return {}
    end
}
`

const testHeadSHA = "0123456789abcdef0123456789abcdef01234567"

type tarEntry struct {
	name     string
	content  string
	typeflag byte
	linkname string
}

func makeTarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{
			Name: entry.name, Mode: 0o644, Typeflag: typeflag,
			Linkname: entry.linkname,
		}
		if typeflag == tar.TypeReg {
			header.Size = int64(len(entry.content))
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if typeflag == tar.TypeReg {
			if _, err := tarWriter.Write([]byte(entry.content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func releaseTarball(t *testing.T, name, version string) []byte {
	t.Helper()
	return makeTarGz(t, []tarEntry{
		{name: "manifest.lua", content: officialManifest("io.github.watashi-00."+name, version)},
		{name: "init.lua", content: officialInit},
		{name: "lib/util.lua", content: "return {}\n"},
	})
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// fakeGitHub serves the slice of the GitHub API and codeload the
// official client uses. Tests mutate its fields to corrupt assets or
// drop releases; requests records every path so a test can prove no
// index.json is ever read.
type fakeGitHub struct {
	t        *testing.T
	server   *httptest.Server
	releases []fakeRelease
	// devDirs maps a root directory name to its manifest content.
	// A directory mapped to nil has no manifest.lua.
	devDirs  map[string]*string
	headSHA  string
	archive  []byte
	requests []string
}

type fakeRelease struct {
	tag    string
	draft  bool
	assets map[string][]byte
}

func (fake *fakeGitHub) addRelease(name, version string) {
	tarball := releaseTarball(fake.t, name, version)
	tarballName := fmt.Sprintf("%s-%s.tar.gz", name, version)
	fake.releases = append(fake.releases, fakeRelease{
		tag: fmt.Sprintf("%s-v%s", name, version),
		assets: map[string][]byte{
			tarballName:             tarball,
			tarballName + ".sha256": []byte(sha256Hex(tarball) + "  " + tarballName + "\n"),
		},
	})
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	fake := &fakeGitHub{t: t, devDirs: map[string]*string{}, headSHA: testHeadSHA}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.server.Close)
	return fake
}

func (fake *fakeGitHub) client() *OfficialClient {
	return NewOfficialClient(fake.server.URL, fake.server.URL)
}

func (fake *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	fake.requests = append(fake.requests, r.URL.Path)
	repo := "/repos/" + OfficialOwner + "/" + OfficialRepo
	switch {
	case r.URL.Path == repo+"/releases":
		type asset struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}
		type release struct {
			TagName string  `json:"tag_name"`
			Draft   bool    `json:"draft"`
			Assets  []asset `json:"assets"`
		}
		out := []release{}
		for _, entry := range fake.releases {
			converted := release{TagName: entry.tag, Draft: entry.draft}
			for assetName := range entry.assets {
				converted.Assets = append(converted.Assets, asset{
					Name: assetName,
					BrowserDownloadURL: fmt.Sprintf("http://%s/assets/%s/%s",
						r.Host, entry.tag, assetName),
				})
			}
			out = append(out, converted)
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(r.URL.Path, "/assets/"):
		rest := strings.TrimPrefix(r.URL.Path, "/assets/")
		tag, assetName, _ := strings.Cut(rest, "/")
		for _, entry := range fake.releases {
			if entry.tag != tag {
				continue
			}
			if content, ok := entry.assets[assetName]; ok {
				_, _ = w.Write(content)
				return
			}
		}
		http.NotFound(w, r)
	case r.URL.Path == repo+"/contents":
		type content struct {
			Name string `json:"name"`
			Path string `json:"path"`
			Type string `json:"type"`
		}
		out := []content{{Name: "README.md", Path: "README.md", Type: "file"}}
		for dir := range fake.devDirs {
			out = append(out, content{Name: dir, Path: dir, Type: "dir"})
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(r.URL.Path, repo+"/contents/"):
		rest := strings.TrimPrefix(r.URL.Path, repo+"/contents/")
		dir, file, _ := strings.Cut(rest, "/")
		manifest, ok := fake.devDirs[dir]
		if !ok || file != "manifest.lua" || manifest == nil {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "manifest.lua", "path": rest, "type": "file",
			"encoding": "base64",
			"content":  base64.StdEncoding.EncodeToString([]byte(*manifest)),
		})
	case r.URL.Path == repo+"/commits/"+OfficialBranch:
		_ = json.NewEncoder(w).Encode(map[string]any{"sha": fake.headSHA})
	case r.URL.Path == "/"+OfficialOwner+"/"+OfficialRepo+"/tar.gz/"+fake.headSHA:
		_, _ = w.Write(fake.archive)
	default:
		http.NotFound(w, r)
	}
}

func (fake *fakeGitHub) assertNoIndex(t *testing.T) {
	t.Helper()
	for _, request := range fake.requests {
		if strings.Contains(request, "index.json") {
			t.Fatalf("client requested the committed index: %v", fake.requests)
		}
	}
}

func TestOfficialListMergesReleasesAndDevDirectories(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("metrics", "1.2.0")
	fake.addRelease("metrics", "1.10.0")
	fake.addRelease("metrics", "1.9.9")
	fake.releases = append(fake.releases, fakeRelease{tag: "v9.9.9"}) // not an extension release
	draft := fakeRelease{tag: "metrics-v2.0.0", draft: true}
	fake.releases = append(fake.releases, draft)
	manifest := officialManifest("io.github.watashi-00.tracing", "0.3.0")
	fake.devDirs["tracing"] = &manifest
	fake.devDirs["scripts"] = nil // directory without a manifest
	metricsManifest := officialManifest("io.github.watashi-00.metrics", "1.11.0")
	fake.devDirs["metrics"] = &metricsManifest

	entries, err := fake.client().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	// Highest release wins over older releases, the draft, and the
	// newer manifest still on main.
	if entries[0].Name != "metrics" || entries[0].Version != "1.10.0" ||
		entries[0].Source != "release" || entries[0].Tag != "metrics-v1.10.0" {
		t.Fatalf("metrics entry = %+v", entries[0])
	}
	if entries[1].Name != "tracing" || entries[1].Version != "0.3.0" ||
		entries[1].Source != "dev" || entries[1].Tag != "" {
		t.Fatalf("tracing entry = %+v", entries[1])
	}
	fake.assertNoIndex(t)
}

func TestOfficialInstallRelease(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("metrics", "1.2.0")
	fake.addRelease("metrics", "1.10.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "metrics", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Source != "release" || result.Tag != "metrics-v1.10.0" ||
		result.Version != "1.10.0" || result.Commit != "" || len(result.SHA256) != 64 {
		t.Fatalf("result = %+v", result)
	}
	if result.Path != filepath.Join(dir, "metrics") {
		t.Fatalf("path = %s", result.Path)
	}
	for _, relative := range []string{"manifest.lua", "init.lua", filepath.Join("lib", "util.lua")} {
		if _, err := os.Stat(filepath.Join(result.Path, relative)); err != nil {
			t.Fatalf("installed file %s: %v", relative, err)
		}
	}
	if len(result.Files) != 3 || result.Files[0] != "init.lua" {
		t.Fatalf("files = %v", result.Files)
	}
	if !result.Status.Supported ||
		result.Status.Manifest.Name != "io.github.watashi-00.metrics" ||
		!strings.HasSuffix(result.Status.Manifest.Path, filepath.Join("metrics", "manifest.lua")) {
		t.Fatalf("status = %+v", result.Status)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("staging directory left behind: %v", entries)
	}
	fake.assertNoIndex(t)
}

func TestOfficialInstallRefusesOverwriteWithoutForce(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("metrics", "1.2.0")
	dir := t.TempDir()
	client := fake.client()
	if _, err := client.Install(context.Background(), "metrics", dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Install(context.Background(), "metrics", dir, false); err == nil ||
		!strings.Contains(err.Error(), "--force") {
		t.Fatalf("second install error = %v", err)
	}
	if _, err := client.Install(context.Background(), "metrics", dir, true); err != nil {
		t.Fatalf("forced install: %v", err)
	}
}

func TestOfficialInstallChecksumMismatchLeavesNothingAndKeepsPrevious(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("metrics", "1.2.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	client := fake.client()
	if _, err := client.Install(context.Background(), "metrics", dir, false); err != nil {
		t.Fatal(err)
	}
	// Corrupt the served tarball after its sidecar was published.
	fake.releases[0].assets["metrics-1.2.0.tar.gz"] = []byte("tampered")
	if _, err := client.Install(context.Background(), "metrics", dir, true); err == nil ||
		!strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("forced install error = %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "metrics", "init.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != officialInit {
		t.Fatalf("previous installation was modified: %q", content)
	}

	fresh := filepath.Join(t.TempDir(), "extensions")
	if _, err := client.Install(context.Background(), "metrics", fresh, false); err == nil {
		t.Fatal("expected checksum failure")
	}
	if _, err := os.Stat(filepath.Join(fresh, "metrics")); !os.IsNotExist(err) {
		t.Fatalf("partial installation left behind, stat err = %v", err)
	}
	// The checksum is verified before the target directory is even
	// created, so fresh either does not exist or is empty.
	if entries, err := os.ReadDir(fresh); err == nil && len(entries) != 0 {
		t.Fatalf("staging directory left behind: %v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestOfficialInstallMissingChecksumAsset(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("metrics", "1.2.0")
	delete(fake.releases[0].assets, "metrics-1.2.0.tar.gz.sha256")
	_, err := fake.client().Install(context.Background(), "metrics", t.TempDir(), false)
	if err == nil || !strings.Contains(err.Error(), "metrics-1.2.0.tar.gz.sha256") {
		t.Fatalf("error = %v", err)
	}
}

func TestOfficialInstallRejectsUnsafeTarball(t *testing.T) {
	manifest := tarEntry{
		name:    "manifest.lua",
		content: officialManifest("io.github.watashi-00.metrics", "1.2.0"),
	}
	cases := []struct {
		name  string
		entry tarEntry
	}{
		{"traversal", tarEntry{name: "../evil.lua", content: "evil"}},
		{"nested traversal", tarEntry{name: "lib/../../evil.lua", content: "evil"}},
		{"absolute path", tarEntry{name: "/tmp/evil.lua", content: "evil"}},
		{"symlink", tarEntry{name: "link.lua", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
		{"hardlink", tarEntry{name: "link.lua", typeflag: tar.TypeLink, linkname: "manifest.lua"}},
		{"duplicate file", tarEntry{name: "manifest.lua", content: manifest.content}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGitHub(t)
			tarball := makeTarGz(t, []tarEntry{manifest, test.entry})
			fake.releases = append(fake.releases, fakeRelease{
				tag: "metrics-v1.2.0",
				assets: map[string][]byte{
					"metrics-1.2.0.tar.gz":        tarball,
					"metrics-1.2.0.tar.gz.sha256": []byte(sha256Hex(tarball) + "\n"),
				},
			})
			dir := t.TempDir()
			if _, err := fake.client().Install(context.Background(), "metrics", dir, false); err == nil {
				t.Fatal("expected unsafe tarball to be refused")
			}
			if _, err := os.Stat(filepath.Join(dir, "metrics")); !os.IsNotExist(err) {
				t.Fatalf("installation left behind, stat err = %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "evil.lua")); !os.IsNotExist(err) {
				t.Fatalf("traversal file written, stat err = %v", err)
			}
		})
	}
	if _, err := newFakeGitHub(t).client().Install(
		context.Background(), "../metrics", t.TempDir(), false); err == nil {
		t.Fatal("expected traversal name to be refused")
	}
}

func TestOfficialInstallRejectsManifestMismatch(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
	}{
		{"version differs from tag", officialManifest("io.github.watashi-00.metrics", "1.2.1")},
		{"name differs", officialManifest("io.github.watashi-00.other", "1.2.0")},
		{"invalid manifest", "return { name = \"io.github.watashi-00.metrics\" }\n"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeGitHub(t)
			tarball := makeTarGz(t, []tarEntry{
				{name: "manifest.lua", content: test.manifest},
				{name: "init.lua", content: officialInit},
			})
			fake.releases = append(fake.releases, fakeRelease{
				tag: "metrics-v1.2.0",
				assets: map[string][]byte{
					"metrics-1.2.0.tar.gz":        tarball,
					"metrics-1.2.0.tar.gz.sha256": []byte(sha256Hex(tarball) + "\n"),
				},
			})
			dir := t.TempDir()
			if _, err := fake.client().Install(context.Background(), "metrics", dir, false); err == nil {
				t.Fatal("expected manifest mismatch to be refused")
			}
			if _, err := os.Stat(filepath.Join(dir, "metrics")); !os.IsNotExist(err) {
				t.Fatalf("installation left behind, stat err = %v", err)
			}
		})
	}
}

func devArchive(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	prefix := OfficialRepo + "-" + testHeadSHA + "/"
	prefixed := []tarEntry{
		{name: prefix + "README.md", content: "repository readme\n"},
		{name: prefix + "other/manifest.lua",
			content: officialManifest("io.github.watashi-00.other", "9.9.9")},
	}
	for _, entry := range entries {
		entry.name = prefix + entry.name
		prefixed = append(prefixed, entry)
	}
	return makeTarGz(t, prefixed)
}

func TestOfficialInstallDevFallback(t *testing.T) {
	fake := newFakeGitHub(t)
	manifest := officialManifest("io.github.watashi-00.metrics", "0.1.0")
	fake.devDirs["metrics"] = &manifest
	fake.archive = devArchive(t, []tarEntry{
		{name: "metrics/manifest.lua", content: manifest},
		{name: "metrics/init.lua", content: officialInit},
		{name: "metrics/lib/util.lua", content: "return {}\n"},
	})
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "metrics", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Source != "dev" || result.Commit != testHeadSHA ||
		result.Version != "0.1.0" || result.Tag != "" || result.SHA256 != "" {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Files) != 3 {
		t.Fatalf("files = %v", result.Files)
	}
	for _, relative := range []string{"manifest.lua", "init.lua", filepath.Join("lib", "util.lua")} {
		if _, err := os.Stat(filepath.Join(result.Path, relative)); err != nil {
			t.Fatalf("installed file %s: %v", relative, err)
		}
	}
	if _, err := os.Stat(filepath.Join(result.Path, "README.md")); !os.IsNotExist(err) {
		t.Fatalf("repository file installed, stat err = %v", err)
	}
	archivePath := "/" + OfficialOwner + "/" + OfficialRepo + "/tar.gz/" + testHeadSHA
	found := false
	for _, request := range fake.requests {
		if request == archivePath {
			found = true
		}
	}
	if !found {
		t.Fatalf("codeload archive of the head commit not requested: %v", fake.requests)
	}
	fake.assertNoIndex(t)
}

func TestOfficialInstallDevFallbackRejectsTraversal(t *testing.T) {
	fake := newFakeGitHub(t)
	manifest := officialManifest("io.github.watashi-00.metrics", "0.1.0")
	fake.devDirs["metrics"] = &manifest
	fake.archive = devArchive(t, []tarEntry{
		{name: "metrics/manifest.lua", content: manifest},
		{name: "metrics/../evil.lua", content: "evil"},
	})
	dir := t.TempDir()
	if _, err := fake.client().Install(context.Background(), "metrics", dir, false); err == nil {
		t.Fatal("expected traversal to be refused")
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics")); !os.IsNotExist(err) {
		t.Fatalf("installation left behind, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.lua")); !os.IsNotExist(err) {
		t.Fatalf("traversal file written, stat err = %v", err)
	}
}

func TestOfficialInstallNotFound(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("tracing", "0.3.0")
	manifest := officialManifest("io.github.watashi-00.metrics", "0.1.0")
	fake.devDirs["metrics"] = &manifest
	_, err := fake.client().Install(context.Background(), "missing", t.TempDir(), false)
	if err == nil || !strings.Contains(err.Error(), "available: metrics, tracing") {
		t.Fatalf("error = %v", err)
	}
	for _, request := range fake.requests {
		if strings.Contains(request, "/tar.gz/") {
			t.Fatalf("archive downloaded for a missing extension: %v", fake.requests)
		}
	}
}

func TestOfficialBaseURLsFromEnvAndDefaults(t *testing.T) {
	t.Setenv(OfficialAPIBaseURLEnv, "https://api.example.invalid/")
	t.Setenv(OfficialCodeloadBaseURLEnv, "https://codeload.example.invalid/")
	client := NewOfficialClient("", "")
	if client.APIBaseURL != "https://api.example.invalid" ||
		client.CodeloadBaseURL != "https://codeload.example.invalid" {
		t.Fatalf("client = %+v", client)
	}
	client = NewOfficialClient("https://api.example.invalid/flag", "")
	if client.APIBaseURL != "https://api.example.invalid/flag" {
		t.Fatalf("flag API base URL = %s", client.APIBaseURL)
	}
	t.Setenv(OfficialAPIBaseURLEnv, "")
	t.Setenv(OfficialCodeloadBaseURLEnv, "")
	client = NewOfficialClient("", "")
	if client.APIBaseURL != DefaultOfficialAPIBaseURL ||
		client.CodeloadBaseURL != DefaultOfficialCodeloadBaseURL {
		t.Fatalf("default client = %+v", client)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.10.0", "1.9.9", 1},
		{"1.2.0", "1.2.0", 0},
		{"1.0.0", "1.0.0-beta.1", 1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-beta.11", "1.0.0-beta.2", 1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0+build.2", "1.0.0+build.1", 0},
		{"2.0.0-beta.1", "1.9.9", 1},
	}
	for _, test := range cases {
		if got := compareVersions(test.a, test.b); got != test.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", test.a, test.b, got, test.want)
		}
	}
}

func TestParseReleaseTag(t *testing.T) {
	cases := []struct {
		tag, name, version string
		ok                 bool
	}{
		{"metrics-v1.2.0", "metrics", "1.2.0", true},
		{"my-extension-v0.1.0-beta.1", "my-extension", "0.1.0-beta.1", true},
		{"v1.2.0", "", "", false},
		{"metrics-1.2.0", "", "", false},
		{"metrics-v1.2", "", "", false},
		{"../metrics-v1.2.0", "", "", false},
	}
	for _, test := range cases {
		name, version, ok := parseReleaseTag(test.tag)
		if name != test.name || version != test.version || ok != test.ok {
			t.Fatalf("parseReleaseTag(%q) = %q, %q, %v", test.tag, name, version, ok)
		}
	}
}
