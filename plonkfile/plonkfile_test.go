package plonkfile

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

func TestParseGrammar(t *testing.T) {
	tests := []struct{ name, input, want string }{
		{"string", `value = "literal"`, "literal"},
		{"bool", `value = true`, "true"},
		{"false", `value = false`, "false"},
		{"int", `value = 9223372036854775807`, "9223372036854775807"},
		{"min", `value = -9223372036854775808`, "-9223372036854775808"},
		{"zero", `value = -0`, "0"},
		{"exponent_integer", `value = 1e2`, "100"},
		{"empty", `value = ""`, ""},
		{"escaped_interpolation", `value = "$${literal}"`, "${literal}"},
		{"encoding", "\xef\xbb\xbf# comment\r\nvalue = \"日本語\"\r\n", "日本語"},
		{"heredoc", "value = <<-END\n  one\n  two\nEND\n", "one\ntwo\n"},
		{"max_value", `value = "` + strings.Repeat("x", maxValueSize) + `"`, strings.Repeat("x", maxValueSize)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values, err := parse([]byte(tt.input), "test.plonkr")
			if err != nil {
				t.Fatal(err)
			}
			if got := textValue(values["value"]); got != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
}

func TestRejectGrammarWithoutValueLeak(t *testing.T) {
	const sentinel = "SENTINEL-secret-7f3a"
	inputs := []string{
		`value = "${"` + sentinel + `"}"`,
		`value = "%{ if true }` + sentinel + `%{ endif }"`,
		`value = other`, `value = env.NAME`, `value = 1+2`, `value = (1)`,
		`value = !true`, `value = --1`, `value = true ? 1 : 2`, `value = [1]`,
		`value = { a = 1 }`, `value = null`, `value = 1.5`,
		`value = 9223372036854775808`, `value = -9223372036854775809`,
		`value = file("${"` + sentinel + `"}")`, `value = file("x", "y")`,
		`value = file(file("x"))`, `value = file(42)`, `value = file(["x"]...)`,
		`value = vault("` + sentinel + `")`, `value = exec("` + sentinel + `")`,
		`value = cmd("` + sentinel + `")`, `value = age("` + sentinel + `")`,
		`value = onepassword("` + sentinel + `")`, `value = aws_secret("x")`,
		`value = azure_secret("x")`, `value = gcp_secret("x")`, `value = sops("x")`,
		`Value = "` + sentinel + `"`, `_value = 1`, `bad-name = 1`, strings.Repeat("v", 65) + ` = 1`,
		`section "label" { value = "` + sentinel + `" }`, "value = 1\nvalue = 2\n",
		`value = "` + sentinel, `value = "\u0000"`, "value = \"\xff\"",
		`value = "` + strings.Repeat("x", maxValueSize+1) + `"`,
		strings.Repeat("#", maxFileSize+1),
	}
	for i, input := range inputs {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			_, err := parse([]byte(input), "test.plonkr")
			if err == nil {
				t.Fatal("invalid grammar accepted")
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("secret leaked: %v", err)
			}
		})
	}
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryPrecedenceAndCleanup(t *testing.T) {
	base := t.TempDir()
	t.Setenv("PLONK_FILE", "")
	t.Setenv("PLONK_FILE_DISCOVERY", "")
	writeFixture(t, filepath.Join(base, ".plonkr"), "password = \"default-secret\"\nunused = true\n")
	env := filepath.Join(base, "env.hcl")
	writeFixture(t, env, `password = "env-secret"`)
	last := filepath.Join(base, "last.hcl")
	writeFixture(t, last, "password = \"last-secret\"\nnumber = 42\n")
	t.Setenv("PLONK_FILE", env)
	set, err := Load(t.Context(), Options{Base: base, Files: []string{last}}, []string{"password"})
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	v, source, ok := set.Lookup("password")
	if !ok || v.Reveal() != "last-secret" || source.Path != last {
		t.Fatal("precedence failed")
	}
	if got, _ := set.Typed("number"); got.Type() != cty.Number {
		t.Fatal("number type lost")
	}
	if got, _ := set.Typed("unused"); got.Type() != cty.Bool {
		t.Fatal("boolean type lost")
	}
	if !reflect.DeepEqual(set.Names(), []string{"number", "password", "unused"}) {
		t.Fatal(set.Names())
	}
	reports := strings.Join(set.Reports, "\n")
	if !strings.Contains(reports, "overrides password from") || strings.Contains(reports, "last-secret") {
		t.Fatal(reports)
	}
	if strings.Contains(fmt.Sprintf("%#v", set), "last-secret") {
		t.Fatal("format exposed values")
	}
	set.Close()
	if len(set.Names()) != 0 || v.Reveal() == "last-secret" {
		t.Fatal("owned buffers not cleared")
	}
}

func TestDiscoveryAbsentExplicitAndOff(t *testing.T) {
	base := t.TempDir()
	t.Setenv("PLONK_FILE", "")
	t.Setenv("PLONK_FILE_DISCOVERY", "")
	set, err := Load(t.Context(), Options{Base: base}, []string{"password"})
	if err != nil || len(set.Reports) != 0 {
		t.Fatalf("absent default: %v", err)
	}
	set.Close()
	_, err = Load(t.Context(), Options{Base: base, Files: []string{filepath.Join(base, "missing")}}, []string{"password"})
	if err == nil {
		t.Fatal("missing explicit file accepted")
	}
	writeFixture(t, filepath.Join(base, ".plonkr"), "invalid-file")
	set, err = Load(t.Context(), Options{Base: base, Files: []string{"missing"}}, nil)
	if err != nil {
		t.Fatal("unused files opened", err)
	}
	set.Close()
	t.Setenv("PLONK_FILE_DISCOVERY", "off")
	set, err = Load(t.Context(), Options{Base: base}, []string{"password"})
	if err != nil || len(set.Names()) != 0 {
		t.Fatalf("discovery off: %v", err)
	}
	set.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Load(ctx, Options{Base: base}, []string{"password"}); err == nil {
		t.Fatal("cancel ignored")
	}
}

func TestCredentialFilesAndConfinement(t *testing.T) {
	base := t.TempDir()
	writeFixture(t, filepath.Join(base, "credential"), "multi\nline\n\n")
	got, err := parse([]byte(`value = file("credential")`), filepath.Join(base, ".plonkr"))
	if err != nil || got["value"].AsString() != "multi\nline\n" {
		t.Fatalf("file: %v", err)
	}
	out := filepath.Join(t.TempDir(), "outside")
	writeFixture(t, out, "external-secret")
	path := strings.ReplaceAll(out, "\\", "/")
	got, err = parse([]byte(`value = file("`+path+`")`), filepath.Join(base, ".plonkr"))
	if err != nil || got["value"].AsString() != "external-secret" {
		t.Fatalf("absolute file: %v", err)
	}
	for _, name := range []string{"../outside", "missing", ".", ".stignore", ".stfolder/x"} {
		if _, err := parse([]byte(`value = file("`+name+`")`), filepath.Join(base, ".plonkr")); err == nil {
			t.Fatalf("unsafe file accepted: %s", name)
		}
	}
	for _, content := range []string{"\x00", "\xff", strings.Repeat("x", maxValueSize+1)} {
		writeFixture(t, filepath.Join(base, "credential"), content)
		if _, err := parse([]byte(`value = file("credential")`), filepath.Join(base, ".plonkr")); err == nil {
			t.Fatal("unsafe credential accepted")
		}
	}
}

func TestValueCountLimit(t *testing.T) {
	var content strings.Builder
	for i := range maxValues {
		fmt.Fprintf(&content, "value%d = %d\n", i, i)
	}
	if _, err := parse([]byte(content.String()), "test"); err != nil {
		t.Fatal(err)
	}
	content.WriteString("extra = true\n")
	if _, err := parse([]byte(content.String()), "test"); err == nil {
		t.Fatal("excess names accepted")
	}
}

func TestRandomScalarRoundTrips(t *testing.T) {
	rng := rand.New(rand.NewPCG(171, 599))
	for range 2000 {
		n := int64(rng.Uint64())
		values, err := parse(fmt.Appendf(nil, "value = %d", n), "test")
		if err != nil {
			t.Fatal(err)
		}
		if textValue(values["value"]) != fmt.Sprint(n) {
			t.Fatal("integer changed")
		}
	}
}

func runGit(t *testing.T, base string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = base
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, output)
	}
}

func TestGitTrackedUntrackedIgnored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := t.TempDir()
	path := filepath.Join(base, ".plonkr")
	runGit(t, base, "init", "-q")
	writeFixture(t, path, `value = "secret"`)
	reports, err := gitCheck(t.Context(), path)
	if err != nil || len(reports) == 0 {
		t.Fatalf("untracked: %v %v", reports, err)
	}
	writeFixture(t, filepath.Join(base, ".gitignore"), ".plonkr\n")
	reports, err = gitCheck(t.Context(), path)
	if err != nil || len(reports) != 0 {
		t.Fatalf("ignored: %v %v", reports, err)
	}
	runGit(t, base, "add", "-f", "--", ".plonkr")
	if _, err := gitCheck(t.Context(), path); err == nil {
		t.Fatal("tracked secret accepted")
	}
}

func TestGitUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	reports, err := gitCheck(t.Context(), filepath.Join(t.TempDir(), ".plonkr"))
	if err != nil || len(reports) != 1 || !strings.Contains(reports[0], "unavailable") {
		t.Fatalf("%v %v", reports, err)
	}
}

func TestCredentialTrailingNewline(t *testing.T) {
	base := t.TempDir()
	for _, input := range []string{"", "plain", "one\n", "one\r\n", "one\n\n", "one\r"} {
		writeFixture(t, filepath.Join(base, "credential"), input)
		values, err := parse([]byte(`value = file("credential")`), filepath.Join(base, ".plonkr"))
		if err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSuffix(input, "\n")
		if strings.HasSuffix(input, "\r\n") {
			want = strings.TrimSuffix(input, "\r\n")
		}
		if values["value"].AsString() != want {
			t.Fatalf("trailing newline changed for %q", input)
		}
	}
}

func BenchmarkLargeFile(b *testing.B) {
	var content strings.Builder
	for i := range maxValues {
		fmt.Fprintf(&content, "value%d = %q\n", i, strings.Repeat("a", 990))
	}
	data := []byte(content.String())
	b.ReportAllocs()
	for b.Loop() {
		if _, err := parse(data, "bench.plonkr"); err != nil {
			b.Fatal(err)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{`value = "secret"`, `value = -9223372036854775808`, `value = true`, `x = "${1}"`, "\xff"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		// No file() input is opened in this grammar fuzz target.
		if strings.Contains(string(input), "file") {
			return
		}
		values, err := parse(input, "fuzz.plonkr")
		if err == nil {
			for _, value := range values {
				if len(textValue(value)) > maxValueSize {
					t.Fatal("size limit bypassed")
				}
			}
		}
	})
}
