// Package plonkfile reads local, uncommitted variables without exposing values in diagnostics.
package plonkfile

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
)

const (
	maxFileSize  = 1 << 20
	maxValueSize = 64 << 10
	maxValues    = 1024
)

// Options chooses the profile base and additional files in increasing precedence.
type Options struct {
	Base  string
	Files []string
}

// Source identifies provenance without recording a secret or its fingerprint.
type Source struct{ Path string }

type entry struct {
	value  secret.Value
	typed  cty.Value
	source Source
}

// Set owns loaded values. Reports contain source paths, variable names and notices only.
type Set struct {
	values  map[string]entry
	Reports []string
}

func (s *Set) Format(state fmt.State, _ rune) { fmt.Fprint(state, "(sensitive variables)") }

func (s *Set) Lookup(name string) (secret.Value, Source, bool) {
	v, ok := s.values[name]
	return v.value, v.source, ok
}

// Typed preserves the HCL scalar type for controller expressions.
func (s *Set) Typed(name string) (cty.Value, bool) {
	v, ok := s.values[name]
	return v.typed, ok
}

func (s *Set) Names() []string { return slices.Sorted(maps.Keys(s.values)) }

func (s *Set) Close() {
	for _, v := range s.values {
		v.value.Clear()
	}
	clear(s.values)
}

// Load does no IO when no names are wanted. All entries of a selected file are
// checked, including unused values, so a typo cannot hide unsafe syntax.
func Load(ctx context.Context, opts Options, want []string) (_ *Set, err error) {
	set := &Set{values: map[string]entry{}}
	defer func() {
		if err != nil {
			set.Close()
		}
	}()
	if len(want) == 0 {
		return set, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type candidate struct {
		path     string
		optional bool
	}
	var paths []candidate
	if os.Getenv("PLONK_FILE_DISCOVERY") != "off" {
		paths = append(paths, candidate{filepath.Join(opts.Base, ".plonkr"), true})
	}
	for _, path := range append(filepath.SplitList(os.Getenv("PLONK_FILE")), opts.Files...) {
		if strings.TrimSpace(path) == "" {
			return nil, fmt.Errorf("--plonk-file path must not be empty")
		}
		paths = append(paths, candidate{path, false})
	}
	for _, c := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path, err := filepath.Abs(c.path)
		if err != nil {
			return nil, fmt.Errorf("resolve variables file path")
		}
		data, reports, err := readChecked(path, false, maxFileSize)
		if c.optional && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("variables file %q: %w", path, err)
		}
		set.Reports = append(set.Reports, reports...)
		reports, err = gitCheck(ctx, path)
		if err != nil {
			clear(data)
			return nil, err
		}
		set.Reports = append(set.Reports, reports...)
		resolved, resolveErr := filepath.EvalSymlinks(path)
		if resolveErr == nil && resolved != path {
			reports, err = gitCheck(ctx, resolved)
			if err != nil {
				clear(data)
				return nil, err
			}
			set.Reports = append(set.Reports, reports...)
		}
		values, err := parse(data, path)
		clear(data)
		if err != nil {
			return nil, err
		}
		set.Reports = append(set.Reports, fmt.Sprintf("variables: %s (%d values)", path, len(values)))
		merged := map[string]cty.Value{}
		for name, old := range set.values {
			merged[name] = old.typed
		}
		maps.Copy(merged, values)
		if _, err := Object(merged); err != nil {
			return nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(values)) {
			v := values[name]
			if old, ok := set.values[name]; ok {
				set.Reports = append(set.Reports, fmt.Sprintf("note: %s overrides %s from %s", path, name, old.source.Path))
				old.value.Clear()
			}
			set.values[name] = entry{value: secret.New(textValue(v)), typed: v, source: Source{Path: path}}
		}
		if len(set.values) > maxValues {
			return nil, fmt.Errorf("variables exceed 1024 values across source files")
		}
	}
	return set, nil
}
