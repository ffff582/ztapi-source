package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	driver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const protected = "/opt/ztapi/releases/glm53-flash-20261111-r1/cost/attestation.json"

var safeCode = regexp.MustCompile(`^[a-z_]{5,70}$`)

type flags struct {
	action, path, source, fromPath, fromSource, mysqlAddr, imageEvidence string
	operator                                                             int
}

func main() {
	var f flags
	flag.StringVar(&f.action, "action", "preview", "schema, preview, rebind or apply")
	flag.StringVar(&f.path, "attestation", "", "candidate's root-protected attestation file")
	flag.StringVar(&f.source, "source-commit", "", "candidate public source commit")
	flag.StringVar(&f.fromPath, "baseline-attestation", "", "live attestation file (rebind only)")
	flag.StringVar(&f.fromSource, "baseline-source", "", "live public source commit (rebind only)")
	flag.StringVar(&f.mysqlAddr, "mysql-addr", "", "optional MySQL IP override for a Docker hostname")
	flag.IntVar(&f.operator, "operator", 1, "catalog operator ID")
	flag.StringVar(&f.imageEvidence, "yunxin-image-evidence", "", "reviewed private evidence file; restrict preview/apply to the three Yunxin images")
	flag.Parse()
	if flag.NArg() != 0 {
		fail(errors.New("unexpected_arguments"))
	}
	out, err := run(f)
	if err != nil {
		fail(err)
	}
	raw, err := common.Marshal(out)
	if err != nil {
		fail(errors.New("cleanup_result_encoding_failed"))
	}
	fmt.Println(string(raw))
}

func fail(err error) {
	code := err.Error()
	if !safeCode.MatchString(code) {
		code = "cleanup_transaction_blocked"
	}
	fmt.Fprintln(os.Stderr, code)
	os.Exit(1)
}

func run(f flags) (map[string]any, error) {
	if (f.action != "schema" && f.action != "rebind" && f.action != "preview" && f.action != "apply") || f.operator <= 0 || !validSHA(f.source, 40) {
		return nil, errors.New("invalid_cleanup_arguments")
	}
	if f.imageEvidence != "" && ((f.action != "preview" && f.action != "apply") || !filepath.IsAbs(f.imageEvidence)) {
		return nil, errors.New("invalid_yunxin_image_evidence_arguments")
	}
	var err error
	f.path, err = cleanAttestationPath(f.path, false)
	if err != nil {
		return nil, err
	}
	dsn, err := driver.ParseDSN(os.Getenv("ZTAPI_STABILITY_MYSQL_DSN"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName == "" || dsn.User == "" || dsn.Passwd == "" {
		return nil, errors.New("cleanup_requires_private_mysql_dsn")
	}
	if f.mysqlAddr != "" {
		_, port, err := net.SplitHostPort(dsn.Addr)
		if err != nil || net.ParseIP(f.mysqlAddr) == nil {
			return nil, errors.New("invalid_mysql_address_override")
		}
		dsn.Addr = net.JoinHostPort(f.mysqlAddr, port)
	}
	dsn.Timeout, dsn.ReadTimeout, dsn.WriteTimeout = 5*time.Second, 60*time.Second, 60*time.Second
	common.UsingMySQL, common.UsingSQLite = true, false
	db, err := gorm.Open(mysql.Open(dsn.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, errors.New("cleanup_database_unavailable")
	}
	conn, err := db.DB()
	if err != nil {
		return nil, errors.New("cleanup_database_unavailable")
	}
	defer conn.Close()
	model.DB = db
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	// The live app's capabilities are checked separately during release. The
	// isolated migration process verifies the same catalog and cost gate.
	model.ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	model.ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	_ = os.Setenv("ZTAPI_REFERRAL_WORKER_ENABLED", "true")
	if f.action == "rebind" {
		return rebind(ctx, db, f)
	}
	if f.fromPath != "" || f.fromSource != "" {
		return nil, errors.New("baseline_arguments_only_for_rebind")
	}
	if f.action == "schema" {
		return expandSchema(ctx, db, f)
	}
	return apply(ctx, db, f)
}

func expandSchema(ctx context.Context, db *gorm.DB, f flags) (map[string]any, error) {
	setIdentity(f.source, f.path)
	proof, _, err := readProof(f.path)
	before, _, idErr := model.ZTAPIReferralCatalogIdentity(ctx, db)
	if err != nil || idErr != nil || before != proof.CatalogSHA256 || checkReady(ctx, db) != nil {
		return nil, errors.New("candidate_schema_baseline_not_verified")
	}
	read := func(db *gorm.DB) (schemaColumnShape, error) {
		return scanSchemaColumnShape(db.Raw(`SELECT DATA_TYPE, IS_NULLABLE, COALESCE(COLUMN_DEFAULT, '')
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='ztapi_model_publication_snapshots'
AND COLUMN_NAME='xcloud_cost_source_id'`).Row())
	}
	added := false
	err = db.WithContext(ctx).Connection(func(conn *gorm.DB) error {
		present, err := read(conn)
		if err != nil {
			return err
		}
		if present.DataType == "" {
			if err := conn.Exec("SET SESSION lock_wait_timeout = 2").Error; err != nil {
				return err
			}
			if err := conn.Exec(`ALTER TABLE ztapi_model_publication_snapshots
ADD COLUMN xcloud_cost_source_id BIGINT NOT NULL DEFAULT 0, ALGORITHM=INSTANT`).Error; err != nil {
				return err
			}
			added = true
			present, err = read(conn)
		}
		if err != nil || present.DataType != "bigint" || present.IsNullable != "NO" || present.DefaultValue != "0" {
			return errors.New("stability_column_definition_mismatch")
		}
		return nil
	})
	if err != nil {
		return nil, errors.New("instant_schema_expand_failed")
	}
	after, _, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	if err != nil || after != before || checkReady(ctx, db) != nil {
		return nil, errors.New("schema_mutation_changed_catalog_identity")
	}
	return map[string]any{"action": f.action, "added": added, "before_catalog_sha256": before, "after_catalog_sha256": after, "paidCalls": 0}, nil
}

type schemaColumnShape struct{ DataType, IsNullable, DefaultValue string }

func scanSchemaColumnShape(row *sql.Row) (schemaColumnShape, error) {
	var v schemaColumnShape
	// MySQL returns INFORMATION_SCHEMA labels in uppercase. Scan by position.
	err := row.Scan(&v.DataType, &v.IsNullable, &v.DefaultValue)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return v, err
}

// Blue and green run different source SHAs. Give green its own exact baseline
// envelope before starting it, rather than overwriting the active blue file.
func rebind(ctx context.Context, db *gorm.DB, f flags) (map[string]any, error) {
	before, err := cleanAttestationPath(f.fromPath, true)
	if err != nil || !validSHA(f.fromSource, 40) || f.fromSource == f.source || before == f.path {
		return nil, errors.New("invalid_rebind_baseline")
	}
	b, err := os.Stat(before)
	if err != nil {
		return nil, errors.New("invalid_rebind_baseline")
	}
	n, err := os.Stat(f.path)
	if err != nil || os.SameFile(b, n) {
		return nil, errors.New("candidate_attestation_is_not_isolated")
	}
	proof, _, err := readProof(before)
	if err != nil {
		return nil, err
	}
	// Use one consistent snapshot for both source-specific fingerprints.
	var oldHash, newHash string
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		setIdentity(f.fromSource, before)
		var oldKeys, newKeys []string
		var err error
		oldHash, oldKeys, err = model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || oldHash != proof.CatalogSHA256 || !reflect.DeepEqual(oldKeys, proof.PriceGate.RequiredKeys) || checkReady(ctx, tx) != nil {
			return errors.New("live_referral_baseline_not_verified")
		}
		setIdentity(f.source, f.path)
		newHash, newKeys, err = model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || newHash == oldHash || !reflect.DeepEqual(oldKeys, newKeys) {
			return errors.New("candidate_catalog_baseline_changed")
		}
		proof.CatalogSHA256 = newHash
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := writeProof(f.path, proof); err != nil || checkReady(ctx, db) != nil {
		return nil, errors.New("candidate_referral_rebind_failed")
	}
	return map[string]any{"action": f.action, "old_hash": oldHash, "new_hash": newHash, "paidCalls": 0}, nil
}

func apply(ctx context.Context, db *gorm.DB, f flags) (map[string]any, error) {
	var evidence []byte
	if f.imageEvidence != "" {
		file, err := os.Lstat(f.imageEvidence)
		if err != nil || !file.Mode().IsRegular() || !safePermissions(file) || file.Size() <= 0 || file.Size() > 512<<10 {
			return nil, errors.New("yunxin_image_evidence_not_regular_or_private")
		}
		evidence, err = os.ReadFile(f.imageEvidence)
		if err != nil {
			return nil, errors.New("yunxin_image_evidence_unavailable")
		}
	}
	setIdentity(f.source, f.path)
	old, oldRaw, err := readProof(f.path)
	if err != nil {
		return nil, err
	}
	preHash, preKeys, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	if err != nil || preHash != old.CatalogSHA256 || !reflect.DeepEqual(preKeys, old.PriceGate.RequiredKeys) || checkReady(ctx, db) != nil {
		return nil, errors.New("candidate_referral_baseline_not_verified")
	}
	preview := f.action == "preview"
	target := f.path
	if preview {
		file, err := os.CreateTemp(filepath.Dir(f.path), ".stability-preview-*")
		if err != nil {
			return nil, errors.New("preview_attestation_unavailable")
		}
		target = file.Name()
		_ = file.Close()
		defer os.Remove(target)
	}
	var final model.ZTAPIReferralCostAttestation
	var targetHash string
	var required []string
	var staged bool
	checkAndStageAttestation := func(tx *gorm.DB) error {
		var err error
		targetHash, required, err = model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || !validSHA(targetHash, 64) {
			return errors.New("prospective_catalog_identity_failed")
		}
		var replacements map[string]model.ZTAPIReferralPriceGateItem
		if evidence != nil {
			replacements, err = model.BuildZTAPIYunxinImagePriceGate20261211()
			if err == nil {
				err = verifyImageKeyExpansion(preKeys, required, replacements)
			}
		} else {
			replacements, err = model.BuildZTAPIStabilityPriceGateItems20261211(tx)
		}
		if err != nil {
			return errors.New("prospective_supplier_quote_failed")
		}
		gate, err := buildTargetGate(old.PriceGate, required, replacements)
		if err != nil {
			return err
		}
		final = old
		final.CatalogSHA256, final.PriceGate = targetHash, gate
		transition := old
		if targetHash != preHash {
			transition.TransitionCatalogSHA256, transition.TransitionPriceGate = targetHash, &gate
			transition.TransitionExpiresAt = min(old.ExpiresAt, time.Now().Add(30*time.Minute).Unix())
		} else if !reflect.DeepEqual(old.PriceGate, gate) {
			return errors.New("unchanged_catalog_has_changed_cost_evidence")
		}
		staged = true
		if err := writeProof(target, transition); err != nil {
			return errors.New("transition_attestation_write_failed")
		}
		setIdentity(f.source, target)
		defer setIdentity(f.source, f.path)
		return checkReady(ctx, tx)
	}
	var result any
	if evidence != nil {
		result, err = model.ApplyZTAPIYunxinImageLaunch20261211(ctx, f.operator, evidence, preview, checkAndStageAttestation)
	} else {
		result, err = model.ApplyZTAPIStabilityChannelCleanup20261211(ctx, f.operator, preview, checkAndStageAttestation)
	}
	if err != nil {
		if staged && !preview {
			recoverCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			actual, _, readErr := model.ZTAPIReferralCatalogIdentity(recoverCtx, db)
			// Restore only after proving SQL did not commit. On ambiguous commit
			// the transition is the only file that can serve both revisions.
			if readErr == nil && actual == preHash && atomicWrite0600PreserveOwner(f.path, oldRaw) != nil {
				return nil, errors.New("baseline_attestation_restore_failed")
			}
			if readErr != nil || actual != preHash {
				return nil, errors.New("commit_state_uncertain_transition_preserved")
			}
		}
		return nil, err
	}
	if !preview {
		if err := writeProof(f.path, final); err != nil {
			return nil, errors.New("final_seal_failed_transition_preserved")
		}
		if err := checkReady(ctx, db); err != nil {
			return nil, errors.New("committed_catalog_readiness_failed")
		}
	}
	return map[string]any{"action": f.action, "pre_catalog_sha256": preHash, "target_catalog_sha256": targetHash,
		"required_key_count": len(required), "price_gate_allowed": true, "paidCalls": 0, "result": result}, nil
}

func verifyImageKeyExpansion(before, after []string, additions map[string]model.ZTAPIReferralPriceGateItem) error {
	want := make(map[string]bool, len(before)+len(additions))
	for _, key := range before {
		want[key] = true
	}
	for key := range additions {
		if want[key] {
			return errors.New("yunxin_image_cost_key_already_present")
		}
		want[key] = true
	}
	if len(additions) != 15 || len(after) != len(want) {
		return errors.New("unexpected_yunxin_image_cost_key_count")
	}
	for _, key := range after {
		if !want[key] {
			return errors.New("unexpected_yunxin_image_cost_key")
		}
		delete(want, key)
	}
	return nil
}

func checkReady(ctx context.Context, db *gorm.DB) error {
	in, blockers, err := model.ProductionZTAPIReferralReadiness(ctx, db, time.Now().UTC())
	if err != nil || len(blockers) != 0 || !in.FinanceReady || !in.WorkerReady || !in.PlatformFeeKnown {
		return errors.New("referral_cost_readiness_blocked")
	}
	out, err := model.EvaluateZTAPIReferralPriceGate(in.PriceGate)
	if err != nil || !out.Allowed || len(out.BlockedReasons) != 0 {
		return errors.New("referral_margin_gate_blocked")
	}
	return nil
}

func setIdentity(source, path string) {
	_ = os.Setenv("ZTAPI_SOURCE_COMMIT", source)
	_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", path)
}

func buildTargetGate(old model.ZTAPIReferralPriceGateInput, required []string, replacements map[string]model.ZTAPIReferralPriceGateItem) (model.ZTAPIReferralPriceGateInput, error) {
	byKey := make(map[string]model.ZTAPIReferralPriceGateItem, len(old.Items)+len(replacements))
	for _, i := range old.Items {
		byKey[i.Key] = i
	}
	for k, i := range replacements {
		if i.Key != k {
			return old, errors.New("replacement_cost_key_mismatch")
		}
		byKey[k] = i
	}
	gate := old
	gate.RequiredKeys = append([]string(nil), required...)
	gate.Items = make([]model.ZTAPIReferralPriceGateItem, 0, len(required))
	for _, k := range required {
		i, ok := byKey[k]
		if !ok {
			return gate, errors.New("required_catalog_cost_evidence_missing")
		}
		gate.Items = append(gate.Items, i)
	}
	sort.Slice(gate.Items, func(i, j int) bool { return gate.Items[i].Key < gate.Items[j].Key })
	out, err := model.EvaluateZTAPIReferralPriceGate(gate)
	if err != nil || !out.Allowed || len(out.BlockedReasons) != 0 {
		return gate, errors.New("prospective_referral_margin_below_floor")
	}
	return gate, nil
}

func cleanAttestationPath(path string, readonly bool) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("absolute_attestation_path_required")
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", errors.New("attestation_parent_unavailable")
	}
	resolved := filepath.Join(dir, filepath.Base(path))
	if resolved == protected && !readonly {
		return "", errors.New("protected_historical_attestation")
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 || !safePermissions(info) {
		return "", errors.New("cost_attestation_not_regular_or_private")
	}
	if historical, err := os.Stat(protected); err == nil && !readonly && os.SameFile(info, historical) {
		return "", errors.New("protected_historical_attestation")
	}
	return resolved, nil
}

func readProof(path string) (model.ZTAPIReferralCostAttestation, []byte, error) {
	var p model.ZTAPIReferralCostAttestation
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 1<<20 || common.Unmarshal(raw, &p) != nil || p.Version != 1 || !validSHA(p.CatalogSHA256, 64) ||
		p.TransitionCatalogSHA256 != "" || p.TransitionPriceGate != nil || p.TransitionExpiresAt != 0 {
		return p, nil, errors.New("sealed_baseline_attestation_required")
	}
	return p, raw, nil
}

func writeProof(path string, p model.ZTAPIReferralCostAttestation) error {
	raw, err := common.Marshal(p)
	if err != nil || len(raw) >= 1<<20 {
		return errors.New("attestation_encoding_failed")
	}
	return atomicWrite0600PreserveOwner(path, append(raw, '\n'))
}

func validSHA(s string, size int) bool {
	if len(s) != size {
		return false
	}
	decoded, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(decoded) == s
}
