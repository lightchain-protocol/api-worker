package registration

import (
	"context"
	"log/slog"
	"math/big"
	"sort"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// priceTimeout bounds one model's declaration: the read, and the tx with its
// wait until mined. Each model gets its own, so a slow block cannot use up
// the time of the models after it.
const priceTimeout = 30 * time.Second

// PriceClient is the chain surface EnsurePrices needs (SessionManager).
type PriceClient interface {
	GetWorkerPrice(ctx context.Context, worker common.Address, modelID [32]byte) (*big.Int, error)
	SetWorkerPrice(ctx context.Context, modelID [32]byte, price *big.Int) error
}

// EnsurePrices declares WORKER_PRICES on chain: for every configured model
// whose on-chain price differs, one setWorkerPrice tx. A model left out of
// prices is not touched, so a price set by hand (cast send) survives a
// restart; listing it as 0 clears it back to the governance fee.
//
// Best-effort like EnsureCapabilities: a failure is logged and the worker
// comes up anyway. It then claims at whatever price the chain holds, and
// SessionManager enforces the consumer's cap against that price at claim.
func EnsurePrices(ctx context.Context, client PriceClient, worker common.Address, prices map[string]*big.Int, logger *slog.Logger) {
	names := make([]string, 0, len(prices))
	for name := range prices {
		names = append(names, name)
	}
	sort.Strings(names) // deterministic tx order
	for _, name := range names {
		ensurePrice(ctx, client, worker, name, prices[name], logger)
	}
}

func ensurePrice(ctx context.Context, client PriceClient, worker common.Address, name string, want *big.Int, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(ctx, priceTimeout)
	defer cancel()
	modelID := crypto.Keccak256Hash([]byte(name))
	current, err := client.GetWorkerPrice(ctx, worker, modelID)
	if err != nil {
		logger.Warn("worker price read failed; skipping declaration", "model", name, "error", err)
		return
	}
	if current.Cmp(want) == 0 {
		return
	}
	if err := client.SetWorkerPrice(ctx, modelID, want); err != nil {
		// A tx broadcast before the deadline may still land; the next start
		// reads the price back and only resends if it did not.
		logger.Warn("setWorkerPrice failed or not confirmed", "model", name, "price", want.String(), "error", err)
		return
	}
	logger.Info("declared worker price on-chain", "model", name, "priceWei", want.String(), "previousWei", current.String())
}
