// Package cli implements the npuq command-line interface.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/spf13/cobra"
)

type ServeOptions struct {
	Socket       string
	StateDir     string
	Group        string
	Devices      string
	Exclude      string
	NPUSMI       string
	Background   []string
	PollInterval time.Duration
}

type DoctorOptions struct {
	Socket string
	NPUSMI string
}

// New constructs the CLI. The server and diagnostics are supplied by the platform entry point.
func New(version string, serve func(context.Context, ServeOptions) error, doctor func(context.Context, DoctorOptions, io.Writer) error) *cobra.Command {
	var socket string
	root := &cobra.Command{
		Use:           "npuq",
		Short:         "Queue jobs on shared Ascend NPUs",
		Long:          "Submit jobs to a local FIFO queue that reserves all requested Ascend devices before starting each job.",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Example: `  npuq submit --cards 1 --time-limit 20m -- python ./test_op.py
  npuq watch
  npuq queue --json
  npuq wait 42 --timeout 30m
  npuq logs 42 --tail 100`,
	}
	root.PersistentFlags().StringVar(&socket, "socket", api.DefaultSocket, "Unix socket path (also set by NPUQ_SOCKET)")
	if value := os.Getenv("NPUQ_SOCKET"); value != "" {
		socket = value
	}
	_ = root.MarkPersistentFlagFilename("socket")
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(
		newSubmit(&socket), newQueue(&socket), newWatch(&socket), newStatus(&socket),
		newCancel(&socket), newLogs(&socket), newWait(&socket),
		newServe(&socket, serve), newDoctor(&socket, doctor), newCompletion(),
	)
	return root
}

func newServe(socket *string, serve func(context.Context, ServeOptions) error) *cobra.Command {
	opts := ServeOptions{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the scheduler in the foreground",
		Long:  "Run the scheduler and listen for local clients. The scheduler needs privileges to launch each job as its submitting user.",
		Example: `  sudo npuq serve --group npuq --exclude 0
  sudo npuq serve --state-dir /var/lib/npuq --devices 1,2,3`,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if opts.PollInterval <= 0 {
				return errors.New("--poll-interval must be positive")
			}
			if serve == nil {
				return errors.New("the scheduler is unavailable on this platform")
			}
			opts.Socket = *socket
			return serve(cmd.Context(), opts)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.StateDir, "state-dir", "/var/lib/npuq", "directory for scheduler state and job logs")
	flags.StringVar(&opts.Group, "group", "npuq", "group permitted to connect to the socket")
	flags.StringVar(&opts.Devices, "devices", "auto", "logical device IDs to manage (comma-separated), or auto")
	flags.StringVar(&opts.Exclude, "exclude", "", "logical device IDs to keep out of the queue (comma-separated)")
	flags.StringVar(&opts.NPUSMI, "npu-smi", "", "path to npu-smi (auto-detect by default)")
	flags.StringArrayVar(&opts.Background, "background-process", nil, "allow a background process as DEVICE:UID:EXE:SCRIPT (repeatable)")
	flags.DurationVar(&opts.PollInterval, "poll-interval", 2*time.Second, "interval between scheduler polls")
	_ = cmd.MarkFlagDirname("state-dir")
	_ = cmd.MarkFlagFilename("npu-smi")
	return cmd
}

func newDoctor(socket *string, doctor func(context.Context, DoctorOptions, io.Writer) error) *cobra.Command {
	opts := DoctorOptions{}
	cmd := &cobra.Command{
		Use:               "doctor",
		Short:             "Check local prerequisites and scheduler connectivity",
		Long:              "Inspect local Ascend devices and prerequisites. Run this command before starting the scheduler to check the host setup.",
		Example:           "  npuq doctor\n  npuq doctor --npu-smi /usr/local/Ascend/driver/tools/npu-smi",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if doctor == nil {
				return errors.New("diagnostics are unavailable on this platform")
			}
			opts.Socket = *socket
			return doctor(cmd.Context(), opts, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.NPUSMI, "npu-smi", "", "path to npu-smi (auto-detect by default)")
	_ = cmd.MarkFlagFilename("npu-smi")
	return cmd
}

type exitError struct {
	code    int
	message string
}

func (e exitError) Error() string { return e.message }

// ExitCode maps command results to process exit codes.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit exitError
	if errors.As(err, &exit) {
		return exit.code
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	return 1
}

func newCompletion() *cobra.Command {
	return &cobra.Command{
		Use:   "completion <bash|zsh|fish|powershell>",
		Short: "Generate shell completions",
		Long:  "Generate a shell completion script. Use the examples to load it into your current shell or install it for future sessions.",
		Example: `  # bash with bash-completion installed
  source <(npuq completion bash)
  mkdir -p "${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions"
  npuq completion bash > "${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions/npuq"

  # zsh with a user completion directory
  mkdir -p ~/.zsh/completions
  npuq completion zsh > ~/.zsh/completions/_npuq
  # Add fpath=(~/.zsh/completions $fpath) before compinit in ~/.zshrc, then restart zsh

  # fish completion for the current shell or future sessions
  npuq completion fish | source
  mkdir -p "${XDG_CONFIG_HOME:-$HOME/.config}/fish/completions"
  npuq completion fish > "${XDG_CONFIG_HOME:-$HOME/.config}/fish/completions/npuq.fish"

  # PowerShell completion for the current shell or in $PROFILE
  npuq completion powershell | Out-String | Invoke-Expression`,
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, out := cmd.Root(), cmd.OutOrStdout()
			switch args[0] {
			case "bash":
				return root.GenBashCompletionV2(out, true)
			case "zsh":
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(out)
			}
			return fmt.Errorf("unsupported shell %q", args[0])
		},
	}
}
