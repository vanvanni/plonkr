package ui

import (
	"context"
	"io"
)

type promptKey struct{}
type promptRequest struct {
	ctx   context.Context
	run   func() error
	reply chan error
}
type promptResult struct {
	reply chan error
	err   error
}

// Suspend lends the UI's terminal to a blocking approval callback, then resumes
// rendering. Without a running UI it calls prompt directly. The callback owns
// its input/output and must honor cancellation of ctx.
func Suspend(ctx context.Context, prompt func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	request, ok := ctx.Value(promptKey{}).(func(promptRequest) error)
	if !ok {
		return prompt()
	}
	return request(promptRequest{ctx: ctx, run: prompt, reply: make(chan error, 1)})
}

// Bubble Tea releases terminal input and rendering before Run, and restores
// them before delivering promptResult. Approval callbacks retain their streams.
type promptCommand struct {
	promptRequest
	view string
	out  io.Writer
}

func (c *promptCommand) Run() error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if _, err := io.WriteString(c.out, c.view); err != nil {
		return err
	}
	return c.run()
}
func (*promptCommand) SetStdin(io.Reader)        {}
func (c *promptCommand) SetStdout(out io.Writer) { c.out = out }
func (*promptCommand) SetStderr(io.Writer)       {}
