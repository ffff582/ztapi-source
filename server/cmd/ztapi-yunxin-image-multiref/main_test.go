package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func multiRefGateFixture(t *testing.T) model.ZTAPIReferralPriceGateInput {
	t.Helper()
	items, err := model.BuildZTAPIYunxinImagePriceGate20261211()
	require.NoError(t, err)
	gate := model.ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "fixture"}
	var template model.ZTAPIReferralPriceGateItem
	for key, item := range items {
		gate.RequiredKeys = append(gate.RequiredKeys, key)
		gate.Items = append(gate.Items, item)
		template = item
	}
	for i := len(items); i < 206; i++ {
		template.Key = fmt.Sprintf("fixture/%03d", i)
		gate.RequiredKeys = append(gate.RequiredKeys, template.Key)
		gate.Items = append(gate.Items, template)
	}
	sort.Strings(gate.RequiredKeys)
	return gate
}

func TestMultiRefRequiresExact206CostKeys(t *testing.T) {
	gate := multiRefGateFixture(t)
	keys := slices.Clone(gate.RequiredKeys)
	require.NoError(t, validateUnchangedGate(gate, keys))
	require.Error(t, validateUnchangedGate(gate, keys[:205]))
	keys[0] = "fixture/changed"
	require.Error(t, validateUnchangedGate(gate, keys))
	gate.Items[0].SupplierCostUpperBound = "0"
	require.Error(t, validateUnchangedGate(gate, gate.RequiredKeys))
}

func TestMultiRefPinsCommittedFullTierPublication(t *testing.T) {
	baseline := []productionPublication{
		{ConfigID: 85, SnapshotID: 1718, Version: 31, PriceSourceID: 1949},
		{ConfigID: 119, SnapshotID: 1719, Version: 3, PriceSourceID: 1950},
		{ConfigID: 120, SnapshotID: 1720, Version: 3, PriceSourceID: 1951},
	}
	require.NoError(t, validateProductionPublication(baseline))
	require.Error(t, validateProductionPublication(baseline[:2]))
	for _, rewrite := range []func(*productionPublication){
		func(p *productionPublication) { p.SnapshotID = 1715 },
		func(p *productionPublication) { p.Version++ },
		func(p *productionPublication) { p.PriceSourceID++ },
	} {
		drifted := slices.Clone(baseline)
		rewrite(&drifted[0])
		require.Error(t, validateProductionPublication(drifted))
	}
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "publication.db")), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, db.Exec("CREATE TABLE ztapi_model_configs (id INTEGER PRIMARY KEY, publication_snapshot_id INTEGER, version INTEGER, published BOOLEAN)").Error)
	require.NoError(t, db.Exec("CREATE TABLE ztapi_model_publication_snapshots (id INTEGER PRIMARY KEY, model_config_id INTEGER, model_version INTEGER, price_source_id INTEGER)").Error)
	for _, item := range baseline {
		require.NoError(t, db.Exec("INSERT INTO ztapi_model_configs VALUES (?, ?, ?, ?)", item.ConfigID, item.SnapshotID, item.Version, true).Error)
		require.NoError(t, db.Exec("INSERT INTO ztapi_model_publication_snapshots VALUES (?, ?, ?, ?)", item.SnapshotID, item.ConfigID, item.Version, item.PriceSourceID).Error)
	}
	require.NoError(t, checkProductionPublication(db))
	require.NoError(t, db.Exec("UPDATE ztapi_model_configs SET publication_snapshot_id = 1715 WHERE id = 85").Error)
	require.ErrorContains(t, checkProductionPublication(db), "baseline_changed")
}

func TestMultiRefAttestationPhasesPreserveGateAndExpiry(t *testing.T) {
	now := time.Unix(1_797_000_000, 0)
	old := model.ZTAPIReferralCostAttestation{
		Version: 1, CatalogSHA256: strings.Repeat("a", 64), PriceGate: multiRefGateFixture(t),
		VerifiedAt: now.Add(-time.Hour).Unix(), ExpiresAt: now.Add(20 * time.Minute).Unix(),
	}
	newHash := strings.Repeat("b", 64)
	transition, sealed, err := attestationPhases(old, newHash, now)
	require.NoError(t, err)
	require.Equal(t, old.CatalogSHA256, transition.CatalogSHA256)
	require.Equal(t, newHash, transition.TransitionCatalogSHA256)
	require.Equal(t, &old.PriceGate, transition.TransitionPriceGate)
	require.Equal(t, old.ExpiresAt, transition.TransitionExpiresAt)
	require.Equal(t, old.PriceGate, transition.PriceGate)
	want := old
	want.CatalogSHA256 = newHash
	require.Equal(t, want, sealed)
	_, _, err = attestationPhases(old, old.CatalogSHA256, now)
	require.Error(t, err)
	old.ExpiresAt = now.Add(time.Second).Unix()
	_, _, err = attestationPhases(old, newHash, now)
	require.Error(t, err)
}

func TestMultiRefOnlyReplacesIndependentCandidate(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "yunxin-image3-multiref-test", "cost")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "attestation.json")
	require.NoError(t, os.WriteFile(path, []byte("baseline"), 0o600))
	require.NoError(t, validateCandidatePath(path))
	require.Error(t, validateCandidatePath(filepath.Join(root, "yunxin-image3-fulltiers-test", "cost", "attestation.json")))
	_, oldInfo, err := readPrivateFile(path, maxAttestation)
	require.NoError(t, err)
	link := filepath.Join(root, "hardlink")
	require.NoError(t, os.Link(path, link))
	require.Error(t, atomicReplace(path, oldInfo, []byte("transition")))
	require.NoError(t, os.Remove(link))
	require.NoError(t, atomicReplace(path, oldInfo, []byte("transition")))
	require.Error(t, atomicReplace(path, oldInfo, []byte("stale writer")))
	raw, info, err := readPrivateFile(path, maxAttestation)
	require.NoError(t, err)
	require.Equal(t, "transition", string(raw))
	require.NoError(t, atomicReplace(path, info, []byte("sealed")))
	raw, _, err = readPrivateFile(path, maxAttestation)
	require.NoError(t, err)
	require.Equal(t, "sealed", string(raw))
}
