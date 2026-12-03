package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/runner"
)

func TestSuspendWithoutUI(t *testing.T) {
	want := errors.New("declined")
	if err := Suspend(t.Context(), func() error { return want }); !errors.Is(err, want) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Suspend(ctx, func() error { t.Fatal("cancelled prompt ran"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRunSuspendsAndResumes(t *testing.T) {
	denied := errors.New("declined")
	for _, want := range []error{nil, denied, context.Canceled} {
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			calls := 0
			err := Run(ctx, "host", &profile.Plan{}, func(ctx context.Context, emit func(runner.Event)) error {
				for range 2 {
					emit(runner.Event{Kind: runner.Output, Text: "before approval"})
					if err := Suspend(ctx, func() error {
						calls++
						if errors.Is(want, context.Canceled) {
							cancel()
							<-ctx.Done()
							return ctx.Err()
						}
						return want
					}); err != nil {
						return err
					}
					emit(runner.Event{Kind: runner.Output, Text: "after approval"})
				}
				return nil
			}, tea.WithInput(strings.NewReader("")), tea.WithOutput(io.Discard), tea.WithoutRenderer())
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			expected := 1
			if want == nil {
				expected = 2
			}
			if calls != expected {
				t.Fatalf("calls=%d, want %d", calls, expected)
			}
		})
	}
}
