package provenance

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thunter/snowstate/pkg/snowstate/store"
)

func noEnv(string) string { return "" }

// repo makes a git repository with one commit and a module in stacks/net,
// whose origin URL holds a credential, and returns the module directory and
// the commit.
func repo(t *testing.T, remote string) (string, string) {
	t.Helper()
	root := t.TempDir()
	module := filepath.Join(root, "stacks", "net")
	require.NoError(t, os.MkdirAll(module, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(module, "main.tf"), []byte("# net\n"), 0o600))
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "add", "."},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "first"},
		{"remote", "add", "origin", remote},
	} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	sha, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	return module, strings.TrimSpace(string(sha))
}

func TestOutsideAGitCheckoutThereIsNoProvenance(t *testing.T) {
	assert.Nil(t, Detect(context.Background(), t.TempDir(), noEnv, Git))
}

func TestLocalGitProvenance(t *testing.T) {
	module, sha := repo(t, "https://ci-bot:tok-SECRET@example.com/org/infra.git")

	got := Detect(context.Background(), module, noEnv, Git)

	require.NotNil(t, got)
	assert.Equal(t, &store.Provenance{
		Source: store.ProvenanceGit, RepositoryURL: "https://example.com/org/infra.git", Commit: sha, Ref: "refs/heads/main",
		Uncommitted: ptr(false), ModulePath: "stacks/net",
	}, got)
}

func TestUncommittedChangesInTheModuleAreSpotted(t *testing.T) {
	module, _ := repo(t, "git@example.com:org/infra.git")
	require.NoError(t, os.MkdirAll(filepath.Join(module, ".terraform"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(module, ".terraform", "terraform.tfstate"), []byte("{}"), 0o600))

	clean := Detect(context.Background(), module, noEnv, Git)
	require.NotNil(t, clean)
	assert.Equal(t, ptr(false), clean.Uncommitted, "Terraform's own working files don't count")
	assert.Equal(t, "git@example.com:org/infra.git", clean.RepositoryURL, "an ssh user name is not a credential")

	require.NoError(t, os.WriteFile(filepath.Join(module, "main.tf"), []byte("# changed\n"), 0o600))
	assert.Equal(t, ptr(true), Detect(context.Background(), module, noEnv, Git).Uncommitted)

	require.NoError(t, os.WriteFile(filepath.Join(module, "new.tf"), []byte("# new\n"), 0o600))
	assert.Equal(t, ptr(true), Detect(context.Background(), module, noEnv, Git).Uncommitted, "a new file counts too")
}

func TestGitHubActionsProvenance(t *testing.T) {
	module, _ := repo(t, "https://x-access-token:ghs_SECRET@github.com/org/infra.git")
	env := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "org/infra",
		"GITHUB_SHA": "abc123", "GITHUB_REF": "refs/heads/main", "GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "2",
	}

	got := Detect(context.Background(), module, func(k string) string { return env[k] }, Git)

	assert.Equal(t, &store.Provenance{
		Source: store.ProvenanceGitHubActions, RepositoryURL: "https://github.com/org/infra", Commit: "abc123", Ref: "refs/heads/main",
		RunURL: "https://github.com/org/infra/actions/runs/42/attempts/2", ModulePath: "stacks/net", Uncommitted: ptr(false),
	}, got)
}

func TestActionsWithAnotherRepositoryCheckedOutKeepsNoLocalDetails(t *testing.T) {
	module, _ := repo(t, "https://github.com/org/other.git")
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "org/infra", "GITHUB_SHA": "abc123", "GITHUB_RUN_ID": "42"}

	got := Detect(context.Background(), module, func(k string) string { return env[k] }, Git)

	require.NotNil(t, got)
	assert.Empty(t, got.ModulePath, "the module path belongs to a different repository")
	assert.Nil(t, got.Uncommitted)
}

func TestActionsWithoutACheckoutDoesNotClaimItIsClean(t *testing.T) {
	env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "org/infra", "GITHUB_SHA": "abc123", "GITHUB_RUN_ID": "42"}
	got := Detect(context.Background(), t.TempDir(), func(k string) string { return env[k] }, Git)
	require.NotNil(t, got)
	assert.Nil(t, got.Uncommitted, "nothing was checked, so it's unknown")
}

func TestAGitStatusFailureIsUnknownNotClean(t *testing.T) {
	module, _ := repo(t, "https://example.com/org/infra.git")
	statusFails := func(ctx context.Context, dir string, args ...string) (string, error) {
		if args[0] == "status" {
			return "", errors.New("index.lock exists")
		}
		return Git(ctx, dir, args...)
	}
	got := Detect(context.Background(), module, noEnv, statusFails)
	require.NotNil(t, got)
	assert.Nil(t, got.Uncommitted)
}

func ptr(b bool) *bool { return &b }

func TestNoGitBinaryMeansNoGitDetails(t *testing.T) {
	missing := func(context.Context, string, ...string) (string, error) { return "", errors.New("git: not found") }
	assert.Nil(t, Detect(context.Background(), t.TempDir(), noEnv, missing))
}

func TestCredentialsAreStrippedFromRemotes(t *testing.T) {
	tests := []struct{ remote, want string }{
		{"https://user:pw@example.com/org/r.git", "https://example.com/org/r.git"},
		{"https://token@example.com/org/r.git", "https://example.com/org/r.git"},
		{"ssh://git@example.com/org/r.git", "ssh://git@example.com/org/r.git"},
		{"git@example.com:org/r.git", "git@example.com:org/r.git"},
		{"/srv/git/r.git", "/srv/git/r.git"},
		{"https://example.com/org/r.git?access_token=tok-SECRET#frag", "https://example.com/org/r.git"},
		{"https://user:p%zz@example.com/o/r.git", ""},
		{"https://user:pw@example.com:bad port/r", ""},
		{"https://x:ab#cd@example.com/o/r.git", ""},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, cleanRemote(tc.remote), tc.remote)
	}
}

func TestModuleDirFollowsALeadingChdir(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"terraform", "plan"}, "/work"},
		{[]string{"terraform", "-chdir=stacks/app", "plan"}, "/work/stacks/app"},
		{[]string{"terraform", "-chdir=/abs/app", "plan"}, "/abs/app"},
		{[]string{"terraform", "plan", "-chdir=ignored"}, "/work"},
		{[]string{"terraform"}, "/work"},
		{nil, "/work"},
	}
	for _, tc := range tests {
		assert.Equal(t, filepath.FromSlash(tc.want), ModuleDir(tc.args, "/work"), strings.Join(tc.args, " "))
	}
}
