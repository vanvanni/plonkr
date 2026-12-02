package plonkfile

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

const maxDepth = 16

// ReferenceName accepts only plonk.NAME or plonk.GROUP.NAME attribute traversals.
func ReferenceName(t hcl.Traversal) (string, error) {
	if len(t) < 2 || len(t) > maxDepth+1 || t.RootName() != "plonk" {
		return "", fmt.Errorf("use plonk.NAME or plonk.GROUP.NAME (at most 16 segments)")
	}
	parts := []string{}
	for _, step := range t[1:] {
		a, ok := step.(hcl.TraverseAttr)
		if !ok || !validName.MatchString(a.Name) {
			return "", fmt.Errorf("invalid plonk variable name; use dotted lower-case attributes")
		}
		parts = append(parts, a.Name)
	}
	return strings.Join(parts, "."), nil
}

// Object builds the HCL namespace from scalar leaves keyed by dotted names.
// Scalar/group conflicts are rejected instead of silently hiding a value.
func Object(values map[string]cty.Value) (cty.Value, error) {
	type node struct {
		value    *cty.Value
		children map[string]*node
	}
	root := &node{children: map[string]*node{}}
	for name, value := range values {
		parts := strings.Split(name, ".")
		if len(parts) > maxDepth {
			return cty.NilVal, fmt.Errorf("variable path exceeds 16 segments")
		}
		current := root
		for _, part := range parts {
			if !validName.MatchString(part) {
				return cty.NilVal, fmt.Errorf("invalid variable path")
			}
			if current.value != nil {
				return cty.NilVal, fmt.Errorf("variable %s conflicts with a scalar", name)
			}
			if current.children[part] == nil {
				current.children[part] = &node{children: map[string]*node{}}
			}
			current = current.children[part]
		}
		if len(current.children) != 0 {
			return cty.NilVal, fmt.Errorf("variable %s conflicts with a group", name)
		}
		current.value = &value
	}
	var build func(*node) cty.Value
	build = func(n *node) cty.Value {
		if n.value != nil {
			return *n.value
		}
		attrs := map[string]cty.Value{}
		for name, child := range n.children {
			attrs[name] = build(child)
		}
		return cty.ObjectVal(attrs)
	}
	return build(root), nil
}
