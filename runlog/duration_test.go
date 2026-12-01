package runlog

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vanvanni/plonkr/runner"
)

func TestSummaryDurationAndSource(t *testing.T) {
	p := onePlan()
	p.Tasks[0].Source = "shared/base"
	l, err := Open(t.TempDir(), "h", "p", p)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = l.Event(runner.Event{Kind: runner.TaskStarted})
	l.tasks[0].started = time.Now().Add(-2 * time.Second)
	_, _ = l.Event(runner.Event{Kind: runner.StepDone, Status: runner.StatusCompleted})
	_, _ = l.Event(runner.Event{Kind: runner.TaskDone, Status: runner.StatusCompleted})
	if err := l.Finish(nil, false); err != nil {
		t.Fatal(err)
	}
	a := l.Summary(nil, false)
	time.Sleep(110 * time.Millisecond)
	if a != l.Summary(nil, false) {
		t.Fatal("finished duration still changes")
	}
	for _, text := range []string{"shared/base -> [1] T · 2s", "Total: 1 completed", "Duration:"} {
		if !strings.Contains(a, text) {
			t.Fatalf("missing %q: %s", text, a)
		}
	}
	data, err := os.ReadFile(l.Path)
	if err != nil || !strings.Contains(string(data), a) {
		t.Fatalf("saved summary differs: %v", err)
	}
}
