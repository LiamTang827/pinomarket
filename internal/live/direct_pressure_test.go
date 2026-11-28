package live

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/LiamTang827/pinomarket/protocol"
)

type pressureTraceRow struct {
	OrderID int      `json:"order_id"`
	Nonce   int      `json:"nonce"`
	Entries []string `json:"entries"`
	AtPPM   int64    `json:"at_ppm"`
}

type pressureProfile struct {
	Name    string `json:"name"`
	Network struct {
		Validators        []string `json:"validators"`
		Threshold         int      `json:"decryption_threshold"`
		Quorum            int      `json:"promise_quorum"`
		ObservationQuorum int      `json:"observation_quorum"`
		Faults            int      `json:"fault_bound"`
		BlockMS           int      `json:"minimum_block_interval_ms"`
	} `json:"network"`
	Links struct {
		ClientMS map[string]int `json:"client_to_entry_one_way_ms"`
		PeerMS   int            `json:"between_distinct_nodes_one_way_ms"`
	} `json:"links"`
	Market struct {
		Listing string `json:"listing"`
		Order   struct {
			Owner    string `json:"owner"`
			Kind     string `json:"kind"`
			Quantity int64  `json:"quantity"`
			Limit    int64  `json:"limit"`
		} `json:"order"`
	} `json:"market"`
	Batches struct {
		Capacity int   `json:"service_capacity"`
		Window   int64 `json:"window_blocks"`
	} `json:"batches"`
	Client struct {
		Orders int `json:"orders"`
		Copies int `json:"copies_per_order"`
	} `json:"client"`
	Schedule []pressureTraceRow `json:"schedule"`
}

type pressureCopy struct {
	Node       string  `json:"node"`
	SendMS     float64 `json:"send_ms"`
	ReturnedMS float64 `json:"returned_ms"`
	Accepted   bool    `json:"accepted"`
	Error      string  `json:"error,omitempty"`
}
type pressureOrder struct {
	OrderID        int            `json:"order_id"`
	PacketID       string         `json:"packet_id"`
	Entries        []string       `json:"entries"`
	ScheduledMS    float64        `json:"scheduled_ms"`
	SendMS         float64        `json:"send_ms"`
	Copies         []pressureCopy `json:"copies"`
	CertificateMS  *float64       `json:"certificate_ms"`
	LockMS         *float64       `json:"lock_ms"`
	ResultMS       *float64       `json:"result_ms"`
	AllResultsMS   *float64       `json:"all_results_ms"`
	Batch          int            `json:"batch,omitempty"`
	Position       int            `json:"position,omitempty"`
	ResultStatus   string         `json:"result_status,omitempty"`
	CertifiedScore int64          `json:"certified_score_unix_nano,omitempty"`
}
type pressureEvent struct {
	Event  string   `json:"event"`
	Unix   int64    `json:"unix_nano"`
	Node   string   `json:"node"`
	Order  string   `json:"order_id"`
	IDs    []string `json:"order_ids"`
	Height int64    `json:"height"`
	Batch  int      `json:"batch"`
}

// A trace file is appended by one process. Leave an incomplete final line for the next poll.
type pressureTail struct {
	path   string
	offset int64
}

func (r *pressureTail) read() ([]pressureEvent, error) {
	f, err := os.Open(r.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err = f.Seek(r.offset, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	n := bytes.LastIndexByte(b, '\n') + 1
	var out []pressureEvent
	for _, line := range bytes.Split(b[:n], []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var ev pressureEvent
		if err = json.Unmarshal(line, &ev); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	r.offset += int64(n)
	return out, nil
}

func pressureHTTP(ctx context.Context, method, url string, payload []byte, target any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	want := http.StatusOK
	if method == http.MethodPost {
		want = http.StatusAccepted
	}
	if res.StatusCode != want {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		return fmt.Errorf("HTTP %d %s", res.StatusCode, body)
	}
	return json.NewDecoder(res.Body).Decode(target)
}
func pressureMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
func pressureSleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
func pressureSubmit(ctx context.Context, zero time.Time, peer Peer, delay time.Duration, packet []byte) pressureCopy {
	out := pressureCopy{Node: peer.ID, SendMS: pressureMS(time.Since(zero))}
	var ack struct {
		Accepted bool `json:"accepted"`
	}
	var err error
	if pressureSleep(ctx, delay) {
		err = pressureHTTP(ctx, http.MethodPost, peer.API+"/submit", packet, &ack)
		if !pressureSleep(ctx, delay) {
			err = ctx.Err()
		}
	} else {
		err = ctx.Err()
	}
	out.ReturnedMS = pressureMS(time.Since(zero))
	if err != nil {
		out.Error = err.Error()
	} else {
		out.Accepted = ack.Accepted
		if !ack.Accepted {
			out.Error = "entry returned accepted=false"
		}
	}
	return out
}

func pressureGzip(path string, value any) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	e1 := json.NewEncoder(gz).Encode(value)
	e2 := gz.Close()
	e3 := f.Close()
	for _, e := range []error{e1, e2, e3} {
		if e != nil {
			return e
		}
	}
	return nil
}

// Validate all certificates and service accounting through the public auditor. Rebuild
// each order's timestamp score independently to catch an ordering regression in that auditor.
func pressureEvidence(m Manifest, s *State, orders map[string]*pressureOrder) error {
	if err := AuditState(m, s); err != nil {
		return err
	}
	locks := append([]Lock(nil), s.Services...)
	if s.Active != nil {
		locks = append(locks, *s.Active)
	}
	for i, reg := range s.Registrations {
		if i >= len(locks) || len(reg.DirectCertificates) != len(locks[i].Items) {
			return fmt.Errorf("batch %d lock/certificate size mismatch", i+1)
		}
		var previous int64
		var previousID string
		for j, c := range reg.DirectCertificates {
			id := c.Packet.ID()
			o := orders[id]
			if o == nil || id != locks[i].Items[j] || id != reg.Items[j] {
				return fmt.Errorf("batch %d unexpected order %s", i+1, id)
			}
			times := map[string]int64{}
			signers := map[string]bool{}
			for _, promise := range c.Promises {
				if signers[promise.Node] {
					return fmt.Errorf("duplicate ADMIT for %s", id)
				}
				signers[promise.Node] = true
				for _, obs := range promise.DirectObservations {
					if old, ok := times[obs.Node]; ok && old != obs.ReceivedUnixNano {
						return fmt.Errorf("inconsistent timestamp for %s", id)
					}
					times[obs.Node] = obs.ReceivedUnixNano
				}
			}
			if len(signers) < m.Policy.Quorum || len(times) < m.Policy.Quorum {
				return fmt.Errorf("insufficient distinct evidence for %s", id)
			}
			ts := make([]int64, 0, len(times))
			for _, v := range times {
				ts = append(ts, v)
			}
			sort.Slice(ts, func(a, b int) bool { return ts[a] < ts[b] })
			score := ts[m.Policy.Faults]
			if j > 0 && (score < previous || score == previous && id <= previousID) {
				return fmt.Errorf("batch %d rank mismatch at %s", i+1, id)
			}
			previous, previousID = score, id
			o.CertifiedScore = score
		}
	}
	return nil
}

type pressureCounts struct {
	Requests          int64 `json:"requests"`
	RequestBodyBytes  int64 `json:"request_body_bytes"`
	ResponseBodyBytes int64 `json:"response_body_bytes"`
	Failures          int64 `json:"failures"`
}

func (c *pressureCounts) add(after, before HTTPRouteTelemetry) {
	c.Requests += after.Requests - before.Requests
	c.RequestBodyBytes += after.RequestBodyBytes - before.RequestBodyBytes
	c.ResponseBodyBytes += after.ResponseBodyBytes - before.ResponseBodyBytes
	c.Failures += after.Failures - before.Failures
}
func pressureStats(samples []float64) map[string]any {
	out := map[string]any{"n": len(samples), "p50": nil, "p95": nil, "max": nil}
	if len(samples) > 0 {
		sort.Float64s(samples)
		out["p50"] = samples[int(math.Ceil(0.5*float64(len(samples))))-1]
		out["p95"] = samples[int(math.Ceil(0.95*float64(len(samples))))-1]
		out["max"] = samples[len(samples)-1]
	}
	return out
}

// TestDirectPressure runs one profile cell. The default test suite skips it.
func TestDirectPressure(t *testing.T) {
	if os.Getenv("PINO_PRESSURE") != "1" {
		t.Skip("set PINO_PRESSURE=1 for a fresh five-process network")
	}
	seconds, err := strconv.Atoi(os.Getenv("PINO_PRESSURE_SECONDS"))
	if err != nil || seconds != 30 && seconds != 10 && seconds != 2 {
		t.Fatal("PINO_PRESSURE_SECONDS must be 30, 10 or 2")
	}
	run := os.Getenv("PINO_PRESSURE_RUN")
	root := os.Getenv("PINO_PRESSURE_OUT")
	if root == "" || run == "" || filepath.Base(run) != run || run == "." || run == ".." {
		t.Fatal("set PINO_PRESSURE_OUT and a fresh PINO_PRESSURE_RUN name")
	}
	port := 41656
	if raw := os.Getenv("PINO_PRESSURE_PORT"); raw != "" {
		port, err = strconv.Atoi(raw)
		if err != nil {
			t.Fatal(err)
		}
	}
	out, err := filepath.Abs(filepath.Join(root, run))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(out, 0700); err != nil {
		t.Fatalf("fresh output directory required: %v", err)
	}
	var p pressureProfile
	if err = ReadJSON("../../scenarios/direct/dual-ingress-pressure.json", &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Network.Validators) != 5 || p.Client.Orders != 100 || p.Client.Copies != 2 || len(p.Schedule) != p.Client.Orders {
		t.Fatal("invalid profile counts")
	}
	dir := t.TempDir()
	m, err := InitNetwork(dir, InitOptions{Nodes: len(p.Network.Validators), Threshold: p.Network.Threshold, DirectBatch: true, ServiceCapacity: p.Batches.Capacity, WindowBlocks: p.Batches.Window, BlockInterval: time.Duration(p.Network.BlockMS) * time.Millisecond, BasePort: port, APIPort: port + 100})
	if err != nil {
		t.Fatal(err)
	}
	if p.Network.Quorum != m.Policy.Quorum || p.Network.ObservationQuorum != m.Policy.Quorum || p.Network.Faults != m.Policy.Faults {
		t.Fatal("manifest/profile threshold mismatch")
	}
	save := func(name string, value any) {
		t.Helper()
		if e := AtomicJSON(filepath.Join(out, name), value); e != nil {
			t.Fatal(e)
		}
	}
	save("manifest.json", m)
	var wallet []byte
	if err = ReadJSON(filepath.Join(dir, "wallets", p.Market.Order.Owner+".json"), &wallet); err != nil {
		t.Fatal(err)
	}
	orders := make([]pressureOrder, len(p.Schedule))
	payloads := make([][]byte, len(orders))
	byID := map[string]*pressureOrder{}
	byRef := map[string]*pressureOrder{}
	routes := map[string]int{}
	pairs := map[string]int{}
	for i, row := range p.Schedule {
		if row.OrderID != i+1 || len(row.Entries) != 2 || row.Entries[0] == row.Entries[1] || row.AtPPM < 0 || row.AtPPM > 1000000 {
			t.Fatalf("invalid schedule row %d", i)
		}
		pair := append([]string(nil), row.Entries...)
		sort.Strings(pair)
		pairs[pair[0]+"/"+pair[1]]++
		for _, id := range row.Entries {
			if _, ok := m.Peer(id); !ok {
				t.Fatalf("unknown ingress %s", id)
			}
			if _, ok := p.Links.ClientMS[id]; !ok {
				t.Fatal("missing link delay")
			}
			routes[id]++
		}
		cmd := protocol.Order{Owner: p.Market.Order.Owner, Nonce: row.Nonce, Listing: p.Market.Listing, Kind: p.Market.Order.Kind, Quantity: p.Market.Order.Quantity, Limit: p.Market.Order.Limit}
		pkt, e := NewPacket(m, 1, cmd, ed25519.PrivateKey(wallet))
		if e != nil {
			t.Fatal(e)
		}
		id := pkt.ID()
		if byID[id] != nil || byRef[cmd.Ref()] != nil {
			t.Fatal("duplicate workload order")
		}
		o := &orders[i]
		o.OrderID = row.OrderID
		o.PacketID = id
		o.Entries = row.Entries
		o.Copies = make([]pressureCopy, 2)
		o.ScheduledMS = float64(row.AtPPM) * float64(seconds) / 1000
		payloads[i] = JSON(pkt)
		byID[id] = o
		byRef[cmd.Ref()] = o
	}
	if len(pairs) != 10 {
		t.Fatal("unbalanced ingress pairs")
	}
	for _, n := range pairs {
		if n != 10 {
			t.Fatal("unbalanced ingress pairs")
		}
	}
	tails := make([]pressureTail, len(m.Peers))
	var children []*liveChild
	t.Cleanup(func() {
		for _, ch := range children {
			select {
			case <-ch.done:
			default:
				_ = ch.cmd.Process.Signal(os.Interrupt)
			}
		}
		for _, ch := range children {
			select {
			case <-ch.done:
			case <-time.After(8 * time.Second):
				_ = ch.cmd.Process.Kill()
				<-ch.done
			}
			if ch.err != nil || t.Failed() {
				content, _ := os.ReadFile(ch.logPath)
				if len(content) > 4500 {
					content = content[len(content)-4500:]
				}
				t.Logf("%s: %s", filepath.Base(ch.logPath), content)
			}
		}
	})
	for i, peer := range m.Peers {
		tails[i].path = filepath.Join(out, peer.ID+".jsonl")
		children = append(children, startLiveChild(t, dir, i, 0, NodeOptions{DirectGossipDelay: time.Duration(p.Links.PeerMS) * time.Millisecond, DirectTracePath: tails[i].path}))
	}
	setup, cancelSetup := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancelSetup()
	for _, peer := range m.Peers {
		liveEventually(t, setup, peer.ID+" ready", func() bool { s, e := peerState(setup, peer); return e == nil && s.Height >= 2 })
	}
	round, err := OpenRound(setup, m)
	if err != nil || round.Number != 1 {
		t.Fatalf("OPEN: %#v, %v", round, err)
	}
	for _, peer := range m.Peers {
		liveEventually(t, setup, peer.ID+" epoch 1", func() bool {
			s, e := peerState(setup, peer)
			return e == nil && s.Round != nil && s.Round.Number == round.Number
		})
	}
	getMetrics := func() []NodeTelemetry {
		values := make([]NodeTelemetry, len(m.Peers))
		var wg sync.WaitGroup
		errs := make([]error, len(m.Peers))
		for i, peer := range m.Peers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				errs[i] = pressureHTTP(ctx, http.MethodGet, peer.API+"/metrics", nil, &values[i])
			}()
		}
		wg.Wait()
		for _, e := range errs {
			if e != nil {
				t.Fatal(e)
			}
		}
		return values
	}
	before := getMetrics()
	start := time.Now()
	deadline := start.Add(180 * time.Second)
	lastHeight := round.OpenHeight + 600
	work, cancelWork := context.WithDeadline(context.Background(), deadline)
	defer cancelWork()
	var sends sync.WaitGroup
	for i, row := range p.Schedule {
		for j, node := range row.Entries {
			peer, _ := m.Peer(node)
			delay := time.Duration(p.Links.ClientMS[node]) * time.Millisecond
			target := start.Add(time.Duration(row.AtPPM) * time.Duration(seconds) * time.Microsecond)
			sends.Add(1)
			go func() {
				defer sends.Done()
				pressureSleep(work, time.Until(target))
				orders[i].Copies[j] = pressureSubmit(work, start, peer, delay, payloads[i])
			}()
		}
	}
	resultsByNode := map[string]map[string]float64{}
	for _, peer := range m.Peers {
		resultsByNode[peer.ID] = map[string]float64{}
	}
	var issues []string
	stopReason := ""
	heightSeen := round.OpenHeight
	nextHeightCheck := start.Add(time.Second)
	update := func(cutoff time.Time) {
		for i := range tails {
			events, e := tails[i].read()
			if e != nil {
				t.Fatal(e)
			}
			for _, ev := range events {
				if ev.Node != m.Peers[i].ID {
					t.Fatalf("trace identity mismatch: %s", ev.Node)
				}
				if ev.Unix > cutoff.UnixNano() || ev.Height > lastHeight {
					continue
				}
				at := float64(ev.Unix-start.UnixNano()) / 1e6
				if ev.Event == "certificate_ready" {
					if o := byID[ev.Order]; o != nil && (o.CertificateMS == nil || at < *o.CertificateMS) {
						v := at
						o.CertificateMS = &v
					}
					continue
				}
				if ev.Event != "lock_visible" && ev.Event != "result_visible" {
					continue
				}
				for j, id := range ev.IDs {
					o := byID[id]
					if o == nil {
						t.Fatalf("unknown traced packet %s", id)
					}
					if ev.Event == "lock_visible" {
						if o.LockMS == nil || at < *o.LockMS {
							v := at
							o.LockMS = &v
						}
						if o.Batch != 0 && (o.Batch != ev.Batch || o.Position != j+1) {
							t.Fatalf("inconsistent lock position %s", id)
						}
						o.Batch, o.Position = ev.Batch, j+1
						continue
					}
					if o.ResultMS == nil || at < *o.ResultMS {
						v := at
						o.ResultMS = &v
					}
					local := resultsByNode[ev.Node]
					if _, seen := local[id]; !seen {
						local[id] = at
					}
				}
			}
		}
	}
	for stopReason == "" {
		update(deadline)
		all := true
		for _, local := range resultsByNode {
			if len(local) != len(orders) {
				all = false
			}
		}
		switch {
		case all:
			stopReason = "all_five_finalized"
		case !time.Now().Before(deadline):
			stopReason = "180_seconds"
		case heightSeen >= lastHeight:
			stopReason = "600_heights"
		}
		if stopReason != "" {
			break
		}
		for _, ch := range children {
			select {
			case <-ch.done:
				stopReason = "validator_exit"
			default:
			}
		}
		if stopReason != "" {
			break
		}
		if time.Now().After(nextHeightCheck) {
			var status struct {
				Result struct {
					Sync struct {
						Height int64 `json:"latest_block_height,string"`
					} `json:"sync_info"`
				} `json:"result"`
			}
			check, cancel := context.WithTimeout(work, 400*time.Millisecond)
			e := pressureHTTP(check, http.MethodGet, m.Peers[0].RPC+"/status", nil, &status)
			cancel()
			if e == nil {
				heightSeen = status.Result.Sync.Height
			}
			nextHeightCheck = time.Now().Add(time.Second)
		}
		pressureSleep(work, 80*time.Millisecond)
	}
	cutoff := time.Now()
	if cutoff.After(deadline) {
		cutoff = deadline
	}
	cancelWork()
	sends.Wait()
	update(cutoff)
	after := getMetrics()
	save("metrics.json", map[string]any{"before": before, "after": after})
	httpCounts := map[string]*pressureCounts{"/submit": {}, "/direct-gossip": {}}
	for i, peer := range m.Peers {
		for path, counts := range httpCounts {
			counts.add(after[i].HTTP[path], before[i].HTTP[path])
		}
		got := after[i].HTTP["/submit"].Requests - before[i].HTTP["/submit"].Requests
		if got != int64(routes[peer.ID]) {
			issues = append(issues, fmt.Sprintf("%s server observed %d/%d submit requests", peer.ID, got, routes[peer.ID]))
		}
	}
	states := make([]State, len(m.Peers))
	stateErrs := make([]error, len(states))
	var fetches sync.WaitGroup
	for i, peer := range m.Peers {
		fetches.Add(1)
		go func() {
			defer fetches.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			stateErrs[i] = pressureHTTP(ctx, http.MethodGet, peer.API+"/state", nil, &states[i])
		}()
	}
	fetches.Wait()
	heights := map[string]int64{}
	digests := map[string]string{}
	agree := true
	for i, e := range stateErrs {
		if e != nil {
			issues = append(issues, m.Peers[i].ID+" final state: "+e.Error())
			agree = false
			continue
		}
		s := states[i]
		heights[m.Peers[i].ID] = s.Height
		s.Height = 0
		digest := Hash(&s)
		digests[m.Peers[i].ID] = digest
		if i > 0 && digest != digests[m.Peers[0].ID] {
			agree = false
		}
	}
	if err = pressureGzip(filepath.Join(out, "evidence.json.gz"), &states[0]); err != nil {
		t.Fatal(err)
	}
	auditErr := pressureEvidence(m, &states[0], byID)
	if auditErr != nil {
		issues = append(issues, "audit: "+auditErr.Error())
	}
	for _, r := range states[0].Results {
		if o := byRef[r.Order]; o != nil && o.ResultMS != nil {
			o.ResultStatus = r.Status
		}
	}
	clientAttempts, acks, certified, locked, outputs, fills, allOutputs := 0, 0, 0, 0, 0, 0, 0
	latencies := map[string][]float64{"send_to_certificate": nil, "send_to_lock": nil, "send_to_result": nil, "client_ack": nil, "send_to_all_results": nil}
	for i := range orders {
		o := &orders[i]
		o.SendMS = math.Inf(1)
		for _, c := range o.Copies {
			clientAttempts++
			o.SendMS = math.Min(o.SendMS, c.SendMS)
			if c.Accepted {
				acks++
				latencies["client_ack"] = append(latencies["client_ack"], c.ReturnedMS-c.SendMS)
			}
		}
		latest := -1.
		n := 0
		for _, node := range resultsByNode {
			if at, ok := node[o.PacketID]; ok {
				n++
				latest = math.Max(latest, at)
			}
		}
		if n == len(m.Peers) {
			allOutputs++
			o.AllResultsMS = &latest
		}
		if o.CertificateMS != nil {
			certified++
		}
		if o.LockMS != nil {
			locked++
		}
		if o.ResultMS != nil {
			outputs++
		}
		if o.ResultStatus == "filled" {
			fills++
		}
		for name, at := range map[string]*float64{"send_to_certificate": o.CertificateMS, "send_to_lock": o.LockMS, "send_to_result": o.ResultMS, "send_to_all_results": o.AllResultsMS} {
			if at != nil {
				latencies[name] = append(latencies[name], *at-o.SendMS)
			}
		}
	}
	stats := map[string]any{}
	for k, v := range latencies {
		stats[k] = pressureStats(v)
	}
	nodeOutputs := map[string]int{}
	for node, v := range resultsByNode {
		nodeOutputs[node] = len(v)
	}
	complete := allOutputs == len(orders)
	if complete && (acks != clientAttempts || httpCounts["/submit"].Failures != 0) {
		issues = append(issues, "completed run contains a missing or failed ingress ACK")
	}
	if complete && (!agree || outputs != len(states[0].Results) || certified != len(orders) || locked != len(orders)) {
		issues = append(issues, "completed-run trace/state agreement failed")
	}
	if stopReason == "validator_exit" {
		issues = append(issues, "validator process exited during measurement")
	}
	save("orders.json", orders)
	save("summary.json", map[string]any{"schema": 1, "run": run, "profile": p.Name, "emission_seconds": seconds, "start_unix_nano": start.UnixNano(), "open_height": round.OpenHeight, "last_observed_height": heightSeen, "observed_elapsed_ms": pressureMS(cutoff.Sub(start)), "stop_reason": stopReason, "order_count": len(orders), "client_attempts": clientAttempts, "client_acks": acks, "certified": certified, "locked": locked, "outputs": outputs, "fills": fills, "all_node_outputs": allOutputs, "outputs_by_node": nodeOutputs, "pending_all_nodes": len(orders) - allOutputs, "complete": complete, "state_agreement": agree, "audit_ok": auditErr == nil, "post_cutoff_state_heights": heights, "post_cutoff_state_digests": digests, "latencies_ms": stats, "http": httpCounts, "validation_issues": issues})
	t.Logf("run %s: %s, outputs %d/%d, ACKs %d/%d, %s", run, stopReason, allOutputs, len(orders), acks, clientAttempts, out)
	if len(issues) > 0 {
		t.Errorf("validation issues: %v", issues)
	}
}
