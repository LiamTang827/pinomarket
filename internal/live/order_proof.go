package live

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/LiamTang827/pinomarket/protocol"
	cmtypes "github.com/cometbft/cometbft/types"
)

const orderProofVersion = "pinomarket/order-result/v1"

// Keep only independently verifiable receipt fields. Client timings, errors
// and the cached quorum flag aren't signed by the admitting nodes.
type orderProofReceipt struct {
	Packet   Packet    `json:"packet"`
	Promises []Promise `json:"promises"`
}

type OrderProof struct {
	Version      string                `json:"version"`
	Receipt      orderProofReceipt     `json:"receipt"`
	Snapshot     *State                `json:"snapshot"`
	SignedHeader *cmtypes.SignedHeader `json:"signed_header"`
}

type OrderProofResult struct {
	Verified              bool            `json:"verified"`
	NetworkContext        string          `json:"network_context"`
	PacketID              string          `json:"packet_id"`
	OrderRef              string          `json:"order_ref"`
	ReceiptTimeProofID    string          `json:"receipt_time_proof_id,omitempty"`
	RegisteredTimeProofID string          `json:"registered_time_proof_id,omitempty"`
	Promises              int             `json:"promises"`
	Quorum                bool            `json:"quorum"`
	SnapshotHeight        int64           `json:"snapshot_height"`
	CommitHeight          int64           `json:"commit_height"`
	LockID                string          `json:"lock_id"`
	LockHeight            int64           `json:"lock_height"`
	ServiceNumber         int             `json:"service_number"`
	Position              int             `json:"position"` // One-based within the locked service.
	Result                protocol.Result `json:"result"`
}

// VerifyOrderProof authenticates the snapshot off-line and derives the order
// result. The full snapshot is the preimage of the ledger's flat state hash.
// EVM mode certifies an application handoff; it cannot certify an EVM receipt.
func VerifyOrderProof(m Manifest, proof *OrderProof) (*OrderProofResult, error) {
	if proof == nil || proof.Version != orderProofVersion {
		return nil, errors.New("missing or unsupported order proof version")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if err := verifySnapshotCommit(m, proof.Snapshot, proof.SignedHeader); err != nil {
		return nil, err
	}
	if err := AuditState(m, proof.Snapshot); err != nil {
		return nil, err
	}
	count, err := proof.Receipt.signedCount(m)
	if err != nil {
		return nil, err
	}
	return locateOrderResult(m, proof, count)
}

func (r orderProofReceipt) signedCount(m Manifest) (int, error) {
	count, err := VerifyReceipt(m, SubmissionReceipt{Packet: r.Packet, Promises: r.Promises})
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, errors.New("order proof requires at least one signed admission promise")
	}
	return count, nil
}

// The caller already authenticated the committed snapshot and ran AuditState,
// which checks service FIFO order, threshold openings, and result accounting.
func locateOrderResult(m Manifest, proof *OrderProof, count int) (*OrderProofResult, error) {
	receipt := proof.Receipt
	s := proof.Snapshot
	id := receipt.Packet.ID()
	p, ok := s.Orders[id]
	if !ok || !sameSignedPacket(p, receipt.Packet) {
		return nil, errors.New("signed receipt packet missing from authenticated snapshot")
	}
	lock, position, index := completedOrderLocation(s, id)
	if lock == nil {
		return nil, errors.New("order has no completed service in the authenticated snapshot")
	}
	if lock.Height < 1 || lock.Height > s.Height || index >= len(s.Results) || s.Results[index].Order != p.Ref() {
		return nil, errors.New("invalid locked position or application result")
	}
	return &OrderProofResult{
		Verified: true, NetworkContext: m.Context, PacketID: id, OrderRef: p.Ref(),
		ReceiptTimeProofID: receipt.Packet.timeProofID(), RegisteredTimeProofID: p.timeProofID(),
		Promises: count, Quorum: count >= m.Policy.Quorum, SnapshotHeight: s.Height,
		CommitHeight: proof.SignedHeader.Header.Height, LockID: lock.ID, LockHeight: lock.Height,
		ServiceNumber: lock.Number, Position: position + 1, Result: s.Results[index],
	}, nil
}

// Results in the state are the concatenation of the completed services.
func completedOrderLocation(s *State, id string) (lock *Lock, position, resultIndex int) {
	offset := 0
	for i := range s.Services {
		l := &s.Services[i]
		if j := slices.Index(l.Items, id); j >= 0 {
			return l, j, offset + j
		}
		offset += len(l.Items)
	}
	return nil, 0, 0
}

// TimeProof is attached by ingress after the wallet signs the ciphertext.
// The same signed order can legitimately collect different certificates.
func sameSignedPacket(a, b Packet) bool {
	return a.ID() == b.ID() && bytes.Equal(a.Signature, b.Signature)
}

// Export from the same block-replayed and commit-verified snapshot as audit.
func CreateOrderProof(ctx context.Context, m Manifest, receipt SubmissionReceipt) (*OrderProof, *OrderProofResult, error) {
	r := orderProofReceipt{receipt.Packet, receipt.Promises}
	if err := m.Validate(); err != nil {
		return nil, nil, err
	}
	count, err := r.signedCount(m)
	if err != nil {
		return nil, nil, err
	}
	snapshot, header, err := auditedNetworkSnapshot(ctx, m, receipt.Packet.ID())
	if err != nil {
		return nil, nil, err
	}
	proof := &OrderProof{orderProofVersion, r, snapshot, header}
	result, err := locateOrderResult(m, proof, count)
	if err != nil {
		return nil, nil, err
	}
	return proof, result, nil
}

func RunOrderProofCLI(args []string) error {
	if len(args) == 0 || (args[0] != "order-proof" && args[0] != "verify-order-proof") {
		return errors.New("expected order-proof or verify-order-proof")
	}
	fs := flag.NewFlagSet("network "+args[0], flag.ContinueOnError)
	dir := fs.String("dir", "", "trusted network directory containing manifest.json")
	receiptPath := fs.String("receipt", "", "client's original submission receipt")
	var out, proofPath, expectedID string
	var timeout time.Duration
	if args[0] == "order-proof" {
		fs.StringVar(&out, "out", "", "new proof JSON file")
		fs.DurationVar(&timeout, "timeout", 60*time.Second, "online export deadline")
	} else {
		fs.StringVar(&proofPath, "proof", "", "order proof JSON file")
		fs.StringVar(&expectedID, "packet-id", "", "expected packet ID from the client")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *dir == "" || fs.NArg() != 0 {
		return errors.New("specify -dir with an independently trusted manifest directory and no positional arguments")
	}
	m, err := LoadManifest(*dir)
	if err != nil {
		return err
	}
	var receipt SubmissionReceipt
	if *receiptPath != "" {
		if err := ReadJSON(*receiptPath, &receipt); err != nil {
			return err
		}
	}
	var result *OrderProofResult
	if args[0] == "order-proof" {
		if *receiptPath == "" || out == "" {
			return errors.New("order-proof requires -receipt and -out")
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		proof, verified, err := CreateOrderProof(ctx, m, receipt)
		if err != nil {
			return err
		}
		if err := writeNewOrderProof(out, proof); err != nil {
			return err
		}
		result = verified
	} else {
		if proofPath == "" {
			return errors.New("verify-order-proof requires -proof")
		}
		var proof OrderProof
		if err := ReadJSON(proofPath, &proof); err != nil {
			return err
		}
		result, err = VerifyOrderProof(m, &proof)
		if err != nil {
			return err
		}
		if expectedID != "" && expectedID != result.PacketID {
			return errors.New("verified order differs from expected packet ID")
		}
		if *receiptPath != "" {
			if _, err := VerifyReceipt(m, receipt); err != nil {
				return err
			}
			if !sameSignedPacket(receipt.Packet, proof.Receipt.Packet) {
				return errors.New("verified order differs from expected receipt packet")
			}
		}
	}
	fmt.Println(string(JSON(result)))
	return nil
}

// Publish atomically without replacing an existing receipt or proof.
func writeNewOrderProof(path string, proof *OrderProof) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".order-proof-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "proof.json")
	if err := AtomicJSON(file, proof); err != nil {
		return err
	}
	return os.Link(file, path)
}
