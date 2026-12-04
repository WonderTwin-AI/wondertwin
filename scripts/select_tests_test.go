package scripts_test

// select-tests decides which packages the gate and CI test, so a wrong
// answer silently skips tests. These cases run the real script against a
// throwaway module and repo and compare what it prints, rather than reading
// its source. The direction that must never regress is "too few": every
// case that cannot be worked out has to print ./... .

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixtureModule = "example.com/fixture"

// fixtureFiles is a small copy of the repo's shape: two app emulators, the
// platform set, a shared kit, a non-platform internal package that imports
// an app emulator, and docs.
var fixtureFiles = map[string]string{
	"go.mod":                                     "module " + fixtureModule + "\n\ngo 1.22\n",
	"twinkit/state/state.go":                     "package state\n",
	"internal/registry/registry.go":              "package registry\n",
	"internal/manifest/manifest.go":              "package manifest\n",
	"internal/config/config.go":                  "package config\n",
	"schemas/schemas.go":                         "package schemas\n",
	"scripts/scripts.go":                         "package scripts\n",
	"cmd/wt/main.go":                             "package main\n\nfunc main() {}\n",
	"twin-posthog/internal/api/api.go":           "package api\n",
	"twin-posthog/cmd/twin-posthog/main.go":      "package main\n\nimport _ \"" + fixtureModule + "/twin-posthog/internal/api\"\n\nfunc main() {}\n",
	"twin-posthog/README.md":                     "# posthog\n",
	"twin-stripe/api/api.go":                     "package api\n",
	"twin-stripe/twin-manifest.json":             "{}\n",
	"twin-plaid/internal/seed/seed.go":           "package seed\n\nimport _ \"embed\"\n\n//go:embed institutions.json\nvar Institutions []byte\n",
	"twin-plaid/internal/seed/institutions.json": "[]\n",
	// Imports an app emulator from outside it, only from a test.
	"internal/bridge/bridge.go":      "package bridge\n",
	"internal/bridge/bridge_test.go": "package bridge\n\nimport _ \"" + fixtureModule + "/twin-stripe/api\"\n",
	"docs/guide.md":                  "# guide\n",
	"README.md":                      "# fixture\n",
	"Makefile":                       "test:\n",
}

var platformSet = []string{
	"cmd/wt",
	"internal/manifest",
	"internal/registry",
	"schemas",
	"scripts",
}

// newFixture commits fixtureFiles on main and checks out a feature branch.
func newFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for path, content := range fixtureFiles {
		write(t, filepath.Join(root, filepath.FromSlash(path)), content)
	}
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "add", "-A")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "base")
	git(t, root, "checkout", "-q", "-b", "feature")
	return root
}

func commitAll(t *testing.T, root string) {
	t.Helper()
	git(t, root, "add", "-A")
	git(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "change")
}

// selectTests runs the real script from root and returns its stdout lines
// with the fixture module prefix trimmed.
func selectTests(t *testing.T, root string, args ...string) []string {
	t.Helper()
	script, err := filepath.Abs("select-tests")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GOWORK=off", "GOFLAGS=")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	t.Logf("select-tests stderr: %s", stderr.String())
	if err != nil {
		t.Fatalf("select-tests exited with %v; it must always exit 0", err)
	}
	var got []string
	for _, line := range strings.Fields(string(out)) {
		got = append(got, strings.TrimPrefix(line, fixtureModule+"/"))
	}
	return got
}

func withPlatform(extra ...string) []string {
	want := append(slices.Clone(platformSet), extra...)
	slices.Sort(want)
	return want
}

func TestSelectTests(t *testing.T) {
	everything := []string{"./..."}
	tests := []struct {
		name   string
		change func(t *testing.T, root string)
		base   string
		want   []string
	}{
		{
			name: "a PostHog-only change selects only twin-posthog and the platform set",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
			want: withPlatform("twin-posthog/cmd/twin-posthog", "twin-posthog/internal/api"),
		},
		{
			name: "a non-code file under an app emulator selects that app emulator",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/README.md"), "# posthog, edited\n")
				commitAll(t, root)
			},
			want: withPlatform("twin-posthog/cmd/twin-posthog", "twin-posthog/internal/api"),
		},
		{
			name: "a manifest change selects its app emulator and its importers",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-stripe/twin-manifest.json"), "{\"v\": 2}\n")
				commitAll(t, root)
			},
			want: withPlatform("internal/bridge", "twin-stripe/api"),
		},
		{
			name: "an embedded file change selects the package that embeds it",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-plaid/internal/seed/institutions.json"), "[1]\n")
				commitAll(t, root)
			},
			want: withPlatform("twin-plaid/internal/seed"),
		},
		{
			name: "a twinkit change selects everything",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twinkit/state/state.go"), "package state\n\nconst X = 1\n")
				commitAll(t, root)
			},
			want: everything,
		},
		{
			name: "a change to shared internal code selects everything",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "internal/config/config.go"), "package config\n\nconst X = 1\n")
				commitAll(t, root)
			},
			want: everything,
		},
		{
			name: "an unclassified top-level file selects everything",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "Makefile"), "test:\n\techo\n")
				commitAll(t, root)
			},
			want: everything,
		},
		{
			name: "a docs-only change selects only the platform set",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "docs/guide.md"), "# guide, edited\n")
				write(t, filepath.Join(root, "README.md"), "# fixture, edited\n")
				commitAll(t, root)
			},
			want: withPlatform(),
		},
		{
			name: "an uncommitted, untracked file counts",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
				write(t, filepath.Join(root, "twinkit/state/new.go"), "package state\n")
			},
			want: everything,
		},
		{
			name: "a deleted app emulator selects everything",
			change: func(t *testing.T, root string) {
				git(t, root, "rm", "-q", "-r", "twin-plaid")
				commitAll(t, root)
			},
			want: everything,
		},
		{
			name: "a base that does not resolve selects everything",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
			base: "origin/no-such-branch",
			want: everything,
		},
		{
			name:   "an empty diff selects everything",
			change: func(t *testing.T, root string) {},
			want:   everything,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := newFixture(t)
			tc.change(t, root)
			base := tc.base
			if base == "" {
				base = "main"
			}
			if got := selectTests(t, root, base); !slices.Equal(got, tc.want) {
				t.Errorf("selected\n  %v\nwant\n  %v", got, tc.want)
			}
		})
	}
}

// Outside a git checkout the diff cannot be computed at all.
func TestSelectTestsOutsideARepo(t *testing.T) {
	root := t.TempDir()
	for path, content := range fixtureFiles {
		write(t, filepath.Join(root, filepath.FromSlash(path)), content)
	}
	if got := selectTests(t, root, "main"); !slices.Equal(got, []string{"./..."}) {
		t.Errorf("selected %v, want [./...]", got)
	}
}

// --module answers whether a nested module's own tests need to run. The
// direction that must not regress is the same: a change it cannot read
// runs the module's tests rather than skipping them.
func TestSelectTestsModule(t *testing.T) {
	everything := []string{"./..."}
	tests := []struct {
		name   string
		change func(t *testing.T, root string)
		base   string
		want   []string
	}{
		{
			name: "a twinkit change runs twinkit",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twinkit/state/state.go"), "package state\n\nconst X = 1\n")
				commitAll(t, root)
			},
			want: everything,
		},
		{
			name: "a twinkit dependency bump runs twinkit",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twinkit/go.sum"), "example.com/dep v1.0.0 h1:x\n")
				commitAll(t, root)
			},
			want: everything,
		},
		{
			name: "a PostHog-only change skips twinkit",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
		},
		{
			name: "a root shared change skips twinkit",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "internal/config/config.go"), "package config\n\nconst X = 1\n")
				commitAll(t, root)
			},
		},
		{
			name: "an uncommitted twinkit change runs twinkit",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twinkit/state/new.go"), "package state\n")
			},
			want: everything,
		},
		{
			name: "a base that does not resolve runs twinkit",
			change: func(t *testing.T, root string) {
				write(t, filepath.Join(root, "twin-posthog/internal/api/api.go"), "package api\n\nconst X = 1\n")
				commitAll(t, root)
			},
			base: "origin/no-such-branch",
			want: everything,
		},
		{
			name:   "an empty diff runs twinkit",
			change: func(t *testing.T, root string) {},
			want:   everything,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := newFixture(t)
			tc.change(t, root)
			base := tc.base
			if base == "" {
				base = "main"
			}
			if got := selectTests(t, root, "--module", "twinkit", base); !slices.Equal(got, tc.want) {
				t.Errorf("selected %v, want %v", got, tc.want)
			}
		})
	}
}
