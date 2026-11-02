package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCachedProbe_ReusesResultWithinTTL(t *testing.T) {
	t.Parallel()
	calls := 0
	fail := errors.New("down")
	probe := cachedProbe(time.Hour, func(context.Context) error {
		calls++
		return fail
	})
	assert.ErrorIs(t, probe(context.Background()), fail)
	assert.ErrorIs(t, probe(context.Background()), fail)
	assert.Equal(t, 1, calls)
}

func TestCachedProbe_RechecksAfterTTL(t *testing.T) {
	t.Parallel()
	calls := 0
	probe := cachedProbe(time.Nanosecond, func(context.Context) error {
		calls++
		return nil
	})
	assert.NoError(t, probe(context.Background()))
	time.Sleep(time.Millisecond)
	assert.NoError(t, probe(context.Background()))
	assert.Equal(t, 2, calls)
}
