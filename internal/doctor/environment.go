package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// CommandRunner runs one local prerequisite command and returns its
// combined output. It exists so environment checks can be tested
// without depending on the host git or gh installation.
type CommandRunner func(ctx context.Context, name string, args ...string) (string, error)

func execRunner(ctx context.Context, name string, args ...string) (string, error) {
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(output), err
}

// RunEnvironment checks the development prerequisites the CLI assumes:
// git installed with an identity, and gh installed and authenticated
// to github.com. It never prints a token or the configured email.
func RunEnvironment(ctx context.Context, onCheck func(Check)) []Check {
	return runEnvironment(ctx, execRunner, onCheck)
}

func runEnvironment(ctx context.Context, run CommandRunner, onCheck func(Check)) []Check {
	var checks []Check
	add := func(check Check) {
		check.Millis = check.Latency.Milliseconds()
		checks = append(checks, check)
		if onCheck != nil {
			onCheck(check)
		}
	}
	timed := func(name string, args ...string) (string, time.Duration, error) {
		start := time.Now()
		output, err := run(ctx, name, args...)
		return strings.TrimSpace(output), time.Since(start), err
	}

	gitVersion, latency, err := timed("git", "--version")
	if err != nil {
		add(Check{
			Name: "git installed", State: Fail, Latency: latency,
			Detail: "git was not found or did not run",
			Hint:   "install git; contributing to Aither assumes git is configured",
		})
		add(Check{Name: "git identity", State: Skip, Detail: "not run, git unavailable"})
	} else {
		add(Check{
			Name: "git installed", State: Pass, Latency: latency,
			Detail: firstLine(gitVersion),
		})
		name, nameLatency, nameErr := timed("git", "config", "--get", "user.name")
		email, emailLatency, emailErr := timed("git", "config", "--get", "user.email")
		latency = nameLatency + emailLatency
		if nameErr != nil || emailErr != nil || name == "" || email == "" {
			add(Check{
				Name: "git identity", State: Fail, Latency: latency,
				Detail: "git user.name or user.email is not configured",
				Hint:   "set git config user.name and git config user.email",
			})
		} else {
			add(Check{
				Name: "git identity", State: Pass, Latency: latency,
				Detail: "user.name and user.email configured",
			})
		}
	}

	ghVersion, latency, err := timed("gh", "--version")
	if err != nil {
		add(Check{
			Name: "gh installed", State: Fail, Latency: latency,
			Detail: "gh was not found or did not run",
			Hint:   "install GitHub CLI; devkits and pull request data assume gh is configured",
		})
		add(Check{Name: "gh auth", State: Skip, Detail: "not run, gh unavailable"})
		add(Check{Name: "packages access", State: Skip, Detail: "not run, gh unavailable"})
		return checks
	}
	add(Check{
		Name: "gh installed", State: Pass, Latency: latency,
		Detail: firstLine(ghVersion),
	})

	output, latency, err := timed("gh", "auth", "status", "--active",
		"--hostname", "github.com", "--json", "hosts")
	entry, found := parseGHAuth(output)
	if err != nil || !found {
		// Older gh releases have neither --active nor --json on auth
		// status. Their plain output carries the same login and scopes.
		plain, plainLatency, plainErr := timed("gh", "auth", "status",
			"--hostname", "github.com")
		latency += plainLatency
		if plainEntry, plainFound := parseGHAuthText(plain); plainFound {
			entry, found = plainEntry, true
		} else if err != nil && plainErr != nil {
			add(Check{
				Name: "gh auth", State: Fail, Latency: latency,
				Detail: "no active github.com account",
				Hint:   "run gh auth login --hostname github.com",
			})
			add(Check{Name: "packages access", State: Skip, Detail: "not run, gh is not authenticated"})
			return checks
		}
	}
	if !found || entry.State != "success" {
		detail := "no active github.com account"
		if found && entry.Error != "" {
			detail = entry.Error
		}
		add(Check{
			Name: "gh auth", State: Fail, Latency: latency,
			Detail: detail,
			Hint:   "run gh auth login --hostname github.com",
		})
		add(Check{Name: "packages access", State: Skip, Detail: "not run, gh is not authenticated"})
		return checks
	}
	add(Check{
		Name: "gh auth", State: Pass, Latency: latency,
		Detail: fmt.Sprintf("authenticated to github.com as %s", entry.Login),
	})
	if hasScope(entry.Scopes, "read:packages") {
		add(Check{
			Name: "packages access", State: Pass,
			Detail: "read:packages scope present for GitHub Packages devkits",
		})
	} else if os.Getenv("GH_TOKEN") != "" || os.Getenv("GITHUB_TOKEN") != "" {
		// Devkit downloads prefer the environment token over the gh
		// account, so refreshing gh would not change what they use.
		add(Check{
			Name: "packages access", State: Warn,
			Detail: "GH_TOKEN or GITHUB_TOKEN is set and will be used for GitHub Packages; its read:packages scope was not verified",
			Hint:   "make sure the environment token is a classic token with read:packages",
		})
	} else {
		add(Check{
			Name: "packages access", State: Warn,
			Detail: "read:packages scope is not present on the active gh token",
			Hint:   "run gh auth refresh --hostname github.com --scopes read:packages, or set GH_TOKEN to a classic token with read:packages",
		})
	}
	return checks
}

type ghAuthEntry struct {
	State  string `json:"state"`
	Error  string `json:"error"`
	Active bool   `json:"active"`
	Login  string `json:"login"`
	Scopes string `json:"scopes"`
}

func parseGHAuth(output string) (ghAuthEntry, bool) {
	var payload struct {
		Hosts map[string][]ghAuthEntry `json:"hosts"`
	}
	if err := json.Unmarshal([]byte(output), &payload); err != nil {
		return ghAuthEntry{}, false
	}
	for _, entry := range payload.Hosts["github.com"] {
		if entry.Active {
			return entry, true
		}
	}
	return ghAuthEntry{}, false
}

func parseGHAuthText(output string) (ghAuthEntry, bool) {
	var entries []ghAuthEntry
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "Logged in to github.com account ") {
			rest := strings.SplitN(line, "Logged in to github.com account ", 2)[1]
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				entries = append(entries, ghAuthEntry{
					Login: fields[0], State: "success",
				})
			}
			continue
		}
		if len(entries) == 0 {
			continue
		}
		current := &entries[len(entries)-1]
		if strings.Contains(line, "Active account:") {
			current.Active = strings.Contains(line, "true")
		}
		if strings.Contains(line, "Token scopes:") {
			current.Scopes = strings.TrimSpace(strings.SplitN(line, "Token scopes:", 2)[1])
		}
	}
	for _, entry := range entries {
		if entry.Active {
			return entry, true
		}
	}
	if len(entries) == 1 {
		// Very old gh releases do not print the active marker; a
		// single logged-in account is the active one.
		entries[0].Active = true
		return entries[0], true
	}
	return ghAuthEntry{}, false
}

func hasScope(scopes, want string) bool {
	for _, scope := range strings.Split(scopes, ",") {
		scope = strings.Trim(strings.TrimSpace(scope), "'\"")
		if scope == want {
			return true
		}
	}
	return false
}

func firstLine(output string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	return strings.TrimSpace(line)
}
