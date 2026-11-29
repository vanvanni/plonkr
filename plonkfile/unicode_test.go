package plonkfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileRejectsUnicodeNormalization(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "credential")
	raw := "private-e\u0301-value"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := parse([]byte(`password=file("credential")`), filepath.Join(dir, ".plonkr"))
	if err == nil || !strings.Contains(err.Error(), "Unicode") || strings.Contains(err.Error(), raw) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("private-é-value"), 0600); err != nil {
		t.Fatal(err)
	}
	values, err := parse([]byte(`password=file("credential")`), filepath.Join(dir, ".plonkr"))
	if err != nil || values["password"].AsString() != "private-é-value" {
		t.Fatal("NFC credential changed", err)
	}
}
