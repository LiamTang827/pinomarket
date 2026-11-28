package live

import (
	"context"
	"errors"
	"fmt"
)

// DirectSubmission records which single ingress accepted the ciphertext.
// The client never gathers observation records or admission signatures.
type DirectSubmission struct {
	Accepted  bool   `json:"accepted"`
	EntryNode string `json:"entry_node"`
	Packet    Packet `json:"packet"`
}

func directSubmissionPeer(m Manifest, p Packet, peerID string) (Peer, error) {
	if !m.Policy.DirectBatch {
		return Peer{}, errors.New("single-entry submission requires direct batch mode")
	}
	if err := p.ValidateAdmission(m); err != nil {
		return Peer{}, err
	}
	peer, ok := m.Peer(peerID)
	if !ok {
		return Peer{}, fmt.Errorf("select one configured entry node with -entry (got %q)", peerID)
	}
	return peer, nil
}

func SubmitPacketTo(ctx context.Context, m Manifest, p Packet, peerID string) (DirectSubmission, error) {
	peer, err := directSubmissionPeer(m, p, peerID)
	if err != nil {
		return DirectSubmission{}, err
	}
	return submitToEntry(ctx, p, peer)
}

func submitToEntry(ctx context.Context, p Packet, peer Peer) (DirectSubmission, error) {
	var ack struct {
		Accepted bool `json:"accepted"`
	}
	if err := RequestJSON(ctx, "POST", peer.API+"/submit", p, &ack); err != nil {
		return DirectSubmission{}, err
	}
	if !ack.Accepted {
		return DirectSubmission{}, errors.New("entry node did not acknowledge the ciphertext")
	}
	return DirectSubmission{Accepted: true, EntryNode: peer.ID, Packet: p}, nil
}
