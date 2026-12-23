package devkit

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func formatVersion(base string, pr int, commit string) string {
	if len(commit) > 12 {
		commit = commit[:12]
	}
	return fmt.Sprintf("%s-pr.%d.%s", base, pr, strings.ToLower(commit))
}

func TestParseVersion(t *testing.T) {
	version := formatVersion("0.7.0", 270, "ABCDEF0123456789")
	if version != "0.7.0-pr.270.abcdef012345" {
		t.Fatalf("version = %q", version)
	}
	base, pr, commit, ok := ParseVersion(version)
	if !ok || base != "0.7.0" || pr != 270 || commit != "abcdef012345" {
		t.Fatalf("parsed = %q %d %q %v", base, pr, commit, ok)
	}
	if _, _, _, ok := ParseVersion("0.7.0"); ok {
		t.Fatal("release version must not parse as a pull request devkit")
	}
}

func npmTarball(t *testing.T, metadata Metadata) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	payload, err := json.Marshal(map[string]any{
		"name":         "@watashi-00/aither-devkit-js-linux-x64",
		"version":      formatVersion(metadata.BaseVersion, metadata.PRNumber, metadata.Commit),
		"aitherDevkit": metadata,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.WriteHeader(&tar.Header{
		Name: "package/package.json", Mode: 0o644, Size: int64(len(payload)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarWriter.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func javaJar(t *testing.T, metadata Metadata) []byte {
	t.Helper()
	var buffer bytes.Buffer
	zipWriter := zip.NewWriter(&buffer)
	handle, err := zipWriter.Create("aither-devkit.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(handle).Encode(metadata); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestListAndDownloadDevkits(t *testing.T) {
	commit := "abcdef0123456789"
	version := formatVersion("0.7.0", 270, commit)
	jsMetadata := Metadata{
		ID: "js-linux-x64", Kind: "js", Platform: "linux-x64",
		BaseVersion: "0.7.0", PRNumber: 270, Commit: commit, Author: "watashi-00",
	}
	javaMetadata := Metadata{
		ID: "java", Kind: "java", BaseVersion: "0.7.0",
		PRNumber: 270, Commit: commit, Author: "watashi-00",
	}
	tarball := npmTarball(t, jsMetadata)
	jar := javaJar(t, javaMetadata)
	integritySum := sha512.Sum512(tarball)
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(integritySum[:])

	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/watashi-00/Aither/pulls", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"number":270,"title":"Dead code sweep","state":"open","html_url":"https://github.com/watashi-00/Aither/pull/270","user":{"login":"watashi-00"},"head":{"sha":%q,"ref":"chore/dead-code"},"updated_at":"2026-12-22T12:00:00Z"}]`, commit)
	})
	mux.HandleFunc("/users/watashi-00/packages", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("package_type") == "npm" {
			fmt.Fprint(w, `[{"name":"aither-devkit-js-linux-x64","package_type":"npm"}]`)
			return
		}
		fmt.Fprint(w, `[{"name":"io.github.watashi-00.aither-devkit-java","package_type":"maven"}]`)
	})
	mux.HandleFunc("/users/watashi-00/packages/npm/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"id":1,"name":%q,"created_at":"2026-12-22T12:01:00Z"}]`, version)
	})
	mux.HandleFunc("/users/watashi-00/packages/maven/io.github.watashi-00.aither-devkit-java/versions", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"id":2,"name":%q,"created_at":"2026-12-22T12:02:00Z"}]`, version)
	})
	mux.HandleFunc("/@watashi-00%2Faither-devkit-js-linux-x64", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"versions":{%q:{"name":"@watashi-00/aither-devkit-js-linux-x64","version":%q,"dist":{"tarball":%q,"integrity":%q}}}}`,
			version, version, server.URL+"/tarball.tgz", integrity)
	})
	mux.HandleFunc("/tarball.tgz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(tarball)
	})
	jarPath := "/watashi-00/Aither/io/github/watashi-00/aither-devkit-java/" + version +
		"/aither-devkit-java-" + version + ".jar"
	mux.HandleFunc(jarPath, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(jar)
	})
	mux.HandleFunc(jarPath+".sha256", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  aither-devkit-java-%s.jar\n", sha256Hex(jar), version)
	})
	server = httptest.NewServer(mux)
	defer server.Close()

	client := &Client{
		HTTP: server.Client(), APIBase: server.URL,
		NPMRegistry: server.URL, MavenRegistry: server.URL,
		Owner: "watashi-00", Repository: "Aither", Token: "test-token",
	}
	result, err := client.List(context.Background(), Filter{PR: 270, Version: "0.7.0"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("entries = %+v warnings=%v", result.Entries, result.Warnings)
	}
	for _, entry := range result.Entries {
		if entry.Author != "watashi-00" || !entry.Current || entry.Commit != "abcdef012345" {
			t.Fatalf("entry = %+v", entry)
		}
	}
	selected, err := SelectLatest(result.Entries, nil)
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	downloads, err := client.DownloadMany(context.Background(), selected, directory, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(downloads) != 2 {
		t.Fatalf("downloads = %+v", downloads)
	}
	for _, download := range downloads {
		if download.ChecksumSHA256 == "" {
			t.Fatalf("download has no checksum: %+v", download)
		}
		if _, err := os.Stat(download.Path); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(download.MetadataPath); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(download.Path, filepath.Join("pr-270", version)) {
			t.Fatalf("download path = %q", download.Path)
		}
	}
	if _, err := client.Download(context.Background(), selected[0], directory, false); err == nil ||
		!strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second download error = %v", err)
	}
}

func TestDownloadRejectsChecksumMismatch(t *testing.T) {
	commit := "abcdef0123456789"
	version := formatVersion("0.7.0", 270, commit)
	metadata := Metadata{
		ID: "java", Kind: "java", BaseVersion: "0.7.0",
		PRNumber: 270, Commit: commit, Author: "watashi-00",
	}
	jar := javaJar(t, metadata)
	jarPath := "/watashi-00/Aither/io/github/watashi-00/aither-devkit-java/" + version +
		"/aither-devkit-java-" + version + ".jar"
	mux := http.NewServeMux()
	mux.HandleFunc(jarPath, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(jar)
	})
	mux.HandleFunc(jarPath+".sha256", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  aither-devkit-java-%s.jar\n", strings.Repeat("0", 64), version)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := &Client{
		HTTP: server.Client(), APIBase: server.URL,
		NPMRegistry: server.URL, MavenRegistry: server.URL,
		Owner: "watashi-00", Repository: "Aither", Token: "test-token",
	}
	entry := Entry{
		ID: "java", Kind: "java", PackageType: "maven", Version: version,
		BaseVersion: "0.7.0", PRNumber: 270, Commit: "abcdef012345",
		catalog: Catalog()[4],
	}
	if _, err := client.Download(context.Background(), entry, t.TempDir(), false); err == nil ||
		!strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("download error = %v", err)
	}
}

func TestRetentionPlan(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	entries := []Entry{
		{ID: "java", PRNumber: 1, PRState: "open", PublishedAt: now.Add(-8 * 24 * time.Hour)},
		{ID: "java", PRNumber: 1, PRState: "open", PublishedAt: now.Add(-9 * 24 * time.Hour)},
		{ID: "java", PRNumber: 2, PRState: "merged", PublishedAt: now.Add(-15 * 24 * time.Hour)},
		{ID: "java", PRNumber: 3, PRState: "open", PublishedAt: now.Add(-30 * 24 * time.Hour)},
	}
	candidates := RetentionPlan(entries, now)
	if len(candidates) != 2 {
		t.Fatalf("candidates = %+v", candidates)
	}
}

func TestFilterStateAndSelectLatestByPublication(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	entries := []Entry{
		{ID: "java", PRNumber: 2, PRState: "open", Version: "older-pr", PublishedAt: now},
		{ID: "java", PRNumber: 3, PRState: "merged", Version: "newer-pr", PublishedAt: now.Add(-time.Hour)},
		{ID: "java", PRNumber: 4, Version: "unknown", PublishedAt: now},
	}
	if (Filter{State: "open"}).matches(entries[1]) ||
		(Filter{State: "open"}).matches(entries[2]) ||
		!(Filter{State: "closed"}).matches(entries[1]) {
		t.Fatal("state filter does not match pull request state")
	}
	selected, err := SelectLatest(entries[:2], []string{"java"})
	if err != nil {
		t.Fatal(err)
	}
	if selected[0].Version != "older-pr" {
		t.Fatalf("selected = %+v, want most recently published", selected)
	}
}

func TestRetentionSupersededClockStartsAtNewerBuild(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	entries := []Entry{
		{ID: "java", PRNumber: 1, PRState: "open", Version: "new", PublishedAt: now.Add(-24 * time.Hour)},
		{ID: "java", PRNumber: 1, PRState: "open", Version: "old", PublishedAt: now.Add(-8 * 24 * time.Hour)},
	}
	if candidates := RetentionPlan(entries, now); len(candidates) != 0 {
		t.Fatalf("candidates = %+v, want none until the newer build is 7 days old", candidates)
	}
}
