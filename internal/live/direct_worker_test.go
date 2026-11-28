package live

import (
	"reflect"
	"testing"
)

func TestDirectWorkerUsesLocalQuorumsAndKeepsWaitingOrder(t *testing.T) {
	f, keys := directFixture(t)
	first := directTestCertificate(t, f, keys, 11, 100)
	second := directTestCertificate(t, f, keys, 12, 200)
	third := directTestCertificate(t, f, keys, 13, 300)
	asGossip := func(c DirectCertificate) []Gossip {
		var out []Gossip
		for _, p := range c.Promises {
			out = append(out, Gossip{Packet: c.Packet, Promise: p})
		}
		return out
	}
	s := f.mustApply(t, NewState(f.manifest), 0, "open", nil, 1)
	receipts := append(asGossip(third), asGossip(second)...)
	firstVotes := asGossip(first)
	// Repeating one valid signer's vote must not count as a new signer.
	missing := append(append([]Gossip{}, firstVotes[:f.manifest.Policy.Quorum-1]...), firstVotes[0])
	receipts = append(receipts, missing...)
	c := candidateFromReceipts(f.manifest, s, receipts)
	if c == nil || len(c.Items) != 2 || c.Items[0].Packet.ID() != second.Packet.ID() || c.Items[1].Packet.ID() != third.Packet.ID() {
		t.Fatal("candidate used an order without enough distinct signers")
	}
	receipts = append(receipts, firstVotes...)
	c = candidateFromReceipts(f.manifest, s, receipts)
	if c == nil || len(c.Items) != 2 || c.Items[0].Packet.ID() != first.Packet.ID() || c.Items[1].Packet.ID() != second.Packet.ID() {
		t.Fatal("full candidate should immediately use the earliest locally certified orders")
	}
	for left, right := 0, len(receipts)-1; left < right; left, right = left+1, right-1 {
		receipts[left], receipts[right] = receipts[right], receipts[left]
	}
	if rebuilt := candidateFromReceipts(f.manifest, s, receipts); !reflect.DeepEqual(c, rebuilt) {
		t.Fatal("iteration order changed the signed candidate")
	}
	s = f.mustApply(t, s, 0, "direct_lock", *c, 2)
	if candidateFromReceipts(f.manifest, s, receipts) != nil {
		t.Fatal("proposed a second lock while the first was active")
	}
	// Model a completed first service; its used refs stay reserved forever.
	s.Services = append(s.Services, *s.Active)
	s.Active = nil
	s.Queue = nil
	s.Height = s.Round.CloseHeight - 1
	if candidateFromReceipts(f.manifest, s, receipts) != nil {
		t.Fatal("partial candidate before deadline")
	}
	s.Height = s.Round.CloseHeight
	c = candidateFromReceipts(f.manifest, s, receipts)
	if c == nil || c.Number != 2 || len(c.Items) != 1 || c.Items[0].Packet.ID() != third.Packet.ID() {
		t.Fatal("expected only the remaining encrypted order at the partial-batch deadline")
	}
}
