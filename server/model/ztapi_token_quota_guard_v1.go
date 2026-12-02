package model

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

var errTokenGuardBinding = errors.New("token quota guard requires its exact frozen candidate source, channel, default group and unit multiplier")

// BuildZTAPITokenQuotaGuardSourceV1 builds a successor only; Stage owns the baseline check and append.
func BuildZTAPITokenQuotaGuardSourceV1(c ZTAPIModelConfig, parent ZTAPIModelPriceSource, channel, operator int) (ZTAPIModelPriceSource, error) {
	var empty ZTAPIModelPriceSource
	if c.Published || c.PublicationSnapshotID != 0 || c.ID != parent.ModelConfigID || parent.Version == 0 ||
		parent.PricePolicy != types.ZTAPIXcloudPricePolicy20261128 || !slices.Equal(c.Groups(), []string{"default"}) {
		return empty, errTokenGuardBinding
	}
	if _, err := BuildZTAPIXcloudR54CandidatePrice(c.SourceModel, channel, parent.SpendTier, &parent); err != nil {
		return empty, err
	}
	s, err := BuildZTAPIXcloudPriceSource20261128(c, parent.SpendTier, operator, parent.TokenPriceRulesJSON)
	if err != nil {
		return empty, err
	}
	var rules []ztapiABFrozenSaleRule
	if common.UnmarshalJsonStr(s.TokenPriceRulesJSON, &rules) != nil || len(rules) != 1 {
		return empty, errTokenGuardBinding
	}
	rules[0].RetailBasisID = parent.ID
	raw, err := common.Marshal(rules)
	if err != nil {
		return empty, err
	}
	s.PricePolicy, s.TokenPriceRulesJSON, s.Version = types.ZTAPITokenQuotaGuardPolicyV1, string(raw), parent.Version+1
	return s, nil
}

// Cache compiled-in wholesale floors only; retail always comes from this request's frozen publication.
var tokenGuardFloors = sync.OnceValues(func() (map[string]*ZTAPIXcloudR54CandidatePrice, error) {
	out := make(map[string]*ZTAPIXcloudR54CandidatePrice, len(r54CandidateScopes))
	for name, scope := range r54CandidateScopes {
		r, err := BuildZTAPIXcloudR54CandidatePrice(name, scope.channel, scope.group, nil)
		if err != nil {
			return nil, err
		}
		out[name] = r
	}
	return out, nil
})

func tokenGuardRule(p ZTAPIRuntimePublication) (*ZTAPIXcloudR54CandidatePrice, error) {
	scope, ok := r54CandidateScopes[p.SourceModel]
	name, _, _, err := ZTAPIXcloudPublicIdentity20261128(p.SourceModel)
	if !ok || err != nil || p.PricePolicy != types.ZTAPITokenQuotaGuardPolicyV1 || p.Modality != ZTAPIModalityText ||
		p.PublicName != name || p.ModelConfigID != scope.config || p.Version == 0 || p.SnapshotID <= 0 ||
		p.PriceSourceID <= scope.parent || p.PriceSourceVersion < 2 || !slices.Equal(p.Groups, []string{"default"}) ||
		!slices.Equal(p.AllowedChannelIDs, []int{scope.channel}) || !ztapiSameDecimal(p.SaleMultiplier, "1") {
		return nil, errTokenGuardBinding
	}
	floors, err := tokenGuardFloors()
	if err != nil {
		return nil, err
	}
	r := *floors[p.SourceModel]
	r.sale = maps.Clone(r.sale)
	var tiers []ztapiABFrozenSaleRule
	if len(p.TokenPriceRulesJSON) > 64<<10 || common.RejectDuplicateJsonObjectMembers(strings.NewReader(p.TokenPriceRulesJSON)) != nil ||
		common.UnmarshalJsonStr(p.TokenPriceRulesJSON, &tiers) != nil || len(tiers) != 1 || tiers[0].RetailBasisID != scope.parent || len(tiers[0].Conditions) != 0 ||
		len(tiers[0].Sale) != len(r.cash) || len(p.SaleUSD) != len(r.cash) || len(p.BillingDimensions) != len(r.cash) {
		return nil, errTokenGuardBinding
	}
	for dim := range r.cash {
		price, err := decimal.NewFromString(tiers[0].Sale[dim])
		if err != nil || !slices.Contains(p.BillingDimensions, dim) || !ztapiSameDecimal(p.SaleUSD[dim], price.String()) || price.LessThan(r.sale[dim]) {
			return nil, errTokenGuardBinding
		}
		r.sale[dim] = price
	}
	return &r, nil
}

// Both catalog projections take their argument from the validated source/snapshot join.
func ztapiPublicTokenQuotaGuardEligible(p ZTAPIRuntimePublication) bool {
	if p.PricePolicy != types.ZTAPITokenQuotaGuardPolicyV1 || common.QuotaPerUnit != 500000 {
		return false
	}
	_, err := tokenGuardRule(p)
	return err == nil
}

// ZTAPIFrozenGuardQuote uses the stored request authority, including the original fixed quota scale.
// It never consumes a supplier debit or a live user/group rate.
func ZTAPIFrozenGuardQuote(s *rc.ZTAPIPublicationSnapshot, channel int, units map[string]int64) (base, final int64, err error) {
	if s == nil || s.AuthorizedGroup != "default" || !slices.Equal(s.AllowedChannelIDs, []int{channel}) {
		return 0, 0, errTokenGuardBinding
	}
	r, err := tokenGuardRule(ZTAPIRuntimePublication{PricePolicy: s.PricePolicy, Modality: s.Modality, ModelConfigID: s.PublicationID, SnapshotID: s.GuardSnapshotID,
		PriceSourceID: s.PriceSourceID, PriceSourceVersion: s.PriceSourceVersion, SaleMultiplier: s.SaleMultiplier, Version: s.Version, SourceModel: s.SourceModel,
		PublicName: s.PublicName, Groups: s.AllowedGroups, AllowedChannelIDs: s.AllowedChannelIDs, BillingDimensions: s.BillingDimensions, SaleUSD: s.SaleUSD, TokenPriceRulesJSON: s.TokenPriceRulesJSON})
	if err != nil {
		return 0, 0, err
	}
	q, err := r.Quote(units)
	if err != nil {
		return 0, 0, err
	}
	if q.CandidateQuota-q.BaseQuota > 1 {
		return 0, 0, errTokenGuardBinding
	}
	return q.BaseQuota, q.CandidateQuota, nil
}

func guardBlocksAdditionalAttempt(raw string) bool {
	var s struct{ PricePolicy string }
	return common.UnmarshalJsonStr(raw, &s) == nil && s.PricePolicy == types.ZTAPITokenQuotaGuardPolicyV1
}

// Check the normalized allocation against the request's price authority before an intent or debit.
// A refund residual is internal accounting metadata, not an input capable of activating this policy.
func validateGuardAllocation(snapshot, canonical string, actual int64) error {
	if !guardBlocksAdditionalAttempt(snapshot) {
		if strings.Contains(canonical, `"order_rounding_quota":`) {
			return ErrZTAPISettlementConflict
		}
		return nil
	}
	var s rc.ZTAPIPublicationSnapshot
	var dims []ZTAPISupplierRefundDimension
	if common.UnmarshalJsonStr(snapshot, &s) != nil || len(s.AllowedChannelIDs) != 1 || common.UnmarshalJsonStr(canonical, &dims) != nil {
		return errTokenGuardBinding
	}
	units := make(map[string]int64, len(s.BillingDimensions))
	for _, dim := range s.BillingDimensions {
		units[dim] = 0
	}
	var residual int64
	for _, d := range dims {
		n, err := strconv.ParseInt(d.Units, 10, 64)
		price, pe := decimal.NewFromString(s.SaleUSD[d.Dimension])
		old, ok := units[d.Dimension]
		if err != nil || !ok || old != 0 || n <= 0 || pe != nil || !ztapiSameDecimal(d.UnitQuota, price.Mul(decimal.New(5, -1)).String()) {
			return errTokenGuardBinding
		}
		units[d.Dimension] = n
		residual += d.OrderRoundingQuota
	}
	base, final, err := ZTAPIFrozenGuardQuote(&s, s.AllowedChannelIDs[0], units)
	if err != nil || actual != final || final-base != residual {
		return errTokenGuardBinding
	}
	return nil
}
