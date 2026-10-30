package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
		InferenceAPI: openai.NewClient(srv.URL, "sk-test", map[string]string{"gpt-oss:20b": "openai/gpt-oss-20b"}, time.Second, ollama.ClientOptions{}),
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
			"[FAIL] api        test completion for gpt-oss:20b failed",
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
