package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// Inference backends selectable with INFERENCE_BACKEND.
const (
	BackendOllama = "ollama"
	BackendOpenAI = "openai"
)

// DefaultInferenceAPIURL is OpenRouter, the provider most operators without
// a GPU start from. Any OpenAI-compatible base URL works.
const DefaultInferenceAPIURL = "https://openrouter.ai/api/v1"

// InferenceAPI configures the "openai" backend: jobs are served from an
// OpenAI-compatible chat completions API with the operator's own key instead
// of a local Ollama.
type InferenceAPI struct {
	// URL is the API base, e.g. https://openrouter.ai/api/v1.
	URL string
	// Key is sent as a bearer token. Empty is allowed for a local server
	// (vLLM, llama.cpp) that takes none; preflight reports a 401 otherwise.
	Key string
	// Models maps a SUPPORTED_MODELS name to the provider's model id. A name
	// with no entry is sent unchanged, which suits a server that already
	// serves the on-chain names.
	Models map[string]string
}

// loadInferenceBackend reads INFERENCE_BACKEND and, for the openai backend,
// the INFERENCE_API_* variables. supported is SUPPORTED_MODELS, which every
// INFERENCE_API_MODELS name must belong to.
func loadInferenceBackend(supported []string, errs *[]string) (string, InferenceAPI) {
	backend := strings.ToLower(strings.TrimSpace(envOrDefault("INFERENCE_BACKEND", BackendOllama)))
	switch backend {
	case BackendOllama:
		return backend, InferenceAPI{}
	case BackendOpenAI:
	default:
		*errs = append(*errs, fmt.Sprintf("INFERENCE_BACKEND: want %q or %q, got %q", BackendOllama, BackendOpenAI, backend))
		return backend, InferenceAPI{}
	}

	api := InferenceAPI{
		URL: strings.TrimRight(envOrDefault("INFERENCE_API_URL", DefaultInferenceAPIURL), "/"),
		Key: strings.TrimSpace(os.Getenv("INFERENCE_API_KEY")),
	}
	if u, err := url.Parse(api.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		*errs = append(*errs, fmt.Sprintf("INFERENCE_API_URL: want an http(s) URL, got %q", api.URL))
	}
	api.Models = parseInferenceAPIModels(os.Getenv("INFERENCE_API_MODELS"), supported, errs)
	return backend, api
}

// parseInferenceAPIModels parses "name=provider-id;name2=provider-id2".
// Entries are split on ";" and then at the first "=", because model names
// carry colons (gpt-oss:20b) and provider ids carry slashes and colons
// (qwen/qwen3-8b:free) but neither carries "=" or ";".
func parseInferenceAPIModels(raw string, supported []string, errs *[]string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	known := make(map[string]struct{}, len(supported))
	for _, m := range supported {
		known[m] = struct{}{}
	}
	out := make(map[string]string)
	for _, entry := range strings.Split(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, id, found := strings.Cut(entry, "=")
		name, id = strings.TrimSpace(name), strings.TrimSpace(id)
		switch {
		case !found || name == "" || id == "":
			*errs = append(*errs, fmt.Sprintf("INFERENCE_API_MODELS: malformed entry %q (want name=provider-model)", entry))
		case len(known) > 0 && !isKnown(known, name):
			*errs = append(*errs, fmt.Sprintf("INFERENCE_API_MODELS: model %q is not in SUPPORTED_MODELS", name))
		case out[name] != "":
			*errs = append(*errs, fmt.Sprintf("INFERENCE_API_MODELS: duplicate entry for model %q", name))
		default:
			out[name] = id
		}
	}
	return out
}

func isKnown(known map[string]struct{}, name string) bool {
	_, ok := known[name]
	return ok
}
