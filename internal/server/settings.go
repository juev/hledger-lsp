package server

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"go.lsp.dev/protocol"

	"github.com/juev/hledger-lsp/internal/analyzer"
	"github.com/juev/hledger-lsp/internal/cli"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/target"
)

type featureSettings struct {
	Hover            bool
	Completion       bool
	Formatting       bool
	Diagnostics      bool
	SemanticTokens   bool
	CodeActions      bool
	FoldingRanges    bool
	DocumentLinks    bool
	WorkspaceSymbol  bool
	InlineCompletion bool
	CodeLens         bool
	InlayHints       bool
}

type inlayHintSettings struct {
	InferredAmounts bool
	// InferredAmountAlignment selects the column of an inferred amount hint; see
	// inferredAlignTransaction and inferredAlignFormatter.
	InferredAmountAlignment string
	RunningBalances         bool
	CostExpansion           bool
}

// Alignment values for inlayHints.inferredAmountAlignment.
const (
	// inferredAlignTransaction lines a hint's decimal point up with the amounts
	// written in its own transaction, whichever tool formatted them.
	inferredAlignTransaction = "transaction"
	// inferredAlignFormatter puts a hint where this server's formatter would put
	// the amount, which only matches the text once the file has been formatted.
	inferredAlignFormatter = "formatter"
)

// Account scope values for completion.accountScope.
const (
	accountScopeNonzero = "nonzero"
	accountScopeAll     = "all"
)

type completionSettings struct {
	MaxResults    int
	FuzzyMatching bool
	ShowCounts    bool
	IncludeNotes  bool
	// AccountScope selects whether account completion hides accounts whose
	// balance is zero in every commodity. hledger users often keep closed
	// accounts around, so "all" is available without the experimental
	// request-local scope.
	AccountScope string
}

// Account declaration check modes. hledger only requires every account to be
// declared under --strict, so the default is off; "lint" keeps the historical
// soft check, "strict" mirrors --strict.
const (
	accountCheckOff    = "off"
	accountCheckLint   = "lint"
	accountCheckStrict = "strict"
)

type diagnosticsSettings struct {
	AccountCheck           string
	UndeclaredCommodities  bool
	UnbalancedTransactions bool
	BalanceAssertions      bool
	BalanceTolerance       float64
	DebounceMs             int
}

type formattingSettings struct {
	IndentSize             int
	AlignAmounts           bool
	AlignBalanceAssertions bool
	AlignCostPostings      bool
	MinAlignmentColumn     int
	AmountAlignmentColumn  int
	AmountAlignmentMode    string
	AmountAlignmentTarget  string
}

type cliSettings struct {
	Enabled bool
	Path    string
	Timeout time.Duration
}

type serverSettings struct {
	// Target is the release line resolved from the configured hledger binary.
	// It is explicit state, not a user setting: every parse-affecting cache and
	// component follows the same value.
	Target      target.Target
	Features    featureSettings
	Completion  completionSettings
	Diagnostics diagnosticsSettings
	Formatting  formattingSettings
	InlayHints  inlayHintSettings
	CLI         cliSettings
	Limits      include.Limits
}

func defaultServerSettings() serverSettings {
	return serverSettings{
		Target: target.V1,
		Features: featureSettings{
			Hover:            true,
			Completion:       true,
			Formatting:       true,
			Diagnostics:      true,
			SemanticTokens:   true,
			CodeActions:      true,
			FoldingRanges:    true,
			DocumentLinks:    true,
			WorkspaceSymbol:  true,
			InlineCompletion: true,
			CodeLens:         false,
			InlayHints:       true,
		},
		InlayHints: inlayHintSettings{InferredAmounts: true, InferredAmountAlignment: inferredAlignTransaction},
		Completion: completionSettings{
			MaxResults:    50,
			FuzzyMatching: true,
			ShowCounts:    true,
			IncludeNotes:  true,
			AccountScope:  accountScopeNonzero,
		},
		Diagnostics: diagnosticsSettings{
			AccountCheck:           accountCheckOff,
			UndeclaredCommodities:  false,
			UnbalancedTransactions: true,
			BalanceAssertions:      true,
			DebounceMs:             100,
		},
		Formatting: formattingSettings{
			IndentSize:             4,
			AlignAmounts:           true,
			AlignBalanceAssertions: true,
			AlignCostPostings:      true,
			MinAlignmentColumn:     0,
			AmountAlignmentMode:    "right",
		},
		CLI: cliSettings{
			Enabled: true,
			Path:    "hledger",
			Timeout: 30 * time.Second,
		},
		Limits: include.DefaultLimits(),
	}
}

func normalizeServerSettings(settings serverSettings) serverSettings {
	normalized, _ := normalizeServerSettingsWithIssues(settings)
	return normalized
}

// normalizeServerSettingsWithIssues validates settings and reports every value it
// had to replace. The user must learn about a typo instead of silently getting
// defaults, which is what the server did before.
func normalizeServerSettingsWithIssues(settings serverSettings) (serverSettings, []string) {
	defaults := defaultServerSettings()
	var issues []string

	if settings.Completion.MaxResults <= 0 {
		issues = append(issues, fmt.Sprintf("hledger.completion.maxResults=%d is not positive; using %d", settings.Completion.MaxResults, defaults.Completion.MaxResults))
		settings.Completion.MaxResults = defaults.Completion.MaxResults
	}
	switch settings.Completion.AccountScope {
	case accountScopeNonzero, accountScopeAll:
		// valid
	default:
		issues = append(issues, fmt.Sprintf("hledger.completion.accountScope=%q is not one of %q, %q; using %q",
			settings.Completion.AccountScope, accountScopeNonzero, accountScopeAll, defaults.Completion.AccountScope))
		settings.Completion.AccountScope = defaults.Completion.AccountScope
	}
	switch settings.InlayHints.InferredAmountAlignment {
	case inferredAlignTransaction, inferredAlignFormatter:
		// valid
	default:
		issues = append(issues, fmt.Sprintf("hledger.inlayHints.inferredAmountAlignment=%q is not one of %q, %q; using %q",
			settings.InlayHints.InferredAmountAlignment, inferredAlignTransaction, inferredAlignFormatter, defaults.InlayHints.InferredAmountAlignment))
		settings.InlayHints.InferredAmountAlignment = defaults.InlayHints.InferredAmountAlignment
	}
	if settings.Formatting.IndentSize <= 0 {
		issues = append(issues, fmt.Sprintf("hledger.formatting.indentSize=%d is not positive; using %d", settings.Formatting.IndentSize, defaults.Formatting.IndentSize))
		settings.Formatting.IndentSize = defaults.Formatting.IndentSize
	}
	switch settings.Formatting.AmountAlignmentMode {
	case "right", "decimal", "left":
		// valid
	default:
		issues = append(issues, fmt.Sprintf("hledger.formatting.amountAlignmentMode=%q is not one of \"left\", \"right\", \"decimal\"; using %q",
			settings.Formatting.AmountAlignmentMode, defaults.Formatting.AmountAlignmentMode))
		settings.Formatting.AmountAlignmentMode = defaults.Formatting.AmountAlignmentMode
	}
	switch settings.Formatting.AmountAlignmentTarget {
	case "", "cost", "posting":
		// valid
	default:
		issues = append(issues, fmt.Sprintf("hledger.formatting.amountAlignmentTarget=%q is not one of \"cost\", \"posting\"; using the default",
			settings.Formatting.AmountAlignmentTarget))
		settings.Formatting.AmountAlignmentTarget = ""
	}
	if settings.CLI.Path == "" {
		settings.CLI.Path = defaults.CLI.Path
	}
	if settings.CLI.Timeout <= 0 {
		settings.CLI.Timeout = defaults.CLI.Timeout
	}
	if settings.Limits.MaxFileSizeBytes <= 0 {
		settings.Limits.MaxFileSizeBytes = defaults.Limits.MaxFileSizeBytes
	}
	if settings.Limits.MaxIncludeDepth <= 0 {
		settings.Limits.MaxIncludeDepth = defaults.Limits.MaxIncludeDepth
	}
	switch settings.Diagnostics.AccountCheck {
	case accountCheckOff, accountCheckLint, accountCheckStrict:
		// valid
	default:
		issues = append(issues, fmt.Sprintf("hledger.diagnostics.accountCheck=%q is not one of \"off\", \"lint\", \"strict\"; using %q",
			settings.Diagnostics.AccountCheck, defaults.Diagnostics.AccountCheck))
		settings.Diagnostics.AccountCheck = defaults.Diagnostics.AccountCheck
	}
	if settings.Diagnostics.DebounceMs <= 0 {
		issues = append(issues, fmt.Sprintf("hledger.diagnostics.debounceMs=%d is not positive; using %d", settings.Diagnostics.DebounceMs, defaults.Diagnostics.DebounceMs))
		settings.Diagnostics.DebounceMs = defaults.Diagnostics.DebounceMs
	}

	return settings, issues
}

func (s *Server) setSettings(settings serverSettings) {
	s.settingsMu.Lock()
	previous := s.settings
	// The target comes from the binary, never from a settings snapshot. A
	// caller holding settings from before a probe must not undo its result.
	settings.Target = previous.Target
	s.setSettingsLocked(settings)
	generation := s.settingsGeneration
	current := s.settings
	s.settingsMu.Unlock()

	if previous.CLI != current.CLI {
		_ = s.resolveTarget(generation, current.CLI)
	}
}

// setInitialSettings applies settings during construction or the LSP
// handshake. Probing hledger there would delay the handshake; the resolved
// target follows from Initialized instead.
func (s *Server) setInitialSettings(settings serverSettings) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.setSettingsLocked(settings)
}

// resolveTarget probes the configured binary and applies its release line.
// generation guards against a slow probe overwriting settings that changed
// while it ran.
func (s *Server) resolveTarget(generation uint64, cfg cliSettings) bool {
	s.settingsMu.RLock()
	resolved := s.settings.Target
	s.settingsMu.RUnlock()

	if cfg.Enabled {
		probe := s.probeTargetVersion
		if probe == nil {
			probe = probeTargetVersion
		}
		// An unavailable binary reports no version. Keep the last resolved
		// target then: disabling the CLI or removing the executable must not
		// change journal semantics, and a CSV include still reports that no
		// backend is available.
		if version := probe(cfg); version != "" {
			resolved = target.FromVersion(version)
		}
	}
	return s.applyResolvedTarget(generation, resolved)
}

// probeTargetVersion starts a fresh client so replacing the executable at the
// same path is noticed on the next settings reload, not only a path change.
func probeTargetVersion(cfg cliSettings) string {
	return cli.NewClient(cfg.Path, cfg.Timeout).Version()
}

func (s *Server) resolveCurrentTarget() bool {
	s.settingsMu.RLock()
	generation := s.settingsGeneration
	cfg := s.settings.CLI
	s.settingsMu.RUnlock()
	return s.resolveTarget(generation, cfg)
}

func (s *Server) applyResolvedTarget(generation uint64, resolved target.Target) bool {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if generation != s.settingsGeneration || s.settings.Target == resolved {
		return false
	}
	settings := s.settings
	settings.Target = resolved
	s.setSettingsLocked(settings)
	s.payeeTemplatesCache.Clear()
	s.clearAlignmentCache()
	s.tokenCache.clear()
	return true
}

// setSettingsLocked replaces the settings and the state derived from them. The
// caller holds settingsMu, so two replacements cannot interleave and leave, say,
// the analyzer with the tolerance of the one that lost.
func (s *Server) setSettingsLocked(settings serverSettings) {
	settings = normalizeServerSettings(settings)
	oldSettings := s.settings
	s.settings = settings
	s.settingsGeneration++
	if s.loader != nil {
		s.loader.SetLimits(settings.Limits)
	}
	if oldSettings.CLI.Path != settings.CLI.Path || oldSettings.CLI.Timeout != settings.CLI.Timeout {
		s.reinitCLI(settings.CLI)
	}
	if s.loader != nil {
		s.loader.SetTarget(settings.Target)
	}
	if s.analyzer != nil {
		s.analyzer.SetTarget(settings.Target)
	}
	if s.rulesLoader != nil {
		s.rulesLoader.SetTarget(settings.Target)
	}
	if importSettingsChanged(oldSettings, settings) {
		s.reloadForImportSettings(settings)
	}
	if s.analyzer != nil {
		s.analyzer.SetBalanceTolerance(decimal.NewFromFloat(settings.Diagnostics.BalanceTolerance))
		s.analyzer.SetAccountCheckMode(accountCheckMode(settings.Diagnostics.AccountCheck))
		// The analyzer reads those two from its own settings, so any analysis
		// cached against the old ones is now wrong. The cache is keyed by
		// document content, which a settings change does not touch, so drop it
		// wholesale rather than trying to express the settings in the key.
		s.clearParseCache()
	}
	// Only a real settings change updates the debounce, so tests (and callers)
	// that set the debounce directly keep their value.
	if oldSettings.Diagnostics.DebounceMs != settings.Diagnostics.DebounceMs {
		s.diagMu.Lock()
		s.diagDebounce = time.Duration(settings.Diagnostics.DebounceMs) * time.Millisecond
		s.diagMu.Unlock()
	}
	if oldSettings.Diagnostics.BalanceTolerance != settings.Diagnostics.BalanceTolerance ||
		oldSettings.Diagnostics.AccountCheck != settings.Diagnostics.AccountCheck {
		s.invalidateJournalDiagnostics()
	}
	if diagnosticsSettingsChanged(oldSettings.Diagnostics, settings.Diagnostics) {
		s.republishDiagnostics()
	}
	if oldSettings.Formatting.IndentSize != settings.Formatting.IndentSize ||
		oldSettings.Formatting.AlignBalanceAssertions != settings.Formatting.AlignBalanceAssertions ||
		oldSettings.Formatting.AlignCostPostings != settings.Formatting.AlignCostPostings ||
		oldSettings.Formatting.MinAlignmentColumn != settings.Formatting.MinAlignmentColumn ||
		oldSettings.Formatting.AmountAlignmentColumn != settings.Formatting.AmountAlignmentColumn ||
		oldSettings.Formatting.AmountAlignmentMode != settings.Formatting.AmountAlignmentMode {
		s.clearAlignmentCache()
	}
}

func (s *Server) getSettings() serverSettings {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.settings
}

// nextConfigurationRequest numbers a configuration fetch. The notification
// handlers call it themselves, and the connection runs them in the order the
// notifications arrive, so the numbers follow the order of the client's changes
// rather than the order in which the fetching goroutines get to run.
func (s *Server) nextConfigurationRequest() uint64 {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.configRequested++
	return s.configRequested
}

func (s *Server) refreshConfiguration(ctx context.Context, request uint64) {
	refreshHints := s.applyConfiguration(ctx, request)
	// Settings can arrive without a usable configuration reply, but the binary
	// may still have changed. Resolve the target on every configuration pass.
	targetChanged := s.resolveCurrentTarget()
	if s.client != nil && (refreshHints || targetChanged) {
		_ = s.client.InlayHintRefresh(ctx)
	}
}

// applyConfiguration fetches and applies the client's settings for the given
// fetch and reports whether the client should be asked to refresh its inlay
// hints.
func (s *Server) applyConfiguration(ctx context.Context, request uint64) bool {
	if s.client == nil || !s.supportsConfiguration {
		return false
	}
	result, err := s.client.Configuration(ctx, &protocol.ConfigurationParams{
		Items: []protocol.ConfigurationItem{
			{Section: stringPtr("hledger")},
		},
	})
	if err != nil || len(result) == 0 {
		return false
	}

	s.settingsMu.Lock()
	// Replies may arrive in any order. A reply to a fetch older than one already
	// applied describes settings the client has changed since, so it is dropped.
	// A failed newer fetch applies nothing, which leaves an older reply the
	// newest settings known.
	if request <= s.configApplied {
		s.settingsMu.Unlock()
		return false
	}
	s.configApplied = request
	previous := s.settings
	settings, issues := parseSettingsFromLSPAnyWithIssues(previous, result[0])
	s.setSettingsLocked(settings)
	current := s.settings
	s.settingsMu.Unlock()
	s.reportSettingsIssues(issues)

	// The client asks for the hints of the buffers it opened before the
	// configuration arrived, and shows those until it has a reason to ask again.
	return s.clientCapabilities.supportsInlayHintRefresh && effectiveInlayHints(current) != effectiveInlayHints(previous)
}

// effectiveInlayHints is what the settings make an InlayHint request show: no
// hints at all while the feature is off, whatever the individual options say.
func effectiveInlayHints(settings serverSettings) inlayHintSettings {
	if !settings.Features.InlayHints {
		return inlayHintSettings{}
	}
	return settings.InlayHints
}

// initialConfigurationTimeout bounds how long a request waits for the
// configuration fetched after initialized.
const initialConfigurationTimeout = 2 * time.Second

// awaitInitialConfiguration waits until the configuration fetched after
// initialized has been applied, the timeout passes, or ctx is done. A client
// asks for the hints of the buffer it opens first straight away; answered with
// the default settings, they stay on screen even after a refresh, because
// Neovim marks the visible lines drawn again before the refreshed hints arrive.
func (s *Server) awaitInitialConfiguration(ctx context.Context) {
	s.settingsMu.RLock()
	ready := s.configReady
	s.settingsMu.RUnlock()
	if ready == nil {
		return
	}
	timer := time.NewTimer(initialConfigurationTimeout)
	defer timer.Stop()
	select {
	case <-ready:
	case <-timer.C:
	case <-ctx.Done():
	}
}

// reportSettingsIssues tells the user about settings values the server rejected.
func (s *Server) reportSettingsIssues(issues []string) {
	if len(issues) == 0 {
		return
	}
	s.showMessage(protocol.MessageTypeWarning, "hledger-lsp: ignoring invalid settings: "+strings.Join(issues, "; "))
}

// DidChangeConfiguration refreshes cached settings but cannot change
// registered capabilities — feature flag changes require a server restart.
func (s *Server) DidChangeConfiguration(_ context.Context, _ *protocol.DidChangeConfigurationParams) error {
	request := s.nextConfigurationRequest()
	go s.refreshConfiguration(context.Background(), request)
	return nil
}

func parseSettingsFromRaw(base serverSettings, raw interface{}) serverSettings {
	settings, _ := parseSettingsFromRawWithIssues(base, raw)
	return settings
}

// parseSettingsFromRawWithIssues parses client settings and returns the values it
// had to reject, so the caller can tell the user.
func parseSettingsFromRawWithIssues(base serverSettings, raw interface{}) (serverSettings, []string) {
	if raw == nil {
		return normalizeServerSettingsWithIssues(base)
	}

	rawMap, ok := raw.(map[string]interface{})
	if !ok {
		return normalizeServerSettingsWithIssues(base)
	}
	if nested, ok := rawMap["hledger"]; ok {
		return parseSettingsFromRawWithIssues(base, nested)
	}

	var issues []string
	_, nestedTargetVersion := rawMap["hledger.targetVersion"]
	if _, set := rawMap["targetVersion"]; set || nestedTargetVersion {
		issues = append(issues, "hledger.targetVersion is deprecated and ignored; the server reads the release line from hledger.cli.path")
	}
	settings, normalizeIssues := normalizeServerSettingsWithIssues(applySettingsMap(base, rawMap))
	return settings, append(issues, normalizeIssues...)
}

// parseSettingsFromLSPAnyWithIssues decodes client settings and reports the
// values it rejected.
func parseSettingsFromLSPAnyWithIssues(base serverSettings, raw protocol.LSPAny) (serverSettings, []string) {
	if len(raw) == 0 {
		return normalizeServerSettingsWithIssues(base)
	}
	var decoded map[string]interface{}
	if err := protocol.Unmarshal(raw, &decoded); err != nil {
		return normalizeServerSettingsWithIssues(base)
	}
	return parseSettingsFromRawWithIssues(base, decoded)
}

func applySettingsMap(settings serverSettings, raw map[string]interface{}) serverSettings {
	// Features
	if featuresRaw, ok := raw["features"].(map[string]interface{}); ok {
		if value, ok := toBool(featuresRaw["hover"]); ok {
			settings.Features.Hover = value
		}
		if value, ok := toBool(featuresRaw["completion"]); ok {
			settings.Features.Completion = value
		}
		if value, ok := toBool(featuresRaw["formatting"]); ok {
			settings.Features.Formatting = value
		}
		if value, ok := toBool(featuresRaw["diagnostics"]); ok {
			settings.Features.Diagnostics = value
		}
		if value, ok := toBool(featuresRaw["semanticTokens"]); ok {
			settings.Features.SemanticTokens = value
		}
		if value, ok := toBool(featuresRaw["codeActions"]); ok {
			settings.Features.CodeActions = value
		}
		if value, ok := toBool(featuresRaw["foldingRanges"]); ok {
			settings.Features.FoldingRanges = value
		}
		if value, ok := toBool(featuresRaw["documentLinks"]); ok {
			settings.Features.DocumentLinks = value
		}
		if value, ok := toBool(featuresRaw["workspaceSymbol"]); ok {
			settings.Features.WorkspaceSymbol = value
		}
		if value, ok := toBool(featuresRaw["inlineCompletion"]); ok {
			settings.Features.InlineCompletion = value
		}
		if value, ok := toBool(featuresRaw["codeLens"]); ok {
			settings.Features.CodeLens = value
		}
		if value, ok := toBool(featuresRaw["inlayHints"]); ok {
			settings.Features.InlayHints = value
		}
	}
	if value, ok := toBool(raw["features.hover"]); ok {
		settings.Features.Hover = value
	}
	if value, ok := toBool(raw["features.completion"]); ok {
		settings.Features.Completion = value
	}
	if value, ok := toBool(raw["features.formatting"]); ok {
		settings.Features.Formatting = value
	}
	if value, ok := toBool(raw["features.diagnostics"]); ok {
		settings.Features.Diagnostics = value
	}
	if value, ok := toBool(raw["features.semanticTokens"]); ok {
		settings.Features.SemanticTokens = value
	}
	if value, ok := toBool(raw["features.codeActions"]); ok {
		settings.Features.CodeActions = value
	}
	if value, ok := toBool(raw["features.foldingRanges"]); ok {
		settings.Features.FoldingRanges = value
	}
	if value, ok := toBool(raw["features.documentLinks"]); ok {
		settings.Features.DocumentLinks = value
	}
	if value, ok := toBool(raw["features.workspaceSymbol"]); ok {
		settings.Features.WorkspaceSymbol = value
	}
	if value, ok := toBool(raw["features.inlineCompletion"]); ok {
		settings.Features.InlineCompletion = value
	}
	if value, ok := toBool(raw["features.codeLens"]); ok {
		settings.Features.CodeLens = value
	}
	if value, ok := toBool(raw["features.inlayHints"]); ok {
		settings.Features.InlayHints = value
	}

	// Inlay hints
	if inlayHintsRaw, ok := raw["inlayHints"].(map[string]interface{}); ok {
		if value, ok := toBool(inlayHintsRaw["inferredAmounts"]); ok {
			settings.InlayHints.InferredAmounts = value
		}
		if value, ok := toString(inlayHintsRaw["inferredAmountAlignment"]); ok {
			settings.InlayHints.InferredAmountAlignment = value
		}
		if value, ok := toBool(inlayHintsRaw["runningBalances"]); ok {
			settings.InlayHints.RunningBalances = value
		}
		if value, ok := toBool(inlayHintsRaw["costExpansion"]); ok {
			settings.InlayHints.CostExpansion = value
		}
	}
	if value, ok := toBool(raw["inlayHints.inferredAmounts"]); ok {
		settings.InlayHints.InferredAmounts = value
	}
	if value, ok := toString(raw["inlayHints.inferredAmountAlignment"]); ok {
		settings.InlayHints.InferredAmountAlignment = value
	}
	if value, ok := toBool(raw["inlayHints.runningBalances"]); ok {
		settings.InlayHints.RunningBalances = value
	}
	if value, ok := toBool(raw["inlayHints.costExpansion"]); ok {
		settings.InlayHints.CostExpansion = value
	}

	// Completion
	if completionRaw, ok := raw["completion"].(map[string]interface{}); ok {
		if value, ok := toInt(completionRaw["maxResults"]); ok {
			settings.Completion.MaxResults = value
		}
		if value, ok := toBool(completionRaw["fuzzyMatching"]); ok {
			settings.Completion.FuzzyMatching = value
		}
		if value, ok := toBool(completionRaw["showCounts"]); ok {
			settings.Completion.ShowCounts = value
		}
		if value, ok := toBool(completionRaw["includeNotes"]); ok {
			settings.Completion.IncludeNotes = value
		}
		if value, ok := toString(completionRaw["accountScope"]); ok {
			settings.Completion.AccountScope = value
		}
	}
	if value, ok := toInt(raw["completion.maxResults"]); ok {
		settings.Completion.MaxResults = value
	}
	if value, ok := toBool(raw["completion.fuzzyMatching"]); ok {
		settings.Completion.FuzzyMatching = value
	}
	if value, ok := toBool(raw["completion.showCounts"]); ok {
		settings.Completion.ShowCounts = value
	}
	if value, ok := toBool(raw["completion.includeNotes"]); ok {
		settings.Completion.IncludeNotes = value
	}
	if value, ok := toString(raw["completion.accountScope"]); ok {
		settings.Completion.AccountScope = value
	}

	// Diagnostics. The legacy boolean undeclaredAccounts is still honoured: it
	// maps to the "lint" mode unless accountCheck is set explicitly.
	accountCheckSet := false
	legacyUndeclared := false
	hasLegacyUndeclared := false
	if diagnosticsRaw, ok := raw["diagnostics"].(map[string]interface{}); ok {
		if value, ok := toString(diagnosticsRaw["accountCheck"]); ok {
			settings.Diagnostics.AccountCheck = value
			accountCheckSet = true
		}
		if value, ok := toBool(diagnosticsRaw["undeclaredAccounts"]); ok {
			legacyUndeclared, hasLegacyUndeclared = value, true
		}
		if value, ok := toBool(diagnosticsRaw["undeclaredCommodities"]); ok {
			settings.Diagnostics.UndeclaredCommodities = value
		}
		if value, ok := toBool(diagnosticsRaw["unbalancedTransactions"]); ok {
			settings.Diagnostics.UnbalancedTransactions = value
		}
		if value, ok := toBool(diagnosticsRaw["balanceAssertions"]); ok {
			settings.Diagnostics.BalanceAssertions = value
		}
		if value, ok := toFloat64(diagnosticsRaw["balanceTolerance"]); ok {
			settings.Diagnostics.BalanceTolerance = value
		}
		if value, ok := toInt(diagnosticsRaw["debounceMs"]); ok {
			settings.Diagnostics.DebounceMs = value
		}
	}
	if value, ok := toString(raw["diagnostics.accountCheck"]); ok {
		settings.Diagnostics.AccountCheck = value
		accountCheckSet = true
	}
	if value, ok := toBool(raw["diagnostics.undeclaredAccounts"]); ok {
		legacyUndeclared, hasLegacyUndeclared = value, true
	}
	if value, ok := toBool(raw["diagnostics.balanceAssertions"]); ok {
		settings.Diagnostics.BalanceAssertions = value
	}
	if value, ok := toInt(raw["diagnostics.debounceMs"]); ok {
		settings.Diagnostics.DebounceMs = value
	}
	if !accountCheckSet && hasLegacyUndeclared {
		// The legacy boolean maps both ways: true keeps the historical soft check,
		// false turns it off again.
		if legacyUndeclared {
			settings.Diagnostics.AccountCheck = accountCheckLint
		} else {
			settings.Diagnostics.AccountCheck = accountCheckOff
		}
	}
	if value, ok := toBool(raw["diagnostics.undeclaredCommodities"]); ok {
		settings.Diagnostics.UndeclaredCommodities = value
	}
	if value, ok := toBool(raw["diagnostics.unbalancedTransactions"]); ok {
		settings.Diagnostics.UnbalancedTransactions = value
	}
	if value, ok := toFloat64(raw["diagnostics.balanceTolerance"]); ok {
		settings.Diagnostics.BalanceTolerance = value
	}

	// Formatting
	if formattingRaw, ok := raw["formatting"].(map[string]interface{}); ok {
		if value, ok := toInt(formattingRaw["indentSize"]); ok {
			settings.Formatting.IndentSize = value
		}
		if value, ok := toBool(formattingRaw["alignAmounts"]); ok {
			settings.Formatting.AlignAmounts = value
		}
		if value, ok := toBool(formattingRaw["alignBalanceAssertions"]); ok {
			settings.Formatting.AlignBalanceAssertions = value
		}
		if value, ok := toBool(formattingRaw["alignCostPostings"]); ok {
			settings.Formatting.AlignCostPostings = value
		}
		if value, ok := toInt(formattingRaw["minAlignmentColumn"]); ok {
			settings.Formatting.MinAlignmentColumn = value
		}
		if value, ok := toInt(formattingRaw["amountAlignmentColumn"]); ok {
			settings.Formatting.AmountAlignmentColumn = value
		}
		if value, ok := toString(formattingRaw["amountAlignmentMode"]); ok {
			settings.Formatting.AmountAlignmentMode = value
		}
		if value, ok := toString(formattingRaw["amountAlignmentTarget"]); ok {
			settings.Formatting.AmountAlignmentTarget = value
		}
	}
	if value, ok := toInt(raw["formatting.indentSize"]); ok {
		settings.Formatting.IndentSize = value
	}
	if value, ok := toBool(raw["formatting.alignAmounts"]); ok {
		settings.Formatting.AlignAmounts = value
	}
	if value, ok := toBool(raw["formatting.alignBalanceAssertions"]); ok {
		settings.Formatting.AlignBalanceAssertions = value
	}
	if value, ok := toBool(raw["formatting.alignCostPostings"]); ok {
		settings.Formatting.AlignCostPostings = value
	}
	if value, ok := toInt(raw["formatting.minAlignmentColumn"]); ok {
		settings.Formatting.MinAlignmentColumn = value
	}
	if value, ok := toInt(raw["formatting.amountAlignmentColumn"]); ok {
		settings.Formatting.AmountAlignmentColumn = value
	}
	if value, ok := toString(raw["formatting.amountAlignmentMode"]); ok {
		settings.Formatting.AmountAlignmentMode = value
	}
	if value, ok := toString(raw["formatting.amountAlignmentTarget"]); ok {
		settings.Formatting.AmountAlignmentTarget = value
	}

	// CLI
	if cliRaw, ok := raw["cli"].(map[string]interface{}); ok {
		if value, ok := toBool(cliRaw["enabled"]); ok {
			settings.CLI.Enabled = value
		}
		if value, ok := toString(cliRaw["path"]); ok {
			settings.CLI.Path = value
		}
		if value, ok := toInt(cliRaw["timeout"]); ok {
			settings.CLI.Timeout = time.Duration(value) * time.Millisecond
		}
	}
	if value, ok := toBool(raw["cli.enabled"]); ok {
		settings.CLI.Enabled = value
	}
	if value, ok := toString(raw["cli.path"]); ok {
		settings.CLI.Path = value
	}
	if value, ok := toInt(raw["cli.timeout"]); ok {
		settings.CLI.Timeout = time.Duration(value) * time.Millisecond
	}

	// Limits
	if limitsRaw, ok := raw["limits"].(map[string]interface{}); ok {
		if value, ok := toInt64(limitsRaw["maxFileSizeBytes"]); ok {
			settings.Limits.MaxFileSizeBytes = value
		}
		if value, ok := toInt64(limitsRaw["maxFileSize"]); ok {
			settings.Limits.MaxFileSizeBytes = value
		}
		if value, ok := toInt(limitsRaw["maxIncludeDepth"]); ok {
			settings.Limits.MaxIncludeDepth = value
		}
	}
	if value, ok := toInt64(raw["limits.maxFileSizeBytes"]); ok {
		settings.Limits.MaxFileSizeBytes = value
	}
	if value, ok := toInt64(raw["limits.maxFileSize"]); ok {
		settings.Limits.MaxFileSizeBytes = value
	}
	if value, ok := toInt(raw["limits.maxIncludeDepth"]); ok {
		settings.Limits.MaxIncludeDepth = value
	}

	return settings
}

func toInt(value interface{}) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int32:
		return int(v), true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case float32:
		return int(v), true
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

func toInt64(value interface{}) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case float32:
		return int64(v), true
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return 0, false
		}
		parsed, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

func toBool(value interface{}) (bool, bool) {
	switch v := value.(type) {
	case bool:
		return v, true
	case string:
		v = strings.TrimSpace(strings.ToLower(v))
		switch v {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func toFloat64(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}

func toString(value interface{}) (string, bool) {
	if v, ok := value.(string); ok {
		return v, true
	}
	return "", false
}

// accountCheckMode maps the settings string to the analyzer's check mode.
func accountCheckMode(value string) analyzer.AccountCheckMode {
	switch value {
	case accountCheckStrict:
		return analyzer.AccountCheckStrict
	case accountCheckLint:
		return analyzer.AccountCheckLint
	default:
		return analyzer.AccountCheckOff
	}
}

// diagnosticsSettingsChanged reports whether a change affects published
// diagnostics, so cached results must be dropped and open documents republished.
func diagnosticsSettingsChanged(old, updated diagnosticsSettings) bool {
	return old != updated
}
