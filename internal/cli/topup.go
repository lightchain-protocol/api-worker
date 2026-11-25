package cli

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

// StakeClient is what the top-up command needs from the chain. The worker's
// ChainClient satisfies it.
type StakeClient interface {
	IsWorkerRegistered(ctx context.Context, worker common.Address) (bool, error)
	GetWorkerStake(ctx context.Context, worker common.Address) (*big.Int, error)
	GetMinWorkerStake(ctx context.Context) (*big.Int, error)
	TopUpStake(ctx context.Context, amount *big.Int) error
}

// TopUp adds stake to a registered worker. With amount nil it adds exactly the
// shortfall to the on-chain minimum and does nothing when the stake already
// meets it. A slash that leaves the stake below the minimum removes the worker
// from every model's eligible set; topping back up to the minimum restores it
// (unless the worker is suspended).
func (h *Handler) TopUp(ctx context.Context, c StakeClient, amount *big.Int) error {
	registered, err := c.IsWorkerRegistered(ctx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("check registration: %w", err)
	}
	if !registered {
		return fmt.Errorf("worker %s is not registered: use register, not top-up", h.WorkerAddr.Hex())
	}
	stake, err := c.GetWorkerStake(ctx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("read stake: %w", err)
	}
	minStake, err := c.GetMinWorkerStake(ctx)
	if err != nil {
		return fmt.Errorf("read minimum stake: %w", err)
	}
	fmt.Fprintf(h.Out, "Worker %s stake %s, minimum %s\n", h.WorkerAddr.Hex(), lcai(stake), lcai(minStake))

	if amount == nil {
		if stake.Cmp(minStake) >= 0 {
			fmt.Fprintln(h.Out, "Stake already meets the minimum, nothing to do (pass --amount to add more)")
			return nil
		}
		amount = new(big.Int).Sub(minStake, stake)
	}
	if amount.Sign() <= 0 {
		return fmt.Errorf("top-up amount must be positive")
	}

	fmt.Fprintf(h.Out, "Adding %s...\n", lcai(amount))
	if err := c.TopUpStake(ctx, amount); err != nil {
		return fmt.Errorf("topUpStake: %w", err)
	}
	after, err := c.GetWorkerStake(ctx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("top-up sent but re-reading the stake failed: %w", err)
	}
	fmt.Fprintf(h.Out, "Stake now %s", lcai(after))
	if after.Cmp(minStake) >= 0 {
		fmt.Fprintln(h.Out, " (meets the minimum: the worker is eligible again unless suspended)")
	} else {
		fmt.Fprintf(h.Out, " (still %s below the minimum)\n", lcai(new(big.Int).Sub(minStake, after)))
	}
	return nil
}

// ParseLCAI parses a decimal LCAI amount ("250", "0.5") into wei. At most 18
// decimal places; no sign, exponent or thousands separators.
func ParseLCAI(s string) (*big.Int, error) {
	s = strings.TrimSpace(s)
	whole, frac, hasDot := strings.Cut(s, ".")
	if s == "" || (whole == "" && frac == "") || (hasDot && frac == "") || len(frac) > 18 {
		return nil, fmt.Errorf("invalid LCAI amount %q", s)
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return nil, fmt.Errorf("invalid LCAI amount %q", s)
		}
	}
	if whole == "" {
		whole = "0"
	}
	v, _ := new(big.Int).SetString(whole+frac+strings.Repeat("0", 18-len(frac)), 10)
	return v, nil
}
