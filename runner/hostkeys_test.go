package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func TestHostKeyApproval(t *testing.T) {
	for _, approved := range []bool{false, true} {
		t.Run(fmtBool(approved), func(t *testing.T) {
			installFakeSSH(t, "hostkey")
			calls := 0
			h := &HostKeys{Approve: func(ctx context.Context, host, fingerprint string) error {
				calls++
				if host != "host" || !strings.HasPrefix(fingerprint, "ssh-ed25519 SHA256:") {
					t.Fatalf("bad prompt: %s %s", host, fingerprint)
				}
				if !approved {
					return errors.New("declined")
				}
				return nil
			}}
			defer h.Close()
			s := SSH{Host: "host", HostKeys: h}
			var out bytes.Buffer
			err := s.ExecuteInput(t.Context(), "cat", strings.NewReader("payload"), &out, io.Discard)
			if calls != 1 || (err == nil) != approved {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
			if !approved {
				if out.Len() != 0 {
					t.Fatal("sent input before approval")
				}
				return
			}
			if out.String() != "payload" {
				t.Fatalf("lost input: %q", out.String())
			}
			if err := s.Execute(t.Context(), "true", io.Discard, io.Discard); err != nil || calls != 1 {
				t.Fatalf("repeat: %v calls=%d", err, calls)
			}
			t.Setenv("PLONK_TEST_CHANGED_KEY", "1")
			if err := s.Execute(t.Context(), "true", io.Discard, io.Discard); err == nil {
				t.Fatal("accepted a key change after approval")
			}
			dir := h.dirs[0]
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("temporary key not removed")
			}
		})
	}
}

func fmtBool(b bool) string {
	if b {
		return "approved"
	}
	return "declined"
}

func TestHostKeyCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := &HostKeys{}
	if err := h.Verify(ctx, SSH{Host: "host"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestHostKeyPreflightPreservesTTYAuthentication(t *testing.T) {
	installFakeSSH(t, "auth-denied")
	for _, tty := range []bool{false, true} {
		h := &HostKeys{}
		err := h.Verify(t.Context(), SSH{Host: "host", TTY: tty})
		if (err == nil) != tty {
			t.Fatalf("tty=%t: %v", tty, err)
		}
	}
}
