//go:build !windows

package plonkfile

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestUnixAccessModesAndOwnership(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "variables")
	writeFixture(t, path, `value = "secret"`)
	for _, mode := range []os.FileMode{0600, 0400, 0640, 0604, 0666} {
		t.Run(fmt.Sprintf("%o", mode), func(t *testing.T) {
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			data, _, err := readChecked(path, false, maxFileSize)
			clear(data)
			if (err == nil) != (mode&0077 == 0) {
				t.Fatalf("mode %o error %v", mode, err)
			}
			data, _, err = readChecked(path, true, maxValueSize)
			clear(data)
			if (err == nil) != (mode&0022 == 0) {
				t.Fatalf("credential mode %o error %v", mode, err)
			}
		})
	}
	if os.Geteuid() == 0 {
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, 65534, -1); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readChecked(path, false, maxFileSize); err == nil {
			t.Fatal("wrong owner accepted")
		}
	}
}

func TestUnixNonregularAndSymlinks(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "variables")
	writeFixture(t, path, `value = "secret"`)
	link := filepath.Join(base, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	data, _, err := readChecked(link, false, maxFileSize)
	clear(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := readChecked(base, false, maxFileSize); err == nil {
		t.Fatal("directory accepted")
	}
	fifo := filepath.Join(base, "fifo")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, _, err := readChecked(fifo, false, maxFileSize); err == nil {
		t.Fatal("FIFO accepted")
	}
	if time.Since(start) > time.Second {
		t.Fatal("FIFO open blocked")
	}
	outside := filepath.Join(t.TempDir(), "credential")
	writeFixture(t, outside, "secret")
	if err := os.Symlink(outside, filepath.Join(base, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := readCredential(base, "escape"); err == nil {
		t.Fatal("relative symlink escaped root")
	}
	if err := os.Symlink("variables", filepath.Join(base, "safe")); err != nil {
		t.Fatal(err)
	}
	data, err = readCredential(base, "safe")
	clear(data)
	if err != nil {
		t.Fatal(err)
	}
}

func TestDescriptorSurvivesPathReplacement(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "variables")
	writeFixture(t, path, "safe-secret")
	f, err := openReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(path, filepath.Join(base, "old")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, path, "replacement-secret")
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	data, _, err := readDescriptor(f, false, maxFileSize)
	defer clear(data)
	if err != nil || string(data) != "safe-secret" {
		t.Fatalf("descriptor not used: %v", err)
	}
}
