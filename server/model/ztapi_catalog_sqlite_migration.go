package model

import (
	"database/sql"
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func ztapiGatewayMigrationDB(db *gorm.DB) *gorm.DB {
	if db.Dialector.Name() != "sqlite" {
		return db
	}
	// A session owns its config, so the live DB keeps its original dialector.
	tx := db.Session(&gorm.Session{NewDB: true})
	tx.Dialector = ztapiSQLiteMigrationDialector{db.Dialector}
	return tx
}

type ztapiSQLiteMigrationDialector struct{ gorm.Dialector }

func (d ztapiSQLiteMigrationDialector) Migrator(db *gorm.DB) gorm.Migrator {
	return ztapiSQLiteMigrationMigrator{Migrator: d.Dialector.Migrator(db), db: db}
}

type ztapiSQLiteMigrationMigrator struct {
	gorm.Migrator
	db *gorm.DB
}

func (m ztapiSQLiteMigrationMigrator) ColumnTypes(model any) ([]gorm.ColumnType, error) {
	columns, err := m.Migrator.ColumnTypes(model)
	if err != nil {
		return nil, err
	}
	switch model.(type) {
	case *ZTAPIModelConfig, *ZTAPIModelPublicationSnapshot:
	default:
		return columns, nil
	}

	stmt := &gorm.Statement{DB: m.db}
	if err := stmt.Parse(model); err != nil {
		return nil, err
	}
	// The driver reads DECIMAL precision as a length, and GORM compares numeric
	// defaults as text. Both can trigger a table rebuild on an unchanged column;
	// the driver's ALTER regex then splits the declaration at the scale comma.
	var declared []struct {
		Name         string
		Type         string
		DefaultValue sql.NullString
	}
	if err := m.db.Raw(`SELECT name, type, dflt_value AS default_value FROM pragma_table_info(?)`, stmt.Table).Scan(&declared).Error; err != nil {
		return nil, err
	}
	for _, column := range declared {
		field := stmt.Schema.FieldsByDBName[column.Name]
		declaredType := strings.Join(strings.Fields(column.Type), "")
		if field == nil || field.GORMDataType != schema.Float || !strings.HasPrefix(string(field.DataType), "decimal(") ||
			!strings.EqualFold(declaredType, string(field.DataType)) {
			continue
		}
		for i, original := range columns {
			if original.Name() != column.Name {
				continue
			}
			value := column.DefaultValue
			if value.Valid && field.HasDefaultValue {
				actual, actualErr := decimal.NewFromString(value.String)
				expected, expectedErr := decimal.NewFromString(field.DefaultValue)
				if actualErr == nil && expectedErr == nil && actual.Equal(expected) {
					value.String = field.DefaultValue
				}
			}
			columns[i] = ztapiSQLiteDecimalColumn{original, declaredType, value}
			break
		}
	}
	return columns, nil
}

type ztapiSQLiteColumnType = gorm.ColumnType

type ztapiSQLiteDecimalColumn struct {
	ztapiSQLiteColumnType
	declaredType string
	defaultValue sql.NullString
}

func (c ztapiSQLiteDecimalColumn) DatabaseTypeName() string { return c.declaredType }
func (c ztapiSQLiteDecimalColumn) ColumnType() (string, bool) {
	return c.declaredType, true
}
func (c ztapiSQLiteDecimalColumn) Length() (int64, bool) { return 0, false }
func (c ztapiSQLiteDecimalColumn) DefaultValue() (string, bool) {
	return c.defaultValue.String, c.defaultValue.Valid
}
