//go:build windows

package plonkfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsDescriptorACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "variables")
	writeFixture(t, path, `value = "fixture-secret"`)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := checkAccess(f, info, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readChecked(filepath.Dir(path), false, maxFileSize); err == nil {
		t.Fatal("directory accepted")
	}
}
