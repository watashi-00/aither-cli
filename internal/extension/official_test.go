package extension

import (
	"context"
	"crypto/sha256"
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

const officialManifest = `return {
    name = "io.github.watashi-00.metrics",
    version = "1.2.0",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    requires = {},
    provides = {}
}
`

const officialInit = `return {
    initialize = function(runtime, config)
        return {}
    end
}
`

func sha256Hex(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// officialServer serves an index plus the files it references. mutate
// can corrupt the index or the served files before the server starts.
func officialServer(t *testing.T, mutate func(index *OfficialIndex, files map[string]string)) *httptest.Server {
	t.Helper()
	files := map[string]string{
		"extensions/metrics/manifest.lua": officialManifest,
		"extensions/metrics/init.lua":     officialInit,
		"extensions/metrics/lib/util.lua": "return {}\n",
	}
	index := OfficialIndex{Entries: []OfficialEntry{{
		Name:          "metrics",
		Package:       "io.github.watashi-00.metrics",
		Version:       "1.2.0",
		AitherVersion: "0.7.0",
		Compatibility: 1,
		Path:          "extensions/metrics",
		Files: []OfficialFile{
			{Path: "extensions/metrics/manifest.lua", SHA256: sha256Hex(officialManifest)},
			{Path: "extensions/metrics/init.lua", SHA256: sha256Hex(officialInit)},
			{Path: "extensions/metrics/lib/util.lua", SHA256: sha256Hex("return {}\n")},
		},
	}}}
	if mutate != nil {
		mutate(&index, files)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relative := strings.TrimPrefix(r.URL.Path, "/")
		if relative == "index.json" {
			_ = json.NewEncoder(w).Encode(index)
			return
		}
		content, ok := files[relative]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, content)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestOfficialListAndResolve(t *testing.T) {
	server := officialServer(t, nil)
	client := NewOfficialClient(server.URL)
	index, err := client.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(index.Entries) != 1 || index.Entries[0].Name != "metrics" ||
		index.Entries[0].Package != "io.github.watashi-00.metrics" {
		t.Fatalf("index = %+v", index)
	}
	entry, err := index.Resolve("metrics")
	if err != nil || entry.Version != "1.2.0" {
		t.Fatalf("entry = %+v, err = %v", entry, err)
	}
	if _, err := index.Resolve("missing"); err == nil ||
		!strings.Contains(err.Error(), "available: metrics") {
		t.Fatalf("resolve missing error = %v", err)
	}
}

func TestOfficialInstall(t *testing.T) {
	server := officialServer(t, nil)
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := NewOfficialClient(server.URL).Install(context.Background(), "metrics", dir, false)
	if err != nil {
		t.Fatal(err)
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
	if !result.Status.Supported || result.Status.Manifest.Name != "io.github.watashi-00.metrics" {
		t.Fatalf("status = %+v", result.Status)
	}
	if !strings.HasSuffix(result.Status.Manifest.Path,
		filepath.Join("metrics", "manifest.lua")) {
		t.Fatalf("manifest path = %s", result.Status.Manifest.Path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("staging directory left behind: %v", entries)
	}
}

func TestOfficialInstallRefusesOverwriteWithoutForce(t *testing.T) {
	server := officialServer(t, nil)
	dir := t.TempDir()
	client := NewOfficialClient(server.URL)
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

func TestOfficialInstallChecksumMismatchLeavesNothing(t *testing.T) {
	server := officialServer(t, func(index *OfficialIndex, files map[string]string) {
		// Corrupt a served file after its checksum was indexed.
		files["extensions/metrics/init.lua"] = "return { tampered = true }\n"
	})
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := NewOfficialClient(server.URL).Install(context.Background(), "metrics", dir, false)
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics")); !os.IsNotExist(err) {
		t.Fatalf("partial installation left behind, stat err = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging directory left behind: %v", entries)
	}
}

func TestOfficialInstallChecksumMismatchKeepsPreviousWithForce(t *testing.T) {
	good := officialServer(t, nil)
	dir := t.TempDir()
	if _, err := NewOfficialClient(good.URL).Install(context.Background(), "metrics", dir, false); err != nil {
		t.Fatal(err)
	}
	bad := officialServer(t, func(index *OfficialIndex, files map[string]string) {
		files["extensions/metrics/init.lua"] = "tampered\n"
	})
	if _, err := NewOfficialClient(bad.URL).Install(context.Background(), "metrics", dir, true); err == nil {
		t.Fatal("expected checksum failure")
	}
	content, err := os.ReadFile(filepath.Join(dir, "metrics", "init.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != officialInit {
		t.Fatalf("previous installation was modified: %q", content)
	}
}

func TestOfficialInstallRejectsTraversal(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(index *OfficialIndex, files map[string]string)
	}{
		{"file escapes entry", func(index *OfficialIndex, files map[string]string) {
			index.Entries[0].Files = append(index.Entries[0].Files, OfficialFile{
				Path: "extensions/metrics/../../evil.lua", SHA256: sha256Hex("evil"),
			})
		}},
		{"file outside entry path", func(index *OfficialIndex, files map[string]string) {
			index.Entries[0].Files = append(index.Entries[0].Files, OfficialFile{
				Path: "extensions/other/evil.lua", SHA256: sha256Hex("evil"),
			})
		}},
		{"absolute file path", func(index *OfficialIndex, files map[string]string) {
			index.Entries[0].Files = append(index.Entries[0].Files, OfficialFile{
				Path: "/etc/evil.lua", SHA256: sha256Hex("evil"),
			})
		}},
		{"entry path traversal", func(index *OfficialIndex, files map[string]string) {
			index.Entries[0].Path = "../metrics"
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := officialServer(t, test.mutate)
			dir := t.TempDir()
			if _, err := NewOfficialClient(server.URL).Install(
				context.Background(), "metrics", dir, false); err == nil {
				t.Fatal("expected traversal to be refused")
			}
			if _, err := os.Stat(filepath.Join(dir, "metrics")); !os.IsNotExist(err) {
				t.Fatalf("installation left behind, stat err = %v", err)
			}
		})
	}
	dir := t.TempDir()
	server := officialServer(t, nil)
	if _, err := NewOfficialClient(server.URL).Install(
		context.Background(), "../metrics", dir, false); err == nil {
		t.Fatal("expected traversal name to be refused")
	}
}

func TestOfficialInstallRejectsInvalidManifest(t *testing.T) {
	broken := "return { name = \"io.github.watashi-00.metrics\" }\n"
	server := officialServer(t, func(index *OfficialIndex, files map[string]string) {
		files["extensions/metrics/manifest.lua"] = broken
		index.Entries[0].Files[0].SHA256 = sha256Hex(broken)
	})
	dir := t.TempDir()
	_, err := NewOfficialClient(server.URL).Install(context.Background(), "metrics", dir, false)
	if err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics")); !os.IsNotExist(err) {
		t.Fatalf("invalid installation left behind, stat err = %v", err)
	}
}

func TestOfficialBaseURLFromEnv(t *testing.T) {
	t.Setenv(OfficialBaseURLEnv, "https://example.invalid/extensions/")
	if got := NewOfficialClient("").BaseURL; got != "https://example.invalid/extensions" {
		t.Fatalf("base URL = %s", got)
	}
	if got := NewOfficialClient("https://example.invalid/flag").BaseURL; got != "https://example.invalid/flag" {
		t.Fatalf("flag base URL = %s", got)
	}
}
