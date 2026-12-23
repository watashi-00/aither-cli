package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/watashi-00/aither-cli/internal/extension"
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
		"functions.lua",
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
		`functions = "functions"`,
		`requires = {}`,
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
	if !strings.Contains(string(rockspec), `"aither.extensions.sample_search.functions"`) ||
		!strings.Contains(string(rockspec), `"functions.lua"`) {
		t.Fatalf("rockspec does not include the functions module:\n%s", rockspec)
	}
	declaration, err := os.ReadFile(filepath.Join(directory, "functions.lua"))
	if err != nil {
		t.Fatal(err)
	}
	functions, err := extension.ParseFunctions(declaration)
	if err != nil {
		t.Fatal(err)
	}
	if len(functions) != 1 ||
		functions[0].Signature() != "run(message?: string) -> table{message: string}" {
		t.Fatalf("scaffold functions = %+v", functions)
	}
	status, err := extension.CheckPath(directory, extension.CurrentCompatibility)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Functions) != 1 || status.Manifest.Functions != "functions" {
		t.Fatalf("scaffold status = %+v", status)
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
	directory := t.TempDir()
	if got := NameFromPath(directory); got != filepath.Base(directory) {
		t.Fatalf("NameFromPath(%q) = %q", directory, got)
	}
	if got := NameFromPath(filepath.Join(directory, "child", "..")); got != filepath.Base(directory) {
		t.Fatalf("NameFromPath(parent) = %q", got)
	}
}

func TestWriteCreatesTargetDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "extensions", "new-extension")
	if _, err := Write(directory, "new-extension"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(directory, "manifest.lua")); err != nil {
		t.Fatal(err)
	}
}
