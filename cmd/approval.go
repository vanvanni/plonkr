package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/muesli/cancelreader"
	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/ui"
)

func approveHostKey(ctx context.Context, host, fingerprint string, in io.Reader, out io.Writer, interactive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "\nSSH cannot verify the host key for %s (unknown or changed).\nPresented key: %s\nA changed key can mean the host was rebuilt or the connection is being intercepted.\nVerify this fingerprint through a trusted channel.\n", ui.MessageText(host, "", false), ui.MessageText(fingerprint, "", false))
	if err != nil {
		return err
	}
	if !interactive {
		return errors.New("SSH host key requires interactive approval; rerun in a terminal (--force and --auto-approve do not approve host identity)")
	}
	if _, err := fmt.Fprint(out, "Trust this key for this run and continue? [y/N]: "); err != nil {
		return err
	}
	if err := readApproval(ctx, in, out); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return errors.New("SSH host key not approved; no task command was sent")
	}
	_, err = fmt.Fprintln(out, "Host key approved for this run. Existing known_hosts entries are unchanged.")
	return err
}

func approveTLSCertificate(ctx context.Context, endpoint, fingerprint string, in io.Reader, out io.Writer, interactive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "\nHTTPS cannot verify the certificate for %s.\nPresented certificate SHA-256: %s\nVerify this fingerprint through a trusted channel before sending API credentials.\n", ui.MessageText(endpoint, "", false), ui.MessageText(fingerprint, "", false)); err != nil {
		return err
	}
	if !interactive {
		return errors.New("HTTPS certificate requires interactive approval or a verified tls_fingerprint (--force and --auto-approve do not approve server identity)")
	}
	if _, err := fmt.Fprint(out, "Trust this certificate for this run and continue? [y/N]: "); err != nil {
		return err
	}
	if err := readApproval(ctx, in, out); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return errors.New("HTTPS certificate not approved; no API request was sent")
	}
	_, err := fmt.Fprintln(out, "Certificate approved for this run. System trust and profile settings are unchanged.")
	return err
}

func approveKeyReplacement(ctx context.Context, repo profile.Repository, in io.Reader, out io.Writer, auto bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Warning: repository %q has a different deploy key at user %q's ~/.ssh/plonkr-%s.key. Replacement keeps that filename.\n", repo.Name, repo.User, repo.Name); err != nil {
		return err
	}
	if auto {
		_, err := fmt.Fprintln(out, "Replacement approved by --auto-approve.")
		return err
	}
	if _, file := in.(*os.File); file && !terminalReader(in) {
		return errors.New("key replacement not approved; requires a terminal or --auto-approve")
	}
	if _, err := fmt.Fprint(out, "Replace this key? [y/N]: "); err != nil {
		return err
	}
	return readApproval(ctx, in, out)
}

func approvePlugin(ctx context.Context, a plugin.Approval, in io.Reader, out io.Writer, auto bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "%s %s %s? This is destructive and may delete all object data. [y/N]: ", a.Action, a.Plugin, a.Definition); err != nil {
		return err
	}
	if auto {
		_, err := fmt.Fprintln(out, "Approved by --auto-approve.")
		return err
	}
	if !terminalReader(in) {
		return errors.New("destructive plugin action requires a terminal or --auto-approve")
	}
	if err := readApproval(ctx, in, out); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return errors.New("destructive plugin action not approved")
	}
	return nil
}

func readApproval(ctx context.Context, in io.Reader, out io.Writer) error {
	reader, err := cancelreader.NewReader(in)
	if err != nil {
		return fmt.Errorf("prepare approval input: %w", err)
	}
	defer reader.Close()
	done, joined := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(joined)
		select {
		case <-ctx.Done():
			reader.Cancel()
		case <-done:
		}
	}()
	// Read one byte at a time so one approval cannot consume the next answer
	// (or input intended for a later --tty command).
	var answer []byte
	var readErr error
	var one [1]byte
	for len(answer) <= 16 {
		var n int
		n, readErr = reader.Read(one[:])
		if n > 0 {
			if one[0] == 3 {
				readErr = context.Canceled
				break
			}
			if one[0] == 4 {
				readErr = io.EOF
				break
			}
			if one[0] == '\r' || one[0] == '\n' {
				break
			}
			if one[0] == 8 || one[0] == 127 {
				if len(answer) > 0 {
					answer = answer[:len(answer)-1]
				}
			} else {
				answer = append(answer, one[0])
			}
		}
		if readErr != nil || (n > 0 && one[0] == '\n') {
			break
		}
	}
	close(done)
	<-joined
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if readErr == context.Canceled {
		return readErr
	}
	if readErr != nil {
		return errors.New("key replacement not approved; supply an answer or use --auto-approve")
	}
	switch strings.ToLower(strings.TrimSpace(string(answer))) {
	case "y", "yes":
		return nil
	default:
		return errors.New("key replacement declined; target key was preserved")
	}
}
