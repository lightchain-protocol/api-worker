package registration

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
)

type fakePriceClient struct {
	prices  map[[32]byte]*big.Int
	readErr error
	sets    []string
}

func (f *fakePriceClient) GetWorkerPrice(_ context.Context, _ common.Address, id [32]byte) (*big.Int, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	if p, ok := f.prices[id]; ok {
		return p, nil
	}
	return big.NewInt(0), nil
}

func (f *fakePriceClient) SetWorkerPrice(_ context.Context, id [32]byte, price *big.Int) error {
	f.prices[id] = price
	f.sets = append(f.sets, common.Hash(id).Hex()[:10]+"="+price.String())
	return nil
}

func TestEnsurePrices_SetsOnlyChangedPrices(t *testing.T) {
	gpt := crypto.Keccak256Hash([]byte("gpt-oss:20b"))
	qwen := crypto.Keccak256Hash([]byte("qwen3-vl:8b"))
	f := &fakePriceClient{prices: map[[32]byte]*big.Int{gpt: big.NewInt(5), qwen: big.NewInt(7)}}

	EnsurePrices(context.Background(), f, testAddr, map[string]*big.Int{
		"gpt-oss:20b": big.NewInt(5), // already on chain
		"qwen3-vl:8b": big.NewInt(0), // cleared back to the governance fee
	}, newLogger())

	assert.Equal(t, []string{qwen.Hex()[:10] + "=0"}, f.sets)
}

func TestEnsurePrices_ReadFailureSendsNothing(t *testing.T) {
	f := &fakePriceClient{prices: map[[32]byte]*big.Int{}, readErr: errors.New("rpc down")}
	EnsurePrices(context.Background(), f, testAddr, map[string]*big.Int{"gpt-oss:20b": big.NewInt(1)}, newLogger())
	assert.Empty(t, f.sets)
}

// deadlineClient records each SetWorkerPrice call's deadline.
type deadlineClient struct {
	fakePriceClient
	deadlines []time.Time
}

func (d *deadlineClient) SetWorkerPrice(ctx context.Context, id [32]byte, price *big.Int) error {
	dl, _ := ctx.Deadline()
	d.deadlines = append(d.deadlines, dl)
	return d.fakePriceClient.SetWorkerPrice(ctx, id, price)
}

func TestEnsurePrices_EachModelGetsItsOwnDeadline(t *testing.T) {
	d := &deadlineClient{fakePriceClient: fakePriceClient{prices: map[[32]byte]*big.Int{}}}
	start := time.Now()
	EnsurePrices(context.Background(), d, testAddr, map[string]*big.Int{
		"a": big.NewInt(1), "b": big.NewInt(2),
	}, newLogger())
	assert.Len(t, d.deadlines, 2)
	for _, dl := range d.deadlines {
		assert.WithinDuration(t, start.Add(priceTimeout), dl, 5*time.Second)
	}
}
