package plugin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/plugin"
)

func TestPlonkAttributeMasksShortValuesInObjectPlans(t *testing.T) {
	noop := func(context.Context, plugin.Run[int], int) error { return nil }
	object := plugin.NewObject(plugin.ObjectSpec[int, int]{Name: "machine", Attributes: []plugin.Attribute{{Name: "port"}},
		Decode: func(*plugin.Decoder) (int, error) { return 42, nil },
		Read:   func(context.Context, plugin.Run[int], int) (int, bool, error) { return 41, true, nil },
		Create: noop, Delete: noop,
		Diff: func(int, int) []plugin.Change { return []plugin.Change{{Attribute: "port", From: "41", To: "42"}} },
	})
	set, err := plugin.NewSet(plugin.New(plugin.Spec[int]{Name: "fake", Configure: func(*plugin.Decoder) (int, error) { return 0, nil }, Objects: []plugin.Object[int]{object}}))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := set.Get("fake")
	session, err := p.Configure(plugin.NewDecoder("", nil, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var out bytes.Buffer
	err = session.Execute(t.Context(), "machine", 42, false, true, &out, nil, nil, plugin.Approval{}, []string{"port"})
	if err != nil || strings.Contains(out.String(), "41") || strings.Contains(out.String(), "42") || !strings.Contains(out.String(), "(sensitive)") {
		t.Fatal(out.String(), err)
	}
}
