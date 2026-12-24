# hledger 2.0.1 compatibility: lot editing and replay

Compared the published hledger 2.0.1 binary with 2.0 and the 1.52.4 fallback. The existing regression baselines remain in [the 1.x/2.0 report](hledger-1-2-regression.md). The changes here target journal editing and replay, not hledger reporting or `import` flags.

| Issue | Regression | Expected result |
| --- | --- | --- |
| #246 | `TestOracle_FormattingPreservesSelectedLotAndGain` | On 2.0 and 2.0.1, the formatted selector `{$46}` still selects the January 1 lot at $45.56 and realises $4.44. Both formatted and unformatted journals pass `check`, so compare selected lot and gain, not just acceptance. |
| #247 | `TestRepeatedExplicitConversionsFollowConfiguredRelease`, `TestOracle_LotConversionInferredGain` | Repeated conversion groups are accepted on 2.0.1, not on 2.0; an elided gain of $-200 is replayed and can be inserted without changing the oracle's transaction output. Proceeds in place of basis, or putting the gain in a non-Gain account, still fail on 2.0.1. Unpriced conversion fees do not generate gains. |
| #248 | `TestLots_LotCostUsesCommodityStyleFromIncludeContext` | Through the real include loader, `INR 3,268` remains 3.268 with the 2.0 target but is 3268 with 2.0.1 and the applicable commodity style. A genuinely different basis still diagnoses a mismatch. |
| #249 | `TestLots_InKindOutflowAtCostAllocatesSequentialLots` | A gift uses $10, followed by a fee using $80 and a gift using $32; the next FIFO sale still realises $1. Two basis currencies are allowed across separate recipients, not in one recipient posting. The 2.0 target accepts an in-kind outflow without generating synthetic costs. |
| #250 | `TestOracle_FixatedCostCompatibility` and the editor and CLI formatter tests | Reject the four unsupported fixated forms on 2.0.1, preserve the historical target and fallback, and never erase the `=` when formatting. |

Run each selected oracle with the named reference binary first on `PATH`:

```sh
hledger --version
HLEDGER_ORACLE=1 go test -count=1 -v ./internal/{analyzer,formatter,parser,fmtcmd,server} \
  -run 'TestOracle_(LotTransactionsMatchHledger|FormattingPreservesSelectedLotAndGain|LotConversionInferredGain|LotCostOfInferredPosting|FixatedCostCompatibility|TargetSyntaxMatchesHledger|FormatterSelectsTargetFromPath)$'
```

The selector and conversion-gain oracles skip older versions that do not provide the behavior they test. This is a focused compatibility matrix, not a claim of parity for the entire hledger 2.0.1 changelog.
