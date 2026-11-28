package live

import (
	"path/filepath"
	"testing"
)

func TestDirectForwardedObservationAndDurableQuorum(t *testing.T) {
	f, keys := softwareIngressFixture(t)
	f.manifest.Policy.DirectBatch = true
	f.manifest.Context = f.manifest.ContextID()
	s := NewState(f.manifest)
	s.Round = &Round{Number: 1, OpenHeight: 1, CloseHeight: 20}
	mk := func(index int, path string) *liveNode { return softwareIngressNode(t, f, keys, index, s, path) }
	a := mk(0, filepath.Join(t.TempDir(), "a.json"))
	path := filepath.Join(t.TempDir(), "b.json")
	b := mk(1, path)
	p := f.packet(t, 1, "alice", 11)
	id := p.ID()
	if err := a.receiveDirect(directMessage{Packet: p}, true); err != nil {
		t.Fatal(err)
	}
	fromA := a.journal.Direct[id].Observations[a.peer.ID]
	forward := directMessage{Packet: p, Observation: &fromA}
	if err := b.receiveDirect(forward, false); err != nil {
		t.Fatal(err)
	}
	entry := b.journal.Direct[id]
	own := entry.Observations[b.peer.ID]
	if own.Node != b.peer.ID || own.Sequence != 1 || own.ReceivedUnixNano < fromA.ReceivedUnixNano || Hash(own) == Hash(fromA) || len(entry.Observations) != 2 || len(b.journal.Receipts) != 0 {
		t.Fatal("forward must create a distinct local first receipt and wait for quorum")
	}
	if err := b.receiveDirect(forward, false); err != nil {
		t.Fatal(err)
	}
	name := f.manifest.Peers[2].ID
	third := NewIngressRecord(f.manifest, name, 1, id, 1, 97, "", keys[2])
	if err := b.receiveDirect(directMessage{Packet: p, Observation: &third}, false); err != nil {
		t.Fatal(err)
	}
	sig := entry.PromiseHashes[b.peer.ID]
	pr := b.journal.Receipts[sig].Promise
	if sig == "" || len(pr.DirectObservations) != 3 || pr.Validate(f.manifest) != nil {
		t.Fatal("missing valid own admission after third ingress")
	}
	b = mk(1, path)
	if err := b.receiveDirect(forward, false); err != nil {
		t.Fatal(err)
	}
	if Hash(own) != Hash(b.journal.Direct[id].Observations[b.peer.ID]) || len(b.journal.Receipts) != 1 || b.journal.Direct[id].PromiseHashes[b.peer.ID] != sig {
		t.Fatal("restart or duplicate changed first receipt or re-signed a promise")
	}
	bad := third
	bad.ReceivedUnixNano++
	if err := b.receiveDirect(directMessage{Packet: p, Observation: &bad}, false); err == nil {
		t.Fatal("accepted unsigned change to forwarded timestamp")
	}
}
