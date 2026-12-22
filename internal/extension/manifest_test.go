package extension

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseThreeVersions(t *testing.T) {
	manifest, err := Parse([]byte(`return {
    name = "com.example.search",
    version = "2.3.1",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    requires = {},
    provides = {}
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "2.3.1" || manifest.AitherVersion != "0.7.0" || manifest.Compatibility != 1 {
		t.Fatalf("manifest = %+v", manifest)
	}
	status := manifest.Check(1)
	if status.Deprecated || !status.Supported || len(status.Warnings) != 0 {
		t.Fatalf("status = %+v", status)
	}
}

func TestDeprecatedStillSupported(t *testing.T) {
	manifest := Manifest{
		Name: "com.example.search", Version: "1.0.0",
		AitherVersion: "0.7.0", Compatibility: 1, Entrypoint: "init",
	}
	status := manifest.Check(2)
	if !status.Deprecated || !status.Supported {
		t.Fatalf("deprecated extension must remain supported: %+v", status)
	}
	if len(status.Warnings) != 1 || !strings.Contains(status.Warnings[0], "still loads") {
		t.Fatalf("warnings = %v", status.Warnings)
	}
}

func TestFutureCompatibilityUnsupported(t *testing.T) {
	manifest := Manifest{
		Name: "com.example.search", Version: "1.0.0",
		AitherVersion: "0.7.0", Compatibility: 3, Entrypoint: "init",
	}
	status := manifest.Check(2)
	if status.Deprecated || status.Supported {
		t.Fatalf("status = %+v", status)
	}
}

func TestLegacyManifestIsReadable(t *testing.T) {
	manifest, err := Parse([]byte(`return {
    name = "com.example.legacy",
    version = "1.0.0",
    aither_api = ">=1, <2",
    entrypoint = "init"
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Compatibility != 1 {
		t.Fatalf("compatibility = %d", manifest.Compatibility)
	}
	status := manifest.Check(1)
	if !status.Supported || len(status.Warnings) != 1 {
		t.Fatalf("status = %+v", status)
	}
	if status := manifest.Check(2); status.Supported || !status.Deprecated {
		t.Fatalf("legacy range should exclude compatibility 2: %+v", status)
	}
}

func TestParseRejectsMissingVersions(t *testing.T) {
	_, err := Parse([]byte(`return {
    name = "com.example.broken",
    version = "1.0.0",
    entrypoint = "init"
}
`))
	if err == nil || !strings.Contains(err.Error(), "aither_version") {
		t.Fatalf("error = %v", err)
	}
}

func TestCheckPath(t *testing.T) {
	directory := t.TempDir()
	content := `return {
    name = "com.example.search",
    version = "1.0.0",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init"
}
`
	if err := os.WriteFile(filepath.Join(directory, "manifest.lua"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := CheckPath(directory, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Deprecated || !status.Supported || status.Manifest.Path == "" {
		t.Fatalf("status = %+v", status)
	}
}
