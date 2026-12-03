package plugin

import (
	"context"
	"errors"
)

type tlsApprovalKey struct{}

// WithTLSApproval supplies a separate server-identity approval callback. It must
// not inherit approval of destructive actions or changes to managed objects.
func WithTLSApproval(ctx context.Context, approve func(context.Context, string, string) error) context.Context {
	return context.WithValue(ctx, tlsApprovalKey{}, approve)
}

// ApproveTLS asks the caller to verify an untrusted HTTPS certificate.
// The provider must pin the approved certificate before sending credentials.
func ApproveTLS(ctx context.Context, endpoint, fingerprint string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	approve, _ := ctx.Value(tlsApprovalKey{}).(func(context.Context, string, string) error)
	if approve == nil {
		return errors.New("HTTPS certificate requires interactive approval or a verified tls_fingerprint")
	}
	return approve(ctx, endpoint, fingerprint)
}
