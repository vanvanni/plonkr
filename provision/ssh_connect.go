package provision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/vanvanni/plonkr/profile"
)

func (e *Executor) requireSSH() error {
	if e.Plan != nil && e.Plan.HasSSHConnect() && !e.connected {
		return errors.New("SSH unavailable: ssh_connect has not completed")
	}
	if e.SSH.Host == "" {
		return errors.New("SSH unavailable: provide HOST or complete ssh_connect")
	}
	return nil
}

func (e *Executor) connectSSH(ctx context.Context, step profile.Step, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	if e.DryRun {
		return errors.New("dry-run cannot connect SSH")
	}
	if e.connected {
		return errors.New("SSH target already selected")
	}
	c := step.Connection
	if c == nil {
		return errors.New("missing SSH connection settings")
	}
	host, user := c.Host, c.User
	ssh := e.SSH
	ssh.IdentityFile = c.IdentityFile
	if err := ssh.CheckIdentityFile(); err != nil {
		return err
	}
	err := executeWait(ctx, step, out, realWaitClock{},
		func(ctx context.Context, command string, remaining time.Duration, stdout, stderr io.Writer) error {
			deadline, _ := ctx.Deadline()
			if c.Source != "" {
				session := e.Plan.PluginSessions[step.Plugin]
				d, ok := e.Plan.Definitions[step.Plugin][step.Resource]
				if !ok || session == nil || d.Absent {
					return errors.New("SSH source is unavailable")
				}
				endpoint, err := session.ResolveSSH(ctx, d.Action, d.Value)
				if err != nil {
					return fmt.Errorf("discover SSH source %s: %w", c.Source, err)
				}
				host = endpoint.Host
				user = c.User
				if user == "" {
					user = endpoint.User
				}
			}
			destination, err := profile.SSHDestination(host, user)
			if err != nil {
				return err
			}
			ssh.Host = destination
			ssh.ConnectTimeout = min(10*time.Second, remaining, time.Until(deadline))
			if ssh.ConnectTimeout <= 0 {
				return context.DeadlineExceeded
			}
			return ssh.ExecuteInput(ctx, command, nil, stdout, stderr)
		})
	if err != nil {
		return err
	}
	// Commit the target only after a successful authenticated probe.
	ssh.ConnectTimeout = 0
	e.SSH, e.connected = ssh, true
	_, err = fmt.Fprintf(out, "SSH target: %s\n", ssh.Host)
	return err
}
