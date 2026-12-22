package doctor

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func fakeRunner(outputs map[string]string, failures map[string]bool) CommandRunner {
	return func(ctx context.Context, name string, args ...string) (string, error) {
		key := name + " " + strings.Join(args, " ")
		if failures[key] {
			return outputs[key], fmt.Errorf("exit status 1")
		}
		output, ok := outputs[key]
		if !ok {
			return "", fmt.Errorf("unexpected command %s", key)
		}
		return output, nil
	}
}

func TestEnvironmentAllPass(t *testing.T) {
	run := fakeRunner(map[string]string{
		"git --version":               "git version 2.50.0\n",
		"git config --get user.name":  "Watashi\n",
		"git config --get user.email": "private@example.com\n",
		"gh --version":                "gh version 2.102.0\nhttps://example.invalid\n",
		"gh auth status --active --hostname github.com --json hosts": `{"hosts":{"github.com":[{"state":"success","active":true,"login":"watashi-00","scopes":"repo, read:org, read:packages"}]}}`,
	}, nil)
	checks := runEnvironment(context.Background(), run, nil)
	if len(checks) != 5 {
		t.Fatalf("checks = %+v", checks)
	}
	for _, check := range checks {
		if check.State != Pass {
			t.Fatalf("check %s = %+v", check.Name, check)
		}
		if strings.Contains(check.Detail, "private@example.com") {
			t.Fatalf("doctor leaked the configured email: %+v", check)
		}
	}
}

func TestEnvironmentMissingGitAndGH(t *testing.T) {
	run := fakeRunner(map[string]string{}, map[string]bool{
		"git --version": true,
		"gh --version":  true,
	})
	checks := runEnvironment(context.Background(), run, nil)
	want := []State{Fail, Skip, Fail, Skip, Skip}
	if len(checks) != len(want) {
		t.Fatalf("checks = %+v", checks)
	}
	for i, state := range want {
		if checks[i].State != state {
			t.Fatalf("check %d = %+v, want %s", i, checks[i], state)
		}
	}
}

func TestEnvironmentPackagesScopeWarns(t *testing.T) {
	run := fakeRunner(map[string]string{
		"git --version":               "git version 2.50.0\n",
		"git config --get user.name":  "Watashi\n",
		"git config --get user.email": "private@example.com\n",
		"gh --version":                "gh version 2.102.0\n",
		"gh auth status --active --hostname github.com --json hosts": `{"hosts":{"github.com":[{"state":"success","active":true,"login":"watashi-00","scopes":"repo, read:org"}]}}`,
	}, nil)
	checks := runEnvironment(context.Background(), run, nil)
	last := checks[len(checks)-1]
	if last.Name != "packages access" || last.State != Warn {
		t.Fatalf("last check = %+v", last)
	}
	if !strings.Contains(last.Hint, "read:packages") {
		t.Fatalf("hint = %q", last.Hint)
	}
}

func TestEnvironmentGHAuthFailure(t *testing.T) {
	run := fakeRunner(map[string]string{
		"git --version":               "git version 2.50.0\n",
		"git config --get user.name":  "Watashi\n",
		"git config --get user.email": "private@example.com\n",
		"gh --version":                "gh version 2.102.0\n",
		"gh auth status --active --hostname github.com --json hosts": `{"hosts":{}}`,
	}, nil)
	checks := runEnvironment(context.Background(), run, nil)
	if checks[3].Name != "gh auth" || checks[3].State != Fail {
		t.Fatalf("gh auth check = %+v", checks[3])
	}
}

func TestEnvironmentOldGHAuthStatus(t *testing.T) {
	run := fakeRunner(map[string]string{
		"git --version":               "git version 2.53.0\n",
		"git config --get user.name":  "Watashi\n",
		"git config --get user.email": "private@example.com\n",
		"gh --version":                "gh version 2.46.0\n",
		"gh auth status --active --hostname github.com --json hosts": "unknown flag: --active\n",
		"gh auth status --hostname github.com": "github.com\n" +
			"  ✓ Logged in to github.com account watashi-00 (keyring)\n" +
			"  - Active account: true\n" +
			"  - Token scopes: 'repo', 'read:org', 'read:packages'\n",
	}, map[string]bool{
		"gh auth status --active --hostname github.com --json hosts": true,
	})
	checks := runEnvironment(context.Background(), run, nil)
	for _, check := range checks {
		if check.State != Pass {
			t.Fatalf("check %s = %+v", check.Name, check)
		}
	}
}
