package service

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lightchain/pkg/inferenceapi"
	"github.com/stretchr/testify/assert"

	"github.com/lightchain/worker/internal/ollama"
	"github.com/lightchain/worker/internal/openai"
)

func TestLogDroppedOptions(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models/google/gemma-4-26b-a4b-it/endpoints":
			_, _ = fmt.Fprint(w, `{"data":{"endpoints":[{"tag":"coreweave","quantization":"bf16","supported_parameters":["seed","reasoning"]}]}}`)
		case "/models/openai/gpt-oss-20b/endpoints":
			_, _ = fmt.Fprint(w, `{"data":{"endpoints":[{"tag":"coreweave","quantization":"fp4","supported_parameters":["seed","reasoning","reasoning_effort"]}]}}`)
		default:
			http.Error(w, "down", http.StatusBadGateway)
		}
	}))
	t.Cleanup(srv.Close)
	routes := map[string]inferenceapi.Route{
		"gemma4:26b":  {Model: "google/gemma-4-26b-a4b-it", Provider: "coreweave", Quantization: "bf16"},
		"gpt-oss:20b": {Model: "openai/gpt-oss-20b", Provider: "coreweave", Quantization: "fp4"},
		"qwen3-vl:8b": {Model: "qwen/qwen3-vl-8b-instruct", Provider: "parasail", Quantization: "bf16"},
	}
	c := openai.NewClient(srv.URL, "", routes, time.Second, ollama.ClientOptions{}).AsOpenRouter()
	low := map[string]ollama.ClientOptions{"gemma4:26b": {ThinkLevel: "low"}, "gpt-oss:20b": {ThinkLevel: "low"}}

	var out bytes.Buffer
	logDroppedOptions(c, []string{"gemma4:26b", "gpt-oss:20b", "qwen3-vl:8b"}, low, slog.New(slog.NewTextHandler(&out, nil)))
	logs := out.String()
	assert.Contains(t, logs, `model=gemma4:26b options="[think=low (reasoning_effort)]"`)
	assert.NotContains(t, logs, "model=gpt-oss:20b", "its provider takes every option")
	assert.Contains(t, logs, `msg="provider parameters unknown; jobs send every option" model=qwen3-vl:8b`)

	out.Reset()
	plain := openai.NewClient(srv.URL, "", routes, time.Second, ollama.ClientOptions{})
	logDroppedOptions(plain, []string{"gemma4:26b"}, low, slog.New(slog.NewTextHandler(&out, nil)))
	assert.Empty(t, out.String(), "only OpenRouter is looked up")
}
