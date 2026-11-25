package cli

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// StakeClient is what the top-up command needs from the chain. The worker's
// ChainClient satisfies it.
type StakeClient interface {
	IsWorkerRegistered(ctx context.Context, worker common.Address) (bool, error)
	IsWorkerSuspended(ctx context.Context, worker common.Address) (bool, error)
	GetWorkerStake(ctx context.Context, worker common.Address) (*big.Int, error)
	GetMinWorkerStake(ctx context.Context) (*big.Int, error)
	TopUpStake(ctx context.Context, amount *big.Int) error
}

// TopUp adds stake to a registered worker. With amount nil it adds exactly the
// shortfall to the on-chain minimum and does nothing when the stake already
// meets it. A slash that leaves the stake below the minimum removes the worker
// from every model's eligible set; topping back up to the minimum restores it
// (unless the worker is suspended).
//
// An explicit amount is staked only after confirm approves it: a typo would
// otherwise lock up the whole sum until deregistration. A nil confirm (no
// terminal) refuses it. The shortfall needs no confirmation.
func (h *Handler) TopUp(ctx context.Context, c StakeClient, amount *big.Int, confirm func(question string) bool) error {
	readCtx, cancelRead := context.WithTimeout(ctx, topUpStepTimeout)
	defer cancelRead()
	registered, err := c.IsWorkerRegistered(readCtx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("check registration: %w", err)
	}
	if !registered {
		return fmt.Errorf("worker %s is not registered: use register, not top-up", h.WorkerAddr.Hex())
	}
	stake, err := c.GetWorkerStake(readCtx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("read stake: %w", err)
	}
	minStake, err := c.GetMinWorkerStake(readCtx)
	if err != nil {
		return fmt.Errorf("read minimum stake: %w", err)
	}
	suspended, err := c.IsWorkerSuspended(readCtx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("check suspension: %w", err)
	}
	fmt.Fprintf(h.Out, "Worker %s stake %s, minimum %s\n", h.WorkerAddr.Hex(), lcai(stake), lcai(minStake))
	if suspended {
		fmt.Fprintln(h.Out, "Note: the worker is suspended; it stays ineligible until the suspension ends, whatever its stake")
	}

	if amount != nil && amount.Sign() > 0 {
		q := fmt.Sprintf("Stake %s more from %s (stake becomes %s)? [y/N] ", lcai(amount), h.WorkerAddr.Hex(), lcai(new(big.Int).Add(stake, amount)))
		if confirm == nil || !confirm(q) {
			return fmt.Errorf("top-up of %s not confirmed, nothing was staked (pass --yes for unattended use)", lcai(amount))
		}
	}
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

	// The transaction's budget starts now, not before the prompt.
	txCtx, cancelTx := context.WithTimeout(ctx, topUpStepTimeout)
	defer cancelTx()
	fmt.Fprintf(h.Out, "Adding %s...\n", lcai(amount))
	if err := c.TopUpStake(txCtx, amount); err != nil {
		return fmt.Errorf("topUpStake: %w", err)
	}
	after, err := c.GetWorkerStake(txCtx, h.WorkerAddr)
	if err != nil {
		return fmt.Errorf("top-up sent but re-reading the stake failed: %w", err)
	}
	fmt.Fprintf(h.Out, "Stake now %s", lcai(after))
	switch {
	case after.Cmp(minStake) >= 0 && suspended:
		fmt.Fprintln(h.Out, " (meets the minimum, but the worker stays ineligible while suspended)")
	case after.Cmp(minStake) >= 0:
		fmt.Fprintln(h.Out, " (meets the minimum: the worker is eligible again)")
	default:
		fmt.Fprintf(h.Out, " (still %s below the minimum)\n", lcai(new(big.Int).Sub(minStake, after)))
	}
	return nil
}

// topUpStepTimeout bounds the reads before the confirmation and, separately,
// the transaction after it.
var topUpStepTimeout = 120 * time.Second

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
