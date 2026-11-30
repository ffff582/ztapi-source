package model

import (
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// These six immutable reference reports depend only on the archived supplier
// bills and the compiled tariff. Do not cache any input from a protected file.
var reviewedXcloudSamples = sync.OnceValue(func() map[string]ZTAPIXcloudSampleAdmission {
	out := map[string]ZTAPIXcloudSampleAdmission{}
	for name, scope := range r54CandidateScopes {
		if v, err := expectedXcloudSamplePricing(name, scope.channel); err == nil {
			out[name] = v
		}
	}
	return out
})

func validXcloudReferralSample(i ZTAPIReferralPriceGateItem) bool {
	r := i.SampleAdmission
	if r == nil || r.SourceID <= 0 || r.VerificationID <= 0 || common.QuotaPerUnit != 500000 ||
		i.SupplierCostUpperBound != "" || i.UsageUpperBound != "" || i.BonusRate != "" || i.GroupMultiplier != "" || i.CashMultiplier != "" || i.PlatformFee != "" || i.Evidence != "" ||
		i.CostKnown || i.UsageKnown || i.ModelMappingKnown || i.PlatformFeeKnown {
		return false
	}
	want, ok := reviewedXcloudSamples()[r.SourceModel]
	if !ok {
		return false
	}
	want.SourceID, want.VerificationID = r.SourceID, r.VerificationID
	if !reflect.DeepEqual(*r, want) {
		return false
	}
	_, _, protocol, err := ZTAPIXcloudPublicIdentity20261128(r.SourceModel)
	prefix := r.SourceModel + "/" + protocol + "/channel:" + strconv.Itoa(r.ChannelID) + "/tier:1/"
	dim, ok := strings.CutPrefix(i.Key, prefix)
	rate, exists := want.Rates[dim]
	// Only accept bounded plain decimals from the frozen snapshot.
	if err != nil || !ok || !exists || len(i.CustomerRevenue) == 0 || len(i.CustomerRevenue) > 40 || strings.Trim(i.CustomerRevenue, "0123456789.") != "" {
		return false
	}
	return ztapiSameDecimal(i.CustomerRevenue, rate.FrozenRetail)
}

// Both numerator and denominator are scaled by 1.05: the bonus consumes
// model credit, it is not another cash payment. Compare before dividing.
func xcloudSampleCNYMargin(item ZTAPIReferralPriceGateItem, rate, fx, retained decimal.Decimal) (decimal.Decimal, error) {
	minimum := decimal.NewFromInt(1)
	check := func(face, cost decimal.Decimal) bool {
		gross := face.Mul(rate)
		out := fx.Mul(cost.Mul(decimal.New(105, -2)).Add(face.Mul(decimal.New(5, -2))))
		margin := gross.Mul(retained).Sub(out)
		minimum = decimal.Min(minimum, margin.Div(gross))
		return !margin.LessThan(gross.Mul(decimal.New(1, -1)))
	}
	_, dim, _ := strings.Cut(item.Key, "/tier:1/")
	quote := item.SampleAdmission.Rates[dim]
	if !check(decimal.RequireFromString(quote.FrozenRetail), decimal.RequireFromString(quote.QuotedCash)) {
		return minimum, ErrZTAPIReferralNotReady
	}
	for _, bill := range item.SampleAdmission.Orders {
		if !check(decimal.NewFromInt(bill.CandidateQuota).Mul(decimal.NewFromInt(2)), decimal.NewFromInt(bill.ObservedCashMicroU)) {
			return minimum, ErrZTAPIReferralNotReady
		}
	}
	return minimum, nil
}
