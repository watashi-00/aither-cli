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
	if err := os.WriteFile(filepath.Join(directory, "init.lua"), []byte("return {}"), 0o644); err != nil {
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

func writeExtension(t *testing.T, manifest string, files map[string]string) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "manifest.lua"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := files["init.lua"]; !ok {
		if err := os.WriteFile(filepath.Join(directory, "init.lua"), []byte("return {}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

const functionsManifest = `return {
    name = "com.example.search",
    version = "1.0.0",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    functions = "functions"
}
`

const functionsDeclaration = `return {
    run = {
        description = "Run the search.",
        params = { message = { type = "string", optional = true } },
        returns = { type = "table", fields = { message = "string" } }
    }
}
`

func TestCheckPathLoadsDeclaredFunctions(t *testing.T) {
	directory := writeExtension(t, functionsManifest,
		map[string]string{"functions.lua": functionsDeclaration})
	status, err := CheckPath(directory, 1)
	if err != nil {
		t.Fatal(err)
	}
	if status.Manifest.Functions != "functions" || len(status.Functions) != 1 ||
		status.Functions[0].Signature() != "run(message?: string) -> table{message: string}" {
		t.Fatalf("status = %+v", status)
	}
}

func TestCheckPathSurfacesUndeclaredFunctionsFile(t *testing.T) {
	manifest := strings.Replace(functionsManifest, "    functions = \"functions\"\n", "", 1)
	directory := writeExtension(t, manifest,
		map[string]string{"functions.lua": functionsDeclaration})
	status, err := CheckPath(directory, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Functions) != 1 {
		t.Fatalf("functions = %+v", status.Functions)
	}
}

func TestCheckPathRejectsMissingOrInvalidFunctions(t *testing.T) {
	missing := writeExtension(t, functionsManifest, nil)
	if _, err := CheckPath(missing, 1); err == nil ||
		!strings.Contains(err.Error(), `functions module "functions"`) {
		t.Fatalf("missing declaration error = %v", err)
	}
	invalid := writeExtension(t, functionsManifest,
		map[string]string{"functions.lua": `return { run = { returns = "date" } }`})
	if _, err := CheckPath(invalid, 1); err == nil ||
		!strings.Contains(err.Error(), "invalid functions declaration") {
		t.Fatalf("invalid declaration error = %v", err)
	}
}

func TestParseRejectsInvalidFunctionsModule(t *testing.T) {
	manifest := strings.Replace(functionsManifest,
		`functions = "functions"`, `functions = "../functions"`, 1)
	if _, err := Parse([]byte(manifest)); err == nil ||
		!strings.Contains(err.Error(), "manifest functions must be a dotted Lua module name") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseManifestTableLiteral(t *testing.T) {
	manifest, err := Parse([]byte(
		`return { name = 'com.example.inline', version = "1.0.0", ` +
			`aither_version = "0.7.0", compatibility = 1, entrypoint = "init" }`))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "com.example.inline" {
		t.Fatalf("manifest = %+v", manifest)
	}
	for name, content := range map[string]string{
		"nested fields do not satisfy the manifest": `return {
			metadata = { name = "com.example.nested", version = "9.9.9" },
			aither_version = "0.7.0", compatibility = 1, entrypoint = "init"
		}`,
		"computed field": `return {
			name = compute_name(), version = "1.0.0",
			aither_version = "0.7.0", compatibility = 1, entrypoint = "init"
		}`,
		"commented requires is not a second list": "--[[\nrequires = {}\n]]\n" + `return {
			name = "com.example.real", version = "1.0.0",
			aither_version = "0.7.0", compatibility = 1, entrypoint = "init",
			requires = { "dev..metrics" }
		}`,
		"fractional compatibility": `return {
			name = "com.example.real", version = "1.0.0",
			aither_version = "0.7.0", compatibility = 1.5, entrypoint = "init"
		}`,
	} {
		if _, err := Parse([]byte(content)); err == nil {
			t.Fatalf("%s: Parse should fail", name)
		}
	}
}

func TestCheckPathRejectsMissingEntrypoint(t *testing.T) {
	directory := writeExtension(t, functionsManifest, map[string]string{
		"functions.lua": functionsDeclaration,
	})
	if err := os.Remove(filepath.Join(directory, "init.lua")); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckPath(directory, 1); err == nil ||
		!strings.Contains(err.Error(), `entrypoint module "init"`) {
		t.Fatalf("missing entrypoint error = %v", err)
	}
}
