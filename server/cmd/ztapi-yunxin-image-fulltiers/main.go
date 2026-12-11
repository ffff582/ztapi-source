package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	driver "github.com/go-sql-driver/mysql"
	"github.com/shopspring/decimal"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type options struct {
	action, attestation, source, evidence, mysqlAddr string
	operator                                         int
}

type receipt struct {
	Action           string                                       `json:"action"`
	PreCatalogSHA    string                                       `json:"pre_catalog_sha256"`
	TargetCatalogSHA string                                       `json:"target_catalog_sha256"`
	RequiredKeyCount int                                          `json:"required_key_count"`
	PriceGateAllowed bool                                         `json:"price_gate_allowed"`
	PaidCalls        int                                          `json:"paidCalls"`
	Result           model.ZTAPIYunxinImageFullTierResult20261211 `json:"result"`
}

var safeCode = regexp.MustCompile(`^fulltiers_[a-z0-9_]{1,80}$`)

func main() {
	var o options
	flag.StringVar(&o.action, "action", "", "explicitly select preview or apply")
	flag.StringVar(&o.attestation, "attestation", "", "new release's sealed host attestation path")
	flag.StringVar(&o.source, "source-commit", "", "new running release's public source commit")
	flag.StringVar(&o.evidence, "yunxin-image-evidence", "", "private reviewed 11-call evidence file")
	flag.StringVar(&o.mysqlAddr, "mysql-addr", "", "optional numeric MySQL address override")
	flag.IntVar(&o.operator, "operator", 1, "catalog operator ID")
	flag.Parse()
	if flag.NArg() != 0 {
		fail(errors.New("fulltiers_unexpected_arguments"))
	}
	result, err := run(o)
	if err != nil {
		fail(err)
	}
	raw, err := common.Marshal(result)
	if err != nil {
		fail(errors.New("fulltiers_result_encoding_failed"))
	}
	fmt.Println(string(raw))
}

func fail(err error) {
	code := err.Error()
	if !safeCode.MatchString(code) {
		code = "fulltiers_transaction_blocked"
	}
	fmt.Fprintln(os.Stderr, code)
	os.Exit(1)
}

func run(o options) (receipt, error) {
	var result receipt
	if (o.action != "preview" && o.action != "apply") || o.operator <= 0 || !validSHA(o.source, 40) ||
		o.source == model.ZTAPIYunxinImageFullTierBaselineSource20261211 || !filepath.IsAbs(o.evidence) || o.evidence == o.attestation {
		return result, errors.New("fulltiers_invalid_arguments")
	}
	if err := validateCandidatePath(o.attestation); err != nil {
		return result, err
	}
	evidence, _, err := readPrivateFile(o.evidence, 512<<10)
	if err != nil {
		return result, errors.New("fulltiers_evidence_not_regular_or_private")
	}
	old, oldRaw, oldInfo, err := readSealedAttestation(o.attestation)
	if err != nil {
		return result, err
	}
	dsn, err := driver.ParseDSN(os.Getenv("ZTAPI_STABILITY_MYSQL_DSN"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName == "" || dsn.User == "" || dsn.Passwd == "" {
		return result, errors.New("fulltiers_requires_private_mysql_dsn")
	}
	if o.mysqlAddr != "" {
		_, port, err := net.SplitHostPort(dsn.Addr)
		if err != nil || net.ParseIP(o.mysqlAddr) == nil {
			return result, errors.New("fulltiers_invalid_mysql_address_override")
		}
		dsn.Addr = net.JoinHostPort(o.mysqlAddr, port)
	}
	dsn.Timeout, dsn.ReadTimeout, dsn.WriteTimeout = 5*time.Second, 60*time.Second, 60*time.Second
	common.UsingMySQL, common.UsingSQLite = true, false
	db, err := gorm.Open(mysql.Open(dsn.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return result, errors.New("fulltiers_database_unavailable")
	}
	conn, err := db.DB()
	if err != nil {
		return result, errors.New("fulltiers_database_unavailable")
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	model.DB = db.WithContext(ctx)

	// The release runbook independently verifies the actual main's finance and
	// worker probes. The one-shot process checks catalog and cost readiness only.
	model.ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	model.ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	for k, v := range map[string]string{
		"ZTAPI_REFERRAL_WORKER_ENABLED": "true", "ZTAPI_SOURCE_COMMIT": o.source,
		"ZTAPI_REFERRAL_COST_ATTESTATION_FILE": o.attestation,
	} {
		if os.Setenv(k, v) != nil {
			return result, errors.New("fulltiers_cli_environment_failed")
		}
	}

	return migrate(ctx, db, o, evidence, old, oldRaw, oldInfo)
}

func migrate(ctx context.Context, db *gorm.DB, o options, evidence []byte, old model.ZTAPIReferralCostAttestation, oldRaw []byte, oldInfo os.FileInfo) (receipt, error) {
	var out receipt
	preview := o.action == "preview"
	target, targetInfo := o.attestation, oldInfo
	if preview {
		f, err := os.CreateTemp(filepath.Dir(target), ".fulltiers-preview-*")
		if err != nil {
			return out, errors.New("fulltiers_preview_attestation_unavailable")
		}
		target = f.Name()
		defer os.Remove(target)
		if f.Close() != nil {
			return out, errors.New("fulltiers_preview_attestation_unavailable")
		}
		targetInfo, err = os.Lstat(target)
		if err != nil {
			return out, errors.New("fulltiers_preview_attestation_unavailable")
		}
	}
	preHash := old.CatalogSHA256
	var prospective, transitionRaw []byte
	var targetHash string
	var attemptedStage bool
	checkBaseline := func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		current, info, fileErr := readPrivateFile(o.attestation, maxAttestation)
		if err != nil || hash != preHash || validateUnchangedGate(old.PriceGate, keys) != nil ||
			fileErr != nil || !os.SameFile(oldInfo, info) || !bytes.Equal(current, oldRaw) || checkReady(ctx, tx) != nil {
			return errors.New("fulltiers_candidate_referral_baseline_not_verified")
		}
		return nil
	}
	checkAndStage := func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || !validSHA(hash, 64) || hash == preHash || validateUnchangedGate(old.PriceGate, keys) != nil {
			return errors.New("fulltiers_prospective_cost_identity_failed")
		}
		targetHash = hash
		final, transition := old, old
		final.CatalogSHA256 = hash
		transition.TransitionCatalogSHA256 = hash
		transition.TransitionPriceGate = &old.PriceGate
		transition.TransitionExpiresAt = min(old.ExpiresAt, time.Now().Add(30*time.Minute).Unix())
		prospective, err = encodeAttestation(final)
		if err != nil {
			return err
		}
		transitionRaw, err = encodeAttestation(transition)
		if err != nil {
			return err
		}
		attemptedStage = true
		if err := atomicReplace(target, targetInfo, transitionRaw); err != nil {
			return errors.New("fulltiers_transition_write_failed")
		}
		if os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", target) != nil {
			return errors.New("fulltiers_cli_environment_failed")
		}
		defer os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", o.attestation)
		return checkReady(ctx, tx)
	}

	result, err := model.ApplyZTAPIYunxinImageFullTier20261211(ctx, o.operator, evidence, preview, checkBaseline, checkAndStage)
	if err != nil {
		if attemptedStage && !preview {
			recoverCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			current, keys, readErr := model.ZTAPIReferralCatalogIdentity(recoverCtx, db)
			if readErr != nil || current != preHash || !slices.Equal(keys, old.PriceGate.RequiredKeys) {
				return out, errors.New("fulltiers_commit_uncertain_inspect_candidate_attestation")
			}
			payload, info, readErr := readPrivateFile(target, maxAttestation)
			if readErr != nil || (!bytes.Equal(payload, oldRaw) && !bytes.Equal(payload, transitionRaw)) {
				return out, errors.New("fulltiers_candidate_attestation_state_uncertain")
			}
			if bytes.Equal(payload, transitionRaw) && atomicReplace(target, info, oldRaw) != nil {
				return out, errors.New("fulltiers_baseline_attestation_restore_failed")
			}
		}
		return out, err
	}
	if preview {
		if err := checkBaseline(db); err != nil {
			return out, errors.New("fulltiers_preview_baseline_not_restored")
		}
	} else {
		payload, info, err := readPrivateFile(target, maxAttestation)
		if err != nil || !bytes.Equal(payload, transitionRaw) || atomicReplace(target, info, prospective) != nil {
			return out, errors.New("fulltiers_commit_seal_uncertain_inspect_candidate_attestation")
		}
		if err := checkReady(ctx, db); err != nil {
			return out, errors.New("fulltiers_committed_catalog_readiness_failed")
		}
	}
	return receipt{Action: o.action, PreCatalogSHA: preHash, TargetCatalogSHA: targetHash, RequiredKeyCount: len(old.PriceGate.RequiredKeys),
		PriceGateAllowed: true, PaidCalls: 0, Result: result}, nil
}

func validateUnchangedGate(gate model.ZTAPIReferralPriceGateInput, keys []string) error {
	if !slices.Equal(gate.RequiredKeys, keys) {
		return errors.New("fulltiers_required_cost_keys_changed")
	}
	reviewed, err := model.BuildZTAPIYunxinImagePriceGate20261211()
	if err != nil || len(reviewed) != 15 {
		return errors.New("fulltiers_reviewed_cost_keys_unavailable")
	}
	for _, current := range gate.Items {
		want, ok := reviewed[current.Key]
		if !ok {
			continue
		}
		if !slices.Contains(keys, current.Key) || !sameDecimal(current.CustomerRevenue, want.CustomerRevenue) ||
			!sameDecimal(current.SupplierCostUpperBound, want.SupplierCostUpperBound) {
			return errors.New("fulltiers_reviewed_cost_price_mismatch")
		}
		delete(reviewed, current.Key)
	}
	if len(reviewed) != 0 {
		return errors.New("fulltiers_reviewed_cost_evidence_missing")
	}
	out, err := model.EvaluateZTAPIReferralPriceGate(gate)
	if err != nil || !out.Allowed || len(out.BlockedReasons) != 0 {
		return errors.New("fulltiers_referral_margin_gate_blocked")
	}
	return nil
}

func checkReady(ctx context.Context, db *gorm.DB) error {
	in, blockers, err := model.ProductionZTAPIReferralReadiness(ctx, db, time.Now().UTC())
	if err != nil || len(blockers) != 0 || !in.FinanceReady || !in.WorkerReady || !in.PlatformFeeKnown {
		return errors.New("fulltiers_referral_cost_readiness_blocked")
	}
	out, err := model.EvaluateZTAPIReferralPriceGate(in.PriceGate)
	if err != nil || !out.Allowed || len(out.BlockedReasons) != 0 {
		return errors.New("fulltiers_referral_margin_gate_blocked")
	}
	return nil
}

func sameDecimal(a, b string) bool {
	x, errX := decimal.NewFromString(a)
	y, errY := decimal.NewFromString(b)
	return errX == nil && errY == nil && x.Equal(y)
}

func validSHA(s string, size int) bool {
	decoded, err := hex.DecodeString(s)
	return len(s) == size && err == nil && hex.EncodeToString(decoded) == s
}
