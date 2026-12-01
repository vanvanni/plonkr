package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestApproveHostKey(t *testing.T) {
	for _, tc := range []struct {
		answer                string
		interactive, approved bool
	}{
		{"yes\n", true, true}, {"n\n", true, false}, {"\n", true, false},
		{"", true, false}, {"yes\n", false, false},
	} {
		var out bytes.Buffer
		err := approveHostKey(t.Context(), "host", "ssh-ed25519 SHA256:abc", strings.NewReader(tc.answer), &out, tc.interactive)
		if (err == nil) != tc.approved {
			t.Fatalf("%+v: %v", tc, err)
		}
		if !strings.Contains(out.String(), "SHA256:abc") {
			t.Fatal("fingerprint missing")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := approveHostKey(ctx, "h", "key", strings.NewReader("y\n"), &bytes.Buffer{}, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
