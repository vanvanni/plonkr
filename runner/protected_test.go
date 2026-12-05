package runner

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/secret"
)

func TestInterpolatedCommandOnlyOnSSHInput(t *testing.T) {
	dir := installFakeSSH(t, "capture")
	capture := filepath.Join(dir, "capture.json")
	t.Setenv("PLONK_TEST_CAPTURE_FILE", capture)
	command := "printf '%s' 'private-interpolated-value'\n\n"
	s := SSH{Host: "alias", ProtectCommand: true}
	if err := s.ExecuteInput(t.Context(), command, strings.NewReader("own-input"), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	var got fakeSSHCapture
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(command))
	for _, arg := range got.Args {
		if strings.Contains(arg, "private-interpolated-value") || strings.Contains(arg, encoded) {
			t.Fatal("interpolated command leaked into SSH argv")
		}
	}
	want := encoded + "\n\n" + base64.StdEncoding.EncodeToString([]byte("own-input")) + "\n.\n"
	if got.Stdin != want {
		t.Fatal("command or own input bytes changed")
	}
	s.TTY = true
	if err := s.Execute(t.Context(), command, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted interpolated command over a PTY")
	}
}

func TestProtectedCommandPreservesInputEnvironmentAndExit(t *testing.T) {
	for _, shell := range []string{"dash", "bash"} {
		t.Run(shell, func(t *testing.T) {
			cmd, dir := watchdogShell(t, shell, protectedCommand)
			cmd.Args[len(cmd.Args)-1] = "umask 022\n" + commandLoader + cmd.Args[len(cmd.Args)-1]
			command := `[ "$(umask)" = 0022 ] || exit 9
[ -z "${plonkr_script+x}" ] || exit 10
printf '%s' 'private-quote'"'"'value'
printf '%s' "$PLONK_X"
cat
exit 7

`
			value := secret.New("environment-value\n\n")
			defer value.Clear()
			variables, err := variableHeader([]Variable{{Name: "PLONK_X", Value: value}})
			if err != nil {
				t.Fatal(err)
			}
			header, err := commandHeader(command, variables)
			clear(variables)
			if err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte{0, 1, 255, '\n', 'a'}, 20000)
			input, finish, err := sessionInput(header, bytes.NewReader(payload))
			clear(header)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			cmd.Stdin = input
			var out, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &stderr
			err = cmd.Run()
			finish()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 7 {
				t.Fatalf("exit/input semantics changed: %v, %s", err, &stderr)
			}
			want := append([]byte("private-quote'value"+value.Reveal()), payload...)
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatal("protected command lost input or environment bytes")
			}
			assertSessionRemoved(t, dir)
		})
	}
}

func TestProtectedCommandRejectsInvalidText(t *testing.T) {
	for _, command := range []string{"invalid\x00command", "invalid\xffcommand", strings.Repeat("x", (1<<20)+1)} {
		if _, err := commandHeader(command, nil); err == nil {
			t.Fatal("accepted invalid command")
		}
	}
}
