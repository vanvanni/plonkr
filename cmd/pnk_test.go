package cmd

import (
	"path/filepath"
	"testing"
)

func TestPNKReferences(t *testing.T) {
	base := t.TempDir()
	writeProfile(t, filepath.Join(base, "web.pnk"), "PNK")
	for _, ref := range []string{"web", filepath.Join(base, "web.pnk")} {
		p, err := loadProfileRef(ref, base, true)
		if err != nil || p.Name != "PNK" {
			t.Fatalf("%s: got %+v, %v", ref, p, err)
		}
	}
	if !isExplicitPath("nested/web.pnk") || !isExplicitPath("web.pnk") {
		t.Fatal(".pnk filename must be an explicit path")
	}
}
