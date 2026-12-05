package scripts_test

// nested-modules decides whether the gate and CI vet, test and lint twinkit
// and the template module, so a wrong answer silently skips them. These cases
// run the real script against a throwaway repo and compare the modules it
// lists. As with select-tests, the direction that must never regress is "too
// few": a change it cannot work out runs both.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func nestedModules(t *testing.T, root string, args ...string) []string {
	t.Helper()
	script, err := filepath.Abs("nested-modules")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GOWORK=off", "GOFLAGS=")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	t.Logf("nested-modules stderr: %s", stderr.String())
	if err != nil {
		t.Fatalf("nested-modules list exited with %v", err)
	}
	return strings.Fields(string(out))
}

func TestNestedModules(t *testing.T) {
	both := []string{"twinkit", "docs/TWIN_TEMPLATE"}
	tests := []struct {
		name   string
		change func(t *testing.T, root string)
		base   string
		noBase bool
		want   []string
	}{
		{
			name: "a twinkit change runs twinkit and the template built on it",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twinkit/state/state.go"), "package state\n\nconst X = 1\n")
				commitAll(t, root)
			},
			want: both,
		},
		{
			name: "a template change runs the template only",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "docs/TWIN_TEMPLATE/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
			want: []string{"docs/TWIN_TEMPLATE"},
		},
		{
			name: "a docs change outside the template runs neither",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "docs/guide.md"), "# Guide, edited\n")
				commitAll(t, root)
			},
		},
		{
			name: "a PostHog-only change runs neither",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
		},
		{
			name:   "no base, as in the nightly run, runs both",
			change: func(t *testing.T, root string) {},
			noBase: true,
			want:   both,
		},
		{
			name: "a base that does not resolve runs both",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
			base: "no-such-ref",
			want: both,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := newFixture(t)
			write(t, filepath.Join(root, "docs/TWIN_TEMPLATE/internal/api/api.go"), "package api\n")
			commitAll(t, root)
			git(t, root, "branch", "-q", "-f", "base")
			tc.change(t, root)
			args := []string{"list"}
			if !tc.noBase {
				base := tc.base
				if base == "" {
					base = "base"
				}
				args = append(args, base)
			}
			if got := nestedModules(t, root, args...); !slices.Equal(got, tc.want) {
				t.Errorf("listed %v, want %v", got, tc.want)
			}
		})
	}
}
