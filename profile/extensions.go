package profile

import (
	"os"
	"path/filepath"
	"strings"
)

func isProfileExtension(ext string) bool { return ext == ".hcl" || ext == ".pnk" }

func trimProfileExtension(name string) string {
	if ext := filepath.Ext(name); isProfileExtension(ext) {
		return strings.TrimSuffix(name, ext)
	}
	return name
}

// Keep existing HCL resolution stable. Only a missing file permits fallback;
// directories, permission failures and invalid HCL must remain errors.
func resolveProfileFile(root *os.Root, name string) (string, error) {
	file := name + ".hcl"
	if _, err := root.Stat(file); !os.IsNotExist(err) {
		return file, err
	}
	file = name + ".pnk"
	_, err := root.Stat(file)
	return file, err
}
