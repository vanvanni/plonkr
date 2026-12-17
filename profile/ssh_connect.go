package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/vanvanni/plonkr/plugin"
)

// SSHConnect selects the single SSH target for the remainder of a run.
// Source identifies a plugin definition; Host is a literal destination instead.
type SSHConnect struct {
	Host, Source, User string
	IdentityFile       string
	Variables          []string
}

var sshConnectSchema = hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "host"}, {Name: "source"}, {Name: "user"}, {Name: "timeout"}, {Name: "identity_file"},
	},
}

var sshHostPattern = regexp.MustCompile(`^[a-zA-Z0-9_\[][a-zA-Z0-9_.@:%+\[\]-]*$`)
var sshUserPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

// ValidateSSHHost rejects empty destinations, options and shell metacharacters.
func ValidateSSHHost(host string) error {
	if !sshHostPattern.MatchString(host) {
		return fmt.Errorf("invalid SSH destination %q: use an SSH alias, hostname or user@host", host)
	}
	return nil
}

// SSHDestination validates a discovered address before passing it to OpenSSH.
func SSHDestination(host, user string) (string, error) {
	if err := ValidateSSHHost(host); err != nil {
		return "", err
	}
	if user == "" {
		return host, nil
	}
	if !sshUserPattern.MatchString(user) || strings.Contains(host, "@") {
		return "", fmt.Errorf("SSH user must be a valid login name and host must not already contain a user")
	}
	return user + "@" + host, nil
}

func decodeSSHConnect(block *hcl.Block, base string) (Step, error) {
	attrs, err := blockAttributes(block.Body, "host", "source", "user", "timeout", "identity_file")
	if err != nil {
		return Step{}, err
	}
	f, err := evaluateLiterals(attrs, "host", "source", "user", "timeout", "identity_file")
	if err != nil {
		return Step{}, err
	}
	c := SSHConnect{
		Host: f.optionalString("host", ""), Source: f.optionalString("source", ""),
		User:         f.optionalString("user", ""),
		IdentityFile: f.optionalString("identity_file", ""),
	}
	timeout := f.optionalString("timeout", "3m")
	if f.err != nil {
		return Step{}, f.err
	}
	if a := attrs["identity_file"]; a != nil {
		c.Variables = plonkNames(a.Expr)
		path := c.IdentityFile
		if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "\x00\r\n") {
			return Step{}, fmt.Errorf("identity_file must be a non-empty controller file path without NUL or newlines")
		}
		if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
			home, err := os.UserHomeDir()
			if err != nil {
				return Step{}, fmt.Errorf("identity_file: %w", err)
			}
			path = filepath.Join(home, path[2:])
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}
		c.IdentityFile, err = filepath.Abs(path)
		if err != nil {
			return Step{}, fmt.Errorf("identity_file: %w", err)
		}
	}
	_, hasHost := attrs["host"]
	_, hasSource := attrs["source"]
	if hasHost == hasSource || (hasHost && c.Host == "") || (hasSource && c.Source == "") {
		return Step{}, fmt.Errorf("ssh_connect requires exactly one non-empty host or source")
	}
	if _, hasUser := attrs["user"]; hasUser && !sshUserPattern.MatchString(c.User) {
		return Step{}, fmt.Errorf("invalid SSH user")
	}
	target := c.Host
	if hasSource {
		provider, name, ok := strings.Cut(c.Source, ".")
		if !ok || !plugin.Label.MatchString(name) || !pluginNamePattern.MatchString(provider) {
			return Step{}, fmt.Errorf("source must name a plugin definition, such as proxmox.web")
		}
		target = c.Source
	} else if _, err := SSHDestination(c.Host, c.User); err != nil {
		return Step{}, err
	}
	duration, err := waitDuration(timeout)
	if err != nil {
		return Step{}, err
	}
	return Step{
		Op: OpSSHConnect, Phase: PhaseSetup, Text: "ssh_connect " + target,
		Connection: &c, Duration: duration, Interval: min(5*time.Second, duration),
	}, nil
}

var pluginNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// arrangeConnection moves baselines and included tasks behind the connection.
// Without a connection block the existing HOST-based ordering stays unchanged.
func (p *Plan) arrangeConnection() error {
	connection := -1
	var connectionTask string
	baselines := []Task{}
	includes := []Task{}
	ordered := []Task{}
	for _, task := range p.Tasks {
		if task.Baseline {
			baselines = append(baselines, task)
			continue
		}
		for _, step := range task.Steps {
			if step.Op == OpSSHConnect {
				if connection >= 0 {
					return fmt.Errorf("only one ssh_connect is allowed per run; found one in task %q and another in task %q", connectionTask, task.Name)
				}
				if task.Source != "" {
					return fmt.Errorf("ssh_connect must be in the selected profile; move it from task %q in %q", task.Name, task.Source)
				}
				connection = len(ordered)
				connectionTask = task.Name
			}
		}
		if task.Source != "" {
			includes = append(includes, task)
			continue
		}
		ordered = append(ordered, task)
	}
	if connection < 0 {
		return nil
	}
	for _, task := range ordered[:connection] {
		if taskNeedsSSH(task) {
			return fmt.Errorf("task %q needs SSH before ssh_connect; give task %q an earlier order", task.Name, connectionTask)
		}
	}
	tasks := append([]Task{}, ordered[:connection+1]...)
	tasks = append(tasks, baselines...)
	tasks = append(tasks, includes...)
	p.Tasks = append(tasks, ordered[connection+1:]...)
	return nil
}

func taskNeedsSSH(t Task) bool {
	if !t.Lock.IsZero() {
		return true
	}
	for _, s := range t.Steps {
		if s.RequiresTarget || (s.Op != OpPlugin && s.Op != OpLog && s.Op != OpWait && s.Op != OpSSHConnect) {
			return true
		}
	}
	return false
}

func (p *Plan) HasSSHConnect() bool {
	for _, t := range p.Tasks {
		for _, s := range t.Steps {
			if s.Op == OpSSHConnect {
				return true
			}
		}
	}
	return false
}

// ValidateConnection rejects bypassed connection tasks before external operations.
func (p *Plan) ValidateConnection(flags, bypass map[string]bool) error {
	if !p.HasSSHConnect() {
		return nil
	}
	var bypassedConnection, dependent *Task
	for _, task := range p.Tasks {
		ignored := task.Bypass || bypass[task.Name]
		for _, step := range task.Steps {
			if step.Op == OpSSHConnect && ignored {
				bypassedConnection = &task
			}
			if dependent == nil && !ignored && len(step.MissingFlags(flags)) == 0 && taskNeedsSSH(Task{Steps: []Step{step}, Lock: task.Lock}) {
				dependent = &task
			}
		}
	}
	if bypassedConnection != nil && dependent != nil {
		return fmt.Errorf("ssh_connect in task %q cannot be bypassed while task %q needs SSH", bypassedConnection.Name, dependent.Name)
	}
	return nil
}
