package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func newWorkersCmd(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "workers", Aliases: []string{"worker", "wo"}, Short: "The fleetcom API's job workers"}
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"li", "l"},
		Short:   "List the workers: status, version, what they run, how they did",
		Long: `List the job workers seen in the last day. STATUS is alive (announced itself within the
last minute), lost (went quiet without shutting down: killed, or cut off from the
database; its jobs are failed once their heartbeats stop) or stopped. SLOTS is running jobs
over concurrency; 24H counts the jobs it finished in the last day. -o yaml shows it all,
revision and running job IDs included.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := g.client()
			if err != nil {
				return err
			}
			ws, err := c.ListWorkers(cmd.Context())
			if err != nil {
				return err
			}
			return g.print(cmd, map[string]any{"workers": ws}, "table", func(t *table) {
				t.Header("NAME", "STATUS", "VERSION", "SLOTS", "RUNNING", "24H OK/FAILED", "SEEN", "UP")
				for _, w := range ws {
					var running []string
					for _, j := range w.Running {
						running = append(running, fmt.Sprintf("%s %s (%s)", j.Kind, j.Stack, shortDuration(time.Since(j.StartedAt))))
					}
					slots := fmt.Sprintf("%d/%d", len(w.Running), w.Concurrency)
					if len(w.Running) > 0 {
						slots = t.p.Yellow(slots)
					}
					failed := fmt.Sprint(w.Failed)
					if w.Failed > 0 {
						failed = t.p.Red(failed)
					}
					up := "-"
					if w.StoppedAt == nil {
						up = age(w.StartedAt)
					}
					t.Row(t.p.Bold(w.Name), t.p.State(w.Status), orDash(w.Version), slots,
						t.p.Cyan(orDash(strings.Join(running, ", "))), fmt.Sprintf("%d/%s", w.Succeeded, failed),
						t.p.Dim(age(w.SeenAt)), t.p.Dim(up))
				}
			})
		},
	}
	cmd.AddCommand(list)
	return cmd
}
