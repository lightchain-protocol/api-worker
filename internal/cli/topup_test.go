package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

type fakeStake struct {
	registered bool
	suspended  bool
	stake, min *big.Int
	sent       []*big.Int
	sendErr    error
	txLeft     time.Duration // time left on the tx context when TopUpStake ran (-1: no deadline)
}

func (f *fakeStake) IsWorkerRegistered(context.Context, common.Address) (bool, error) {
	return f.registered, nil
}
func (f *fakeStake) GetWorkerStake(context.Context, common.Address) (*big.Int, error) {
	return new(big.Int).Set(f.stake), nil
}
func (f *fakeStake) IsWorkerSuspended(context.Context, common.Address) (bool, error) {
	return f.suspended, nil
}
func (f *fakeStake) GetMinWorkerStake(context.Context) (*big.Int, error) { return f.min, nil }
func (f *fakeStake) TopUpStake(ctx context.Context, amount *big.Int) error {
	f.txLeft = -1
	if d, ok := ctx.Deadline(); ok {
		f.txLeft = time.Until(d)
	}
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sent = append(f.sent, amount)
	f.stake = new(big.Int).Add(f.stake, amount)
	return nil
}

func topUpHandler(out *bytes.Buffer) *Handler {
	return &Handler{WorkerAddr: common.HexToAddress("0xB945"), Out: out, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestTopUp_DefaultAddsShortfallAfterSlash(t *testing.T) {
	f := &fakeStake{registered: true, stake: lcaiWei(4750), min: lcaiWei(5000)}
	var out bytes.Buffer
	if err := topUpHandler(&out).TopUp(context.Background(), f, nil, yes); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || f.sent[0].Cmp(lcaiWei(250)) != 0 {
		t.Fatalf("sent %v, want exactly 250 LCAI", f.sent)
	}
	if !strings.Contains(out.String(), "eligible again") {
		t.Fatalf("output does not confirm recovery:\n%s", out.String())
	}
}

func TestTopUp_DefaultNoopAtMinimum(t *testing.T) {
	f := &fakeStake{registered: true, stake: lcaiWei(5000), min: lcaiWei(5000)}
	var out bytes.Buffer
	if err := topUpHandler(&out).TopUp(context.Background(), f, nil, yes); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 0 {
		t.Fatalf("sent %v at the minimum, want nothing", f.sent)
	}
}

func TestTopUp_ExplicitAmount(t *testing.T) {
	f := &fakeStake{registered: true, stake: lcaiWei(5000), min: lcaiWei(5000)}
	var out bytes.Buffer
	if err := topUpHandler(&out).TopUp(context.Background(), f, lcaiWei(100), yes); err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || f.sent[0].Cmp(lcaiWei(100)) != 0 {
		t.Fatalf("sent %v, want 100 LCAI", f.sent)
	}
}

func TestTopUp_ExplicitAmountStillShort(t *testing.T) {
	f := &fakeStake{registered: true, stake: lcaiWei(4000), min: lcaiWei(5000)}
	var out bytes.Buffer
	if err := topUpHandler(&out).TopUp(context.Background(), f, lcaiWei(100), yes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "900 LCAI below the minimum") {
		t.Fatalf("output does not report the remaining shortfall:\n%s", out.String())
	}
}

func TestTopUp_Refusals(t *testing.T) {
	var out bytes.Buffer
	h := topUpHandler(&out)
	if err := h.TopUp(context.Background(), &fakeStake{stake: lcaiWei(0), min: lcaiWei(5000)}, nil, yes); err == nil {
		t.Fatal("unregistered worker: want an error")
	}
	f := &fakeStake{registered: true, stake: lcaiWei(1), min: lcaiWei(5000)}
	if err := h.TopUp(context.Background(), f, big.NewInt(0), yes); err == nil || len(f.sent) != 0 {
		t.Fatalf("zero amount: err %v sent %v, want refusal", err, f.sent)
	}
	f.sendErr = errors.New("reverted")
	if err := h.TopUp(context.Background(), f, nil, yes); err == nil {
		t.Fatal("reverted tx: want an error")
	}
}

func yes(string) bool { return true }

func TestTopUp_ExplicitAmountNeedsConfirmation(t *testing.T) {
	var asked string
	f := &fakeStake{registered: true, stake: lcaiWei(5000), min: lcaiWei(5000)}
	var out bytes.Buffer
	err := topUpHandler(&out).TopUp(context.Background(), f, lcaiWei(50000), func(q string) bool { asked = q; return false })
	if err == nil || len(f.sent) != 0 {
		t.Fatalf("declined: err %v sent %v, want refusal and nothing sent", err, f.sent)
	}
	if !strings.Contains(asked, "50000 LCAI") {
		t.Fatalf("question %q does not name the amount", asked)
	}
	if err := topUpHandler(&out).TopUp(context.Background(), f, lcaiWei(100), nil); err == nil || len(f.sent) != 0 {
		t.Fatalf("no way to ask: err %v sent %v, want refusal", err, f.sent)
	}
}

// Time spent at the prompt must not come out of the transaction's budget: a
// receipt wait cut short reports failure for a stake that landed, and a
// rerun stakes twice.
func TestTopUp_PromptTimeDoesNotEatTheTxBudget(t *testing.T) {
	defer func(d time.Duration) { topUpStepTimeout = d }(topUpStepTimeout)
	topUpStepTimeout = 300 * time.Millisecond
	f := &fakeStake{registered: true, stake: lcaiWei(5000), min: lcaiWei(5000)}
	var out bytes.Buffer
	slowYes := func(string) bool { time.Sleep(200 * time.Millisecond); return true }
	if err := topUpHandler(&out).TopUp(context.Background(), f, lcaiWei(100), slowYes); err != nil {
		t.Fatal(err)
	}
	if f.txLeft <= 200*time.Millisecond {
		t.Fatalf("tx context had %v left after the prompt, want a fresh bounded budget", f.txLeft)
	}
}

func TestTopUp_ShortfallNeedsNoConfirmation(t *testing.T) {
	f := &fakeStake{registered: true, stake: lcaiWei(4750), min: lcaiWei(5000)}
	var out bytes.Buffer
	if err := topUpHandler(&out).TopUp(context.Background(), f, nil, nil); err != nil || len(f.sent) != 1 {
		t.Fatalf("err %v sent %v, want the shortfall sent without asking", err, f.sent)
	}
}

func TestTopUp_SuspendedWorkerIsTold(t *testing.T) {
	f := &fakeStake{registered: true, suspended: true, stake: lcaiWei(4750), min: lcaiWei(5000)}
	var out bytes.Buffer
	if err := topUpHandler(&out).TopUp(context.Background(), f, nil, yes); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "eligible again") || !strings.Contains(out.String(), "suspended") {
		t.Fatalf("output must say the worker stays ineligible while suspended:\n%s", out.String())
	}
}

func TestParseLCAI(t *testing.T) {
	for in, want := range map[string]string{
		"250": "250000000000000000000", "0.5": "500000000000000000", ".25": "250000000000000000",
		"1.000000000000000001": "1000000000000000001",
	} {
		got, err := ParseLCAI(in)
		if err != nil || got.String() != want {
			t.Errorf("ParseLCAI(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".", "1.", "-1", "1e3", "1,000", "0x10", "1.0000000000000000001"} {
		if _, err := ParseLCAI(in); err == nil {
			t.Errorf("ParseLCAI(%q): want an error", in)
		}
	}
}
