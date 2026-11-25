// Package openai is an inference client for OpenAI-compatible chat
// completions APIs: OpenRouter, Together, Groq, OpenAI itself, or a
// self-hosted vLLM / llama.cpp server. It lets an operator serve jobs from a
// hosted API key instead of a local Ollama.
//
// The client satisfies the same contract as ollama.OllamaClient (batch and
// streaming, answer-only return value, thinking on its own callback, empty
// answers wrapped in ollama.ErrEmptyGeneration), so the pipeline runs on
// either backend unchanged.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/lightchain/pkg/inferenceapi"

	"github.com/lightchain/worker/internal/ollama"
)

// deterministicSeed matches the Ollama client's seed. Providers that honour
// it get as close to reproducible output as a hosted API allows, which is
// what the disputer's re-execution compares against.
const deterministicSeed = 42

// errorBodyLimit caps how much of a failed response is quoted in an error,
// so a provider's HTML error page does not flood the job log.
const errorBodyLimit = 512

const (
	streamLineInitialBytes = 8 * 1024
	streamLineMaxBytes     = 1024 * 1024
)

// Client talks to one OpenAI-compatible endpoint with one API key.
type Client struct {
	baseURL    string
	apiKey     string
	models     map[string]inferenceapi.Route
	openRouter bool
	// zai is set for Z.ai's API, which turns a GLM model's thinking off
	// through its own "thinking" object rather than OpenRouter's.
	zai        bool
	httpClient *http.Client
	opts       ollama.ClientOptions
	// params holds what each route's endpoints accept (OpenRouter only;
	// nil elsewhere, which sends every option). Shared by WithOverrides
	// copies.
	params *inferenceapi.ParamsCache
}

// NewClient creates a client for baseURL (for example
// https://openrouter.ai/api/v1). models maps a SUPPORTED_MODELS name to its
// route; a name with no entry is sent as-is and unpinned. apiKey may be
// empty for a local server that needs none.
func NewClient(baseURL, apiKey string, models map[string]inferenceapi.Route, timeout time.Duration, opts ollama.ClientOptions) *Client {
	baseURL = strings.TrimRight(baseURL, "/")
	c := &Client{
		baseURL:    baseURL,
		apiKey:     apiKey,
		models:     models,
		openRouter: isOpenRouter(baseURL),
		zai:        isZAI(baseURL),
		httpClient: &http.Client{Timeout: timeout},
		opts:       opts,
	}
	if c.openRouter {
		c.params = inferenceapi.NewParamsCache(c.httpClient, baseURL, apiKey)
	}
	return c
}

// AsOpenRouter returns a copy that treats its endpoint as OpenRouter: route
// pins and the reasoning object apply, and provider parameters are looked up
// there. For an OpenRouter proxy or mirror under another host, and tests.
func (c *Client) AsOpenRouter() *Client {
	next := *c
	next.openRouter = true
	next.params = inferenceapi.NewParamsCache(c.httpClient, c.baseURL, c.apiKey)
	return &next
}

// paramsFor returns what model's route accepts, nil when not known (not
// OpenRouter, or the lookup failed and is retried on the next request).
func (c *Client) paramsFor(ctx context.Context, model string) inferenceapi.Params {
	if c.params == nil {
		return nil
	}
	p, _ := c.params.Get(ctx, c.Route(model))
	return p
}

// DroppedOptions lists the configured options model's provider does not
// accept, which every request leaves out; the disputer's re-run leaves them
// out too. An error means the lookup failed: requests then send everything.
func (c *Client) DroppedOptions(ctx context.Context, model string) ([]string, error) {
	if c.params == nil {
		return nil, nil
	}
	p, err := c.params.Get(ctx, c.Route(model))
	if err != nil {
		return nil, err
	}
	var dropped []string
	if c.opts.ThinkLevel != "" && !p.Accepts("reasoning_effort") {
		dropped = append(dropped, "think="+c.opts.ThinkLevel+" (reasoning_effort)")
	}
	if c.opts.ThinkLevel == "" && c.opts.Think != nil && !*c.opts.Think && !p.Accepts("reasoning") {
		dropped = append(dropped, "OLLAMA_THINK=false (reasoning)")
	}
	return dropped, nil
}

// OpenRouter reports whether the client talks to OpenRouter, where a route's
// provider pin applies.
func (c *Client) OpenRouter() bool {
	return c.openRouter
}

// isOpenRouter reports whether baseURL is OpenRouter, the one endpoint that
// takes its "reasoning" object; an OpenAI-compatible server that does not
// know a field may reject the request for it.
func isOpenRouter(baseURL string) bool {
	h := host(baseURL)
	return h == "openrouter.ai" || strings.HasSuffix(h, ".openrouter.ai")
}

// host is baseURL's host name in lower case and without a trailing dot (both
// name the same host), or "" when baseURL does not parse.
func host(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

// isZAI reports whether baseURL is Z.ai's API (api.z.ai, or open.bigmodel.cn
// in mainland China). Its GLM models think by default and take
// {"thinking":{"type":"disabled"}} to stop; any other server may reject a
// field it does not know, so it is sent nowhere else.
func isZAI(baseURL string) bool {
	h := host(baseURL)
	return h == "api.z.ai" || h == "open.bigmodel.cn"
}

// WithOverrides returns a shallow copy whose per-request knobs are replaced,
// mirroring ollama.OllamaClient.WithOverrides.
func (c *Client) WithOverrides(mutate func(*ollama.ClientOptions)) *Client {
	next := *c
	opts := c.opts
	mutate(&opts)
	next.opts = opts
	return &next
}

// Options returns the client's current per-request knobs.
func (c *Client) Options() ollama.ClientOptions {
	return c.opts
}

// Route returns the route a job for name is sent on.
func (c *Client) Route(name string) inferenceapi.Route {
	if r, ok := c.models[name]; ok {
		return r
	}
	return inferenceapi.Route{Model: name}
}

// ProviderModel returns the provider model id a job for name is sent to.
func (c *Client) ProviderModel(name string) string {
	return c.Route(name).Model
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type message struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict,omitempty"`
}

type responseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *jsonSchema `json:"json_schema,omitempty"`
}

// reasoning is OpenRouter's reasoning object, sent only to turn reasoning
// off: the worker never transmits it, so it is paid for and discarded.
type reasoning struct {
	Enabled bool `json:"enabled"`
}

// thinkingSwitch is Z.ai's thinking object, sent only to turn thinking off
// for the same reason as reasoning.
type thinkingSwitch struct {
	Type string `json:"type"`
}

type chatRequest struct {
	Model           string                            `json:"model"`
	Messages        []message                         `json:"messages"`
	Stream          bool                              `json:"stream"`
	StreamOptions   *streamOptions                    `json:"stream_options,omitempty"`
	Temperature     float64                           `json:"temperature"`
	Seed            int                               `json:"seed"`
	MaxTokens       int                               `json:"max_tokens,omitempty"`
	ReasoningEffort string                            `json:"reasoning_effort,omitempty"`
	Reasoning       *reasoning                        `json:"reasoning,omitempty"`
	Thinking        *thinkingSwitch                   `json:"thinking,omitempty"`
	ResponseFormat  *responseFormat                   `json:"response_format,omitempty"`
	Provider        *inferenceapi.ProviderPreferences `json:"provider,omitempty"`
}

// delta is both a streamed choice delta and a batch choice message. The
// reasoning text arrives as "reasoning" on OpenRouter and as
// "reasoning_content" on DeepSeek and vLLM.
type delta struct {
	Content          string `json:"content"`
	Reasoning        string `json:"reasoning"`
	ReasoningContent string `json:"reasoning_content"`
}

func (d delta) thinking() string {
	return d.Reasoning + d.ReasoningContent
}

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type apiError struct {
	Message string `json:"message"`
	Code    any    `json:"code"`
}

type chatResponse struct {
	Choices []struct {
		Message      delta  `json:"message"`
		Delta        delta  `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *usage    `json:"usage"`
	Error *apiError `json:"error"`
}

func (e *apiError) err() error {
	if e.Code != nil {
		return fmt.Errorf("provider error %v: %s", e.Code, e.Message)
	}
	return fmt.Errorf("provider error: %s", e.Message)
}

// Generate sends a single-prompt completion and returns the answer.
func (c *Client) Generate(ctx context.Context, model, prompt string) (string, error) {
	return c.Chat(ctx, model, []ollama.ChatMessage{{Role: "user", Content: prompt}})
}

// Chat sends a multi-turn conversation and returns the assistant's answer.
func (c *Client) Chat(ctx context.Context, model string, messages []ollama.ChatMessage) (string, error) {
	resp, err := c.post(ctx, c.request(ctx, model, messages, false))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	var body chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("decode chat completion: %w", err)
	}
	if body.Error != nil {
		return "", body.Error.err()
	}
	if len(body.Choices) == 0 {
		return "", fmt.Errorf("%w: the provider returned no choices", ollama.ErrEmptyGeneration)
	}
	msg := body.Choices[0].Message
	if err := emptyGeneration(len(msg.Content), len(msg.thinking())); err != nil {
		return "", err
	}
	return msg.Content, nil
}

// GenerateStream is the streaming form of Generate. images are base64
// payloads, as Ollama takes them; they are sent as data URLs.
func (c *Client) GenerateStream(ctx context.Context, model, prompt string, images []string, h ollama.StreamHandlers) (string, ollama.StreamStats, error) {
	return c.ChatStream(ctx, model, []ollama.ChatMessage{{Role: "user", Content: prompt, Images: images}}, h)
}

// ChatStream is the streaming form of Chat. The returned answer is
// byte-identical to the concatenation of every OnToken delta; reasoning goes
// only to OnThinking, because the answer is what completeJob commits to.
func (c *Client) ChatStream(ctx context.Context, model string, messages []ollama.ChatMessage, h ollama.StreamHandlers) (string, ollama.StreamStats, error) {
	start := time.Now()
	resp, err := c.post(ctx, c.request(ctx, model, messages, true))
	if err != nil {
		return "", ollama.StreamStats{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	var full strings.Builder
	var thinking int
	var firstToken time.Time
	var tokens usage
	finished := false

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, streamLineInitialBytes), streamLineMaxBytes)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		// Blank lines separate events; ":" lines are keep-alive comments
		// (OpenRouter sends ": OPENROUTER PROCESSING" while it queues).
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		data, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		data = bytes.TrimSpace(data)
		if string(data) == "[DONE]" {
			finished = true
			break
		}
		var chunk chatResponse
		if err := json.Unmarshal(data, &chunk); err != nil {
			return "", ollama.StreamStats{}, fmt.Errorf("decode stream chunk: %w", err)
		}
		if chunk.Error != nil {
			return "", ollama.StreamStats{}, chunk.Error.err()
		}
		if chunk.Usage != nil {
			tokens = *chunk.Usage
		}
		for _, choice := range chunk.Choices {
			if text := choice.Delta.thinking(); text != "" {
				thinking += len(text)
				if h.OnThinking != nil {
					if err := h.OnThinking(text); err != nil {
						return "", ollama.StreamStats{}, fmt.Errorf("chat thinking callback: %w", err)
					}
				}
			}
			if text := choice.Delta.Content; text != "" {
				if firstToken.IsZero() {
					firstToken = time.Now()
				}
				full.WriteString(text)
				if h.OnToken != nil {
					if err := h.OnToken(text); err != nil {
						return "", ollama.StreamStats{}, fmt.Errorf("chat token callback: %w", err)
					}
				}
			}
			if choice.FinishReason != "" {
				finished = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", ollama.StreamStats{}, fmt.Errorf("read chat stream: %w", err)
	}
	// A body that ends without [DONE] or a finish_reason was cut off. The
	// answer is anchored on chain, so half of one must fail the job instead.
	if !finished {
		return "", ollama.StreamStats{}, errors.New("chat stream ended before the provider finished")
	}

	end := time.Now()
	stats := ollama.StreamStats{
		PromptTokens:  tokens.PromptTokens,
		EvalTokens:    tokens.CompletionTokens,
		ThinkingBytes: thinking,
		TotalDuration: end.Sub(start),
	}
	if !firstToken.IsZero() {
		stats.PromptEvalDuration = firstToken.Sub(start)
		stats.EvalDuration = end.Sub(firstToken)
	}
	if err := emptyGeneration(full.Len(), thinking); err != nil {
		return "", stats, err
	}
	return full.String(), stats, nil
}

func (c *Client) request(ctx context.Context, model string, messages []ollama.ChatMessage, stream bool) chatRequest {
	route := c.Route(model)
	params := c.paramsFor(ctx, model)
	req := chatRequest{
		Model:    route.Model,
		Messages: make([]message, 0, len(messages)),
		Stream:   stream,
		Seed:     deterministicSeed,
		// Ollama's -1 (unlimited) and -2 (fill context) have no API
		// equivalent; omitting max_tokens is the closest.
		MaxTokens:       max(c.opts.NumPredict, 0),
		ReasoningEffort: c.opts.ThinkLevel,
		ResponseFormat:  responseFormatFor(c.opts.Format),
		// A pinned route is served by the one provider and quantization the
		// disputer re-runs it on, never a fallback with other weights.
		Provider: route.Preferences(),
	}
	// Ollama's think=false. ThinkLevel takes precedence, as it does there.
	if c.openRouter && c.opts.ThinkLevel == "" && c.opts.Think != nil && !*c.opts.Think {
		req.Reasoning = &reasoning{Enabled: false}
	}
	// Without this a GLM model thinks on every job, and thinking shares
	// max_tokens with the answer: a longer answer runs out of budget mid-thought
	// and the job fails with an empty response.
	if c.zai && c.opts.ThinkLevel == "" && c.opts.Think != nil && !*c.opts.Think {
		req.Thinking = &thinkingSwitch{Type: "disabled"}
	}
	// A pinned route requires its provider to take every parameter sent, so
	// one it does not list would fail the request; the disputer drops the
	// same ones (inferenceapi.Params).
	if !params.Accepts("reasoning") {
		req.Reasoning = nil
	}
	if !params.Accepts("reasoning_effort") {
		req.ReasoningEffort = ""
	}
	if c.opts.Temperature != nil {
		req.Temperature = *c.opts.Temperature
	}
	if stream {
		req.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	for _, m := range messages {
		req.Messages = append(req.Messages, message{Role: m.Role, Content: messageContent(m)})
	}
	return req
}

func messageContent(m ollama.ChatMessage) any {
	if len(m.Images) == 0 {
		return m.Content
	}
	parts := make([]contentPart, 0, len(m.Images)+1)
	if m.Content != "" {
		parts = append(parts, contentPart{Type: "text", Text: m.Content})
	}
	for _, img := range m.Images {
		parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{URL: imageDataURL(img)}})
	}
	return parts
}

// imageDataURL wraps a bare base64 image (Ollama's format) in a data URL,
// sniffing the media type because the API needs one and Ollama never had it.
func imageDataURL(b64 string) string {
	if strings.HasPrefix(b64, "data:") {
		return b64
	}
	head, _ := base64.StdEncoding.DecodeString(b64[:min(len(b64), 512)/4*4])
	return "data:" + http.DetectContentType(head) + ";base64," + b64
}

// responseFormatFor translates Ollama's format knob: "json" is JSON mode and
// any other value is a JSON schema.
func responseFormatFor(format any) *responseFormat {
	switch f := format.(type) {
	case nil:
		return nil
	case string:
		if f == "json" {
			return &responseFormat{Type: "json_object"}
		}
		return nil
	case json.RawMessage:
		if string(f) == `"json"` {
			return &responseFormat{Type: "json_object"}
		}
		return &responseFormat{Type: "json_schema", JSONSchema: &jsonSchema{Name: "response", Schema: f}}
	default:
		schema, err := json.Marshal(f)
		if err != nil {
			return nil
		}
		return &responseFormat{Type: "json_schema", JSONSchema: &jsonSchema{Name: "response", Schema: schema}}
	}
}

func (c *Client) post(ctx context.Context, body chatRequest) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal chat completion request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("create chat completion request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if body.Stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	c.authorize(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("chat completion request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		return nil, statusError("chat completion", resp)
	}
	return resp, nil
}

func (c *Client) authorize(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
}

func statusError(what string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
	return fmt.Errorf("%s returned status %d: %s", what, resp.StatusCode, strings.TrimSpace(string(body)))
}

func emptyGeneration(contentBytes, thinkingBytes int) error {
	if contentBytes > 0 {
		return nil
	}
	if thinkingBytes > 0 {
		return fmt.Errorf(
			"%w: the whole generation arrived as reasoning (%d bytes), which is never transmitted",
			ollama.ErrEmptyGeneration,
			thinkingBytes,
		)
	}
	return ollama.ErrEmptyGeneration
}

// ListModels returns the model ids the endpoint serves (GET /models).
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create models request: %w", err)
	}
	c.authorize(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("models request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, statusError("models", resp)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("decode models: %w", err)
	}
	ids := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// isServed reports whether served lists id. An untagged id also matches
// id:latest: Ollama lists every model with its tag but serves the bare name
// as :latest, so a route "llama3-8b" works although only
// "llama3-8b:latest" is listed.
func isServed(served []string, id string) bool {
	if slices.Contains(served, id) {
		return true
	}
	base := id[strings.LastIndex(id, "/")+1:]
	return !strings.Contains(base, ":") && slices.Contains(served, id+":latest")
}

// VerifyModels checks that the endpoint serves the provider model behind
// every name in models.
func (c *Client) VerifyModels(ctx context.Context, models []string) error {
	served, err := c.ListModels(ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, name := range models {
		if id := c.ProviderModel(name); !isServed(served, id) {
			missing = append(missing, fmt.Sprintf("%s (as %s)", name, id))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("models not served at %s: %s", c.baseURL, strings.Join(missing, ", "))
	}
	return nil
}
