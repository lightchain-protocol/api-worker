package config

import (
	"math/big"
	"testing"

	"github.com/lightchain/pkg/inferenceapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad_InferenceBackendDefaultsToOllama(t *testing.T) {
	validEnv(t)

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, BackendOllama, cfg.InferenceBackend)
	assert.Equal(t, InferenceAPI{}, cfg.InferenceAPI)
}

func TestLoad_InferenceBackendOpenAI(t *testing.T) {
	validEnv(t)
	t.Setenv("SUPPORTED_MODELS", "gpt-oss:20b,qwen3-vl:8b")
	t.Setenv("INFERENCE_BACKEND", "OpenAI")
	t.Setenv("INFERENCE_API_KEY", " sk-or-v1-abc ")
	t.Setenv("INFERENCE_API_MODELS", "gpt-oss:20b=openai/gpt-oss-20b@deepinfra:fp4; qwen3-vl:8b = qwen/qwen3-vl-8b-instruct:free ;")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, BackendOpenAI, cfg.InferenceBackend)
	assert.Equal(t, InferenceAPI{
		URL: DefaultInferenceAPIURL,
		Key: "sk-or-v1-abc",
		Models: map[string]inferenceapi.Route{
			"gpt-oss:20b": {Model: "openai/gpt-oss-20b", Provider: "deepinfra", Quantization: "fp4"},
			"qwen3-vl:8b": {Model: "qwen/qwen3-vl-8b-instruct:free"},
		},
	}, cfg.InferenceAPI)
	assert.Equal(t, []string{"qwen3-vl:8b"}, cfg.InferenceAPI.Unpinned(cfg.SupportedModels))
}

func TestLoad_WorkerPrices(t *testing.T) {
	validEnv(t)
	t.Setenv("SUPPORTED_MODELS", "gpt-oss:20b,qwen3-vl:8b")
	t.Setenv("WORKER_PRICES", "gpt-oss:20b=2000000000000000; qwen3-vl:8b = 0")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, map[string]*big.Int{
		"gpt-oss:20b": big.NewInt(2_000_000_000_000_000),
		"qwen3-vl:8b": big.NewInt(0),
	}, cfg.WorkerPrices)

	// the on-chain maximum itself is accepted
	t.Setenv("WORKER_PRICES", "gpt-oss:20b=79228162514264337593543950335")
	cfg, err = Load()
	require.NoError(t, err)
	assert.Equal(t, maxWorkerPrice, cfg.WorkerPrices["gpt-oss:20b"])
}

func TestLoad_WorkerPricesErrors(t *testing.T) {
	for name, tc := range map[string]struct{ raw, want string }{
		"not a number": {"llama3-8b=0.002", `WORKER_PRICES: malformed entry "llama3-8b=0.002"`},
		"negative":     {"llama3-8b=-1", `WORKER_PRICES: malformed entry "llama3-8b=-1"`},
		"unsupported":  {"gpt-4o=1", `WORKER_PRICES: model "gpt-4o" is not in SUPPORTED_MODELS`},
		"duplicate":    {"llama3-8b=1;llama3-8b=2", `WORKER_PRICES: duplicate entry for model "llama3-8b"`},
		"above uint96": {"llama3-8b=79228162514264337593543950336", `WORKER_PRICES: llama3-8b: price 79228162514264337593543950336 wei is above the on-chain maximum 79228162514264337593543950335 (2^96-1)`},
	} {
		t.Run(name, func(t *testing.T) {
			validEnv(t)
			t.Setenv("WORKER_PRICES", tc.raw)
			_, err := Load()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestLoad_InferenceBackendErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"unknown backend":  {map[string]string{"INFERENCE_BACKEND": "vllm"}, `INFERENCE_BACKEND: want "ollama" or "openai", got "vllm"`},
		"bad url":          {map[string]string{"INFERENCE_API_URL": "openrouter.ai"}, "INFERENCE_API_URL: want an http(s) URL"},
		"malformed entry":  {map[string]string{"INFERENCE_API_MODELS": "llama3-8b"}, `malformed entry "llama3-8b"`},
		"unsupported name": {map[string]string{"INFERENCE_API_MODELS": "gpt-4o=openai/gpt-4o"}, `model "gpt-4o" is not in SUPPORTED_MODELS`},
		"duplicate name":   {map[string]string{"INFERENCE_API_MODELS": "llama3-8b=a;llama3-8b=b"}, `duplicate entry for model "llama3-8b"`},
		"bad quantization": {map[string]string{"INFERENCE_API_MODELS": "llama3-8b=a@p:fp7"}, `unknown quantization "fp7"`},
	} {
		t.Run(name, func(t *testing.T) {
			validEnv(t)
			if _, set := tc.env["INFERENCE_BACKEND"]; !set {
				t.Setenv("INFERENCE_BACKEND", BackendOpenAI)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}
