package analyzer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
	"github.com/juev/hledger-lsp/internal/parser"
	"github.com/juev/hledger-lsp/internal/target"
)

// CodeAssertDirectiveFailed marks a failed hledger 2 assert rule.
const CodeAssertDirectiveFailed = "ASSERT_DIRECTIVE_FAILED"

type assertInterval struct {
	years, months, days int
}

func (i assertInterval) empty() bool {
	return i.years == 0 && i.months == 0 && i.days == 0
}

type assertDateSpan struct {
	start time.Time
	end   time.Time
}

type assertPeriod struct {
	span  assertDateSpan
	label string
}

type assertComparison struct {
	op        string
	quantity  decimal.Decimal
	commodity string
	negated   bool
}

type assertDepth struct {
	depth   int
	pattern *regexp.Regexp
}

type assertQuery struct {
	accounts []*regexp.Regexp
	descs    []*regexp.Regexp
	types    map[AccountType]bool
	currency string
	amount   *assertComparison
	change   *assertComparison
	balance  *assertComparison
	depth    *assertDepth
	date     *assertDateSpan
}

func (q assertQuery) hasRowTerms() bool {
	return q.change != nil || q.balance != nil
}

type assertPosting struct {
	date       time.Time
	account    string
	desc       string
	commodity  string
	quantity   decimal.Decimal
	accountTyp AccountType
}

// CheckJournalAsserts evaluates the first failing hledger 2 assert directive
// over the finalized journal and its whole include tree.
func CheckJournalAsserts(resolved *include.ResolvedJournal, options ...JournalCheckOptions) []SourcedDiagnostic {
	if resolved == nil {
		return nil
	}
	opts := JournalCheckOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	if !opts.Target.IsV2() || opts.PartialContext {
		return nil
	}
	projection := finalizeJournalLotsWithSources(resolved, opts)
	transactions := projection.transactions
	directives := resolved.DirectivesWithSource()
	types := NewAccountTypes(resolved)
	var postings []assertPosting
	evaluator := &journalEvaluator{
		balances:        accountBalances{},
		priced:          pricedBalances{},
		trackAssertions: true,
		target:          opts.Target,
		accountTypes:    types,
		postingGroups:   postingGroupsByTransaction(transactions, projection.postingGroups),
	}
	evaluator.observe = func(sourceOrder, postingIndex int, contribution map[string]decimal.Decimal, _ bool) {
		source := &transactions[sourceOrder]
		posting := &source.Transaction.Postings[postingIndex]
		if posting.Virtual != ast.VirtualNone {
			return
		}
		date := timeFromASTDate(source.Transaction.Date)
		for commodity, quantity := range contribution {
			postings = append(postings, assertPosting{
				date:       date,
				account:    posting.Account.GetResolvedName(),
				desc:       source.Transaction.Description,
				commodity:  commodity,
				quantity:   quantity,
				accountTyp: types.Type(posting.Account.GetResolvedName()),
			})
		}
	}
	evaluator.run(transactions)
	sort.SliceStable(postings, func(i, j int) bool { return postings[i].date.Before(postings[j].date) })

	for _, sourced := range directives {
		directive, ok := sourced.Directive.(ast.AssertDirective)
		if !ok {
			continue
		}
		if diagnostic, failed := evaluateAssertDirective(directive, sourced.Path, postings); failed {
			return []SourcedDiagnostic{diagnostic}
		}
	}
	return nil
}

func evaluateAssertDirective(directive ast.AssertDirective, path string, postings []assertPosting) (SourcedDiagnostic, bool) {
	query, err := parseAssertQuery(directive.Query)
	if err != nil {
		return assertDiagnostic(path, directive.Range, "invalid assert query: "+err.Error()), true
	}
	period, err := parseAssertPeriodExpression(directive.Period, postings)
	if err != nil {
		return assertDiagnostic(path, directive.Range, "invalid assert period: "+err.Error()), true
	}
	if query.date != nil {
		period.start = query.date.start
		if query.date.end.IsZero() {
			if period.end.IsZero() {
				_, period.end = assertJournalSpan(postings)
			}
		} else {
			period.end = query.date.end
		}
		period.explicit = true
		if period.end.IsZero() || !period.start.Before(period.end) {
			return SourcedDiagnostic{}, false
		}
	}
	skips, err := parseAssertSkips(directive.Skips, period)
	if err != nil {
		return assertDiagnostic(path, directive.Range, err.Error()), true
	}
	periods := buildAssertPeriods(period, postings)
	if len(periods) == 0 {
		return SourcedDiagnostic{}, false
	}
	if !period.interval.empty() {
		periods = filterSkippedPeriods(periods, skips, query.balance != nil && query.change == nil)
	}
	if len(periods) == 0 {
		return SourcedDiagnostic{}, false
	}

	evaluations := evaluateAssertPeriods(periods, query, postings)
	failing := make([]assertPeriod, 0)
	noPostings := false
	for i, current := range periods {
		matched := evaluations[i].matched
		failed := false
		switch directive.Kind {
		case "some":
			failed = !matched
			noPostings = noPostings || !matched
		case "none":
			failed = matched
		}
		if failed {
			failing = append(failing, current)
		}
	}
	if len(failing) == 0 {
		return SourcedDiagnostic{}, false
	}
	message := assertFailureMessage(failing, len(periods), noPostings)
	return assertDiagnostic(path, directive.Range, message), true
}

func assertDiagnostic(path string, rng ast.Range, message string) SourcedDiagnostic {
	return SourcedDiagnostic{
		Path: path, Range: rng, Severity: SeverityError, Code: CodeAssertDirectiveFailed,
		Message: message, Data: map[string]any{"kind": "assertDirective"},
	}
}

func assertFailureMessage(failing []assertPeriod, total int, noPostings bool) string {
	if len(failing) == 1 && failing[0].label == "" {
		return "This assert directive failed (checked over the whole journal)."
	}
	labels := make([]string, 0, min(5, len(failing)))
	for i, period := range failing {
		if i == 5 {
			break
		}
		labels = append(labels, period.label)
	}
	message := fmt.Sprintf("This assert directive failed in %d of %d periods: %s", len(failing), total, strings.Join(labels, ", "))
	if len(failing) > 5 {
		message = fmt.Sprintf("This assert directive failed in %d of %d periods: %s and %d more", len(failing), total, strings.Join(labels, ", "), len(failing)-5)
	}
	if noPostings {
		message += ". No postings matched in some failing periods."
	}
	return message
}

type assertPeriodEvaluation struct {
	matched bool
}

func evaluateAssertPeriods(periods []assertPeriod, query assertQuery, postings []assertPosting) []assertPeriodEvaluation {
	evaluations := make([]assertPeriodEvaluation, len(periods))
	if len(periods) == 0 {
		return evaluations
	}
	if !query.hasRowTerms() {
		cursor := 0
		for i, period := range periods {
			for cursor < len(postings) && postings[cursor].date.Before(period.span.start) {
				cursor++
			}
			matched := false
			for j := cursor; j < len(postings) && postings[j].date.Before(period.span.end); j++ {
				if query.matchesPosting(postings[j]) {
					matched = true
					break
				}
			}
			evaluations[i].matched = matched
		}
		return evaluations
	}

	balances := make(map[string]map[string]decimal.Decimal)
	balanceCursor, changeCursor := 0, 0
	for i, period := range periods {
		for balanceCursor < len(postings) && postings[balanceCursor].date.Before(period.span.end) {
			posting := postings[balanceCursor]
			if query.matchesAccount(posting) {
				account := foldAssertAccount(posting.account, query.depth)
				if balances[account] == nil {
					balances[account] = make(map[string]decimal.Decimal)
				}
				balances[account][posting.commodity] = balances[account][posting.commodity].Add(posting.quantity)
			}
			balanceCursor++
		}

		for changeCursor < len(postings) && postings[changeCursor].date.Before(period.span.start) {
			changeCursor++
		}
		changes := make(map[string]map[string]decimal.Decimal)
		nextCursor := changeCursor
		for nextCursor < len(postings) && postings[nextCursor].date.Before(period.span.end) {
			posting := postings[nextCursor]
			if query.matchesAccount(posting) {
				account := foldAssertAccount(posting.account, query.depth)
				if changes[account] == nil {
					changes[account] = make(map[string]decimal.Decimal)
				}
				changes[account][posting.commodity] = changes[account][posting.commodity].Add(posting.quantity)
			}
			nextCursor++
		}
		changeCursor = nextCursor

		accounts := make(map[string]bool)
		if query.balance != nil {
			for account := range balances {
				accounts[account] = true
			}
		}
		if query.change != nil {
			for account := range changes {
				accounts[account] = true
			}
		}
		for account := range accounts {
			row := assertRow{account: account, balances: balances[account], changes: changes[account]}
			if query.matchRow(row) {
				evaluations[i].matched = true
				break
			}
		}
	}
	return evaluations
}

type assertRow struct {
	account  string
	balances map[string]decimal.Decimal
	changes  map[string]decimal.Decimal
}

func foldAssertAccount(account string, depth *assertDepth) string {
	if depth == nil {
		return account
	}
	if depth.pattern != nil && !depth.pattern.MatchString(account) {
		return account
	}
	if depth.depth == 0 {
		return "..."
	}
	parts := strings.Split(account, ":")
	if len(parts) <= depth.depth {
		return account
	}
	return strings.Join(parts[:depth.depth], ":")
}

func (q assertQuery) matchesAccount(posting assertPosting) bool {
	if len(q.accounts) > 0 {
		matched := false
		for _, pattern := range q.accounts {
			if pattern.MatchString(posting.account) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(q.types) > 0 && !q.types[posting.accountTyp] {
		return false
	}
	if q.currency != "" && posting.commodity != q.currency {
		return false
	}
	return true
}

func (q assertQuery) matchesPosting(posting assertPosting) bool {
	if !q.matchesAccount(posting) {
		return false
	}
	if len(q.descs) > 0 {
		matched := false
		for _, pattern := range q.descs {
			if pattern.MatchString(posting.desc) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if q.amount != nil && !q.amount.matches(posting.commodity, posting.quantity) {
		return false
	}
	return true
}

func (q assertQuery) matchRow(row assertRow) bool {
	if q.change != nil {
		if !comparisonMatchesAny(q.change, row.changes) {
			return false
		}
	}
	if q.balance != nil {
		if !comparisonMatchesAny(q.balance, row.balances) {
			return false
		}
	}
	return true
}

func comparisonMatchesAny(comparison *assertComparison, amounts map[string]decimal.Decimal) bool {
	for commodity, quantity := range amounts {
		if comparison.matches(commodity, quantity) {
			return true
		}
	}
	return false
}

func (c assertComparison) matches(commodity string, quantity decimal.Decimal) bool {
	if c.commodity != "" && c.commodity != commodity {
		return false
	}
	result := compareDecimal(quantity, c.quantity, c.op)
	if c.negated {
		return !result
	}
	return result
}

func compareDecimal(left, right decimal.Decimal, op string) bool {
	switch op {
	case "<":
		return left.LessThan(right)
	case "<=":
		return left.LessThanOrEqual(right)
	case ">":
		return left.GreaterThan(right)
	case ">=":
		return left.GreaterThanOrEqual(right)
	default:
		return left.Equal(right)
	}
}

func parseAssertQuery(text string) (assertQuery, error) {
	query := assertQuery{types: make(map[AccountType]bool)}
	tokens, err := splitAssertQueryTokens(text)
	if err != nil {
		return query, err
	}
	negate := false
	for _, token := range tokens {
		if token == "or" || token == "|" {
			return query, fmt.Errorf("or queries are not supported in assert rules")
		}
		if token == "not" || token == "not:" {
			negate = !negate
			continue
		}
		if strings.HasPrefix(token, "not:") {
			negate = !negate
			token = strings.TrimPrefix(token, "not:")
		}
		key, value, hasKey := strings.Cut(token, ":")
		if !hasKey {
			pattern, err := accountRegex(token)
			if err != nil {
				return query, err
			}
			query.accounts = append(query.accounts, pattern)
			negate = false
			continue
		}
		value = unquoteAssertValue(value)
		switch key {
		case "acct", "account":
			pattern, err := accountRegex(value)
			if err != nil {
				return query, err
			}
			query.accounts = append(query.accounts, pattern)
		case "desc", "description", "payee":
			pattern, err := accountRegex(value)
			if err != nil {
				return query, err
			}
			query.descs = append(query.descs, pattern)
		case "type":
			if accountType, ok := assertTypeLetter(value); ok {
				query.types[accountType] = true
			} else {
				return query, fmt.Errorf("unknown account type %q", value)
			}
		case "cur", "currency":
			query.currency = value
		case "amt", "amount":
			comparison, err := parseAssertComparison(value)
			if err != nil {
				return query, err
			}
			comparison.negated = negate
			query.amount = &comparison
		case "change":
			comparison, err := parseAssertComparison(value)
			if err != nil {
				return query, err
			}
			comparison.negated = negate
			query.change = &comparison
		case "balance":
			comparison, err := parseAssertComparison(value)
			if err != nil {
				return query, err
			}
			comparison.negated = negate
			query.balance = &comparison
		case "date":
			span, err := parseAssertDatePrefix(value)
			if err != nil {
				return query, err
			}
			query.date = &span
		case "depth":
			depth, err := parseAssertDepth(value)
			if err != nil {
				return query, err
			}
			query.depth = &depth
		default:
			// A colon belongs to an account name unless the prefix is a known
			// query key.
			pattern, err := accountRegex(token)
			if err != nil {
				return query, err
			}
			query.accounts = append(query.accounts, pattern)
		}
		negate = false
	}
	if negate {
		return query, fmt.Errorf("not: needs a following query term")
	}
	return query, nil
}

func splitAssertQueryTokens(text string) ([]string, error) {
	var tokens []string
	var current strings.Builder
	quote := rune(0)
	escaped := false
	flush := func() {
		if current.Len() > 0 {
			tokens = append(tokens, current.String())
			current.Reset()
		}
	}
	for _, r := range text {
		if escaped {
			current.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
			continue
		}
		switch {
		case r == '\'' || r == '"':
			quote = r
		case unicode.IsSpace(r):
			flush()
		default:
			current.WriteRune(r)
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote")
	}
	flush()
	return tokens, nil
}

func unquoteAssertValue(value string) string {
	if len(value) >= 2 && (value[0] == '\'' && value[len(value)-1] == '\'' || value[0] == '"' && value[len(value)-1] == '"') {
		return value[1 : len(value)-1]
	}
	return value
}

func accountRegex(value string) (*regexp.Regexp, error) {
	pattern := value
	if pattern == "" {
		pattern = ".*"
	}
	return regexp.Compile(`(?i)` + pattern)
}

func assertTypeLetter(value string) (AccountType, bool) {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return AccountTypeUnknown, false
	}
	switch value[0] {
	case 'A':
		return AccountTypeAsset, true
	case 'C':
		return AccountTypeCash, true
	case 'L':
		return AccountTypeLiability, true
	case 'E':
		return AccountTypeEquity, true
	case 'R':
		return AccountTypeRevenue, true
	case 'X':
		return AccountTypeExpense, true
	case 'V':
		return AccountTypeConversion, true
	case 'G':
		return AccountTypeGain, true
	case 'U':
		return AccountTypeUnrealisedGain, true
	case 'I':
		return AccountTypeImbalance, true
	}
	return AccountTypeUnknown, false
}

func parseAssertComparison(value string) (assertComparison, error) {
	op := "="
	for _, candidate := range []string{"<=", ">=", "<", ">", "==", "="} {
		if strings.HasPrefix(value, candidate) {
			op = candidate
			value = strings.TrimSpace(strings.TrimPrefix(value, candidate))
			break
		}
	}
	amount, err := parser.ParseAmount(value, parser.AmountValidation{Target: target.V2})
	if err != nil {
		return assertComparison{}, err
	}
	return assertComparison{op: op, quantity: amount.Quantity, commodity: amount.Commodity.Symbol}, nil
}

func parseAssertDepth(value string) (assertDepth, error) {
	pattern := ""
	if index := strings.LastIndexByte(value, '='); index >= 0 {
		pattern = value[:index]
		value = value[index+1:]
	}
	depth, err := strconv.Atoi(value)
	if err != nil || depth < 0 {
		return assertDepth{}, fmt.Errorf("invalid depth %q", value)
	}
	result := assertDepth{depth: depth}
	if pattern != "" {
		result.pattern, err = accountRegex(pattern)
		if err != nil {
			return assertDepth{}, err
		}
	}
	return result, nil
}

func parseAssertSkips(skips []ast.AssertSkip, period assertPeriodExpression) ([]assertDateSpan, error) {
	var spans []assertDateSpan
	for _, skip := range skips {
		parsed, err := parseAssertPeriodExpression(skip.Period, nil)
		if err != nil {
			return nil, fmt.Errorf("could not parse this as a period: %s", skip.Period)
		}
		if !parsed.interval.empty() {
			return nil, fmt.Errorf("a skip period can't have a report interval")
		}
		if period.interval.empty() {
			return nil, fmt.Errorf("skip is only allowed when the assert directive has a period expression with a report interval")
		}
		spans = append(spans, assertDateSpan{start: parsed.start, end: parsed.end})
	}
	return spans, nil
}

func filterSkippedPeriods(periods []assertPeriod, skips []assertDateSpan, balanceOnly bool) []assertPeriod {
	filtered := periods[:0]
	for _, current := range periods {
		skipped := false
		for _, skip := range skips {
			if balanceOnly {
				lastDay := current.span.end.AddDate(0, 0, -1)
				if !lastDay.Before(skip.start) && lastDay.Before(skip.end) {
					skipped = true
					break
				}
				continue
			}
			if current.span.start.Before(skip.end) && skip.start.Before(current.span.end) {
				skipped = true
				break
			}
		}
		if !skipped {
			filtered = append(filtered, current)
		}
	}
	return filtered
}

type assertPeriodExpression struct {
	start    time.Time
	end      time.Time
	interval assertInterval
	explicit bool
}

func parseAssertPeriodExpression(text string, postings []assertPosting) (assertPeriodExpression, error) {
	var result assertPeriodExpression
	text = strings.TrimSpace(text)
	if text == "" {
		result.start, result.end = assertJournalSpan(postings)
		return result, nil
	}
	fields := strings.Fields(text)
	for i := 0; i < len(fields); i++ {
		field := strings.ToLower(fields[i])
		switch field {
		case "daily":
			result.interval = assertInterval{days: 1}
		case "weekly":
			result.interval = assertInterval{days: 7}
		case "monthly":
			result.interval = assertInterval{months: 1}
		case "quarterly":
			result.interval = assertInterval{months: 3}
		case "yearly", "annually":
			result.interval = assertInterval{years: 1}
		case "every":
			if i+2 >= len(fields) {
				return result, fmt.Errorf("incomplete every interval")
			}
			count, err := strconv.Atoi(fields[i+1])
			if err != nil || count <= 0 {
				return result, fmt.Errorf("invalid interval count %q", fields[i+1])
			}
			unit := strings.ToLower(fields[i+2])
			switch {
			case strings.HasPrefix(unit, "day"):
				result.interval = assertInterval{days: count}
			case strings.HasPrefix(unit, "week"):
				result.interval = assertInterval{days: count * 7}
			case strings.HasPrefix(unit, "month"):
				result.interval = assertInterval{months: count}
			case strings.HasPrefix(unit, "year"):
				result.interval = assertInterval{years: count}
			default:
				return result, fmt.Errorf("unknown interval unit %q", fields[i+2])
			}
			i += 2
		case "from":
			if i+1 >= len(fields) {
				return result, fmt.Errorf("from needs a date")
			}
			start, _, err := parseAssertDateSpan(fields[i+1])
			if err != nil {
				return result, err
			}
			result.start, result.explicit = start, true
			i++
		case "to":
			if i+1 >= len(fields) {
				return result, fmt.Errorf("to needs a date")
			}
			_, end, err := parseAssertDateSpan(fields[i+1])
			if err != nil {
				return result, err
			}
			result.end, result.explicit = end, true
			i++
		case "in":
			if i+1 >= len(fields) {
				return result, fmt.Errorf("in needs a date")
			}
			start, end, err := parseAssertDateSpan(fields[i+1])
			if err != nil {
				return result, err
			}
			result.start, result.end, result.explicit = start, end, true
			i++
		default:
			start, end, err := parseAssertDateSpan(fields[i])
			if err != nil {
				return result, err
			}
			result.start, result.end, result.explicit = start, end, true
		}
	}
	journalStart, journalEnd := assertJournalSpan(postings)
	if result.start.IsZero() {
		result.start = journalStart
	}
	if result.end.IsZero() {
		result.end = journalEnd
	}
	if result.start.IsZero() || result.end.IsZero() || !result.start.Before(result.end) {
		return result, fmt.Errorf("empty period %q", text)
	}
	return result, nil
}

func parseAssertDatePrefix(value string) (assertDateSpan, error) {
	start, end, err := parseAssertDateSpan(value)
	if err != nil {
		return assertDateSpan{}, err
	}
	return assertDateSpan{start: start, end: end}, nil
}

func parseAssertDateSpan(value string) (time.Time, time.Time, error) {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "..") {
		parts := strings.SplitN(value, "..", 2)
		start, _, err := parseAssertDateSpan(parts[0])
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		_, end, err := parseAssertDateSpan(parts[1])
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		return start, end, nil
	}
	open := strings.HasSuffix(value, "-") && !strings.HasSuffix(value, "--")
	if open {
		value = strings.TrimSuffix(value, "-")
	}
	var start time.Time
	var err error
	switch len(value) {
	case 4:
		start, err = time.Parse("2006", value)
		if err == nil {
			if open {
				return start, time.Time{}, nil
			}
			return start, start.AddDate(1, 0, 0), nil
		}
	case 7:
		start, err = time.Parse("2006-01", value)
		if err == nil {
			if open {
				return start, time.Time{}, nil
			}
			return start, start.AddDate(0, 1, 0), nil
		}
	case 10:
		start, err = time.Parse("2006-01-02", value)
		if err == nil {
			return start, start.AddDate(0, 0, 1), nil
		}
	}
	return time.Time{}, time.Time{}, fmt.Errorf("invalid date %q", value)
}

func assertJournalSpan(postings []assertPosting) (time.Time, time.Time) {
	if len(postings) == 0 {
		return time.Time{}, time.Time{}
	}
	start, end := postings[0].date, postings[0].date
	for _, posting := range postings[1:] {
		if posting.date.Before(start) {
			start = posting.date
		}
		if posting.date.After(end) {
			end = posting.date
		}
	}
	return start, end.AddDate(0, 0, 1)
}

func buildAssertPeriods(period assertPeriodExpression, postings []assertPosting) []assertPeriod {
	if period.interval.empty() {
		if period.start.IsZero() {
			return nil
		}
		return []assertPeriod{{span: assertDateSpan{start: period.start, end: period.end}}}
	}
	start := alignAssertPeriod(period.start, period.interval)
	end := period.end
	if end.IsZero() {
		_, end = assertJournalSpan(postings)
	}
	var periods []assertPeriod
	for start.Before(end) {
		next := addAssertInterval(start, period.interval)
		periods = append(periods, assertPeriod{span: assertDateSpan{start: start, end: next}, label: assertPeriodLabel(start, period.interval)})
		start = next
	}
	return periods
}

func alignAssertPeriod(start time.Time, interval assertInterval) time.Time {
	switch {
	case interval.years > 0:
		return time.Date(start.Year(), 1, 1, 0, 0, 0, 0, start.Location())
	case interval.months > 0:
		return time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, start.Location())
	case interval.days == 7:
		offset := (int(start.Weekday()) + 6) % 7
		return start.AddDate(0, 0, -offset)
	default:
		return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	}
}

func addAssertInterval(start time.Time, interval assertInterval) time.Time {
	return start.AddDate(interval.years, interval.months, interval.days)
}

func assertPeriodLabel(start time.Time, interval assertInterval) string {
	switch {
	case interval.years > 0:
		return start.Format("2006")
	case interval.months > 0:
		return start.Format("2006-01")
	default:
		return start.Format("2006-01-02")
	}
}

func timeFromASTDate(date ast.Date) time.Time {
	year := date.Year
	if date.YearDigits != "" {
		year = date.CalendarYear()
	}
	return time.Date(year, time.Month(date.Month), date.Day, 0, 0, 0, 0, time.UTC)
}
