package operating

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSupplierProjectionRequiresClosedCompleteCoverage(t *testing.T) {
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	w, err := NewWindow("yesterday", "", "", now)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "supplier.json")
	t.Setenv(supplierPathEnv, path)
	prefix := `{"version":1,"scope":"all_suppliers_and_attempts","closed_from":"2026-12-09","closed_to":"2026-12-09","daily":[{"date":"2026-12-09","yunxin_u":"2.5","xcloud_u":"0.5",`
	suffix := `"evidence_sha256":"` + strings.Repeat("a", 64) + `"}]}`
	require.NoError(t, os.WriteFile(path, []byte(prefix+suffix), 0600))
	_, err = fromSupplierFile(now)
	require.Error(t, err, "unknown is not a confirmed zero")
	require.NoError(t, os.WriteFile(path, []byte(prefix+`"other_u":"0",`+suffix), 0600))
	p, err := fromSupplierFile(now)
	require.NoError(t, err)
	b := newBook(w)
	b.report.Totals.PaidEarnedU = decimal.NewFromInt(5)
	addAmount(&b.report.Totals.ReferralCostU, decimal.RequireFromString("0.5"))
	b.supplierEvidence(p)
	require.NotNil(t, b.report.Totals.GrossU)
	require.Equal(t, "1.500000", b.report.Totals.GrossU.StringFixed(6))
	require.True(t, b.report.Coverage.FullSupplierActual)
	current, err := NewWindow("today", "", "", now)
	require.NoError(t, err)
	bt := newBook(current)
	bt.supplierEvidence(p)
	require.Nil(t, bt.report.Totals.GrossU)
}
