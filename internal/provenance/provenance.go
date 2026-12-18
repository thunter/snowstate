// Package provenance works out where a state version came from: the
// repository, commit and run that wrote it (SPEC §6.2.1). Only the sidecar
// knows, because it runs where Terraform runs.
package provenance

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/thunter/snowstate/internal/ci"
	"github.com/thunter/snowstate/pkg/snowstate/store"
)

// Runner runs git in dir and returns its standard output.
type Runner func(ctx context.Context, dir string, args ...string) (string, error)

// detectTimeout bounds every git call together, so git can't hold up
// Terraform for long.
const detectTimeout = 5 * time.Second

// Git runs the git binary without optional locks, so it never blocks a git
// command the operator is running, and stops waiting for a hung git soon
// after the deadline.
func Git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git commands in the module directory
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// ModuleDir is where Terraform runs: wd, or the directory a leading -chdir=
// points at. args starts with the binary's name.
func ModuleDir(args []string, wd string) string {
	if len(args) > 0 {
		args = args[1:] // the binary
	}
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			break
		}
		if dir, ok := strings.CutPrefix(arg, "-chdir="); ok {
			if filepath.IsAbs(dir) {
				return filepath.Clean(dir)
			}
			return filepath.Join(wd, dir)
		}
	}
	return filepath.Clean(wd)
}

// Detect returns the Provenance of a run in dir, or nil when there is none:
// no CI run and no git checkout. A missing git binary just means no git
// details.
func Detect(ctx context.Context, dir string, getenv func(string) string, git Runner) *store.Provenance {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	local := fromGit(ctx, dir, git)
	run := ci.Detect(getenv)
	if run == nil {
		return local
	}
	r := run.Provenance()
	p := &store.Provenance{Source: r.Source, RepositoryURL: cleanRemote(r.RepositoryURL), Commit: r.Commit, Ref: r.Ref, RunURL: r.RunURL}
	// The checkout's module path and changes describe the run's code only
	// when the checkout is the run's own repository.
	if local != nil && sameRepository(local.RepositoryURL, p.RepositoryURL) {
		p.ModulePath, p.Uncommitted = local.ModulePath, local.Uncommitted
	}
	return p
}

// fromGit reads the git checkout around dir, or returns nil outside one.
func fromGit(ctx context.Context, dir string, git Runner) *store.Provenance {
	inside, err := git(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		return nil
	}
	return &store.Provenance{
		Source:        store.ProvenanceGit,
		RepositoryURL: cleanRemote(trimmed(git(ctx, dir, "config", "--get", "remote.origin.url"))),
		Commit:        trimmed(git(ctx, dir, "rev-parse", "HEAD")),
		Ref:           trimmed(git(ctx, dir, "symbolic-ref", "-q", "HEAD")),
		ModulePath:    strings.TrimSuffix(trimmed(git(ctx, dir, "rev-parse", "--show-prefix")), "/"),
		Uncommitted:   uncommitted(ctx, dir, git),
	}
}

func trimmed(out string, err error) string {
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// uncommitted reports changes not yet committed in the module's directory,
// including new files. Terraform's own .terraform directory doesn't count. It
// returns nil when git can't say, which is not the same as clean.
func uncommitted(ctx context.Context, dir string, git Runner) *bool {
	out, err := git(ctx, dir, "status", "--porcelain=v1", "--untracked-files=all", "--", ".")
	if err != nil {
		return nil
	}
	changed := false
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		path := line[3:]
		if !strings.HasPrefix(path, ".terraform/") && !strings.Contains(path, "/.terraform/") {
			changed = true
			break
		}
	}
	return &changed
}

// cleanRemote removes credentials from a remote URL. A password, query and
// fragment are always removed. A user name is removed for http and https,
// where it is usually a token, and kept for ssh, where it is a login name. A
// URL that won't parse may still hold a credential, so nothing is kept.
func cleanRemote(remote string) string {
	u, err := url.Parse(remote)
	if err != nil {
		if strings.Contains(remote, "://") {
			return ""
		}
		return remote // an scp-style address or a local path
	}
	if u.Scheme == "" {
		return remote
	}
	u.RawQuery, u.Fragment, u.RawFragment = "", "", ""
	if u.User != nil {
		if u.Scheme == "http" || u.Scheme == "https" {
			u.User = nil
		} else {
			u.User = url.User(u.User.Username())
		}
	}
	return u.String()
}

// sameRepository compares two remotes by host and path, ignoring the scheme,
// user name and a .git suffix, so an https and an ssh remote can match.
func sameRepository(a, b string) bool {
	norm := func(r string) string {
		if u, err := url.Parse(r); err == nil && u.Host != "" {
			r = u.Host + u.Path
		} else if at := strings.LastIndex(r, "@"); at >= 0 {
			r = strings.Replace(r[at+1:], ":", "/", 1) // git@host:org/repo
		}
		return strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(r, "/"), ".git"))
	}
	return a != "" && b != "" && norm(a) == norm(b)
}
