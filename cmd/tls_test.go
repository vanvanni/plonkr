package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestApproveTLSCertificate(t *testing.T) {
	for _, tc := range []struct {
		answer                string
		interactive, approved bool
	}{
		{"yes\n", true, true}, {"n\n", true, false}, {"\n", true, false},
		{"", true, false}, {"yes\n", false, false},
	} {
		var out bytes.Buffer
		err := approveTLSCertificate(t.Context(), "https://pve:8006", "abc123", strings.NewReader(tc.answer), &out, tc.interactive)
		if (err == nil) != tc.approved || !strings.Contains(out.String(), "abc123") {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := approveTLSCertificate(ctx, "https://pve", "abc", strings.NewReader("y\n"), &bytes.Buffer{}, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
