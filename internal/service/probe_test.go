package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCachedProbe_ReusesSuccessWithinTTL(t *testing.T) {
	t.Parallel()
	calls := 0
	probe := cachedProbe(time.Hour, func(context.Context) error {
		calls++
		return nil
	})
	assert.NoError(t, probe(context.Background()))
	assert.NoError(t, probe(context.Background()))
	assert.Equal(t, 1, calls)
}

func TestCachedProbe_RechecksAfterAFailure(t *testing.T) {
	t.Parallel()
	calls := 0
	fail := errors.New("down")
	results := []error{fail, nil, fail}
	probe := cachedProbe(time.Hour, func(context.Context) error {
		calls++
		return results[calls-1]
	})
	assert.ErrorIs(t, probe(context.Background()), fail)
	assert.NoError(t, probe(context.Background()), "a failure is checked again at once")
	assert.NoError(t, probe(context.Background()), "and the success is then reused")
	assert.Equal(t, 2, calls)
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
