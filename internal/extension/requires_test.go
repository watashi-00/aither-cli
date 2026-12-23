package extension

import (
	"strings"
	"testing"
)

func TestParseManifestRequires(t *testing.T) {
	manifest, err := Parse([]byte(`return {
    name = "com.example.dashboard",
    version = "1.0.0",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    requires = {
        "dev.aither.metrics >= 0.1.0",
        'dev.aither.tracing < 2.0.0',
        "dev.aither.logging",
    },
    provides = {}
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Requires) != 3 {
		t.Fatalf("requires = %+v", manifest.Requires)
	}
	first := manifest.Requires[0]
	if first.Name != "dev.aither.metrics" || first.Operator != ">=" ||
		first.Version != "0.1.0" || first.ShortName() != "metrics" ||
		first.String() != "dev.aither.metrics >= 0.1.0" {
		t.Fatalf("requirement = %+v", first)
	}
	if !first.SatisfiedBy("0.1.0") || !first.SatisfiedBy("1.2.0") || first.SatisfiedBy("0.0.9") {
		t.Fatal(">= restriction evaluated wrong")
	}
	if manifest.Requires[2].Operator != "" || !manifest.Requires[2].SatisfiedBy("9.9.9") {
		t.Fatalf("bare requirement = %+v", manifest.Requires[2])
	}
}

func TestRequirementOperators(t *testing.T) {
	cases := []struct {
		requirement, version string
		satisfied            bool
	}{
		{"a.b > 1.0.0", "1.0.1", true},
		{"a.b > 1.0.0", "1.0.0", false},
		{"a.b >= 1.0.0", "1.0.0", true},
		{"a.b < 1.0.0", "0.9.9", true},
		{"a.b <= 1.0.0", "1.0.0", true},
		{"a.b <= 1.0.0", "1.0.1", false},
		{"a.b = 1.0.0", "1.0.0", true},
		{"a.b = 1.0.0", "1.0.0+build", true},
		{"a.b=1.0.0", "1.0.0", true},
		{"a.b >= 1.0.0-beta.1", "1.0.0", true},
	}
	for _, test := range cases {
		requirement, err := ParseRequirement(test.requirement)
		if err != nil {
			t.Fatal(err)
		}
		if got := requirement.SatisfiedBy(test.version); got != test.satisfied {
			t.Fatalf("%q satisfied by %q = %v, want %v",
				test.requirement, test.version, got, test.satisfied)
		}
	}
}

func TestParseManifestRequiresRejectsInvalidEntries(t *testing.T) {
	base := `return {
    name = "com.example.dashboard",
    version = "1.0.0",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    requires = %s
}
`
	for name, requires := range map[string]string{
		"not a list":       `"dev.aither.metrics"`,
		"computed":         `dependencies`,
		"number entry":     `{ 3 }`,
		"named entry":      `{ metrics = "dev.aither.metrics" }`,
		"bad operator":     `{ "dev.aither.metrics != 0.1.0" }`,
		"tilde operator":   `{ "dev.aither.metrics ~= 0.1.0" }`,
		"bad version":      `{ "dev.aither.metrics >= 0.1" }`,
		"missing version":  `{ "dev.aither.metrics >=" }`,
		"empty entry":      `{ "" }`,
		"self requirement": `{ "com.example.dashboard >= 1.0.0" }`,
	} {
		content := strings.Replace(base, "%s", requires, 1)
		if _, err := Parse([]byte(content)); err == nil {
			t.Fatalf("%s: Parse should fail", name)
		}
	}
	duplicate := strings.Replace(base, "%s",
		"{},\n    requires = {}", 1)
	if _, err := Parse([]byte(duplicate)); err == nil ||
		!strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("duplicate requires error = %v", err)
	}
}

func TestParseManifestWithoutRequires(t *testing.T) {
	manifest, err := Parse([]byte(`return {
    name = "com.example.search",
    version = "1.0.0",
    aither_version = "0.7.0",
    compatibility = 1,
    entrypoint = "init",
    requires = {}
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Requires) != 0 {
		t.Fatalf("requires = %+v", manifest.Requires)
	}
}

func TestManifestSelfRequirementIsExactNameOnly(t *testing.T) {
	other := manifestWith("com.other.metrics", "1.0.0", 1, "dev.aither.metrics >= 1.0.0")
	if _, err := Parse([]byte(other)); err != nil {
		t.Fatalf("requiring another namespace with the same final segment: %v", err)
	}
	self := manifestWith("dev.aither.metrics", "1.0.0", 1, "dev.aither.metrics >= 1.0.0")
	if _, err := Parse([]byte(self)); err == nil ||
		!strings.Contains(err.Error(), "must not require itself") {
		t.Fatalf("exact self requirement error = %v", err)
	}
}
