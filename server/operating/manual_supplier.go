package operating

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const ManualSupplierOption = "ZTAPIOperatingManualSupplierBalances"

var supplierDecimal = regexp.MustCompile(`^[0-9]{1,10}(?:\.[0-9]{1,12})?$`)

type ManualSupplierSnapshot struct {
	YunxinPoints     string    `json:"yunxin_points"`
	XcloudNominalUSD string    `json:"xcloud_nominal_usd"`
	ObservedAt       time.Time `json:"observed_at"`
	Revision         string    `json:"revision,omitempty"`
}

type manualSupplierDraft struct {
	YunxinPoints     string `json:"yunxin_points"`
	XcloudNominalUSD string `json:"xcloud_nominal_usd"`
}

func manualSupplierDraftFromEnv(now time.Time) *manualSupplierDraft {
	s, err := NewManualSupplierSnapshot(os.Getenv("ZTAPI_OPERATING_DRAFT_YUNXIN_POINTS"), os.Getenv("ZTAPI_OPERATING_DRAFT_XCLOUD_NOMINAL_USD"), now)
	if err != nil {
		return nil
	}
	return &manualSupplierDraft{s.YunxinPoints, s.XcloudNominalUSD}
}

type supplierQuoteWeek struct {
	cost            decimal.Decimal
	quoted, settled int
}

func NewManualSupplierSnapshot(points, nominal string, now time.Time) (ManualSupplierSnapshot, error) {
	if !supplierDecimal.MatchString(points) || !supplierDecimal.MatchString(nominal) || now.IsZero() {
		return ManualSupplierSnapshot{}, errors.New("invalid supplier balances")
	}
	a, aErr := decimal.NewFromString(points)
	b, bErr := decimal.NewFromString(nominal)
	if aErr != nil || bErr != nil || !saneSupplierNum(&a) || !saneSupplierNum(&b) {
		return ManualSupplierSnapshot{}, errors.New("invalid supplier balances")
	}
	return ManualSupplierSnapshot{YunxinPoints: a.String(), XcloudNominalUSD: b.String(), ObservedAt: now.UTC()}, nil
}

func ReadManualSupplierSnapshot(db *gorm.DB) (*ManualSupplierSnapshot, string, error) {
	var entry model.Option
	if err := db.Take(&entry, &model.Option{Key: ManualSupplierOption}).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", nil
		}
		return nil, "", err
	}
	var wire ManualSupplierSnapshot
	if len(entry.Value) > 512 || common.UnmarshalJsonStr(entry.Value, &wire) != nil || wire.Revision != "" {
		return nil, "", errors.New("invalid stored supplier snapshot")
	}
	snapshot, err := NewManualSupplierSnapshot(wire.YunxinPoints, wire.XcloudNominalUSD, wire.ObservedAt)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256([]byte(entry.Value))
	snapshot.Revision = hex.EncodeToString(digest[:])
	return &snapshot, entry.Value, nil
}

func (b *book) manualSupplierEvidence(s *ManualSupplierSnapshot) {
	if s == nil || s.ObservedAt.After(b.window.cutoff) {
		return
	}
	b.report.ManualSupplierSnapshot = s
	points, _ := decimal.NewFromString(s.YunxinPoints)
	nominal, _ := decimal.NewFromString(s.XcloudNominalUSD)
	stale := b.window.cutoff.Sub(s.ObservedAt) > 24*time.Hour
	y := supplierWatermark{Supplier: "yunxin", Currency: "CNY_POINT", ObservedAt: s.ObservedAt, Balance: &points, Source: "manual", Stale: stale}
	x := supplierWatermark{Supplier: "xcloud", Currency: "USD_CREDIT", ObservedAt: s.ObservedAt, Balance: &nominal, Source: "manual", Stale: stale}
	if fx := b.report.Totals.CNYPerU; fx != nil {
		u := points.Shift(-2).DivRound(*fx, 12)
		y.CashBalanceU = &u
	}
	if fx := b.report.Coverage.XcloudCashFactor; fx != nil {
		u := nominal.Mul(*fx).Round(12)
		x.CashBalanceU = &u
	}
	for _, row := range []struct {
		a        *supplierWatermark
		provider string
	}{{&y, "Yunxin"}, {&x, "Xcloud"}} {
		a := row.a
		w := b.supplierWeek[row.provider]
		a.QuoteCount, a.SettledCount = w.quoted, w.settled
		a.RunwayBasis = "quote_7_closed_days"
		if w.cost.IsPositive() {
			avg := w.cost.DivRound(decimal.NewFromInt(7), 12)
			a.DailyQuoteU = &avg
			if a.CashBalanceU != nil {
				days := a.CashBalanceU.Mul(decimal.NewFromInt(7)).DivRound(w.cost, 2)
				a.RunwayDays = &days
			}
		}
		found := false
		for i, existing := range b.report.SupplierBalances {
			if existing.Supplier == a.Supplier {
				if a.ObservedAt.After(existing.ObservedAt) {
					b.report.SupplierBalances[i] = *a
				}
				found = true
				break
			}
		}
		if !found {
			b.report.SupplierBalances = append(b.report.SupplierBalances, *a)
		}
	}
	b.report.Coverage.SupplierBalanceFresh = len(b.report.SupplierBalances) == 2 &&
		!b.report.SupplierBalances[0].Stale && !b.report.SupplierBalances[1].Stale
}
