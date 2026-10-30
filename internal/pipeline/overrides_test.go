package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lightchain/worker/internal/ollama"
	"github.com/lightchain/worker/internal/openai"
)

type plainInferenceClient struct{}

func (plainInferenceClient) Generate(context.Context, string, string) (string, error) { return "", nil }
func (plainInferenceClient) Chat(context.Context, string, []ollama.ChatMessage) (string, error) {
	return "", nil
}

func TestWithOverrides_AppliesToBothBackends(t *testing.T) {
	t.Parallel()
	for name, client := range map[string]InferenceClient{
		"ollama": ollama.NewOllamaClient("http://127.0.0.1:1", time.Second),
		"openai": openai.NewClient("http://127.0.0.1:1", "", nil, time.Second, ollama.ClientOptions{}),
	} {
		got, ok := withOverrides(client, func(o *ollama.ClientOptions) { o.NumPredict = 7 })
		require.True(t, ok, name)
		assert.Equal(t, 7, got.Options().NumPredict, name)
	}

	_, ok := withOverrides(plainInferenceClient{}, func(*ollama.ClientOptions) {})
	assert.False(t, ok)
}
