package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func TestFormatOverdraftUnits(t *testing.T) {
	orig := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = orig })

	cases := []struct {
		quota int
		want  string
	}{
		{-327003, "0.654006"},
		{-500000, "1.00"},
		{-400, "0.0008"},
		{-1, "0.000002"},
		{0, "0.00"},
		{500000, "0.00"},
	}
	for _, tc := range cases {
		if got := FormatOverdraftUnits(tc.quota); got != tc.want {
			t.Fatalf("FormatOverdraftUnits(%d) = %q, want %q", tc.quota, got, tc.want)
		}
	}
}

func TestDebtSuspendedConsoleSelfServiceBoundaries(t *testing.T) {
	commonDebtUser := &User{
		Role:          common.RoleCommonUser,
		Status:        common.UserStatusDisabled,
		DebtSuspended: true,
	}
	if !commonDebtUser.IsDebtSuspendedCommonUser() || !commonDebtUser.CanAccessConsoleSelfService() {
		t.Fatal("expected debt-suspended common user to access console self-service")
	}

	adminBannedUser := &User{
		Role:          common.RoleCommonUser,
		Status:        common.UserStatusDisabled,
		DebtSuspended: false,
	}
	if adminBannedUser.IsDebtSuspendedCommonUser() || adminBannedUser.CanAccessConsoleSelfService() {
		t.Fatal("explicitly banned common user must not access console self-service")
	}

	for _, staffRole := range []int{
		common.RoleSupportUser,
		common.RoleFinanceUser,
		common.RoleAdminUser,
		common.RoleRootUser,
	} {
		staff := &User{
			Role:          staffRole,
			Status:        common.UserStatusDisabled,
			DebtSuspended: true,
		}
		if staff.IsDebtSuspendedCommonUser() || staff.CanAccessConsoleSelfService() {
			t.Fatalf("disabled staff role %d must never bypass UserStatusEnabled", staffRole)
		}
	}
}
