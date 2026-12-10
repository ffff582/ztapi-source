package main

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIStabilityScansMySQLColumnLabelsByPosition(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	const columns = `SELECT 'bigint' AS DATA_TYPE, 'NO' AS IS_NULLABLE, '0' AS COLUMN_DEFAULT`
	shape, err := scanSchemaColumnShape(db.Raw(columns).Row())
	require.NoError(t, err)
	require.Equal(t, schemaColumnShape{DataType: "bigint", IsNullable: "NO", DefaultValue: "0"}, shape)
	shape, err = scanSchemaColumnShape(db.Raw(columns + " WHERE 1=0").Row())
	require.NoError(t, err)
	require.Empty(t, shape)
	_, err = scanSchemaColumnShape(db.Raw("SELECT missing_column").Row())
	require.Error(t, err)
}
