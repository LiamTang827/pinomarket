package live

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/LiamTang827/pinomarket/threshold"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

type primevManifest struct {
	Context  string                 `json:"context"`
	ChainID  uint64                 `json:"chain_id"`
	EVMRPC   string                 `json:"evm_rpc"`
	BasePort int                    `json:"base_port"`
	Builders []common.Address       `json:"builders"`
	Crypto   threshold.PublicConfig `json:"crypto"`
}

func (m primevManifest) contextID() string {
	m.Context = ""
	return Hash(m)
}

func (m primevManifest) validate() error {
	if m.Context != m.contextID() || m.ChainID == 0 ||
		m.BasePort < 1024 || m.BasePort > 65535-primevBuilderQuorum-primevKeyperCount+1 ||
		len(m.Builders) != primevBuilderQuorum || m.Crypto.N != primevKeyperCount || m.Crypto.Threshold != primevKeyperThreshold {
		return errors.New("invalid local Shutter + Primev manifest")
	}
	seen := map[common.Address]bool{}
	for _, builder := range m.Builders {
		if builder == (common.Address{}) || seen[builder] {
			return errors.New("manifest requires three distinct builder addresses")
		}
		seen[builder] = true
	}
	if err := validatePrimevRPC(m.EVMRPC); err != nil {
		return err
	}
	return m.Crypto.Validate()
}

func (m primevManifest) address(role string, index int) string {
	port := m.BasePort + index
	if role == "keyper" {
		port += len(m.Builders)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

func (m primevManifest) endpoint(role string, index int) string {
	return "http://" + m.address(role, index)
}

func validatePrimevRPC(value string) error {
	rpc, err := url.Parse(value)
	if err != nil || (rpc.Scheme != "http" && rpc.Scheme != "https") || rpc.Fragment != "" {
		return errors.New("provide a local Anvil URL in -evm-rpc")
	}
	host := rpc.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-evm-rpc must point to local Anvil")
	}
	return nil
}

func initPrimev(dir, rpc string, chainID uint64, basePort int) (primevManifest, error) {
	if err := validatePrimevRPC(rpc); err != nil {
		return primevManifest{}, err
	}
	if chainID == 0 || basePort < 1024 || basePort > 65535-primevBuilderQuorum-primevKeyperCount+1 {
		return primevManifest{}, errors.New("invalid local chain ID or base port")
	}
	public, shares, err := threshold.RunLocalDKG(1, primevKeyperCount, primevKeyperThreshold)
	if err != nil {
		return primevManifest{}, err
	}
	m := primevManifest{ChainID: chainID, EVMRPC: rpc, BasePort: basePort, Crypto: public}
	builderKeys := make([]hexutil.Bytes, primevBuilderQuorum)
	for i := range builderKeys {
		key, err := crypto.GenerateKey()
		if err != nil {
			return primevManifest{}, err
		}
		m.Builders = append(m.Builders, crypto.PubkeyToAddress(key.PublicKey))
		builderKeys[i] = crypto.FromECDSA(key)
	}
	m.Context = m.contextID()
	if err := m.validate(); err != nil {
		return primevManifest{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return primevManifest{}, err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return primevManifest{}, fmt.Errorf("create new Primev directory: %w", err)
	}
	for i, key := range builderKeys {
		if err := AtomicJSON(primevRoleFile(dir, "builder", i), key); err != nil {
			return primevManifest{}, err
		}
	}
	for _, share := range shares {
		if err := AtomicJSON(primevRoleFile(dir, "keyper", share.Index), share); err != nil {
			return primevManifest{}, err
		}
	}
	return m, AtomicJSON(filepath.Join(dir, "manifest.json"), m)
}

func primevRoleFile(dir, role string, index int) string {
	return filepath.Join(dir, fmt.Sprintf("%s-%d.json", role, index+1))
}

func RunPrimevCLI(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("primev init: create a local network with three builders and five Shutter keypers")
		fmt.Println("primev up: start the builder and keyper processes")
		fmt.Println("primev serve: start a single builder or keyper")
		fmt.Println("primev run: encrypt a signed EVM transaction, gather commitments and key shares, and wait for the Anvil receipt")
		return nil
	}
	command := args[0]
	switch command {
	case "init", "up", "serve", "run":
	default:
		return fmt.Errorf("unknown primev command %q", command)
	}
	fs := flag.NewFlagSet("primev "+command, flag.ContinueOnError)
	dir := fs.String("dir", "runs/primev-local", "local Primev network directory")
	rpc := fs.String("evm-rpc", "http://127.0.0.1:8545", "init: Anvil execution RPC")
	chainID := fs.Uint64("chain-id", 31337, "init: Anvil chain ID")
	port := fs.Int("base-port", 29100, "init: first of eight contiguous loopback ports")
	role := fs.String("role", "", "serve: builder or keyper")
	index := fs.Int("index", 1, "serve: 1-based role index")
	file := fs.String("raw-tx-file", "", "run: file containing one signed 0x-prefixed EVM transaction")
	timeout := fs.Duration("timeout", 45*time.Second, "run: total operation deadline")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 || *timeout <= 0 {
		return errors.New("expected flags and a positive -timeout")
	}
	if command == "init" {
		m, err := initPrimev(*dir, *rpc, *chainID, *port)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(m)
	}

	var m primevManifest
	if err := ReadJSON(filepath.Join(*dir, "manifest.json"), &m); err != nil {
		return err
	}
	if err := m.validate(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "up":
		return startPrimevRoles(ctx, m, *dir)
	case "serve":
		return servePrimevRole(ctx, m, *dir, *role, *index-1)
	case "run":
		raw, err := readPrimevRawTx(*file)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		defer cancel()
		result, err := runPrimev(ctx, m, raw)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return err
		}
		return result.checkInclusion()
	default:
		return fmt.Errorf("unknown primev command %q", command)
	}
}

func startPrimevRoles(ctx context.Context, m primevManifest, dir string) error {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	count := len(m.Builders) + m.Crypto.N
	results := make(chan error, count)
	started := 0
	var startErr error
roles:
	for _, group := range []struct {
		role  string
		count int
	}{{"builder", len(m.Builders)}, {"keyper", m.Crypto.N}} {
		for i := 1; i <= group.count; i++ {
			cmd := exec.CommandContext(ctx, binary, "primev", "serve", "-dir", dir, "-role", group.role, "-index", strconv.Itoa(i))
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Start(); err != nil {
				startErr = fmt.Errorf("start %s %d: %w", group.role, i, err)
				break roles
			}
			started++
			go func() {
				err := cmd.Wait()
				if err == nil {
					err = errors.New("role process stopped")
				}
				results <- fmt.Errorf("%s %d: %w", group.role, i, err)
			}()
		}
	}
	var roleErr error
	if startErr == nil {
		select {
		case <-ctx.Done():
		case roleErr = <-results:
			started--
			if ctx.Err() != nil {
				roleErr = nil
			}
		}
	}
	cancel()
	for range started {
		<-results
	}
	return errors.Join(startErr, roleErr)
}

func servePrimevRole(ctx context.Context, m primevManifest, dir, role string, index int) error {
	mux := http.NewServeMux()
	switch role {
	case "builder":
		if index < 0 || index >= len(m.Builders) {
			return errors.New("invalid builder index")
		}
		if err := registerPrimevBuilder(mux, m, dir, index); err != nil {
			return err
		}
	case "keyper":
		if index < 0 || index >= m.Crypto.N {
			return errors.New("invalid keyper index")
		}
		var secret threshold.SecretShare
		if err := ReadJSON(primevRoleFile(dir, role, index), &secret); err != nil {
			return err
		}
		if secret.Index != index || secret.ConfigID != m.Crypto.ID {
			return errors.New("keyper file does not match the manifest")
		}
		primevHandle(mux, "/share", func(_ context.Context, cert primevCertificate) (threshold.DecryptionShare, error) {
			if err := cert.validate(m); err != nil {
				return threshold.DecryptionShare{}, err
			}
			return threshold.CreateDecryptionShare(m.Crypto, secret, cert.Proposal.Ciphertext)
		})
	default:
		return errors.New("serve requires -role builder or -role keyper")
	}
	address := m.address(role, index)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%s %d ready on %s\n", role, index+1, address)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if err := srv.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func registerPrimevBuilder(mux *http.ServeMux, m primevManifest, dir string, index int) error {
	var encoded hexutil.Bytes
	if err := ReadJSON(primevRoleFile(dir, "builder", index), &encoded); err != nil {
		return err
	}
	key, err := crypto.ToECDSA(encoded)
	address := m.Builders[index]
	if err != nil || crypto.PubkeyToAddress(key.PublicKey) != address {
		return errors.New("builder key does not match the manifest")
	}
	primevHandle(mux, "/commit", func(_ context.Context, p primevProposal) (primevCommitment, error) {
		if err := p.validate(m); err != nil {
			return primevCommitment{}, err
		}
		digest := p.digest()
		signature, err := crypto.Sign(digest[:], key)
		return primevCommitment{address, signature}, err
	})
	primevHandle(mux, "/include", func(ctx context.Context, body primevInclusion) (common.Hash, error) {
		// The selected builder opens and submits the transaction only after
		// seeing the certificate and a valid threshold of Shutter shares.
		if !slices.ContainsFunc(body.Certificate.Commitments, func(c primevCommitment) bool { return c.Builder == address }) {
			return common.Hash{}, errors.New("builder has not committed to this bid")
		}
		raw, err := body.rawTx(m)
		if err != nil {
			return common.Hash{}, err
		}
		bid := body.Certificate.Proposal.Bid
		if err := includePrimevTx(ctx, evmRelayRPC(m.EVMRPC), bid, raw); err != nil {
			return common.Hash{}, err
		}
		return bid.TxHash, nil
	})
	return nil
}

func primevHandle[In, Out any](mux *http.ServeMux, path string, handle func(context.Context, In) (Out, error)) {
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if !method(w, r, http.MethodPost) {
			return
		}
		var request In
		if err := readJSON(w, r, &request); err != nil {
			sendError(w, http.StatusBadRequest, err)
			return
		}
		response, err := handle(r.Context(), request)
		if err != nil {
			sendError(w, http.StatusUnprocessableEntity, err)
			return
		}
		sendJSON(w, http.StatusOK, response)
	})
}

func readPrimevRawTx(path string) (hexutil.Bytes, error) {
	if path == "" {
		return nil, errors.New("provide -raw-tx-file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const maxFile = 256 * 1024
	body, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxFile {
		return nil, errors.New("signed transaction file exceeds 256 KiB")
	}
	raw, err := hexutil.Decode(strings.TrimSpace(string(body)))
	if err != nil || len(raw) == 0 {
		return nil, errors.New("expected a 0x-prefixed signed transaction")
	}
	return raw, nil
}

type primevReceipt struct {
	TxHash           common.Hash    `json:"transactionHash"`
	BlockHash        common.Hash    `json:"blockHash"`
	BlockNumber      hexutil.Uint64 `json:"blockNumber"`
	TransactionIndex hexutil.Uint64 `json:"transactionIndex"`
	Status           hexutil.Uint64 `json:"status"`
	GasUsed          hexutil.Uint64 `json:"gasUsed"`
}

type primevResult struct {
	TargetBlock  uint64             `json:"target_block"`
	CiphertextID string             `json:"ciphertext_id"`
	Commitments  []primevCommitment `json:"builder_commitments"`
	Shares       int                `json:"decryption_shares"`
	Receipt      *primevReceipt     `json:"evm_receipt"`
}

func (r primevResult) checkInclusion() error {
	if r.Receipt.Status != 1 {
		return fmt.Errorf("EVM transaction %s reverted", r.Receipt.TxHash)
	}
	if uint64(r.Receipt.BlockNumber) != r.TargetBlock || r.Receipt.TransactionIndex != 0 {
		return fmt.Errorf("transaction %s was not first in promised block %d", r.Receipt.TxHash, r.TargetBlock)
	}
	return nil
}

func includePrimevTx(ctx context.Context, evm evmRelayRPC, bid primevBid, raw hexutil.Bytes) error {
	var version string
	if err := evm.call(ctx, "web3_clientVersion", &version); err != nil {
		return err
	}
	if !strings.HasPrefix(strings.ToLower(version), "anvil/") {
		return errors.New("expected local Anvil execution RPC")
	}
	var chain, head hexutil.Uint64
	if err := evm.call(ctx, "eth_chainId", &chain); err != nil {
		return err
	}
	if uint64(chain) != bid.ChainID {
		return errors.New("Anvil is on a different chain than the commitment")
	}
	receipt, err := readPrimevReceipt(ctx, evm, bid.TxHash)
	if err != nil || receipt != nil {
		return err
	}
	if err := evm.call(ctx, "eth_blockNumber", &head); err != nil {
		return err
	}
	if uint64(head) != bid.TargetBlock-1 {
		return fmt.Errorf("Anvil head changed before inclusion of %s in block %d", bid.TxHash, bid.TargetBlock)
	}
	var hash common.Hash
	if err := evm.call(ctx, "eth_sendRawTransaction", &hash, raw); err != nil {
		var known *struct {
			Hash common.Hash `json:"hash"`
		}
		if evm.call(ctx, "eth_getTransactionByHash", &known, bid.TxHash) == nil && known != nil && known.Hash == bid.TxHash {
			return nil
		}
		return err
	}
	if hash != bid.TxHash {
		return fmt.Errorf("Anvil returned %s for transaction %s", hash, bid.TxHash)
	}
	return nil
}

func readPrimevReceipt(ctx context.Context, evm evmRelayRPC, txHash common.Hash) (*primevReceipt, error) {
	var receipt *primevReceipt
	if err := evm.call(ctx, "eth_getTransactionReceipt", &receipt, txHash); err != nil {
		return nil, fmt.Errorf("fetch Anvil receipt for %s: %w", txHash, err)
	}
	if receipt != nil && (receipt.TxHash != txHash || receipt.BlockHash == (common.Hash{})) {
		return nil, fmt.Errorf("invalid Anvil receipt for %s", txHash)
	}
	return receipt, nil
}

func waitPrimevReceipt(ctx context.Context, evm evmRelayRPC, txHash common.Hash) (*primevReceipt, error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		receipt, err := readPrimevReceipt(ctx, evm, txHash)
		if err != nil || receipt != nil {
			return receipt, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for Anvil receipt of %s: %w", txHash, ctx.Err())
		case <-ticker.C:
		}
	}
}
