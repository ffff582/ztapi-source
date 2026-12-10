package model

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

const fictionalAdminFundingCorpus = `{"version":1,"accounts":[{"user_id":90001,"username":"FixtureCustomer","net_micro_u":12000002,"ledger_ids":[91001,91002,91003]}]}`

func installFictitiousAdminFundingCorpus(t *testing.T) string {
	t.Helper()
	previous := adminOfflineFunding.Load()
	t.Cleanup(func() { adminOfflineFunding.Store(previous) })
	path := filepath.Join(t.TempDir(), "offline-funding.json")
	require.NoError(t, os.WriteFile(path, []byte(fictionalAdminFundingCorpus), 0o600))
	t.Setenv(AdminOfflineFundingFileEnv, path)
	require.NoError(t, InitAdminOfflineFunding())
	return path
}

func TestAdminFundingDefaultsAndLegacyCorpus(t *testing.T) {
	installFictitiousAdminFundingCorpus(t)
	amount, ok := LegacyAdminOfflineFunding(90001, "FixtureCustomer")
	require.True(t, ok)
	require.EqualValues(t, 12_000_002, amount)
	_, ok = LegacyAdminOfflineFunding(90002, "FixtureCustomer")
	require.False(t, ok)
	require.Equal(t, FundingOfflinePaid, ResolveAdminFundingTag(90001, "FixtureCustomer", "", 1, ""))
	require.Equal(t, FundingUnclassified, ResolveAdminFundingTag(90001, "fixturecustomer", "", 1, ""))
	for _, username := range []string{"QA21", "rc7", "macqa9", "e2e", "usdte2e", "agy", "p1_x", "p5_x", "s1_x", "v9_x", "emb_x", "es_x", "d2real", "uiflow", "journey_peer_x", "gq_x", "ztapi-diag-x", "ztprobe"} {
		require.Equal(t, FundingInternalTest, ResolveAdminFundingTag(1, username, "", 1, ""), username)
	}
	require.Equal(t, FundingInternalTest, ResolveAdminFundingTag(1, "customer", "accept", 1, ""))
	for _, note := range []string{"accepted payment", "not accept", "accept later", " accept", "acceptance"} {
		require.Equal(t, FundingUnclassified, ResolveAdminFundingTag(1, "acceptcustomer", note, 1, ""))
	}
	require.Equal(t, FundingUnclassified, ResolveAdminFundingTag(1, "p1xcustomer", "", 1, ""))
	require.Equal(t, FundingInternalTest, ResolveAdminFundingTag(1, "Qa123", "", 1, FundingOfflinePaid))
	require.Equal(t, FundingInternalTest, ResolveAdminFundingTag(1, "customer", "accept", 1, FundingOfflinePaid))
	require.Equal(t, FundingInternalTest, ResolveAdminFundingTag(107, "customer", "", 1, ""))
	require.Equal(t, FundingFreeGrant, ResolveAdminFundingTag(107, "customer", "", 1, FundingFreeGrant))
	require.Equal(t, FundingFreeGrant, ResolveAdminFundingTag(107, "QA21", "accept", 1, FundingFreeGrant))
	require.Equal(t, FundingInternalTest, ResolveAdminFundingTag(107, "customer", "", 11, FundingFreeGrant))
}

func TestAdminFundingLegacyLedgerNeedsCompleteSignedNet(t *testing.T) {
	installFictitiousAdminFundingCorpus(t)
	entries := []BalanceLedger{
		{ID: 91001, UserID: 90001, Delta: 4_000_000, SourceType: BalanceLedgerSourceAdmin},
		{ID: 91002, UserID: 90001, Delta: 3_000_000, SourceType: BalanceLedgerSourceAdmin},
		{ID: 91003, UserID: 90001, Delta: -999_999, SourceType: BalanceLedgerSourceAdmin},
		{ID: 91004, UserID: 90001, Delta: 1_000_000, SourceType: BalanceLedgerSourceAdmin},
	}
	ids, err := VerifiedLegacyAdminOfflineLedgerIDs(90001, "FixtureCustomer", entries)
	require.NoError(t, err)
	require.Equal(t, []int{91001, 91002, 91003}, ids)
	ids, err = VerifiedLegacyAdminOfflineLedgerIDs(90001, "fixturecustomer", entries)
	require.NoError(t, err)
	require.Empty(t, ids)
	_, err = VerifiedLegacyAdminOfflineLedgerIDs(90001, "FixtureCustomer", entries[1:])
	require.ErrorContains(t, err, "missing")
	_, err = VerifiedLegacyAdminOfflineLedgerIDs(90001, "FixtureCustomer", append(entries, entries[0]))
	require.ErrorContains(t, err, "invalid")
	entries[0].Delta++
	_, err = VerifiedLegacyAdminOfflineLedgerIDs(90001, "FixtureCustomer", entries)
	require.ErrorContains(t, err, "amount mismatch")
	entries[0].UserID++
	_, err = VerifiedLegacyAdminOfflineLedgerIDs(90001, "FixtureCustomer", entries)
	require.ErrorContains(t, err, "invalid")
	entries[0].UserID--
	entries[0].SourceType = BalanceLedgerSourceUsageSettlement
	_, err = VerifiedLegacyAdminOfflineLedgerIDs(90001, "FixtureCustomer", entries)
	require.ErrorContains(t, err, "invalid")
}

func TestAdminFundingRuntimeCorpusRejectsInvalidConfiguredFiles(t *testing.T) {
	path := installFictitiousAdminFundingCorpus(t)
	for _, contents := range []string{
		`{"version":1,"accounts":null}`,
		`{"version":2,"accounts":[]}`,
		`{"version":1,"version":1,"accounts":[]}`,
		`{"Version":1,"accounts":[]}`,
		`{"version":1,"accounts":[]} {}`,
		`{"version":1,"accounts":[{"user_id":90001,"username":"FixtureCustomer","net_micro_u":12,"ledger_ids":[91001,91001]}]}`,
		`{"version":1,"accounts":[{"user_id":90001,"Username":"FixtureCustomer","net_micro_u":12,"ledger_ids":[91001]}]}`,
		`{"version":1,"accounts":[{"user_id":90001,"username":"FixtureCustomer","net_micro_u":13,"ledger_ids":[91001]}]}`,
		`{"version":1,"accounts":[{"user_id":90001,"username":"FixtureCustomer","net_micro_u":12,"ledger_ids":[91001]},{"user_id":90002,"username":"FixtureOther","net_micro_u":14,"ledger_ids":[91001]}]}`,
	} {
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
		require.ErrorContains(t, InitAdminOfflineFunding(), AdminOfflineFundingFileEnv, contents)
		_, ok := LegacyAdminOfflineFunding(90001, "FixtureCustomer")
		require.False(t, ok)
	}
	require.NoError(t, os.WriteFile(path, []byte(fictionalAdminFundingCorpus), 0o600))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Chmod(path, 0o644))
		require.ErrorContains(t, InitAdminOfflineFunding(), "group or other access")
	}
	t.Setenv(AdminOfflineFundingFileEnv, "relative.json")
	require.ErrorContains(t, InitDB(), "absolute")
	t.Setenv(AdminOfflineFundingFileEnv, filepath.Join(t.TempDir(), "missing.json"))
	require.Error(t, InitAdminOfflineFunding())
	require.NoError(t, os.Unsetenv(AdminOfflineFundingFileEnv))
	require.NoError(t, InitAdminOfflineFunding())
	_, ok := LegacyAdminOfflineFunding(90001, "FixtureCustomer")
	require.False(t, ok)
}

func TestAdminFundingProjectionMatchesResolver(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	require.NoError(t, MigrateAdminFunding(db))
	installFictitiousAdminFundingCorpus(t)
	for i, row := range []struct {
		id               int
		username, marker string
		role             int
		tag              FundingClass
	}{
		{90001, "FixtureCustomer", "", 1, ""},
		{90002, "fixturecustomer", "", 1, ""},
		{90003, "FixtureMarked", "accept", 1, FundingOfflinePaid},
		{90004, "FixtureSubstring", "accepted payment", 1, FundingOfflinePaid},
		{90005, "P1_Fixture", "", 1, FundingOfflinePaid},
		{90006, "P1xFixture", "", 1, FundingFreeGrant},
		{90007, "U\u0130FLOW_fixture", "", 1, FundingOfflinePaid},
		{90008, "FixtureStaff", "", 11, FundingOfflinePaid},
		{107, "QA_fixture", "accept", 1, FundingFreeGrant},
	} {
		require.NoError(t, db.Create(&User{Id: row.id, Username: row.username, Role: row.role, AffCode: fmt.Sprintf("fixture-%d", i)}).Error)
		if row.tag != "" {
			require.NoError(t, db.Create(&AdminFundingTag{UserID: row.id, FundingTag: row.tag}).Error)
		}
		if row.marker != "" {
			require.NoError(t, db.Create(&BalanceLedger{UserID: row.id, SourceType: BalanceLedgerSourceAdmin, Reason: row.marker, IdempotencyKey: fmt.Sprintf("fixture-%d", i)}).Error)
		}
		query, expression, args := AdminFundingTagProjection(db.Model(&User{}))
		var got string
		require.NoError(t, query.Select(expression, args...).Where("users.id = ?", row.id).Scan(&got).Error)
		require.Equal(t, string(ResolveAdminFundingTag(row.id, row.username, row.marker, row.role, row.tag)), got, row.username)
	}
}

func TestAdminFundingAdjustmentIsAtomicAndReplayDoesNotRewrite(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	require.NoError(t, MigrateAdminFunding(db))
	operator := createBalanceLedgerTestUser(t, db, "operator", 1)
	operator.Role = common.RoleAdminUser
	require.NoError(t, db.Model(&User{}).Where("id = ?", operator.Id).Update("role", operator.Role).Error)
	user := createBalanceLedgerTestUser(t, db, "customer", 100)
	legacy := BalanceAdjustment{UserID: user.Id, OperatorID: operator.Id, Delta: 10, Reason: "legacy", IdempotencyKey: "legacy"}
	old, _, err := AdjustUserBalance(legacy)
	require.NoError(t, err)
	legacy.FundingClass = FundingOfflinePaid
	_, _, err = AdjustAdminUserBalance(legacy, operator.Role)
	require.ErrorIs(t, err, ErrBalanceLedgerIdempotencyConflict)
	legacy.FundingClass = ""
	entry, applied, err := AdjustAdminUserBalance(legacy, operator.Role)
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, old.ID, entry.ID)
	require.Equal(t, FundingUnclassified, entry.FundingClass)
	var count int64
	require.NoError(t, db.Model(&AdminAdjustmentFunding{}).Count(&count).Error)
	require.Zero(t, count)

	adjustment := BalanceAdjustment{UserID: user.Id, OperatorID: operator.Id, Delta: 20, Reason: "manual", IdempotencyKey: "new", FundingClass: FundingFreeGrant}
	require.NoError(t, db.Exec(`CREATE TRIGGER funding_write_failure BEFORE INSERT ON admin_adjustment_fundings BEGIN SELECT RAISE(ABORT, 'funding write failed'); END`).Error)
	_, _, err = AdjustAdminUserBalance(adjustment, operator.Role)
	require.ErrorContains(t, err, "funding write failed")
	require.NoError(t, db.First(&user, user.Id).Error)
	require.Equal(t, 110, user.Quota)
	require.NoError(t, db.Model(&BalanceLedger{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, db.Exec("DROP TRIGGER funding_write_failure").Error)
	entry, applied, err = AdjustAdminUserBalance(adjustment, operator.Role)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, FundingFreeGrant, entry.FundingClass)
	require.EqualValues(t, 130, entry.BalanceAfter)

	tag, err := SetAdminUserFundingTag(user.Id, operator.Id, operator.Role, FundingInternalTest, "changed later")
	require.NoError(t, err)
	require.Equal(t, FundingInternalTest, tag)
	retry, applied, err := AdjustAdminUserBalance(adjustment, operator.Role)
	require.NoError(t, err)
	require.False(t, applied)
	require.Equal(t, entry, retry)
	adjustment.FundingClass = FundingOfflinePaid
	_, _, err = AdjustAdminUserBalance(adjustment, operator.Role)
	require.ErrorIs(t, err, ErrBalanceLedgerIdempotencyConflict)
	var audit AdminFundingTagAudit
	require.NoError(t, db.Take(&audit).Error)
	require.Equal(t, FundingUnclassified, audit.PreviousFundingTag)
	require.Equal(t, FundingInternalTest, audit.FundingTag)
	require.Equal(t, "changed later", audit.Reason)
	require.Equal(t, operator.Id, audit.OperatorID)
	require.NoError(t, MigrateAdminFunding(db))
	require.NoError(t, db.Model(&AdminAdjustmentFunding{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestAdminFundingTagAuditFailureRollsBackAndPermissionsFailClosed(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	require.NoError(t, MigrateAdminFunding(db))
	for _, user := range []User{
		{Id: 1, Username: "admin", Role: common.RoleAdminUser},
		{Id: 2, Username: "root", Role: common.RoleRootUser},
		{Id: 107, Username: "customer", Role: common.RoleCommonUser},
	} {
		user.AffCode = fmt.Sprintf("funding%d", user.Id)
		require.NoError(t, db.Create(&user).Error)
	}
	_, err := SetAdminUserFundingTag(107, 1, common.RoleRootUser, FundingOfflinePaid, "stale actor role")
	require.ErrorIs(t, err, ErrAdminUserForbidden)
	_, err = SetAdminUserFundingTag(2, 1, common.RoleAdminUser, FundingInternalTest, "privileged target")
	require.ErrorIs(t, err, ErrAdminUserForbidden)
	_, err = SetAdminUserFundingTag(1, 2, common.RoleRootUser, FundingOfflinePaid, "internal must be enforced")
	require.ErrorIs(t, err, ErrAdminFundingInternalOnly)
	adjustment := BalanceAdjustment{UserID: 1, OperatorID: 2, Delta: 1, Reason: "staff grant", IdempotencyKey: "staff-grant", FundingClass: FundingOfflinePaid}
	_, _, err = AdjustAdminUserBalance(adjustment, common.RoleRootUser)
	require.ErrorIs(t, err, ErrAdminFundingInternalOnly)
	adjustment.FundingClass = ""
	entry, applied, err := AdjustAdminUserBalance(adjustment, common.RoleRootUser)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, FundingInternalTest, entry.FundingClass)
	tag, err := SetAdminUserFundingTag(107, 1, common.RoleAdminUser, FundingFreeGrant, "explicit override")
	require.NoError(t, err)
	require.Equal(t, FundingFreeGrant, tag)
	require.NoError(t, db.Exec(`CREATE TRIGGER funding_audit_failure BEFORE INSERT ON admin_funding_tag_audits BEGIN SELECT RAISE(ABORT, 'audit write failed'); END`).Error)
	_, err = SetAdminUserFundingTag(107, 1, common.RoleAdminUser, FundingOfflinePaid, "must roll back")
	require.ErrorContains(t, err, "audit write failed")
	var saved AdminFundingTag
	require.NoError(t, db.First(&saved, "user_id = ?", 107).Error)
	require.Equal(t, FundingFreeGrant, saved.FundingTag)
}
