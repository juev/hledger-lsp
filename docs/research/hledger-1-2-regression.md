# hledger 1.52.4 / 2.0 compatibility regression

Base: `5d76b868abc60feb7e27546ffc7af3369096d84b`. The scope is the seven open issues filed on 2026-12-02 after the hledger 2 integration, #229–#235. The earlier merged work on #215–#218 was included in the base, not reimplemented.

| Issue | Result and evidence |
|---|---|
| [#229](https://github.com/juev/hledger-lsp/issues/229) | Hledger 2 journal diagnostics no longer use an elided posting to tighten transaction precision. The V2 CLI accepted the fixture while the old published LSP diagnostic reported `USD off by 0.006`; the same test passes after the fix. |
| [#230](https://github.com/juev/hledger-lsp/issues/230) | The quick fix uses the resolved target both for constructing edits and for re-reading every occurrence. The regression exercises distinct decimal-mark contexts, applies `$-1500`, and checks the entire include tree with the V2 CLI. The fix refuses to rewrite an expression. |
| [#231](https://github.com/juev/hledger-lsp/issues/231) | Posting effects, inferred-amount edits, account balances, and replay use the resolved target. For `10 AAPL {$150}`, the omitted cash posting is `-10 AAPL` on 1.52.4 and `-1500 $` on 2.0. The oracle compares the register before and after editing, with LF/CRLF and non-ASCII accounts and comments. |
| [#232](https://github.com/juev/hledger-lsp/issues/232) | Rules expansion strips a single BOM at the appropriate source boundary: root only on V1, each source on V2. Both real binaries check roots, first and nested includes, CRLF, doubled marks and mid-file marks. A diagnostic on the second BOM maps back to its original file and offset. |
| [#233](https://github.com/juev/hledger-lsp/issues/233) | `hledger-fmt` probes the `hledger` on `PATH` and falls back to V1. The oracle checks file input, stdin and `--root` for expressions, digit group marks and nested `apply year`, including idempotence and unchanged posting amounts. |
| [#234](https://github.com/juev/hledger-lsp/issues/234) | Journal, parser, formatter, include, rules and server oracles now compare to their actual target. They uncovered problems in V2 literal lexing, retained commodity styles, explicit decimal marks on exponent notation, directive formats, consolidated lot costs, partial inclusive assignments and the V2 register's zero-row policy. The tests preserve the V1 checks, distinguish syntax from inventory validation, and compare quantities, symbols, ranges or diagnostic codes where applicable. |
| [#235](https://github.com/juev/hledger-lsp/issues/235) | In a focused `-race` run, 7 of 20 runs observed `settings.Target == V2` while the loader was still V1. Applying target and derived settings under one lock fixes publication order and preserves stale-generation rejection. The target suite passed 20 repetitions under `-race` after the fix. |

## Reproduce

Use Go 1.27, Node 26 and Wasmtime 50.0.1. Put the official Linux x86-64 `hledger` executable in each of two separate directories. The GitHub release archive `hledger-linux-x64.tar.gz` was checked against these SHA-256 digests:

| Release | SHA-256 |
|---|---|
| [1.52.4](https://github.com/hledgerorg/hledger/releases/tag/1.52.4) | `f76a2e4088e162b7658e43077502569d5a6fdacd219b19bfb9aab6588b69643a` |
| [2.0](https://github.com/hledgerorg/hledger/releases/tag/2.0) | `59863ba8f20c9db697b152472a4f962322b62f368751a7ef9ba305ef77cffc70` |

From the repository root, with `HLEDGER_V1_BIN`, `HLEDGER_V2_BIN`, and `REPORT_DIR` pointing to directories (and both WASI runtimes on `PATH`):

```bash
set -e
mkdir -p "$REPORT_DIR"
go list ./... > "$REPORT_DIR/packages.txt"
for version in v1 v2; do
  case "$version" in v1) bin=$HLEDGER_V1_BIN;; v2) bin=$HLEDGER_V2_BIN;; esac
  "$bin/hledger" --version
  PATH="$bin:$PATH" HLEDGER_ORACLE=1 HLEDGER_WASI_RUNTIME=wasmtime,node \
    go test -count=1 -timeout=25m -json ./... > "$REPORT_DIR/$version.jsonl"
done
python3 docs/research/hledger-regression-summary.py "$REPORT_DIR/packages.txt" \
  "$REPORT_DIR/v1.jsonl" "$REPORT_DIR/v2.jsonl"
```

The ordinary CI test job separately runs the race detector and coverage. A full opt-in run without the named tool on `PATH` is an error, not a successful run with oracles skipped. Cases that need an already accepted journal cannot exercise formatting when hledger rejects that input; the parser/include oracle suites compare rejection separately.

## Final results

The full oracle runs used the source in `6bf2bc6f857a63040886a61b136d4a0bfeef98a1` on Linux x86-64 (Go 1.27.0, Node 26.12.0, Wasmtime 50.0.1). The subsequent report update changes only this Markdown file.

| hledger | Packages passed / no tests | Root passed / skipped | Subtests passed / skipped | Failures | Elapsed |
|---|---:|---:|---:|---:|---:|
| 1.52.4 | 19 / 1 | 2,296 / 36 | 52,580 / 9,329 | 0 | 14m 33s |
| 2.0 | 19 / 1 | 2,325 / 7 | 50,937 / 10,998 | 0 | 7m 34s |

Both commands exited 0. All 2,332 discovered root test identities had terminal results in each run. The only package without tests is `cmd/hledger-fmt`; formatter tests live in `internal/fmtcmd`. The WASI smoke tests passed under both runtimes in each run.

Subtest skips in 1.52.4 / 2.0: 9,263 / 10,932 inputs rejected by hledger before the comparison, plus 66 / 66 cases where the directive adds its own transaction and the formatter fixture expects a single transaction. Root skips: 31 / 2 cases specific to the other release line, plus five in each run: two file-ownership fixtures require a supplementary group, the 1 ms CLI availability probe did not complete in time, the opt-in WASI measurement was not enabled, and the EOF diagnostic fixture is inapplicable when trailing whitespace is accepted. The bounded CLI tests separately check timeout and output limits.

The full ordinary suite with the race detector and atomic coverage passed (88.0% statement coverage). Lint, native builds, performance-tag vet, and WASI vet also passed. The full oracle runs did not use `-race`; the publication regression and ordinary suite were tested with it separately.

## Earlier attempts

- The initial unmodified V1/V2 runs hit the default Go package timeout in long oracle packages. Their partial results are not a full-suite baseline. V2 also showed genuine comparison failures; rerouting to the V2 APIs separated fixture expectations from product defects.
- The first candidate race-plus-oracle matrix ran both versions concurrently. The CSV importer fixture timed out while streaming 64 MiB to reach the stdout cap. It was replaced with a finite write one byte beyond the smaller stderr cap, exercising the same importer error mapping. The bounded CLI tests still cover both output streams. The affected tests passed three repetitions under `-race`; the interrupted parallel run is not counted as successful evidence.
