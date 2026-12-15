package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/loafoe/fleetctl/pkg/client"
)

func newJobsCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "jobs", Aliases: []string{"job", "j"}, Short: "List jobs and follow their logs"}

	var stack string
	var limit int
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"li"}, // not "l": ambiguous with logs
		Short:   "List the latest jobs, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			jobs, err := c.ListJobs(cmd.Context(), stack, limit)
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"jobs": jobs}, "table", func(t *table) {
				t.Header("ID", "STACK", "KIND", "STATUS", "REQUESTED BY", "AGE", "DURATION")
				for _, j := range jobs {
					t.Row(t.p.Dim(j.ID), t.p.Bold(j.Stack), t.p.Cyan(kindLabel(j)), t.p.State(j.Status), j.RequestedBy, t.p.Dim(age(j.CreatedAt)), t.p.Dim(duration(j)))
				}
			})
		},
	}
	list.Flags().StringVar(&stack, "stack", "", "only this stack's jobs")
	list.Flags().IntVar(&limit, "limit", 0, "how many (server default 100, at most 500)")

	get := &cobra.Command{
		Use:     "get JOB",
		Aliases: []string{"g"},
		Short:   "Show a job (without its log; see jobs logs)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			j, err := c.GetJob(cmd.Context(), args[0], false)
			if err != nil {
				return err
			}
			return g.print(cmd, j, "yaml", nil)
		},
	}

	var follow bool
	var logsStack string
	logs := &cobra.Command{
		Use:     "logs [JOB] [--stack STACK]",
		Aliases: []string{"lo"}, // not "l": ambiguous with list
		Short:   "Print a job's log, or follow it (attach to a running job)",
		Long: `Print a job's log. With --follow, keep printing as it grows until the job finishes, and
exit non-zero if it failed. The log is kept whole on the server, colours included, so
following a job you detached from (Ctrl-C, or --detach) replays it from the start and then
carries on live.

Without JOB, --stack picks that stack's running job, else its latest one.`,
		Example: "  fleetctl jobs logs -f --stack acme     # attach to acme's current job\n  fleetctl jobs logs 3f2a...  # a finished job's log",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			id := ""
			switch {
			case len(args) == 1 && logsStack != "":
				return errors.New("give a job ID or --stack, not both")
			case len(args) == 1:
				id = args[0]
			case logsStack != "":
				if id, err = currentJob(cmd.Context(), c, logsStack); err != nil {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Job %s of %s\n", id, logsStack)
			default:
				return errors.New("give a job ID, or --stack for that stack's current job")
			}
			if follow {
				_, err := followJob(cmd, c, id, cmd.OutOrStdout())
				return err
			}
			j, err := c.GetJob(cmd.Context(), id, true)
			if err != nil {
				return err
			}
			_, err = io.WriteString(colorOut(cmd.OutOrStdout()), j.Log)
			return err
		},
	}
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "follow until the job finishes")
	logs.Flags().StringVar(&logsStack, "stack", "", "the stack whose running (else latest) job to show")

	cmd.AddCommand(list, get, logs)
	return cmd
}

// currentJob is the stack's running job, else its latest one.
func currentJob(ctx context.Context, c *client.Client, stack string) (string, error) {
	jobs, err := c.ListJobs(ctx, stack, 50)
	if err != nil {
		return "", err
	}
	if len(jobs) == 0 {
		return "", fmt.Errorf("stack %s has no jobs", stack)
	}
	for _, j := range jobs {
		if j.Status == client.StatusRunning {
			return j.ID, nil
		}
	}
	return jobs[0].ID, nil // newest first
}

// followInterval is how often a followed job is polled.
var followInterval = 5 * time.Second

// followJob streams the log to w and reports the outcome on stderr; a failed job is an
// error, so scripts can rely on the exit code.
func followJob(cmd *cobra.Command, c *client.Client, id string, w io.Writer) (client.Job, error) {
	out := colorOut(w)
	j, err := c.FollowJob(cmd.Context(), id, out, followInterval)
	if errors.Is(err, context.Canceled) {
		if out == w { // colours passed through: do not leave the terminal in one
			_, _ = io.WriteString(w, colorReset)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "\nStopped following; job %s carries on. Reattach with: fleetctl jobs logs -f %s (or --stack %s)\n", id, id, j.Stack)
		return j, err
	}
	if err != nil {
		return j, err
	}
	if j.Status == client.StatusFailed {
		return j, fmt.Errorf("job %s (%s %s) failed after %s: %s", j.ID, j.Kind, j.Stack, duration(j), j.Error)
	}
	p := painter(cmd.ErrOrStderr())
	fmt.Fprintf(cmd.ErrOrStderr(), "Job %s (%s %s) %s after %s.\n", j.ID, j.Kind, j.Stack, p.State(j.Status), duration(j))
	return j, nil
}

// machineOutput is -o json or -o yaml: stdout then carries only that document.
func (g *globals) machineOutput() bool { return g.output == "json" || g.output == "yaml" }

// queued reports a job a mutation created and, with wait, follows it to the end. With -o
// json/yaml the log goes to stderr and stdout gets the job: the finished one when waiting.
func (g *globals) queued(cmd *cobra.Command, c *client.Client, j client.Job, wait bool) error {
	if !g.machineOutput() {
		fmt.Fprintf(cmd.ErrOrStderr(), "Queued job %s (%s %s).\n", painter(cmd.ErrOrStderr()).Bold(j.ID), j.Kind, j.Stack)
	}
	if !wait {
		if g.machineOutput() {
			return g.print(cmd, j, "yaml", nil)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "Follow it with: fleetctl jobs logs -f %s\n", j.ID)
		return nil
	}
	logTo := cmd.OutOrStdout()
	if g.machineOutput() {
		logTo = cmd.ErrOrStderr()
	}
	final, err := followJob(cmd, c, j.ID, logTo)
	if g.machineOutput() && final.ID != "" {
		final.Log, final.LogOffset = "", 0 // only the last chunk; the whole log went to stderr
		if perr := g.print(cmd, final, "yaml", nil); perr != nil && err == nil {
			err = perr
		}
	}
	return err
}

// kindLabel is the kind, with what a preview or secret job was about.
func kindLabel(j client.Job) string {
	switch {
	case j.Proposed:
		return j.Kind + " (proposed spec)"
	case j.SecretName != "":
		return j.Kind + " " + j.SecretName
	}
	return j.Kind
}

// duration is how long a job ran, or has been running.
func duration(j client.Job) string {
	switch {
	case j.StartedAt == nil:
		return "-"
	case j.FinishedAt == nil:
		return shortDuration(time.Since(*j.StartedAt)) + "+"
	default:
		return shortDuration(j.FinishedAt.Sub(*j.StartedAt))
	}
}
