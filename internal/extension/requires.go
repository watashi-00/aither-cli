package extension

import (
	"fmt"
	"regexp"
	"strings"
)

// Requirement is one declared dependency on another extension, as
// written in the manifest requires list: a name and an optional
// version restriction such as "dev.aither.metrics >= 0.1.0". A bare
// name accepts any version. Operators are >, >=, <, <=, and =.
type Requirement struct {
	Name     string `json:"name"`
	Operator string `json:"operator,omitempty"`
	Version  string `json:"version,omitempty"`
}

// String renders the requirement as declared, normalized to single
// spaces: "dev.aither.metrics >= 0.1.0".
func (r Requirement) String() string {
	if r.Operator == "" {
		return r.Name
	}
	return r.Name + " " + r.Operator + " " + r.Version
}

// ShortName is the final name segment, which is how the official
// repository and the install directory name the extension:
// "dev.aither.metrics" is looked up as the official "metrics". The
// identity a requirement declares is the full Name; another
// namespace with the same final segment is a different extension.
func (r Requirement) ShortName() string {
	if index := strings.LastIndex(r.Name, "."); index >= 0 {
		return r.Name[index+1:]
	}
	return r.Name
}

// SatisfiedBy reports whether an installed or candidate version
// meets the restriction.
func (r Requirement) SatisfiedBy(version string) bool {
	if r.Operator == "" {
		return true
	}
	comparison := compareVersions(version, r.Version)
	switch r.Operator {
	case ">":
		return comparison > 0
	case ">=":
		return comparison >= 0
	case "<":
		return comparison < 0
	case "<=":
		return comparison <= 0
	case "=":
		return comparison == 0
	default:
		return false
	}
}

var requirementPattern = regexp.MustCompile(
	`^([A-Za-z][A-Za-z0-9_.-]*?)(?:\s*(>=|<=|>|<|=)\s*([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?))?$`)

// ParseRequirement parses one requires entry.
func ParseRequirement(text string) (Requirement, error) {
	match := requirementPattern.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return Requirement{}, fmt.Errorf(
			"requirement %q must look like \"dev.aither.metrics >= 0.1.0\" with operator >, >=, <, <=, or =", text)
	}
	requirement := Requirement{Name: match[1], Operator: match[2], Version: match[3]}
	if err := requirement.validate(); err != nil {
		return Requirement{}, err
	}
	return requirement, nil
}

func (r Requirement) validate() error {
	if !namePattern.MatchString(r.Name) {
		return fmt.Errorf("requirement name %q must be a valid extension identifier", r.Name)
	}
	switch r.Operator {
	case "":
		if r.Version != "" {
			return fmt.Errorf("requirement %q declares a version without an operator", r.Name)
		}
	case ">", ">=", "<", "<=", "=":
		if !versionPattern.MatchString(r.Version) {
			return fmt.Errorf("requirement %q must restrict to a semantic version such as 0.1.0", r.String())
		}
	default:
		return fmt.Errorf("requirement %q uses unknown operator %q; expected >, >=, <, <=, or =", r.Name, r.Operator)
	}
	return nil
}

// parseRequires reads the requires list of a manifest table literal.
func parseRequires(value luaValue) ([]Requirement, error) {
	if value.kind != luaTable {
		return nil, fmt.Errorf("manifest requires must be a list of requirement strings")
	}
	requirements := make([]Requirement, 0, len(value.entries))
	for _, entry := range value.entries {
		if entry.key != nil || entry.value.kind != luaString {
			return nil, fmt.Errorf("manifest requires entries must be requirement strings")
		}
		requirement, err := ParseRequirement(entry.value.str)
		if err != nil {
			return nil, fmt.Errorf("manifest requires: %w", err)
		}
		requirements = append(requirements, requirement)
	}
	return requirements, nil
}
