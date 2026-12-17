package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/secret"
)

// Variable is injected only into the environment of one remote step.
type Variable struct {
	Name  string
	Value secret.Value
}

// SSH delegates configuration, authentication, and host-key verification to OpenSSH.
// It never disables host-key checking or invokes a local shell.
type SSH struct {
	ProtectCommand bool // Carry interpolated command text through stdin.
	HostKeys       *HostKeys
	hostKeyOptions []string
	Variables      []Variable
	Host           string
	IdentityFile   string // Controller path; OpenSSH reads the key without copying it to the target.
	TTY            bool
	Stdin          io.Reader
	ConnectTimeout time.Duration // Bounds connection establishment for readiness probes.
}

// ValidateHost rejects empty hosts, leading dashes, whitespace, and shell metacharacters.
func ValidateHost(host string) error {
	return profile.ValidateSSHHost(host)
}

// CheckIdentityFile verifies a controller-side path without reading the key.
func (s SSH) CheckIdentityFile() error {
	if s.IdentityFile == "" {
		return nil
	}
	info, err := os.Stat(s.IdentityFile)
	if err != nil {
		return fmt.Errorf("check SSH identity_file on the controller: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("SSH identity_file %q must be a regular file on the controller", s.IdentityFile)
	}
	return nil
}

// Execute runs command on the remote host using sh -ec.
func (s SSH) Execute(ctx context.Context, command string, stdout, stderr io.Writer) error {
	return s.execute(ctx, command, s.Stdin, stdout, stderr)
}

// ExecuteInput runs command noninteractively with input attached to remote stdin.
// PTY allocation is always disabled so sensitive input is never echoed.
func (s SSH) ExecuteInput(ctx context.Context, command string, input io.Reader, stdout, stderr io.Writer) error {
	if s.TTY && (len(s.Variables) > 0 || s.ProtectCommand) {
		return fmt.Errorf("steps with variables cannot use --tty")
	}
	s.TTY = false
	return s.execute(ctx, command, input, stdout, stderr)
}

func (s SSH) execute(ctx context.Context, command string, input io.Reader, stdout, stderr io.Writer) error {
	if err := ValidateHost(s.Host); err != nil {
		return err
	}
	if err := s.CheckIdentityFile(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.HostKeys != nil {
		options, err := s.HostKeys.verify(ctx, s)
		if err != nil {
			return err
		}
		s.hostKeyOptions = options
	}
	var finishInput func() error
	if len(s.Variables) > 0 || s.ProtectCommand {
		if s.TTY {
			return fmt.Errorf("steps with variables cannot use --tty")
		}
		header, err := variableHeader(s.Variables)
		if err != nil {
			return err
		}
		if s.ProtectCommand {
			protected, err := commandHeader(command, header)
			clear(header)
			if err != nil {
				return err
			}
			header = protected
			command = protectedCommand
		}
		defer clear(header)
		pipe, finish, err := sessionInput(header, input)
		if err != nil {
			return err
		}
		input = pipe
		finishInput = finish
		defer finish()
		command = variableSession(command)
		if s.ProtectCommand {
			command = commandLoader + command
		}
	}

	// Override RequestTTY from user SSH configuration in noninteractive mode.
	args := []string{"-T", "-o", "BatchMode=yes"}
	if s.TTY {
		args = []string{"-t"}
	}
	if s.ConnectTimeout > 0 {
		seconds := max(1, int(s.ConnectTimeout/time.Second))
		args = append(args, "-o", fmt.Sprintf("ConnectTimeout=%d", seconds))
	}
	if s.IdentityFile != "" {
		args = append(args, "-i", s.IdentityFile, "-o", "IdentitiesOnly=yes")
	}
	args = append(args, s.hostKeyOptions...)
	// SSH concatenates remote argv into a single shell command; quote the entire
	// script explicitly for remote sh, preserving embedded quotes and newlines.
	remote := "sh -ec '" + strings.ReplaceAll(command, "'", `'"'"'`) + "'"
	args = append(args, "--", s.Host, remote)

	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.WaitDelay = 5 * time.Second
	if s.ConnectTimeout > 0 {
		// Probes must not spend the normal drain grace after their deadline,
		// even if a ProxyCommand descendant keeps an output pipe open.
		cmd.WaitDelay = 50 * time.Millisecond
	}
	cmd.Stdin = input
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if finishInput != nil {
		err = errors.Join(err, finishInput())
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("OpenSSH client (ssh) was not found on the controller's PATH: %w", err)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 255 {
		return fmt.Errorf("SSH to %q: %w (see OpenSSH output for details)", s.Host, err)
	}
	return fmt.Errorf("execute command over SSH on %q: %w", s.Host, err)
}
