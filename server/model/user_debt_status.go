package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// IsDebtSuspendedCommonUser returns true strictly for standard customer accounts
// whose disabled status was set by automatic balance-ledger overdraft protection.
// Explicitly admin-disabled accounts (DebtSuspended == false) and all staff/admin
// roles never match.
func (user *User) IsDebtSuspendedCommonUser() bool {
	return user != nil &&
		user.Role == common.RoleCommonUser &&
		user.Status == common.UserStatusDisabled &&
		user.DebtSuspended
}

// CanAccessConsoleSelfService reports whether the user may sign into and use
// self-service console endpoints (viewing balance/bills and topping up).
// Model relay endpoints remain blocked whenever Status != UserStatusEnabled.
func (user *User) CanAccessConsoleSelfService() bool {
	if user == nil {
		return false
	}
	return user.Status == common.UserStatusEnabled || user.IsDebtSuspendedCommonUser()
}

// FormatOverdraftUnits converts a negative internal quota balance into a clean
// positive U string (2 to 6 fractional digits, e.g. -327003 -> "0.654006").
func FormatOverdraftUnits(quota int) string {
	if quota >= 0 {
		return "0.00"
	}
	unit := common.QuotaPerUnit
	if unit <= 0 {
		unit = 500_000
	}
	overdraft := decimal.NewFromInt(int64(-quota)).Div(decimal.NewFromFloat(unit)).Round(6)
	raw := overdraft.StringFixed(6)
	trimmed := strings.TrimRight(raw, "0")
	if dot := strings.IndexByte(trimmed, '.'); dot >= 0 {
		fracLen := len(trimmed) - dot - 1
		for fracLen < 2 {
			trimmed += "0"
			fracLen++
		}
	} else {
		trimmed += ".00"
	}
	return trimmed
}
