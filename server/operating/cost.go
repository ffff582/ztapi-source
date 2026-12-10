package operating

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

// A channel's protocol family is unrelated to the company supplying it.
func operatingSupplier(baseURL string) string {
	switch strings.TrimRight(strings.TrimSpace(baseURL), "/") {
	case "https://ai.yunxinapi.com/hub":
		return "Yunxin"
	case "https://www.xcloudtoken.com":
		return "Xcloud"
	default:
		return ""
	}
}

type frozenPricing struct {
	PriceSourceID int64
	SourceModel   string
	Modality      string
}

func quotedCost(s model.ZTAPIRequestSettlement, p *model.ZTAPIModelPriceSource, provider string, fxFactor *decimal.Decimal) quote {
	var frozen frozenPricing
	if p == nil || json.Unmarshal([]byte(s.PriceSnapshotJSON), &frozen) != nil ||
		frozen.PriceSourceID != p.ID || frozen.SourceModel != p.SourceModel ||
		frozen.Modality != "text" || p.MediaPriceContractJSON != "" {
		return quote{}
	}
	var rules []json.RawMessage
	if p.TokenPriceRulesJSON != "" && json.Unmarshal([]byte(p.TokenPriceRulesJSON), &rules) != nil {
		return quote{}
	}
	var dims []struct {
		Dimension string `json:"dimension"`
		Units     string `json:"units"`
	}
	if json.Unmarshal([]byte(s.ChargeDimensionsJSON), &dims) != nil || len(dims) == 0 || len(dims) > 32 {
		return quote{}
	}
	var scale decimal.Decimal
	switch {
	case p.Currency == "CNY" && provider == "Yunxin":
		base := p.PlatformCNYPerUnit
		if !parsePositive(base).IsPositive() {
			base = p.CNYPerUSD
		}
		n := parsePositive(base)
		if !n.IsPositive() {
			return quote{}
		}
		scale = decimal.NewFromInt(1).DivRound(n, 18)
	case p.Currency == "USD" && provider == "Xcloud":
		// Cash-rate policies already include the supplier funding coefficient.
		if model.IsZTAPIXcloud20261128Policy(p.PricePolicy) || p.PricePolicy == string(model.ZTAPIPricePolicyXcloud20261114) {
			scale = decimal.NewFromInt(1)
		} else if p.PricePolicy == string(model.ZTAPIPricePolicyXcloudGLM53) && fxFactor != nil {
			scale = *fxFactor
		} else {
			return quote{}
		}
	default:
		return quote{}
	}
	prices := map[string]string{
		"input_tokens": p.InputPerMillion, "output_tokens": p.OutputPerMillion,
		"cache_read": p.CacheReadPerMillion, "cache_write": p.CacheWritePerMillion,
		"cache_write_5m": p.CacheWrite5mPerMillion, "cache_write_1h": p.CacheWrite1hPerMillion,
	}
	seen := make(map[string]bool, len(dims))
	sum := decimal.Zero
	for _, d := range dims {
		n, err := decimal.NewFromString(d.Units)
		if err != nil || n.IsNegative() || n.Exponent() != 0 || n.GreaterThan(decimal.NewFromInt(1_000_000_000)) || seen[d.Dimension] {
			return quote{}
		}
		seen[d.Dimension] = true
		if n.IsZero() {
			continue
		}
		unit := parsePositive(prices[d.Dimension])
		if !unit.IsPositive() {
			return quote{}
		}
		sum = sum.Add(unit.Mul(n))
	}
	return quote{value: sum.Mul(scale).Shift(-6), upper: len(rules) > 1, present: true}
}

func parsePositive(s string) decimal.Decimal {
	if len(s) > 24 {
		return decimal.Zero
	}
	v, err := decimal.NewFromString(s)
	if err != nil || !v.IsPositive() || v.Exponent() < -12 || v.Exponent() > 9 {
		return decimal.Zero
	}
	return v
}
