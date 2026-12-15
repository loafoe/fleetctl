package client

import (
	"context"
	"net/http"
	"time"
)

// Worker is a fleetcom API worker process as it last announced itself.
type Worker struct {
	Name        string       `json:"name"`
	Version     string       `json:"version,omitempty"`
	Revision    string       `json:"revision,omitempty"`
	Concurrency int          `json:"concurrency"`
	StartedAt   time.Time    `json:"startedAt"`
	SeenAt      time.Time    `json:"seenAt"`
	StoppedAt   *time.Time   `json:"stoppedAt,omitempty"`
	Status      string       `json:"status"` // alive, lost or stopped
	Running     []RunningJob `json:"running"`
	Succeeded   int          `json:"succeeded24h"`
	Failed      int          `json:"failed24h"`
}

// RunningJob is a job a worker is running.
type RunningJob struct {
	ID        string    `json:"id"`
	Stack     string    `json:"stack"`
	Kind      string    `json:"kind"`
	StartedAt time.Time `json:"startedAt"`
}

// ListWorkers returns the workers seen in the last day: alive ones first.
func (c *Client) ListWorkers(ctx context.Context) ([]Worker, error) {
	var out struct {
		Workers []Worker `json:"workers"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/workers", nil, &out)
	return out.Workers, err
}
