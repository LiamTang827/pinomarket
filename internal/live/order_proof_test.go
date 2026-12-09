package live

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cmed "github.com/cometbft/cometbft/crypto/ed25519"
	cmversion "github.com/cometbft/cometbft/proto/tendermint/version"
	cmtypes "github.com/cometbft/cometbft/types"
	"github.com/cometbft/cometbft/version"
)

// Use the fixture's independent signing keys, sorted into CometBFT validator
// order. Only a real precommit quorum on the actual snapshot will verify.
func signTestOrderSnapshot(t *testing.T, f liveTestFixture, s *State) *cmtypes.SignedHeader {
	t.Helper()
	var validators []*cmtypes.Validator
	keys := map[string]ed25519.PrivateKey{}
	for i, p := range f.manifest.Peers {
		val := cmtypes.NewValidator(cmed.PubKey(p.ValidatorKey), 1)
		validators = append(validators, val)
		keys[string(val.Address)] = f.nodes[i]
	}
	set := cmtypes.NewValidatorSet(validators)
	appHash := sha256.Sum256(JSON(s))
	header := &cmtypes.Header{
		Version: cmversion.Consensus{Block: version.BlockProtocol},
		ChainID: f.manifest.Session, Height: s.Height + 1, Time: time.Now().UTC(),
		ValidatorsHash: set.Hash(), NextValidatorsHash: set.Hash(),
		ProposerAddress: set.Validators[0].Address, AppHash: appHash[:],
	}
	commit := &cmtypes.Commit{
		Height: header.Height, BlockID: cmtypes.BlockID{Hash: header.Hash(),
			PartSetHeader: cmtypes.PartSetHeader{Total: 1, Hash: bytes.Repeat([]byte{42}, 32)}},
		Signatures: make([]cmtypes.CommitSig, len(set.Validators)),
	}
	for i, val := range set.Validators {
		commit.Signatures[i] = cmtypes.CommitSig{BlockIDFlag: cmtypes.BlockIDFlagCommit,
			ValidatorAddress: val.Address, Timestamp: header.Time}
		commit.Signatures[i].Signature = ed25519.Sign(keys[string(val.Address)], commit.VoteSignBytes(f.manifest.Session, int32(i)))
	}
	return &cmtypes.SignedHeader{Header: header, Commit: commit}
}

func TestOrderProof(t *testing.T) {
	f := newLiveTestFixture(t)
	m := f.manifest
	s := f.mustApply(t, NewState(m), 0, "open", nil, 1)
	alice, bob := f.packet(t, 1, "alice", 0), f.packet(t, 1, "bob", 0)
	lists := []FinalList{f.list(0, 1, alice, bob), f.list(1, 1, alice, bob), f.list(2, 1, alice, bob)}
	s = f.register(t, s, 1, 5, lists...)
	var promises []Promise
	for _, l := range lists {
		for _, p := range l.Promises {
			if p.ID == bob.ID() {
				promises = append(promises, p)
			}
		}
	}
	preService := &OrderProof{orderProofVersion, orderProofReceipt{bob, promises}, s, signTestOrderSnapshot(t, f, s)}
	if _, err := VerifyOrderProof(m, preService); err == nil {
		t.Fatal("accepted a registered but unprocessed order")
	}
	s = f.serve(t, s, 7)
	proof := &OrderProof{orderProofVersion, orderProofReceipt{bob, promises}, s, signTestOrderSnapshot(t, f, s)}
	raw := JSON(proof)
	readProof := func(t *testing.T) *OrderProof {
		t.Helper()
		var p OrderProof
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return &p
	}
	v, err := VerifyOrderProof(m, readProof(t))
	if err != nil {
		t.Fatal(err)
	}
	if !v.Verified || v.PacketID != bob.ID() || v.LockID != s.Services[0].ID || v.ServiceNumber != 1 ||
		v.Position != 2 || v.LockHeight != 7 || v.SnapshotHeight != s.Height || v.CommitHeight != s.Height+1 ||
		v.OrderRef != bob.Ref() || v.Result != s.Results[1] || v.Result.Status != "filled" || !v.Quorum || v.Promises != len(promises) {
		t.Fatalf("wrong derived order result: %+v", v)
	}

	t.Run("valid partial receipt", func(t *testing.T) {
		p := readProof(t)
		p.Receipt.Promises = p.Receipt.Promises[:1]
		v, err := VerifyOrderProof(m, p)
		if err != nil || v.Quorum || v.Promises != 1 || v.Position != 2 {
			t.Fatalf("partial receipt result %+v: %v", v, err)
		}
	})
	t.Run("per order wait deadline and early invalid receipt", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		// Fixture endpoints have no RPCs. Even with an expired context, malformed
		// receipts must be rejected before the exporter attempts its network wait.
		_, _, err := CreateOrderProof(ctx, m, SubmissionReceipt{Packet: bob})
		if err == nil || !strings.Contains(err.Error(), "signed admission promise") {
			t.Fatalf("unsigned receipt: %v", err)
		}
		_, _, err = CreateOrderProof(ctx, m, SubmissionReceipt{Packet: bob, Promises: promises})
		if err == nil || !strings.Contains(err.Error(), bob.ID()) || !strings.Contains(err.Error(), "no completed service") {
			t.Fatalf("missing order-specific completion timeout: %v", err)
		}
	})

	t.Run("failures", func(t *testing.T) {
		for name, mutate := range map[string]func(*OrderProof){
			"malformed part set": func(p *OrderProof) { p.SignedHeader.Commit.BlockID.PartSetHeader.Hash = []byte{1} },
			"malformed vote time": func(p *OrderProof) {
				p.SignedHeader.Commit.Signatures[0].Timestamp = time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)
			},
			"missing snapshot":        func(p *OrderProof) { p.Snapshot = nil },
			"missing signed header":   func(p *OrderProof) { p.SignedHeader = nil },
			"missing header":          func(p *OrderProof) { p.SignedHeader.Header = nil },
			"missing commit":          func(p *OrderProof) { p.SignedHeader.Commit = nil },
			"altered app result":      func(p *OrderProof) { p.Snapshot.Results[1].Cost++ },
			"reordered lock":          func(p *OrderProof) { ids := p.Snapshot.Services[0].Items; ids[0], ids[1] = ids[1], ids[0] },
			"replaced receipt packet": func(p *OrderProof) { p.Receipt.Packet = alice },
			"duplicate promise":       func(p *OrderProof) { p.Receipt.Promises[1] = p.Receipt.Promises[0] },
			"unsigned receipt":        func(p *OrderProof) { p.Receipt.Promises = nil },
			"forged signature":        func(p *OrderProof) { p.SignedHeader.Commit.Signatures[0].Signature[0] ^= 1 },
			"insufficient commit":     func(p *OrderProof) { p.SignedHeader.Commit.Signatures = nil },
			"wrong format":            func(p *OrderProof) { p.Version = "unknown" },
			"wrong chain":             func(p *OrderProof) { p.SignedHeader.Header.ChainID = "other" },
			"wrong app hash":          func(p *OrderProof) { p.SignedHeader.Header.AppHash[0] ^= 1 },
			"wrong height":            func(p *OrderProof) { p.Snapshot.Height++ },
			"committed impossible accounting": func(p *OrderProof) {
				p.Snapshot.Results[1].Cost++
				p.SignedHeader = signTestOrderSnapshot(t, f, p.Snapshot)
			},
		} {
			t.Run(name, func(t *testing.T) {
				p := readProof(t)
				mutate(p)
				if _, err := VerifyOrderProof(m, p); err == nil {
					t.Fatal("invalid proof passed")
				}
			})
		}
		if _, err := VerifyOrderProof(newLiveTestFixture(t).manifest, readProof(t)); err == nil {
			t.Fatal("accepted another independently initialized manifest")
		}
	})

	t.Run("verify with only public files", func(t *testing.T) {
		dir := t.TempDir()
		trusted := filepath.Join(dir, "trusted")
		path := filepath.Join(dir, "proof.json")
		if err := AtomicJSON(filepath.Join(trusted, "manifest.json"), m); err != nil {
			t.Fatal(err)
		}
		if err := writeNewOrderProof(path, proof); err != nil {
			t.Fatal(err)
		}
		if err := writeNewOrderProof(path, preService); err == nil {
			t.Fatal("overwrote existing proof")
		}
		args := []string{"verify-order-proof", "-dir", trusted, "-proof", path}
		if err := RunOrderProofCLI(append(args, "-packet-id", bob.ID())); err != nil {
			t.Fatal(err)
		}
		if err := RunOrderProofCLI(append(args, "-packet-id", alice.ID())); err == nil {
			t.Fatal("accepted unexpected packet ID")
		}
		pathReceipt := filepath.Join(dir, "original-receipt.json")
		if err := AtomicJSON(pathReceipt, SubmissionReceipt{Packet: alice, Promises: []Promise{NewPromise(m, m.Peers[0].ID, 1, alice.ID(), f.nodes[0])}}); err != nil {
			t.Fatal(err)
		}
		if err := RunOrderProofCLI(append(args, "-receipt", pathReceipt)); err == nil {
			t.Fatal("accepted another original receipt")
		}
	})
}

// The wallet signature remains unchanged under a different valid time
// certificate. The verifier must report which certificate determined position.
func TestOrderProofAcceptsAlternateTimeCertificate(t *testing.T) {
	f, ingressKeys := newAionTestFixture(t)
	m := f.manifest
	packet := f.packet(t, 1, "alice", 3)
	makeReceiptList := func(ms int64, i int) FinalList {
		p := packet
		claim := TimeClaim{Context: m.Context, Round: 1, Origin: m.Peers[0].ID,
			PacketID: p.ID(), Time: ms * int64(time.Millisecond)}
		claim.Signature = Sign(ingressKeys[0], claim.body())
		p.TimeProof = &TimeProof{Claim: claim}
		for j := 0; j < m.Policy.Quorum; j++ {
			v := TimeVote{Verifier: m.Peers[j].ID, Received: claim.Time + int64(time.Millisecond), Delay: int64(time.Millisecond)}
			v.Signature = Sign(ingressKeys[j], v.body(claim))
			p.TimeProof.Votes = append(p.TimeProof.Votes, v)
		}
		l := softwareIngressList(t, f, ingressKeys[i], i, 1, []Packet{p})
		l.Promises[0].TimeProofID = p.timeProofID()
		l.Promises[0].Signature = Sign(f.nodes[i], l.Promises[0].body())
		l.Signature = Sign(f.nodes[i], l.body())
		return l
	}
	a, b, c := makeReceiptList(1000, 0), makeReceiptList(1010, 1), makeReceiptList(1010, 2)
	s := f.mustApply(t, NewState(m), 0, "open", nil, 1)
	s = f.register(t, s, 1, 5, a, b, c)
	s = f.serve(t, s, 7)
	proof := &OrderProof{orderProofVersion, orderProofReceipt{a.Packets[0], a.Promises}, s, signTestOrderSnapshot(t, f, s)}
	if _, err := VerifyOrderProof(m, proof); err != nil {
		t.Fatalf("selected packet: %v", err)
	}
	proof.Receipt = orderProofReceipt{b.Packets[0], b.Promises}
	if _, err := proof.Receipt.signedCount(m); err != nil {
		t.Fatalf("alternative receipt signatures should be valid: %v", err)
	}
	v, err := VerifyOrderProof(m, proof)
	if err != nil || v.RegisteredTimeProofID != a.Packets[0].timeProofID() || v.ReceiptTimeProofID != b.Packets[0].timeProofID() || v.ReceiptTimeProofID == v.RegisteredTimeProofID {
		t.Fatalf("alternative time certificate result %+v: %v", v, err)
	}
	dir := t.TempDir()
	proofPath, original := filepath.Join(dir, "proof.json"), filepath.Join(dir, "original.json")
	if err := AtomicJSON(filepath.Join(dir, "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	if err := writeNewOrderProof(proofPath, proof); err != nil {
		t.Fatal(err)
	}
	if err := AtomicJSON(original, SubmissionReceipt{Packet: a.Packets[0], Promises: a.Promises}); err != nil {
		t.Fatal(err)
	}
	if err := RunOrderProofCLI([]string{"verify-order-proof", "-dir", dir, "-proof", proofPath, "-receipt", original}); err != nil {
		t.Fatalf("expected original receipt can carry its own certificate: %v", err)
	}
}
