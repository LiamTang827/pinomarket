package live

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"
)

// Each line describes a local transition observed on this host. Candidate
// submission counts RPC attempts, including retries and competing proposals.
type directTraceEvent struct {
	Event    string   `json:"event"`
	UnixNano int64    `json:"unix_nano"`
	Node     string   `json:"node"`
	OrderID  string   `json:"order_id,omitempty"`
	OrderIDs []string `json:"order_ids,omitempty"`
	Batch    int      `json:"batch,omitempty"`
	Height   int64    `json:"height,omitempty"`
}

type directTrace struct {
	mu     sync.Mutex
	file   *os.File
	node   string
	failed chan error
}

func openDirectTrace(path, node string) (*directTrace, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &directTrace{file: f, node: node, failed: make(chan error, 1)}, nil
}

func (t *directTrace) record(event directTraceEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	event.UnixNano = time.Now().UnixNano()
	event.Node = t.node
	if err := json.NewEncoder(t.file).Encode(event); err != nil {
		select {
		case t.failed <- err:
		default:
		}
	}
}

func (t *directTrace) candidate(c *DirectCandidate) {
	ids := make([]string, len(c.Items))
	for i, item := range c.Items {
		ids[i] = item.Packet.ID()
	}
	t.record(directTraceEvent{Event: "candidate_submitted", Batch: c.Number, OrderIDs: ids})
}

// Services contains completed locks. A commit can complete the previous
// service and accept a new lock in the same block, in that order.
func (t *directTrace) committed(previous, current *State) {
	for _, completed := range current.Services[len(previous.Services):] {
		t.record(directTraceEvent{Event: "result_visible", Height: current.Height, Batch: completed.Number, OrderIDs: completed.Items})
	}
	if lock := current.Active; lock != nil && (previous.Active == nil || previous.Active.Number != lock.Number) {
		t.record(directTraceEvent{Event: "lock_visible", Height: current.Height, Batch: lock.Number, OrderIDs: lock.Items})
	}
}

func waitDirectGossip(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// directGossip emits one JSON response per HTTP request, including errors.
// Hold its headers until the simulated return trip has elapsed.
type directReplyDelay struct {
	http.ResponseWriter
	ctx   context.Context
	delay time.Duration
	sent  bool
}

func (w *directReplyDelay) WriteHeader(status int) {
	if w.sent {
		return
	}
	w.sent = true
	if waitDirectGossip(w.ctx, w.delay) {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *directReplyDelay) Write(b []byte) (int, error) {
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(b)
}
