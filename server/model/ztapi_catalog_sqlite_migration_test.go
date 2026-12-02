package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestZTAPISQLiteGatewayRepeatMigrationPreservesPublication(t *testing.T) {
	for _, migration := range []struct {
		name string
		run  func() error
	}{
		{"normal", migrateDB},
		{"fast", migrateDBFast},
	} {
		t.Run(migration.name, func(t *testing.T) {
			db := setupBalanceLedgerTestDB(t)
			db.Logger = logger.Default.LogMode(logger.Silent)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			require.NoError(t, migration.run())

			config := ZTAPIModelConfig{SourceModel: "repeat-migration-model", InputCostPerMillion: 0.12345678}
			require.NoError(t, db.Create(&config).Error)
			snapshot := ZTAPIModelPublicationSnapshot{
				ModelConfigID: config.ID, ModelVersion: 1, SourceModel: config.SourceModel,
				InputPricePerMillion: 0.98765432, OutputPricePerMillion: 0.00000001,
			}
			require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(&snapshot).Error)
			require.NoError(t, db.Exec(`ALTER TABLE ztapi_model_publication_snapshots DROP COLUMN image_sale_contract_json`).Error)
			const versionIndex = "idx_ztapi_model_publication_snapshots_model_version"
			require.NoError(t, db.Migrator().DropIndex(&ZTAPIModelPublicationSnapshot{}, versionIndex))

			require.NoError(t, db.Exec(`CREATE TRIGGER publication_no_update BEFORE UPDATE ON ztapi_model_publication_snapshots BEGIN SELECT RAISE(ABORT, 'publication update blocked'); END`).Error)
			require.NoError(t, db.Exec(`CREATE TRIGGER publication_no_delete BEFORE DELETE ON ztapi_model_publication_snapshots BEGIN SELECT RAISE(ABORT, 'publication delete blocked'); END`).Error)

			require.NoError(t, migration.run(), "repeat gateway migration")
			require.True(t, db.Migrator().HasColumn(&ZTAPIModelPublicationSnapshot{}, "ImageSaleContractJSON"))
			require.True(t, db.Migrator().HasIndex(&ZTAPIModelPublicationSnapshot{}, versionIndex))

			var storedConfig ZTAPIModelConfig
			var storedSnapshot ZTAPIModelPublicationSnapshot
			require.NoError(t, db.First(&storedConfig, config.ID).Error)
			require.NoError(t, db.First(&storedSnapshot, snapshot.ID).Error)
			require.Equal(t, config.InputCostPerMillion, storedConfig.InputCostPerMillion)
			require.Equal(t, snapshot.InputPricePerMillion, storedSnapshot.InputPricePerMillion)
			require.Equal(t, snapshot.OutputPricePerMillion, storedSnapshot.OutputPricePerMillion)
			var column struct {
				Type         string
				DefaultValue string
			}
			require.NoError(t, db.Raw(`SELECT type, dflt_value AS default_value FROM pragma_table_info('ztapi_model_publication_snapshots') WHERE name = 'input_price_per_million'`).Scan(&column).Error)
			require.Equal(t, "decimal(20,8)", column.Type)
			require.Equal(t, "0.000000", column.DefaultValue)
			require.ErrorContains(t, db.Exec(`UPDATE ztapi_model_publication_snapshots SET input_price_per_million = 0 WHERE id = ?`, snapshot.ID).Error, "publication update blocked")
			require.ErrorContains(t, db.Exec(`DELETE FROM ztapi_model_publication_snapshots WHERE id = ?`, snapshot.ID).Error, "publication delete blocked")
		})
	}
}
