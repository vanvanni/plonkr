package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"github.com/vanvanni/plonkr/plugin"
	"github.com/vanvanni/plonkr/profile"
	"github.com/vanvanni/plonkr/provision"
	"github.com/vanvanni/plonkr/runlog"
	"github.com/vanvanni/plonkr/runner"
	"github.com/vanvanni/plonkr/ui"
)

func newRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "run [HOST] PROFILE [flags]",
		Short:              "Execute a profile, with an SSH host when needed",
		DisableFlagParsing: true,
		Long: `Execute an expanded profile. Omit HOST for controller-only profiles or profiles with ssh_connect.

Built-in flags:
  --dry-run             Preview without SSH; plugin objects use read-only API calls
  --tty                 Allocate a remote terminal for interactive prompts (disables TUI)
  --no-tui              Use plain streaming output instead of the terminal UI
  --profiles-dir DIR    Override the profiles base directory
  --bypass NAME         Bypass a named task (repeatable, exact match)
  --force               Run tasks even when their lock would bypass them
  --auto-approve        Approve key replacement and destructive plugin actions
  --arg NAME=VALUE      Supply a profile argument (repeatable)
  --plonk-file PATH     Add a variables file (repeatable)

Profile flags discovered from flag("name", ...) are added dynamically.
Run "plonk run HOST PROFILE --help" to inspect flags for a specific profile.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
				return cmd.Help()
			}
			host, profileRef, rest := "", args[0], args[1:]
			if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
				host, profileRef, rest = args[0], args[1], args[2:]
				if err := runner.ValidateHost(host); err != nil {
					return preflightError(err)
				}
			}
			profilesDir, explicitDir, err := scanProfilesDir(rest)
			if err != nil {
				return preflightError(err)
			}
			files, preview, err := scanPreparationOptions(rest)
			if err != nil {
				return preflightError(err)
			}
			program, err := loadProgramVariables(
				cmd.Context(),
				profileRef,
				profilesDir,
				explicitDir,
				files,
				preview,
				cmd.OutOrStdout(),
			)
			if err != nil {
				return preflightError(err)
			}
			if program == nil {
				return nil
			}
			return executeProfile(cmd.Context(), host, profileRef, nil, rest, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), program)
		},
	}
}

func preflightError(err error) error {
	return fmt.Errorf("preflight: %w\nNo SSH connection was made.", err)
}

func scanPreparationOptions(args []string) ([]string, bool, error) {
	files := []string{}
	preview := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "--plonk-file":
			if i+1 == len(args) {
				return nil, false, errors.New("--plonk-file requires a value")
			}
			i++
			files = append(files, args[i])
		case strings.HasPrefix(arg, "--plonk-file="):
			files = append(files, strings.TrimPrefix(arg, "--plonk-file="))
		case arg == "--dry-run" || arg == "--dry-run=true":
			preview = true
		case arg == "--dry-run=false":
			preview = false
		case arg == "--arg" || arg == "--bypass" || arg == "--profiles-dir":
			i++
		}
	}
	return files, preview, nil
}

func scanProfilesDir(args []string) (string, bool, error) {
	var dir string
	var set bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "--profiles-dir":
			if i+1 >= len(args) {
				return "", false, errors.New("--profiles-dir requires a value")
			}
			dir = args[i+1]
			set = true
			i++
		case strings.HasPrefix(arg, "--profiles-dir="):
			dir = strings.TrimPrefix(arg, "--profiles-dir=")
			set = true
		}
	}
	if set && strings.TrimSpace(dir) == "" {
		return "", false, errors.New("--profiles-dir must not be empty")
	}
	return dir, set, nil
}

func executeProfile(
	ctx context.Context,
	host, profileRef string,
	plan *profile.Plan,
	args []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
	programs ...*profile.Program,
) (result error) {
	var dryRun, tty, noTUI, autoApprove, force bool
	var profilesDir string
	var bypassList []string
	var argumentOptions []string
	var plonkFiles []string
	var program *profile.Program
	interactiveInput := terminalReader(stdin)
	if len(programs) > 0 {
		program = programs[0]
	}

	runCmd := &cobra.Command{
		Use:           "plonk run " + host + " " + profileRef + " [flags]",
		Short:         "Execute " + profileRef + " on " + host,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	runCmd.SetIn(stdin)
	runCmd.SetOut(stdout)
	runCmd.SetErr(stderr)
	preflight := true
	defer func() {
		if result != nil && preflight {
			result = preflightError(result)
		}
	}()
	runCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return fmt.Errorf("%w\nUse plonk run [HOST] PROFILE --help to list available flags.", err)
	})
	if program != nil {
		r := program.Redactor()
		defer r.Clear()
		defer func() {
			if result != nil {
				result = redactedError{error: result, text: r.Text(result.Error())}
			}
		}()
		help := runCmd.HelpFunc()
		runCmd.SetHelpFunc(func(cmd *cobra.Command, args []string) {
			var buffer bytes.Buffer
			defer func() { clear(buffer.Bytes()) }()
			cmd.SetOut(&buffer)
			cmd.SetErr(&buffer)
			help(cmd, args)
			cmd.SetOut(stdout)
			cmd.SetErr(stderr)
			_, _ = io.WriteString(stdout, r.Text(buffer.String()))
		})
	}
	runCmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview without SSH; plugin objects use read-only API calls")
	runCmd.Flags().BoolVar(&tty, "tty", false, "Allocate a remote terminal for interactive SSH/sudo; disables TUI")
	runCmd.Flags().BoolVar(&noTUI, "no-tui", false, "Use plain streaming output")
	runCmd.Flags().BoolVar(&autoApprove, "auto-approve", false, "Approve key replacement and destructive plugin actions without prompting")
	runCmd.Flags().BoolVar(&force, "force", false, "Run tasks even when their lock would bypass them")
	runCmd.Flags().StringVar(&profilesDir, "profiles-dir", "", "Override the profiles base directory")
	runCmd.Flags().StringArrayVar(&bypassList, "bypass", nil, "Bypass a named task (repeatable, case-sensitive)")
	runCmd.Flags().StringArrayVar(&plonkFiles, "plonk-file", nil, "Add a variables file (repeatable)")
	runCmd.Flags().StringArrayVar(&argumentOptions, "arg", nil, "Supply a profile argument as name=value (repeatable)")

	flagNames := plan.FlagNames()
	if program != nil {
		flagNames = program.FlagNames()
	}
	for _, name := range flagNames {
		runCmd.Flags().Bool(name, false, `Enable steps gated by flag("`+name+`", ...)`)
	}

	runCmd.RunE = func(cmd *cobra.Command, _ []string) (result error) {
		enabled := make(map[string]bool, len(flagNames))
		for _, name := range flagNames {
			enabled[name], _ = cmd.Flags().GetBool(name)
		}
		selectedBypass := map[string]bool{}
		for _, name := range bypassList {
			selectedBypass[name] = true
		}
		if program != nil {
			values, err := parseArgumentOptions(program, argumentOptions)
			if err != nil {
				return err
			}
			input, closeInput, err := collectArguments(cmd.Context(), program, values, stdin, stderr, terminalReader(stdin))
			if err != nil {
				return err
			}
			defer closeInput()
			stdin = input
			// Prompts finish before the execution UI. A buffered input is also kept
			// for --tty so a prompt cannot discard subsequent input.
			plan, err = bindRunVariables(cmd.Context(), program, values, plonkFiles, enabled, selectedBypass, dryRun, stdout)
			if err != nil {
				return err
			}
		}
		if plan == nil {
			return nil
		}
		defer plan.ClosePlugins()
		defer func() {
			if result != nil {
				result = redactedError{error: result, text: plan.Secrets.Text(result.Error())}
			}
		}()
		if err := plan.CheckVariables(enabled, selectedBypass, tty); err != nil {
			return err
		}
		if host == "" && plan.NeedsTarget() {
			return errors.New("this profile needs an SSH target; use plonk run HOST PROFILE")
		}
		bypassTasks, err := validateBypassTasks(plan, bypassList)
		if err != nil {
			return err
		}
		if err := plan.ValidateConnection(enabled, bypassTasks); err != nil {
			return err
		}

		keys := make(map[string][]byte)
		defer func() {
			for _, key := range keys {
				clear(key)
			}
		}()

		if !dryRun {
			needed := make(map[string]struct{})
			for _, task := range plan.Tasks {
				if task.Bypass || bypassTasks[task.Name] {
					continue
				}
				for _, step := range task.Steps {
					if len(step.MissingFlags(enabled)) > 0 {
						continue
					}
					switch step.Op {
					case profile.OpSSHConnect:
						if step.Connection == nil {
							return fmt.Errorf("task %q: missing ssh_connect settings", task.Name)
						}
						ssh := runner.SSH{IdentityFile: step.Connection.IdentityFile}
						if err := ssh.CheckIdentityFile(); err != nil {
							return fmt.Errorf("task %q: %w", task.Name, err)
						}
					case profile.OpRepo:
						repo, ok := plan.Repositories[step.Resource]
						if !ok {
							return fmt.Errorf("task %q: unknown repository %q", task.Name, step.Resource)
						}
						if repo.Key != "" {
							needed[repo.Key] = struct{}{}
						}
					}
				}
			}
			for _, keyPath := range slices.Sorted(maps.Keys(needed)) {
				key, err := ReadKeySource(keyPath)
				if err != nil {
					return fmt.Errorf("load deploy key %q: %w", keyPath, err)
				}
				keys[keyPath] = key
			}
		}

		logDir, err := profile.DefaultLogDir()
		if err != nil {
			return err
		}
		journal, err := runlog.Open(logDir, host, profileRef, plan)
		if err != nil {
			return err
		}
		preflight = false

		ssh := runner.SSH{Host: host, TTY: tty}
		hostKeys := &runner.HostKeys{Approve: func(ctx context.Context, host, fingerprint string) error {
			return ui.Suspend(ctx, func() error {
				return approveHostKey(ctx, host, fingerprint, stdin, stderr, interactiveInput)
			})
		}}
		defer hostKeys.Close()
		if interactiveInput {
			ssh.HostKeys = hostKeys
		}
		if tty {
			ssh.Stdin = stdin
		}
		executor := provision.Executor{SSH: ssh, Plan: plan, Keys: keys, DryRun: dryRun,
			ApprovePlugin: func(ctx context.Context, a plugin.Approval) error {
				return ui.Suspend(ctx, func() error {
					return approvePlugin(ctx, a, stdin, stderr, autoApprove)
				})
			},
			ApproveKeyReplacement: func(ctx context.Context, repo profile.Repository) error {
				return ui.Suspend(ctx, func() error {
					return approveKeyReplacement(ctx, repo, stdin, stderr, autoApprove)
				})
			},
		}
		opts := runner.Options{
			PluginPreview: executor.Preview,
			StepReason:    executor.StepReason,
			DryRun:        dryRun,
			Flags:         enabled,
			BypassTasks:   bypassTasks,
			Force:         force,
			Locks:         &executor,
		}

		work := func(parent context.Context, emit func(runner.Event)) error {
			parent = plugin.WithTLSApproval(parent, func(ctx context.Context, endpoint, fingerprint string) error {
				return ui.Suspend(ctx, func() error {
					return approveTLSCertificate(ctx, endpoint, fingerprint, stdin, stderr, interactiveInput)
				})
			})
			workCtx, cancel := context.WithCancel(parent)
			defer cancel()

			var logErr error
			_, runErr := runner.Run(workCtx, plan, opts, executor.Execute, func(e runner.Event) {
				if logErr != nil {
					return
				}
				var clean runner.Event
				clean, logErr = journal.Event(e)
				if logErr != nil {
					cancel()
					return
				}
				if emit != nil {
					emit(clean)
				}
			})
			runErr = errors.Join(runErr, plan.CloseConnections())
			if logErr != nil {
				// The cancellation was ours: report a log failure, not a user abort.
				if parent.Err() == nil && errors.Is(runErr, context.Canceled) {
					runErr = nil
				}
				return errors.Join(runErr, logErr)
			}
			return runErr
		}

		var runErr error
		if !dryRun && host != "" && plan.NeedsTarget() && interactiveInput {
			runErr = hostKeys.Verify(cmd.Context(), ssh)
			if runErr != nil {
				runErr = fmt.Errorf("verify SSH host %q before running tasks: %w", host, runErr)
			}
		}
		if runErr != nil {
			// The journal still reports every task as pending after a refused connection.
		} else if !dryRun && !tty && !noTUI && interactiveInput && terminalWriter(stdout) {
			runErr = ui.Run(cmd.Context(), host, plan, work, tea.WithInput(stdin), tea.WithOutput(stdout), tea.WithAltScreen())
		} else {
			printer := plainPrinter{plan: plan, dryRun: dryRun, stdout: stdout, stderr: stderr, last: stdout, lineStart: true}
			runErr = work(cmd.Context(), printer.emit)
			printer.newline()
		}

		logErr := journal.Finish(runErr, dryRun)
		combined := errors.Join(runErr, logErr)
		fmt.Fprintln(stdout)
		fmt.Fprint(stdout, journal.Summary(combined, dryRun))
		return combined
	}

	runCmd.SetArgs(args)
	return runCmd.ExecuteContext(ctx)
}

// validateBypassTasks verifies that every --bypass argument matches a task name in plan.
func validateBypassTasks(plan *profile.Plan, names []string) (map[string]bool, error) {
	if len(names) == 0 {
		return nil, nil
	}
	known := make(map[string]bool, len(plan.Tasks))
	available := make([]string, 0, len(plan.Tasks))
	for _, task := range plan.Tasks {
		if !known[task.Name] {
			known[task.Name] = true
			available = append(available, fmt.Sprintf("%q", task.Name))
		}
	}
	bypass := make(map[string]bool, len(names))
	for _, name := range names {
		if !known[name] {
			return nil, fmt.Errorf("unknown --bypass task %q (available: %s)", name, strings.Join(available, ", "))
		}
		bypass[name] = true
	}
	return bypass, nil
}

// ExitCode maps an execution error to a conventional CLI process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && exitErr.ExitCode() > 0 {
		return exitErr.ExitCode()
	}
	return 1
}

// ErrorText returns err's message with terminal control sequences removed.
// Errors can quote profile text, which must not be able to drive the terminal.
func ErrorText(err error) string {
	return ui.MessageText(err.Error(), "", false)
}
