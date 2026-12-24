# Configuration

The server reads settings from the `hledger` section of your LSP client configuration.

## Features

Enable or disable specific LSP features. Feature flags are read per request, so a change takes
effect immediately for everything the server answers. The capability set advertised during
`initialize` is fixed by the protocol, so a client that shows or hides its own menus may need a
restart to refresh them.

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.features.hover` | `true` | Hover information |
| `hledger.features.completion` | `true` | Completions |
| `hledger.features.formatting` | `true` | Document formatting |
| `hledger.features.diagnostics` | `true` | Diagnostics |
| `hledger.features.semanticTokens` | `true` | Semantic tokens |
| `hledger.features.codeActions` | `true` | Code actions |
| `hledger.features.foldingRanges` | `true` | Folding ranges for transactions and directives |
| `hledger.features.documentLinks` | `true` | Clickable links for include directives |
| `hledger.features.workspaceSymbol` | `true` | Workspace symbol search |
| `hledger.features.inlineCompletion` | `true` | Ghost text completions for transaction templates |
| `hledger.features.codeLens` | `false` | Balance check indicators on transactions |
| `hledger.features.inlayHints` | `true` | Inlay hints for inferred amounts and optional balance facts |

Inline completion copies postings from the matched payee's transaction with the
latest primary date. On a date tie, the later transaction in journal order wins,
with included files read at their `include` directives. Suggestions refresh
after document edits and watched journal-file changes; saving is not required.

## Inlay hints

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.inlayHints.inferredAmounts` | `true` | Show the inferred amount for a single elided posting |
| `hledger.inlayHints.inferredAmountAlignment` | `"transaction"` | Where an inferred amount hint lines up: `"transaction"` (decimal point of the amounts written in its transaction) or `"formatter"` (the column this server's formatter would use) |
| `hledger.inlayHints.runningBalances` | `false` | Show the account balance after each posting |
| `hledger.inlayHints.costExpansion` | `false` | Show the signed balancing contribution of `@` and `@@` costs |

`"transaction"` suits a journal formatted by another tool, such as `hledger-fmt`.
`"formatter"` matches the text only once the file has been formatted by
this server. A hint on a line that already runs past the column, or that has a
comment after the account, stays at the end of the line.

Running balances follow hledger's register: balance assignments are resolved,
and a posting with its own `date:` applies at that date, so its hint shows the
balance as of then.

### Files included more than once

hledger reads a file once per `include`, so one line can have several values: a
`decimal-mark` that differs between includes reads `1,500` as 1.5 at one and 1500 at the
other, and a running balance depends on where in the journal the inclusion sits. Hints and
hover show every distinct value instead of picking one.

- A hint label joins the distinct values with ` | `, at most three, then `…` (for example
  `balance: 10 USD | 20 USD | 30 USD | …`). The tooltip lists every value with the
  includes that give it, as `file.journal:LINE`, the file and line of the `include`
  directive. Inferred amounts and cost expansion are shown per distinct include context.
  Running balances are shown per inclusion, in every include tree that owns the file.
- Hover on an amount lists each distinct reading of the amount and its cost with the
  includes that give it, written from the parsed value in the commodity style of that
  occurrence, as the hints are (`1,5 USD` under a comma mark, `1,500. USD` under a dot).
- When several inclusions give the same running balance or the same inferred amount, one value
  is shown and the tooltip is omitted. Inclusions at the same directive (a file reached through
  two parents that both include it from line 1) are told apart by their parents, nearest
  first: `mid.journal:1 via a.journal:1`.
- Hint values use the commodity styles of the include tree, as `hledger reg` prints them. A
  file included more than once used to take only its own directives, so with
  `commodity 1.000,00 EUR` declared in the including file an inferred amount read `= -1234 EUR`
  and now reads `= -1.234,00 EUR`, as it already did for a file included once.

Like `hledger reg`, a posting with an empty amount gets no balance hint: a
balance assignment that moves nothing (`cash  = 100 USD` when `cash` already
holds 100 USD) and the elided posting that balances it. The posting still counts
towards later balances. A zero written out (`cash  0 USD`) is a real amount,
which `reg` lists, so it keeps its hint.

## Completion

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.completion.maxResults` | `50` | Maximum number of completion items |
| `hledger.completion.fuzzyMatching` | `true` | Enable fuzzy matching |
| `hledger.completion.showCounts` | `true` | Show usage counts in completion details |
| `hledger.completion.includeNotes` | `true` | Include notes in payee completions |
| `hledger.completion.accountScope` | `"nonzero"` | `"nonzero"` hides accounts whose balance is zero in every commodity; `"all"` keeps closed and unused accounts, which standard clients cannot request through the experimental scope otherwise |

## Diagnostics

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.diagnostics.accountCheck` | `"off"` | Account declaration check: `"off"`, `"lint"` (soft check, sibling of the old boolean) or `"strict"` (mirrors `hledger --strict`: every account needs its own `account` directive) |
| `hledger.diagnostics.undeclaredAccounts` | — | Legacy boolean. `true` maps to `accountCheck: "lint"` unless `accountCheck` is set explicitly |
| `hledger.diagnostics.undeclaredCommodities` | `false` | Report amounts whose commodity has no `commodity` directive (hledger itself only requires this under `--strict`) |
| `hledger.diagnostics.unbalancedTransactions` | `true` | Report unbalanced transactions and transactions with more than one amount-less posting |
| `hledger.diagnostics.balanceAssertions` | `true` | Evaluate `=`, `==`, `=*` and `==*` balance assertions over the whole include tree in date order |
| `hledger.diagnostics.balanceTolerance` | `0` | Additional user tolerance for the balance of a transaction, on top of the per-commodity precision. It does not apply to balance assertions: hledger compares an assertion with the calculated balance exactly, so a difference of any size fails it |
| `hledger.diagnostics.debounceMs` | `100` | Delay before diagnostics are recomputed while typing |

Defaults follow hledger: a journal loads without any `account` or `commodity` directive unless
`--strict` is requested, so both declaration checks are opt-in. Balance rules match hledger 1.52.4,
including the currency-conversion inference for transactions with two residual commodities of
opposite signs and no explicit cost, and the rule that cost amounts do not tighten the tolerance of
the commodity they convert into.

Diagnostics for included files are published against those files, so a syntax error in
`2024.journal` is reported in that file rather than in the file that includes it.

A file included more than once is checked under every distinct include context it has in
the workspace, across all include trees. An `apply account` or `alias` before one include, or
a `decimal-mark` that differs between includes, can make the same line a problem at one
occurrence and fine at another, as it is for hledger. A diagnostic that every occurrence
reports is published once, as it is. One that only some occurrences report says which
includes it holds for, for example `account 'b:assets:cash' has not been declared (hledger
--strict) (when included from main.journal:10)`. Occurrences with equal contexts count once.

Values the server cannot use (an unknown enum value, a non-positive number) are reported through
`window/showMessage` and replaced with the documented default.

## Formatting

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.formatting.indentSize` | `4` | Number of spaces for posting indent |
| `hledger.formatting.alignAmounts` | `true` | Align amounts across postings |
| `hledger.formatting.alignBalanceAssertions` | `true` | Align balance assertions on their decimal points within each transaction. `false` keeps one space after the assertion operator. |
| `hledger.formatting.alignCostPostings` | `true` | Align cost signs, the amounts before them, and lot annotations within each transaction. `false` keeps the cost or lot annotation next to its amount. |
| `hledger.formatting.minAlignmentColumn` | `0` | Minimum column floor for amount alignment. `0` = auto from file content (`indent + longest account + 2 spaces`). Set to a positive integer to enforce a minimum column for visual consistency across files. |
| `hledger.formatting.amountAlignmentColumn` | `0` | Fixed mode-specific alignment target. In `"left"` mode this is the amount start column; in `"right"` mode this is the amount end column; in `"decimal"` mode this is the decimal-point column. `0` disables the fixed target. |
| `hledger.formatting.amountAlignmentMode` | `"right"` | Amount alignment mode: `"left"` (align amount starts), `"right"` (right-align amounts), or `"decimal"` (align on decimal point) |
| `hledger.formatting.amountAlignmentTarget` | `"cost"` | For postings with cost notation (`@`/`@@`), which amount anchors alignment: `"cost"` (the cost/second amount — hledger 1.x behavior) or `"posting"` (the posting/first amount — hledger 2.x `print` behavior; lot price and cost annotation then trail freely). |

### Files included more than once

hledger reads a file once per `include`, and the inclusions can differ: a
`decimal-mark`, `apply account`, `alias` or `commodity` directive that comes
before one include and not before another changes what the same text means. The
server reads a file under every distinct include context it has in the
workspace, across all include trees, and an edit it writes must keep the value
hledger reads at each of them.

- **Format, range formatting and on-type formatting** rewrite a number only when
  every occurrence renders it to the same text. When they disagree anywhere in
  the file (for example `10 EUR` would become `10,00 EUR`, which reads as 1000
  under a `.` decimal mark), the file keeps its numbers as written and only the
  layout is normalised: indent, spacing and alignment.
- **Insert inferred amount** and the unbalanced-transaction fix (the quick fix
  and the code lens command) are offered only when one text balances the
  transaction at every occurrence. The server tries the rendering of each
  occurrence and the number as plain digits, and offers the first text that
  reads correctly everywhere.
- **Inline completion** drops a suggestion whose amounts the occurrences read as
  different values.

Occurrences whose contexts are equal count once, so a file included several
times the same way behaves exactly as a file included once.

### Pin amounts to a fixed column (opt-in)

By default the server uses the file's natural alignment column (computed from the longest account name). If you prefer all amounts to be aligned to a fixed column for visual consistency across files, set `minAlignmentColumn` to your desired value:

```json
{
  "hledger.formatting.minAlignmentColumn": 40
}
```

```lua
formatting = {
  minAlignmentColumn = 40,
}
```

```elisp
:formatting (:minAlignmentColumn 40)
```

The setting acts as a **floor**: if a file has accounts longer than the specified column would accommodate, the alignment column shifts further right to fit them.

Use `amountAlignmentColumn` when you want a fixed target column instead of a floor:

```json
{
  "hledger.formatting.amountAlignmentMode": "right",
  "hledger.formatting.amountAlignmentColumn": 80
}
```

With `"right"`, amounts end at the configured column. With `"decimal"`, decimal points align at the configured column:

```json
{
  "hledger.formatting.amountAlignmentMode": "decimal",
  "hledger.formatting.amountAlignmentColumn": 60
}
```

With `"left"`, amount starts align at the configured column:

```json
{
  "hledger.formatting.amountAlignmentMode": "left",
  "hledger.formatting.amountAlignmentColumn": 40
}
```

### Cost-notation alignment target

A posting with cost notation has two amounts (`2.36 EUR @@ 3.12 USD`). `amountAlignmentTarget` selects which one anchors alignment. With the default `"cost"`, the cost (second) amount is aligned:

```text
2000-01-01
    assets:investments  2.36 EUR @@ 3.12 USD
    assets:cash                    -3.12 USD
```

When a transaction has two or more postings with a cost or a lot annotation, and at least one has a cost, they are lined up together. The amounts line up on their decimal points, the lot annotations (`{...}`, `{{...}}`, `{=...}` with any `[date]` and `(label)`) start in one column with their numbers lined up, and the `@`/`@@` share a column before the costs. A lot annotation on a posting without a cost does not move the `@`/`@@`:

```text
2026-06-19 * Rebalance
    assets:brokerage  -3.000 VOO            @@ 2,064.75 USD
    assets:brokerage  12.5 AAPL             @    150.00 USD
    assets:lots        2 VOO     {1.00 USD} @      2.00 USD
    assets:cash
```

With `"posting"`, the posting (first) amount is aligned and the cost annotation trails freely (matches hledger 2.x `print`):

```json
{
  "hledger.formatting.amountAlignmentMode": "decimal",
  "hledger.formatting.amountAlignmentTarget": "posting"
}
```

```text
2000-01-01
    assets:investments   2.36 EUR @@ 3.12 USD
    assets:cash         -3.12 USD
```

`"posting"` keeps the anchor short, so amounts still align even when a long account name would otherwise push the cost-anchored amount against the 2-space minimum.

Set `alignCostPostings` to `false` to leave each cost or lot annotation next to its amount instead of lining up the transaction's annotations and signs. Unlike `amountAlignmentTarget: "posting"`, this keeps the cost amount as the alignment anchor. Set `alignBalanceAssertions` to `false` to keep one space between a balance assertion's operator and its amount. Both settings apply only when `alignAmounts` is enabled.

The same alignment settings are used by document/range formatting, format-on-type for Enter after a
posting line, and inline completion ghost text when amount data is available.

Inline comments keep a hand-aligned column: when two or more comments already share a display column,
formatting preserves it instead of pulling each comment to two spaces after its amount. A lone
comment keeps the default two-space gap, and comments never collide with an amount (the two-space
minimum wins).

Periodic transactions (`~ monthly`) and auto posting rules (`= expenses:food`) are formatted, folded
and listed in the document outline like ordinary transactions.

On-type formatting honours the client's `tabSize` and `insertSpaces` when it indents a new line, and
keeping a comment's indentation when a comment line is continued.

## CLI

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.cli.enabled` | `true` | Enable hledger CLI integration |
| `hledger.cli.path` | `"hledger"` | Path to hledger executable |
| `hledger.cli.timeout` | `30000` | CLI command timeout in milliseconds |

The CLI settings also govern CSV includes, below.

## Target hledger version and CSV includes

The server reads the hledger release line from the binary at `hledger.cli.path`. There is no
`hledger.targetVersion` setting: an installed binary and a manual override can disagree, so the
configured binary is the only source of truth. Configurations that still set
`hledger.targetVersion` get a deprecation warning and the value is ignored.

A configured `hledger` 2.x or newer selects hledger 2 behaviour. A 1.x binary, including a 1.99
preview, selects hledger 1 behaviour. When no target has been resolved yet and the CLI is disabled,
the binary is missing or it cannot report a version, the server follows hledger 1.52.4 semantics and
ordinary journal editing continues without a subprocess. A target that was resolved earlier stays in
force if the binary later disappears or the CLI is disabled; a CSV include then still reports that no
usable backend is available. The server re-evaluates the target when `hledger.cli.path`,
`hledger.cli.enabled` or `hledger.cli.timeout` changes: an enabled CLI is probed again with a fresh
client, and the workspace is rebuilt under the newly resolved target.

The target decides whether a journal may include CSV, SSV, TSV and CSV rules files. The configured
binary converts such an include (`hledger --no-conf -f csv:FILE print`, once as JSON and once as
text); the language server does not interpret CSV rules itself, so the result is whatever your
hledger produces. Under target 1 an include such as `include bank.csv` is refused as `included file
is not a journal file`.

The target also gates journal syntax. Under hledger 2, `apply year` blocks nest and restore the
previous year, `_` and `'` group digits, an empty posting `date:` or `date2:` value sets no date, and
the parser rejects empty account-name parts, malformed final lot subaccounts and numbers that
contradict an explicit `decimal-mark`. Alias tags on `account` and `commodity` directives apply to
following entries. Posting amounts and costs may be arithmetic expressions with `+`, `-`, `*`, `/`
and parentheses; results of `*` and `/` use hledger's transaction-level banker’s rounding, while the
formatter preserves the written expression and the number precision of lot selectors. Lot cost basis
`{...}` contributes to balancing, and amounts inferred for elided postings do not tighten a commodity's
balancing precision. Explicit `equity:conversion` postings are matched without counting a written cost
again. With hledger 2.0.1 or newer, identical conversion pairs are matched in order, number styles in
force apply to lot subaccount costs, and fixated costs (`{=...}`, `@ =...`, and their total forms) are
reported as unsupported without changing the source. With 2.0.1, unpriced gifts, fees and transfers
to accounts that do not track lots reduce inventory at cost without realising a gain. Under the
root include tree, lot analysis converts quantity-carrying commodity aliases, validates acquisitions,
disposals, transfers, short positions and reduction methods, and checks or infers realised gains
without rewriting the source. A standalone included file keeps transaction-local balance checks but
does not report lot errors that need history from outside the file. The rules
editor accepts `merge` and `merge N`, `ifs` tables, `%field_N`, `%(FIELD)`, `%{...}` functions,
literal amount expressions, and dummy-amount `currency` values under hledger 2. Repeated rules
settings follow hledger 2 last-wins semantics, except `skip`, which stays first-wins. More than one
`source` rule is rejected before the binary runs. Templates whose result type depends on a CSV value
are left to hledger rather than checked with a guessed value. hledger 1 continues to reject these
forms. Under hledger 1 those constructs keep the 1.52.4 behaviour:
`end apply year` does not restore a year, digit group marks are not accepted, an empty posting date
is an error, and account names and lot subaccounts are not checked.

When the resolved target is 2 and the binary fails, times out (`hledger.cli.timeout`) or prints more
than the import accepts, the include gets an `INCLUDE_IMPORT_ERROR` diagnostic and contributes no
transactions, so balance assertions that need the data fail rather than pass. Under WASI no
subprocess can run, so the target stays 1 and a CSV include is refused as a non-journal file.

What is read:

- `include bank.csv`, `include data.ssv`, `include data.tsv` read the data with `FILE.rules`.
- `include csv:FILE`, `ssv:FILE`, `tsv:FILE` choose the reader whatever the extension.
- `include bank.rules` reads the data named by the rules file's `source` rule.
- Rules `include` directives, `merge`, quoting, BOM and CRLF are handled by hledger.
- The include-site `alias` directives apply to imported accounts; `apply account` does not, as in
  hledger 1.99.5.
- Imported transactions keep hledger's quantities exactly and point at their CSV records, so
  diagnostics such as a failed balance assertion appear on the CSV line.
- Amounts hledger leaves implicit in `print` (inferred amounts, balance assignments, inferred costs)
  stay implicit and are worked out in the context of the whole journal.

A `source` rule is resolved as hledger 1.99.5 resolves it: an absolute path as written, `~/…`
under the home directory, `./…` and `../…` next to the rules file, and any other name or pattern in
a `data/` directory next to the main journal (the root of the include tree), where a pattern reads
the newest match.

The server refuses to run hledger, with a diagnostic at the include, when:

- a `source` rule runs a command (`source | cmd`, `source FILE | cmd`);
- a `source` rule names a file that is not in `data/` next to the main journal: hledger would
  look in `~/Downloads` next, which the server does not read (write `./FILE` for a file next to the
  rules file, or an absolute or `~/` path);
- a `source` rule names `~user/…`;
- a rules `include` uses a glob or `~`, includes itself, nests deeper than 16 levels, or the rules
  expand to more than 1 MiB or 256 includes;
- a data or rules file is not a regular file or exceeds `hledger.limits.maxFileSizeBytes`;
- a number has more than 255 digits or an exponent above 99;
- hledger's output carries a lot cost basis or a multi-commodity amount on one posting.

The import reads saved files. A CSV or rules file open with unsaved changes gets an
`INCLUDE_IMPORT_UNSAVED` warning at the include until it is saved or closed. Changes on disk are noticed
through file watchers for `.csv`, `.ssv`, `.tsv` and `.rules`; a data file with another extension
(`include csv:data.txt`) is read again when the journal is next reloaded, not when it changes.

Files an import reads are never treated as journals: they get no formatting, completion, inlay hints,
code actions or code lenses, also through a symlink or hard link, and also when the import failed. A
rename that would touch an account imported data uses is refused. hledger writes nothing next to the
inputs: the server never runs `import`, `add` or `--new`.

## Limits

| Setting | Default | Description |
|---------|---------|-------------|
| `hledger.limits.maxFileSizeBytes` | `10485760` | Maximum journal file size (bytes) |
| `hledger.limits.maxIncludeDepth` | `50` | Maximum include depth for recursive loading |

## Editor Examples

### VS Code (settings.json)

```json
{
  "hledger.features.hover": true,
  "hledger.features.completion": true,
  "hledger.features.formatting": true,
  "hledger.features.foldingRanges": true,
  "hledger.features.documentLinks": true,
  "hledger.features.workspaceSymbol": true,
  "hledger.features.inlineCompletion": true,
  "hledger.features.codeLens": false,
  "hledger.features.inlayHints": true,
  "hledger.inlayHints.inferredAmounts": true,
  "hledger.inlayHints.inferredAmountAlignment": "transaction",
  "hledger.inlayHints.runningBalances": false,
  "hledger.inlayHints.costExpansion": false,
  "hledger.completion.maxResults": 100,
  "hledger.completion.fuzzyMatching": true,
  "hledger.completion.includeNotes": true,
  "hledger.diagnostics.undeclaredAccounts": true,
  "hledger.diagnostics.unbalancedTransactions": true,
  "hledger.formatting.indentSize": 4,
  "hledger.formatting.alignAmounts": true,
  "hledger.formatting.alignBalanceAssertions": true,
  "hledger.formatting.alignCostPostings": true,
  "hledger.formatting.minAlignmentColumn": 0,
  "hledger.formatting.amountAlignmentColumn": 0,
  "hledger.formatting.amountAlignmentMode": "right",
  "hledger.formatting.amountAlignmentTarget": "cost",
  "hledger.cli.path": "hledger",
  "hledger.cli.timeout": 30000,
  "hledger.limits.maxFileSizeBytes": 20971520,
  "hledger.limits.maxIncludeDepth": 100
}
```

### Neovim (nvim-lspconfig)

```lua
lspconfig.hledger_lsp.setup({
  settings = {
    hledger = {
      features = {
        hover = true,
        completion = true,
        formatting = true,
        diagnostics = true,
        semanticTokens = true,
        codeActions = true,
        foldingRanges = true,
        documentLinks = true,
        workspaceSymbol = true,
        inlineCompletion = true,
        codeLens = false,
        inlayHints = true,
      },
      inlayHints = {
        inferredAmounts = true,
        runningBalances = false,
        costExpansion = false,
      },
      completion = {
        maxResults = 100,
        fuzzyMatching = true,
        showCounts = true,
        includeNotes = true,
      },
      diagnostics = {
        undeclaredAccounts = true,
        undeclaredCommodities = true,
        unbalancedTransactions = true,
      },
      formatting = {
        indentSize = 4,
        alignAmounts = true,
        alignBalanceAssertions = true,
        alignCostPostings = true,
        minAlignmentColumn = 0,
        amountAlignmentColumn = 0,
        amountAlignmentMode = "right",
        amountAlignmentTarget = "cost",
      },
      cli = {
        enabled = true,
        path = "hledger",
        timeout = 30000,
      },
      limits = {
        maxFileSizeBytes = 20971520,
        maxIncludeDepth = 100,
      },
    },
  },
})
```

### Emacs (eglot)

```elisp
(setq-default eglot-workspace-configuration
  '(:hledger
    (:features (:hover t :completion t :formatting t :diagnostics t
                :semanticTokens t :codeActions t :foldingRanges t
                :documentLinks t :workspaceSymbol t :inlineCompletion t
                :codeLens nil :inlayHints t)
     :inlayHints (:inferredAmounts t :runningBalances nil :costExpansion nil)
     :completion (:maxResults 100 :fuzzyMatching t :showCounts t :includeNotes t)
     :diagnostics (:undeclaredAccounts t :undeclaredCommodities t
                   :unbalancedTransactions t)
     :formatting (:indentSize 4 :alignAmounts t
                  :alignBalanceAssertions t :alignCostPostings t
                  :minAlignmentColumn 0
                  :amountAlignmentColumn 0
                  :amountAlignmentMode "right"
                  :amountAlignmentTarget "cost")
     :cli (:enabled t :path "hledger" :timeout 30000)
     :limits (:maxFileSizeBytes 20971520 :maxIncludeDepth 100))))
```
