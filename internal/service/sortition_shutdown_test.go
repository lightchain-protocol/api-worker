package service

import (
	"context"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"github.com/lightchain/worker/internal/chain"
	"github.com/lightchain/worker/internal/config"
	gw "github.com/lightchain/worker/internal/gateway"
	"github.com/lightchain/worker/internal/keystore"
	"github.com/lightchain/worker/internal/pipeline"
	"github.com/lightchain/worker/internal/sortition"

	pkgtypes "github.com/lightchain/pkg/types"
)

var shutdownTestWorker = common.HexToAddress("0x00000000000000000000000000000000000000aa")

// noRequests is a SessionManager with nothing to claim.
type noRequests struct{}

func (noRequests) Head(context.Context) (chain.HeadInfo, error) {
	return chain.HeadInfo{Number: 100}, nil
}
func (noRequests) FilterSessionRequested(context.Context, uint64, uint64) ([]chain.SessionRequestedEvent, error) {
	return nil, nil
}
func (noRequests) GetRequestInfo(context.Context, uint64) (chain.RequestInfo, error) {
	return chain.RequestInfo{}, nil
}
func (noRequests) GetRequiredCapabilities(context.Context, uint64) (*big.Int, error) {
	return new(big.Int), nil
}
func (noRequests) EligibleNow(context.Context, uint64, common.Address) (bool, error) {
	return false, nil
}
func (noRequests) ClaimSession(context.Context, uint64) error { return nil }

// oneJob is a JobRegistry with a single job for this worker.
type oneJob struct{}

func (oneJob) Head(context.Context) (chain.HeadInfo, error) { return chain.HeadInfo{Number: 100}, nil }
func (oneJob) FilterJobSubmitted(_ context.Context, lo, hi uint64) ([]chain.JobSubmittedEvent, error) {
	if lo > 50 || hi < 50 {
		return nil, nil
	}
	return []chain.JobSubmittedEvent{{JobID: 7, SessionID: 3, Worker: shutdownTestWorker, BlockNumber: 50}}, nil
}
func (oneJob) GetJobBlobInfo(context.Context, uint64) (common.Hash, common.Hash, uint64, uint64, error) {
	return common.HexToHash("0x01"), common.Hash{}, 50, 0, nil
}
func (oneJob) GetSessionInfo(context.Context, uint64) (chain.SessionInfo, error) {
	return chain.SessionInfo{User: common.HexToAddress("0x5"), Worker: shutdownTestWorker, Status: 1}, nil
}
func (oneJob) GetSessionEncWorkerKey(context.Context, uint64) ([]byte, error) {
	return []byte("enc"), nil
}

// noJobs is a JobRegistry with no jobs.
type noJobs struct{ oneJob }

func (noJobs) FilterJobSubmitted(context.Context, uint64, uint64) ([]chain.JobSubmittedEvent, error) {
	return nil, nil
}

type canDecrypt struct{}

func (canDecrypt) CanDecryptSessionKey([]byte) bool { return true }

// streamingJob runs until released, then streams its last frames and returns,
// like a job that finishes just as the worker stops.
type streamingJob struct {
	pub     *gw.StreamPublisher
	frames  int
	started chan struct{}
	release chan struct{}
}

func (j *streamingJob) HandleJobPayload(ctx context.Context, p pipeline.JobPayload) error {
	close(j.started)
	<-j.release
	for i := 1; i <= j.frames; i++ {
		j.pub.PublishChunk(ctx, p.JobID, p.SessionID, p.CorrelationID, uint32(i), pkgtypes.FrameKindText, []byte("delta"))
	}
	return nil
}

// streamIngress is a worker-gateway that accepts any auth and counts the
// stream frames it receives, slowly.
func streamIngress(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var got atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/challenge", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message":"challenge","expiresAt":"2036-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("POST /api/auth/verify", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token":"t","wallet":"0xabc","expiresAt":"2036-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("GET /api/stream/responses", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
		for {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
			got.Add(1)
			time.Sleep(5 * time.Millisecond) // a gateway that reads slower than the worker writes
		}
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, &got
}

// The sortition shutdown sequence: the signal handler is released, a job
// still running is waited for, and the frames it streams as it finishes are
// all sent before the worker exits.
func TestRunSortitionMode_StopWaitsForJobsAndTheirFrames(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ts, received := streamIngress(t)
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	pub := gw.NewStreamPublisher(gw.NewClient(ts.URL, key, logger), logger)

	dir := t.TempDir()
	cursors, err := sortition.NewCursorStore(filepath.Join(dir, "cursors"))
	require.NoError(t, err)
	keys, err := keystore.NewSessionKeyStore(filepath.Join(dir, "session-keys.enc"), "test-passphrase")
	require.NoError(t, err)
	var counter atomic.Int32
	job := &streamingJob{pub: pub, frames: 20, started: make(chan struct{}), release: make(chan struct{})}
	s := &Service{
		cfg:        &config.Config{ShutdownTimeout: 5 * time.Second},
		logger:     logger,
		workerAddr: shutdownTestWorker,
		sessionWatcher: sortition.NewSessionWatcher(sortition.SessionWatcherOpts{
			Client: noRequests{}, Cursor: cursors, Worker: shutdownTestWorker, JobCounter: &counter,
			MaxConcurrent: 2, PollInterval: 5 * time.Millisecond, Logger: logger,
		}),
		jobWatcher: sortition.NewJobWatcher(sortition.JobWatcherOpts{
			Client: oneJob{}, KeyChecker: canDecrypt{}, Sink: job, Cursor: cursors, Worker: shutdownTestWorker,
			JobCounter: &counter, MaxConcurrent: 2, PollInterval: 5 * time.Millisecond, Logger: logger,
		}),
		sessionKeyStore: keys,
		streamPub:       pub,
	}

	signal, sendSignal := context.WithCancel(context.Background())
	var signalsReleased atomic.Bool
	returned := make(chan error, 1)
	go func() {
		returned <- s.runSortitionMode(signal, func() { signalsReleased.Store(true) })
	}()

	select {
	case <-job.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the job never started")
	}
	require.Eventually(t, pub.Connected, 3*time.Second, time.Millisecond, "stream never connected")
	sendSignal()
	require.Eventually(t, signalsReleased.Load, time.Second, time.Millisecond, "signal handler not released")
	require.Never(t, func() bool { return len(returned) > 0 }, 100*time.Millisecond, time.Millisecond,
		"returned while a job was still running")

	close(job.release)
	select {
	case err := <-returned:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("runSortitionMode did not return")
	}
	require.Equal(t, int32(job.frames), received.Load(), "frames still queued at exit were dropped")
}

// stalledIngress accepts the stream and then never reads from it, so the
// close handshake gets no answer.
func stalledIngress(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/challenge", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message":"challenge","expiresAt":"2036-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("POST /api/auth/verify", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token":"t","wallet":"0xabc","expiresAt":"2036-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("GET /api/stream/responses", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		<-r.Context().Done()
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// A gateway that stops answering must not take the teardown's time: the
// stream is best-effort, so the stop gives up on it and still tears down
// within the budget.
func TestRunSortitionMode_StalledGatewayLeavesTheTeardownItsTime(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ts := stalledIngress(t)
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	pub := gw.NewStreamPublisher(gw.NewClient(ts.URL, key, logger), logger)

	dir := t.TempDir()
	cursors, err := sortition.NewCursorStore(filepath.Join(dir, "cursors"))
	require.NoError(t, err)
	keys, err := keystore.NewSessionKeyStore(filepath.Join(dir, "session-keys.enc"), "test-passphrase")
	require.NoError(t, err)
	var counter atomic.Int32
	s := &Service{
		cfg:        &config.Config{ShutdownTimeout: 4 * time.Second},
		logger:     logger,
		workerAddr: shutdownTestWorker,
		sessionWatcher: sortition.NewSessionWatcher(sortition.SessionWatcherOpts{
			Client: noRequests{}, Cursor: cursors, Worker: shutdownTestWorker, JobCounter: &counter,
			MaxConcurrent: 2, PollInterval: 5 * time.Millisecond, Logger: logger,
		}),
		jobWatcher: sortition.NewJobWatcher(sortition.JobWatcherOpts{
			Client: noJobs{}, KeyChecker: canDecrypt{}, Sink: nil, Cursor: cursors, Worker: shutdownTestWorker,
			JobCounter: &counter, MaxConcurrent: 2, PollInterval: 5 * time.Millisecond, Logger: logger,
		}),
		sessionKeyStore: keys,
		streamPub:       pub,
	}

	signal, sendSignal := context.WithCancel(context.Background())
	returned := make(chan error, 1)
	go func() { returned <- s.runSortitionMode(signal, func() {}) }()
	require.Eventually(t, pub.Connected, 3*time.Second, time.Millisecond, "stream never connected")
	sendSignal()
	select {
	case err := <-returned:
		require.NoError(t, err, "the teardown ran out of time")
	case <-time.After(10 * time.Second):
		t.Fatal("runSortitionMode did not return")
	}
}
