package profile

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/vanvanni/plonkr/posix"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// ConfigEdit describes a batch of edits to one existing remote text file.
type ConfigEdit struct {
	Path    string            `json:"path"`
	Section string            `json:"section"`
	Set     map[string]string `json:"set"`
	Replace []LineReplacement `json:"replace"`
}

// LineReplacement matches a complete line and can replace it with a block.
type LineReplacement struct {
	From string `json:"from"`
	To   string `json:"to"`
}

var configKey = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func configEditAction(args []cty.Value) (action, error) {
	if !isType(args[0], cty.String) || !posix.SafePath(args[0].AsString()) {
		return action{}, fmt.Errorf("config_edit requires a clean absolute target file path")
	}
	if !args[1].Type().IsObjectType() || args[1].IsNull() {
		return action{}, fmt.Errorf("config_edit requires an options object")
	}
	// Static checks evaluate snippet arguments as typed unknowns. Binding
	// re-evaluates the call with the supplied values before decoding the step.
	if !args[1].IsWhollyKnown() {
		return action{step: Step{Op: OpConfigEdit}}, nil
	}
	edit := &ConfigEdit{Path: args[0].AsString()}
	for name, value := range args[1].AsValueMap() {
		switch name {
		case "section":
			if !isType(value, cty.String) || !configLine(value.AsString()) ||
				strings.TrimSpace(value.AsString()) != value.AsString() ||
				value.AsString() == "" || strings.ContainsAny(value.AsString(), "[]") {
				return action{}, fmt.Errorf("config_edit section must be a non-empty INI section name")
			}
			edit.Section = value.AsString()
		case "set":
			settings, err := configSettings(value)
			if err != nil {
				return action{}, err
			}
			edit.Set = settings
		case "replace":
			replacements, err := configReplacements(value)
			if err != nil {
				return action{}, err
			}
			edit.Replace = replacements
		default:
			return action{}, fmt.Errorf("config_edit accepts only section, set and replace options")
		}
	}
	if len(edit.Set)+len(edit.Replace) == 0 || (edit.Section != "" && len(edit.Set) == 0) {
		return action{}, fmt.Errorf("config_edit requires set or replace edits, and section requires set")
	}
	return action{step: Step{Op: OpConfigEdit, Text: "config_edit " + edit.Path, ConfigEdit: edit}}, nil
}

func configSettings(value cty.Value) (map[string]string, error) {
	if !value.Type().IsObjectType() || value.IsNull() || value.LengthInt() == 0 || value.LengthInt() > 256 {
		return nil, fmt.Errorf("config_edit set requires an object with 1 to 256 settings")
	}
	result := make(map[string]string, value.LengthInt())
	for key, setting := range value.AsValueMap() {
		text, err := convert.Convert(setting, cty.String)
		if !configKey.MatchString(key) || err != nil || !isType(text, cty.String) || !configLine(text.AsString()) {
			return nil, fmt.Errorf("config_edit set requires INI keys and single-line string, number or boolean values")
		}
		result[key] = text.AsString()
	}
	return result, nil
}

func configReplacements(value cty.Value) ([]LineReplacement, error) {
	if !isSequence(value) || value.LengthInt() == 0 || value.LengthInt() > 256 {
		return nil, fmt.Errorf("config_edit replace requires a list of 1 to 256 replacements")
	}
	result := make([]LineReplacement, 0, value.LengthInt())
	seen := make(map[string]bool)
	for items := value.ElementIterator(); items.Next(); {
		_, item := items.Element()
		if !item.Type().IsObjectType() || item.IsNull() || item.LengthInt() != 2 ||
			!item.Type().HasAttribute("from") || !item.Type().HasAttribute("to") {
			return nil, fmt.Errorf("config_edit replace entries require from and to")
		}
		from, to := item.GetAttr("from"), item.GetAttr("to")
		if !isType(from, cty.String) || !isType(to, cty.String) ||
			!configLine(from.AsString()) || !validReplacementText(to.AsString()) ||
			strings.TrimSpace(from.AsString()) == "" || strings.TrimSpace(to.AsString()) == "" ||
			from.AsString() == to.AsString() || seen[from.AsString()] || seen[to.AsString()] {
			return nil, fmt.Errorf("config_edit replace requires a distinct non-blank source line and replacement text without a trailing newline")
		}
		seen[from.AsString()], seen[to.AsString()] = true, true
		result = append(result, LineReplacement{From: from.AsString(), To: to.AsString()})
	}
	return result, nil
}

func validReplacementText(value string) bool {
	if strings.HasSuffix(value, "\n") {
		return false
	}
	for line := range strings.SplitSeq(value, "\n") {
		if !configLine(line) {
			return false
		}
	}
	return true
}

func configLine(value string) bool {
	return !strings.ContainsFunc(value, func(r rune) bool {
		return r != '\t' && (unicode.IsControl(r) || r == '\u2028' || r == '\u2029')
	})
}
