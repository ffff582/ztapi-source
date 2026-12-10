package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "--apply-admin-funding-tables" || os.Getenv("SQL_DSN") == "" {
		fmt.Fprintln(os.Stderr, "explicit admin-funding schema flag and database configuration required")
		os.Exit(2)
	}
	if !apply() {
		fmt.Fprintln(os.Stderr, "admin-funding schema unavailable; production traffic has not been switched")
		os.Exit(1)
	}
	fmt.Println("Admin funding schema: three tables verified")
}

func apply() bool {
	db, err := gorm.Open(mysql.Open(os.Getenv("SQL_DSN")), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return false
	}
	conn, err := db.DB()
	if err != nil {
		return false
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	m := db.Migrator()
	for _, table := range []any{&model.AdminFundingTag{}, &model.AdminFundingTagAudit{}, &model.AdminAdjustmentFunding{}} {
		if !m.HasTable(table) && m.CreateTable(table) != nil {
			return false
		}
	}
	return m.HasColumn(&model.AdminFundingTag{}, "FundingTag") &&
		m.HasColumn(&model.AdminFundingTagAudit{}, "PreviousFundingTag") &&
		m.HasColumn(&model.AdminAdjustmentFunding{}, "RequestedFundingClass")
}
