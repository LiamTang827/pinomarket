package live

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/LiamTang827/pinomarket/protocol"
	"github.com/LiamTang827/pinomarket/threshold"
)

// Set PINOCCHIO_LIVE_INTEGRATION=1 to start five actual CometBFT validators.
// Each encrypted order is delivered to exactly one client-facing ingress.
// Every other receipt and signature must arrive through the node protocol.
func TestDirectNetworkSingleIngressPerOrder(t *testing.T) {
	if os.Getenv("PINOCCHIO_LIVE_INTEGRATION") != "1" {
		t.Skip("set PINOCCHIO_LIVE_INTEGRATION=1 to run five real OS validator processes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	dir := t.TempDir()
	m, err := InitNetwork(dir, InitOptions{
		Nodes: 5, Threshold: 3, QueueCapacity: 30, ServiceCapacity: 10, DirectBatch: true,
		Ingress: IngressSoftware, Ordering: OrderingIdentity,
		BasePort: 41656, APIPort: 42600, WindowBlocks: 600, BlockInterval: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	for i := range m.Peers {
		child := startLiveChild(t, dir, i, 0, NodeOptions{})
		t.Cleanup(func() {
			if t.Failed() {
				content, _ := os.ReadFile(child.logPath)
				if len(content) > 2000 {
					content = content[len(content)-2000:]
				}
				t.Logf("validator log %s: %s", filepath.Base(child.logPath), content)
			}
			stopLiveChild(t, child)
		})
	}
	for _, peer := range m.Peers {
		liveEventually(t, ctx, peer.ID+" ready", func() bool {
			state, err := peerState(ctx, peer)
			return err == nil && state.Height >= 2
		})
	}
	round, err := OpenRound(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range m.Peers {
		liveEventually(t, ctx, peer.ID+" admission open", func() bool {
			s, err := peerState(ctx, peer)
			return err == nil && s.Round != nil && s.Round.Number == round.Number
		})
	}

	var wallet []byte
	if err := ReadJSON(filepath.Join(dir, "wallets", "alice.json"), &wallet); err != nil {
		t.Fatal(err)
	}
	// Use an uneven distribution so a swapped route cannot look right merely
	// because the total was ten. The recipients of the first two orders differ.
	entry := []int{0, 3, 0, 4, 2, 0, 1, 4, 3, 0}
	expectedSubmits := make([]int64, len(m.Peers))
	want := make(map[string]Packet)
	for i, index := range entry {
		if i == len(entry)-1 {
			for _, member := range m.Peers {
				state, err := peerState(ctx, member)
				if err != nil {
					t.Fatal(err)
				}
				if state.Height >= round.CloseHeight || state.Active != nil || len(state.Openings) != 0 || len(state.Registrations) != 0 {
					t.Fatalf("%s: nine client deliveries must not lock or open before cutoff", member.ID)
				}
			}
		}
		order := protocol.Order{Owner: "alice", Nonce: i + 1, Kind: "buy", Listing: "yes-1", Quantity: 1, Limit: 60}
		packet, err := NewPacket(m, round.Number, order, ed25519.PrivateKey(wallet))
		if err != nil {
			t.Fatal(err)
		}
		peer := m.Peers[index]
		ack, err := SubmitPacketTo(ctx, m, packet, peer.ID)
		if err != nil || !ack.Accepted || ack.EntryNode != peer.ID {
			t.Fatalf("order %d single submission to %s: accepted=%v entry=%s err=%v", i+1, peer.ID, ack.Accepted, ack.EntryNode, err)
		}
		expectedSubmits[index]++
		want[packet.ID()] = packet
	}

	var canonicalLock, canonicalResults string
	for i, peer := range m.Peers {
		var s *State
		liveEventually(t, ctx, fmt.Sprintf("%s finalized ten routed orders", peer.ID), func() bool {
			var err error
			s, err = peerState(ctx, peer)
			return err == nil && s.Active == nil && len(s.Results) >= len(entry)
		})
		if len(s.Services) != 1 || len(s.Registrations) != 1 || len(s.Results) != len(entry) || len(s.Openings) != len(entry) {
			t.Fatalf("%s: expected one lock with ten results, got services=%d registrations=%d results=%d openings=%d",
				peer.ID, len(s.Services), len(s.Registrations), len(s.Results), len(s.Openings))
		}
		lock := s.Services[0]
		if lock.Height >= round.CloseHeight || len(lock.Items) != len(entry) || len(lock.Shares) != len(entry) {
			t.Fatalf("%s expected a full batch before fallback, got height=%d cutoff=%d slots=%d shareslots=%d", peer.ID, lock.Height, round.CloseHeight, len(lock.Items), len(lock.Shares))
		}
		if i == 0 {
			canonicalLock, canonicalResults = Hash(lock), Hash(s.Results)
			verifyRoutedBatchEvidence(t, m, s.Registrations[0], lock)
		} else if Hash(lock) != canonicalLock || Hash(s.Results) != canonicalResults {
			t.Fatalf("%s finalized a different lock or output", peer.ID)
		}
		seen := make(map[string]bool)
		for j, id := range lock.Items {
			p, ok := want[id]
			if !ok || seen[id] || s.Openings[j].ID != id || s.Results[j].Order != p.Ref() || s.Results[j].Status != "filled" {
				t.Fatalf("%s lock position %d does not match a unique routed order: %s", peer.ID, j, id)
			}
			seen[id] = true
			members := make(map[int]bool)
			for _, share := range lock.Shares[id] {
				if share.Index < 0 || share.Index >= len(m.Peers) || members[share.Index] {
					t.Fatalf("invalid share member for packet %s", id)
				}
				if err := threshold.VerifyDecryptionShare(m.Crypto, p.Wrapped, share); err != nil {
					t.Fatal(err)
				}
				members[share.Index] = true
			}
			if len(members) < m.Policy.Threshold {
				t.Fatalf("not enough valid decryption members for %s", id)
			}
		}
		var telemetry NodeTelemetry
		if err := RequestJSON(ctx, "GET", peer.API+"/metrics", nil, &telemetry); err != nil {
			t.Fatal(err)
		}
		submit := telemetry.HTTP["/submit"]
		if submit.Requests != expectedSubmits[i] || submit.Failures != 0 {
			t.Fatalf("%s /submit saw %d requests (%d failures), expected %d client deliveries", peer.ID, submit.Requests, submit.Failures, expectedSubmits[i])
		}
		t.Logf("%s client deliveries=%d, finalized lock %s with %d distinct orders", peer.ID, submit.Requests, lock.ID, len(seen))
	}
}

// Recompute the expected honest-node timestamp order directly from the evidence.
// This test does not assume that the order of client HTTP calls equals consensus order.
func verifyRoutedBatchEvidence(t *testing.T, m Manifest, reg Registration, lock Lock) {
	t.Helper()
	if len(reg.DirectCertificates) != len(lock.Items) {
		t.Fatal("missing per-order certificate evidence")
	}
	var lastTime int64
	var lastID string
	for i, cert := range reg.DirectCertificates {
		id := cert.Packet.ID()
		if id != lock.Items[i] {
			t.Fatalf("certificate %d does not bind the corresponding lock position", i)
		}
		signers := make(map[string]bool)
		times := make(map[string]int64)
		for _, p := range cert.Promises {
			if err := p.Validate(m); err != nil || !p.matches(cert.Packet) || signers[p.Node] {
				t.Fatalf("invalid or duplicate signature in certificate %s: %v", id, err)
			}
			signers[p.Node] = true
			for _, obs := range p.DirectObservations {
				if err := obs.Validate(m); err != nil || obs.ID != id {
					t.Fatalf("invalid entrance evidence for %s: %v", id, err)
				}
				if prev, ok := times[obs.Node]; ok && prev != obs.ReceivedUnixNano {
					t.Fatalf("honest entry signed two first-arrival times for %s", id)
				}
				times[obs.Node] = obs.ReceivedUnixNano
			}
		}
		if len(signers) < m.Policy.Quorum || len(times) < m.Policy.Quorum {
			t.Fatalf("order %s from one client submission missing node-generated four-signature certificate", id)
		}
		var sortedTimes []int64
		for _, ts := range times {
			sortedTimes = append(sortedTimes, ts)
		}
		slices.Sort(sortedTimes)
		score := sortedTimes[m.Policy.Faults]
		if i > 0 && (score < lastTime || score == lastTime && id <= lastID) {
			t.Fatalf("batch does not follow certified arrival evidence for %s", id)
		}
		lastTime, lastID = score, id
	}
}
