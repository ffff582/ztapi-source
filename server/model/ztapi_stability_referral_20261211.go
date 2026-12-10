package model

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// BuildZTAPIStabilityPriceGateItems20261211 reuses B-tier #2 quotes and
// separately binds the two explicitly reviewed #4 offers to cash-rate bounds.
func BuildZTAPIStabilityPriceGateItems20261211(tx *gorm.DB) (map[string]ZTAPIReferralPriceGateItem, error) {
	items, err := BuildZTAPIYunxinBTierPriceGateItems20261210(tx)
	if err != nil {
		return nil, err
	}
	for source, proof := range ztapiStabilityClaudeRoutes20261211 {
		var c ZTAPIModelConfig
		if err := tx.Where("published = ? AND source_model = ?", true, source).Take(&c).Error; err != nil {
			return nil, err
		}
		var s ZTAPIModelPublicationSnapshot
		if err := tx.First(&s, c.PublicationSnapshotID).Error; err != nil {
			return nil, err
		}
		if s.XcloudCostSourceID <= 0 || s.PricePolicy != string(ZTAPIPricePolicyYunxinBTier20261210) ||
			s.ModelConfigID != c.ID || s.ModelVersion != c.Version || s.SourceModel != source ||
			!ztapiStabilityDualPair20261211(s.SourceModel, s.ChannelIDs()) {
			return nil, errors.New("reviewed dual route does not match publication")
		}
		if err := validateZTAPIStabilityAlternatePrice20261211(tx, &s); err != nil {
			return nil, err
		}
		_, _, rates, err := ztapiXcloudSourceQuotes20261128(s.SourceModel, "claude-max")
		if err != nil || len(rates) != 5 {
			return nil, errors.New("exact five-dimensional Xcloud quote is unavailable")
		}
		var rules []ztapiABFrozenSaleRule
		if err := common.UnmarshalJsonStr(s.TokenPriceRulesJSON, &rules); err != nil || len(rules) != 1 || len(rules[0].Sale) != len(rates) {
			return nil, errors.New("reviewed retail dimensions differ from Xcloud quote")
		}
		for tier, rule := range rules {
			for dim, retail := range rule.Sale {
				cost, ok := rates[dim]
				if !ok || !cost.IsPositive() {
					return nil, fmt.Errorf("Xcloud billing dimension %s unavailable", dim)
				}
				key := s.SourceModel + "/" + s.Protocol + "/channel:4/tier:" + strconv.Itoa(tier+1) + "/" + dim
				items[key] = ZTAPIReferralPriceGateItem{Key: key, CustomerRevenue: retail, SupplierCostUpperBound: cost.String(),
					UsageUpperBound: "1", GroupMultiplier: "1", CashMultiplier: "1", BonusRate: "0.05", PlatformFee: "0",
					Evidence:          fmt.Sprintf("2026-12-11 reviewed claude-max cash quote source %d; Xcloud receipt %s; Yunxin B-tier receipt %s", s.XcloudCostSourceID, proof.xcloudRequestID, proof.yunxinRequestID),
					ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true}
			}
		}
	}
	return items, nil
}
