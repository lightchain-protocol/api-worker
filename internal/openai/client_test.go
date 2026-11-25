package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lightchain/pkg/inferenceapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lightchain/worker/internal/ollama"
)

const testKey = "sk-test"

func newTestClient(t *testing.T, handler http.HandlerFunc, opts ollama.ClientOptions) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL+"/v1/", testKey, testRoutes, 5*time.Second, opts)
}

var testRoutes = map[string]inferenceapi.Route{
	"gpt-oss:20b":  {Model: "openai/gpt-oss-20b"},
	"gpt-oss:120b": {Model: "openai/gpt-oss-120b", Provider: "deepinfra", Quantization: "fp4"},
}

func decodeRequest(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
	return body
}

func writeSSE(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		_, _ = fmt.Fprintf(w, "%s\n\n", e)
	}
}

func TestChat_SendsMappedModelKeyAndDeterministicOptions(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer "+testKey, r.Header.Get("Authorization"))
		body := decodeRequest(t, r)
		assert.Equal(t, "openai/gpt-oss-20b", body["model"])
		assert.Equal(t, false, body["stream"])
		assert.InDelta(t, 0.0, body["temperature"], 0)
		assert.InDelta(t, 42.0, body["seed"], 0)
		assert.InDelta(t, 256.0, body["max_tokens"], 0)
		assert.Equal(t, "low", body["reasoning_effort"])
		assert.NotContains(t, body, "stream_options")
		messages := body["messages"].([]any)
		require.Len(t, messages, 2)
		assert.Equal(t, map[string]any{"role": "user", "content": "hi"}, messages[1])
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"hello","reasoning":"thought"},"finish_reason":"stop"}]}`)
	}, ollama.ClientOptions{NumPredict: 256, ThinkLevel: "low"})

	got, err := client.Chat(context.Background(), "gpt-oss:20b", []ollama.ChatMessage{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "hi", Thinking: "never sent"},
	})
	require.NoError(t, err)
	assert.Equal(t, "hello", got)
}

func TestChat_UnpinnedRouteSendsNoProviderObject(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body := decodeRequest(t, r)
		assert.NotContains(t, body, "provider")
		assert.NotContains(t, body, "reasoning", "only OpenRouter takes the reasoning object")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}, ollama.ClientOptions{Think: ollama.ThinkSetting(false)})

	_, err := client.Generate(context.Background(), "gpt-oss:20b", "hi")
	require.NoError(t, err)
}

func TestChat_PinnedRouteSendsProviderObject(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body := decodeRequest(t, r)
		assert.Equal(t, "openai/gpt-oss-120b", body["model"])
		assert.Equal(t, map[string]any{
			"order":              []any{"deepinfra"},
			"allow_fallbacks":    false,
			"quantizations":      []any{"fp4"},
			"require_parameters": true,
			"data_collection":    "deny",
		}, body["provider"])
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}, ollama.ClientOptions{})

	_, err := client.Generate(context.Background(), "gpt-oss:120b", "hi")
	require.NoError(t, err)
}

func TestRequest_ThinkFalseTurnsReasoningOffOnOpenRouter(t *testing.T) {
	t.Parallel()
	off := ollama.ClientOptions{Think: ollama.ThinkSetting(false)}
	or := NewClient("https://openrouter.ai/api/v1", "", testRoutes, time.Second, off)
	or.params = nil // no endpoints lookup: every option is sent
	ctx := context.Background()
	assert.Equal(t, &reasoning{Enabled: false}, or.request(ctx, "gpt-oss:20b", nil, false).Reasoning)

	// a think level is sent instead, as Ollama does
	level := or.WithOverrides(func(o *ollama.ClientOptions) { o.ThinkLevel = "low" })
	assert.Nil(t, level.request(ctx, "gpt-oss:20b", nil, false).Reasoning)

	on := NewClient("https://openrouter.ai/api/v1", "", testRoutes, time.Second, ollama.ClientOptions{Think: ollama.ThinkSetting(true)})
	on.params = nil
	assert.Nil(t, on.request(ctx, "gpt-oss:20b", nil, false).Reasoning)
}

func TestRequest_ThinkFalseTurnsThinkingOffOnZAI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	off := ollama.ClientOptions{Think: ollama.ThinkSetting(false)}
	for _, base := range []string{"https://api.z.ai/api/paas/v4", "https://open.bigmodel.cn/api/paas/v4/"} {
		zai := NewClient(base, "", nil, time.Second, off)
		req := zai.request(ctx, "glm-4.5-air", nil, false)
		assert.Equal(t, &thinkingSwitch{Type: "disabled"}, req.Thinking, base)
		assert.Nil(t, req.Reasoning, "OpenRouter's reasoning object is not sent to %s", base)

		// a think level is sent instead, as Ollama does
		level := zai.WithOverrides(func(o *ollama.ClientOptions) { o.ThinkLevel = "low" })
		assert.Nil(t, level.request(ctx, "glm-4.5-air", nil, false).Thinking, base)
	}

	on := NewClient("https://api.z.ai/api/paas/v4", "", nil, time.Second, ollama.ClientOptions{Think: ollama.ThinkSetting(true)})
	assert.Nil(t, on.request(ctx, "glm-4.5-air", nil, false).Thinking)

	// any other server may reject a field it does not know
	other := NewClient("https://api.together.xyz/v1", "", nil, time.Second, off)
	assert.Nil(t, other.request(ctx, "glm-4.5-air", nil, false).Thinking)
	or := NewClient("https://openrouter.ai/api/v1", "", testRoutes, time.Second, off)
	or.params = nil
	assert.Nil(t, or.request(ctx, "gpt-oss:20b", nil, false).Thinking)
}

func TestRequest_ZAIThinkingSwitchOnTheWire(t *testing.T) {
	t.Parallel()
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = decodeRequest(t, r)
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "", nil, time.Second, ollama.ClientOptions{Think: ollama.ThinkSetting(false)})
	c.zai = true
	_, err := c.Generate(context.Background(), "glm-4.5-air", "hi")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"type": "disabled"}, body["thinking"])
	assert.NotContains(t, body, "reasoning")
}

// endpointsServer serves OpenRouter's endpoints listing: the pinned provider
// of qwen3-vl takes no reasoning, gemma's takes no reasoning_effort, and
// gpt-oss's take both. Chat completions answer "ok".
func endpointsServer(t *testing.T, completions func(body map[string]any)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models/qwen/qwen3-vl-8b-instruct/endpoints":
			_, _ = fmt.Fprint(w, `{"data":{"endpoints":[{"tag":"parasail/bf16","quantization":"bf16","supported_parameters":["max_tokens","seed","temperature"]}]}}`)
		case "/models/google/gemma-4-26b-a4b-it/endpoints":
			_, _ = fmt.Fprint(w, `{"data":{"endpoints":[{"tag":"coreweave/bf16","quantization":"bf16","supported_parameters":["max_tokens","seed","reasoning"]}]}}`)
		case "/models/openai/gpt-oss-20b/endpoints":
			_, _ = fmt.Fprint(w, `{"data":{"endpoints":[{"tag":"coreweave/fp4","quantization":"fp4","supported_parameters":["max_tokens","seed","reasoning","reasoning_effort"]}]}}`)
		case "/chat/completions":
			completions(decodeRequest(t, r))
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

var pinnedRoutes = map[string]inferenceapi.Route{
	"qwen3-vl:8b": {Model: "qwen/qwen3-vl-8b-instruct", Provider: "parasail", Quantization: "bf16"},
	"gemma4:26b":  {Model: "google/gemma-4-26b-a4b-it", Provider: "coreweave", Quantization: "bf16"},
	"gpt-oss:20b": {Model: "openai/gpt-oss-20b", Provider: "coreweave", Quantization: "fp4"},
}

// openRouterAt is a client that behaves as on OpenRouter against srv.
func openRouterAt(srv *httptest.Server, opts ollama.ClientOptions) *Client {
	c := NewClient(srv.URL, "", pinnedRoutes, time.Second, opts)
	c.openRouter = true
	c.params = inferenceapi.NewParamsCache(srv.Client(), srv.URL, "")
	return c
}

func TestRequest_LeavesOutWhatThePinnedProviderDoesNotTake(t *testing.T) {
	t.Parallel()
	var bodies []map[string]any
	srv := endpointsServer(t, func(b map[string]any) { bodies = append(bodies, b) })
	ctx := context.Background()

	off := openRouterAt(srv, ollama.ClientOptions{Think: ollama.ThinkSetting(false)})
	for _, m := range []string{"qwen3-vl:8b", "gemma4:26b", "gpt-oss:20b"} {
		_, err := off.Generate(ctx, m, "hi")
		require.NoError(t, err, m)
	}
	low := off.WithOverrides(func(o *ollama.ClientOptions) { o.ThinkLevel = "low" })
	for _, m := range []string{"gemma4:26b", "gpt-oss:20b"} {
		_, err := low.Generate(ctx, m, "hi")
		require.NoError(t, err, m)
	}

	require.Len(t, bodies, 5)
	assert.NotContains(t, bodies[0], "reasoning", "qwen3-vl's provider takes no reasoning")
	assert.Equal(t, map[string]any{"enabled": false}, bodies[1]["reasoning"])
	assert.Equal(t, map[string]any{"enabled": false}, bodies[2]["reasoning"])
	assert.NotContains(t, bodies[3], "reasoning_effort", "gemma's provider takes no reasoning_effort")
	assert.Equal(t, "low", bodies[4]["reasoning_effort"])

	dropped, err := off.DroppedOptions(ctx, "qwen3-vl:8b")
	require.NoError(t, err)
	assert.Equal(t, []string{"OLLAMA_THINK=false (reasoning)"}, dropped)
	dropped, err = low.DroppedOptions(ctx, "gemma4:26b")
	require.NoError(t, err)
	assert.Equal(t, []string{"think=low (reasoning_effort)"}, dropped)
	dropped, err = low.DroppedOptions(ctx, "gpt-oss:20b")
	require.NoError(t, err)
	assert.Empty(t, dropped)
}

func TestRequest_FailedLookupSendsEverything(t *testing.T) {
	t.Parallel()
	var body map[string]any
	srv := endpointsServer(t, func(b map[string]any) { body = b })
	c := openRouterAt(srv, ollama.ClientOptions{Think: ollama.ThinkSetting(false)})
	c.models = map[string]inferenceapi.Route{"x": {Model: "unknown/model", Provider: "p"}} // 404 on lookup
	_, err := c.Generate(context.Background(), "x", "hi")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"enabled": false}, body["reasoning"])
	_, err = c.DroppedOptions(context.Background(), "x")
	require.Error(t, err)
}

func TestChat_UnmappedModelIsSentAsIs(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "llama3.2:3b", decodeRequest(t, r)["model"])
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}, ollama.ClientOptions{})

	_, err := client.Generate(context.Background(), "llama3.2:3b", "hi")
	require.NoError(t, err)
}

func TestChat_UnlimitedNumPredictOmitsMaxTokens(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.NotContains(t, decodeRequest(t, r), "max_tokens")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}, ollama.ClientOptions{NumPredict: -1})

	_, err := client.Generate(context.Background(), "m", "hi")
	require.NoError(t, err)
}

func TestChat_EmptyAnswerIsErrEmptyGeneration(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"","reasoning_content":"all thinking"}}]}`)
	}, ollama.ClientOptions{})

	_, err := client.Chat(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}})
	require.ErrorIs(t, err, ollama.ErrEmptyGeneration)
	assert.Contains(t, err.Error(), "reasoning")
}

func TestChat_HTTPErrorQuotesBodyButNotKey(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"error":{"message":"No auth credentials found","code":401}}`+strings.Repeat("x", 2000))
	}, ollama.ClientOptions{})

	_, err := client.Chat(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 401")
	assert.Contains(t, err.Error(), "No auth credentials found")
	assert.NotContains(t, err.Error(), testKey)
	assert.Less(t, len(err.Error()), errorBodyLimit+100)
}

func TestChat_ProviderErrorInOKBody(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"error":{"message":"rate limited","code":429}}`)
	}, ollama.ClientOptions{})

	_, err := client.Chat(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rate limited")
}

func TestChatStream_AccumulatesAnswerAndSeparatesReasoning(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body := decodeRequest(t, r)
		assert.Equal(t, true, body["stream"])
		assert.Equal(t, map[string]any{"include_usage": true}, body["stream_options"])
		writeSSE(w,
			": OPENROUTER PROCESSING",
			`data: {"choices":[{"delta":{"reasoning":"let me "}}]}`,
			`data: {"choices":[{"delta":{"reasoning_content":"think"}}]}`,
			`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
			`data: {"choices":[{"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":7}}`,
			"data: [DONE]",
		)
	}, ollama.ClientOptions{})

	var tokens, thinking []string
	got, stats, err := client.ChatStream(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}}, ollama.StreamHandlers{
		OnToken:    func(d string) error { tokens = append(tokens, d); return nil },
		OnThinking: func(d string) error { thinking = append(thinking, d); return nil },
	})
	require.NoError(t, err)
	assert.Equal(t, "Hello", got)
	assert.Equal(t, []string{"Hel", "lo"}, tokens)
	assert.Equal(t, []string{"let me ", "think"}, thinking)
	assert.Equal(t, 12, stats.PromptTokens)
	assert.Equal(t, 7, stats.EvalTokens)
	assert.Equal(t, len("let me think"), stats.ThinkingBytes)
	assert.Positive(t, stats.TotalDuration)
}

func TestChatStream_FinishReasonWithoutDoneIsComplete(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"length"}]}`)
	}, ollama.ClientOptions{})

	got, _, err := client.ChatStream(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}}, ollama.StreamHandlers{})
	require.NoError(t, err)
	assert.Equal(t, "ok", got)
}

func TestChatStream_TruncatedStreamFails(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, `data: {"choices":[{"delta":{"content":"half an ans"}}]}`)
	}, ollama.ClientOptions{})

	_, _, err := client.ChatStream(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}}, ollama.StreamHandlers{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ended before")
}

func TestChatStream_MidStreamErrorFails(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w,
			`data: {"choices":[{"delta":{"content":"par"}}]}`,
			`data: {"error":{"message":"upstream overloaded","code":502}}`,
		)
	}, ollama.ClientOptions{})

	_, _, err := client.ChatStream(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}}, ollama.StreamHandlers{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "upstream overloaded")
}

func TestChatStream_CallbackErrorAborts(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		writeSSE(w, `data: {"choices":[{"delta":{"content":"a"}}]}`, "data: [DONE]")
	}, ollama.ClientOptions{})

	stop := errors.New("consumer gone")
	_, _, err := client.ChatStream(context.Background(), "m", []ollama.ChatMessage{{Role: "user", Content: "hi"}}, ollama.StreamHandlers{
		OnToken: func(string) error { return stop },
	})
	require.ErrorIs(t, err, stop)
}

func TestGenerateStream_SendsImagesAsDataURLs(t *testing.T) {
	t.Parallel()
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 32)))
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		messages := decodeRequest(t, r)["messages"].([]any)
		content := messages[0].(map[string]any)["content"].([]any)
		require.Len(t, content, 2)
		assert.Equal(t, map[string]any{"type": "text", "text": "what is this"}, content[0])
		image := content[1].(map[string]any)
		assert.Equal(t, "image_url", image["type"])
		assert.Equal(t, "data:image/png;base64,"+png, image["image_url"].(map[string]any)["url"])
		writeSSE(w, `data: {"choices":[{"delta":{"content":"a logo"},"finish_reason":"stop"}]}`)
	}, ollama.ClientOptions{})

	got, _, err := client.GenerateStream(context.Background(), "m", "what is this", []string{png}, ollama.StreamHandlers{})
	require.NoError(t, err)
	assert.Equal(t, "a logo", got)
}

func TestWithOverrides_FormatBecomesResponseFormat(t *testing.T) {
	t.Parallel()
	var formats []any
	base := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		formats = append(formats, decodeRequest(t, r)["response_format"])
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}, ollama.ClientOptions{})

	schema := json.RawMessage(`{"type":"object"}`)
	for _, format := range []any{"json", json.RawMessage(`"json"`), schema} {
		client := base.WithOverrides(func(o *ollama.ClientOptions) { o.Format = format })
		_, err := client.Generate(context.Background(), "m", "hi")
		require.NoError(t, err)
	}
	assert.Equal(t, []any{
		map[string]any{"type": "json_object"},
		map[string]any{"type": "json_object"},
		map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "response", "schema": map[string]any{"type": "object"}}},
	}, formats)
	assert.Nil(t, base.Options().Format, "WithOverrides must not mutate the shared client")
}

func TestVerifyModels(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		_, _ = fmt.Fprint(w, `{"data":[{"id":"openai/gpt-oss-20b"},{"id":"qwen/qwen3-8b"}]}`)
	}, ollama.ClientOptions{})

	require.NoError(t, client.VerifyModels(context.Background(), []string{"gpt-oss:20b", "qwen/qwen3-8b"}))
	err := client.VerifyModels(context.Background(), []string{"gpt-oss:20b", "llama3.2:3b"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "llama3.2:3b (as llama3.2:3b)")
}

func TestVerifyModels_UntaggedMatchesLatest(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		// Ollama's /v1/models lists every model with its tag.
		_, _ = fmt.Fprint(w, `{"data":[{"id":"llama3-8b:latest"},{"id":"qwen3:8b"},{"id":"org/model:latest"}]}`)
	}, ollama.ClientOptions{})

	require.NoError(t, client.VerifyModels(context.Background(), []string{"llama3-8b", "llama3-8b:latest", "qwen3:8b", "org/model"}),
		"an untagged name is served as :latest")
	err := client.VerifyModels(context.Background(), []string{"qwen3"})
	require.Error(t, err, "only :latest stands in for no tag")
	err = client.VerifyModels(context.Background(), []string{"llama3-8b:q4"})
	require.Error(t, err, "a tagged name must match exactly")
}

// The provider switches match the URL's host only, in any letter case: a
// lookalike host or the name in a path or query never turns them on.
func TestProviderHostMatching(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]bool{
		"https://api.z.ai/api/paas/v4":         true,
		"https://API.Z.AI/api/paas/v4":         true,
		"https://api.z.ai./api/paas/v4":        true,
		"https://open.bigmodel.cn/api/paas/v4": true,
		"https://api.z.ai.evil.com/v4":         false,
		"https://evil.com/api.z.ai/v4":         false,
		"https://evil.com/v4?host=api.z.ai":    false,
		"https://z.ai/api/paas/v4":             false,
		"not a url":                            false,
	} {
		assert.Equal(t, want, isZAI(url), url)
	}
	for url, want := range map[string]bool{
		"https://openrouter.ai/api/v1":      true,
		"https://OpenRouter.AI/api/v1":      true,
		"https://eu.openrouter.ai/api/v1":   true,
		"https://openrouter.ai.evil.com/v1": false,
		"https://evilopenrouter.ai/v1":      false,
	} {
		assert.Equal(t, want, isOpenRouter(url), url)
	}
}
