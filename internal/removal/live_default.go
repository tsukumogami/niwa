package removal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// LiveDefault reads a repository's default branch and the commit it is at
// now from url, the repository's URL as the workspace configuration names
// it: the branch recorded, when one is, else the branch url's HEAD names.
// It runs `git ls-remote --symref -- <url> HEAD [refs/heads/<recorded>]`
// the way the removal pass reads a proof remote: in no repository, from the
// empty network directory under the scratch directory, with a --git-dir
// that doesn't exist, so no repository's configuration (its remote URLs,
// insteadOf or credential settings) applies; with the fixed environment, so
// no global or system configuration applies either and git never prompts;
// with the network settings, redirects off and only the person's own
// credential helpers; and under the network timeout. Nothing is fetched and
// nothing is written.
//
// An error says why no default could be read: the URL is refused, the
// credential-helper read failed, the call failed (git's refusal line), the
// listing doesn't parse, the remote lacks the recorded branch, or its HEAD
// names no branch. The name is returned as the remote gives it; the caller
// decides whether it may be a default.
func (e *Env) LiveDefault(ctx context.Context, url, recorded string) (name, tip string, err error) {
	if e == nil || e.Git == "" {
		return "", "", errors.New("no git on the filtered PATH")
	}
	if url == "" {
		return "", "", errors.New("the workspace configuration names no URL for the repository")
	}
	if strings.HasPrefix(url, "-") {
		return "", "", errors.New("clone URL not allowed: it starts with -")
	}
	if recorded != "" && (strings.HasPrefix(recorded, "-") || strings.ContainsAny(recorded, " \t\r\n")) {
		return "", "", fmt.Errorf("the recorded default branch %q can't be a branch name", recorded)
	}
	if e.credErr != nil {
		return "", "", fmt.Errorf("reading the credential helpers failed: %v", e.credErr)
	}
	dir, err := e.scratchDir(scratchNet)
	if err != nil {
		return "", "", err
	}
	args := []string{"ls-remote", "--symref", "--", url, "HEAD"}
	if recorded != "" {
		args = append(args, "refs/heads/"+recorded)
	}
	ctx, cancel := context.WithTimeout(ctx, networkTimeout)
	defer cancel()
	cmd, err := e.gitCommand(ctx, repoDirs{GitDir: filepath.Join(dir, noRepository)}, callOpts{dir: dir, config: e.networkConfig()}, args...)
	if err != nil {
		return "", "", err
	}
	out, err := run(cmd)
	if err != nil {
		return "", "", err
	}
	head, tips, err := parseLsRemoteSymref(out)
	if err != nil {
		return "", "", err
	}
	name = recorded
	if name == "" {
		target, ok := strings.CutPrefix(head, "refs/heads/")
		if !ok || target == "" {
			return "", "", errors.New("the remote's HEAD names no branch")
		}
		name = target
	}
	tip, ok := tips["refs/heads/"+name]
	if !ok && recorded == "" && head == "refs/heads/"+name {
		// ls-remote lists HEAD itself, not the branch it names, when the
		// branch wasn't asked for by name.
		tip, ok = tips["HEAD"]
	}
	if !ok {
		return "", "", fmt.Errorf("the remote has no branch %s", name)
	}
	return name, tip, nil
}

// parseLsRemoteSymref reads `ls-remote --symref` output: "ref: <target>\t<name>"
// lines, of which only HEAD's is kept, and "<oid>\t<name>" lines, kept by
// name. A line of neither form is an error.
func parseLsRemoteSymref(out []byte) (head string, tips map[string]string, err error) {
	tips = map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		first, name, ok := strings.Cut(line, "\t")
		if !ok || name == "" || strings.Contains(name, "\t") {
			return "", nil, fmt.Errorf("remote ref listing has a line that does not parse: %q", line)
		}
		if target, isRef := strings.CutPrefix(first, "ref: "); isRef {
			if target == "" {
				return "", nil, fmt.Errorf("remote ref listing has a line that does not parse: %q", line)
			}
			if name == "HEAD" {
				head = target
			}
			continue
		}
		if !isObjectID(first) {
			return "", nil, fmt.Errorf("remote ref listing has a line that does not parse: %q", line)
		}
		tips[name] = first
	}
	return head, tips, nil
}
