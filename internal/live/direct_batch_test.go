package live

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func directFixture(t *testing.T) (liveTestFixture, []ed25519.PrivateKey) {
	t.Helper()
	return directFixtureForSize(t, 4, 2)
}

func directFixtureForSize(t *testing.T, nodes, capacity int) (liveTestFixture, []ed25519.PrivateKey) {
	t.Helper()
	f := newLiveTestFixtureWithPolicy(t, Policy{Nodes: nodes, Faults: 1, Quorum: nodes - 1, Threshold: 3, QueueCapacity: nodes * 2, ServiceCapacity: capacity, WindowBlocks: 3})
	f.manifest.Policy.DirectBatch = true
	f.manifest.Policy.Ingress = IngressSoftware
	f.manifest.Policy.Ordering = OrderingIngressRank
	keys := make([]ed25519.PrivateKey, nodes)
	for i := range keys {
		public, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		keys[i] = key
		f.manifest.Peers[i].IngressKey = public
	}
	f.manifest.Context = f.manifest.ContextID()
	if err := f.manifest.Validate(); err != nil {
		t.Fatal(err)
	}
	return f, keys
}

func directTestCertificate(t *testing.T, f liveTestFixture, keys []ed25519.PrivateKey, nonce int, base int64) DirectCertificate {
	t.Helper()
	m := f.manifest
	p := f.packet(t, 1, "alice", nonce)
	obs := make([]IngressRecord, m.Policy.Quorum)
	for i := range obs {
		obs[i] = NewIngressRecord(m, m.Peers[i].ID, 1, p.ID(), 1, base+int64(i), "", keys[i])
	}
	promises := make([]Promise, m.Policy.Quorum)
	for i := range promises {
		promises[i] = NewPromise(m, m.Peers[i].ID, 1, p.ID(), f.nodes[i])
		promises[i].DirectObservations = append([]IngressRecord(nil), obs...)
		promises[i].Signature = Sign(f.nodes[i], promises[i].body())
	}
	return DirectCertificate{Packet: p, Promises: promises}
}

func TestDirectCertificateDistinctSignersAndTimingUnion(t *testing.T) {
	f, keys := directFixture(t)
	c := directTestCertificate(t, f, keys, 0, 100)
	score, err := directCertificateScore(f.manifest, c)
	if err != nil || score != 101 {
		t.Fatalf("rank score %d: %v", score, err)
	}
	// A different honest signer's valid bundle contains a fourth entrance
	// observation. Pooling all bundles changes the second smallest value.
	obs := NewIngressRecord(f.manifest, f.manifest.Peers[3].ID, 1, c.Packet.ID(), 1, 75, "", keys[3])
	c.Promises[0].DirectObservations = append(c.Promises[0].DirectObservations, obs)
	c.Promises[0].Signature = Sign(f.nodes[0], c.Promises[0].body())
	if score, err := directCertificateScore(f.manifest, c); err != nil || score != 100 {
		t.Fatalf("union score %d: %v", score, err)
	}
	// One ingress equivocates across bundles. Its earliest signed time counts once.
	p := &c.Promises[1]
	p.DirectObservations[2] = NewIngressRecord(f.manifest, f.manifest.Peers[2].ID, 1, c.Packet.ID(), 1, 60, "", keys[2])
	p.Signature = Sign(f.nodes[1], p.body())
	if score, err := directCertificateScore(f.manifest, c); err != nil || score != 75 {
		t.Fatalf("conflicting observations score %d: %v", score, err)
	}
	c.Promises[2] = c.Promises[1]
	if _, err := directCertificateScore(f.manifest, c); err == nil {
		t.Fatal("duplicate admission signer counted twice")
	}
}

func TestDirectCandidateFirstValidWinsAndShortBatchRetry(t *testing.T) {
	f, keys := directFixture(t)
	m := f.manifest
	s := f.mustApply(t, NewState(m), 0, "open", nil, 1)
	a := directTestCertificate(t, f, keys, 0, 100)
	b := directTestCertificate(t, f, keys, 1, 120)
	c := directTestCertificate(t, f, keys, 2, 135)
	small := DirectCandidate{Round: 1, Number: 1, Items: []DirectCertificate{a}}
	f.reject(t, s, f.tx(0, "direct_lock", small), 2)
	wrong := DirectCandidate{Round: 1, Number: 1, Items: []DirectCertificate{b, a}}
	f.reject(t, s, f.tx(0, "direct_lock", wrong), 2)
	duplicate := DirectCandidate{Round: 1, Number: 1, Items: []DirectCertificate{a, a}}
	f.reject(t, s, f.tx(0, "direct_lock", duplicate), 2)
	nonceConflict := directTestCertificate(t, f, keys, 0, 110)
	duplicate.Items = []DirectCertificate{a, nonceConflict}
	f.reject(t, s, f.tx(0, "direct_lock", duplicate), 2)

	first := DirectCandidate{Round: 1, Number: 1, Items: []DirectCertificate{a, b}}
	second := DirectCandidate{Round: 1, Number: 1, Items: []DirectCertificate{b, c}}
	s = f.mustApply(t, s, 0, "direct_lock", first, 2)
	f.reject(t, s, f.tx(1, "direct_lock", second), 2)
	if len(s.Orders) != 2 || s.Used[c.Packet.Ref()] != "" || s.Active.Items[0] != a.Packet.ID() {
		t.Fatal("losing candidate overwrote the winning batch")
	}
	f.reject(t, s, f.tx(0, "shares", f.batch(t, s, 0)), 2)
	for i := 0; i < m.Policy.Threshold; i++ {
		s = f.mustApply(t, s, i, "shares", f.batch(t, s, i), 3)
	}
	s = f.mustApply(t, s, 0, "execute", nil, 4)
	if err := AuditState(m, s); err != nil {
		t.Fatalf("auditing completed direct batch: %v", err)
	}
	if s.Round.CloseHeight != 4+m.Policy.WindowBlocks || len(s.Services) != 1 {
		t.Fatal("next short batch deadline was not rearmed")
	}
	f.reject(t, s, f.tx(1, "direct_lock", second), s.Round.CloseHeight)
	second.Number = 2
	f.reject(t, s, f.tx(1, "direct_lock", second), s.Round.CloseHeight)
	second.Items = []DirectCertificate{c}
	f.reject(t, s, f.tx(1, "direct_lock", second), s.Round.CloseHeight-1)
	f.reject(t, s, f.command(s, 1, "open", nil), s.Round.CloseHeight)
	s = f.mustApply(t, s, 1, "direct_lock", second, s.Round.CloseHeight)
	if len(s.Orders) != 3 || s.Active.Items[0] != c.Packet.ID() {
		t.Fatal("losing-only certificate did not remain eligible")
	}
	if err := AuditState(m, s); err != nil {
		t.Fatalf("auditing short direct batch: %v", err)
	}
}

// Exercise the same FinalizeBlock/Commit boundary that delivers conflicting
// transactions to the application when both were valid during CheckTx.
func TestDirectCompetingTenOrderPackages(t *testing.T) {
	f, keys := directFixtureForSize(t, 5, 10)
	m := f.manifest
	certs := make([]DirectCertificate, 11)
	for i := range certs {
		certs[i] = directTestCertificate(t, f, keys, i+1, int64(100*i+1))
	}
	a := JSON(f.tx(0, "direct_lock", DirectCandidate{Round: 1, Number: 1, Items: certs[:10]}))
	b := JSON(f.tx(1, "direct_lock", DirectCandidate{Round: 1, Number: 1, Items: certs[1:]}))
	open := JSON(f.tx(0, "open", map[string]int{"round": 1}))
	for _, tc := range []struct {
		name            string
		first, second   []byte
		start, excluded int
	}{{"A first", a, b, 0, 10}, {"B first", b, a, 1, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			machine, err := NewMachine(m, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			result, _, err := machine.FinalizeBlock(1, [][]byte{open})
			if err != nil || len(result) != 1 || result[0].Code != 0 {
				t.Fatalf("open: %+v %v", result, err)
			}
			if err := machine.Commit(); err != nil {
				t.Fatal(err)
			}
			for _, raw := range [][]byte{a, b} {
				if err := machine.CheckTx(raw); err != nil {
					t.Fatal(err)
				}
			}
			result, _, err = machine.FinalizeBlock(2, [][]byte{tc.first, tc.second})
			if err != nil || len(result) != 2 || result[0].Code != 0 || result[1].Code == 0 {
				t.Fatalf("candidate results: %+v %v", result, err)
			}
			if machine.Snapshot().Active != nil {
				t.Fatal("released lock before commit")
			}
			if err := machine.Commit(); err != nil {
				t.Fatal(err)
			}
			state := machine.Snapshot()
			if state.Active == nil || len(state.Active.Items) != 10 || len(state.Registrations) != 1 || len(state.Used) != 10 {
				t.Fatal("expected one ten-order batch")
			}
			for j, id := range state.Active.Items {
				if id != certs[tc.start+j].Packet.ID() {
					t.Fatal("wrong winning candidate membership/order")
				}
			}
			if _, found := state.Orders[certs[tc.excluded].Packet.ID()]; found {
				t.Fatal("reserved losing-only order")
			}
		})
	}
}
