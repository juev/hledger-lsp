package analyzer

import (
	"sort"
	"strings"

	"github.com/juev/hledger-lsp/internal/ast"
	"github.com/juev/hledger-lsp/internal/include"
)

// AccountType is the semantic type hledger assigns to an account.
type AccountType uint8

const (
	AccountTypeUnknown AccountType = iota
	AccountTypeAsset
	AccountTypeCash
	AccountTypeLiability
	AccountTypeEquity
	AccountTypeRevenue
	AccountTypeExpense
	AccountTypeConversion
	AccountTypeGain
	AccountTypeUnrealisedGain
	AccountTypeImbalance
)

// AccountTypes resolves declared and inherited account types for one include
// tree. Declaration order is retained for choosing a generated gain account.
type AccountTypes struct {
	declared map[string]AccountType
	order    []string
}

// NewAccountTypes reads account directives in textual-include order.
func NewAccountTypes(resolved *include.ResolvedJournal) *AccountTypes {
	types := &AccountTypes{declared: make(map[string]AccountType)}
	if resolved == nil {
		return types
	}
	for _, sourced := range resolved.DirectivesWithSource() {
		directive, ok := sourced.Directive.(ast.AccountDirective)
		if !ok {
			continue
		}
		name := directive.Account.GetResolvedName()
		if name == "" {
			continue
		}
		types.order = append(types.order, name)
		if accountType, ok := declaredAccountType(directive); ok {
			types.declared[name] = accountType
		}
	}
	return types
}

func declaredAccountType(directive ast.AccountDirective) (AccountType, bool) {
	for _, tag := range directive.Tags {
		if tag.Name == "type" {
			if accountType, ok := accountTypeFromName(tag.Value); ok {
				return accountType, true
			}
		}
	}
	if value, ok := directive.Subdirs["type"]; ok {
		return accountTypeFromName(value)
	}
	return AccountTypeUnknown, false
}

func accountTypeFromName(value string) (AccountType, bool) {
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

// Type resolves an account in hledger's order: its own declaration, the
// nearest declared ancestor, inference from its name, then the nearest inferred
// ancestor.
func (a *AccountTypes) Type(account string) AccountType {
	if account == "" {
		return AccountTypeUnknown
	}
	if accountType := a.declared[account]; accountType != AccountTypeUnknown {
		return accountType
	}
	if accountType := a.nearestDeclaredParent(account); accountType != AccountTypeUnknown {
		return accountType
	}
	if accountType := inferredAccountType(account); accountType != AccountTypeUnknown {
		return accountType
	}
	for parent := parentAccount(account); parent != ""; parent = parentAccount(parent) {
		if accountType := inferredAccountType(parent); accountType != AccountTypeUnknown {
			return accountType
		}
	}
	return AccountTypeUnknown
}

func (a *AccountTypes) nearestDeclaredParent(account string) AccountType {
	for parent := parentAccount(account); parent != ""; parent = parentAccount(parent) {
		if accountType := a.declared[parent]; accountType != AccountTypeUnknown {
			return accountType
		}
	}
	return AccountTypeUnknown
}

func inferredAccountType(account string) AccountType {
	lower := strings.ToLower(account)
	leaf := lower
	if index := strings.LastIndexByte(lower, ':'); index >= 0 {
		leaf = lower[index+1:]
	}
	switch {
	case strings.Contains(leaf, "unrealised-gain"), strings.Contains(leaf, "unrealized-gain"):
		return AccountTypeUnrealisedGain
	case strings.Contains(leaf, "gain"):
		return AccountTypeGain
	case strings.Contains(leaf, "imbalance"):
		return AccountTypeImbalance
	}
	root := lower
	if index := strings.IndexByte(root, ':'); index >= 0 {
		root = root[:index]
	}
	switch root {
	case "asset", "assets":
		return AccountTypeAsset
	case "cash":
		return AccountTypeCash
	case "liability", "liabilities":
		return AccountTypeLiability
	case "equity":
		return AccountTypeEquity
	case "revenue", "revenues", "income":
		return AccountTypeRevenue
	case "expense", "expenses":
		return AccountTypeExpense
	case "conversion":
		return AccountTypeConversion
	}
	return AccountTypeUnknown
}

func parentAccount(account string) string {
	if index := strings.LastIndexByte(account, ':'); index >= 0 {
		return account[:index]
	}
	return ""
}

// GainAccount chooses the account for an inferred gain posting: the first
// explicitly declared Gain account, then the alphabetically first inferred Gain
// account, then hledger's revenues:gain fallback.
func (a *AccountTypes) GainAccount(accounts []string) string {
	for _, name := range a.order {
		if a.declared[name] == AccountTypeGain {
			return name
		}
	}
	candidates := make([]string, 0)
	for _, name := range accounts {
		if a.Type(name) == AccountTypeGain {
			candidates = append(candidates, name)
		}
	}
	sort.Strings(candidates)
	if len(candidates) > 0 {
		return candidates[0]
	}
	return "revenues:gain"
}

// LotDirection is the sign lot quantities use in an account. Asset and cash
// accounts hold long lots; liability accounts hold short positions.
type LotDirection int8

const (
	LotDirectionNone LotDirection = iota
	LotDirectionLong
	LotDirectionShort
)

func (a *AccountTypes) LotDirection(account string) LotDirection {
	switch a.Type(account) {
	case AccountTypeAsset, AccountTypeCash:
		return LotDirectionLong
	case AccountTypeLiability:
		return LotDirectionShort
	}
	return LotDirectionNone
}
