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

type target struct {
	calls         int
	script, input string
	err           error
}

func (t *target) Run(_ context.Context, script string, in io.Reader) error {
	t.calls++
	t.script = script
	b, err := io.ReadAll(in)
	t.input = string(b)
	return errors.Join(t.err, err)
}

func (*target) Output(context.Context, string, int) ([]byte, error) {
	return nil, errors.New("unexpected read")
}

func definition(t *testing.T, name, source string) any {
	t.Helper()
	a, ok := Plugin().Action(name)
	if !ok {
		t.Fatal("missing action")
	}
	d, err := plugintest.Decode(
		source,
		"fixture",
		a.Attributes,
		nil,
		&secret.Redactor{},
	)
	if err != nil {
		t.Fatal(err)
	}
	o, err := a.Decode(d)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestTransportAndDryRun(t *testing.T) {
	p := Plugin()
	d, err := plugintest.Decode(
		`socket = "/run/mysqld/socket with spaces"`,
		"mariadb",
		p.Settings,
		nil,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	s, err := p.Configure(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	value := definition(t, "user", "user = \"application\"\npassword = \"don't\\\\escape; --\"\n")
	remote := &target{}
	var out bytes.Buffer
	for _, dry := range []bool{true, false} {
		err := s.Execute(
			t.Context(),
			"user",
			value,
			false,
			dry,
			&out,
			remote,
			nil,
			plugin.Approval{},
		)
		if err != nil {
			t.Fatal(err)
		}
		if dry && remote.calls != 0 {
			t.Fatal("dry run contacted SSH")
		}
	}
	if strings.Contains(remote.script, "don't") || strings.Contains(out.String(), "don't") {
		t.Fatal("password escaped stdin boundary")
	}
	if !strings.Contains(remote.input, "'don''t\\escape; --'") ||
		!strings.Contains(remote.input, "NO_BACKSLASH_ESCAPES,NO_AUTO_CREATE_USER") {
		t.Fatalf("unsafe SQL: %s", remote.input)
	}
	if !strings.Contains(remote.script, "--no-defaults") || !strings.Contains(remote.script, "--binary-mode") {
		t.Fatal("client configuration can reinterpret input")
	}
	remote.err = context.Canceled
	err = s.Execute(
		t.Context(),
		"user",
		value,
		false,
		false,
		&out,
		remote,
		nil,
		plugin.Approval{},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestGrantIsLiteralAndAdditive(t *testing.T) {
	o := definition(t, "grant", `database = "app_data"
user = "reader"
privileges = [" select ", "INSERT", "select"]
`).(operation)
	remote := &target{}
	var out bytes.Buffer
	err := applyGrant(t.Context(), plugin.Run[settings]{Target: remote, Out: &out}, o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(remote.input, "GRANT INSERT, SELECT ON `app\\_data`.* TO 'reader'@'localhost';") {
		t.Fatal(remote.input)
	}
	for _, forbidden := range []string{"REVOKE", "CREATE USER", "CREATE DATABASE", "WITH GRANT OPTION"} {
		if strings.Contains(remote.input, forbidden) {
			t.Fatalf("unexpected %s", forbidden)
		}
	}
}

func TestInvalidDefinitions(t *testing.T) {
	for _, tc := range []struct{ action, source string }{
		{action: "database", source: `database = "mysql"`},
		{action: "database", source: `database = "app%; DROP DATABASE mysql"`},
		{action: "database", source: "database = \"app\"\ncharset = \"utf8mb4; DROP USER root\""},
		{action: "user", source: "user = \"root\"\npassword = \"secret\""},
		{action: "user", source: "user = \"app\"\npassword = \"\""},
		{action: "user", source: "user = \"app\"\npassword = \"line\\nbreak\""},
		{action: "user", source: "user = \"app\"\npassword = 42"},
		{action: "grant", source: "database = \"app\"\nuser = \"app\"\nprivileges = [\"SUPER\"]"},
		{action: "grant", source: "database = \"app\"\nuser = \"app\"\nprivileges = []"},
		{action: "grant", source: "database = \"app\"\nuser = \"app\"\nprivileges = [\"ALL\", \"SELECT\"]"},
		{action: "grant", source: "database = \"app\"\nuser = \"app\"\nprivileges = [\"SELECT\"]\n" +
			"host = \"x'; DROP USER root; --\""},
	} {
		t.Run(tc.action+tc.source, func(t *testing.T) {
			a, _ := Plugin().Action(tc.action)
			d, err := plugintest.Decode(
				tc.source,
				"fixture",
				a.Attributes,
				nil,
				nil,
			)
			if err == nil {
				_, err = a.Decode(d)
			}
			if err == nil {
				t.Fatal("invalid definition accepted")
			}
		})
	}
}
