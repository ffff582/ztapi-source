package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func priced(key, cost string) model.ZTAPIReferralPriceGateItem {
	return model.ZTAPIReferralPriceGateItem{Key: key, SupplierCostUpperBound: cost, CustomerRevenue: "10",
		UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "reviewed quote",
		ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true}
}

func TestZTAPIStabilityGateReplacesAndRetiresOnlyProspectiveKeys(t *testing.T) {
	old := model.ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "frozen", RequiredKeys: []string{"backup", "retired"},
		Items: []model.ZTAPIReferralPriceGateItem{priced("backup", "5"), priced("retired", "6")}}
	newItems := map[string]model.ZTAPIReferralPriceGateItem{"primary": priced("primary", "6")}
	newGate, err := buildTargetGate(old, []string{"backup", "primary"}, newItems)
	require.NoError(t, err)
	require.Equal(t, []string{"backup", "primary"}, newGate.RequiredKeys)
	require.Equal(t, []model.ZTAPIReferralPriceGateItem{priced("backup", "5"), priced("primary", "6")}, newGate.Items)
	require.Equal(t, []string{"backup", "retired"}, old.RequiredKeys)
	_, err = buildTargetGate(old, []string{"backup", "primary"}, nil)
	require.ErrorContains(t, err, "required_catalog_cost_evidence_missing")
	newItems["primary"] = priced("primary", "9")
	_, err = buildTargetGate(old, []string{"backup", "primary"}, newItems)
	require.ErrorContains(t, err, "prospective_referral_margin_below_floor")
}

func TestZTAPIStabilityAtomicAttestationPrivateAndReplaced(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "attestation.json")
	require.NoError(t, os.WriteFile(p, []byte("old"), 0o600))
	info, err := os.Stat(p)
	require.NoError(t, err)
	require.NoError(t, atomicWrite0600PreserveOwner(p, []byte("transition")))
	current, err := os.Stat(p)
	require.NoError(t, err)
	require.True(t, safePermissions(current))
	if runtime.GOOS != "windows" {
		require.False(t, os.SameFile(info, current))
	}
	actual, err := os.ReadFile(p)
	require.NoError(t, err)
	require.Equal(t, "transition", string(actual))
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, files, 1)
}
