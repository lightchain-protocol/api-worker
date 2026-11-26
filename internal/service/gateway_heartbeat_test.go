package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"github.com/lightchain/worker/internal/config"
	gw "github.com/lightchain/worker/internal/gateway"
	"github.com/lightchain/worker/internal/heartbeat"
)

// heartbeatGateway is a worker-gateway that accepts any auth and hands each
// heartbeat it receives to the test.
func heartbeatGateway(t *testing.T) (*httptest.Server, <-chan gw.HeartbeatPayload) {
	t.Helper()
	got := make(chan gw.HeartbeatPayload, 16)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/challenge", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message":"challenge","expiresAt":"2036-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("POST /api/auth/verify", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token":"t","wallet":"0xabc","expiresAt":"2036-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("POST /api/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		var p gw.HeartbeatPayload
		if err := json.NewDecoder(r.Body).Decode(&p); err == nil {
			select {
			case got <- p:
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, got
}

// The gateway heartbeat is how the network learns an external worker's
// runtime is down: it must report what the backend check finds, for an API
// worker (its probe) and an Ollama worker (/api/tags) alike.
func TestGatewayHeartbeatLoop_ReportsTheBackendStatus(t *testing.T) {
	t.Parallel()
	ollamaUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	t.Cleanup(ollamaUp.Close)
	ollamaDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(ollamaDown.Close)

	cases := []struct {
		name string
		cfg  heartbeat.MonitorConfig
		want string
	}{
		{"api down", heartbeat.MonitorConfig{Probe: func(context.Context) error { return errors.New("api down") }}, heartbeat.OllamaStatusUnreachable},
		{"api up", heartbeat.MonitorConfig{Probe: func(context.Context) error { return nil }}, heartbeat.OllamaStatusReady},
		{"ollama down", heartbeat.MonitorConfig{OllamaURL: ollamaDown.URL}, heartbeat.OllamaStatusUnreachable},
		{"ollama up", heartbeat.MonitorConfig{OllamaURL: ollamaUp.URL}, heartbeat.OllamaStatusReady},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			ts, got := heartbeatGateway(t)
			key, err := crypto.GenerateKey()
			require.NoError(t, err)
			s := &Service{
				cfg:          &config.Config{HeartbeatInterval: 10 * time.Millisecond, MaxConcurrentJobs: 1},
				logger:       logger,
				jobCounter:   &atomic.Int32{},
				gwClient:     gw.NewClient(ts.URL, key, logger),
				heartbeatCfg: tc.cfg,
			}
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			go s.gatewayHeartbeatLoop(ctx)

			select {
			case p := <-got:
				require.Equal(t, tc.want, p.OllamaStatus)
			case <-time.After(5 * time.Second):
				t.Fatal("no heartbeat reached the gateway")
			}
		})
	}
}
