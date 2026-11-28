package live

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/LiamTang827/pinomarket/threshold"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

const (
	primevDomain          = "pinomarket/shutter-primev-local/v1"
	primevBuilderQuorum   = 3
	primevKeyperCount     = 5
	primevKeyperThreshold = 3
)

type primevBid struct {
	Context     string      `json:"context"`
	ChainID     uint64      `json:"chain_id"`
	TargetBlock uint64      `json:"target_block"`
	TxHash      common.Hash `json:"tx_hash"`
}

type primevProposal struct {
	Bid        primevBid            `json:"bid"`
	Ciphertext threshold.Ciphertext `json:"ciphertext"`
}

func (p primevProposal) validate(m primevManifest) error {
	if p.Bid.Context != m.Context || p.Bid.ChainID != m.ChainID ||
		p.Bid.TargetBlock == 0 || p.Bid.TxHash == (common.Hash{}) ||
		!bytes.Equal(p.Ciphertext.Label, JSON(p.Bid)) {
		return errors.New("invalid encrypted bid scope")
	}
	return threshold.ValidateCiphertext(m.Crypto, p.Ciphertext)
}

func (p primevProposal) digest() common.Hash {
	return crypto.Keccak256Hash(JSON(struct {
		Domain       string
		Bid          primevBid
		CiphertextID string
	}{primevDomain, p.Bid, p.Ciphertext.ID()}))
}

type primevCommitment struct {
	Builder   common.Address `json:"builder"`
	Signature hexutil.Bytes  `json:"signature"`
}

func (c primevCommitment) verify(digest common.Hash) error {
	if len(c.Signature) != crypto.SignatureLength || c.Signature[64] > 1 {
		return errors.New("invalid builder signature")
	}
	pub, err := crypto.SigToPub(digest[:], c.Signature)
	if err != nil || crypto.PubkeyToAddress(*pub) != c.Builder {
		return errors.New("signature does not match builder and encrypted bid")
	}
	return nil
}

type primevCertificate struct {
	Proposal    primevProposal     `json:"proposal"`
	Commitments []primevCommitment `json:"commitments"`
}

func (c primevCertificate) validate(m primevManifest) error {
	if err := c.Proposal.validate(m); err != nil {
		return err
	}
	if len(c.Commitments) != primevBuilderQuorum {
		return errors.New("three builder commitments are required")
	}
	digest := c.Proposal.digest()
	seen := make(map[common.Address]bool, primevBuilderQuorum)
	for _, commitment := range c.Commitments {
		if !slices.Contains(m.Builders, commitment.Builder) || seen[commitment.Builder] {
			return errors.New("builder commitments must come from distinct configured builders")
		}
		if err := commitment.verify(digest); err != nil {
			return err
		}
		seen[commitment.Builder] = true
	}
	return nil
}

type primevInclusion struct {
	Certificate primevCertificate           `json:"certificate"`
	Shares      []threshold.DecryptionShare `json:"shares"`
}

func (b primevInclusion) rawTx(m primevManifest) (hexutil.Bytes, error) {
	if err := b.Certificate.validate(m); err != nil {
		return nil, err
	}
	p := b.Certificate.Proposal
	raw, err := threshold.Decrypt(m.Crypto, p.Ciphertext, b.Shares)
	if err != nil {
		return nil, err
	}
	if crypto.Keccak256Hash(raw) != p.Bid.TxHash {
		return nil, errors.New("decrypted transaction does not match the signed bid")
	}
	return raw, nil
}

func runPrimev(ctx context.Context, m primevManifest, raw hexutil.Bytes) (*primevResult, error) {
	evm := evmRelayRPC(m.EVMRPC)
	var chainID, head hexutil.Uint64
	if err := evm.call(ctx, "eth_chainId", &chainID); err != nil {
		return nil, err
	}
	if uint64(chainID) != m.ChainID {
		return nil, fmt.Errorf("Anvil chain ID %d does not match local configuration %d", chainID, m.ChainID)
	}
	txHash := crypto.Keccak256Hash(raw)
	previous, err := readPrimevReceipt(ctx, evm, txHash)
	if err != nil {
		return nil, err
	}
	if previous != nil {
		return nil, fmt.Errorf("transaction %s was already included in block %d", txHash, previous.BlockNumber)
	}
	if err := evm.call(ctx, "eth_blockNumber", &head); err != nil {
		return nil, err
	}
	bid := primevBid{m.Context, m.ChainID, uint64(head) + 1, txHash}
	if bid.TargetBlock == 0 {
		return nil, errors.New("invalid target block")
	}
	ct, err := threshold.Encrypt(m.Crypto, JSON(bid), raw)
	if err != nil {
		return nil, err
	}
	proposal := primevProposal{bid, ct}
	digest := proposal.digest()
	commitments, err := collectPrimev(ctx, len(m.Builders), primevBuilderQuorum, func(ctx context.Context, i int) (primevCommitment, error) {
		var c primevCommitment
		if err := RequestJSON(ctx, http.MethodPost, m.endpoint("builder", i)+"/commit", proposal, &c); err != nil {
			return c, err
		}
		if c.Builder != m.Builders[i] {
			return c, errors.New("wrong builder identity")
		}
		return c, c.verify(digest)
	})
	if err != nil {
		return nil, fmt.Errorf("collect builder commitments: %w", err)
	}
	cert := primevCertificate{proposal, commitments}
	shares, err := collectPrimev(ctx, m.Crypto.N, m.Crypto.Threshold, func(ctx context.Context, i int) (threshold.DecryptionShare, error) {
		var share threshold.DecryptionShare
		if err := RequestJSON(ctx, http.MethodPost, m.endpoint("keyper", i)+"/share", cert, &share); err != nil {
			return share, err
		}
		if share.Index != i {
			return share, errors.New("wrong keyper share index")
		}
		return share, threshold.VerifyDecryptionShare(m.Crypto, ct, share)
	})
	if err != nil {
		return nil, fmt.Errorf("collect Shutter key shares: %w", err)
	}

	var included common.Hash
	err = RequestJSON(ctx, http.MethodPost, m.endpoint("builder", 0)+"/include", primevInclusion{cert, shares}, &included)
	if err != nil {
		return nil, fmt.Errorf("include transaction %s: %w", bid.TxHash, err)
	}
	if included != bid.TxHash {
		return nil, fmt.Errorf("builder returned %s for transaction %s", included, bid.TxHash)
	}
	receipt, err := waitPrimevReceipt(ctx, evm, bid.TxHash)
	if err != nil {
		return nil, err
	}
	return &primevResult{
		TargetBlock:  bid.TargetBlock,
		CiphertextID: ct.ID(),
		Commitments:  commitments,
		Shares:       len(shares),
		Receipt:      receipt,
	}, nil
}

func collectPrimev[T any](ctx context.Context, members, quorum int, request func(context.Context, int) (T, error)) ([]T, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type reply struct {
		index int
		value T
		err   error
	}
	replies := make(chan reply, members)
	for i := 0; i < members; i++ {
		go func() {
			value, err := request(ctx, i)
			replies <- reply{i, value, err}
		}()
	}
	values := make([]T, 0, quorum)
	var failures []error
	for range members {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-replies:
			if r.err != nil {
				failures = append(failures, fmt.Errorf("member %d: %w", r.index+1, r.err))
				if members-len(failures) < quorum {
					return nil, errors.Join(failures...)
				}
				continue
			}
			values = append(values, r.value)
			if len(values) == quorum {
				return values, nil
			}
		}
	}
	return nil, errors.New("quorum unavailable")
}
