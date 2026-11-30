package profile

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2/hclsyntax"
)

type assetLayout struct {
	snippets string
	scripts  string
	files    string
}

func defaultLayout() assetLayout {
	return assetLayout{snippets: "snippets", scripts: "scripts", files: "files"}
}

// Asset paths use portable slash-separated paths and stay inside the setup root.
func assetPath(value string) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsAny(value, "\\:") || strings.ContainsFunc(value, unicode.IsControl) {
		return "", fmt.Errorf("asset path must be a portable relative path inside the setup root")
	}
	local, err := filepath.Localize(value)
	if err != nil || path.Clean(value) != value {
		return "", fmt.Errorf("asset path must be a relative path without traversal")
	}
	for _, part := range strings.Split(value, "/") {
		if protectedMetadata(part) {
			return "", fmt.Errorf("refusing Syncthing metadata path")
		}
	}
	return local, nil
}

func (p *Program) readLayout(body *hclsyntax.Body, entry bool) error {
	seen := false
	for _, block := range body.Blocks {
		if block.Type != "plonkr" {
			continue
		}
		if !entry || seen || len(block.Labels) != 0 {
			return fmt.Errorf("%s: plonkr must be one unlabelled block in the selected profile only", block.DefRange())
		}
		seen = true
		fields, err := literalFields(block.Body, "snippets_dir", "scripts_dir", "files_dir")
		if err != nil {
			return err
		}
		for name, target := range map[string]*string{
			"snippets_dir": &p.layout.snippets,
			"scripts_dir":  &p.layout.scripts,
			"files_dir":    &p.layout.files,
		} {
			if _, set := fields.values[name]; !set {
				continue
			}
			value := fields.requiredString(name)
			if fields.err != nil {
				return fields.err
			}
			local, err := assetPath(value)
			if err != nil {
				return fmt.Errorf("%s: %s: %w", block.DefRange(), name, err)
			}
			*target = local
		}
	}
	return nil
}
