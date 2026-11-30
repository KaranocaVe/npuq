package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/KaranocaVe/npuq/internal/api"
	"github.com/spf13/cobra"
)

func writeJSON(cmd *cobra.Command, value any) error {
	return json.NewEncoder(cmd.OutOrStdout()).Encode(value)
}

func writeQueue(out io.Writer, queue *api.Queue) error {
	var content strings.Builder
	table := tabwriter.NewWriter(&content, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "DEVICE\tSTATE\tHEALTH\tJOB")
	for _, card := range queue.Cards {
		jobID := "-"
		if card.JobID != 0 {
			jobID = strconv.FormatInt(card.JobID, 10)
		}
		fmt.Fprintf(table, "%d\t%s\t%s\t%s\n", card.ID, card.State, card.Health, jobID)
	}
	fmt.Fprintln(table)
	if len(queue.Jobs) == 0 {
		fmt.Fprintln(table, "No active jobs.")
	} else {
		fmt.Fprintln(table, "JOB\tOWNER\tSTATE\tREQUESTED\tASSIGNED\tWAIT REASON")
		for _, job := range queue.Jobs {
			fmt.Fprintf(table, "%d\t%s\t%s\t%s\t%s\t%s\n",
				job.ID, job.Owner, job.State, requestedDevices(job), deviceIDs(job.Devices), job.WaitReason)
		}
	}
	_ = table.Flush()
	_, err := io.WriteString(out, content.String())
	return err
}

func writeJob(out io.Writer, job *api.Job) error {
	var content strings.Builder
	table := tabwriter.NewWriter(&content, 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "Job\t%d\nOwner\t%s (%d)\nState\t%s\nRequested\t%s\nAssigned\t%s\nSubmitted\t%s\n",
		job.ID, job.Owner, job.UID, job.State, requestedDevices(*job), deviceIDs(job.Devices), job.SubmittedAt.Format(time.RFC3339))
	if job.StartedAt != nil {
		fmt.Fprintf(table, "Started\t%s\n", job.StartedAt.Format(time.RFC3339))
	}
	if job.FinishedAt != nil {
		fmt.Fprintf(table, "Finished\t%s\n", job.FinishedAt.Format(time.RFC3339))
	}
	if job.ExitCode != nil {
		fmt.Fprintf(table, "Exit code\t%d\n", *job.ExitCode)
	}
	if job.WaitReason != "" {
		fmt.Fprintf(table, "Waiting for\t%s\n", job.WaitReason)
	}
	if job.Message != "" {
		fmt.Fprintf(table, "Message\t%s\n", job.Message)
	}
	if spec := job.Spec; spec != nil {
		args := make([]string, len(spec.Argv))
		for i, arg := range spec.Argv {
			args[i] = strconv.Quote(arg)
		}
		fmt.Fprintf(table, "Directory\t%q\nCommand\t%s\nDevice mode\t%s\nTime limit\t%s\n",
			spec.Dir, strings.Join(args, " "), spec.Mode, spec.TimeLimit)
		if spec.EnvScript != "" {
			fmt.Fprintf(table, "Environment script\t%q\n", spec.EnvScript)
		} else if spec.NoEnv {
			fmt.Fprintln(table, "Environment script\tDisabled")
		}
		if spec.RequestID != "" {
			fmt.Fprintf(table, "Request ID\t%q\n", spec.RequestID)
		}
	}
	_ = table.Flush()
	_, err := io.WriteString(out, content.String())
	return err
}

func requestedDevices(job api.Job) string {
	if len(job.Requested) > 0 {
		return deviceIDs(job.Requested)
	}
	if job.Cards == 1 {
		return "1 card"
	}
	return fmt.Sprintf("%d cards", job.Cards)
}

func deviceIDs(devices []int) string {
	if len(devices) == 0 {
		return "-"
	}
	ids := make([]string, len(devices))
	for i, id := range devices {
		ids[i] = strconv.Itoa(id)
	}
	return strings.Join(ids, ",")
}
