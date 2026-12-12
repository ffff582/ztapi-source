package model

import (
	"errors"
	"math"

	"github.com/shopspring/decimal"
)

// This is an offline candidate contract, deliberately not a registered publication policy.
const ZTAPIXcloudR54CandidatePolicy = "xcloud_r54_order_rounding_candidate_v1"

type r54Scope struct {
	config, channel int
	parent          int64
	group           string
}

// The six unpublished price sources in the frozen r54 review, not all Xcloud offers.
var r54CandidateScopes = map[string]r54Scope{
	"claude-haiku-5-5":  {140, 4, 1904, "claude-max"},
	"claude-sonnet-5-5": {128, 4, 1896, "claude-max"},
	"claude-fable-5-2":  {157, 4, 1895, "claude-max"},
	"gpt-6.1-terra":     {158, 7, 1898, "gpt-plus"},
	"gpt-6.2-astra":     {159, 7, 1899, "gpt-plus"},
	"gpt-6.2-sol":       {160, 7, 1900, "gpt-plus"},
}

type ZTAPIXcloudR54CandidatePrice struct {
	model, tier, basis string
	scope              r54Scope
	cash, sale         map[string]decimal.Decimal
}

type ZTAPIXcloudR54CandidateQuote struct {
	Policy            string `json:"candidate_policy"`
	Model             string `json:"source_model"`
	Channel           int    `json:"channel"`
	Group             string `json:"group"`
	Tier              string `json:"tier"`
	ParentSourceID    int64  `json:"archived_parent_source_id"`
	QuoteSHA256       string `json:"quote_sha256"`
	RetailBasis       string `json:"retail_basis"`
	QuotedCashMicros  string `json:"unrounded_supplier_cash_micro_u"`
	ModeledCashMicros int64  `json:"modeled_total_half_up_cash_micro_u"`
	BaseQuota         int64  `json:"base_quota"`
	CandidateQuota    int64  `json:"candidate_quota"`
	FaceMicros        int64  `json:"candidate_face_micro_u"`
	PublicationStatus string `json:"publication_status"`
}

// A nil parent reconstructs the archived retail floor, not a read of a live draft.
// When a stored parent is provided, validate its identity and preserve its higher retail.
func BuildZTAPIXcloudR54CandidatePrice(name string, channel int, group string, parent *ZTAPIModelPriceSource) (*ZTAPIXcloudR54CandidatePrice, error) {
	scope, ok := r54CandidateScopes[name]
	if !ok || channel != scope.channel || group != scope.group {
		return nil, errors.New("model/group/channel is outside the r54 candidate price review")
	}
	quotes, _, _, err := ztapiXcloudSourceQuotes20261128(name, group)
	if err != nil {
		return nil, err
	}
	if len(quotes) != 1 || quotes[0].MinInputTokens != 0 || quotes[0].MaxInputTokens != 0 {
		return nil, errors.New("r54 requires one unconditional tier; re-review changed tiers")
	}
	q := quotes[0]
	r := &ZTAPIXcloudR54CandidatePrice{model: name, scope: scope, tier: q.Tier, basis: "reconstructed_frozen_floor", cash: q.CashRates, sale: make(map[string]decimal.Decimal)}
	if parent != nil {
		if parent.ID != scope.parent || parent.ModelConfigID != scope.config || parent.SourceModel != name || parent.SpendTier != group {
			return nil, errors.New("wrong r54 parent price source")
		}
		r.sale, err = ztapiXcloudRules20261128(parent)
		if err != nil {
			return nil, err
		}
		r.basis = "validated_parent_retail"
	} else {
		for dim, cost := range r.cash {
			r.sale[dim], err = ZTAPIXcloudRetailFloor20261128(cost)
			if err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

// D is integer supplier cash in micro-U, whereas one station quota is two micro-U face.
// 11*(2*q)>=14*D iff q>=ceil(7*D/11). Bound D before multiplication.
func r54StressMinimum(d int64) (int64, error) {
	if d < 0 || d > int64(math.MaxInt32)*11/7 {
		return 0, errors.New("supplier cash outside representable station quota")
	}
	return (7*d + 10) / 11, nil
}

// Quote assumes disjoint, complete billed units, no other fees, default pricing and
// one half-up rounding of total supplier cash. A modeled amount is never an actual debit.
func (r *ZTAPIXcloudR54CandidatePrice) Quote(units map[string]int64) (ZTAPIXcloudR54CandidateQuote, error) {
	var empty ZTAPIXcloudR54CandidateQuote
	if r == nil || len(r.cash) == 0 || len(units) != len(r.cash) {
		return empty, errors.New("complete disjoint candidate usage is required")
	}
	cost, retail := decimal.Zero, decimal.Zero
	half, maxQuota := decimal.New(5, -1), decimal.NewFromInt(math.MaxInt32)
	for dim, rate := range r.cash {
		n, ok := units[dim]
		if !ok || n < 0 {
			return empty, errors.New("missing or negative candidate usage dimension")
		}
		qty := decimal.NewFromInt(n)
		// Per-million U times token count gives micro-U, without a floating conversion.
		cost = cost.Add(rate.Mul(qty))
		item := r.sale[dim].Mul(qty)
		if item.Mul(half).GreaterThan(maxQuota) {
			return empty, errors.New("candidate dimension exceeds the station ledger range")
		}
		retail = retail.Add(item)
	}
	d := cost.Round(0)
	baseRounded := retail.Mul(half).Round(0)
	if baseRounded.GreaterThan(maxQuota) || d.GreaterThan(decimal.NewFromInt(int64(math.MaxInt32)*11/7)) {
		return empty, errors.New("candidate amount exceeds the station ledger range")
	}
	base := baseRounded.IntPart()
	if base == 0 && retail.IsPositive() {
		base = 1
	}
	minimum, err := r54StressMinimum(d.IntPart())
	if err != nil {
		return empty, err
	}
	price := max(base, minimum)
	return ZTAPIXcloudR54CandidateQuote{Policy: ZTAPIXcloudR54CandidatePolicy, Model: r.model, Group: r.scope.group, Channel: r.scope.channel, Tier: r.tier,
		ParentSourceID: r.scope.parent, QuoteSHA256: ZTAPIXcloudQuoteSHA25620261128, RetailBasis: r.basis,
		QuotedCashMicros: cost.String(), ModeledCashMicros: d.IntPart(), BaseQuota: base, CandidateQuota: price, FaceMicros: 2 * price,
		PublicationStatus: "blocked_preview_only"}, nil
}

// CheckReceipt validates a supplied receipt amount against the deterministic quote.
// Never increase a customer's price after seeing a larger supplier bill. A match is
// only arithmetic for this receipt, not proof of its provenance or a future cost bound.
func (r *ZTAPIXcloudR54CandidatePrice) CheckReceipt(units map[string]int64, proposedQuota, actualCashMicros int64) error {
	q, err := r.Quote(units)
	if err != nil {
		return err
	}
	minimum, err := r54StressMinimum(actualCashMicros)
	if err != nil {
		return err
	}
	if actualCashMicros != q.ModeledCashMicros {
		return errors.New("actual supplier cash differs from total half-up; block and reconcile")
	}
	if proposedQuota != q.CandidateQuota || proposedQuota < minimum {
		return errors.New("proposed quota differs from the exact candidate contract or misses its stress floor")
	}
	return nil
}
