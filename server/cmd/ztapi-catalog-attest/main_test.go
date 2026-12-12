package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestParseExcludeIDs(t *testing.T) {
	ids, err := parseExcludeIDs("")
	require.NoError(t, err)
	require.Equal(t, []int{-1}, ids)

	ids, err = parseExcludeIDs("85, 45, 61, 45")
	require.NoError(t, err)
	require.Equal(t, []int{45, 61, 85}, ids)

	_, err = parseExcludeIDs("0")
	require.Error(t, err)
	_, err = parseExcludeIDs("abc")
	require.Error(t, err)
}

func TestBuildUpdatedAttestationModesAndAtomicWrite(t *testing.T) {
	gate := model.ZTAPIReferralPriceGateInput{
		CatalogComplete: true,
		CatalogEvidence: "reviewed-test",
		RequiredKeys:    []string{"hosted-tools/search"},
		Items: []model.ZTAPIReferralPriceGateItem{{
			Key:                    "hosted-tools/search",
			CustomerRevenue:        "1.00",
			SupplierCostUpperBound: "0.50",
			UsageUpperBound:        "1",
			BonusRate:              "0",
			GroupMultiplier:        "1",
			CashMultiplier:         "1",
			PlatformFee:            "0.05",
			Evidence:               "test",
			ModelMappingKnown:      true,
			CostKnown:              true,
			UsageKnown:             true,
			PlatformFeeKnown:       true,
		}},
	}
	old := model.ZTAPIReferralCostAttestation{
		Version:       1,
		CatalogSHA256: "aaaa",
		VerifiedAt:    1000,
		ExpiresAt:     5000,
		PriceGate:     gate,
	}

	trans, err := buildUpdatedAttestation(old, "bbbb", "cccc", gate, "transition", 2000, 600)
	require.NoError(t, err)
	require.Equal(t, "bbbb", trans.CatalogSHA256)
	require.Equal(t, "cccc", trans.TransitionCatalogSHA256)
	require.Equal(t, int64(2600), trans.TransitionExpiresAt)
	require.NotNil(t, trans.TransitionPriceGate)

	fin, err := buildUpdatedAttestation(trans, "bbbb", "cccc", gate, "final", 2100, 600)
	require.NoError(t, err)
	require.Equal(t, "cccc", fin.CatalogSHA256)
	require.Empty(t, fin.TransitionCatalogSHA256)
	require.Zero(t, fin.TransitionExpiresAt)
	require.Nil(t, fin.TransitionPriceGate)

	_, err = buildUpdatedAttestation(old, "bbbb", "cccc", gate, "final", 6000, 600)
	require.Error(t, err)

	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		target := filepath.Join(dir, "attestation.json")
		require.NoError(t, os.WriteFile(target, []byte("{}\n"), 0o600))
		require.NoError(t, atomicReplacePreserveStat(target, []byte("{\"ok\":true}\n")))
		st, err := os.Stat(target)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	}
}
