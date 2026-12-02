package server

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/juev/hledger-lsp/internal/target"
)

func TestResolveTargetPublishesAfterLoader(t *testing.T) {
	ts := newTestServer()
	ts.probeTargetVersion = func(cliSettings) string { return "2.0" }
	for i := 0; i < 1000; i++ {
		ts.setInitialSettings(defaultServerSettings())
		done := make(chan bool, 1)
		go func() { done <- ts.resolveCurrentTarget() }()
		for ts.getSettings().Target != target.V2 {
			select {
			case changed := <-done:
				require.True(t, changed)
				require.Equal(t, target.V2, ts.getSettings().Target)
				done <- changed
			default:
				runtime.Gosched()
			}
		}
		loaderTarget := ts.loader.Target()
		require.True(t, <-done)
		require.Equal(t, target.V2, loaderTarget, "resolved settings became visible before the loader on iteration %d", i)
	}
}
