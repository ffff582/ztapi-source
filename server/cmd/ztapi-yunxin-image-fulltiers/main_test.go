package main

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestFullTiersGateRetainsExistingPriceKeys(t *testing.T) {
	items, err := model.BuildZTAPIYunxinImagePriceGate20261211()
	require.NoError(t, err)
	gate := model.ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "fixture"}
	for key, item := range items {
		gate.RequiredKeys = append(gate.RequiredKeys, key)
		gate.Items = append(gate.Items, item)
	}
	sort.Strings(gate.RequiredKeys)
	require.NoError(t, validateUnchangedGate(gate, slices.Clone(gate.RequiredKeys)))
	require.Error(t, validateUnchangedGate(gate, gate.RequiredKeys[:14]))
	gate.Items[0].SupplierCostUpperBound = "0"
	require.Error(t, validateUnchangedGate(gate, gate.RequiredKeys))
}

func TestFullTiersAttestationReplacesOnlyCandidate(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "yunxin-image3-fulltiers-test", "cost")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "attestation.json")
	require.NoError(t, os.WriteFile(path, []byte("baseline"), 0o600))
	_, baseline, err := readPrivateFile(path, maxAttestation)
	require.NoError(t, err)
	historical := filepath.Join(root, "attestation.json")
	require.NoError(t, os.Link(path, historical))
	_, _, err = readPrivateFile(path, maxAttestation)
	require.Error(t, err)
	require.NoError(t, os.Remove(historical))
	require.NoError(t, atomicReplace(path, baseline, []byte("transition")))
	_, transition, err := readPrivateFile(path, maxAttestation)
	require.NoError(t, err)
	require.False(t, os.SameFile(baseline, transition))
	require.Error(t, atomicReplace(path, baseline, []byte("stale writer")))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "transition", string(raw))
	require.NoError(t, validateCandidatePath(path))
	require.Error(t, validateCandidatePath(filepath.Join(root, "glm53-flash-20261111-r1", "cost", "attestation.json")))
}
