package live

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Direct orders are initially known only to the recipient selected by the
// client. Each other ingress records its own time when the packet reaches it.
type directOrder struct {
	Packet        Packet                   `json:"packet"`
	Observations  map[string]IngressRecord `json:"observations"`
	PromiseHashes map[string]string        `json:"promise_hashes"`
}

type directMessage struct {
	Packet      Packet         `json:"packet"`
	Observation *IngressRecord `json:"observation,omitempty"`
	Promise     *Promise       `json:"promise,omitempty"`
}

func validateDirectObservations(m Manifest, round int, id string, records []IngressRecord) error {
	if len(records) < m.Policy.Quorum || len(records) > len(m.Peers) {
		return errors.New("wrong number of observations for direct admission")
	}
	for i, r := range records {
		if err := r.Validate(m); err != nil {
			return err
		}
		if r.Round != round || r.ID != id || (i > 0 && records[i-1].Node >= r.Node) {
			return errors.New("observations must bind the order and have unique, sorted member names")
		}
	}
	return nil
}

func (n *liveNode) validateDirectJournal() error {
	if len(n.journal.Rounds) != 0 || len(n.journal.Lists) != 0 {
		return errors.New("legacy admission history in direct journal")
	}
	rounds := map[int][]IngressRecord{}
	localRefs := map[int]map[string]bool{}
	referenced := map[string]bool{}
	for id, order := range n.journal.Direct {
		if order == nil || order.Packet.ID() != id || order.Packet.ValidateAdmission(n.cfg.Manifest) != nil {
			return errors.New("invalid direct journal packet")
		}
		for name, record := range order.Observations {
			if record.ID != id || record.Round != order.Packet.Header.Round || record.Node != name || record.Validate(n.cfg.Manifest) != nil {
				return errors.New("invalid direct journal observation")
			}
		}
		own, ok := order.Observations[n.peer.ID]
		if !ok {
			return errors.New("missing local observation in direct journal")
		}
		rounds[own.Round] = append(rounds[own.Round], own)
		if localRefs[own.Round] == nil {
			localRefs[own.Round] = map[string]bool{}
		}
		if localRefs[own.Round][order.Packet.Ref()] {
			return errors.New("conflicting command in direct journal")
		}
		localRefs[own.Round][order.Packet.Ref()] = true
		if order.PromiseHashes == nil {
			order.PromiseHashes = map[string]string{}
		}
		for node, key := range order.PromiseHashes {
			g, ok := n.journal.Receipts[key]
			if !ok || g.Promise.Node != node || g.Promise.ID != id || g.Promise.Round != own.Round || Hash(g.Promise) != key || n.validateGossip(g) != nil {
				return errors.New("invalid direct journal promise")
			}
			if node == n.peer.ID {
				for _, r := range g.Promise.DirectObservations {
					accepted, ok := order.Observations[r.Node]
					if !ok || Hash(accepted) != Hash(r) {
						return errors.New("local promise uses an unknown observation")
					}
				}
			}
			referenced[key] = true
		}
	}
	for round, records := range rounds {
		if _, err := ValidateIngressRecords(n.cfg.Manifest, n.peer.ID, round, records); err != nil {
			return err
		}
	}
	if len(referenced) != len(n.journal.Receipts) {
		return errors.New("unreferenced receipt in direct journal")
	}
	return nil
}

// The caller has verified the user's envelope. Peer messages additionally
// authenticate each forwarded statement before changing the local journal.
func (n *liveNode) receiveDirect(msg directMessage, fromClient bool) error {
	m := n.cfg.Manifest
	if !m.Policy.DirectBatch || n.options.Refuse {
		return errors.New("direct ingress is unavailable")
	}
	p := msg.Packet
	id := p.ID()
	round := p.Header.Round
	if !fromClient {
		if msg.Observation == nil {
			return errors.New("peer message has no signed observation")
		}
		r := *msg.Observation
		if r.ID != id || r.Round != round || r.Validate(m) != nil {
			return errors.New("invalid forwarded observation")
		}
		if msg.Promise != nil && (msg.Promise.Node != r.Node || !msg.Promise.matches(p) || msg.Promise.Validate(m) != nil) {
			return errors.New("invalid forwarded admission promise")
		}
	}
	n.machine.mu.RLock()
	defer n.machine.mu.RUnlock()
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ingressFailure != nil {
		return n.ingressFailure
	}
	s := n.machine.state
	if s.Round == nil || s.Round.Number != round {
		return errors.New("direct packet outside the open epoch")
	}
	if used := s.Used[p.Ref()]; used != "" {
		if used == id {
			return nil
		}
		return errors.New("owner nonce already locked")
	}
	if n.journal.Direct == nil {
		n.journal.Direct = map[string]*directOrder{}
	}
	if n.journal.Receipts == nil {
		n.journal.Receipts = map[string]Gossip{}
	}
	order := n.journal.Direct[id]
	changed := false
	if order == nil {
		var last IngressRecord
		for _, v := range n.journal.Direct {
			if v.Packet.Header.Round != round {
				continue
			}
			if v.Packet.Ref() == p.Ref() {
				return errors.New("conflicting packet for owner nonce")
			}
			r := v.Observations[n.peer.ID]
			if r.Sequence > last.Sequence {
				last = r
			}
		}
		now := time.Now().UnixNano()
		prev := ""
		if last.Sequence > 0 {
			if now < last.ReceivedUnixNano {
				return errors.New("software ingress clock moved backwards")
			}
			prev = Hash(last)
		}
		local := NewIngressRecord(m, n.peer.ID, round, id, last.Sequence+1, now, prev, ed25519.PrivateKey(n.cfg.IngressPrivate))
		order = &directOrder{Packet: p, Observations: map[string]IngressRecord{n.peer.ID: local}, PromiseHashes: map[string]string{}}
		changed = true
	}
	promiseCount := len(order.PromiseHashes)
	if incoming := msg.Observation; incoming != nil {
		if old, ok := order.Observations[incoming.Node]; ok && Hash(old) != Hash(*incoming) {
			return errors.New("conflicting observation from same member")
		}
		if _, ok := order.Observations[incoming.Node]; !ok {
			order.Observations[incoming.Node] = *incoming
			changed = true
		}
	}
	n.journal.Direct[id] = order
	if promise := msg.Promise; promise != nil && order.PromiseHashes[promise.Node] == "" {
		key := Hash(*promise)
		order.PromiseHashes[promise.Node] = key
		n.journal.Receipts[key] = Gossip{Packet: p, Promise: *promise}
		changed = true
	}
	if order.PromiseHashes[n.peer.ID] == "" && len(order.Observations) >= m.Policy.Quorum {
		obs := make([]IngressRecord, 0, len(order.Observations))
		for _, r := range order.Observations {
			obs = append(obs, r)
		}
		sort.Slice(obs, func(i, j int) bool { return obs[i].Node < obs[j].Node })
		promise := Promise{Context: m.Context, Node: n.peer.ID, Round: round, ID: id, DirectObservations: obs}
		promise.Signature = Sign(n.private, promise.body())
		key := Hash(promise)
		order.PromiseHashes[n.peer.ID] = key
		n.journal.Receipts[key] = Gossip{Packet: p, Promise: promise}
		changed = true
	}
	if changed {
		if err := AtomicJSON(n.journalPath, n.journal); err != nil {
			n.ingressFailure = fmt.Errorf("persist direct admission: %w", err)
			return n.ingressFailure
		}
		if n.directTrace != nil && promiseCount < m.Policy.Quorum && len(order.PromiseHashes) >= m.Policy.Quorum {
			n.directTrace.record(directTraceEvent{Event: "certificate_ready", OrderID: id})
		}
	}
	return nil
}

const directGossipLimit = 12

func (n *liveNode) directGossip(w http.ResponseWriter, r *http.Request) {
	if delay := n.options.DirectGossipDelay; delay > 0 {
		if !waitDirectGossip(r.Context(), delay) {
			return
		}
		w = &directReplyDelay{ResponseWriter: w, ctx: r.Context(), delay: delay}
	}
	if !method(w, r, http.MethodPost) {
		return
	}
	var messages []directMessage
	if err := readJSON(w, r, &messages); err != nil {
		sendError(w, http.StatusBadRequest, err)
		return
	}
	if len(messages) == 0 || len(messages) > directGossipLimit {
		sendError(w, http.StatusBadRequest, errors.New("invalid number of forwarded packets"))
		return
	}
	ack := make([]bool, len(messages))
	for i, msg := range messages {
		if msg.Packet.ValidateAdmission(n.cfg.Manifest) == nil {
			ack[i] = n.receiveDirect(msg, false) == nil
		}
	}
	sendJSON(w, http.StatusOK, ack)
	n.telemetry.recordDirectGossip(messages, ack)
}

// A successful delivery suppresses retries to that particular peer. Attaching
// a new ADMIT advances the version and triggers a second delivery. A restart
// clears only this hint; authenticated messages in the journal are resent.
func (n *liveNode) sendDirectObservations(ctx context.Context) {
	s := n.machine.Snapshot()
	if s.Round == nil {
		return
	}
	var wg sync.WaitGroup
	for _, peer := range n.cfg.Manifest.Peers {
		if peer.ID == n.peer.ID {
			continue
		}
		wg.Add(1)
		go func(peer Peer) {
			defer wg.Done()
			n.sendDirectToPeer(ctx, s, peer)
		}(peer)
	}
	wg.Wait()
}

func (n *liveNode) sendDirectToPeer(ctx context.Context, s *State, peer Peer) {
	n.mu.Lock()
	if n.ingressFailure != nil {
		n.mu.Unlock()
		return
	}
	if n.directSent == nil {
		n.directSent = map[string]map[string]string{}
	}
	sent := n.directSent[peer.ID]
	if sent == nil {
		sent = map[string]string{}
		n.directSent[peer.ID] = sent
	}
	ids := make([]string, 0, len(n.journal.Direct))
	for id, order := range n.journal.Direct {
		if order.Packet.Header.Round == s.Round.Number && s.Used[order.Packet.Ref()] == "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if n.directCursor == nil {
		n.directCursor = map[string]string{}
	}
	cursor := n.directCursor[peer.ID]
	start := sort.Search(len(ids), func(i int) bool { return ids[i] > cursor })
	messages := make([]directMessage, 0, directGossipLimit)
	keys := make([]string, 0, directGossipLimit)
	versions := make([]string, 0, directGossipLimit)
	payloadBytes := 2 // JSON array brackets
	for k := 0; k < len(ids); k++ {
		id := ids[(start+k)%len(ids)]
		order := n.journal.Direct[id]
		obs := order.Observations[n.peer.ID]
		version := order.PromiseHashes[n.peer.ID]
		m := directMessage{Packet: order.Packet, Observation: &obs}
		if version == "" {
			version = "observation"
		} else {
			p := n.journal.Receipts[version].Promise
			m.Promise = &p
		}
		if sent[id] == version {
			continue
		}
		size := len(JSON(m))
		if len(messages) > 0 {
			size++
		}
		if payloadBytes+size > 1024*1024 {
			break
		}
		payloadBytes += size
		n.directCursor[peer.ID] = id
		messages = append(messages, m)
		keys = append(keys, id)
		versions = append(versions, version)
		if len(messages) == directGossipLimit {
			break
		}
	}
	n.mu.Unlock()
	if len(messages) == 0 {
		return
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, peer.API+"/direct-gossip", bytes.NewReader(JSON(messages)))
	if err != nil {
		return
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := n.httpClient.Do(request)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var ack []bool
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&ack) != nil || len(ack) != len(messages) {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, ok := range ack {
		if ok {
			sent[keys[i]] = versions[i]
		}
	}
}
