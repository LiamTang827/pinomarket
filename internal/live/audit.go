package live

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/LiamTang827/pinomarket/protocol"
	"github.com/LiamTang827/pinomarket/threshold"
	cmed "github.com/cometbft/cometbft/crypto/ed25519"
	rpchttp "github.com/cometbft/cometbft/rpc/client/http"
	cmtypes "github.com/cometbft/cometbft/types"
)

// AuditState independently verifies completed services and accounting, without
// any private keys. Comet commit verification is performed separately below.
func AuditState(m Manifest, s *State) error {
	if s == nil || s.Context != m.Context {
		return errors.New("state/context mismatch")
	}
	if err := m.Validate(); err != nil {
		return err
	}
	expectedQueue := []string{}
	lastHeight := int64(0)
	registered := map[string]bool{}
	refs := map[string]bool{}
	for _, r := range s.Registrations {
		if r.Height < lastHeight || len(r.Lists) != m.Policy.Quorum {
			return errors.New("invalid registration record")
		}
		lastHeight = r.Height
		nodes := map[string]bool{}
		for _, list := range r.Lists {
			if list.Round != r.Round || nodes[list.Node] {
				return errors.New("invalid selected list membership")
			}
			nodes[list.Node] = true
			if err := list.Validate(m, m.Policy.QueueCapacity); err != nil {
				return err
			}
		}
		if err := auditRegistrationOrder(m, r, refs, s.Orders); err != nil {
			return err
		}
		for _, id := range r.Items {
			p, ok := s.Orders[id]
			if !ok || p.ID() != id || p.Header.Round != r.Round || registered[id] || refs[p.Ref()] {
				return errors.New("invalid registered order")
			}
			if err := p.ValidateAdmission(m); err != nil {
				return err
			}
			registered[id] = true
			refs[p.Ref()] = true
			expectedQueue = append(expectedQueue, id)
		}
	}
	resultIndex := 0
	openingIndex := 0
	orders := []protocol.Order{}
	results := []protocol.Result{}
	for i, lock := range s.Services {
		if lock.Number != i+1 || len(lock.Items) == 0 || len(lock.Items) > m.Policy.ServiceCapacity || len(lock.Items) > len(expectedQueue) {
			return errors.New("invalid completed service")
		}
		expectedID := Hash(struct {
			Context string
			Number  int
			Items   []string
		}{m.Context, lock.Number, lock.Items})
		if lock.ID != expectedID {
			return errors.New("service ID mismatch")
		}
		for j, id := range lock.Items {
			if expectedQueue[j] != id || resultIndex >= len(s.Results) {
				return errors.New("service FIFO/result mismatch")
			}
			p := s.Orders[id]
			if len(lock.Shares[id]) < m.Policy.Threshold {
				return errors.New("missing threshold shares")
			}
			// Decrypt verifies share pairing and distinct indices, ciphertext integrity,
			// AES authentication and the client's inner authorization.
			shares := appendSharesSorted(lock.Shares[id])
			opened, err := OpenPacket(m, p, shares)
			result := s.Results[resultIndex]
			resultIndex++
			if err != nil {
				// A valid quorum may open a malformed payload. Bad or
				// duplicate decryption shares are a different audit failure.
				seenShares := map[int]bool{}
				for _, share := range shares {
					if seenShares[share.Index] {
						return errors.New("repeated decryption share")
					}
					if err := threshold.VerifyDecryptionShare(m.Crypto, p.Wrapped, share); err != nil {
						return fmt.Errorf("invalid recorded decryption share: %w", err)
					}
					seenShares[share.Index] = true
				}
				if result.Order != p.Ref() || result.Status != "invalid_encrypted_payload" || result.Filled != 0 || result.Cost != 0 {
					return errors.New("bad encrypted payload not recorded deterministically")
				}
				continue
			}
			if openingIndex >= len(s.Openings) || Hash(opened) != Hash(s.Openings[openingIndex]) {
				return errors.New("published opening mismatch")
			}
			openingIndex++
			if m.Policy.EVM {
				if result != (protocol.Result{Order: opened.Order.Ref(), Status: "awaiting_evm"}) {
					return errors.New("invalid EVM handoff result")
				}
				continue
			}
			orders = append(orders, opened.Order)
			results = append(results, result)
		}
		expectedQueue = expectedQueue[len(lock.Items):]
	}
	if resultIndex != len(s.Results) || openingIndex != len(s.Openings) || !equalStrings(expectedQueue, s.Queue) {
		return errors.New("extra results/openings or queue mismatch")
	}
	if err := protocol.AuditListing(orders, results, nil, s.Market, m.Policy.offer()); err != nil {
		return err
	}
	for _, e := range s.Evidence {
		if err := e.Validate(m); err != nil {
			return err
		}
	}
	return nil
}
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// AuditNetwork checks a signed CometBFT header authenticating a snapshot, then
// replays the real committed block log and matches the resulting application hash.
// Genesis validator keys and the manifest are externally supplied trust anchors.
func AuditNetwork(ctx context.Context, m Manifest) (map[string]any, error) {
	snapshot, proof, err := auditedNetworkSnapshot(ctx, m, "")
	if err != nil {
		return nil, err
	}
	signers := 0
	for _, sig := range proof.Commit.Signatures {
		if sig.BlockIDFlag == cmtypes.BlockIDFlagCommit {
			signers++
		}
	}
	return map[string]any{"height": snapshot.Height, "app_hash": Hash(snapshot), "commit_height": proof.Header.Height, "commit_signatures": signers, "registered": len(snapshot.Used), "processed": len(snapshot.Results), "services": len(snapshot.Services), "evidence": len(snapshot.Evidence), "market": snapshot.Market, "status": "real commit, block replay, threshold openings and independent accounting verified"}, nil
}

func auditedNetworkSnapshot(ctx context.Context, m Manifest, waitForPacket string) (*State, *cmtypes.SignedHeader, error) {
	if err := m.Validate(); err != nil {
		return nil, nil, err
	}
	client, snapshot, err := latestNetworkSnapshot(ctx, m)
	if waitForPacket != "" {
		// Poll only the cheap service-membership hint. Replay the block log and
		// verify signatures once, against the exact snapshot that passed it.
		for {
			if snapshot != nil {
				if lock, _, _ := completedOrderLocation(snapshot, waitForPacket); lock != nil {
					break
				}
			}
			select {
			case <-ctx.Done():
				if err != nil {
					return nil, nil, fmt.Errorf("no completed service observed for packet %s: %w (last query: %v)", waitForPacket, ctx.Err(), err)
				}
				return nil, nil, fmt.Errorf("no completed service observed for packet %s: %w", waitForPacket, ctx.Err())
			case <-time.After(250 * time.Millisecond):
			}
			client, snapshot, err = latestNetworkSnapshot(ctx, m)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	// Header H+1 contains the finalized application hash produced at height H.
	nextHeight := snapshot.Height + 1
	var proof *cmtypes.SignedHeader
	for {
		commit, e := client.Commit(ctx, &nextHeight)
		if e == nil && commit != nil {
			proof = &commit.SignedHeader
			break
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if err := verifySnapshotCommit(m, snapshot, proof); err != nil {
		return nil, nil, err
	}
	if err := AuditState(m, snapshot); err != nil {
		return nil, nil, err
	}
	replay := NewState(m)
	for height := int64(1); height <= snapshot.Height; height++ {
		block, err := client.Block(ctx, &height)
		if err != nil {
			return nil, nil, err
		}
		if block == nil || block.Block == nil || block.Block.Height != height {
			return nil, nil, fmt.Errorf("missing or wrong replay block at height %d", height)
		}
		for _, raw := range block.Block.Txs {
			tx, e := ParseTx(m, raw)
			next := replay.Clone()
			if e == nil {
				e = next.Apply(m, tx, height)
			}
			if e == nil {
				replay = next
			}
		}
		replay.Height = height
	}
	if Hash(replay) != Hash(snapshot) {
		return nil, nil, errors.New("committed block replay disagrees with state")
	}
	return snapshot, proof, nil
}

func latestNetworkSnapshot(ctx context.Context, m Manifest) (*rpchttp.HTTP, *State, error) {
	var client *rpchttp.HTTP
	var snapshot *State
	var last error
	for _, p := range m.Peers {
		c, e := rpchttp.New(p.RPC, "/websocket")
		if e != nil {
			last = e
			continue
		}
		query, e := c.ABCIQuery(ctx, "/state", nil)
		if e != nil {
			last = e
			continue
		}
		if query == nil || query.Response.Code != 0 {
			last = errors.New("validator state query failed")
			continue
		}
		var state State
		if e = json.Unmarshal(query.Response.Value, &state); e != nil {
			last = e
			continue
		}
		if state.Height < 1 || state.Height == math.MaxInt64 || state.Context != m.Context {
			last = errors.New("validator returned invalid snapshot height or network context")
			continue
		}
		// A restarted first peer may be healthy but still behind another peer.
		// Select the freshest responsive committed snapshot, then authenticate it
		// by replay and validator signatures below; height alone is not trusted.
		if snapshot == nil || state.Height > snapshot.Height {
			client = c
			snapshot = &state
		}
	}
	if client == nil {
		return nil, nil, fmt.Errorf("no responsive validator RPC: %v", last)
	}
	return client, snapshot, nil
}

// The caller supplies the trusted manifest. This protocol fixes its validator
// set at genesis, with equal voting power and no validator-set updates.
func verifySnapshotCommit(m Manifest, snapshot *State, proof *cmtypes.SignedHeader) error {
	if snapshot == nil || snapshot.Context != m.Context || snapshot.Height < 1 || snapshot.Height == math.MaxInt64 {
		return errors.New("invalid snapshot context or height")
	}
	if proof == nil || proof.Header == nil || proof.Commit == nil {
		return errors.New("missing finality header or commit")
	}
	// VoteSignBytes assumes a complete block ID and protobuf-encodable vote
	// times. Check both before asking CometBFT to encode untrusted signatures.
	if !proof.Commit.BlockID.IsComplete() || len(proof.Commit.Signatures) != len(m.Peers) {
		return errors.New("incomplete commit block ID or validator signature list")
	}
	for _, sig := range proof.Commit.Signatures {
		if year := sig.Timestamp.UTC().Year(); year < 1 || year > 9999 {
			return errors.New("invalid commit vote timestamp")
		}
	}
	if err := proof.ValidateBasic(m.Session); err != nil {
		return fmt.Errorf("invalid finality header: %w", err)
	}
	if proof.Header.Height != snapshot.Height+1 {
		return errors.New("commit height does not bind snapshot height")
	}
	validators := make([]*cmtypes.Validator, 0, len(m.Peers))
	seen := map[string]bool{}
	for _, p := range m.Peers {
		if len(p.ValidatorKey) != cmed.PubKeySize || seen[string(p.ValidatorKey)] {
			return errors.New("invalid or repeated validator key")
		}
		seen[string(p.ValidatorKey)] = true
		validators = append(validators, cmtypes.NewValidator(cmed.PubKey(p.ValidatorKey), 1))
	}
	set := cmtypes.NewValidatorSet(validators)
	if !bytes.Equal(set.Hash(), proof.Header.ValidatorsHash) || !bytes.Equal(set.Hash(), proof.Header.NextValidatorsHash) {
		return errors.New("signed header does not match the manifest's validator set")
	}
	if err := set.VerifyCommit(m.Session, proof.Commit.BlockID, proof.Header.Height, proof.Commit); err != nil {
		return err
	}
	appHash, err := hex.DecodeString(Hash(snapshot))
	if err != nil {
		return err
	}
	if !bytes.Equal(proof.Header.AppHash, appHash) {
		return errors.New("finalized app hash does not authenticate snapshot")
	}
	return nil
}

func appendSharesSorted(in []threshold.DecryptionShare) []threshold.DecryptionShare {
	out := append([]threshold.DecryptionShare{}, in...)
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}
