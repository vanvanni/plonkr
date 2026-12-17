package profile

import (
	"cmp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// HCL's error string summarizes additional diagnostics as a count. Report each
// error with its location and detail while preserving the original diagnostics.
type detailedDiagnostics struct{ hcl.Diagnostics }

func (d detailedDiagnostics) Error() string {
	errors := slices.DeleteFunc(slices.Clone(d.Diagnostics), func(diag *hcl.Diagnostic) bool {
		return diag.Severity != hcl.DiagError
	})
	slices.SortStableFunc(errors, func(a, b *hcl.Diagnostic) int {
		if a.Subject != nil && b.Subject != nil {
			if order := cmp.Compare(a.Subject.Filename, b.Subject.Filename); order != 0 {
				return order
			}
			if order := cmp.Compare(a.Subject.Start.Byte, b.Subject.Start.Byte); order != 0 {
				return order
			}
		} else if a.Subject != nil {
			return -1
		} else if b.Subject != nil {
			return 1
		}
		return cmp.Compare(a.Summary, b.Summary)
	})
	messages := make([]string, 0, len(errors))
	for _, diag := range errors {
		message := diag.Summary
		if diag.Detail != "" && diag.Detail != diag.Summary {
			message += ". " + diag.Detail
		}
		if diag.Subject != nil {
			message = diag.Subject.String() + ": " + message
		}
		messages = append(messages, message)
	}
	return strings.Join(messages, "\n")
}

func (d detailedDiagnostics) Unwrap() error { return d.Diagnostics }
