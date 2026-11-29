//go:build windows

package plonkfile

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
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
	for _, credential := range []bool{false, true} {
		if _, err := checkAccess(f, info, credential); err != nil {
			t.Fatalf("credential=%v: %v", credential, err)
		}
	}
	if _, _, err := readChecked(filepath.Dir(path), false, maxFileSize); err == nil {
		t.Fatal("directory accepted")
	}
}

func TestEnabledAdministrators(t *testing.T) {
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		groups []windows.SIDAndAttributes
		want   bool
	}{
		{name: "no membership"},
		{
			name:   "enabled administrator",
			groups: []windows.SIDAndAttributes{{Sid: admin, Attributes: windows.SE_GROUP_ENABLED}},
			want:   true,
		},
		{
			name:   "disabled administrator",
			groups: []windows.SIDAndAttributes{{Sid: admin}},
		},
		{
			name:   "filtered UAC administrator",
			groups: []windows.SIDAndAttributes{{Sid: admin, Attributes: windows.SE_GROUP_USE_FOR_DENY_ONLY}},
		},
		{
			name: "deny only overrides enabled",
			groups: []windows.SIDAndAttributes{{
				Sid: admin, Attributes: windows.SE_GROUP_ENABLED | windows.SE_GROUP_USE_FOR_DENY_ONLY,
			}},
		},
		{
			name:   "unrelated enabled group",
			groups: []windows.SIDAndAttributes{{Sid: users, Attributes: windows.SE_GROUP_ENABLED}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasEnabledAdministrators(tt.groups); got != tt.want {
				t.Fatalf("hasEnabledAdministrators() = %v, want %v", got, tt.want)
			}
		})
	}
}
