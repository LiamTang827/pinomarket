package live

import (
	"context"
	"sort"
	"time"
)

// startDirectPropagation runs separately from consensus submissions. A slow
// peer cannot hold up share release while this node retries an observation.
func (n *liveNode) startDirectPropagation(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n.sendDirectObservations(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (n *liveNode) directCandidate(s *State) *DirectCandidate {
	if s.Round == nil || s.Active != nil {
		return nil
	}
	// Copy the immutable signed receipts under the journal mutex. Verification
	// of a complete certificate must not block incoming network messages.
	n.mu.Lock()
	if n.ingressFailure != nil {
		n.mu.Unlock()
		return nil
	}
	receipts := make([]Gossip, 0)
	for _, g := range n.journal.Receipts {
		if g.Promise.Round == s.Round.Number && s.Used[g.Packet.Ref()] == "" {
			receipts = append(receipts, g)
		}
	}
	n.mu.Unlock()
	return candidateFromReceipts(n.cfg.Manifest, s, receipts)
}

func candidateFromReceipts(m Manifest, s *State, receipts []Gossip) *DirectCandidate {
	if s.Round == nil || s.Active != nil {
		return nil
	}
	// The journal has already authenticated each receipt. A signer sending
	// two different receipts for one packet supplies no vote for this build.
	type votes struct {
		packet Packet
		byNode map[string]Promise
	}
	orders := make(map[string]votes)
	for _, g := range receipts {
		if g.Promise.Round != s.Round.Number || s.Used[g.Packet.Ref()] != "" {
			continue
		}
		id := g.Promise.ID
		v, ok := orders[id]
		if !ok {
			v = votes{packet: g.Packet, byNode: make(map[string]Promise)}
			orders[id] = v
		}
		signer := g.Promise.Node
		if previous, seen := v.byNode[signer]; seen {
			if previous.Node != "" && Hash(previous) != Hash(g.Promise) {
				v.byNode[signer] = Promise{}
			}
			continue
		}
		v.byNode[signer] = g.Promise
	}

	type ranked struct {
		item  DirectCertificate
		id    string
		score int64
	}
	ready := make([]ranked, 0)
	for id, v := range orders {
		signers := make([]string, 0, len(v.byNode))
		for signer, p := range v.byNode {
			if p.Node != "" {
				signers = append(signers, signer)
			}
		}
		if len(signers) < m.Policy.Quorum {
			continue
		}
		sort.Strings(signers)
		cert := DirectCertificate{Packet: v.packet, Promises: make([]Promise, 0, m.Policy.Quorum)}
		for _, signer := range signers[:m.Policy.Quorum] {
			cert.Promises = append(cert.Promises, v.byNode[signer])
		}
		score, err := directCertificateScore(m, cert)
		if err == nil {
			ready = append(ready, ranked{item: cert, id: id, score: score})
		}
	}
	sort.Slice(ready, func(i, j int) bool {
		if ready[i].score == ready[j].score {
			return ready[i].id < ready[j].id
		}
		return ready[i].score < ready[j].score
	})

	candidate := DirectCandidate{Round: s.Round.Number, Number: len(s.Services) + 1}
	used := make(map[string]bool)
	for _, entry := range ready {
		ref := entry.item.Packet.Ref()
		if used[ref] {
			continue
		}
		used[ref] = true
		candidate.Items = append(candidate.Items, entry.item)
		if len(candidate.Items) == m.Policy.ServiceCapacity {
			return &candidate
		}
	}
	if len(candidate.Items) > 0 && s.Height >= s.Round.CloseHeight {
		return &candidate
	}
	return nil
}
