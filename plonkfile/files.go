package plonkfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ReadTextFile reads controller text with the same safety limits as credential
// files. Relative paths are confined to base; absolute paths are allowed.
// Contents, including trailing newlines, are preserved.
func ReadTextFile(base, path string) (string, error) {
	data, err := readCredential(base, path)
	if err != nil {
		return "", credentialReadReason(err)
	}
	defer clear(data)
	text := string(data)
	if !norm.NFC.IsNormalString(text) {
		return "", fmt.Errorf("text must be NFC-normalized")
	}
	return text, nil
}

// The caller supplies file context. Credential paths can themselves be private.
func credentialReadReason(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("file does not exist")
	}
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("permission denied")
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

func protectedPath(path string) bool {
	for _, part := range strings.FieldsFunc(strings.ToLower(path), func(r rune) bool { return r == '/' || r == '\\' }) {
		if strings.HasPrefix(part, ".stfolder") || strings.HasPrefix(part, ".stignore") ||
			strings.HasPrefix(part, ".stversions") || strings.HasPrefix(part, ".syncthing") ||
			strings.HasPrefix(part, "~syncthing~") || strings.Contains(part, ".sync-conflict-") {
			return true
		}
	}
	return false
}

func safePath(path string) error {
	if protectedPath(path) {
		return fmt.Errorf("refusing Syncthing metadata path")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil && protectedPath(resolved) {
		return fmt.Errorf("refusing Syncthing metadata target")
	}
	return nil
}

func readChecked(path string, credential bool, limit int64) ([]byte, []string, error) {
	if err := safePath(path); err != nil {
		return nil, nil, err
	}
	f, err := openReadOnly(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return readDescriptor(f, credential, limit)
}

func readDescriptor(f *os.File, credential bool, limit int64) ([]byte, []string, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("cannot inspect open file")
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("must be a regular file")
	}
	reports, err := checkAccess(f, info, credential)
	if err != nil {
		return nil, nil, err
	}
	if info.Size() > limit {
		return nil, nil, fmt.Errorf("file exceeds the %d KiB limit", limit>>10)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		clear(data)
		return nil, nil, fmt.Errorf("cannot read file")
	}
	if int64(len(data)) > limit {
		clear(data)
		return nil, nil, fmt.Errorf("file exceeds the %d KiB limit", limit>>10)
	}
	return data, reports, nil
}

func readCredential(base, path string) ([]byte, error) {
	if filepath.IsAbs(path) {
		data, _, err := readChecked(path, true, maxValueSize)
		return validCredential(data, err)
	}
	if err := safePath(filepath.Join(base, path)); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, fmt.Errorf("cannot open credential directory")
	}
	defer root.Close()
	f, err := root.OpenFile(path, readFlags(), 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, _, err := readDescriptor(f, true, maxValueSize)
	return validCredential(data, err)
}

func validCredential(data []byte, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		clear(data)
		return nil, fmt.Errorf("credential must be UTF-8 without NUL")
	}
	return data, nil
}
