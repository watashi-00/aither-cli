package extension

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func manifestWith(name, version string, compatibility int, requires ...string) string {
	quoted := make([]string, len(requires))
	for i, requirement := range requires {
		quoted[i] = fmt.Sprintf("%q", requirement)
	}
	return fmt.Sprintf(`return {
    name = %q,
    version = %q,
    aither_version = "0.7.0",
    compatibility = %d,
    entrypoint = "init",
    requires = { %s },
    provides = {}
}
`, name, version, compatibility, strings.Join(quoted, ", "))
}

func (fake *fakeGitHub) addReleaseManifest(name, version, manifest string) {
	tarball := makeTarGz(fake.t, []tarEntry{
		{name: "manifest.lua", content: manifest},
		{name: "init.lua", content: officialInit},
	})
	tarballName := fmt.Sprintf("%s-%s.tar.gz", name, version)
	fake.releases = append(fake.releases, fakeRelease{
		tag: fmt.Sprintf("%s-v%s", name, version),
		assets: map[string][]byte{
			tarballName:             tarball,
			tarballName + ".sha256": []byte(sha256Hex(tarball) + "  " + tarballName + "\n"),
		},
	})
}

func writeInstalled(t *testing.T, dir, short, manifest, marker string) {
	t.Helper()
	path := filepath.Join(dir, short)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "manifest.lua"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "init.lua"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertNothingInstalled(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, entry := range entries {
			names[i] = entry.Name()
		}
		t.Fatalf("partial installation left behind: %v", names)
	}
}

func TestOfficialInstallResolvesDependenciesRecursively(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addReleaseManifest("metrics", "0.2.0", manifestWith(
		"dev.aither.metrics", "0.2.0", 1, "dev.aither.logging >= 1.0.0"))
	fake.addRelease("logging", "1.1.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 2 ||
		result.Dependencies[0].Name != "logging" ||
		result.Dependencies[1].Name != "metrics" ||
		result.Dependencies[1].Version != "0.2.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
	for _, short := range []string{"dashboard", "metrics", "logging"} {
		if _, err := os.Stat(filepath.Join(dir, short, "manifest.lua")); err != nil {
			t.Fatalf("%s not installed: %v", short, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("staging left behind: %v", entries)
	}
}

func TestOfficialInstallKeepsSatisfyingInstalledDependency(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addRelease("metrics", "1.0.0")
	fake.addRelease("logging", "1.1.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	// Installed metrics satisfies the restriction and itself
	// requires logging, which is not installed yet.
	writeInstalled(t, dir, "metrics", manifestWith(
		"dev.aither.metrics", "0.5.0", 1, "dev.aither.logging >= 1.0.0"),
		"-- local metrics\n")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 2 ||
		result.Dependencies[0].Name != "logging" ||
		result.Dependencies[1].Name != "metrics" ||
		!result.Dependencies[1].AlreadyInstalled ||
		result.Dependencies[1].Version != "0.5.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
	marker, err := os.ReadFile(filepath.Join(dir, "metrics", "init.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if string(marker) != "-- local metrics\n" {
		t.Fatalf("satisfying dependency was reinstalled: %q", marker)
	}
	if _, err := os.Stat(filepath.Join(dir, "logging", "manifest.lua")); err != nil {
		t.Fatalf("transitive dependency of installed extension missing: %v", err)
	}
}

func TestOfficialInstallReplacesUnsatisfyingInstalledDependency(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addRelease("metrics", "0.2.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	writeInstalled(t, dir, "metrics",
		officialManifest("dev.aither.metrics", "0.0.5"), "-- old metrics\n")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 1 || result.Dependencies[0].AlreadyInstalled ||
		result.Dependencies[0].Version != "0.2.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
	marker, err := os.ReadFile(filepath.Join(dir, "metrics", "init.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if string(marker) != officialInit {
		t.Fatalf("unsatisfying dependency was not replaced: %q", marker)
	}
}

func TestOfficialInstallMissingDependencyInstallsNothing(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.ghost >= 1.0.0"))
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err == nil ||
		!strings.Contains(err.Error(), "dev.aither.dashboard") ||
		!strings.Contains(err.Error(), `"dev.aither.ghost >= 1.0.0"`) ||
		!strings.Contains(err.Error(), "not found in the official repository") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallIncompatibleDependencyInstallsNothing(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addRelease("metrics", "0.2.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err == nil ||
		!strings.Contains(err.Error(), `"dev.aither.metrics >= 1.0.0"`) ||
		!strings.Contains(err.Error(), "0.2.0") ||
		!strings.Contains(err.Error(), "does not satisfy") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallPicksHighestSatisfyingDependencyVersion(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics < 2.0.0"))
	fake.addRelease("metrics", "2.0.0")
	fake.addRelease("metrics", "1.5.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 1 || result.Dependencies[0].Version != "1.5.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallDiamondConstraintsRestartSelection(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1,
		"dev.aither.left >= 1.0.0", "dev.aither.right >= 1.0.0"))
	fake.addReleaseManifest("left", "1.0.0", manifestWith(
		"dev.aither.left", "1.0.0", 1, "dev.aither.shared >= 1.0.0"))
	fake.addReleaseManifest("right", "1.0.0", manifestWith(
		"dev.aither.right", "1.0.0", 1, "dev.aither.shared < 2.0.0"))
	fake.addRelease("shared", "2.0.0")
	fake.addRelease("shared", "1.5.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	versions := map[string]string{}
	for _, dependency := range result.Dependencies {
		versions[dependency.Name] = dependency.Version
	}
	if versions["shared"] != "1.5.0" || len(result.Dependencies) != 3 {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallDependencyCycleInstallsNothing(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("alpha", "1.0.0", manifestWith(
		"dev.aither.alpha", "1.0.0", 1, "dev.aither.beta >= 1.0.0"))
	fake.addReleaseManifest("beta", "1.0.0", manifestWith(
		"dev.aither.beta", "1.0.0", 1, "dev.aither.alpha >= 1.0.0"))
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "alpha", dir, false)
	if err == nil || !strings.Contains(err.Error(), "cycle") ||
		!strings.Contains(err.Error(), "alpha -> beta -> alpha") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallIncompatibleDependencyCompatibility(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addReleaseManifest("metrics", "0.2.0", manifestWith(
		"dev.aither.metrics", "0.2.0", 99))
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err == nil ||
		!strings.Contains(err.Error(), `"dev.aither.metrics >= 0.1.0"`) ||
		!strings.Contains(err.Error(), "compatibility 99") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallDevDependency(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.tracing >= 0.1.0"))
	manifest := officialManifest("dev.aither.tracing", "0.3.0")
	fake.devDirs["tracing"] = &manifest
	fake.archive = devArchive(t, []tarEntry{
		{name: "tracing/manifest.lua", content: manifest},
		{name: "tracing/init.lua", content: officialInit},
	})
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 1 ||
		result.Dependencies[0].Name != "tracing" ||
		result.Dependencies[0].Source != "dev" ||
		result.Dependencies[0].Commit != testHeadSHA {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
	if _, err := os.Stat(filepath.Join(dir, "tracing", "manifest.lua")); err != nil {
		t.Fatal(err)
	}
}

func TestOfficialInstallInvalidInstalledDependencyNeedsForce(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addRelease("metrics", "0.2.0")
	dir := filepath.Join(t.TempDir(), "extensions")
	writeInstalled(t, dir, "metrics", "return { name = \"broken\" }\n", "-- broken\n")
	client := fake.client()
	if _, err := client.Install(context.Background(), "dashboard", dir, false); err == nil ||
		!strings.Contains(err.Error(), "already present") ||
		!strings.Contains(err.Error(), "--force") {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dashboard")); !os.IsNotExist(err) {
		t.Fatalf("dashboard installed despite dependency error, stat err = %v", err)
	}
	if _, err := client.Install(context.Background(), "dashboard", dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics", "manifest.lua")); err != nil {
		t.Fatal(err)
	}
}

func TestOfficialInstallFallsBackToCompatibleDependencyVersion(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "2.0.0", manifestWith(
		"dev.aither.metrics", "2.0.0", 99))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 1 || result.Dependencies[0].Version != "1.0.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialListPrefersStableReleaseOverPrerelease(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addRelease("metrics", "1.0.0")
	fake.addRelease("metrics", "2.0.0-beta.1")
	entries, err := fake.client().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Version != "1.0.0" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestOfficialInstallFallsBackToCompatiblePrerelease(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "2.0.0", manifestWith(
		"dev.aither.metrics", "2.0.0", 99))
	fake.addReleaseManifest("metrics", "1.5.0-beta.1", manifestWith(
		"dev.aither.metrics", "1.5.0-beta.1", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 1 ||
		result.Dependencies[0].Version != "1.5.0-beta.1" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func dependencyVersions(result InstallResult) map[string]string {
	versions := map[string]string{}
	for _, dependency := range result.Dependencies {
		versions[dependency.Name] = dependency.Version
	}
	return versions
}

func TestOfficialInstallBacktracksWhenTransitiveDependencyFails(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "2.0.0", manifestWith(
		"dev.aither.metrics", "2.0.0", 1, "dev.aither.logging >= 99.0.0"))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1, "dev.aither.logging >= 1.0.0"))
	fake.addReleaseManifest("logging", "1.0.0", manifestWith(
		"dev.aither.logging", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	versions := dependencyVersions(result)
	if versions["metrics"] != "1.0.0" || versions["logging"] != "1.0.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallBacktracksRetractingAbandonedConstraints(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1,
		"dev.aither.left >= 1.0.0", "dev.aither.right >= 1.0.0"))
	fake.addReleaseManifest("left", "2.0.0", manifestWith(
		"dev.aither.left", "2.0.0", 1, "dev.aither.shared >= 2.0.0"))
	fake.addReleaseManifest("left", "1.0.0", manifestWith(
		"dev.aither.left", "1.0.0", 1, "dev.aither.shared >= 1.0.0"))
	fake.addReleaseManifest("right", "1.0.0", manifestWith(
		"dev.aither.right", "1.0.0", 1, "dev.aither.shared < 2.0.0"))
	fake.addReleaseManifest("shared", "2.0.0", manifestWith(
		"dev.aither.shared", "2.0.0", 1))
	fake.addReleaseManifest("shared", "1.5.0", manifestWith(
		"dev.aither.shared", "1.5.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	versions := dependencyVersions(result)
	if versions["left"] != "1.0.0" || versions["shared"] != "1.5.0" ||
		versions["right"] != "1.0.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallBacktracksRootVersion(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "2.0.0", manifestWith(
		"dev.aither.dashboard", "2.0.0", 1, "dev.aither.metrics >= 99.0.0"))
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != "1.0.0" || dependencyVersions(result)["metrics"] != "1.0.0" {
		t.Fatalf("result = %+v", result)
	}
}

func TestOfficialInstallBacktrackingExhaustedInstallsNothing(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "2.0.0", manifestWith(
		"dev.aither.metrics", "2.0.0", 1, "dev.aither.logging >= 99.0.0"))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1, "dev.aither.logging >= 98.0.0"))
	fake.addReleaseManifest("logging", "1.0.0", manifestWith(
		"dev.aither.logging", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err == nil || !strings.Contains(err.Error(), "dev.aither.logging") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallBacktracksAroundDependencyCycle(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("alpha", "1.0.0", manifestWith(
		"dev.aither.alpha", "1.0.0", 1, "dev.aither.beta >= 1.0.0"))
	fake.addReleaseManifest("beta", "2.0.0", manifestWith(
		"dev.aither.beta", "2.0.0", 1, "dev.aither.alpha >= 1.0.0"))
	fake.addReleaseManifest("beta", "1.0.0", manifestWith(
		"dev.aither.beta", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "alpha", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if dependencyVersions(result)["beta"] != "1.0.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallDistinctNamespacesDoNotMerge(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1,
		"dev.aither.metrics >= 1.0.0", "com.other.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err == nil || !strings.Contains(err.Error(), "com.other.metrics") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallNamespaceCollisionOnInstallDirectory(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1,
		"dev.aither.metrics >= 1.0.0", "com.other.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "2.0.0", manifestWith(
		"com.other.metrics", "2.0.0", 1))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	_, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err == nil ||
		!strings.Contains(err.Error(), "dev.aither.metrics") ||
		!strings.Contains(err.Error(), "com.other.metrics") {
		t.Fatalf("error = %v", err)
	}
	assertNothingInstalled(t, dir)
}

func TestOfficialInstallInstalledForeignNamespaceIsNotKept(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addReleaseManifest("metrics", "0.2.0", manifestWith(
		"dev.aither.metrics", "0.2.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	writeInstalled(t, dir, "metrics", manifestWith(
		"com.other.metrics", "5.0.0", 1), "-- foreign metrics\n")
	client := fake.client()
	if _, err := client.Install(context.Background(), "dashboard", dir, false); err == nil ||
		!strings.Contains(err.Error(), "com.other.metrics") ||
		!strings.Contains(err.Error(), "--force") {
		t.Fatalf("error = %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(dir, "metrics", "init.lua"))
	if err != nil || string(marker) != "-- foreign metrics\n" {
		t.Fatalf("foreign installation touched: %q, %v", marker, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dashboard")); !os.IsNotExist(err) {
		t.Fatalf("dashboard installed despite namespace conflict, stat err = %v", err)
	}
	result, err := client.Install(context.Background(), "dashboard", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if dependencyVersions(result)["metrics"] != "0.2.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
	manifest, err := Load(filepath.Join(dir, "metrics"))
	if err != nil || manifest.Name != "dev.aither.metrics" {
		t.Fatalf("installed manifest = %+v, %v", manifest, err)
	}
}

func TestOfficialInstallBacktracksSharedVersionOnLateConstraint(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.left >= 1.0.0"))
	fake.addReleaseManifest("left", "1.0.0", manifestWith(
		"dev.aither.left", "1.0.0", 1,
		"dev.aither.shared >= 1.0.0", "dev.aither.right >= 1.0.0"))
	fake.addReleaseManifest("right", "1.0.0", manifestWith(
		"dev.aither.right", "1.0.0", 1, "dev.aither.shared < 2.0.0"))
	fake.addReleaseManifest("shared", "2.0.0", manifestWith(
		"dev.aither.shared", "2.0.0", 1))
	fake.addReleaseManifest("shared", "1.5.0", manifestWith(
		"dev.aither.shared", "1.5.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if dependencyVersions(result)["shared"] != "1.5.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallBacktracksFromInstalledCopyWithBrokenDependencies(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 1.0.0"))
	fake.addReleaseManifest("metrics", "2.0.0", manifestWith(
		"dev.aither.metrics", "2.0.0", 1, "dev.aither.logging >= 1.0.0"))
	fake.addReleaseManifest("logging", "1.0.0", manifestWith(
		"dev.aither.logging", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	writeInstalled(t, dir, "metrics", manifestWith(
		"dev.aither.metrics", "1.5.0", 1, "dev.aither.logging >= 99.0.0"),
		"-- local metrics\n")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	versions := dependencyVersions(result)
	if versions["metrics"] != "2.0.0" || versions["logging"] != "1.0.0" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}

func TestOfficialInstallKeepsInstalledCopyUnderCustomDirectory(t *testing.T) {
	fake := newFakeGitHub(t)
	fake.addReleaseManifest("dashboard", "1.0.0", manifestWith(
		"dev.aither.dashboard", "1.0.0", 1, "dev.aither.metrics >= 0.1.0"))
	fake.addReleaseManifest("metrics", "1.0.0", manifestWith(
		"dev.aither.metrics", "1.0.0", 1))
	dir := filepath.Join(t.TempDir(), "extensions")
	writeInstalled(t, dir, "custom-metrics", manifestWith(
		"dev.aither.metrics", "0.5.0", 1), "-- local metrics\n")
	result, err := fake.client().Install(context.Background(), "dashboard", dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Dependencies) != 1 ||
		!result.Dependencies[0].AlreadyInstalled ||
		result.Dependencies[0].Version != "0.5.0" ||
		filepath.Base(result.Dependencies[0].Path) != "custom-metrics" {
		t.Fatalf("dependencies = %+v", result.Dependencies)
	}
}
