package operating

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const reportRowLimit = 250_000
const XcloudRateOption = "ZTAPIOperatingXcloudCashFactor"

type sampleRow struct {
	SettlementID uint
	ChannelID    int
	CashMicroU   int64
	BillCount    int
}

type attemptKey struct {
	id  uint
	seq int
}

type reqKey struct {
	user int
	id   string
}

func load[T any](q *gorm.DB, out *[]T) error {
	if err := q.Limit(reportRowLimit + 1).Find(out).Error; err != nil {
		return err
	}
	if len(*out) > reportRowLimit {
		return ErrCoverageLimit
	}
	return nil
}

func ReadReport(ctx context.Context, db *gorm.DB, w Window) (Report, error) {
	if db == nil || common.QuotaPerUnit != 500000 {
		return Report{}, errors.New("operating report is unavailable")
	}
	t := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if db.Dialector.Name() == "sqlite" {
		t.Isolation = sql.LevelSerializable
	}
	var r Report
	projection, projectionErr := fromSupplierFile(w.cutoff)
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		b := newBook(w)
		if err := b.read(tx); err != nil {
			return err
		}
		if projectionErr != nil {
			b.report.Coverage.CostBasis = "supplier_projection_invalid"
		}
		b.supplierEvidence(projection)
		snapshot, _, err := ReadManualSupplierSnapshot(tx)
		if err != nil {
			return err
		}
		b.manualSupplierEvidence(snapshot)
		if snapshot == nil {
			b.report.ManualSupplierDraft = manualSupplierDraftFromEnv(w.cutoff)
		}
		r = b.finish()
		return nil
	}, t)
	return r, err
}

func (b *book) read(tx *gorm.DB) error {
	var users []model.User
	var ledgers []model.BalanceLedger
	var settlements []model.ZTAPIRequestSettlement
	var attempts []model.ZTAPIRequestAttempt
	var priceSources []model.ZTAPIModelPriceSource
	var channels []model.Channel
	var deposits []model.USDTTopUpOrder
	var cashier []model.AdminAdjustmentFunding
	var tags []model.AdminFundingTag
	var samples []sampleRow
	var outbox []model.ZTAPISettlementLogOutbox
	var commissions []model.ZTAPIReferralCommission
	for _, read := range []func() error{
		func() error {
			return load(tx.Model(&model.User{}).Unscoped().Select("id", "username", "role", "quota"), &users)
		},
		func() error {
			return load(tx.Select("id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at,CASE WHEN source_type = 'admin_adjustment' THEN reason ELSE '' END AS reason").
				Where("created_at <= ?", b.window.cutoff.UTC()).Order("id ASC"), &ledgers)
		},
		func() error {
			return load(tx.Select("id", "operation_id", "user_id", "request_id", "public_model", "status", "reserved_quota", "charged_quota", "final_attempt", "price_snapshot_json", "charge_dimensions_json").
				Where("created_at <= ?", b.window.cutoff.UTC()), &settlements)
		},
		func() error { return load(tx.Select("settlement_id", "attempt", "channel_id"), &attempts) },
		func() error {
			return load(tx.Select("id", "source_model", "spend_tier", "currency", "price_policy", "input_per_million", "output_per_million", "cache_read_per_million",
				"cache_write_per_million", "cache_write5m_per_million", "cache_write1h_per_million", "platform_cny_per_unit", "cny_per_usd",
				"token_price_rules_json", "media_price_contract_json"), &priceSources)
		},
		func() error { return load(tx.Select("id", "base_url"), &channels) },
		func() error {
			return load(tx.Table("usdt_top_up_orders AS u").Select("u.id, u.user_id, u.trade_no, u.credit_units, u.pay_amount_micros, u.settled_at").
				Joins("JOIN top_ups AS t ON t.id = u.top_up_id AND t.user_id = u.user_id AND t.trade_no = u.trade_no").
				Where("u.status = ? AND t.status = ? AND u.settled_at <= ?", model.USDTTopUpStatusSettled, common.TopUpStatusSuccess, b.window.cutoff.Unix()), &deposits)
		},
		func() error { return load(tx.Select("ledger_id", "funding_class"), &cashier) },
		func() error { return load(tx.Select("user_id", "funding_tag"), &tags) },
		func() error {
			return load(tx.Table("ztapi_xcloud_sample_requests").Select("settlement_id", "channel_id", "bill_count", "cash_micro_u").Where("status = ?", "pass"), &samples)
		},
		func() error {
			return load(tx.Select("operation_id", "delivered_at").Where("delivered_at > 0"), &outbox)
		},
		func() error {
			return load(tx.Select("earned_at", "commission_micros", "reversed_micros", "manual_loss_micros").
				Where("earned_at <= ?", b.window.cutoff.Unix()), &commissions)
		},
	} {
		if err := read(); err != nil {
			return err
		}
	}
	fx, err := model.CurrentZTAPIFXPolicy(tx)
	if err == nil && fx != nil {
		if rate := parsePositive(fx.PlatformCNYPerUSDT); rate.IsPositive() {
			b.report.Totals.CNYPerU = &rate
		}
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var option model.Option
	if err := tx.Take(&option, &model.Option{Key: XcloudRateOption}).Error; err == nil {
		if rate := CashFactor(option.Value); rate != nil {
			b.report.Coverage.XcloudCashFactor = rate
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	owner := make(map[int]model.User, len(users))
	explicit := make(map[int]model.FundingClass, len(tags))
	funding := make(map[int]model.FundingClass, len(users))
	for _, t := range tags {
		explicit[t.UserID] = t.FundingTag
	}
	byOperator := make(map[int][]model.BalanceLedger)
	acceptance := make(map[int]string)
	for _, l := range ledgers {
		if l.SourceType == model.BalanceLedgerSourceAdmin {
			byOperator[l.UserID] = append(byOperator[l.UserID], l)
			if model.IsAdminFundingAcceptanceLedger(l) {
				acceptance[l.UserID] = l.Reason
			}
		}
	}
	class := make(map[int]model.FundingClass, len(cashier))
	for _, c := range cashier {
		if c.FundingClass.Valid() {
			class[c.LedgerID] = c.FundingClass
		}
	}
	for _, u := range users {
		owner[u.Id] = u
		funding[u.Id] = model.ResolveAdminFundingTag(u.Id, u.Username, acceptance[u.Id], u.Role, explicit[u.Id])
		ids, err := model.VerifiedLegacyAdminOfflineLedgerIDs(u.Id, u.Username, byOperator[u.Id])
		if err != nil {
			return err
		}
		for _, id := range ids {
			class[id] = model.FundingOfflinePaid
		}
	}
	paid := make(map[reqKey]model.USDTTopUpOrder, len(deposits))
	for _, d := range deposits {
		paid[reqKey{d.UserID, d.TradeNo}] = d
	}
	type final struct {
		s model.ZTAPIRequestSettlement
		e costEvent
	}
	providers := make(map[int]string, len(channels))
	prices := make(map[int64]*model.ZTAPIModelPriceSource, len(priceSources))
	supplier := make(map[attemptKey]int, len(attempts))
	cashSamples := make(map[uint]sampleRow, len(samples))
	delivered := make(map[string]int64, len(outbox))
	for _, c := range channels {
		providers[c.Id] = operatingSupplier(c.GetBaseURL())
	}
	for i := range priceSources {
		p := &priceSources[i]
		prices[p.ID] = p
	}
	for _, a := range attempts {
		supplier[attemptKey{a.SettlementID, a.Attempt}] = a.ChannelID
	}
	for _, s := range samples {
		if s.BillCount > 0 && s.CashMicroU >= 0 {
			cashSamples[s.SettlementID] = s
		}
	}
	for _, o := range outbox {
		delivered[o.OperationID] = o.DeliveredAt
	}
	requests := make(map[reqKey]final, len(settlements))
	for _, s := range settlements {
		ch := supplier[attemptKey{s.ID, s.FinalAttempt}]
		e := costEvent{model: s.PublicModel, channel: ch, provider: providers[ch], amount: s.ChargedQuota}
		if t := delivered[s.OperationID]; t > 0 {
			e.posted = time.Unix(t, 0)
		}
		var frozen frozenPricing
		if json.Unmarshal([]byte(s.PriceSnapshotJSON), &frozen) == nil {
			if priceID, ok := frozen.routeCostSource(e.provider, ch); ok {
				e.quote = quotedCost(s, prices[priceID], e.provider, b.report.Coverage.XcloudCashFactor, ch)
			}
		}
		if sample, exists := cashSamples[s.ID]; exists && sample.ChannelID == ch {
			u := decimal.NewFromInt(sample.CashMicroU).Shift(-6)
			e.sample = &u
		}
		requests[reqKey{s.UserID, s.RequestID}] = final{s, e}
	}
	pools := make(map[int]*wallet, len(users))
	holds := make(map[reqKey]allocated)
	finalized := make(map[reqKey]bool)
	funded := make(map[reqKey]bool)
	c := &b.report.Coverage
	uncertain := func(amount decimal.Decimal) { c.UnrecognizedPaidBasis = c.UnrecognizedPaidBasis.Add(amount) }
	for _, l := range ledgers {
		if _, ok := owner[l.UserID]; !ok {
			continue
		}
		w := pools[l.UserID]
		if w == nil {
			w = &wallet{balance: l.BalanceBefore}
			pools[l.UserID] = w
		}
		if w.balance != l.BalanceBefore {
			c.LedgerDiscontinuities++
			if w.balance > l.BalanceBefore {
				uncertain(w.take(w.balance - l.BalanceBefore).paid)
			}
			w.balance = l.BalanceBefore
		}
		key := reqKey{l.UserID, l.RequestID}
		r, located := requests[key]
		isInternal := funding[l.UserID] == model.FundingInternalTest
		switch {
		case l.SourceType == model.BalanceLedgerSourceUSDTTopUp && l.Delta > 0:
			d, ok := paid[key]
			if !ok || funded[key] || d.SettledAt == nil || d.CreditUnits <= 0 ||
				d.CreditUnits != l.Delta/500000 || l.Delta%500000 != 0 || d.PayAmountMicros <= 0 {
				w.restore(allocated{quota: l.Delta})
				break
			}
			funded[key] = true
			u := decimal.NewFromInt(d.PayAmountMicros).Shift(-6)
			if !isInternal {
				b.receipt(time.Unix(*d.SettledAt, 0), u, false)
			} else {
				u = decimal.Zero
			}
			uncertain(w.credit(l.Delta, u, false))
		case l.SourceType == model.BalanceLedgerSourceAdmin && class[l.ID] == model.FundingOfflinePaid && !isInternal:
			u := toU(decimal.NewFromInt(l.Delta))
			b.receipt(l.CreatedAt, u, true)
			if l.Delta > 0 {
				uncertain(w.restore(allocated{quota: l.Delta, paid: u, offline: u}))
			} else {
				reverse := decimal.Min(w.offline, u.Abs())
				w.offline = w.offline.Sub(reverse)
				w.paid = w.paid.Sub(reverse)
				w.balance += l.Delta
				uncertain(u.Abs().Sub(reverse))
			}
		case l.SourceType == model.BalanceLedgerSourceUsageReservation && l.Delta < 0 && located:
			holds[key] = holds[key].add(w.take(-l.Delta))
		case l.SourceType == model.BalanceLedgerSourceUsageSettlement && located:
			retry := strings.HasPrefix(l.IdempotencyKey, "attempt-billing:")
			if retry && l.Delta < 0 {
				b.usage(costEvent{model: r.e.model, posted: l.CreatedAt}, w.take(-l.Delta), isInternal)
				break
			}
			if finalized[key] {
				return errors.New("duplicate operating settlement entry")
			}
			finalized[key] = true
			a := holds[key]
			delete(holds, key)
			if l.Delta > 0 {
				release := a.part(min(a.quota, l.Delta))
				w.restore(release)
				w.restore(allocated{quota: l.Delta - release.quota})
				a = a.subtract(release)
			} else if l.Delta < 0 {
				a = a.add(w.take(-l.Delta))
			}
			if r.e.posted.IsZero() {
				r.e.posted = l.CreatedAt
			}
			b.usage(r.e, a, isInternal)
		case l.SourceType == model.BalanceLedgerSourceBillingRefund && l.Delta > 0:
			a := holds[key]
			release := a.part(min(a.quota, l.Delta))
			holds[key] = a.subtract(release)
			w.restore(release)
			w.restore(allocated{quota: l.Delta - release.quota})
		case l.SourceType == model.BalanceLedgerSourceSupplierRefund && l.Delta > 0:
			// The actual reversal may belong to a distinct retry. Without a proven
			// charge link it cannot be assigned the main attempt's cash fraction.
			w.restore(allocated{quota: l.Delta})
			b.report.Coverage.LedgerDiscontinuities++
		case l.Delta > 0:
			w.credit(l.Delta, decimal.Zero, l.SourceType == model.BalanceLedgerSourceUSDTTopUpBonus || class[l.ID] == model.FundingFreeGrant)
		case l.Delta < 0:
			uncertain(w.take(-l.Delta).paid)
		}
		if w.balance != l.BalanceAfter {
			return errors.New("invalid operating ledger arithmetic")
		}
	}
	r := &b.report.Totals
	for i, u := range owner {
		if u.Quota < 0 {
			r.OverdraftU = r.OverdraftU.Add(toU(decimal.NewFromInt(-int64(u.Quota))))
		}
		if w := pools[i]; w != nil {
			if w.balance > int64(u.Quota) {
				uncertain(w.take(w.balance - int64(u.Quota)).paid)
			}
			if funding[i] != model.FundingInternalTest {
				r.PaidAvailableU = r.PaidAvailableU.Add(w.paid)
			}
		}
	}
	for k, a := range holds {
		if funding[k.user] != model.FundingInternalTest {
			r.PaidReservedU = r.PaidReservedU.Add(a.paid)
		}
	}
	r.PaidLiabilityU = r.PaidAvailableU.Add(r.PaidReservedU)
	addAmount(&r.ReferralCostU, decimal.Zero)
	for _, x := range commissions {
		t := time.Unix(x.EarnedAt, 0)
		if !b.window.includes(t) {
			continue
		}
		if x.CommissionMicros < 0 || x.ReversedMicros < 0 || x.ReversedMicros > x.CommissionMicros || x.ManualLossMicros < 0 || x.ManualLossMicros > x.ReversedMicros {
			return errors.New("invalid commission amount in operating snapshot")
		}
		u := decimal.NewFromInt(x.CommissionMicros - x.ReversedMicros + x.ManualLossMicros).Shift(-6)
		addAmount(&r.ReferralCostU, u)
		addAmount(&bucket(b.days, t.In(beijing).Format("2006-01-02")).ReferralCostU, u)
	}
	return nil
}

func CashFactor(raw string) *decimal.Decimal {
	x := parsePositive(raw)
	if x.IsPositive() && x.LessThanOrEqual(decimal.NewFromInt(2)) {
		return &x
	}
	return nil
}
