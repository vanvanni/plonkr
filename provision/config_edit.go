package provision

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"

	"github.com/vanvanni/plonkr/profile"
)

//go:embed config_edit.py
var configEditor string

func (e *Executor) editConfig(ctx context.Context, edit *profile.ConfigEdit, stdout, stderr io.Writer) error {
	if edit == nil {
		return errors.New("missing config_edit options")
	}
	input, err := json.Marshal(edit)
	if err != nil {
		return err
	}
	defer clear(input)
	if len(input) > 1<<20 {
		return errors.New("config_edit payload exceeds 1 MiB")
	}
	command := asRoot("exec python3 -I -c " + quote(configEditor))
	return e.transport().ExecuteInput(ctx, command, bytes.NewReader(input), stdout, stderr)
}
