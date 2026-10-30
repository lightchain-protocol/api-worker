package config

import (
	"testing"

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
	t.Setenv("INFERENCE_API_MODELS", "gpt-oss:20b=openai/gpt-oss-20b; qwen3-vl:8b = qwen/qwen3-vl-8b-instruct:free ;")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, BackendOpenAI, cfg.InferenceBackend)
	assert.Equal(t, InferenceAPI{
		URL: DefaultInferenceAPIURL,
		Key: "sk-or-v1-abc",
		Models: map[string]string{
			"gpt-oss:20b": "openai/gpt-oss-20b",
			"qwen3-vl:8b": "qwen/qwen3-vl-8b-instruct:free",
		},
	}, cfg.InferenceAPI)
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
