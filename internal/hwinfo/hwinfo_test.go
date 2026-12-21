package hwinfo

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWorkerVersion(t *testing.T) {
	old := Version
	defer func() { Version = old }()

	Version = "v0.1.0-beta.3"
	assert.Equal(t, "v0.1.0-beta.3", WorkerVersion())
	Version = ""
	got := WorkerVersion()
	assert.True(t, got == "dev" || strings.HasPrefix(got, "dev+"), "want dev or dev+<rev>, got %q", got)
}

func TestBuild(t *testing.T) {
	old := Version
	defer func() { Version = old }()

	Version = "v1.2.3"
	assert.Regexp(t, `^lightchain-worker v1\.2\.3 \(go[^,]+, \w+/\w+\) BETA \(testnet\)$`, Build())
}
