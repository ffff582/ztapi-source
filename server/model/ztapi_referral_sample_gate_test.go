package model

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func sampleGateInput(t *testing.T) ZTAPIReferralPriceGateInput {
	t.Helper()
	const name = "gpt-6.2-sol"
	config, parent := guardParent(t, name)
	s, err := BuildZTAPITokenQuotaGuardSourceV1(config, parent, 7, 9)
	require.NoError(t, err)
	s.ID = parent.ID + 1
	r, err := evaluateXcloudSamplePricing(&s, 7)
	require.NoError(t, err)
	r.VerificationID = 19
	key := name + "/" + ZTAPIProtocolOpenAICompatible + "/channel:7/tier:1/input_tokens"
	price := r.Rates["input_tokens"].FrozenRetail
	return ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "protected catalog", RequiredKeys: []string{key}, Items: []ZTAPIReferralPriceGateItem{{Key: key, CustomerRevenue: price, SampleAdmission: &r}}}
}

func TestSampleReferralGateScopedToReviewedReceipts(t *testing.T) {
	tests := []struct {
		name string
		edit func(*ZTAPIReferralPriceGateItem)
	}{
		{"ok", nil},
		{"wrong dimension", func(i *ZTAPIReferralPriceGateItem) {
			i.Key = "gpt-6.2-sol/" + ZTAPIProtocolOpenAICompatible + "/channel:7/tier:2/input_tokens"
		}},
		{"fake receipt", func(i *ZTAPIReferralPriceGateItem) {
			i.SampleAdmission.Orders[0].ReceiptSHA256 = i.SampleAdmission.Orders[1].ReceiptSHA256
		}},
		{"wrong quota", func(i *ZTAPIReferralPriceGateItem) { i.SampleAdmission.Orders[0].CandidateQuota++ }},
		{"mixed strict evidence", func(i *ZTAPIReferralPriceGateItem) { i.PlatformFee = "0" }},
		{"no live verification", func(i *ZTAPIReferralPriceGateItem) { i.SampleAdmission.VerificationID = 0 }},
		{"other retail", func(i *ZTAPIReferralPriceGateItem) { i.CustomerRevenue = "999" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := sampleGateInput(t)
			if tt.edit != nil {
				tt.edit(&in.Items[0])
				in.RequiredKeys[0] = in.Items[0].Key
			}
			r, err := EvaluateZTAPIReferralPriceGate(in)
			require.NoError(t, err)
			require.Equal(t, tt.edit == nil, r.Allowed, "%v", r.BlockedReasons)
		})
	}
}

func TestSampleReferralCNYUsesGrossPrincipalAndSettledCosts(t *testing.T) {
	in := sampleGateInput(t)
	p := ZTAPICNYReferralPolicy{CNYPerUnit: "7", FeeBPS: map[string]int{"wxpay": 500, "alipay": 500}}
	atFloor, err := EvaluateZTAPICNYReferralMargin(in, p, decimal.RequireFromString("6.8"))
	require.NoError(t, err)
	// Two observed Sol receipts are exactly on the gross-principal 10% line.
	require.True(t, atFloor.Equal(decimal.RequireFromString("0.10")), atFloor)
	_, err = EvaluateZTAPICNYReferralMargin(in, p, decimal.RequireFromString("6.8001"))
	require.ErrorIs(t, err, ErrZTAPIReferralNotReady)
}
