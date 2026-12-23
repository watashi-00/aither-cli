// Package extension reads Aither extension manifests without executing
// them. A manifest carries three independent versions: the extension
// version, the Aither release it was created or last updated against,
// and the extension compatibility contract it declares.
package extension

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	// CurrentAitherVersion is the Aither release new scaffolds target.
	CurrentAitherVersion = "0.7.0"
	// CurrentCompatibility is the extension compatibility contract of
	// the current runtime. It only moves when an existing extension API
	// changes or is removed; adding API does not move it.
	CurrentCompatibility = 1
)

// Manifest is the version and identity data declared by manifest.lua.
type Manifest struct {
	Name          string        `json:"name"`
	Version       string        `json:"version"`
	AitherVersion string        `json:"aither_version,omitempty"`
	Compatibility int           `json:"compatibility"`
	Entrypoint    string        `json:"entrypoint"`
	Functions     string        `json:"functions,omitempty"`
	Requires      []Requirement `json:"requires,omitempty"`
	LegacyAPI     string        `json:"legacy_aither_api,omitempty"`
	Path          string        `json:"path,omitempty"`
}

// Status is the result of checking a manifest against a runtime
// compatibility contract. Deprecated extensions remain usable: the
// contract they declared is behind the runtime, but deprecation alone
// never blocks loading.
type Status struct {
	Manifest             Manifest       `json:"manifest"`
	RuntimeCompatibility int            `json:"runtime_compatibility"`
	Deprecated           bool           `json:"deprecated"`
	Supported            bool           `json:"supported"`
	Warnings             []string       `json:"warnings,omitempty"`
	Functions            []FunctionDecl `json:"functions,omitempty"`
}

var (
	stringFieldPattern = regexp.MustCompile(`(?m)^\s*([a-z_]+)\s*=\s*"([^"]*)"\s*,?\s*$`)
	intFieldPattern    = regexp.MustCompile(`(?m)^\s*([a-z_]+)\s*=\s*([0-9]+)\s*,?\s*$`)
	versionPattern     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?$`)
	legacyAPIPattern   = regexp.MustCompile(`^>=\s*([0-9]+)\s*,\s*<\s*([0-9]+)$`)
	namePattern        = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)
	entrypointPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`)
)

// Parse reads the literal fields of a manifest.lua table. It never
// executes Lua: manifests are data for the CLI, and checking one must
// not run extension code.
func Parse(content []byte) (Manifest, error) {
	text := string(content)
	stringsByField := map[string]string{}
	for _, match := range stringFieldPattern.FindAllStringSubmatch(text, -1) {
		if _, exists := stringsByField[match[1]]; exists {
			return Manifest{}, fmt.Errorf("manifest declares %s more than once", match[1])
		}
		stringsByField[match[1]] = match[2]
	}
	intsByField := map[string]int{}
	for _, match := range intFieldPattern.FindAllStringSubmatch(text, -1) {
		if _, exists := intsByField[match[1]]; exists {
			return Manifest{}, fmt.Errorf("manifest declares %s more than once", match[1])
		}
		value, err := strconv.Atoi(match[2])
		if err != nil {
			return Manifest{}, fmt.Errorf("manifest %s is not a valid integer", match[1])
		}
		intsByField[match[1]] = value
	}

	manifest := Manifest{
		Name:          stringsByField["name"],
		Version:       stringsByField["version"],
		AitherVersion: stringsByField["aither_version"],
		Compatibility: intsByField["compatibility"],
		Entrypoint:    stringsByField["entrypoint"],
		Functions:     stringsByField["functions"],
		LegacyAPI:     stringsByField["aither_api"],
	}
	requires, err := parseRequires(content)
	if err != nil {
		return Manifest{}, err
	}
	manifest.Requires = requires
	if manifest.Compatibility == 0 && manifest.LegacyAPI != "" {
		match := legacyAPIPattern.FindStringSubmatch(strings.TrimSpace(manifest.LegacyAPI))
		if match == nil {
			return Manifest{}, fmt.Errorf("manifest aither_api must look like \">=1, <2\"")
		}
		manifest.Compatibility, _ = strconv.Atoi(match[1])
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// Validate checks the three-version manifest contract. A legacy
// aither_api range is accepted while the runtime migrates, but new
// manifests declare aither_version and compatibility directly.
func (m Manifest) Validate() error {
	if !namePattern.MatchString(m.Name) {
		return fmt.Errorf("manifest name must be a valid extension identifier")
	}
	if !versionPattern.MatchString(m.Version) {
		return fmt.Errorf("manifest version must be a semantic version such as 1.0.0")
	}
	if m.AitherVersion != "" && !versionPattern.MatchString(m.AitherVersion) {
		return fmt.Errorf("manifest aither_version must be a semantic version such as %s", CurrentAitherVersion)
	}
	if m.AitherVersion == "" && m.LegacyAPI == "" {
		return fmt.Errorf("manifest requires aither_version, the Aither release it was created or updated against")
	}
	if m.Compatibility <= 0 {
		return fmt.Errorf("manifest compatibility must be a positive integer")
	}
	if !entrypointPattern.MatchString(m.Entrypoint) {
		return fmt.Errorf("manifest entrypoint must be a dotted Lua module name")
	}
	if m.Functions != "" && !entrypointPattern.MatchString(m.Functions) {
		return fmt.Errorf("manifest functions must be a dotted Lua module name")
	}
	for _, requirement := range m.Requires {
		if err := requirement.validate(); err != nil {
			return err
		}
		if requirement.Name == m.Name {
			return fmt.Errorf("manifest must not require itself: %q", requirement.String())
		}
	}
	return nil
}

// Check compares the declared compatibility with the runtime contract.
// Behind means deprecated and still supported. Ahead means the
// extension declares a contract this runtime does not have yet.
func (m Manifest) Check(runtimeCompatibility int) Status {
	if runtimeCompatibility <= 0 {
		runtimeCompatibility = CurrentCompatibility
	}
	status := Status{
		Manifest:             m,
		RuntimeCompatibility: runtimeCompatibility,
		Supported:            true,
	}
	if m.LegacyAPI != "" && m.AitherVersion == "" {
		status.Warnings = append(status.Warnings,
			"legacy aither_api range; declare aither_version and compatibility in the manifest")
	}
	switch {
	case m.Compatibility < runtimeCompatibility:
		status.Deprecated = true
		status.Warnings = append(status.Warnings, fmt.Sprintf(
			"deprecated: extension declares compatibility %d and the runtime contract is %d; it still loads, update the manifest after testing against the changed API",
			m.Compatibility, runtimeCompatibility))
	case m.Compatibility > runtimeCompatibility:
		status.Supported = false
		status.Warnings = append(status.Warnings, fmt.Sprintf(
			"unsupported: extension declares compatibility %d and the runtime contract is %d",
			m.Compatibility, runtimeCompatibility))
	}
	if m.LegacyAPI != "" {
		match := legacyAPIPattern.FindStringSubmatch(strings.TrimSpace(m.LegacyAPI))
		if match != nil {
			maximum, _ := strconv.Atoi(match[2])
			if runtimeCompatibility >= maximum {
				status.Supported = false
				status.Warnings = append(status.Warnings, fmt.Sprintf(
					"unsupported: legacy aither_api %q excludes runtime compatibility %d",
					m.LegacyAPI, runtimeCompatibility))
			}
		}
	}
	return status
}

// Load reads manifest.lua from a directory or a direct manifest path.
func Load(path string) (Manifest, error) {
	if path == "" {
		path = "."
	}
	info, err := os.Stat(path)
	if err != nil {
		return Manifest{}, err
	}
	manifestPath := path
	if info.IsDir() {
		manifestPath = filepath.Join(path, "manifest.lua")
	}
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		return Manifest{}, err
	}
	manifest, err := Parse(content)
	if err != nil {
		return Manifest{}, err
	}
	absolute, err := filepath.Abs(manifestPath)
	if err == nil {
		manifest.Path = absolute
	} else {
		manifest.Path = manifestPath
	}
	return manifest, nil
}

// CheckPath loads and checks one extension directory or manifest.
// The typed function declaration, when the manifest declares one or
// a functions.lua sits next to it, is parsed and validated as part
// of the check; a missing or invalid declaration fails it.
func CheckPath(path string, runtimeCompatibility int) (Status, error) {
	manifest, err := Load(path)
	if err != nil {
		return Status{}, err
	}
	status := manifest.Check(runtimeCompatibility)
	functions, err := manifest.loadDeclaredFunctions()
	if err != nil {
		return Status{}, err
	}
	status.Functions = functions
	return status, nil
}
