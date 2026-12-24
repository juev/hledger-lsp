package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"github.com/juev/hledger-lsp/internal/fmtcmd"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
)

// newSettingsTestServer pins the target so refresh counts do not depend on the
// hledger installed on the test machine. Target resolution has its own tests.
func newSettingsTestServer() *Server {
	srv := NewServer()
	srv.probeTargetVersion = func(cliSettings) string { return "1.52.4" }
	return srv
}

func TestDefaultServerSettings(t *testing.T) {
	s := defaultServerSettings()

	if s.Completion.MaxResults != 50 {
		t.Errorf("Completion.MaxResults = %d, want 50", s.Completion.MaxResults)
	}
	if s.Limits.MaxFileSizeBytes != include.DefaultLimits().MaxFileSizeBytes {
		t.Errorf("Limits.MaxFileSizeBytes = %d, want %d", s.Limits.MaxFileSizeBytes, include.DefaultLimits().MaxFileSizeBytes)
	}

	// Features should default to true
	if !s.Features.Hover {
		t.Error("Features.Hover should default to true")
	}
	if !s.Features.Completion {
		t.Error("Features.Completion should default to true")
	}
	if !s.Features.Formatting {
		t.Error("Features.Formatting should default to true")
	}
	if !s.Features.Diagnostics {
		t.Error("Features.Diagnostics should default to true")
	}
	if !s.Features.SemanticTokens {
		t.Error("Features.SemanticTokens should default to true")
	}
	if !s.Features.CodeActions {
		t.Error("Features.CodeActions should default to true")
	}
	// InlineCompletion should default to true
	if !s.Features.InlineCompletion {
		t.Error("Features.InlineCompletion should default to true")
	}
	// CodeLens should default to false
	if s.Features.CodeLens {
		t.Error("Features.CodeLens should default to false")
	}

	// Completion settings
	if !s.Completion.FuzzyMatching {
		t.Error("Completion.FuzzyMatching should default to true")
	}
	if !s.Completion.ShowCounts {
		t.Error("Completion.ShowCounts should default to true")
	}
	if !s.Completion.IncludeNotes {
		t.Error("Completion.IncludeNotes should default to true")
	}

	// Diagnostics settings. The defaults follow hledger: account declarations
	// are only required under --strict, and commodity directives are optional.
	if s.Diagnostics.AccountCheck != accountCheckOff {
		t.Errorf("Diagnostics.AccountCheck = %q, want %q", s.Diagnostics.AccountCheck, accountCheckOff)
	}
	if s.Diagnostics.UndeclaredCommodities {
		t.Error("Diagnostics.UndeclaredCommodities should default to false")
	}
	if !s.Diagnostics.UnbalancedTransactions {
		t.Error("Diagnostics.UnbalancedTransactions should default to true")
	}
	if !s.Diagnostics.BalanceAssertions {
		t.Error("Diagnostics.BalanceAssertions should default to true")
	}
	if s.Diagnostics.DebounceMs != 100 {
		t.Errorf("Diagnostics.DebounceMs = %d, want 100", s.Diagnostics.DebounceMs)
	}

	// Formatting settings
	if s.Formatting.IndentSize != 4 {
		t.Errorf("Formatting.IndentSize = %d, want 4", s.Formatting.IndentSize)
	}
	if !s.Formatting.AlignAmounts {
		t.Error("Formatting.AlignAmounts should default to true")
	}
	if s.Formatting.MinAlignmentColumn != 0 {
		t.Errorf("Formatting.MinAlignmentColumn = %d, want 0 (auto from file content)", s.Formatting.MinAlignmentColumn)
	}

	// CLI settings
	if !s.CLI.Enabled {
		t.Error("CLI.Enabled should default to true")
	}
	if s.CLI.Path != "hledger" {
		t.Errorf("CLI.Path = %q, want %q", s.CLI.Path, "hledger")
	}
	if s.CLI.Timeout != 30*time.Second {
		t.Errorf("CLI.Timeout = %v, want %v", s.CLI.Timeout, 30*time.Second)
	}
}

func TestParseSettingsFromRaw_Features(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"features": map[string]interface{}{
			"hover":            false,
			"completion":       false,
			"formatting":       false,
			"diagnostics":      false,
			"semanticTokens":   false,
			"codeActions":      false,
			"inlineCompletion": true,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Features.Hover {
		t.Error("Features.Hover should be false")
	}
	if result.Features.Completion {
		t.Error("Features.Completion should be false")
	}
	if result.Features.Formatting {
		t.Error("Features.Formatting should be false")
	}
	if result.Features.Diagnostics {
		t.Error("Features.Diagnostics should be false")
	}
	if result.Features.SemanticTokens {
		t.Error("Features.SemanticTokens should be false")
	}
	if result.Features.CodeActions {
		t.Error("Features.CodeActions should be false")
	}
	if !result.Features.InlineCompletion {
		t.Error("Features.InlineCompletion should be true")
	}
}

func TestParseSettingsFromRaw_Completion(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"completion": map[string]interface{}{
			"maxResults":    100,
			"fuzzyMatching": false,
			"showCounts":    false,
			"includeNotes":  false,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Completion.MaxResults != 100 {
		t.Errorf("Completion.MaxResults = %d, want 100", result.Completion.MaxResults)
	}
	if result.Completion.FuzzyMatching {
		t.Error("Completion.FuzzyMatching should be false")
	}
	if result.Completion.ShowCounts {
		t.Error("Completion.ShowCounts should be false")
	}
	if result.Completion.IncludeNotes {
		t.Error("Completion.IncludeNotes should be false")
	}
}

func TestParseSettingsFromRaw_Diagnostics(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"diagnostics": map[string]interface{}{
			"undeclaredAccounts":     false,
			"undeclaredCommodities":  false,
			"unbalancedTransactions": false,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Diagnostics.AccountCheck != accountCheckOff {
		t.Errorf("Diagnostics.AccountCheck = %q, want %q (legacy false disables the check)", result.Diagnostics.AccountCheck, accountCheckOff)
	}
	if result.Diagnostics.UndeclaredCommodities {
		t.Error("Diagnostics.UndeclaredCommodities should be false")
	}
	if result.Diagnostics.UnbalancedTransactions {
		t.Error("Diagnostics.UnbalancedTransactions should be false")
	}
}

func TestParseSettingsFromRaw_AccountCheck(t *testing.T) {
	base := defaultServerSettings()

	t.Run("explicit mode wins over the legacy flag", func(t *testing.T) {
		raw := map[string]interface{}{
			"diagnostics": map[string]interface{}{
				"accountCheck":       "strict",
				"undeclaredAccounts": true,
			},
		}
		assert.Equal(t, accountCheckStrict, parseSettingsFromRaw(base, raw).Diagnostics.AccountCheck)
	})

	t.Run("legacy true maps to lint", func(t *testing.T) {
		raw := map[string]interface{}{
			"diagnostics": map[string]interface{}{"undeclaredAccounts": true},
		}
		assert.Equal(t, accountCheckLint, parseSettingsFromRaw(base, raw).Diagnostics.AccountCheck)
	})

	t.Run("dotted key", func(t *testing.T) {
		raw := map[string]interface{}{"diagnostics.accountCheck": "lint"}
		assert.Equal(t, accountCheckLint, parseSettingsFromRaw(base, raw).Diagnostics.AccountCheck)
	})

	t.Run("unknown value falls back to the default", func(t *testing.T) {
		raw := map[string]interface{}{
			"diagnostics": map[string]interface{}{"accountCheck": "sometimes"},
		}
		assert.Equal(t, accountCheckOff, parseSettingsFromRaw(base, raw).Diagnostics.AccountCheck)
	})

	t.Run("balance assertions and debounce", func(t *testing.T) {
		raw := map[string]interface{}{
			"diagnostics": map[string]interface{}{
				"balanceAssertions": false,
				"debounceMs":        250,
			},
		}
		result := parseSettingsFromRaw(base, raw)
		assert.False(t, result.Diagnostics.BalanceAssertions)
		assert.Equal(t, 250, result.Diagnostics.DebounceMs)
	})
}

func TestParseSettingsFromRaw_Formatting(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"formatting": map[string]interface{}{
			"indentSize":         2,
			"alignAmounts":       false,
			"minAlignmentColumn": 50,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Formatting.IndentSize != 2 {
		t.Errorf("Formatting.IndentSize = %d, want 2", result.Formatting.IndentSize)
	}
	if result.Formatting.AlignAmounts {
		t.Error("Formatting.AlignAmounts should be false")
	}
	if result.Formatting.MinAlignmentColumn != 50 {
		t.Errorf("Formatting.MinAlignmentColumn = %d, want 50", result.Formatting.MinAlignmentColumn)
	}
}

func TestParseSettingsFromRaw_Formatting_AmountAlignmentColumn(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"formatting": map[string]interface{}{
			"indentSize":            2,
			"alignAmounts":          true,
			"amountAlignmentColumn": 45,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Formatting.IndentSize != 2 {
		t.Errorf("Formatting.IndentSize = %d, want 2", result.Formatting.IndentSize)
	}
	if !result.Formatting.AlignAmounts {
		t.Error("Formatting.AlignAmounts should be true")
	}
	if result.Formatting.AmountAlignmentColumn != 45 {
		t.Errorf("Formatting.AmountAlignmentColumn = %d, want 45", result.Formatting.AmountAlignmentColumn)
	}
	if result.Formatting.MinAlignmentColumn != 0 {
		t.Errorf("Formatting.MinAlignmentColumn = %d, want 0 when amountAlignmentColumn is used", result.Formatting.MinAlignmentColumn)
	}
}

func TestParseSettingsFromRaw_Formatting_FlatAmountAlignmentColumn(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"formatting.indentSize":            8,
		"formatting.amountAlignmentColumn": 42,
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Formatting.IndentSize != 8 {
		t.Errorf("Formatting.IndentSize = %d, want 8", result.Formatting.IndentSize)
	}
	if result.Formatting.AmountAlignmentColumn != 42 {
		t.Errorf("Formatting.AmountAlignmentColumn = %d, want 42", result.Formatting.AmountAlignmentColumn)
	}
	if result.Formatting.MinAlignmentColumn != 0 {
		t.Errorf("Formatting.MinAlignmentColumn = %d, want 0 when flat amountAlignmentColumn is used", result.Formatting.MinAlignmentColumn)
	}
}

func TestParseSettingsFromRaw_Formatting_AmountAlignmentTarget(t *testing.T) {
	t.Run("nested", func(t *testing.T) {
		result := parseSettingsFromRaw(defaultServerSettings(), map[string]interface{}{
			"formatting": map[string]interface{}{
				"amountAlignmentTarget": "posting",
			},
		})
		if result.Formatting.AmountAlignmentTarget != "posting" {
			t.Errorf("AmountAlignmentTarget = %q, want \"posting\"", result.Formatting.AmountAlignmentTarget)
		}
	})

	t.Run("flat", func(t *testing.T) {
		result := parseSettingsFromRaw(defaultServerSettings(), map[string]interface{}{
			"formatting.amountAlignmentTarget": "posting",
		})
		if result.Formatting.AmountAlignmentTarget != "posting" {
			t.Errorf("AmountAlignmentTarget = %q, want \"posting\"", result.Formatting.AmountAlignmentTarget)
		}
	})

	t.Run("absent leaves empty", func(t *testing.T) {
		result := parseSettingsFromRaw(defaultServerSettings(), map[string]interface{}{
			"formatting": map[string]interface{}{"indentSize": 4},
		})
		if result.Formatting.AmountAlignmentTarget != "" {
			t.Errorf("AmountAlignmentTarget = %q, want empty", result.Formatting.AmountAlignmentTarget)
		}
	})
}

func TestParseSettingsFromRaw_Formatting_AlignmentOptOuts(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		settings := defaultServerSettings()
		assert.True(t, settings.Formatting.AlignBalanceAssertions)
		assert.True(t, settings.Formatting.AlignCostPostings)
	})

	t.Run("nested", func(t *testing.T) {
		settings := parseSettingsFromRaw(defaultServerSettings(), map[string]interface{}{
			"formatting": map[string]interface{}{
				"alignBalanceAssertions": false,
				"alignCostPostings":      false,
			},
		})
		assert.False(t, settings.Formatting.AlignBalanceAssertions)
		assert.False(t, settings.Formatting.AlignCostPostings)
		opts := formatterOptionsFrom(settings.Formatting)
		assert.True(t, opts.DisableBalanceAssertionAlignment)
		assert.True(t, opts.DisableCostPostingAlignment)
	})

	t.Run("flat", func(t *testing.T) {
		settings := parseSettingsFromRaw(defaultServerSettings(), map[string]interface{}{
			"formatting.alignBalanceAssertions": false,
			"formatting.alignCostPostings":      false,
		})
		assert.False(t, settings.Formatting.AlignBalanceAssertions)
		assert.False(t, settings.Formatting.AlignCostPostings)
	})
}

func TestServer_SetSettings_ClearsAlignmentCacheOnAlignmentOptOutChange(t *testing.T) {
	for _, change := range []func(*formattingSettings){
		func(f *formattingSettings) { f.AlignBalanceAssertions = false },
		func(f *formattingSettings) { f.AlignCostPostings = false },
	} {
		srv := newSettingsTestServer()
		uri := "file:///test.journal"
		srv.alignmentCache.Store(uri, 42)
		settings := srv.getSettings()
		change(&settings.Formatting)
		srv.setSettings(settings)
		_, loaded := srv.alignmentCache.Load(uri)
		assert.False(t, loaded)
	}
}

func TestParseSettingsFromRaw_CLI(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"cli": map[string]interface{}{
			"enabled": false,
			"path":    "/usr/local/bin/hledger",
			"timeout": 60000,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.CLI.Enabled {
		t.Error("CLI.Enabled should be false")
	}
	if result.CLI.Path != "/usr/local/bin/hledger" {
		t.Errorf("CLI.Path = %q, want %q", result.CLI.Path, "/usr/local/bin/hledger")
	}
	if result.CLI.Timeout != 60*time.Second {
		t.Errorf("CLI.Timeout = %v, want %v", result.CLI.Timeout, 60*time.Second)
	}
}

func TestParseSettingsFromRaw_FlatKeys(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"features.hover":                 false,
		"features.inlineCompletion":      true,
		"diagnostics.undeclaredAccounts": false,
		"formatting.indentSize":          8,
		"formatting.minAlignmentColumn":  40,
		"cli.path":                       "/opt/hledger",
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Features.Hover {
		t.Error("Features.Hover should be false")
	}
	if !result.Features.InlineCompletion {
		t.Error("Features.InlineCompletion should be true")
	}
	if result.Diagnostics.AccountCheck != accountCheckOff {
		t.Errorf("Diagnostics.AccountCheck = %q, want %q", result.Diagnostics.AccountCheck, accountCheckOff)
	}
	if result.Formatting.IndentSize != 8 {
		t.Errorf("Formatting.IndentSize = %d, want 8", result.Formatting.IndentSize)
	}
	if result.Formatting.MinAlignmentColumn != 40 {
		t.Errorf("Formatting.MinAlignmentColumn = %d, want 40", result.Formatting.MinAlignmentColumn)
	}
	if result.CLI.Path != "/opt/hledger" {
		t.Errorf("CLI.Path = %q, want %q", result.CLI.Path, "/opt/hledger")
	}
}

func TestParseSettingsFromRaw_InlayHints(t *testing.T) {
	base := defaultServerSettings()
	if base.InlayHints.InferredAmountAlignment != inferredAlignTransaction {
		t.Fatalf("default inferred amount alignment = %q", base.InlayHints.InferredAmountAlignment)
	}
	if !base.Features.InlayHints || !base.InlayHints.InferredAmounts || base.InlayHints.RunningBalances || base.InlayHints.CostExpansion {
		t.Fatal("unexpected inlay hint defaults")
	}

	result := parseSettingsFromRaw(base, map[string]interface{}{
		"features": map[string]interface{}{"inlayHints": false},
		"inlayHints": map[string]interface{}{
			"inferredAmounts": false,
			"runningBalances": true,
			"costExpansion":   true,
		},
	})
	if result.Features.InlayHints || result.InlayHints.InferredAmounts || !result.InlayHints.RunningBalances || !result.InlayHints.CostExpansion {
		t.Fatal("nested inlay hint settings were not applied")
	}

	result = parseSettingsFromRaw(base, map[string]interface{}{
		"features.inlayHints":        false,
		"inlayHints.inferredAmounts": false,
		"inlayHints.runningBalances": true,
		"inlayHints.costExpansion":   true,
	})
	if result.Features.InlayHints || result.InlayHints.InferredAmounts || !result.InlayHints.RunningBalances || !result.InlayHints.CostExpansion {
		t.Fatal("dotted inlay hint settings were not applied")
	}
}

func TestToBool(t *testing.T) {
	tests := []struct {
		input interface{}
		want  bool
		ok    bool
	}{
		{true, true, true},
		{false, false, true},
		{"true", true, true},
		{"false", false, true},
		{"TRUE", true, true},
		{"FALSE", false, true},
		{1, false, false},
		{nil, false, false},
		{"", false, false},
	}

	for _, tt := range tests {
		got, ok := toBool(tt.input)
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("toBool(%v) = (%v, %v), want (%v, %v)", tt.input, got, ok, tt.want, tt.ok)
		}
	}
}

func TestToString(t *testing.T) {
	tests := []struct {
		input interface{}
		want  string
		ok    bool
	}{
		{"hello", "hello", true},
		{"", "", true},
		{123, "", false},
		{nil, "", false},
	}

	for _, tt := range tests {
		got, ok := toString(tt.input)
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("toString(%v) = (%q, %v), want (%q, %v)", tt.input, got, ok, tt.want, tt.ok)
		}
	}
}

func TestServer_SetSettings_UpdatesCLI(t *testing.T) {
	srv := newSettingsTestServer()

	settings := srv.getSettings()
	settings.CLI.Path = "/custom/path/hledger"
	settings.CLI.Timeout = 60 * time.Second
	srv.setSettings(settings)

	result := srv.getSettings()
	if result.CLI.Path != "/custom/path/hledger" {
		t.Errorf("CLI.Path = %q, want %q", result.CLI.Path, "/custom/path/hledger")
	}
	if result.CLI.Timeout != 60*time.Second {
		t.Errorf("CLI.Timeout = %v, want %v", result.CLI.Timeout, 60*time.Second)
	}
}

func TestServer_SetSettings_ClearsAlignmentCacheOnFormattingChange(t *testing.T) {
	srv := newSettingsTestServer()
	uri := "file:///test.journal"
	srv.alignmentCache.Store(uri, 42)

	settings := srv.getSettings()
	settings.Formatting.MinAlignmentColumn = 50
	srv.setSettings(settings)

	_, loaded := srv.alignmentCache.Load(uri)
	if loaded {
		t.Error("alignmentCache should be cleared when formatting settings change")
	}
}

func TestParseSettingsFromRaw_Diagnostics_BalanceTolerance(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"diagnostics": map[string]interface{}{
			"balanceTolerance": 0.01,
		},
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Diagnostics.BalanceTolerance != 0.01 {
		t.Errorf("Diagnostics.BalanceTolerance = %v, want 0.01", result.Diagnostics.BalanceTolerance)
	}
}

func TestParseSettingsFromRaw_Diagnostics_BalanceTolerance_FlatKey(t *testing.T) {
	base := defaultServerSettings()

	raw := map[string]interface{}{
		"diagnostics.balanceTolerance": 0.005,
	}

	result := parseSettingsFromRaw(base, raw)

	if result.Diagnostics.BalanceTolerance != 0.005 {
		t.Errorf("Diagnostics.BalanceTolerance = %v, want 0.005", result.Diagnostics.BalanceTolerance)
	}
}

func TestDefaultServerSettings_BalanceToleranceZero(t *testing.T) {
	s := defaultServerSettings()

	if s.Diagnostics.BalanceTolerance != 0 {
		t.Errorf("Diagnostics.BalanceTolerance = %v, want 0", s.Diagnostics.BalanceTolerance)
	}
}

func TestToFloat64(t *testing.T) {
	tests := []struct {
		input interface{}
		want  float64
		ok    bool
	}{
		{float64(0.01), 0.01, true},
		{float32(0.5), 0.5, true},
		{int(1), 1.0, true},
		{int64(2), 2.0, true},
		{"0.01", 0.01, true},
		{"abc", 0, false},
		{nil, 0, false},
		{true, 0, false},
	}

	for _, tt := range tests {
		got, ok := toFloat64(tt.input)
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("toFloat64(%v) = (%v, %v), want (%v, %v)", tt.input, got, ok, tt.want, tt.ok)
		}
	}
}

func TestDefaultServerSettings_AmountAlignmentMode(t *testing.T) {
	s := defaultServerSettings()
	if s.Formatting.AmountAlignmentMode != "right" {
		t.Errorf("Formatting.AmountAlignmentMode = %q, want %q", s.Formatting.AmountAlignmentMode, "right")
	}
}

func TestParseSettingsFromRaw_Formatting_AmountAlignmentMode(t *testing.T) {
	base := defaultServerSettings()

	t.Run("nested decimal", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting": map[string]interface{}{
				"amountAlignmentMode": "decimal",
			},
		}
		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "decimal" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "decimal")
		}
	})

	t.Run("nested right", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting": map[string]interface{}{
				"amountAlignmentMode": "right",
			},
		}
		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "right" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "right")
		}
	})

	t.Run("nested left", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting": map[string]interface{}{
				"amountAlignmentMode": "left",
			},
		}
		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "left" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "left")
		}
	})

	t.Run("invalid value falls back to right", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting": map[string]interface{}{
				"amountAlignmentMode": "invalid",
			},
		}
		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "right" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "right")
		}
	})

	t.Run("absent uses default", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting": map[string]interface{}{
				"indentSize": 2,
			},
		}
		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "right" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "right")
		}
	})
}

func TestParseSettingsFromRaw_Formatting_AmountAlignmentMode_FlatKey(t *testing.T) {
	base := defaultServerSettings()

	t.Run("decimal", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting.amountAlignmentMode": "decimal",
		}

		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "decimal" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "decimal")
		}
	})

	t.Run("left", func(t *testing.T) {
		raw := map[string]interface{}{
			"formatting.amountAlignmentMode": "left",
		}

		result := parseSettingsFromRaw(base, raw)
		if result.Formatting.AmountAlignmentMode != "left" {
			t.Errorf("AmountAlignmentMode = %q, want %q", result.Formatting.AmountAlignmentMode, "left")
		}
	})
}

func TestServer_SetSettings_ClearsAlignmentCacheOnAlignmentModeChange(t *testing.T) {
	srv := newSettingsTestServer()
	uri := "file:///test.journal"
	srv.alignmentCache.Store(uri, 42)

	settings := srv.getSettings()
	settings.Formatting.AmountAlignmentMode = "decimal"
	srv.setSettings(settings)

	_, loaded := srv.alignmentCache.Load(uri)
	if loaded {
		t.Error("alignmentCache should be cleared when AmountAlignmentMode changes")
	}
}

func TestServer_SetSettings_KeepsAlignmentCacheWhenFormattingUnchanged(t *testing.T) {
	srv := newSettingsTestServer()
	uri := "file:///test.journal"
	srv.alignmentCache.Store(uri, 42)

	settings := srv.getSettings()
	settings.CLI.Path = "/other/hledger"
	srv.setSettings(settings)

	val, loaded := srv.alignmentCache.Load(uri)
	if !loaded || val.(int) != 42 {
		t.Error("alignmentCache should be preserved when formatting settings don't change")
	}
}

func TestSettings_LegacyUndeclaredAccountsFalseDisablesTheCheck(t *testing.T) {
	base := defaultServerSettings()
	base.Diagnostics.AccountCheck = accountCheckLint

	// A refresh parses on top of the live settings, so the legacy boolean must
	// map both ways: false has to turn the check off again.
	settings := parseSettingsFromRaw(base, map[string]interface{}{
		"diagnostics": map[string]interface{}{"undeclaredAccounts": false},
	})
	assert.Equal(t, accountCheckOff, settings.Diagnostics.AccountCheck)

	enabled := parseSettingsFromRaw(defaultServerSettings(), map[string]interface{}{
		"diagnostics": map[string]interface{}{"undeclaredAccounts": true},
	})
	assert.Equal(t, accountCheckLint, enabled.Diagnostics.AccountCheck)
}

func TestFormatterDefaultsMatchHledgerFmt(t *testing.T) {
	if got, want := formatterOptionsFrom(defaultServerSettings().Formatting), fmtcmd.DefaultOptions(); got != want {
		t.Errorf("server defaults %+v differ from hledger-fmt defaults %+v", got, want)
	}
}

// configClient answers workspace/configuration with fixed settings and counts
// workspace/inlayHint/refresh requests.
type configClient struct {
	protocol.UnimplementedClient
	settings  protocol.LSPAny
	refreshes atomic.Int32
}

func (c *configClient) Configuration(context.Context, *protocol.ConfigurationParams) ([]protocol.LSPAny, error) {
	return []protocol.LSPAny{c.settings}, nil
}

func (c *configClient) InlayHintRefresh(context.Context) error {
	c.refreshes.Add(1)
	return nil
}

// The client asks for the hints of the first buffer before the server has
// fetched its configuration, so a setting that changes the hints must make the
// client ask again, or they stay as the defaults made them until another
// request comes along.
func TestRefreshConfiguration_RefreshesInlayHintsWhenTheirSettingsChange(t *testing.T) {
	enabled := mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"runningBalances": true}})
	refreshSupport := &protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
		Configuration: boolPtr(true),
		InlayHint:     &protocol.InlayHintWorkspaceClientCapabilities{RefreshSupport: boolPtr(true)},
	}}

	t.Run("changed", func(t *testing.T) {
		srv := newSettingsTestServer()
		_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: *refreshSupport})
		require.NoError(t, err)
		client := &configClient{settings: enabled}
		srv.SetClient(client)

		srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
		assert.True(t, srv.getSettings().InlayHints.RunningBalances)
		assert.Equal(t, int32(1), client.refreshes.Load())

		srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
		assert.Equal(t, int32(1), client.refreshes.Load(), "unchanged hint settings need no refresh")
	})

	t.Run("client without refresh support", func(t *testing.T) {
		srv := newSettingsTestServer()
		capabilities := *refreshSupport
		capabilities.Workspace = &protocol.WorkspaceClientCapabilities{Configuration: boolPtr(true)}
		_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: capabilities})
		require.NoError(t, err)
		client := &configClient{settings: enabled}
		srv.SetClient(client)

		srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
		assert.True(t, srv.getSettings().InlayHints.RunningBalances)
		assert.Zero(t, client.refreshes.Load())
	})
}

// Turning the inlay hints feature off or on changes what an InlayHint request
// returns, so the client has to be asked to refresh the hints it shows, even
// when the individual inlayHints options stay as they were.
func TestRefreshConfiguration_RefreshesInlayHintsWhenTheFeatureToggles(t *testing.T) {
	refreshSupport := protocol.ClientCapabilities{Workspace: &protocol.WorkspaceClientCapabilities{
		Configuration: boolPtr(true),
		InlayHint:     &protocol.InlayHintWorkspaceClientCapabilities{RefreshSupport: boolPtr(true)},
	}}
	featureOff := func(t *testing.T) protocol.LSPAny {
		return mustMarshalLSPAny(t, map[string]any{"features": map[string]any{"inlayHints": false}})
	}
	featureOn := func(t *testing.T) protocol.LSPAny {
		return mustMarshalLSPAny(t, map[string]any{"features": map[string]any{"inlayHints": true}})
	}

	for _, newline := range []string{"\n", "\r\n"} {
		t.Run(fmt.Sprintf("newline %q", newline), func(t *testing.T) {
			srv := newSettingsTestServer()
			_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: refreshSupport})
			require.NoError(t, err)
			client := &configClient{settings: featureOn(t)}
			srv.SetClient(client)

			docURI := uri.File(filepath.Join(t.TempDir(), "main.journal"))
			text := strings.ReplaceAll("2024-01-15 продукты\n    расходы:еда  500 RUB\n    активы:наличные\n", "\n", newline)
			openDocument(t, srv, docURI, text)
			hints := func() []protocol.InlayHint {
				t.Helper()
				result, err := srv.InlayHint(context.Background(), &protocol.InlayHintParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Range:        protocol.Range{End: protocol.Position{Line: 10}},
				})
				require.NoError(t, err)
				return result
			}

			srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
			require.NotEmpty(t, hints())
			assert.Zero(t, client.refreshes.Load(), "the defaults already enable the feature")

			client.settings = featureOff(t)
			srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
			assert.Empty(t, hints())
			assert.Equal(t, int32(1), client.refreshes.Load(), "turning the feature off hides the hints")

			srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
			assert.Equal(t, int32(1), client.refreshes.Load(), "an unchanged feature needs no refresh")

			client.settings = featureOn(t)
			srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
			assert.NotEmpty(t, hints())
			assert.Equal(t, int32(2), client.refreshes.Load(), "turning the feature on shows the hints again")
		})
	}

	t.Run("option changes while the feature is off", func(t *testing.T) {
		srv := newSettingsTestServer()
		_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: refreshSupport})
		require.NoError(t, err)
		client := &configClient{settings: featureOff(t)}
		srv.SetClient(client)

		srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
		assert.Equal(t, int32(1), client.refreshes.Load())

		client.settings = mustMarshalLSPAny(t, map[string]any{
			"features":   map[string]any{"inlayHints": false},
			"inlayHints": map[string]any{"runningBalances": true},
		})
		srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
		assert.True(t, srv.getSettings().InlayHints.RunningBalances)
		assert.Equal(t, int32(1), client.refreshes.Load(), "no hints are shown, so none change")
	})

	t.Run("client without refresh support", func(t *testing.T) {
		srv := newSettingsTestServer()
		capabilities := refreshSupport
		capabilities.Workspace = &protocol.WorkspaceClientCapabilities{Configuration: boolPtr(true)}
		_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: capabilities})
		require.NoError(t, err)
		client := &configClient{settings: featureOff(t)}
		srv.SetClient(client)

		srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())
		assert.False(t, srv.getSettings().Features.InlayHints)
		assert.Zero(t, client.refreshes.Load())
	})
}

// heldConfigClient answers workspace/configuration only once release is closed.
type heldConfigClient struct {
	configClient
	release chan struct{}
}

func (c *heldConfigClient) Configuration(ctx context.Context, params *protocol.ConfigurationParams) ([]protocol.LSPAny, error) {
	<-c.release
	return c.configClient.Configuration(ctx, params)
}

// The hints of the first buffer are asked for before the configuration arrives.
// Answered with the defaults they would leave out the running balances the
// configuration turns on, and Neovim keeps showing those stale hints on the
// visible lines even after a refresh, so the request waits for the settings.
func TestInlayHint_WaitsForTheInitialConfiguration(t *testing.T) {
	srv := newSettingsTestServer()
	_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: protocol.ClientCapabilities{
		Workspace: &protocol.WorkspaceClientCapabilities{Configuration: boolPtr(true)},
	}})
	require.NoError(t, err)
	client := &heldConfigClient{
		configClient: configClient{settings: mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"runningBalances": true}})},
		release:      make(chan struct{}),
	}
	srv.SetClient(client)
	require.NoError(t, srv.Initialized(context.Background(), &protocol.InitializedParams{}))

	docURI := uri.URI("file:///test.journal")
	srv.StoreDocument(docURI, "2024-01-15 Покупка\n    expenses:еда  $50\n    assets:cash\n")
	answered := make(chan []protocol.InlayHint)
	go func() {
		hints, err := srv.InlayHint(context.Background(), &protocol.InlayHintParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Range:        protocol.Range{End: protocol.Position{Line: 10}},
		})
		assert.NoError(t, err)
		answered <- hints
	}()

	select {
	case <-answered:
		t.Fatal("inlay hints were answered before the configuration arrived")
	case <-time.After(50 * time.Millisecond):
	}
	close(client.release)

	var labels []protocol.InlayHintLabel
	for _, hint := range <-answered {
		labels = append(labels, hint.Label)
	}
	assert.Contains(t, labels, protocol.String("balance: 50 $"))
}

// gatedRefreshClient answers workspace/configuration with fixed settings, or
// with configErr, and holds workspace/inlayHint/refresh until release is closed.
type gatedRefreshClient struct {
	protocol.UnimplementedClient
	settings  []protocol.LSPAny
	configErr error
	refreshed chan struct{}
	release   chan struct{}
}

func (c *gatedRefreshClient) Configuration(context.Context, *protocol.ConfigurationParams) ([]protocol.LSPAny, error) {
	return c.settings, c.configErr
}

func (c *gatedRefreshClient) InlayHintRefresh(context.Context) error {
	close(c.refreshed)
	<-c.release
	return nil
}

// A client may ask for the hints again before it answers the refresh, so the
// requests waiting for the initial configuration are released as soon as the
// settings are applied, whatever happens to the refresh.
func TestInitialized_ConfigurationReadyBeforeInlayHintRefreshIsAnswered(t *testing.T) {
	enabled := mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"runningBalances": true}})
	cases := []struct {
		name          string
		configuration bool
		settings      []protocol.LSPAny
		configErr     error
		refresh       bool
	}{
		{name: "refresh held", configuration: true, settings: []protocol.LSPAny{enabled}, refresh: true},
		{name: "unchanged hint settings", configuration: true, settings: []protocol.LSPAny{mustMarshalLSPAny(t, map[string]any{})}},
		{name: "configuration error", configuration: true, configErr: errors.New("configuration unavailable")},
		{name: "empty configuration", configuration: true},
		{name: "no configuration support"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newSettingsTestServer()
			_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: protocol.ClientCapabilities{
				Workspace: &protocol.WorkspaceClientCapabilities{
					Configuration: boolPtr(tc.configuration),
					InlayHint:     &protocol.InlayHintWorkspaceClientCapabilities{RefreshSupport: boolPtr(true)},
				},
			}})
			require.NoError(t, err)
			client := &gatedRefreshClient{
				settings: tc.settings, configErr: tc.configErr,
				refreshed: make(chan struct{}), release: make(chan struct{}),
			}
			defer close(client.release)
			srv.SetClient(client)
			docURI := uri.URI("file:///ready.journal")
			srv.StoreDocument(docURI, "2024-01-15 Покупка\n    expenses:еда  $50\n    assets:cash\n")
			require.NoError(t, srv.Initialized(context.Background(), &protocol.InitializedParams{}))

			srv.settingsMu.RLock()
			ready := srv.configReady
			srv.settingsMu.RUnlock()
			switch {
			case !tc.configuration:
				assert.Nil(t, ready, "nothing is fetched, so nothing is waited for")
			case tc.refresh:
				select {
				case <-client.refreshed:
				case <-time.After(5 * time.Second):
					t.Fatal("the changed hint settings did not ask the client to refresh")
				}
				// The refresh is sent after the settings are applied, so they
				// must already be ready while the client holds its reply.
				select {
				case <-ready:
				default:
					t.Fatal("hint requests still wait for the configuration while the refresh is unanswered")
				}
			default:
				select {
				case <-ready:
				case <-time.After(5 * time.Second):
					t.Fatal("the finished configuration fetch did not release waiting requests")
				}
			}

			hints, err := srv.InlayHint(context.Background(), &protocol.InlayHintParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Range:        protocol.Range{End: protocol.Position{Line: 10}},
			})
			require.NoError(t, err)
			var labels []protocol.InlayHintLabel
			for _, hint := range hints {
				labels = append(labels, hint.Label)
			}
			if tc.refresh {
				assert.Contains(t, labels, protocol.String("balance: 50 $"))
			} else {
				assert.NotContains(t, labels, protocol.String("balance: 50 $"))
			}
		})
	}
}

// heldConfigCall is one workspace/configuration request the test answers.
type heldConfigCall struct {
	reply chan heldConfigReply
}

type heldConfigReply struct {
	settings []protocol.LSPAny
	err      error
}

// orderedConfigClient hands every workspace/configuration request to the test,
// which answers them in any order, and reports every
// workspace/inlayHint/refresh.
type orderedConfigClient struct {
	protocol.UnimplementedClient
	calls     chan heldConfigCall
	refreshes chan struct{}
}

func newOrderedConfigClient() *orderedConfigClient {
	return &orderedConfigClient{calls: make(chan heldConfigCall), refreshes: make(chan struct{}, 16)}
}

func (c *orderedConfigClient) Configuration(ctx context.Context, _ *protocol.ConfigurationParams) ([]protocol.LSPAny, error) {
	call := heldConfigCall{reply: make(chan heldConfigReply, 1)}
	select {
	case c.calls <- call:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case reply := <-call.reply:
		return reply.settings, reply.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *orderedConfigClient) InlayHintRefresh(context.Context) error {
	c.refreshes <- struct{}{}
	return nil
}

func (c *orderedConfigClient) nextCall(t *testing.T) heldConfigCall {
	t.Helper()
	select {
	case call := <-c.calls:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not ask for the configuration")
		return heldConfigCall{}
	}
}

func (c *orderedConfigClient) nextRefresh(t *testing.T) {
	t.Helper()
	select {
	case <-c.refreshes:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not ask the client to refresh its inlay hints")
	}
}

func newConfigurationTestServer(t *testing.T) (*Server, *orderedConfigClient, uri.URI) {
	t.Helper()
	srv := newSettingsTestServer()
	_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: protocol.ClientCapabilities{
		Workspace: &protocol.WorkspaceClientCapabilities{
			Configuration: boolPtr(true),
			InlayHint:     &protocol.InlayHintWorkspaceClientCapabilities{RefreshSupport: boolPtr(true)},
		},
	}})
	require.NoError(t, err)
	client := newOrderedConfigClient()
	srv.SetClient(client)
	docURI := uri.URI("file:///order.journal")
	srv.StoreDocument(docURI, "2024-01-15 Покупка\n    expenses:еда  $50\n    assets:cash\n")
	return srv, client, docURI
}

func inlayHintLabels(t *testing.T, srv *Server, docURI uri.URI) []protocol.InlayHintLabel {
	t.Helper()
	hints, err := srv.InlayHint(context.Background(), &protocol.InlayHintParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		Range:        protocol.Range{End: protocol.Position{Line: 10}},
	})
	require.NoError(t, err)
	labels := make([]protocol.InlayHintLabel, 0, len(hints))
	for _, hint := range hints {
		labels = append(labels, hint.Label)
	}
	return labels
}

// The reply to the fetch made after initialized can reach the server after the
// reply to a fetch made for a later didChangeConfiguration. It then describes
// settings the user has since changed and must not replace the newer ones.
func TestInitialized_StaleConfigurationReplyKeepsTheNewerSettings(t *testing.T) {
	older := mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"inferredAmounts": true, "runningBalances": true}})
	newer := mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"inferredAmounts": false, "runningBalances": false}})
	srv, client, docURI := newConfigurationTestServer(t)

	require.NoError(t, srv.Initialized(context.Background(), &protocol.InitializedParams{}))
	startup := client.nextCall(t)
	srv.settingsMu.RLock()
	ready := srv.configReady
	srv.settingsMu.RUnlock()
	require.NoError(t, srv.DidChangeConfiguration(context.Background(), &protocol.DidChangeConfigurationParams{}))
	changed := client.nextCall(t)

	changed.reply <- heldConfigReply{settings: []protocol.LSPAny{newer}}
	client.nextRefresh(t)
	// The newer reply turns every hint off, and a setting it leaves out takes its default.
	newerSettings := inlayHintSettings{InferredAmountAlignment: inferredAlignTransaction}
	assert.Equal(t, newerSettings, srv.getSettings().InlayHints)

	startup.reply <- heldConfigReply{settings: []protocol.LSPAny{older}}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("the startup fetch did not finish")
	}
	assert.Equal(t, newerSettings, srv.getSettings().InlayHints, "the startup reply restored older settings")
	assert.Empty(t, inlayHintLabels(t, srv, docURI))
}

// Each fetch is numbered when its notification is handled and its reply is
// held until the test answers it, so the replies can be delivered in any order.
// Whatever the order, a reply to an older fetch never replaces settings a newer
// reply has applied, and a failed reply changes nothing.
func TestRefreshConfiguration_RepliesInAnyOrderKeepTheNewestSettings(t *testing.T) {
	older := mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"inferredAmounts": true, "runningBalances": true}})
	newer := mustMarshalLSPAny(t, map[string]any{"inlayHints": map[string]any{"inferredAmounts": false, "runningBalances": false}})
	olderSettings := inlayHintSettings{InferredAmounts: true, RunningBalances: true, InferredAmountAlignment: inferredAlignTransaction}
	newerSettings := inlayHintSettings{InferredAmountAlignment: inferredAlignTransaction}
	defaults := defaultServerSettings().InlayHints
	type answer struct {
		fetch int
		reply heldConfigReply
	}
	cases := []struct {
		name          string
		fetches       int
		answers       []answer
		want          inlayHintSettings
		wantRefreshes int
	}{
		{
			name:    "newer answered first",
			fetches: 2,
			answers: []answer{
				{fetch: 1, reply: heldConfigReply{settings: []protocol.LSPAny{newer}}},
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
			},
			wantRefreshes: 1,
		},
		{
			name:    "answered in order",
			fetches: 2,
			answers: []answer{
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
				{fetch: 1, reply: heldConfigReply{settings: []protocol.LSPAny{newer}}},
			},
			wantRefreshes: 2,
		},
		{
			name:    "newest of three answered first",
			fetches: 3,
			answers: []answer{
				{fetch: 2, reply: heldConfigReply{settings: []protocol.LSPAny{newer}}},
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
				{fetch: 1, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
			},
			wantRefreshes: 1,
		},
		{
			name:    "newer reply without an hledger section",
			fetches: 2,
			answers: []answer{
				{fetch: 1, reply: heldConfigReply{settings: []protocol.LSPAny{protocol.LSPAny("null")}}},
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
			},
			want: defaults,
		},
		{
			name:    "older fetch fails after the newer is applied",
			fetches: 2,
			answers: []answer{
				{fetch: 1, reply: heldConfigReply{settings: []protocol.LSPAny{newer}}},
				{fetch: 0, reply: heldConfigReply{err: errors.New("request cancelled")}},
			},
			wantRefreshes: 1,
		},
		{
			name:    "newer fetch fails after the older is applied",
			fetches: 2,
			answers: []answer{
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
				{fetch: 1, reply: heldConfigReply{err: errors.New("connection closed")}},
			},
			want:          olderSettings,
			wantRefreshes: 1,
		},
		{
			name:    "newer fetch fails before the older is answered",
			fetches: 2,
			answers: []answer{
				{fetch: 1, reply: heldConfigReply{err: errors.New("request cancelled")}},
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
			},
			want:          olderSettings,
			wantRefreshes: 1,
		},
		{
			name:    "newer reply empty",
			fetches: 2,
			answers: []answer{
				{fetch: 1, reply: heldConfigReply{settings: []protocol.LSPAny{}}},
				{fetch: 0, reply: heldConfigReply{settings: []protocol.LSPAny{older}}},
			},
			want:          olderSettings,
			wantRefreshes: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, client, docURI := newConfigurationTestServer(t)
			calls := make([]heldConfigCall, tc.fetches)
			done := make([]chan struct{}, tc.fetches)
			for i := range tc.fetches {
				// What DidChangeConfiguration does, with a signal once the
				// reply has been dealt with, so a dropped reply can be waited for.
				request := srv.nextConfigurationRequest()
				done[i] = make(chan struct{})
				go func() {
					defer close(done[i])
					srv.refreshConfiguration(context.Background(), request)
				}()
				calls[i] = client.nextCall(t)
			}
			for _, a := range tc.answers {
				calls[a.fetch].reply <- a.reply
				select {
				case <-done[a.fetch]:
				case <-time.After(5 * time.Second):
					t.Fatalf("fetch %d did not finish", a.fetch)
				}
			}

			want := tc.want
			if want == (inlayHintSettings{}) {
				// No want is the newer reply, which turns every hint off.
				want = newerSettings
			}
			assert.Equal(t, want, srv.getSettings().InlayHints)
			assert.Len(t, client.refreshes, tc.wantRefreshes)
			labels := inlayHintLabels(t, srv, docURI)
			if tc.want.RunningBalances {
				assert.Contains(t, labels, protocol.String("balance: 50 $"))
			} else {
				assert.NotContains(t, labels, protocol.String("balance: 50 $"))
			}
			if tc.want == (inlayHintSettings{}) {
				assert.Empty(t, labels)
			}
		})
	}
}

func TestRefreshConfiguration_AsksForHintsWhenTheTargetChanges(t *testing.T) {
	srv := newSettingsTestServer()
	_, err := srv.Initialize(context.Background(), &protocol.InitializeParams{Capabilities: protocol.ClientCapabilities{
		Workspace: &protocol.WorkspaceClientCapabilities{
			Configuration: boolPtr(true),
			InlayHint:     &protocol.InlayHintWorkspaceClientCapabilities{RefreshSupport: boolPtr(true)},
		},
	}})
	require.NoError(t, err)
	client := &configClient{settings: mustMarshalLSPAny(t, map[string]any{})}
	srv.SetClient(client)
	srv.probeTargetVersion = func(cliSettings) string { return "2.0" }

	srv.refreshConfiguration(context.Background(), srv.nextConfigurationRequest())

	assert.Equal(t, target.V2, srv.getSettings().Target)
	assert.Equal(t, int32(1), client.refreshes.Load())
}

func TestResolveTargetFromBinary(t *testing.T) {
	tests := []struct {
		name      string
		version   string
		available bool
		enabled   bool
		want      target.Target
	}{
		{name: "hledger 1", version: "1.52.4", available: true, enabled: true, want: target.V1},
		{name: "hledger 2", version: "2.0", available: true, enabled: true, want: target.V2},
		{name: "hledger 2.0.1", version: "2.0.1", available: true, enabled: true, want: target.V201},
		{name: "future release", version: "3.1", available: true, enabled: true, want: target.V201},
		{name: "preview stays 1", version: "1.99.5", available: true, enabled: true, want: target.V1},
		{name: "unrecognised banner", version: "", available: true, enabled: true, want: target.V1},
		{name: "missing binary", available: false, enabled: true, want: target.V1},
		{name: "disabled CLI", version: "2.0", available: true, enabled: false, want: target.V1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := newTestServer()
			ts.probeTargetVersion = func(cliSettings) string {
				if !tt.available {
					return ""
				}
				return tt.version
			}
			settings := ts.getSettings()
			settings.CLI.Enabled = tt.enabled
			ts.setInitialSettings(settings)
			ts.resolveCurrentTarget()

			assert.Equal(t, tt.want, ts.getSettings().Target)
			assert.Equal(t, tt.want, ts.loader.Target())
			assert.Equal(t, tt.want, ts.analyzer.Target)
		})
	}
}

func TestResolveTargetKeepsAResolvedTargetWhenTheBackendDisappears(t *testing.T) {
	ts := newTestServer()
	ts.probeTargetVersion = func(cliSettings) string { return "2.0" }
	ts.resolveCurrentTarget()
	require.Equal(t, target.V2, ts.getSettings().Target)

	for _, unavailable := range []struct {
		name   string
		mutate func(*serverSettings)
		probe  func(cliSettings) string
	}{
		{
			name:   "CLI disabled",
			mutate: func(settings *serverSettings) { settings.CLI.Enabled = false },
			probe:  func(cliSettings) string { return "2.0" },
		},
		{
			name:   "binary missing",
			mutate: func(settings *serverSettings) { settings.CLI.Path = "/missing/hledger" },
			probe:  func(cliSettings) string { return "" },
		},
	} {
		t.Run(unavailable.name, func(t *testing.T) {
			settings := ts.getSettings()
			unavailable.mutate(&settings)
			ts.setInitialSettings(settings)
			ts.probeTargetVersion = unavailable.probe
			ts.resolveCurrentTarget()

			assert.Equal(t, target.V2, ts.getSettings().Target)
			assert.Equal(t, target.V2, ts.loader.Target())
		})
	}
}

func TestResolveTargetReprobesTheSamePath(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "hledger")
	writeVersion := func(version string) {
		script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'hledger " + version + ", linux-x86_64'; exit 0; fi\nexit 1\n"
		require.NoError(t, os.WriteFile(binary, []byte(script), 0o700))
	}
	writeVersion("1.52.4")

	ts := newTestServer()
	ts.probeTargetVersion = probeTargetVersion
	settings := ts.getSettings()
	settings.CLI.Path = binary
	ts.setInitialSettings(settings)
	ts.resolveCurrentTarget()
	require.Equal(t, target.V1, ts.getSettings().Target)

	writeVersion("2.0")
	ts.resolveCurrentTarget()
	assert.Equal(t, target.V2, ts.getSettings().Target)
}

func TestResolveTargetIgnoresAStaleProbe(t *testing.T) {
	ts := newTestServer()
	ts.setInitialSettings(defaultServerSettings())
	staleGeneration := ts.settingsGeneration

	settings := ts.getSettings()
	settings.CLI.Path = "/new/hledger"
	ts.setInitialSettings(settings)

	ts.applyResolvedTarget(staleGeneration, target.V2)

	assert.Equal(t, target.V1, ts.getSettings().Target, "a probe for older settings must not win")
	assert.Equal(t, target.V1, ts.loader.Target())
}

func TestParseSettingsFromRaw_InferredAmountAlignment(t *testing.T) {
	base := defaultServerSettings()

	nested := parseSettingsFromRaw(base, map[string]interface{}{
		"inlayHints": map[string]interface{}{"inferredAmountAlignment": "formatter"},
	})
	if nested.InlayHints.InferredAmountAlignment != inferredAlignFormatter {
		t.Fatalf("nested = %q", nested.InlayHints.InferredAmountAlignment)
	}

	flat := parseSettingsFromRaw(base, map[string]interface{}{"inlayHints.inferredAmountAlignment": "formatter"})
	if flat.InlayHints.InferredAmountAlignment != inferredAlignFormatter {
		t.Fatalf("flat = %q", flat.InlayHints.InferredAmountAlignment)
	}

	invalid, issues := parseSettingsFromRawWithIssues(base, map[string]interface{}{"inlayHints.inferredAmountAlignment": "sideways"})
	if invalid.InlayHints.InferredAmountAlignment != inferredAlignTransaction {
		t.Fatalf("invalid value kept: %q", invalid.InlayHints.InferredAmountAlignment)
	}
	if len(issues) != 1 {
		t.Fatalf("issues = %v", issues)
	}
}
