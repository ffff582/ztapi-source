package operating

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

const supplierPathEnv = "ZTAPI_OPERATING_SUPPLIER_EVIDENCE_FILE"

// A trusted, read-only reconciler may atomically publish this projection. It
// contains no credentials and never triggers an upstream inference request.
type supplierProjection struct {
	Version  int                   `json:"version"`
	Scope    string                `json:"scope"`
	From     string                `json:"closed_from"`
	To       string                `json:"closed_to"`
	Balances []supplierWatermark   `json:"balances"`
	Daily    []supplierVerifiedDay `json:"daily"`
}

type supplierWatermark struct {
	Supplier     string           `json:"supplier"`
	Currency     string           `json:"currency"`
	ObservedAt   time.Time        `json:"observed_at"`
	Balance      *decimal.Decimal `json:"balance"`
	CashBalanceU *decimal.Decimal `json:"cash_balance_u"`
	RunwayDays   *decimal.Decimal `json:"estimated_days"`
	Source       string           `json:"source,omitempty"`
	RunwayBasis  string           `json:"runway_basis,omitempty"`
	DailyQuoteU  *decimal.Decimal `json:"daily_quote_u,omitempty"`
	QuoteCount   int              `json:"quoted_count,omitempty"`
	SettledCount int              `json:"settled_count,omitempty"`
	Stale        bool             `json:"stale,omitempty"`
}

type supplierVerifiedDay struct {
	Date     string           `json:"date"`
	Yunxin   *decimal.Decimal `json:"yunxin_u"`
	Xcloud   *decimal.Decimal `json:"xcloud_u"`
	Other    *decimal.Decimal `json:"other_u"`
	ProofSHA string           `json:"evidence_sha256"`
}

func fromSupplierFile(now time.Time) (*supplierProjection, error) {
	path := strings.TrimSpace(os.Getenv(supplierPathEnv))
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("invalid operating supplier projection file")
	}
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	var p supplierProjection
	if err := d.Decode(&p); err != nil || d.Decode(new(any)) != io.EOF || p.Version != 1 || len(p.Balances) > 2 || len(p.Daily) > 3660 {
		return nil, errors.New("invalid operating supplier projection")
	}
	seen := make(map[string]bool, len(p.Balances))
	for _, a := range p.Balances {
		if (a.Supplier != "yunxin" || a.Currency != "CNY") && (a.Supplier != "xcloud" || a.Currency != "USD_CREDIT") ||
			a.ObservedAt.IsZero() || a.ObservedAt.After(now) || seen[a.Supplier] || !saneSupplierNum(a.Balance) ||
			a.CashBalanceU != nil || a.RunwayDays != nil || a.Source != "" || a.RunwayBasis != "" ||
			a.DailyQuoteU != nil || a.QuoteCount != 0 || a.SettledCount != 0 || a.Stale {
			return nil, errors.New("invalid or duplicate operating supplier balance")
		}
		seen[a.Supplier] = true
	}
	dates := make(map[string]bool, len(p.Daily))
	for _, a := range p.Daily {
		if !validClosedDate(a.Date, now) || dates[a.Date] || !saneSupplierNum(a.Yunxin) || !saneSupplierNum(a.Xcloud) ||
			!saneSupplierNum(a.Other) || !validProofSHA(a.ProofSHA) {
			return nil, errors.New("invalid or duplicate supplier cost date")
		}
		dates[a.Date] = true
	}
	if p.Scope != "" && (p.Scope != "all_suppliers_and_attempts" ||
		!validClosedDate(p.From, now) || !validClosedDate(p.To, now) || p.From > p.To) {
		return nil, errors.New("invalid operating supplier expense coverage")
	}
	return &p, nil
}

func validClosedDate(s string, now time.Time) bool {
	t, err := time.ParseInLocation("2006-01-02", s, beijing)
	return err == nil && t.Format("2006-01-02") == s && s < now.In(beijing).Format("2006-01-02")
}

func saneSupplierNum(x *decimal.Decimal) bool {
	return x != nil && !x.IsNegative() && x.Exponent() >= -12 && x.Exponent() < 9 && x.LessThanOrEqual(decimal.NewFromInt(1_000_000_000))
}

func validProofSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (b *book) supplierEvidence(p *supplierProjection) {
	if p == nil {
		return
	}
	daily := make(map[string]supplierVerifiedDay, len(p.Daily))
	for _, d := range p.Daily {
		daily[d.Date] = d
	}
	now := b.window.cutoff
	for _, a := range p.Balances {
		if now.Sub(a.ObservedAt) > 15*time.Minute {
			continue
		}
		var u decimal.Decimal
		if a.Supplier == "yunxin" && b.report.Totals.CNYPerU != nil {
			u = a.Balance.DivRound(*b.report.Totals.CNYPerU, 12)
			a.CashBalanceU = &u
		} else if a.Supplier == "xcloud" && b.report.Coverage.XcloudCashFactor != nil {
			u = a.Balance.Mul(*b.report.Coverage.XcloudCashFactor)
			a.CashBalanceU = &u
		}
		var week decimal.Decimal
		covered := true
		for i := 1; i <= 7; i++ {
			day := now.AddDate(0, 0, -i).Format("2006-01-02")
			d, ok := daily[day]
			if !ok || day < p.From || day > p.To {
				covered = false
				break
			}
			if a.Supplier == "yunxin" {
				week = week.Add(*d.Yunxin)
			} else {
				week = week.Add(*d.Xcloud)
			}
		}
		if covered && a.CashBalanceU != nil && week.IsPositive() {
			days := u.Mul(decimal.NewFromInt(7)).DivRound(week, 2)
			a.RunwayDays = &days
			a.RunwayBasis = "verified_7_closed_days"
		}
		a.Source = "verified"
		b.report.SupplierBalances = append(b.report.SupplierBalances, a)
	}
	b.report.Coverage.SupplierBalanceFresh = len(b.report.SupplierBalances) == 2
	// Incomplete coverage is not zero cost. Today's partial window cannot be
	// inferred from yesterday's statement, even if the balance was refreshed.
	if p.Scope != "all_suppliers_and_attempts" || b.window.start.IsZero() ||
		b.report.From < p.From || b.report.To > p.To || !b.report.Coverage.UnrecognizedPaidBasis.IsZero() ||
		b.report.Coverage.LedgerDiscontinuities > 0 {
		return
	}
	total := decimal.Zero
	for day := b.window.start; day.Before(b.window.end); day = day.AddDate(0, 0, 1) {
		d, ok := daily[day.Format("2006-01-02")]
		if !ok {
			return
		}
		total = total.Add(*d.Yunxin).Add(*d.Xcloud).Add(*d.Other)
	}
	r := &b.report.Totals
	r.ActualCostU = &total
	if r.ReferralCostU != nil {
		net := r.PaidEarnedU.Sub(total).Sub(*r.ReferralCostU)
		r.GrossU = &net
		if r.CNYPerU != nil {
			cny := net.Mul(*r.CNYPerU).Round(6)
			r.GrossCNY = &cny
		}
		if r.PaidEarnedU.IsPositive() {
			pct := net.Mul(decimal.NewFromInt(100)).DivRound(r.PaidEarnedU, 6)
			r.GrossMarginPct = &pct
		}
	}
	b.report.Coverage.FullSupplierActual = true
	b.report.Coverage.CostBasis = "verified_closed_supplier_days"
	for day := b.window.start; day.Before(b.window.end); day = day.AddDate(0, 0, 1) {
		k := day.Format("2006-01-02")
		a, d := bucket(b.days, k), daily[k]
		cost := d.Yunxin.Add(*d.Xcloud).Add(*d.Other)
		a.ActualCostU = &cost
		fee := decimal.Zero
		if a.ReferralCostU != nil {
			fee = *a.ReferralCostU
		}
		net := a.PaidEarnedU.Sub(cost).Sub(fee)
		a.GrossU = &net
	}
}
