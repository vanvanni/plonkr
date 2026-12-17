package plugin

import (
	"fmt"
	"maps"
	"math/big"
	"slices"

	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
)

// Decoder reads validated attributes without implicit conversions or secret disclosure.
type Decoder struct {
	label    string
	path     string
	values   map[string]cty.Value
	schema   map[string]Attribute
	redactor *secret.Redactor
	err      error
	children []*Decoder
}

func NewDecoder(label string, values map[string]cty.Value, attrs []Attribute, redactor *secret.Redactor) *Decoder {
	d := &Decoder{label: label, values: values, schema: map[string]Attribute{}, redactor: redactor}
	for _, a := range attrs {
		d.schema[a.Name] = a
	}
	return d
}
func (d *Decoder) Label() string { return d.label }

// Has reports whether an attribute was supplied, without reading its value.
func (d *Decoder) Has(name string) bool {
	_, ok := d.values[name]
	return ok
}

// Only rejects unknown members of a nested object, whose schema belongs to its provider.
func (d *Decoder) Only(names ...string) {
	for _, name := range slices.Sorted(maps.Keys(d.values)) {
		found := false
		for _, allowed := range names {
			found = found || name == allowed
		}
		if !found && d.err == nil {
			d.err = fmt.Errorf("unknown object attribute %q; allowed attributes: %v", d.path+name, names)
		}
	}
}
func (d *Decoder) Err() error {
	if d.err != nil {
		return d.err
	}
	for _, child := range d.children {
		if err := child.Err(); err != nil {
			return err
		}
	}
	return nil
}
func (d *Decoder) fail(name, reason string) {
	if d.err == nil {
		d.err = fmt.Errorf("attribute %s %s", d.path+name, reason)
	}
}
func (d *Decoder) value(name string, sensitive bool) (cty.Value, bool) {
	a, declared := d.schema[name]
	if !declared || a.Sensitive != sensitive {
		d.fail(name, "cannot be read with this access mode")
		return cty.NilVal, false
	}
	v, ok := d.values[name]
	if !ok {
		return cty.NilVal, false
	}
	if !v.IsWhollyKnown() || v.IsNull() || v.ContainsMarked() {
		d.fail(name, "must be a known, non-null value")
		return cty.NilVal, false
	}
	return v, true
}
func (d *Decoder) String(name string) string {
	if !d.Has(name) {
		d.fail(name, "is required")
		return ""
	}
	v, ok := d.value(name, false)
	if !ok || !v.Type().Equals(cty.String) {
		d.fail(name, "must be a string")
		return ""
	}
	return v.AsString()
}
func (d *Decoder) OptionalString(name, fallback string) string {
	if _, ok := d.values[name]; !ok {
		return fallback
	}
	return d.String(name)
}
func (d *Decoder) Int(name string) int {
	if !d.Has(name) {
		d.fail(name, "is required")
		return 0
	}
	v, ok := d.value(name, false)
	if ok && v.Type().Equals(cty.Number) {
		n, acc := v.AsBigFloat().Int64()
		if acc == big.Exact && int64(int(n)) == n {
			return int(n)
		}
	}
	d.fail(name, "must be an integer within range")
	return 0
}
func (d *Decoder) Bool(name string, fallback bool) bool {
	v, ok := d.value(name, false)
	if !ok {
		return fallback
	}
	if v.Type().Equals(cty.Bool) {
		return v.True()
	}
	d.fail(name, "must be a boolean")
	return false
}
func (d *Decoder) Strings(name string) []string {
	v, ok := d.value(name, false)
	if !ok {
		return nil
	}
	if !v.Type().IsTupleType() && !v.Type().IsListType() {
		d.fail(name, "must be a list of strings")
		return nil
	}
	out := []string{}
	for i, x := range v.AsValueSlice() {
		if x.IsNull() || !x.Type().Equals(cty.String) {
			d.fail(fmt.Sprintf("%s[%d]", name, i), "must be a string")
			return nil
		}
		out = append(out, x.AsString())
	}
	return out
}
func (d *Decoder) Object(name string) *Decoder {
	if !d.Has(name) {
		d.fail(name, "is required")
		return d
	}
	v, ok := d.value(name, false)
	if !ok || !v.Type().IsObjectType() {
		d.fail(name, "must be an object")
		return d
	}
	values := v.AsValueMap()
	attrs := []Attribute{}
	for n := range values {
		attrs = append(attrs, Attribute{Name: n})
	}
	child := NewDecoder(d.label, values, attrs, d.redactor)
	child.path = d.path + name + "."
	d.children = append(d.children, child)
	return child
}

// Objects reads a list of objects using the attribute's nested member schema.
func (d *Decoder) Objects(name string) []*Decoder {
	v, ok := d.value(name, false)
	if !ok {
		return nil
	}
	if !v.Type().IsTupleType() && !v.Type().IsListType() {
		d.fail(name, "must be a list of objects")
		return nil
	}
	attrs := d.schema[name].Members
	names := make([]string, 0, len(attrs))
	for _, a := range attrs {
		names = append(names, a.Name)
	}
	objects := []*Decoder{}
	for i, item := range v.AsValueSlice() {
		itemName := fmt.Sprintf("%s[%d]", name, i)
		if item.IsNull() || !item.Type().IsObjectType() {
			d.fail(itemName, "must be an object")
			return nil
		}
		child := NewDecoder(d.label, item.AsValueMap(), attrs, d.redactor)
		child.path = d.path + itemName + "."
		child.Only(names...)
		d.children = append(d.children, child)
		objects = append(objects, child)
	}
	return objects
}
func (d *Decoder) Secret(name string) secret.Value {
	if !d.Has(name) {
		d.fail(name, "is required")
		return secret.Value{}
	}
	v, ok := d.value(name, true)
	if !ok || !v.Type().Equals(cty.String) {
		d.fail(name, "must be a string")
		return secret.Value{}
	}
	s := secret.New(v.AsString())
	if d.redactor != nil {
		d.redactor.AddForms(s)
	}
	return s
}
