// Package proxmox implements the first-party Proxmox VE LXC provider.
package proxmox

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/secret"
)

type client struct {
	endpoint  string
	tokenID   string
	token     secret.Value
	http      *http.Client
	timeout   time.Duration
	poll      time.Duration
	requestMu sync.Mutex
}

var taskWarnings = regexp.MustCompile(`^WARNINGS: [0-9]+$`)

func configure(d *plugin.Decoder) (*client, error) {
	endpoint := d.String("endpoint")
	id := d.String("token_id")
	token := d.Secret("token_secret")
	fingerprint := d.OptionalString("tls_fingerprint", "")
	insecure := d.Bool("insecure", false)
	timeoutText := d.OptionalString("timeout", "10m")
	if err := d.Err(); err != nil {
		return nil, err
	}
	timeout, err := time.ParseDuration(timeoutText)
	if err != nil || timeout < time.Second || timeout > time.Hour {
		return nil, errors.New("timeout must be a duration between 1s and 1h")
	}
	if insecure && fingerprint != "" {
		return nil, errors.New("insecure and tls_fingerprint cannot be used together")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, errors.New("endpoint must be an HTTPS URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("endpoint cannot contain credentials, query or fragment")
	}
	if u.Path != "" && u.Path != "/" && strings.TrimRight(u.Path, "/") != "/api2/json" {
		return nil, errors.New("endpoint path must be empty or /api2/json")
	}
	if !tokenIDPattern.MatchString(id) {
		return nil, errors.New("token_id must have the form user@realm!tokenname")
	}
	if strings.ContainsAny(token.Reveal(), "\r\n\x00") || token.Reveal() == "" {
		return nil, errors.New("token_secret must be non-empty and contain no NUL or line breaks")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// An explicit insecure setting disables certificate and hostname verification.
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure}
	if fingerprint != "" {
		pin, err := hex.DecodeString(strings.ReplaceAll(fingerprint, ":", ""))
		if err != nil || len(pin) != sha256.Size {
			return nil, errors.New("tls_fingerprint must be a SHA-256 certificate fingerprint")
		}
		// A pinned leaf certificate replaces CA/hostname validation, never identity validation.
		transport.TLSClientConfig.InsecureSkipVerify = true
		transport.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("missing TLS certificate")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(sum[:], pin) != 1 {
				return errors.New("Proxmox TLS fingerprint mismatch")
			}
			return nil
		}
	}
	return &client{
		endpoint: "https://" + u.Host + "/api2/json",
		tokenID:  id, token: token, timeout: timeout, poll: time.Second,
		http: &http.Client{Transport: transport, Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

// request never retries a sent mutation: a lost response may have created a task.
// A certificate-verification failure occurs before HTTP bytes are sent and may
// be retried after explicit approval of that exact certificate.
func (c *client) request(ctx context.Context, method, path string, form url.Values, result any) error {
	c.requestMu.Lock()
	defer c.requestMu.Unlock()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, body)
	if err != nil {
		return errors.New("cannot construct Proxmox request")
	}
	req.Header.Set("Authorization", "PVEAPIToken="+c.tokenID+"="+c.token.Reveal())
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	var certificateError *tls.CertificateVerificationError
	if errors.As(err, &certificateError) && len(certificateError.UnverifiedCertificates) > 0 {
		transport, ok := c.http.Transport.(*http.Transport)
		// An explicit pin is authoritative, even if a transport wraps the error.
		if ok && transport.TLSClientConfig != nil && !transport.TLSClientConfig.InsecureSkipVerify {
			sum := sha256.Sum256(certificateError.UnverifiedCertificates[0].Raw)
			if approvalErr := plugin.ApproveTLS(ctx, c.endpoint, hex.EncodeToString(sum[:])); approvalErr != nil {
				return fmt.Errorf("Proxmox HTTPS certificate: %w", approvalErr)
			}
			pinned := transport.Clone()
			pinned.TLSClientConfig.InsecureSkipVerify = true
			pinned.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 || sha256.Sum256(cs.PeerCertificates[0].Raw) != sum {
					return errors.New("Proxmox TLS certificate changed after approval")
				}
				return nil
			}
			transport.CloseIdleConnections()
			c.http.Transport = pinned
			// The failed handshake closed the request body without sending it.
			if req.GetBody != nil {
				req.Body, err = req.GetBody()
				if err != nil {
					return fmt.Errorf("prepare Proxmox request after certificate approval: %w", err)
				}
			}
			resp, err = c.http.Do(req)
		}
	}
	if err != nil {
		return fmt.Errorf("Proxmox %s request failed: %w", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Do not echo arbitrary API bodies, which may contain secrets or HTML.
		status := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if text := http.StatusText(resp.StatusCode); text != "" {
			status += " " + text
		}
		hint := "Check the Proxmox server logs for this request."
		switch resp.StatusCode {
		case http.StatusBadRequest:
			hint = "Check the resource settings and the Proxmox server logs."
		case http.StatusUnauthorized:
			hint = "Check the API token ID, secret, and expiration."
		case http.StatusForbidden:
			hint = "Check that the API token has permission for this operation."
		case http.StatusNotFound:
			hint = "Check that the requested node or resource exists on this Proxmox server."
		}
		return fmt.Errorf("Proxmox %s %s: %s. %s", method, path, status, hint)
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("read Proxmox response: %w", err)
	}
	if len(b) > limit {
		return errors.New("Proxmox response exceeds 2 MiB")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &envelope) != nil || len(envelope.Data) == 0 {
		return errors.New("invalid Proxmox response envelope")
	}
	if result != nil && json.Unmarshal(envelope.Data, result) != nil {
		return errors.New("invalid Proxmox response data")
	}
	return nil
}

func (c *client) task(ctx context.Context, method, path string, form url.Values, out io.Writer) error {
	// A password-bearing create can fail in guest setup. Avoid printing the
	// server's free-form status or warning text for that task.
	sensitive := form.Has("password")
	var upid string
	if err := c.request(ctx, method, path, form, &upid); err != nil {
		return err
	}
	parts := strings.Split(upid, ":")
	if len(parts) < 3 || parts[0] != "UPID" || !nodePattern.MatchString(parts[1]) {
		return errors.New("Proxmox returned an invalid task ID; inspect the server before retrying")
	}
	statusPath := "/nodes/" + parts[1] + "/tasks/" + url.PathEscape(upid) + "/status"
	for {
		var status struct {
			Status string `json:"status"`
			Exit   string `json:"exitstatus"`
		}
		if err := c.request(ctx, "GET", statusPath, nil, &status); err != nil {
			return err
		}
		switch status.Status {
		case "stopped":
			if taskWarnings.MatchString(status.Exit) {
				return c.reportWarnings(ctx, out, statusPath, status.Exit, sensitive)
			}
			if status.Exit != "OK" {
				if sensitive {
					return fmt.Errorf("Proxmox task %q failed; inspect its task log", upid)
				}
				return fmt.Errorf("Proxmox task %q failed: %q", upid, status.Exit)
			}
			return nil
		case "running":
		default:
			return errors.New("Proxmox returned an unknown task status")
		}
		if err := pause(ctx, c.poll); err != nil {
			return fmt.Errorf("waiting for Proxmox task %q: %w; it may still be running", upid, err)
		}
	}
}

func (c *client) reportWarnings(ctx context.Context, out io.Writer, statusPath, exit string, sensitive bool) error {
	if out == nil {
		out = io.Discard
	}
	if _, err := fmt.Fprintf(out, "Proxmox task completed with %s; inspect its task log.\n", exit); err != nil {
		return err
	}
	if sensitive {
		return nil
	}
	var lines []struct {
		Text string `json:"t"`
	}
	path := strings.TrimSuffix(statusPath, "/status") + "/log?limit=100"
	// Warnings are successful task results. Unavailable details must not turn
	// the completed operation into a failure (e.g. restricted log permissions).
	if err := c.request(ctx, "GET", path, nil, &lines); err != nil {
		return nil
	}
	for _, line := range lines {
		if strings.HasPrefix(line.Text, "WARN:") {
			if _, err := fmt.Fprintf(out, "  %q\n", line.Text); err != nil {
				return err
			}
		}
	}
	return nil
}

func pause(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
