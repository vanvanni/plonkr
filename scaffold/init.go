// Package scaffold creates editable Plonkr starter setups without replacing files.
package scaffold

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed templates/gitignore.tmpl templates/plonkr.tmpl templates/plonkr.example.tmpl
//go:embed templates/README.md.tmpl templates/main.hcl.tmpl templates/shared/base.hcl.tmpl
//go:embed templates/snippets/inspect.hcl.tmpl templates/scripts/inspect.sh.tmpl
//go:embed templates/files/units/example.service.tmpl
var templates embed.FS

// Init creates a setup in dir. Conflicts are checked before writing starter files.
// A write failure can leave a partial setup; existing files are never replaced.
func Init(ctx context.Context, dir string, out io.Writer) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for _, part := range strings.FieldsFunc(abs, func(r rune) bool { return r == '/' || r == '\\' }) {
		name := strings.ToLower(part)
		if strings.HasPrefix(name, ".stfolder") || strings.HasPrefix(name, ".stignore") ||
			strings.HasPrefix(name, ".stversions") || strings.HasPrefix(name, ".syncthing") ||
			strings.HasPrefix(name, "~syncthing~") || strings.Contains(name, ".sync-conflict-") {
			return fmt.Errorf("refusing Syncthing metadata destination")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if info, err := os.Lstat(abs); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("init destination must not be a symlink")
	}
	if err := os.MkdirAll(abs, 0755); err != nil {
		return fmt.Errorf("create setup directory: %w", err)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return err
	}
	defer root.Close()
	entries := []string{
		".gitignore", ".plonkr", ".plonkr.example", "README.md", "main.hcl",
		"shared/base.hcl", "snippets/inspect.hcl", "scripts/inspect.sh", "files/units/example.service",
	}
	for _, name := range entries {
		parts := strings.Split(name, "/")
		for i := range parts {
			part := filepath.Join(parts[:i+1]...)
			info, err := root.Lstat(part)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("check %q: %w", part, err)
			}
			if i == len(parts)-1 || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("init conflict at %q; existing files are preserved", part)
			}
		}
	}
	for _, name := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := templates.ReadFile("templates/" + strings.TrimPrefix(name, ".") + ".tmpl")
		if err != nil {
			return err
		}
		if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		mode := fs.FileMode(0644)
		if name == ".plonkr" {
			mode = 0600
		}
		file, err := root.OpenFile(filepath.FromSlash(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return fmt.Errorf("create %q: %w", name, err)
		}
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return fmt.Errorf("write %q: %w", name, writeErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if _, err := fmt.Fprintf(out, "Created %s\n", name); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(out, "Setup ready. From this directory, run: plonk validate main")
	return err
}
