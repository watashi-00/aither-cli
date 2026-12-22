package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteScaffoldsExtensionWithoutOverwriting(t *testing.T) {
	directory := t.TempDir()
	slug, err := Write(directory, "sample-search")
	if err != nil {
		t.Fatal(err)
	}
	if slug != "sample-search" {
		t.Fatalf("slug = %q", slug)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, entry := range entries {
		got[entry.Name()] = true
	}
	for _, want := range []string{
		"manifest.lua",
		"init.lua",
		"aither-sample-search-1.0.0-1.rockspec",
		"test_extension.lua",
	} {
		if !got[want] {
			t.Fatalf("missing %s in %v", want, got)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(directory, "manifest.lua"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`version = "1.0.0"`,
		`aither_version = "0.7.0"`,
		`compatibility = 1`,
	} {
		if !strings.Contains(string(manifest), want) {
			t.Fatalf("manifest missing %s:\n%s", want, manifest)
		}
	}
	if strings.Contains(string(manifest), "aither_api") {
		t.Fatalf("manifest still uses the legacy range:\n%s", manifest)
	}
	rockspec, err := os.ReadFile(filepath.Join(directory, "aither-sample-search-1.0.0-1.rockspec"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rockspec), "aither.extensions.sample_search") {
		t.Fatalf("rockspec does not name the module:\n%s", rockspec)
	}
	if _, err := Write(directory, "sample-search"); err == nil ||
		!strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("second write error = %v", err)
	}
}

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"Sample Search":       "sample-search",
		"  --weird__name--  ": "weird-name",
		"9lives":              "extension-9lives",
	}
	for input, want := range cases {
		got, err := NormalizeName(input)
		if err != nil || got != want {
			t.Fatalf("NormalizeName(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	if _, err := NormalizeName("---"); err == nil {
		t.Fatal("NormalizeName(---) should fail")
	}
}

func TestNameFromPath(t *testing.T) {
	if got := NameFromPath("extensions/sample-search/"); got != "sample-search" {
		t.Fatalf("NameFromPath = %q", got)
	}
	if got := NameFromPath("."); got != "aither-extension" {
		t.Fatalf("NameFromPath(.) = %q", got)
	}
}
