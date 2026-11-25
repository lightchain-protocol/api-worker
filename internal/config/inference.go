package config

import (
	"fmt"
	"math/big"
	"net/url"
	"os"
	"strings"

	"github.com/lightchain/pkg/inferenceapi"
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
	// Models maps a SUPPORTED_MODELS name to the route it is served on: the
	// provider's model id and, on OpenRouter, the provider and quantization
	// pinned for it. A name with no entry is sent unchanged and unpinned,
	// which suits a server that already serves the on-chain names.
	Models map[string]inferenceapi.Route
}

// Unpinned returns the SUPPORTED_MODELS names whose route lets the endpoint
// pick the provider. On a router such as OpenRouter that means a job may be
// served by different weights than the disputer re-runs it on.
func (a InferenceAPI) Unpinned(supported []string) []string {
	var out []string
	for _, name := range supported {
		if !a.Models[name].Pinned() {
			out = append(out, name)
		}
	}
	return out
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

// parseInferenceAPIModels parses "name=route;name2=route2", where a route is
// provider-model[@provider[:quantization]] (inferenceapi.ParseRoutes). Every
// name must be in SUPPORTED_MODELS.
func parseInferenceAPIModels(raw string, supported []string, errs *[]string) map[string]inferenceapi.Route {
	routes, err := inferenceapi.ParseRoutes(raw)
	if err != nil {
		for _, line := range strings.Split(err.Error(), "\n") {
			*errs = append(*errs, "INFERENCE_API_MODELS: "+line)
		}
	}
	if len(routes) == 0 {
		return nil
	}
	known := make(map[string]struct{}, len(supported))
	for _, m := range supported {
		known[m] = struct{}{}
	}
	for name := range routes {
		if len(known) > 0 && !isKnown(known, name) {
			*errs = append(*errs, fmt.Sprintf("INFERENCE_API_MODELS: model %q is not in SUPPORTED_MODELS", name))
			delete(routes, name)
		}
	}
	return routes
}

func isKnown(known map[string]struct{}, name string) bool {
	_, ok := known[name]
	return ok
}

// maxWorkerPrice is the highest price SessionManager.setWorkerPrice accepts
// (type(uint96).max): a delegated job's fee is recorded as a uint96.
var maxWorkerPrice = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(1))

// parseWorkerPrices parses WORKER_PRICES, "name=wei;name2=wei2": the per-job
// price this worker asks for a SUPPORTED_MODELS model, in wei. A model with
// no entry is priced at the model's governance fee. Prices are integers in
// wei, as SessionManager.setWorkerPrice takes them, at most 2^96-1; 0 clears
// a price.
func parseWorkerPrices(raw string, supported []string, errs *[]string) map[string]*big.Int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	known := make(map[string]struct{}, len(supported))
	for _, m := range supported {
		known[m] = struct{}{}
	}
	out := make(map[string]*big.Int)
	for _, entry := range strings.Split(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, wei, found := strings.Cut(entry, "=")
		name, wei = strings.TrimSpace(name), strings.TrimSpace(wei)
		price, ok := new(big.Int).SetString(wei, 10)
		switch {
		case !found || name == "" || !ok || price.Sign() < 0:
			*errs = append(*errs, fmt.Sprintf("WORKER_PRICES: malformed entry %q (want name=wei)", entry))
		case price.Cmp(maxWorkerPrice) > 0:
			*errs = append(*errs, fmt.Sprintf("WORKER_PRICES: %s: price %s wei is above the on-chain maximum %s (2^96-1)", name, price, maxWorkerPrice))
		case !isKnown(known, name):
			*errs = append(*errs, fmt.Sprintf("WORKER_PRICES: model %q is not in SUPPORTED_MODELS", name))
		case out[name] != nil:
			*errs = append(*errs, fmt.Sprintf("WORKER_PRICES: duplicate entry for model %q", name))
		default:
			out[name] = price
		}
	}
	return out
}
