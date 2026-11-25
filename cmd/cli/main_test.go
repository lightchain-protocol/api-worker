package main

import (
	"flag"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckArgs(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"run", "keygen", "register", "add-models", "deregister", "drain", "status", "balance", "withdraw"} {
		t.Run(cmd, func(t *testing.T) {
			t.Parallel()
			help, err := checkArgs(cmd, nil)
			require.NoError(t, err)
			assert.False(t, help)

			for _, h := range []string{"-h", "-help", "--help", "help"} {
				help, err = checkArgs(cmd, []string{h})
				require.NoError(t, err, h)
				assert.True(t, help, "%s %s prints the usage and does nothing else", cmd, h)
			}

			for _, args := range [][]string{{"--yes"}, {"now"}, {"--help", "now"}} {
				_, err = checkArgs(cmd, args)
				require.Error(t, err, "%s %v must be refused, not run", cmd, args)
				assert.Contains(t, err.Error(), cmd+" takes no arguments")
			}
		})
	}
}

func TestCheckArgs_LeavesFlagCommandsToTheirFlagSet(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"init", "import-key", "preflight", "undrain", "release", "watch"} {
		help, err := checkArgs(cmd, []string{"--yes", "--help"})
		require.NoError(t, err, cmd)
		assert.False(t, help, cmd)
	}
}

// exitCode swaps quitProcess for one that records the code and unwinds, so
// a refused parse can be observed without ending the test binary.
func exitCode(t *testing.T, f func()) (code int, exited bool) {
	t.Helper()
	type exit struct{ code int }
	prev := quitProcess
	quitProcess = func(c int) { panic(exit{c}) }
	t.Cleanup(func() { quitProcess = prev })
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(exit)
			if !ok {
				panic(r)
			}
			code, exited = e.code, true
		}
	}()
	f()
	return 0, false
}

func TestParseFlags(t *testing.T) { //nolint:paralleltest // swaps the package-level quitProcess
	newFS := func() (*flag.FlagSet, *bool) {
		fs := flag.NewFlagSet("init", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		return fs, fs.Bool("yes", false, "")
	}

	fs, yes := newFS()
	_, exited := exitCode(t, func() { parseFlags(fs, []string{"--yes"}) })
	assert.False(t, exited)
	assert.True(t, *yes)

	fs, yes = newFS()
	code, exited := exitCode(t, func() { parseFlags(fs, []string{"now", "--yes"}) })
	assert.True(t, exited, "a leftover argument must stop the command")
	assert.Equal(t, 2, code)
	assert.False(t, *yes, "--yes after the stray argument was never parsed")

	fs, _ = newFS()
	code, exited = exitCode(t, func() { parseFlags(fs, []string{"--nope"}) })
	assert.True(t, exited)
	assert.Equal(t, 1, code)
}
