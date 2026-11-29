package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/secret"
)

func TestViewRedactsBeforeSanitizingAndTruncating(t *testing.T) {
	for _, value := range []string{"private-value-with-a-long-suffix", "abc\ndef"} {
		r := &secret.Redactor{}
		r.AddForms(secret.New(value))
		defer r.Clear()
		p := &profile.Plan{Name: value, Secrets: r, Tasks: []profile.Task{{Name: value}}}
		m := newModel(value, p, func() {})
		m.err = context.Canceled
		for width := 10; width < 120; width++ {
			m.width = width
			view := m.View()
			if strings.Contains(view, "private-") || strings.Contains(view, "abc") || strings.Contains(view, "def") {
				t.Fatalf("width %d exposed a sanitized/truncated secret: %q", width, view)
			}
		}
	}
}
