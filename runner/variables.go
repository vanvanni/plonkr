package runner

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var variableName = regexp.MustCompile(`^PLONK_[A-Z][A-Z0-9_]{0,63}$`)

func commandHeader(command string, variables []byte) ([]byte, error) {
	if len(command) > 1<<20 || !utf8.ValidString(command) || strings.ContainsRune(command, 0) {
		return nil, fmt.Errorf("interpolated command must be UTF-8 without NUL, at most 1 MiB")
	}
	header := make([]byte, base64.StdEncoding.EncodedLen(len(command))+1+len(variables))
	base64.StdEncoding.Encode(header, []byte(command))
	end := len(header) - len(variables) - 1
	header[end] = '\n'
	copy(header[end+1:], variables)
	return header, nil
}

// Only this constant reaches SSH argv. The child removes the script from its
// environment before eval, preserving the command's original stdin and status.
const protectedCommand = `plonkr_command=$plonkr_script; unset plonkr_script; eval "$plonkr_command"`

const commandLoader = `command -v base64 >/dev/null 2>&1 || { echo 'Plonkr interpolation requires base64 on the target' >&2; exit 1; }
IFS= read -r plonkr_script || { echo 'Incomplete Plonkr command' >&2; exit 1; }
plonkr_script=$(printf %s "$plonkr_script" | base64 -d && printf x) || { echo 'Invalid Plonkr command encoding' >&2; exit 1; }
plonkr_script=${plonkr_script%x}
export plonkr_script
`

func variableHeader(variables []Variable) ([]byte, error) {
	var header bytes.Buffer
	defer func() { clear(header.Bytes()) }()
	total := 0
	seen := make(map[string]bool, len(variables))
	for _, variable := range variables {
		if !variableName.MatchString(variable.Name) || seen[variable.Name] {
			return nil, fmt.Errorf("invalid or duplicate step environment variable name")
		}
		seen[variable.Name] = true
		value := variable.Value.Reveal()
		if len(value) > 64<<10 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("step environment value must be UTF-8 without NUL, at most 64 KiB")
		}
		total += len(value)
		if total > 128<<10 {
			return nil, fmt.Errorf("step environment values exceed 128 KiB")
		}
		header.WriteString(variable.Name)
		header.WriteByte('=')
		encoder := base64.NewEncoder(base64.StdEncoding, &header)
		_, _ = encoder.Write([]byte(value))
		_ = encoder.Close()
		header.WriteByte('\n')
	}
	header.WriteByte('\n')
	return bytes.Clone(header.Bytes()), nil
}

// This script is constant: values travel through stdin and are never evaluated
// as shell text. The final x preserves trailing newlines in command substitution.
const variableLoader = `command -v base64 >/dev/null 2>&1 || { echo 'Plonkr variables require base64 on the target' >&2; exit 1; }
while :; do
  IFS= read -r plonk_line || { echo 'Incomplete Plonkr variable header' >&2; exit 1; }
  [ -n "$plonk_line" ] || break
  case "$plonk_line" in
    *=*) plonk_name=${plonk_line%%=*} ;;
    *) echo 'Invalid Plonkr variable header' >&2; exit 1 ;;
  esac
  case "$plonk_name" in
    PLONK_[A-Z]*) ;;
    *) echo 'Invalid Plonkr variable name' >&2; exit 1 ;;
  esac
  case "${plonk_name#PLONK_}" in
    *[!A-Z0-9_]*|'') echo 'Invalid Plonkr variable name' >&2; exit 1 ;;
  esac
  plonk_value=$(printf %s "${plonk_line#*=}" | base64 -d && printf x) || { echo 'Invalid Plonkr variable encoding' >&2; exit 1; }
  export "$plonk_name=${plonk_value%x}"
done
unset plonk_line plonk_name plonk_value
`
