package live

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func startTestTrace(t *testing.T, node string) (*directTrace, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log, err := openDirectTrace(path, node)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.file.Close() })
	return log, path
}

func readTestTrace(t *testing.T, path string) []directTraceEvent {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	var events []directTraceEvent
	for {
		var event directTraceEvent
		if err := decoder.Decode(&event); err == io.EOF {
			return events
		} else if err != nil {
			t.Fatal(err)
		}
		if event.Node == "" || event.UnixNano <= 0 {
			t.Fatal("missing node or event time", event)
		}
		events = append(events, event)
	}
}

func TestDirectTraceFirstDurableQuorum(t *testing.T) {
	f, keys := directFixture(t)
	m := f.manifest
	s := f.mustApply(t, NewState(m), 0, "open", nil, 1)
	cert := directTestCertificate(t, f, keys, 15, 100)
	id := cert.Packet.ID()
	forward := func(n *liveNode, i int) error {
		p := cert.Promises[i]
		return n.receiveDirect(directMessage{Packet: cert.Packet, Observation: &p.DirectObservations[i], Promise: &p}, false)
	}
	for _, fail := range []bool{false, true} {
		journal := filepath.Join(t.TempDir(), "journal.json")
		n := softwareIngressNode(t, f, keys, 3, s, journal)
		log, trace := startTestTrace(t, n.peer.ID)
		n.directTrace = log
		if err := forward(n, 0); err != nil {
			t.Fatal(err)
		}
		if events := readTestTrace(t, trace); len(events) != 0 {
			t.Fatal("reported certificate before quorum", events)
		}
		if fail {
			n.journalPath = t.TempDir() // cannot rename a file over this directory
			if err := forward(n, 1); err == nil {
				t.Fatal("journal write should fail")
			}
			if events := readTestTrace(t, trace); len(events) != 0 {
				t.Fatal("reported certificate despite failed journal write")
			}
			continue
		}
		if err := forward(n, 1); err != nil {
			t.Fatal(err)
		}
		n = softwareIngressNode(t, f, keys, 3, s, journal)
		n.directTrace = log
		for _, signer := range []int{1, 2} {
			if err := forward(n, signer); err != nil {
				t.Fatal(err)
			}
		}
		events := readTestTrace(t, trace)
		if len(events) != 1 || events[0].Event != "certificate_ready" || events[0].OrderID != id || events[0].Node != n.peer.ID {
			t.Fatal("unexpected certificate events after restart and extra signatures", events)
		}
	}
}

func TestDirectTraceCommitBoundaries(t *testing.T) {
	f, _ := directFixture(t)
	m, err := NewMachine(f.manifest, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	log, trace := startTestTrace(t, "alice")
	m.directTrace = log
	first := Lock{Number: 1, ID: "service1", Items: []string{"a", "b"}, Height: 1}
	second := Lock{Number: 2, ID: "service2", Items: []string{"c", "d"}, Height: 3}
	m.pending = m.state.Clone()
	m.pending.Height = 1
	m.pending.Active = &first
	if err := m.Commit(); err != nil {
		t.Fatal(err)
	}
	m.pending = m.state.Clone()
	m.pending.Height = 2
	if err := m.Commit(); err != nil {
		t.Fatal(err)
	}
	m.pending = m.state.Clone()
	m.pending.Height = 3
	m.pending.Services = append(m.pending.Services, first)
	m.pending.Active = &second
	if err := m.Commit(); err != nil {
		t.Fatal(err)
	}
	events := readTestTrace(t, trace)
	if len(events) != 3 {
		t.Fatal("unexpected number of transitions", events)
	}
	expected := []struct {
		kind string
		num  int
		ids  []string
		h    int64
	}{{"lock_visible", 1, first.Items, 1}, {"result_visible", 1, first.Items, 3}, {"lock_visible", 2, second.Items, 3}}
	for i, want := range expected {
		got := events[i]
		if got.Event != want.kind || got.Batch != want.num || got.Height != want.h || !reflect.DeepEqual(got.OrderIDs, want.ids) {
			t.Fatalf("commit event %d = %+v", i, got)
		}
	}
}

func TestDirectTraceGossipDelayPerHTTPExchange(t *testing.T) {
	n := &liveNode{options: NodeOptions{DirectGossipDelay: 8 * time.Millisecond}}
	req := httptest.NewRequest(http.MethodPost, "/direct-gossip", bytes.NewBufferString("[]"))
	resp := httptest.NewRecorder()
	started := time.Now()
	n.directGossip(resp, req)
	if resp.Code != http.StatusBadRequest || time.Since(started) < 2*n.options.DirectGossipDelay {
		t.Fatal("round trip did not experience both one-way delays")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitDirectGossip(ctx, time.Hour) {
		t.Fatal("cancelled gossip timer completed")
	}
}

func TestDirectTraceGossipCountsBatchItemsAndDuplicateDeliveries(t *testing.T) {
	f, keys := directFixture(t)
	s := f.mustApply(t, NewState(f.manifest), 0, "open", nil, 1)
	n := softwareIngressNode(t, f, keys, 3, s, filepath.Join(t.TempDir(), "journal.json"))
	n.telemetry = newNodeTelemetry(n.peer.ID)
	cert := directTestCertificate(t, f, keys, 12, 100)
	pr := cert.Promises[0]
	obs := pr.DirectObservations[0]
	envelopes := []directMessage{
		{Packet: cert.Packet, Observation: &obs},
		{Packet: cert.Packet, Observation: &obs, Promise: &pr},
		{},
	}
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/direct-gossip", bytes.NewReader(JSON(envelopes)))
		rec := httptest.NewRecorder()
		n.routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != "[true,true,false]\n" {
			t.Fatalf("invalid receiver acknowledgments: %d %s", rec.Code, rec.Body.String())
		}
	}
	got := n.telemetry.snapshot(n.peer.ID)
	want := DirectGossipTelemetry{Received: 6, WithObservationOnly: 2, WithAttachedPromise: 2, AcceptedItems: 4}
	if got.HTTP["/direct-gossip"].Requests != 2 || got.DirectGossip != want {
		t.Fatalf("HTTP=%d, items=%+v", got.HTTP["/direct-gossip"].Requests, got.DirectGossip)
	}
}
