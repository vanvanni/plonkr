package runner

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vanvanni/plonkr/secret"
)

func watchdogShell(t *testing.T, shell, command string) (*exec.Cmd, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("process-group watchdog tests require Linux")
	}
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	script := strings.Replace(variableSession(command), "/tmp/.plonkr-step.XXXXXXXXXX", filepath.ToSlash(dir)+"/session.XXXXXXXXXX", 1)
	return exec.Command(path, "-ec", script), dir
}

func assertSessionRemoved(t *testing.T, dir string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("session FIFO/directory retained: %v, %v", files, err)
	}
}

func TestWatchdogInputAndExitStatus(t *testing.T) {
	for _, shell := range []string{"dash", "bash"} {
		t.Run(shell, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0, 1, 255, '\n', 'a'}, 20000)
			value := secret.New("private-value\n\n")
			defer value.Clear()
			header, err := variableHeader([]Variable{{Name: "PLONK_X", Value: value}})
			if err != nil {
				t.Fatal(err)
			}
			input, finish, err := sessionInput(header, bytes.NewReader(payload))
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			cmd, dir := watchdogShell(t, shell, `[ "$(umask)" = 0022 ] || exit 9; printf '%s' "$PLONK_X"; cat; exit 7`)
			cmd.Args[len(cmd.Args)-1] = "umask 022\n" + cmd.Args[len(cmd.Args)-1]
			cmd.Stdin = input
			var out, stderr bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &stderr
			err = cmd.Run()
			finish()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 7 {
				t.Fatalf("exit: %v, stderr: %s", err, &stderr)
			}
			want := append([]byte(value.Reveal()), payload...)
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatal("environment/input bytes changed")
			}
			assertSessionRemoved(t, dir)
		})
	}
}

func TestWatchdogCommandMayCloseInput(t *testing.T) {
	for _, shell := range []string{"dash", "bash"} {
		t.Run(shell, func(t *testing.T) {
			cmd, dir := watchdogShell(t, shell, `exec </dev/null; sleep 0.1; exit 7`)
			header, _ := variableHeader([]Variable{{Name: "PLONK_X", Value: secret.New("private-value")}})
			input, finish, err := sessionInput(header, bytes.NewReader(bytes.Repeat([]byte("data"), 100000)))
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			cmd.Stdin = input
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			err = cmd.Run()
			finish()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 7 {
				t.Fatalf("closing input changed exit status: %v, %s", err, &stderr)
			}
			assertSessionRemoved(t, dir)
		})
	}
}

func TestWatchdogPreservesCommandSIGPIPE(t *testing.T) {
	for _, shell := range []string{"dash", "bash"} {
		t.Run(shell, func(t *testing.T) {
			cmd, dir := watchdogShell(t, shell, `kill -PIPE $$; exit 7`)
			header, _ := variableHeader([]Variable{{Name: "PLONK_X", Value: secret.New("private-value")}})
			input, finish, err := sessionInput(header, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			cmd.Stdin = input
			err = cmd.Run()
			finish()
			if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 141 {
				t.Fatalf("changed command SIGPIPE behavior: %v", err)
			}
			assertSessionRemoved(t, dir)
		})
	}
}

func TestWatchdogDisconnectKillsProcessGroup(t *testing.T) {
	for _, shell := range []string{"dash", "bash"} {
		for _, complete := range []bool{false, true} {
			t.Run(shell+strconv.FormatBool(complete), func(t *testing.T) {
				// An ordinary descendant ignoring TERM must still die when the channel ends.
				cmd, dir := watchdogShell(t, shell, `sh -c 'trap "" TERM; echo $$; exec sleep 60'`)
				read, write, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer read.Close()
				defer write.Close()
				cmd.Stdin = read
				stdout, err := cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				var stderr bytes.Buffer
				errorPipe, err := cmd.StderrPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				header, _ := variableHeader([]Variable{{Name: "PLONK_X", Value: secret.New("watchdog-positive-control")}})
				if _, err := write.Write(header); err != nil {
					t.Fatal(err)
				}
				if complete {
					io.WriteString(write, ".\n")
				}
				line, err := bufio.NewReader(stdout).ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(strings.TrimSpace(line))
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if p, err := os.FindProcess(pid); err == nil {
						p.Kill()
					}
				}()
				environ := filepath.Join("/proc", strconv.Itoa(pid), "environ")
				deadline := time.Now().Add(time.Second)
				positive := false
				for time.Now().Before(deadline) {
					data, _ := os.ReadFile(environ)
					if bytes.Contains(data, []byte("PLONK_X=watchdog-positive-control")) {
						positive = true
						break
					}
					time.Sleep(time.Millisecond)
				}
				if !positive {
					t.Fatal("positive control lacks sensitive environment")
				}
				stdout.Close()
				errorPipe.Close()
				write.Close()
				done := make(chan error, 1)
				go func() { done <- cmd.Wait() }()
				select {
				case err := <-done:
					if err == nil {
						t.Fatal("disconnect succeeded")
					}
				case <-time.After(5 * time.Second):
					cmd.Process.Kill()
					t.Fatal("watchdog failed to stop child", stderr.String())
				}
				data, _ := os.ReadFile(environ)
				if bytes.Contains(data, []byte("PLONK_X=")) {
					t.Fatal("sensitive descendant survived disconnect")
				}
				assertSessionRemoved(t, dir)
			})
		}
	}
}

func TestSessionInputReadErrorAndFraming(t *testing.T) {
	var wire bytes.Buffer
	header := []byte("PLONK_X=eA==\n\n")
	if err := writeSessionInput(&wire, bytes.Clone(header), strings.NewReader("a\x00b")); err != nil {
		t.Fatal(err)
	}
	if wire.String() != string(header)+"YQBi\n.\n" {
		t.Fatal("invalid framing")
	}
	if err := writeSessionInput(io.Discard, bytes.Clone(header), failingSessionReader{}); err == nil {
		t.Fatal("lost input read failure")
	}
}

func TestWatchdogRejectsCorruptOrTruncatedInput(t *testing.T) {
	for _, frame := range []string{"%%%\n", "Y===\n", "YQ==\n", "."} {
		t.Run(strconv.Quote(frame), func(t *testing.T) {
			cmd, dir := watchdogShell(t, "dash", `cat >/dev/null; sleep 60`)
			header, _ := variableHeader([]Variable{{Name: "PLONK_X", Value: secret.New("private-value")}})
			cmd.Stdin = io.MultiReader(bytes.NewReader(header), strings.NewReader(frame))
			out, err := cmd.CombinedOutput()
			if err == nil || (!strings.Contains(string(out), "Invalid Plonkr") && !strings.Contains(string(out), "Incomplete Plonkr")) {
				t.Fatalf("input accepted or unexplained failure: %v, %s", err, out)
			}
			if bytes.Contains(out, []byte("private-value")) {
				t.Fatal("failure disclosed a variable")
			}
			assertSessionRemoved(t, dir)
		})
	}
}

type failingSessionReader struct{}

func (failingSessionReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func FuzzSessionInput(f *testing.F) {
	f.Add([]byte{0, 255, '\n', '.'})
	f.Add(bytes.Repeat([]byte("payload"), 10000))
	f.Fuzz(func(t *testing.T, payload []byte) {
		if len(payload) > 1<<20 {
			t.Skip()
		}
		var wire bytes.Buffer
		if err := writeSessionInput(&wire, []byte("\n"), bytes.NewReader(payload)); err != nil {
			t.Fatal(err)
		}
		reader := bufio.NewReader(&wire)
		reader.ReadString('\n')
		var decoded bytes.Buffer
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == ".\n" {
				break
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(line, "\n"))
			if err != nil {
				t.Fatal(err)
			}
			decoded.Write(data)
		}
		if !bytes.Equal(decoded.Bytes(), payload) || reader.Buffered() != 0 {
			t.Fatal("input frame corruption")
		}
	})
}
