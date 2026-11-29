package runner

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vanvanni/plonkr/secret"
)

func TestSSHVariablesOnlyOnInput(t *testing.T) {
	dir := installFakeSSH(t, "capture")
	capture := filepath.Join(dir, "capture.json")
	t.Setenv("PLONK_TEST_CAPTURE_FILE", capture)
	value := "SENTINEL-7f3a-credential\n\n"
	s := SSH{Host: "alias", Variables: []Variable{{Name: "PLONK_PASSWORD", Value: secret.New(value)}}}
	if err := s.ExecuteInput(t.Context(), `printf %s "$PLONK_PASSWORD"`, strings.NewReader("own-input"), io.Discard, io.Discard); err != nil {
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
	encoded := base64.StdEncoding.EncodeToString([]byte(value))
	for _, arg := range got.Args {
		if strings.Contains(arg, value) || strings.Contains(arg, encoded) {
			t.Fatal("value leaked into command line")
		}
	}
	if got.Stdin != "PLONK_PASSWORD="+encoded+"\n\n"+base64.StdEncoding.EncodeToString([]byte("own-input"))+"\n.\n" {
		t.Fatal("header or own input corrupted")
	}
}

func TestVariableRejections(t *testing.T) {
	for _, name := range []string{"", "PLONK_", "PLONK_x", "PLONK_1X", "PLONK_X;rm", "PLONK_X\nOTHER", "OTHER_X"} {
		if _, err := variableHeader([]Variable{{Name: name, Value: secret.New("secret")}}); err == nil {
			t.Errorf("accepted invalid name %q", name)
		}
	}
	for _, value := range []string{"NUL\x00value", "bad\xffutf8", strings.Repeat("a", (64<<10)+1)} {
		if _, err := variableHeader([]Variable{{Name: "PLONK_X", Value: secret.New(value)}}); err == nil {
			t.Fatal("accepted invalid value")
		}
	}
	variables := []Variable{
		{Name: "PLONK_A", Value: secret.New(strings.Repeat("a", 64<<10))},
		{Name: "PLONK_B", Value: secret.New(strings.Repeat("b", 64<<10))},
	}
	if _, err := variableHeader(variables); err != nil {
		t.Fatal("128 KiB boundary rejected:", err)
	}
	variables = append(variables, Variable{Name: "PLONK_C", Value: secret.New("x")})
	if _, err := variableHeader(variables); err == nil {
		t.Fatal("accepted >128 KiB")
	}
	variables = variables[:1]
	variables = append(variables, variables[0])
	if _, err := variableHeader(variables); err == nil {
		t.Fatal("accepted duplicate name")
	}
	s := SSH{Host: "alias", TTY: true, Variables: variables[:1]}
	if err := s.Execute(t.Context(), "true", io.Discard, io.Discard); err == nil {
		t.Fatal("accepted tty")
	}
	if err := s.ExecuteInput(t.Context(), "true", nil, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted tty with own input")
	}
}

func variableShell(t *testing.T, shell, script string) *exec.Cmd {
	t.Helper()
	if runtime.GOOS == "windows" {
		if err := exec.Command("wsl", "--exec", shell, "-c", "true").Run(); err != nil {
			t.Skip("WSL shell unavailable:", err)
		}
		return exec.Command("wsl", "--exec", shell, "-ec", script)
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skip("shell unavailable:", err)
	}
	return exec.Command(path, "-ec", script)
}

func TestVariableLoaderRealShells(t *testing.T) {
	rng := rand.New(rand.NewPCG(91821, 6219))
	values := []string{"", "\n", "\n\n", "value\n\n", "quotes'\"`$()\\;= \t\r\nend", "秘密🌎", strings.Repeat("z", 64<<10)}
	alphabet := []rune("abc XYZ123'\"`$()\\;=\t\r\n秘密🌎")
	for range 20 {
		var b strings.Builder
		for range rng.IntN(4096) {
			b.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		values = append(values, b.String())
	}
	for _, shell := range []string{"dash", "bash"} {
		t.Run(shell, func(t *testing.T) {
			// One process covers the entire corpus. Each subshell consumes its
			// own header and exactly three input bytes; the next sees a new header.
			var script strings.Builder
			script.WriteString("plonk_load() {\n" + variableLoader + "}\n")
			var input, want bytes.Buffer
			for _, value := range values {
				header, err := variableHeader([]Variable{{Name: "PLONK_X", Value: secret.New(value)}})
				if err != nil {
					t.Fatal(err)
				}
				input.Write(header)
				input.WriteString("abc")
				want.WriteString(value)
				want.WriteString("abc")
				script.WriteString("(plonk_load; " + `printf %s "$PLONK_X"; dd bs=1 count=3 2>/dev/null` + ")\n")
			}
			script.WriteString(`[ -z "${PLONK_X+x}" ]`)
			cmd := variableShell(t, shell, script.String())
			cmd.Stdin = &input
			out, err := cmd.CombinedOutput()
			if err != nil || !bytes.Equal(out, want.Bytes()) {
				t.Fatalf("loader failed or corrupted output: err=%v, got %d bytes, want %d", err, len(out), want.Len())
			}
		})
	}
}

func TestVariableLoaderRejectsHostileHeader(t *testing.T) {
	for _, header := range []string{"PLONK_X;touch=YQ==\n\n", "PLONK_lower=YQ==\n\n", "OTHER_X=YQ==\n\n", "PLONK_X=%%%\n\n", "PLONK_X=YQ==\n", "nonsense\n\n"} {
		cmd := variableShell(t, "dash", variableLoader+"printf accepted")
		cmd.Stdin = strings.NewReader(header)
		out, err := cmd.CombinedOutput()
		if err == nil || strings.Contains(string(out), "accepted") {
			t.Fatalf("accepted hostile header %q", header)
		}
	}
}

func FuzzVariableHeader(f *testing.F) {
	f.Add("PLONK_X", "hello\n\n")
	f.Add("PLONK_X;rm", "$(id)")
	f.Fuzz(func(t *testing.T, name, value string) {
		header, err := variableHeader([]Variable{{Name: name, Value: secret.New(value)}})
		if err != nil {
			return
		}
		line := strings.TrimSuffix(string(header), "\n\n")
		gotName, encoded, ok := strings.Cut(line, "=")
		decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if !ok || decodeErr != nil || gotName != name || string(decoded) != value {
			t.Fatal("accepted input failed roundtrip")
		}
	})
}
