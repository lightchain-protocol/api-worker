package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lightchain/pkg/inferenceapi"
	"github.com/stretchr/testify/assert"

	"github.com/lightchain/worker/internal/ollama"
	"github.com/lightchain/worker/internal/openai"
)

func runInferenceAPICheck(t *testing.T, handler http.HandlerFunc, models []string) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	var out bytes.Buffer
	h := &PreflightHandler{
		ModelNames:   models,
		InferenceAPI: openai.NewClient(srv.URL, "sk-test", map[string]inferenceapi.Route{"gpt-oss:20b": {Model: "openai/gpt-oss-20b"}}, time.Second, ollama.ClientOptions{}),
	}
	h.checkInferenceAPI(context.Background(), &report{out: &out})
	return out.String()
}

func modelsAnd(completion func(w http.ResponseWriter)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_, _ = fmt.Fprint(w, `{"data":[{"id":"openai/gpt-oss-20b"}]}`)
			return
		}
		completion(w)
	}
}

func TestPreflightInferenceAPI(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		models  []string
		want    string
	}{
		"pass": {
			modelsAnd(func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`) }),
			[]string{"gpt-oss:20b"},
			"[PASS] api        1 model(s) served, key accepted",
		},
		"reasoning used the only token": {
			modelsAnd(func(w http.ResponseWriter) {
				_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"","reasoning":"hm"}}]}`)
			}),
			[]string{"gpt-oss:20b"},
			"[PASS] api",
		},
		"bad key": {
			modelsAnd(func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprint(w, `{"error":{"message":"User not found."}}`)
			}),
			[]string{"gpt-oss:20b"},
			"[FAIL] api        test completion for gpt-oss:20b (openai/gpt-oss-20b) failed",
		},
		"model not served": {
			modelsAnd(func(http.ResponseWriter) { t.Error("no completion expected") }),
			[]string{"gpt-oss:20b", "llama3.2:3b"},
			"[FAIL] api        models not served",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, runInferenceAPICheck(t, tc.handler, tc.models), tc.want)
		})
	}
}

func TestPreflightRoutePins(t *testing.T) {
	t.Parallel()
	routes := map[string]inferenceapi.Route{
		"gpt-oss:20b":  {Model: "openai/gpt-oss-20b", Provider: "deepinfra", Quantization: "fp4"},
		"gpt-oss:120b": {Model: "openai/gpt-oss-120b"},
	}
	run := func(url string, models []string) string {
		var out bytes.Buffer
		h := &PreflightHandler{
			ModelNames:   models,
			InferenceAPI: openai.NewClient(url, "", routes, time.Second, ollama.ClientOptions{}),
		}
		h.checkRoutePins(&report{out: &out})
		return out.String()
	}

	assert.Contains(t, run("https://openrouter.ai/api/v1", []string{"gpt-oss:20b"}), "[PASS] pins")
	assert.Contains(t, run("https://openrouter.ai/api/v1", []string{"gpt-oss:20b", "gpt-oss:120b"}),
		"[WARN] pins       gpt-oss:120b not pinned to a provider")
	// a self-hosted server has no providers to pin
	assert.Empty(t, run("http://127.0.0.1:8000/v1", []string{"gpt-oss:120b"}))
}

// TestPreflightInferenceAPI_SendsTheJobsOptions: the test completion carries
// the model's MODEL_OPTIONS (a pinned provider must honour every parameter a
// job sends), capped at one token.
func TestPreflightInferenceAPI_SendsTheJobsOptions(t *testing.T) {
	t.Parallel()
	var body map[string]any
	srv := httptest.NewServer(modelsAnd(func(w http.ResponseWriter) {
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chat/completions" {
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		}
		modelsAnd(func(w http.ResponseWriter) {
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
		})(w, r)
	})
	t.Cleanup(srv.Close)

	temp := 0.3
	var out bytes.Buffer
	h := &PreflightHandler{
		ModelNames: []string{"gpt-oss:20b"},
		InferenceAPI: openai.NewClient(srv.URL, "sk-test", map[string]inferenceapi.Route{"gpt-oss:20b": {Model: "openai/gpt-oss-20b"}},
			time.Second, ollama.ClientOptions{NumPredict: 1024, Think: ollama.ThinkSetting(false)}),
		ModelOptions: map[string]ollama.ClientOptions{"gpt-oss:20b": {NumPredict: 4096, ThinkLevel: "low", Temperature: &temp}},
	}
	h.checkInferenceAPI(context.Background(), &report{out: &out})
	assert.Contains(t, out.String(), "[PASS] api")
	assert.InDelta(t, 1.0, body["max_tokens"], 0, "one token, whatever num_predict says")
	assert.Equal(t, "low", body["reasoning_effort"])
	assert.InDelta(t, 0.3, body["temperature"], 0)
}
