package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type evmRelayRPC string

func (rpc evmRelayRPC) call(ctx context.Context, method string, result any, params ...any) error {
	request := struct {
		Version string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  []any  `json:"params"`
	}{"2.0", 1, method, append([]any{}, params...)}
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := RequestJSON(ctx, http.MethodPost, string(rpc), request, &reply); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if reply.Error != nil {
		return fmt.Errorf("%s: RPC error %d: %s", method, reply.Error.Code, reply.Error.Message)
	}
	if err := json.Unmarshal(reply.Result, result); err != nil {
		return fmt.Errorf("%s: decode result: %w", method, err)
	}
	return nil
}

type evmRelayReceipt struct {
	Status      hexutil.Uint64 `json:"status"`
	BlockNumber hexutil.Uint64 `json:"blockNumber"`
	GasUsed     hexutil.Uint64 `json:"gasUsed"`
	Logs        []struct {
		Address common.Address `json:"address"`
		Topics  []common.Hash  `json:"topics"`
		Data    hexutil.Bytes  `json:"data"`
	} `json:"logs"`
}

type evmOrderResult struct {
	Trader    common.Address `json:"trader"`
	Nonce     *big.Int       `json:"nonce"`
	Status    string         `json:"status"`
	AmountOut *big.Int       `json:"amount_out,omitempty"`
	Reason    uint8          `json:"skip_reason,omitempty"`
}

func relayEVMBatches(ctx context.Context, m Manifest, rpcURL, marketAddress, fromAddress string, count int) error {
	if rpcURL == "" || !common.IsHexAddress(marketAddress) || !common.IsHexAddress(fromAddress) || count < 1 {
		return errors.New("evm-relay requires -evm-rpc, -evm-market, -relay-from and a positive -relay-batches")
	}
	market, from := common.HexToAddress(marketAddress), common.HexToAddress(fromAddress)
	if market == (common.Address{}) || from == (common.Address{}) {
		return errors.New("market and relayer addresses must be nonzero")
	}
	rpc := evmRelayRPC(rpcURL)
	var chainID hexutil.Uint64
	if err := rpc.call(ctx, "eth_chainId", &chainID); err != nil {
		return err
	}
	if chainID == 0 || chainID > math.MaxInt64 {
		return errors.New("unsupported EVM chain ID")
	}
	if m.Policy.EVMListing != "" {
		chain, contract, err := evmListing(m.Policy.EVMListing)
		if err != nil || chain != int64(chainID) || contract != market {
			return errors.New("relay RPC and market must match the network's EVM listing")
		}
	}
	for i := 0; i < count; i++ {
		if err := relayNextEVMBatch(ctx, m, rpc, market, from, int64(chainID)); err != nil {
			return err
		}
	}
	return nil
}

func relayNextEVMBatch(ctx context.Context, m Manifest, rpc evmRelayRPC, market, from common.Address, chainID int64) error {
	var encoded hexutil.Bytes
	call := map[string]any{"to": market, "data": hexutil.Bytes(executorABI.Methods["nextBatch"].ID)}
	if err := rpc.call(ctx, "eth_call", &encoded, call, "latest"); err != nil {
		return err
	}
	values, err := executorABI.Unpack("nextBatch", encoded)
	if err != nil || len(values) != 1 {
		return errors.New("invalid nextBatch response from EVM market")
	}
	next, ok := values[0].(*big.Int)
	if !ok || !next.IsInt64() || next.Sign() <= 0 || int64(int(next.Int64())) != next.Int64() {
		return errors.New("invalid next EVM batch number")
	}
	number := int(next.Int64())
	certificate, err := waitEVMBatch(ctx, m, number)
	if err != nil {
		return err
	}
	if certificate.ChainID != chainID || certificate.Contract != market {
		return fmt.Errorf("batch %d certificate targets chain %d and market %s", number, certificate.ChainID, certificate.Contract)
	}
	var confirmedNonce, pendingNonce hexutil.Uint64
	if err := rpc.call(ctx, "eth_getTransactionCount", &confirmedNonce, from, "latest"); err != nil {
		return err
	}
	if err := rpc.call(ctx, "eth_getTransactionCount", &pendingNonce, from, "pending"); err != nil {
		return err
	}
	if pendingNonce != confirmedNonce {
		return fmt.Errorf("relayer %s has an outstanding transaction at nonce %d", from, confirmedNonce)
	}
	txArgs := map[string]any{"from": from, "to": market, "data": certificate.Calldata, "nonce": confirmedNonce}
	var txHash common.Hash
	if err := rpc.call(ctx, "eth_sendTransaction", &txHash, txArgs); err != nil {
		return fmt.Errorf("submit EVM batch %d: %w", number, err)
	}
	if txHash == (common.Hash{}) {
		return fmt.Errorf("EVM batch %d submission returned an empty transaction hash", number)
	}
	receipt, err := rpc.waitReceipt(ctx, txHash)
	if err != nil {
		return fmt.Errorf("wait for EVM batch %d (%s): %w", number, txHash, err)
	}
	if receipt.Status != 1 {
		return fmt.Errorf("EVM batch %d reverted (%s)", number, txHash)
	}
	results, err := receipt.orderResults(certificate.EVMBatch)
	if err != nil {
		return fmt.Errorf("EVM batch %d receipt (%s): %w", number, txHash, err)
	}
	fmt.Printf("EVM batch %d executed: lock=%s tx=%s block=%d gas=%d\n", number,
		certificate.LockID, txHash, receipt.BlockNumber, receipt.GasUsed)
	fmt.Println(string(JSON(results)))
	return nil
}

func waitEVMBatch(ctx context.Context, m Manifest, number int) (*evmBatchCertificate, error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		cert, err := fetchEVMBatch(ctx, m, number)
		if !errors.Is(err, errEVMQuorumPending) {
			return cert, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for EVM batch %d signatures: %w", number, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (receipt evmRelayReceipt) orderResults(batch EVMBatch) ([]evmOrderResult, error) {
	executed := executorABI.Events["BatchExecuted"]
	swapped := executorABI.Events["Swapped"]
	skipped := executorABI.Events["OrderSkipped"]
	results := make([]evmOrderResult, 0, len(batch.Orders))
	for _, entry := range receipt.Logs {
		if entry.Address != batch.Contract || len(entry.Topics) == 0 {
			continue
		}
		event := entry.Topics[0]
		if event == executed.ID {
			if len(entry.Topics) == 3 && entry.Topics[1] == common.BigToHash(big.NewInt(int64(batch.Number))) &&
				entry.Topics[2] == batch.LockID && len(results) == len(batch.Orders) {
				return results, nil
			}
			return nil, errors.New("BatchExecuted does not match the certified batch and its order results")
		}
		if event != swapped.ID && event != skipped.ID {
			continue
		}
		if len(results) >= len(batch.Orders) {
			return nil, errors.New("unexpected order event")
		}
		order := batch.Orders[len(results)]
		if len(entry.Topics) < 2 || entry.Topics[1] != common.BytesToHash(order.Trader.Bytes()) {
			return nil, errors.New("order event trader does not match the certified order")
		}
		result := evmOrderResult{Trader: order.Trader, Nonce: order.Nonce}
		if event == swapped.ID {
			values, err := swapped.Inputs.NonIndexed().Unpack(entry.Data)
			if err != nil || len(entry.Topics) != 2 || len(values) != 3 {
				return nil, errors.New("invalid Swapped event")
			}
			if values[0].(bool) != order.Buy || values[1].(*big.Int).Cmp(order.AmountIn) != 0 {
				return nil, errors.New("swap does not match the certified order")
			}
			result.Status = "swapped"
			result.AmountOut = values[2].(*big.Int)
		} else {
			values, err := skipped.Inputs.NonIndexed().Unpack(entry.Data)
			if err != nil || len(entry.Topics) != 3 || len(values) != 1 || entry.Topics[2] != common.BigToHash(order.Nonce) {
				return nil, errors.New("invalid OrderSkipped event")
			}
			result.Status = "skipped"
			result.Reason = values[0].(uint8)
		}
		results = append(results, result)
	}
	return nil, errors.New("missing BatchExecuted event")
}

func (rpc evmRelayRPC) waitReceipt(ctx context.Context, txHash common.Hash) (*evmRelayReceipt, error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		var receipt *evmRelayReceipt
		if err := rpc.call(ctx, "eth_getTransactionReceipt", &receipt, txHash); err != nil {
			return nil, err
		}
		if receipt != nil {
			return receipt, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
