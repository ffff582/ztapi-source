package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestZTAPIStartupDBMigrationOptOutPreservesMaster(t *testing.T) {
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "local")
	installFictitiousAdminFundingCorpus(t)
	t.Setenv("ZTAPI_SKIP_STARTUP_DB_MIGRATIONS", "true")
	oldDB, oldLogDB := DB, LOG_DB
	oldMaster, oldPath, oldType := common.IsMasterNode, common.SQLitePath, common.LogSqlType
	oldSQLite, oldMySQL, oldPG := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	oldGuard := ZTAPIReferralBindingAdmissionGuard
	t.Cleanup(func() {
		DB, LOG_DB, ZTAPIReferralBindingAdmissionGuard = oldDB, oldLogDB, oldGuard
		common.IsMasterNode, common.SQLitePath, common.LogSqlType = oldMaster, oldPath, oldType
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = oldSQLite, oldMySQL, oldPG
		initCol()
	})
	common.IsMasterNode = true
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = true, false, false
	common.SQLitePath = "file:ztapi_no_startup_migration_main?mode=memory&cache=shared"
	require.NoError(t, InitDB())
	_, fundingLoaded := LegacyAdminOfflineFunding(90001, "FixtureCustomer")
	require.True(t, fundingLoaded)
	sqlDB, err := DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.False(t, DB.Migrator().HasTable(&ZTAPIModelPublicationSnapshot{}))

	common.SQLitePath = "file:ztapi_no_startup_migration_log?mode=memory&cache=shared"
	require.NoError(t, InitLogDB())
	sqlLogDB, err := LOG_DB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlLogDB.Close()) })
	require.False(t, LOG_DB.Migrator().HasTable(&Log{}))
	require.True(t, common.IsMasterNode)
}
