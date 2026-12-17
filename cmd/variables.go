package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/vanvanni/plonkr/plonkfile"
	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/secret"
	"github.com/zclconf/go-cty/cty"
)

// Resolve graph-shaping values before parsing dynamic flags or prompting for
// arguments. The ordinary binding pass still selects active runtime variables.
func loadProgramVariables(
	ctx context.Context,
	ref, dir string,
	explicit bool,
	files []string,
	preview bool,
	out io.Writer,
) (*profile.Program, error) {
	p, err := loadProgramRef(ref, dir, explicit)
	var pending *profile.PreparationVariables
	if !errors.As(err, &pending) {
		return p, err
	}
	set, err := plonkfile.Load(ctx, plonkfile.Options{Base: pending.Base, Files: files}, pending.Names)
	if err != nil {
		return nil, err
	}
	defer set.Close()
	values := map[string]cty.Value{}
	for _, name := range set.Names() {
		values[name], _ = set.Typed(name)
	}
	p, err = loadProgramRef(
		ref,
		dir,
		explicit,
		values,
	)
	if errors.As(err, &pending) {
		if preview {
			message := "Unresolved variables: %s\n" +
				"Profile discovery needs these values before the full plan can be checked.\n"
			_, err = fmt.Fprintf(out, message, strings.Join(pending.Names, ", "))
			return nil, err
		}
		return nil, fmt.Errorf("missing variables: %s; add them to .plonkr or --plonk-file",
			strings.Join(pending.Names, ", "))
	}
	return p, err
}

func bindRunVariables(ctx context.Context, p *profile.Program, args map[string]cty.Value, files []string, flags, bypass map[string]bool, preview bool, out io.Writer) (*profile.Plan, error) {
	want, destinations, err := p.VariableNeeds(args, flags, bypass)
	if err != nil {
		return nil, err
	}
	set, err := plonkfile.Load(ctx, plonkfile.Options{Base: p.BaseDirectory(), Files: files}, want)
	if err != nil {
		return nil, err
	}
	defer set.Close()
	r := &secret.Redactor{}
	defer r.Clear()
	for _, n := range set.Names() {
		v, _, _ := set.Lookup(n)
		r.AddForms(secret.New(v.Reveal()))
	}
	var reports []string
	reports = append(reports, set.Reports...)
	reports = append(reports, destinations...)
	values := map[string]cty.Value{}
	var missing []string
	for _, n := range set.Names() {
		if v, ok := set.Typed(n); ok {
			values[n] = v
			_, source, _ := set.Lookup(n)
			reports = append(reports, "variable "+n+" from "+source.Path)
		}
	}
	for _, n := range want {
		if _, ok := values[n]; !ok {
			missing = append(missing, n)
		}
	}
	if preview {
		for _, n := range set.Names() {
			v, _, _ := set.Lookup(n)
			if len(v.Reveal()) < 4 {
				reports = append(reports, "warning: variable "+n+" is too short to mask in output")
			}
			used := false
			for _, w := range want {
				used = used || w == n
			}
			if !used {
				reports = append(reports, "note: unused variable "+n)
			}
		}
	}
	if len(missing) > 0 {
		if !preview {
			return nil, fmt.Errorf("missing variables: %s; add them to .plonkr or --plonk-file", strings.Join(missing, ", "))
		}
		for _, report := range reports {
			if _, err := fmt.Fprintln(out, sanitizeSingleLine(r.Text(report))); err != nil {
				return nil, err
			}
		}
		_, err := fmt.Fprintf(out, "Unresolved variables: %s\nAdd them to .plonkr or pass --plonk-file to check the full plan.\n", strings.Join(missing, ", "))
		return nil, err
	}
	plan, err := p.BindVariables(args, values, flags, bypass)
	if err != nil {
		return nil, err
	}
	plan.VariableReports = reports
	for _, r := range reports {
		if _, err := fmt.Fprintln(out, sanitizeSingleLine(plan.Secrets.Text(r))); err != nil {
			plan.ClosePlugins()
			return nil, err
		}
	}
	return plan, nil
}

type redactedError struct {
	error
	text string
}

func (e redactedError) Error() string { return e.text }
func (e redactedError) Unwrap() error { return e.error }
