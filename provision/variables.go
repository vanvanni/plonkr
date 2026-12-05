package provision

import (
	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/runner"
	"strings"
)

func (e *Executor) transport() runner.SSH {
	ssh := e.SSH
	ssh.ProtectCommand = ssh.ProtectCommand || (e.Plan != nil && e.Plan.ProtectCommands)
	return ssh
}

func (e *Executor) variableSSH(command string) runner.SSH {
	ssh := e.transport()
	ssh.Variables = nil
	for _, name := range profile.EnvironmentNames(command) {
		if v, ok := e.Plan.Variables[name]; ok {
			ssh.Variables = append(ssh.Variables, runner.Variable{Name: "PLONK_" + strings.ToUpper(name), Value: v})
		}
	}
	return ssh
}

type maskedError struct {
	error
	text string
}

func (e maskedError) Error() string { return e.text }
func (e maskedError) Unwrap() error { return e.error }
