package runner

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"

	"github.com/vanvanni/plonkr/posix"
)

// A separate end-of-payload frame gives the command EOF while the SSH channel
// stays open. Its eventual closure is the watchdog's disconnect signal.
func sessionInput(header []byte, input io.Reader) (*os.File, func() error, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	owned := bytes.Clone(header)
	done := make(chan error, 1)
	go func() {
		err := writeSessionInput(write, owned, input)
		done <- err
		if err != nil {
			_ = write.Close()
		}
	}()
	finish := func() error {
		_ = write.Close()
		_ = read.Close()
		select {
		case err := <-done:
			return err
		default:
			return nil
		}
	}
	return read, finish, nil
}

func writeSessionInput(out io.Writer, header []byte, input io.Reader) error {
	_, err := out.Write(header)
	clear(header)
	if err != nil {
		return nil
	} // The remote command may have already exited.
	if input != nil {
		buffer := make([]byte, 32<<10)
		defer clear(buffer)
		emptyReads := 0
		for {
			n, readErr := input.Read(buffer)
			if n > 0 {
				emptyReads = 0
				encoder := base64.NewEncoder(base64.StdEncoding, out)
				_, writeErr := encoder.Write(buffer[:n])
				closeErr := encoder.Close()
				clear(buffer)
				if writeErr != nil || closeErr != nil {
					return nil
				}
				if _, err := io.WriteString(out, "\n"); err != nil {
					return nil
				}
			} else if readErr == nil {
				emptyReads++
				if emptyReads >= 100 {
					return io.ErrNoProgress
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return readErr
			}
		}
	}
	_, _ = io.WriteString(out, ".\n")
	return nil // The caller keeps the channel open until SSH exits.
}

func variableSession(command string) string {
	return variableLoader + sessionWatchdog + "\n(\ntrap - PIPE\nexec setsid sh -ec " + posix.Quote(command) + `
) < "$plonk_dir/input" 3<&- &
plonk_child=$!
plonk_relay_input <&3 3<&- &
plonk_relay=$!
exec 0<&- 3<&-
plonk_status=0
wait "$plonk_child" || plonk_status=$?
exit "$plonk_status"
`
}

// The FIFO has no file data: payload bytes remain in kernel pipe buffers. A
// private directory prevents another user opening it. The child has its own
// process group so channel EOF can kill its ordinary descendants as well.
const sessionWatchdog = `for plonk_tool in setsid mkfifo mktemp; do
  command -v "$plonk_tool" >/dev/null 2>&1 || { echo 'Plonkr variable sessions require setsid, mkfifo and mktemp' >&2; exit 1; }
done
# Cleanup must survive diagnostics written after SSH has closed its outputs.
# The command resets PIPE to its original default before exec.
trap '' PIPE
plonk_umask=$(umask)
umask 077
plonk_dir=$(mktemp -d /tmp/.plonkr-step.XXXXXXXXXX)
plonk_child=
plonk_relay=
plonk_stop() {
  [ -z "$plonk_child" ] || { kill -KILL -"$plonk_child" 2>/dev/null || :; kill -KILL "$plonk_child" 2>/dev/null || :; }
}
plonk_cleanup() {
  plonk_result=$?
  trap - EXIT HUP INT TERM
  plonk_stop
  [ -z "$plonk_relay" ] || { kill -KILL "$plonk_relay" 2>/dev/null || :; wait "$plonk_relay" 2>/dev/null || :; }
  rm -f -- "$plonk_dir/input"
  rmdir -- "$plonk_dir"
  exit "$plonk_result"
}
trap plonk_cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
mkfifo "$plonk_dir/input"
umask "$plonk_umask"
exec 3<&0
plonk_relay_input() {
  exec 4>"$plonk_dir/input"
  plonk_complete=
  plonk_discard=
  while IFS= read -r plonk_frame; do
    if [ "$plonk_frame" = . ]; then plonk_complete=1; break; fi
    case "$plonk_frame" in
      ''|*[!A-Za-z0-9+/=]*) plonk_stop; echo 'Invalid Plonkr input frame' >&2 || :; return ;;
    esac
    if [ -n "$plonk_discard" ]; then
      if ! printf %s "$plonk_frame" | base64 -d >/dev/null 2>&1; then
        plonk_stop; echo 'Invalid Plonkr input encoding' >&2 || :; return
      fi
    elif ! printf %s "$plonk_frame" | base64 -d >&4 2>/dev/null; then
      # A command can intentionally close stdin. Validate the frame separately
      # before treating a failed write as discarded input rather than corruption.
      if ! printf %s "$plonk_frame" | base64 -d >/dev/null 2>&1; then
        plonk_stop; echo 'Invalid Plonkr input encoding' >&2 || :; return
      fi
      exec 4>&-
      plonk_discard=1
    fi
  done
  exec 4>&-
  if [ "$plonk_complete" != 1 ]; then
    plonk_stop; echo 'Incomplete Plonkr step input' >&2 || :; return
  fi
  # The command has EOF. Only the watchdog now reads the SSH channel.
  IFS= read -r plonk_frame || :
  plonk_stop
}
`
