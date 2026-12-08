package mariadb

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/plugin/plugintest"
	"github.com/vanvanni/plonkr/secret"
)

type failingBatchTarget struct {
	calls int
	err   error
}

func (r *failingBatchTarget) Run(context.Context, string, io.Reader) error {
	r.calls++
	return r.err
}

func (*failingBatchTarget) Output(context.Context, string, int) ([]byte, error) {
	return nil, errors.New("unexpected read")
}

func TestUserBatchStopsAtFailureAndCancellation(t *testing.T) {
	accounts := definition(t, "users", `users = [
 { name = "first", password = "first-password", grants = [{ database = "app", privileges = ["SELECT"] }] },
 { name = "second", password = "second-password" }
]`).([]accountProvision)
	for _, failure := range []error{errors.New("target refused"), context.Canceled} {
		remote := &failingBatchTarget{err: failure}
		var output bytes.Buffer
		err := applyUsers(t.Context(), plugin.Run[settings]{Target: remote, Out: &output}, accounts)
		if !errors.Is(err, failure) || remote.calls != 1 {
			t.Fatalf("batch continued after failure: %v, calls %d", err, remote.calls)
		}
	}
}

func FuzzMariaDBUserCatalog(f *testing.F) {
	for _, source := range []string{
		`users = []`,
		`users = null`,
		`users = [null]`,
		`users = [{ name = "app", password = "don't\\escape;$()", host = "%", grants = [{ database = "app_data", privileges = ["ALL"] }] }]`,
		`users = [{ name = "app", password = "secret" }, { name = "app", password = "other" }]`,
		`users = [{ name = "app", password = "secret", grants = [{ database = "*", privileges = ["SUPER"] }] }]`,
	} {
		f.Add(source)
	}
	f.Fuzz(func(t *testing.T, source string) {
		if len(source) > 64<<10 {
			t.Skip()
		}
		r := &secret.Redactor{}
		defer r.Clear()
		info, _ := Plugin().Action("users")
		d, err := plugintest.Decode(source, "catalog", info.Attributes, nil, r)
		if err != nil {
			return
		}
		value, err := info.Decode(d)
		if err != nil {
			return
		}
		remote := &target{}
		var output bytes.Buffer
		if err := applyUsers(t.Context(), plugin.Run[settings]{Target: remote, Out: &output}, value.([]accountProvision)); err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"CREATE USER", "GRANT ", "IDENTIFIED BY"} {
			if strings.Contains(remote.script, forbidden) || strings.Contains(output.String(), forbidden) {
				t.Fatal("SQL escaped stdin boundary")
			}
		}
	})
}
