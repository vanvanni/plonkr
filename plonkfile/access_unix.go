//go:build !windows

package plonkfile

import (
	"fmt"
	"os"
	"syscall"
)

func readFlags() int                             { return os.O_RDONLY | syscall.O_NONBLOCK }
func openReadOnly(path string) (*os.File, error) { return os.OpenFile(path, readFlags(), 0) }

func checkAccess(f *os.File, info os.FileInfo, credential bool) ([]string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("cannot verify file ownership")
	}
	ownerOK := int(stat.Uid) == os.Geteuid() || (credential && stat.Uid == 0)
	if !ownerOK {
		return nil, fmt.Errorf("file must be owned by the user running plonk; choose a profiles directory you own")
	}
	mask := os.FileMode(0077)
	if credential {
		mask = 0022
	}
	if info.Mode().Perm()&mask != 0 {
		return nil, fmt.Errorf("unsafe file permissions; use chmod 600 %q", f.Name())
	}
	return nil, nil
}
