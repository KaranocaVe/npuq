package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/spf13/cobra"
)

func newSubmit(socket *string) *cobra.Command {
	var spec api.Submit
	var devices string
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "submit [flags] -- <command> [args...]",
		Short: "Submit a job and print its ID",
		Long: `Submit a job from the current working directory. Use -- to pass the command and its arguments verbatim.

Request a number of cards with --cards or exact logical device IDs with --devices. Masked jobs see the assigned NPUs as local indices starting at zero. Explicit mode requires --devices and exposes the logical IDs in NPUQ_DEVICE_IDS for tools that bind their own devices.

The execution time limit starts when the job runs. Reusing a request ID with the same job parameters returns the original job. Unless you choose an environment script or disable loading, the job sources ~/Ascend/cann/set_env.sh from the submitting user's home directory.`,
		Example: `  npuq submit --cards 1 --time-limit 20m -- ./build/test_custom_op
  npuq submit --cards 2 --time-limit 1h --request-id smoke-42 --env-script ./cann-env.sh -- python ./test_op.py
  npuq submit --devices 3,6 --device-mode explicit --time-limit 20m -- ./scripts/profile.sh`,
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 0 || len(args) == 0 || args[0] == "" {
				return errors.New("provide the job command after --")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cardsSet := cmd.Flags().Changed("cards")
			devicesSet := cmd.Flags().Changed("devices")
			if cardsSet == devicesSet {
				return errors.New("provide exactly one of --cards and --devices")
			}
			if cardsSet && spec.Cards <= 0 {
				return errors.New("--cards must be positive")
			}
			if spec.TimeLimit <= 0 {
				return errors.New("provide a positive --time-limit such as 20m")
			}
			switch spec.Mode {
			case "masked":
			case "explicit":
				if !devicesSet {
					return errors.New("--device-mode explicit requires --devices")
				}
			default:
				return errors.New("--device-mode must be masked or explicit")
			}
			if spec.NoEnv && cmd.Flags().Changed("env-script") {
				return errors.New("--no-env and --env-script are mutually exclusive")
			}
			if devicesSet {
				parsed, err := parseDevices(devices)
				if err != nil {
					return err
				}
				spec.Devices = parsed
			}
			dir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("get working directory: %w", err)
			}
			spec.Dir, spec.Argv = dir, args
			job, err := callJob(cmd.Context(), *socket, api.Request{Op: "submit", Submit: &spec})
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd, job)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), job.ID)
			return err
		},
	}
	flags := cmd.Flags()
	flags.IntVar(&spec.Cards, "cards", 0, "number of exclusive logical devices")
	flags.StringVar(&devices, "devices", "", "exact logical device IDs (comma-separated)")
	flags.StringVar(&spec.Mode, "device-mode", "masked", "bind devices in masked or explicit mode")
	flags.DurationVar(&spec.TimeLimit, "time-limit", 0, "required execution time limit (e.g. 20m or 1h30m)")
	flags.StringVar(&spec.RequestID, "request-id", "", "optional idempotency key scoped to the submitting user")
	flags.StringVar(&spec.EnvScript, "env-script", "", "environment script to source (default ~/Ascend/cann/set_env.sh)")
	flags.BoolVar(&spec.NoEnv, "no-env", false, "skip loading an environment script")
	flags.BoolVar(&jsonOutput, "json", false, "print the submitted job as JSON")
	_ = cmd.MarkFlagFilename("env-script")
	_ = cmd.RegisterFlagCompletionFunc("device-mode", cobra.FixedCompletions([]string{"masked", "explicit"}, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func parseDevices(list string) ([]int, error) {
	parts := strings.Split(list, ",")
	devices := make([]int, 0, len(parts))
	seen := make(map[int]bool, len(parts))
	for _, part := range parts {
		id, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || id < 0 {
			return nil, fmt.Errorf("invalid device ID %q in --devices", part)
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate device ID %d in --devices", id)
		}
		devices = append(devices, id)
		seen[id] = true
	}
	return devices, nil
}

func newQueue(socket *string) *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:               "queue",
		Short:             "List active jobs and device states",
		Long:              "Show the current FIFO queue, active jobs, and the scheduler's view of each device. The display includes allocations and the reasons jobs are waiting.",
		Example:           "  npuq queue\n  npuq queue --json",
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resp, err := api.Call(cmd.Context(), *socket, api.Request{Op: "queue"})
			if err != nil {
				return err
			}
			if resp.Queue == nil {
				return errors.New("scheduler response omitted the queue")
			}
			if jsonOutput {
				return writeJSON(cmd, resp.Queue)
			}
			return writeQueue(cmd.OutOrStdout(), resp.Queue)
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print jobs and devices as JSON")
	return cmd
}

func newStatus(socket *string) *cobra.Command {
	return newJobCommand(socket, "status", "Show a job's state and allocation",
		"Show a job's state, owner, timestamps and device allocation. The owner and administrators can also see the job command.",
		"  npuq status 42\n  npuq status 42 --json")
}

func newCancel(socket *string) *cobra.Command {
	return newJobCommand(socket, "cancel", "Request cancellation of a job",
		"Request cancellation of a queued or running job. The owner and administrators can cancel a job. Use wait to observe the final state.",
		"  npuq cancel 42\n  npuq cancel 42 --json")
}

func newJobCommand(socket *string, op, short, long, example string) *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:               op + " <job-id>",
		Short:             short,
		Long:              long,
		Example:           example,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			job, err := callJob(cmd.Context(), *socket, api.Request{Op: op, JobID: id})
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd, job)
			}
			return writeJob(cmd.OutOrStdout(), job)
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the job as JSON")
	return cmd
}

func newLogs(socket *string) *cobra.Command {
	var tail int
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:               "logs <job-id>",
		Short:             "Read the end of a job's combined output",
		Long:              "Read the most recent lines from a job's combined standard output and standard error. Logs are available to the owner and administrators.",
		Example:           "  npuq logs 42 --tail 100\n  npuq logs 42 --json",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			if tail <= 0 {
				return errors.New("--tail must be positive")
			}
			resp, err := api.Call(cmd.Context(), *socket, api.Request{Op: "logs", JobID: id, Tail: tail})
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeJSON(cmd, struct {
					Log       string `json:"log"`
					Truncated bool   `json:"truncated"`
				}{resp.Log, resp.Truncated})
			}
			if resp.Truncated {
				fmt.Fprintln(cmd.ErrOrStderr(), "Output reached the scheduler's size limit.")
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), resp.Log)
			return err
		},
	}
	cmd.Flags().IntVar(&tail, "tail", 100, "maximum number of recent lines to read")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the log and truncation status as JSON")
	return cmd
}

func newWait(socket *string) *cobra.Command {
	var timeout, interval time.Duration
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "wait <job-id>",
		Short: "Wait for a job and return its exit status",
		Long: `Poll until a job reaches a terminal state. A wait timeout ends polling and leaves the job in the queue.

Exit status is 0 for success, the job's exit code for failure, 124 for a wait or job timeout, 130 for cancellation, or 1 if the job was lost or the scheduler reports an error.`,
		Example:           "  npuq wait 42 --timeout 30m\n  npuq wait 42 --json",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseJobID(args[0])
			if err != nil {
				return err
			}
			if timeout <= 0 || interval <= 0 {
				return errors.New("--timeout and --interval must be positive")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			job, err := waitForJob(ctx, *socket, id, interval)
			if err != nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return fmt.Errorf("waiting for job %d: %w", id, ctx.Err())
				}
				// The Unix socket deadline can fire before the context timer runs.
				deadline, _ := ctx.Deadline()
				if !time.Now().Before(deadline) {
					return exitError{code: 124, message: fmt.Sprintf("timed out waiting for job %d", id)}
				}
				return err
			}
			if jsonOutput {
				err = writeJSON(cmd, job)
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Job %d finished with state %s.\n", job.ID, job.State)
			}
			if err != nil {
				return err
			}
			return waitResult(job)
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "maximum time to wait for the job")
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "interval between status polls")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the terminal job as JSON")
	return cmd
}

func waitForJob(ctx context.Context, socket string, id int64, interval time.Duration) (*api.Job, error) {
	for {
		job, err := callJob(ctx, socket, api.Request{Op: "status", JobID: id})
		if err != nil || api.Terminal(job.State) {
			return job, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}

func waitResult(job *api.Job) error {
	switch job.State {
	case api.Succeeded:
		return nil
	case api.Failed:
		code := 1
		if job.ExitCode != nil && *job.ExitCode > 0 && *job.ExitCode <= 255 {
			code = *job.ExitCode
		}
		return exitError{code: code, message: fmt.Sprintf("job %d failed with exit code %d", job.ID, code)}
	case api.Cancelled:
		return exitError{code: 130, message: fmt.Sprintf("job %d was cancelled", job.ID)}
	case api.TimedOut:
		return exitError{code: 124, message: fmt.Sprintf("job %d exceeded its execution time limit", job.ID)}
	default:
		return fmt.Errorf("job %d reached %s", job.ID, job.State)
	}
}

func parseJobID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid job ID %q, expected a positive integer", value)
	}
	return id, nil
}

func callJob(ctx context.Context, socket string, request api.Request) (*api.Job, error) {
	resp, err := api.Call(ctx, socket, request)
	if err != nil {
		return nil, err
	}
	if resp.Job == nil {
		return nil, errors.New("scheduler response omitted the job")
	}
	return resp.Job, nil
}
