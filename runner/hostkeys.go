package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// HostKeys verifies each destination before sending any task input. Approval
// pins the observed key for this run without changing the user's known_hosts.
// Calls are sequential, like plan execution. Close after the run ends.
type HostKeys struct {
	Approve  func(context.Context, string, string) error
	verified map[string][]string
	dirs     []string
}

// Verify checks a destination without sending profile commands or input.
func (h *HostKeys) Verify(ctx context.Context, s SSH) error {
	if err := ValidateHost(s.Host); err != nil {
		return err
	}
	_, err := h.verify(ctx, s)
	return err
}

// Close removes temporary, session-specific host key pins.
func (h *HostKeys) Close() error {
	var err error
	for _, dir := range h.dirs {
		err = errors.Join(err, os.RemoveAll(dir))
	}
	h.dirs = nil
	h.verified = nil
	return err
}

func (h *HostKeys) verify(ctx context.Context, s SSH) ([]string, error) {
	if options, ok := h.verified[s.Host]; ok {
		return options, nil
	}
	probe := s
	probe.HostKeys, probe.Variables, probe.Stdin, probe.TTY = nil, nil, nil, false
	probe.ConnectTimeout = 10 * time.Second
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	var diagnostic hostKeyDiagnostic
	err := probe.execute(probeCtx, "true", nil, io.Discard, &diagnostic)
	cancel()
	if err == nil {
		h.remember(s.Host, nil)
		return nil, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !strings.Contains(diagnostic.text, "Host key verification failed") {
		// A trusted host may require password authentication. The real --tty
		// session must own that prompt; a BatchMode preflight cannot answer it.
		if s.TTY && strings.Contains(diagnostic.text, "Permission denied") {
			h.remember(s.Host, nil)
			return nil, nil
		}
		return nil, fmt.Errorf("SSH preflight: %w: %s", err, strings.TrimSpace(diagnostic.text))
	}
	if h.Approve == nil {
		return nil, errors.New("SSH host key verification failed; approval is required")
	}
	dir, err := os.MkdirTemp("", "plonkr-hostkey-")
	if err != nil {
		return nil, err
	}
	h.dirs = append(h.dirs, dir)
	path := filepath.Join(dir, "known_hosts")
	// OpenSSH interprets this option as a list of quoted filenames.
	quoted := `"` + strings.ReplaceAll(strings.ReplaceAll(filepath.ToSlash(path), `\`, `\\`), `"`, `\"`) + `"`
	options := []string{"-o", "UserKnownHostsFile=" + quoted, "-o", "GlobalKnownHostsFile=none",
		"-o", "KnownHostsCommand=none", "-o", "VerifyHostKeyDNS=no", "-o", "UpdateHostKeys=no"}
	probe.hostKeyOptions = append(append([]string{}, options...), "-o", "StrictHostKeyChecking=accept-new",
		"-o", "PreferredAuthentications=none", "-o", "PubkeyAuthentication=no",
		"-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no",
		"-o", "GSSAPIAuthentication=no", "-o", "HostbasedAuthentication=no")
	probeCtx, cancel = context.WithTimeout(ctx, 15*time.Second)
	// Authentication is disabled: acquire only the server's public host key.
	_ = probe.execute(probeCtx, "true", nil, io.Discard, io.Discard)
	cancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("could not obtain SSH host key: %w", err)
	}
	_, _, key, _, rest, err := ssh.ParseKnownHosts(data)
	if err != nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("could not obtain a single SSH host key")
	}
	if err := h.Approve(ctx, s.Host, key.Type()+" "+ssh.FingerprintSHA256(key)); err != nil {
		return nil, fmt.Errorf("SSH host key verification failed: %w", err)
	}
	options = append(options, "-o", "StrictHostKeyChecking=yes")
	h.remember(s.Host, options)
	return options, nil
}

// Login banners and ProxyCommand diagnostics are untrusted and may be large.
type hostKeyDiagnostic struct{ text string }

func (d *hostKeyDiagnostic) Write(p []byte) (int, error) {
	n := len(p)
	const limit = 8192
	if len(p) > limit {
		p = p[len(p)-limit:]
	}
	d.text += string(p)
	if len(d.text) > limit {
		d.text = d.text[len(d.text)-limit:]
	}
	return n, nil
}

func (h *HostKeys) remember(host string, options []string) {
	if h.verified == nil {
		h.verified = make(map[string][]string)
	}
	h.verified[host] = options
}
