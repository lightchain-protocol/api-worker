package sortition

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/lightchain/worker/internal/chain"
	"github.com/lightchain/worker/internal/pipeline"
)

// ── test doubles ─────────────────────────────────────────────────────────────

// mockServeClient is the test double for ServeClient.
type mockServeClient struct {
	head          chain.HeadInfo
	jobSubmitted  []chain.JobSubmittedEvent
	encWorkerKeys map[uint64][]byte // sessionID → encWorkerKey
	blobInfos     map[uint64]mockBlobInfo
	sessionInfos  map[uint64]chain.SessionInfo
	headErr       error
	filterErr     error
	// encWorkerKeyErrOverride, keyed by sessionID, forces GetSessionEncWorkerKey
	// to always return the given error (takes priority over encWorkerKeys).
	// Used to model a session that never becomes Active again.
	encWorkerKeyErrOverride map[uint64]error
}

type mockBlobInfo struct {
	promptHash  common.Hash
	submitBlock uint64
}

func (m *mockServeClient) Head(_ context.Context) (chain.HeadInfo, error) {
	return m.head, m.headErr
}

func (m *mockServeClient) FilterJobSubmitted(_ context.Context, lo, hi uint64) ([]chain.JobSubmittedEvent, error) {
	if m.filterErr != nil {
		return nil, m.filterErr
	}
	var out []chain.JobSubmittedEvent
	for _, ev := range m.jobSubmitted {
		if ev.BlockNumber >= lo && ev.BlockNumber <= hi {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (m *mockServeClient) GetJobBlobInfo(_ context.Context, jobID uint64) (common.Hash, common.Hash, uint64, uint64, error) {
	if r, ok := m.blobInfos[jobID]; ok {
		return r.promptHash, common.Hash{}, r.submitBlock, 0, nil
	}
	return common.Hash{}, common.Hash{}, 0, 0, errors.New("no blob info")
}

func (m *mockServeClient) GetSessionInfo(_ context.Context, sessionID uint64) (chain.SessionInfo, error) {
	if si, ok := m.sessionInfos[sessionID]; ok {
		return si, nil
	}
	return chain.SessionInfo{}, errors.New("no session info")
}

func (m *mockServeClient) GetSessionEncWorkerKey(_ context.Context, sessionID uint64) ([]byte, error) {
	if err, ok := m.encWorkerKeyErrOverride[sessionID]; ok {
		return nil, err
	}
	if key, ok := m.encWorkerKeys[sessionID]; ok {
		return key, nil
	}
	return nil, errors.New("no enc worker key")
}

// mockKeyChecker is the test double for KeyChecker.
type mockKeyChecker struct {
	canDecrypt bool
}

func (m *mockKeyChecker) CanDecryptSessionKey(_ []byte) bool {
	return m.canDecrypt
}

// mockJobSink is the test double for JobSink.
// Access captured payloads via received().
type mockJobSink struct {
	mu       sync.Mutex
	payloads []pipeline.JobPayload
}

func (m *mockJobSink) HandleJobPayload(_ context.Context, payload pipeline.JobPayload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.payloads = append(m.payloads, payload)
	return nil
}

func (m *mockJobSink) received() []pipeline.JobPayload {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]pipeline.JobPayload, len(m.payloads))
	copy(out, m.payloads)
	return out
}

// ── helpers ───────────────────────────────────────────────────────────────────

var (
	testMyWorker    = common.HexToAddress("0x0000000000000000000000000000000000000002")
	testOtherWorker = common.HexToAddress("0x0000000000000000000000000000000000000003")
)

// newJW builds a JobWatcher backed by a fresh CursorStore with syncServe=true
// for deterministic tests (HandleJobPayload is called synchronously, not in a
// goroutine). Returns the watcher and its CursorStore for cursor assertions.
func newJW(t *testing.T, mc *mockServeClient, kc *mockKeyChecker, sink *mockJobSink, counter *atomic.Int32) (*JobWatcher, *CursorStore) {
	t.Helper()
	cs, err := NewCursorStore(t.TempDir())
	require.NoError(t, err)
	return NewJobWatcher(JobWatcherOpts{
		Client:        mc,
		KeyChecker:    kc,
		Sink:          sink,
		Cursor:        cs,
		Worker:        testMyWorker,
		JobCounter:    counter,
		MaxConcurrent: 4,
		ChunkSize:     5000,
		Confirmations: 0,
		Logger:        testLogger(t),
		syncServe:     true,
	}), cs
}

// ── tests ─────────────────────────────────────────────────────────────────────

// TestJobWatcher_ServesOnlyMyJobs verifies that RunOnce serves exactly the
// mine event (Worker == me) with all payload fields correctly populated, and
// silently skips the other-worker event.
func TestJobWatcher_ServesOnlyMyJobs(t *testing.T) {
	var counter atomic.Int32

	var modelBytes [32]byte
	copy(modelBytes[:], []byte("test-model"))
	consumer := common.HexToAddress("0x0000000000000000000000000000000000000004")
	promptHash := common.HexToHash("0xbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeef")

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 100},
		jobSubmitted: []chain.JobSubmittedEvent{
			{JobID: 1, SessionID: 10, Worker: testMyWorker, BlockNumber: 50},
			{JobID: 2, SessionID: 11, Worker: testOtherWorker, BlockNumber: 51},
		},
		encWorkerKeys: map[uint64][]byte{
			10: []byte("encKey"),
		},
		blobInfos: map[uint64]mockBlobInfo{
			1: {promptHash: promptHash, submitBlock: 50},
		},
		sessionInfos: map[uint64]chain.SessionInfo{
			10: {User: consumer, ModelID: modelBytes, Worker: testMyWorker, Status: 1},
		},
	}
	sink := &mockJobSink{}
	jw, _ := newJW(t, mc, &mockKeyChecker{canDecrypt: true}, sink, &counter)

	require.NoError(t, jw.RunOnce(context.Background()))

	payloads := sink.received()
	require.Len(t, payloads, 1, "should serve exactly one job (mine only, not other-worker)")

	p := payloads[0]
	require.Equal(t, uint64(1), p.JobID)
	require.Equal(t, uint64(10), p.SessionID)
	require.Equal(t, consumer, p.Consumer)
	require.Equal(t, testMyWorker, p.Worker)
	require.Equal(t, promptHash, p.PromptBlobHash)
	require.Equal(t, uint64(50), p.BlockNumber)
	require.Equal(t, "10-1", p.CorrelationID)

	// ModelID must be bare lowercase hex without "0x" prefix — matching the
	// dispatcher's common.Bytes2Hex(sess.ModelID[:]) format.
	wantModelID := hex.EncodeToString(modelBytes[:])
	require.Equal(t, wantModelID, p.ModelID, "ModelID must be bare lowercase hex (no 0x prefix)")
	require.False(t, strings.HasPrefix(p.ModelID, "0x"), "ModelID must not carry a 0x prefix")
}

// TestJobWatcher_SkipsUndecryptableKey verifies that when CanDecryptSessionKey
// returns false, the sink is NOT called and the cursor still advances to
// safeHead (the job is skipped, not retried forever).
func TestJobWatcher_SkipsUndecryptableKey(t *testing.T) {
	var counter atomic.Int32

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 100},
		jobSubmitted: []chain.JobSubmittedEvent{
			{JobID: 1, SessionID: 10, Worker: testMyWorker, BlockNumber: 50},
		},
		encWorkerKeys: map[uint64][]byte{
			10: []byte("encKey"),
		},
		blobInfos: map[uint64]mockBlobInfo{
			1: {promptHash: common.HexToHash("0xdead"), submitBlock: 50},
		},
		sessionInfos: map[uint64]chain.SessionInfo{
			10: {User: common.HexToAddress("0x5"), Worker: testMyWorker, Status: 1},
		},
	}
	sink := &mockJobSink{}
	// canDecrypt=false → key belongs to a different worker, skip the job.
	jw, cs := newJW(t, mc, &mockKeyChecker{canDecrypt: false}, sink, &counter)

	require.NoError(t, jw.RunOnce(context.Background()))

	require.Empty(t, sink.received(), "sink must not be called when session key is undecryptable")

	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(100), got, "cursor must advance to safeHead even when job is skipped")
}

// TestJobWatcher_CapacityStopsAndRetries verifies that when jobCounter is at
// MaxConcurrent, RunOnce stops WITHOUT advancing the cursor past the un-served
// event, so the next pass rescans and retries the same event.
func TestJobWatcher_CapacityStopsAndRetries(t *testing.T) {
	var counter atomic.Int32
	counter.Store(4) // at cap (== MaxConcurrent=4)

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 100},
		jobSubmitted: []chain.JobSubmittedEvent{
			{JobID: 1, SessionID: 10, Worker: testMyWorker, BlockNumber: 20},
		},
		encWorkerKeys: map[uint64][]byte{10: []byte("encKey")},
		blobInfos: map[uint64]mockBlobInfo{
			1: {promptHash: common.HexToHash("0xdead"), submitBlock: 20},
		},
		sessionInfos: map[uint64]chain.SessionInfo{
			10: {User: common.HexToAddress("0x5"), Worker: testMyWorker, Status: 1},
		},
	}
	sink := &mockJobSink{}
	jw, cs := newJW(t, mc, &mockKeyChecker{canDecrypt: true}, sink, &counter)

	require.NoError(t, jw.RunOnce(context.Background()))

	require.Empty(t, sink.received(), "sink must not be called when at capacity")

	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	// cursor must be set to ev.BlockNumber-1 = 19; NOT advanced to safeHead (100).
	// Next pass rescans from block 20 and retries the event.
	require.Equal(t, uint64(19), got, "cursor must be just before the un-served event's block")
}

// TestJobWatcher_TransientLookupError_StopsAndRetries verifies that a transient
// chain-read error on a mine event (here GetSessionEncWorkerKey failing) does
// NOT drop the already-assigned job: RunOnce stops WITHOUT advancing the cursor
// past the event, so the next pass rescans and retries it. This is the opposite
// of the undecryptable-key case (permanent), which advances the cursor.
func TestJobWatcher_TransientLookupError_StopsAndRetries(t *testing.T) {
	var counter atomic.Int32

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 100},
		jobSubmitted: []chain.JobSubmittedEvent{
			{JobID: 1, SessionID: 10, Worker: testMyWorker, BlockNumber: 20},
		},
		// encWorkerKeys deliberately EMPTY → GetSessionEncWorkerKey returns an
		// error (models a transient RPC failure reading data the JobSubmitted
		// event proves exists on-chain), which must trigger stop-and-retry.
		encWorkerKeys: map[uint64][]byte{},
		blobInfos: map[uint64]mockBlobInfo{
			1: {promptHash: common.HexToHash("0xdead"), submitBlock: 20},
		},
		sessionInfos: map[uint64]chain.SessionInfo{
			10: {User: common.HexToAddress("0x5"), Worker: testMyWorker, Status: 1},
		},
	}
	sink := &mockJobSink{}
	jw, cs := newJW(t, mc, &mockKeyChecker{canDecrypt: true}, sink, &counter)

	require.NoError(t, jw.RunOnce(context.Background()))

	require.Empty(t, sink.received(), "sink must not be called on a transient lookup error")

	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	// Transient error → cursor set to ev.BlockNumber-1 = 19 (NOT advanced to
	// safeHead 100), so the next pass rescans block 20 and retries the job.
	require.Equal(t, uint64(19), got, "cursor must not advance past the un-served event on a transient error")
}

// TestJobWatcher_AdvancesCursorWhenNoneMine verifies that when there are no
// mine events in the range, the cursor still advances to safeHead.
func TestJobWatcher_AdvancesCursorWhenNoneMine(t *testing.T) {
	var counter atomic.Int32

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 50},
		jobSubmitted: []chain.JobSubmittedEvent{
			{JobID: 1, SessionID: 10, Worker: testOtherWorker, BlockNumber: 25},
			{JobID: 2, SessionID: 11, Worker: testOtherWorker, BlockNumber: 30},
		},
	}
	sink := &mockJobSink{}
	jw, cs := newJW(t, mc, &mockKeyChecker{canDecrypt: true}, sink, &counter)

	require.NoError(t, jw.RunOnce(context.Background()))

	require.Empty(t, sink.received(), "no jobs served when none are mine")

	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(50), got, "cursor must advance to safeHead even with no mine events")
}

// TestJobWatcher_SessionNotActive_BoundedRetryThenSkip verifies that a job
// whose session key read keeps returning chain.ErrSessionNotActive is
// retried at most SessionRetryLimit passes (stop-and-retry, cursor parked
// before the event) and then skipped (cursor advances past it) on the final
// pass — and that a later job reachable in that same pass is then served.
// This is the wedge fix: one session that never returns to Active must not
// starve every job behind it forever.
func TestJobWatcher_SessionNotActive_BoundedRetryThenSkip(t *testing.T) {
	var counter atomic.Int32
	const retryLimit = 3

	consumer := common.HexToAddress("0x0000000000000000000000000000000000000004")
	promptHash := common.HexToHash("0xbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeefbeef")

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 100},
		jobSubmitted: []chain.JobSubmittedEvent{
			// job 1's session never comes back Active.
			{JobID: 1, SessionID: 10, Worker: testMyWorker, BlockNumber: 20},
			// job 2 is healthy and reachable once job 1 is given up on.
			{JobID: 2, SessionID: 11, Worker: testMyWorker, BlockNumber: 30},
		},
		encWorkerKeyErrOverride: map[uint64]error{
			10: fmt.Errorf("session %d: %w (status=2)", 10, chain.ErrSessionNotActive),
		},
		encWorkerKeys: map[uint64][]byte{
			11: []byte("encKey"),
		},
		blobInfos: map[uint64]mockBlobInfo{
			2: {promptHash: promptHash, submitBlock: 30},
		},
		sessionInfos: map[uint64]chain.SessionInfo{
			11: {User: consumer, Worker: testMyWorker, Status: 1},
		},
	}
	sink := &mockJobSink{}
	cs, err := NewCursorStore(t.TempDir())
	require.NoError(t, err)
	jw := NewJobWatcher(JobWatcherOpts{
		Client:            mc,
		KeyChecker:        &mockKeyChecker{canDecrypt: true},
		Sink:              sink,
		Cursor:            cs,
		Worker:            testMyWorker,
		JobCounter:        &counter,
		MaxConcurrent:     4,
		ChunkSize:         5000,
		Confirmations:     0,
		SessionRetryLimit: retryLimit,
		Logger:            testLogger(t),
		syncServe:         true,
	})

	// Passes 1..retryLimit-1: still under the bound, so job 1 stop-and-retries
	// and RunOnce returns before ever reaching job 2.
	for i := 1; i < retryLimit; i++ {
		require.NoError(t, jw.RunOnce(context.Background()))
		require.Empty(t, sink.received(), "pass %d: nothing must be served while session 10 is stuck", i)
		got, gErr := cs.Get(cursorJobSubmitted)
		require.NoError(t, gErr)
		require.Equal(t, uint64(19), got, "pass %d: cursor must stay parked before job 1's block", i)
	}

	// Final pass: the bound is hit, job 1 is given up on (continue, not
	// stop-and-retry), so the loop proceeds to job 2 in the same pass.
	require.NoError(t, jw.RunOnce(context.Background()))

	payloads := sink.received()
	require.Len(t, payloads, 1, "job 2 must be served once job 1 is given up on")
	require.Equal(t, uint64(2), payloads[0].JobID)

	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(100), got, "cursor must advance to safeHead after giving up on job 1")
}

// TestJobWatcher_PlainRPCError_NeverGivesUp verifies that the bounded-retry
// skip is scoped to chain.ErrSessionNotActive only: an ordinary transient RPC
// error on GetSessionEncWorkerKey keeps stop-and-retrying forever, even past
// SessionRetryLimit passes, because it never satisfies errors.Is(err,
// chain.ErrSessionNotActive).
func TestJobWatcher_PlainRPCError_NeverGivesUp(t *testing.T) {
	var counter atomic.Int32
	const retryLimit = 2 // deliberately small to prove RPC errors ignore it

	mc := &mockServeClient{
		head: chain.HeadInfo{Number: 100},
		jobSubmitted: []chain.JobSubmittedEvent{
			{JobID: 1, SessionID: 10, Worker: testMyWorker, BlockNumber: 20},
		},
		// encWorkerKeys deliberately empty → GetSessionEncWorkerKey returns the
		// mock's generic "no enc worker key" error, which does NOT satisfy
		// errors.Is(_, chain.ErrSessionNotActive).
	}
	sink := &mockJobSink{}
	cs, err := NewCursorStore(t.TempDir())
	require.NoError(t, err)
	jw := NewJobWatcher(JobWatcherOpts{
		Client:            mc,
		KeyChecker:        &mockKeyChecker{canDecrypt: true},
		Sink:              sink,
		Cursor:            cs,
		Worker:            testMyWorker,
		JobCounter:        &counter,
		MaxConcurrent:     4,
		ChunkSize:         5000,
		Confirmations:     0,
		SessionRetryLimit: retryLimit,
		Logger:            testLogger(t),
		syncServe:         true,
	})

	for i := 1; i <= retryLimit+3; i++ {
		require.NoError(t, jw.RunOnce(context.Background()))
		require.Empty(t, sink.received(), "pass %d: job must never be served on a plain RPC error", i)
		got, gErr := cs.Get(cursorJobSubmitted)
		require.NoError(t, gErr)
		require.Equal(t, uint64(19), got, "pass %d: cursor must stay parked (no skip) past retryLimit", i)
	}
}

// pipelineSink mimics pipeline.HandleJobPayload's accounting: the shared
// counter moves once the job's goroutine runs, and the job holds its slot
// until release is closed.
type pipelineSink struct {
	counter *atomic.Int32
	release chan struct{}
	mu      sync.Mutex
	jobs    []uint64
}

func (p *pipelineSink) HandleJobPayload(_ context.Context, payload pipeline.JobPayload) error {
	p.counter.Add(1)
	defer p.counter.Add(-1)
	p.mu.Lock()
	p.jobs = append(p.jobs, payload.JobID)
	p.mu.Unlock()
	<-p.release
	return nil
}

func (p *pipelineSink) started() []uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]uint64(nil), p.jobs...)
}

// asyncJW builds a JobWatcher that serves in goroutines, as in production.
func asyncJW(t *testing.T, mc *mockServeClient, sink JobSink, counter *atomic.Int32, maxJobs int) (*JobWatcher, *CursorStore) {
	t.Helper()
	cs, err := NewCursorStore(t.TempDir())
	require.NoError(t, err)
	return NewJobWatcher(JobWatcherOpts{
		Client: mc, KeyChecker: &mockKeyChecker{canDecrypt: true}, Sink: sink, Cursor: cs,
		Worker: testMyWorker, JobCounter: counter, MaxConcurrent: maxJobs, ChunkSize: 5000,
		Logger: testLogger(t),
	}), cs
}

// sixJobs returns a client with jobs 1..n for this worker, job i at block 20+i
// (or all at block 20 when sameBlock).
func sixJobs(n uint64, sameBlock bool) *mockServeClient {
	evts := make([]chain.JobSubmittedEvent, 0, n)
	blobs := make(map[uint64]mockBlobInfo, n)
	for i := uint64(1); i <= n; i++ {
		block := 20 + i
		if sameBlock {
			block = 20
		}
		evts = append(evts, chain.JobSubmittedEvent{JobID: i, SessionID: 10, Worker: testMyWorker, BlockNumber: block})
		blobs[i] = mockBlobInfo{promptHash: common.BigToHash(new(big.Int).SetUint64(i)), submitBlock: block}
	}
	return &mockServeClient{
		head:          chain.HeadInfo{Number: 100},
		jobSubmitted:  evts,
		encWorkerKeys: map[uint64][]byte{10: []byte("encKey")},
		blobInfos:     blobs,
		sessionInfos: map[uint64]chain.SessionInfo{
			10: {User: common.HexToAddress("0x5"), Worker: testMyWorker, Status: 1},
		},
	}
}

func waitStarted(t *testing.T, sink *pipelineSink, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return len(sink.started()) == n }, 2*time.Second, time.Millisecond)
	require.Never(t, func() bool { return len(sink.started()) > n }, 50*time.Millisecond, time.Millisecond)
}

// TestJobWatcher_PassFillsCapacityExactly: one pass starts exactly
// MaxConcurrent jobs, whether or not their goroutines have reached the
// pipeline's counter yet, and never counts a job twice.
func TestJobWatcher_PassFillsCapacityExactly(t *testing.T) {
	var counter atomic.Int32
	sink := &pipelineSink{counter: &counter, release: make(chan struct{})}
	jw, cs := asyncJW(t, sixJobs(6, false), sink, &counter, 4)

	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 4)
	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(24), got, "stopped before job 5's block")

	// slots still held: a second pass starts nothing
	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 4)

	close(sink.release)
	require.Eventually(t, func() bool { return counter.Load() == 0 && jw.launched.Load() == 0 }, 2*time.Second, time.Millisecond)
	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 6)
	require.ElementsMatch(t, []uint64{1, 2, 3, 4, 5, 6}, sink.started(), "each job once")
}

// TestJobWatcher_EarlierPassJobsHoldTheirSlots: jobs started by an earlier
// pass and still running leave only the remaining slots to a later pass.
func TestJobWatcher_EarlierPassJobsHoldTheirSlots(t *testing.T) {
	var counter atomic.Int32
	sink := &pipelineSink{counter: &counter, release: make(chan struct{})}
	defer close(sink.release)
	mc := sixJobs(6, false)
	all := mc.jobSubmitted
	mc.jobSubmitted = all[:3]
	jw, _ := asyncJW(t, mc, sink, &counter, 4)

	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 3)

	for i := 3; i < 6; i++ {
		all[i].BlockNumber = 150 // submitted after pass 1's cursor
	}
	mc.jobSubmitted = all
	mc.head.Number = 200
	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 4)
}

// TestJobWatcher_CapacityStopDoesNotReserveEarlierJobsInBlock: a stop in a
// block rescans the whole block next pass, without re-serving the jobs
// before the stop.
func TestJobWatcher_CapacityStopDoesNotReserveEarlierJobsInBlock(t *testing.T) {
	var counter atomic.Int32
	sink := &pipelineSink{counter: &counter, release: make(chan struct{})}
	jw, cs := asyncJW(t, sixJobs(2, true), sink, &counter, 1)

	// Pass 1: job 1 fills the only slot, so job 2 stops the pass at block 19.
	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 1)
	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(19), got)

	// Pass 2: the slot is free again. Block 20 is rescanned; only job 2 is new.
	close(sink.release)
	require.Eventually(t, func() bool { return counter.Load() == 0 && jw.launched.Load() == 0 }, 2*time.Second, time.Millisecond)
	require.NoError(t, jw.RunOnce(context.Background()))
	waitStarted(t, sink, 2)
	require.Equal(t, []uint64{1, 2}, sink.started())

	got, err = cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(100), got)
	require.Empty(t, jw.served, "entries behind the cursor are dropped")
}

// TestJobWatcher_GivenUpJobIsNotRetriedOnRescan: a job given up on in a block
// that a later capacity stop rewinds into does not start its bounded retries
// over and park the cursor again.
func TestJobWatcher_GivenUpJobIsNotRetriedOnRescan(t *testing.T) {
	var counter atomic.Int32
	mc := sixJobs(3, true) // jobs 1, 2, 3 all at block 20
	mc.jobSubmitted[0].SessionID = 9
	mc.encWorkerKeyErrOverride = map[uint64]error{9: fmt.Errorf("session 9: %w", chain.ErrSessionNotActive)}
	sink := &pipelineSink{counter: &counter, release: make(chan struct{})}
	cs, err := NewCursorStore(t.TempDir())
	require.NoError(t, err)
	jw := NewJobWatcher(JobWatcherOpts{
		Client: mc, KeyChecker: &mockKeyChecker{canDecrypt: true}, Sink: sink, Cursor: cs,
		Worker: testMyWorker, JobCounter: &counter, MaxConcurrent: 1, ChunkSize: 5000,
		SessionRetryLimit: 2, Logger: testLogger(t),
	})

	require.NoError(t, jw.RunOnce(context.Background())) // job 1: retry 1, parked
	require.Empty(t, sink.started())
	require.NoError(t, jw.RunOnce(context.Background())) // job 1 given up; job 2 fills the slot; job 3 stops
	waitStarted(t, sink, 1)
	got, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(19), got)

	close(sink.release)
	require.Eventually(t, func() bool { return counter.Load() == 0 && jw.launched.Load() == 0 }, 2*time.Second, time.Millisecond)
	require.NoError(t, jw.RunOnce(context.Background())) // rescan: job 1 skipped, job 3 served
	waitStarted(t, sink, 2)
	require.Equal(t, []uint64{2, 3}, sink.started())
	got, err = cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Equal(t, uint64(100), got)
}

// ctxSink is a sink whose jobs run until released or until their context is
// cancelled, recording which.
type ctxSink struct {
	release   chan struct{}
	started   atomic.Int32
	finished  atomic.Int32
	cancelled atomic.Int32
}

func (c *ctxSink) HandleJobPayload(ctx context.Context, _ pipeline.JobPayload) error {
	c.started.Add(1)
	select {
	case <-c.release:
		c.finished.Add(1)
		return nil
	case <-ctx.Done():
		c.cancelled.Add(1)
		return ctx.Err()
	}
}

// TestJobWatcher_ShutdownLetsRunningJobsFinish: cancelling the watcher's
// context (the shutdown signal) does not cancel the jobs it started; Drain
// waits for them.
func TestJobWatcher_ShutdownLetsRunningJobsFinish(t *testing.T) {
	var counter atomic.Int32
	sink := &ctxSink{release: make(chan struct{})}
	jw, _ := asyncJW(t, sixJobs(2, false), sink, &counter, 4)

	ctx, signal := context.WithCancel(context.Background())
	require.NoError(t, jw.RunOnce(ctx))
	require.Eventually(t, func() bool { return sink.started.Load() == 2 }, 2*time.Second, time.Millisecond)
	signal()
	require.Equal(t, 2, jw.InFlight())

	drained := make(chan int)
	go func() { drained <- jw.Drain(context.Background()) }()
	require.Never(t, func() bool { return len(drained) > 0 || sink.cancelled.Load() > 0 }, 50*time.Millisecond, time.Millisecond,
		"Drain returned or a job was cancelled while jobs were still running")
	close(sink.release)
	require.Equal(t, 0, <-drained, "no job cancelled")
	require.Equal(t, int32(2), sink.finished.Load())
	require.Equal(t, 0, jw.InFlight())
}

// TestJobWatcher_DrainTimeoutCancelsJobs: jobs still running when the drain
// timeout passes are cancelled, and Drain returns once they have stopped.
func TestJobWatcher_DrainTimeoutCancelsJobs(t *testing.T) {
	var counter atomic.Int32
	sink := &ctxSink{release: make(chan struct{})}
	defer close(sink.release)
	jw, _ := asyncJW(t, sixJobs(3, false), sink, &counter, 4)

	require.NoError(t, jw.RunOnce(context.Background()))
	require.Eventually(t, func() bool { return sink.started.Load() == 3 }, 2*time.Second, time.Millisecond)

	timeout, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	require.Equal(t, 3, jw.Drain(timeout))
	require.Equal(t, int32(3), sink.cancelled.Load())
	require.Equal(t, 0, jw.InFlight())
}

// TestJobWatcher_DrainWithNothingRunning returns at once.
func TestJobWatcher_DrainWithNothingRunning(t *testing.T) {
	var counter atomic.Int32
	jw, _ := asyncJW(t, sixJobs(0, false), &ctxSink{}, &counter, 4)
	done, cancel := context.WithCancel(context.Background())
	cancel()
	require.Equal(t, 0, jw.Drain(done))
}

// TestJobWatcher_PassAfterDrainStartsNoJob: a pass still under way when the
// drain begins must not start a job the drain has already stopped waiting
// for. The job is left behind the cursor for the next process.
func TestJobWatcher_PassAfterDrainStartsNoJob(t *testing.T) {
	var counter atomic.Int32
	sink := &ctxSink{release: make(chan struct{})}
	defer close(sink.release)
	jw, cs := asyncJW(t, sixJobs(2, false), sink, &counter, 4)

	require.Equal(t, 0, jw.Drain(context.Background()))
	require.NoError(t, jw.RunOnce(context.Background()))
	require.Never(t, func() bool { return sink.started.Load() > 0 }, 50*time.Millisecond, time.Millisecond)
	cursor, err := cs.Get(cursorJobSubmitted)
	require.NoError(t, err)
	require.Less(t, cursor, uint64(21), "cursor moved past the job that was not started")
}

// stubbornSink ignores cancellation: it returns only when released.
type stubbornSink struct {
	release chan struct{}
	started atomic.Int32
}

func (s *stubbornSink) HandleJobPayload(context.Context, pipeline.JobPayload) error {
	s.started.Add(1)
	<-s.release
	return nil
}

// TestJobWatcher_DrainGivesUpOnAJobThatIgnoresCancel: Drain returns a short
// grace after cancelling jobs, even if one never stops.
func TestJobWatcher_DrainGivesUpOnAJobThatIgnoresCancel(t *testing.T) {
	var counter atomic.Int32
	sink := &stubbornSink{release: make(chan struct{})}
	defer close(sink.release)
	jw, _ := asyncJW(t, sixJobs(1, false), sink, &counter, 4)
	jw.stopGrace = 20 * time.Millisecond

	require.NoError(t, jw.RunOnce(context.Background()))
	require.Eventually(t, func() bool { return sink.started.Load() == 1 }, 2*time.Second, time.Millisecond)
	timeout, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	drained := make(chan int, 1)
	go func() { drained <- jw.Drain(timeout) }()
	select {
	case left := <-drained:
		require.Equal(t, 1, left)
	case <-time.After(2 * time.Second):
		t.Fatal("Drain hung on a job that ignores cancellation")
	}
}

// TestJobWatcher_DrainEndsByItsDeadline: the grace for cancelled jobs comes
// out of the drain's own time, not after it, so the teardown keeps its share.
func TestJobWatcher_DrainEndsByItsDeadline(t *testing.T) {
	var counter atomic.Int32
	sink := &stubbornSink{release: make(chan struct{})}
	defer close(sink.release)
	jw, _ := asyncJW(t, sixJobs(1, false), sink, &counter, 4)
	jw.stopGrace = 150 * time.Millisecond

	require.NoError(t, jw.RunOnce(context.Background()))
	require.Eventually(t, func() bool { return sink.started.Load() == 1 }, 2*time.Second, time.Millisecond)
	deadline := time.Now().Add(200 * time.Millisecond)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	require.Equal(t, 1, jw.Drain(ctx))
	require.Less(t, time.Since(deadline), 60*time.Millisecond, "Drain ran past its deadline")
}
