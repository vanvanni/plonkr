package plonkfile

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func gitCheck(parent context.Context, path string) ([]string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return []string{"note: Git file check skipped: git is unavailable"}, nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = filepath.Dir(path)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		if len(args) > 0 && args[0] == "ls-files" {
			cmd.Env = append(cmd.Env, "GIT_LITERAL_PATHSPECS=1")
		}
		cmd.WaitDelay = 100 * time.Millisecond
		return cmd.Run()
	}
	if err := run("rev-parse", "--is-inside-work-tree"); err != nil {
		if parent.Err() != nil {
			return nil, parent.Err()
		}
		if ctx.Err() != nil {
			return []string{"note: Git file check skipped: timed out"}, nil
		}
		return nil, nil
	}
	if err := run("ls-files", "--error-unmatch", "--", filepath.Base(path)); err == nil {
		return nil, fmt.Errorf("variables file %q is tracked by Git; remove it from the index and ignore it", path)
	}
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if ctx.Err() != nil {
		return []string{"note: Git file check skipped: timed out"}, nil
	}
	if err := run("check-ignore", "-q", "--", filepath.Base(path)); err == nil {
		return nil, nil
	}
	if ctx.Err() != nil {
		return []string{"note: Git file check skipped: timed out"}, nil
	}
	return []string{fmt.Sprintf("warning: variables file %q is untracked and not ignored by Git", path)}, nil
}
