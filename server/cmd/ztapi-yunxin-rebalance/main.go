package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	driver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type rebalanceFlags struct {
	action         string
	configID       int
	operatorID     int
	dsn            string
	mysqlAddr      string
	attestPath     string
	sourceCommit   string
	transitionTTL  int64
}

func atomicWrite0600PreserveOwner(path string, payload []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("attestation target must be a regular 0600 file")
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".rebalance-attest-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := copyFileOwner(tmp, info); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func buildTargetGate(old model.ZTAPIReferralCostAttestation, requiredKeys []string, replacements map[string]model.ZTAPIReferralPriceGateItem) (model.ZTAPIReferralPriceGateInput, error) {
	byKey := make(map[string]model.ZTAPIReferralPriceGateItem, len(old.PriceGate.Items)+len(replacements))
	for _, it := range old.PriceGate.Items {
		byKey[it.Key] = it
	}
	for k, it := range replacements {
		byKey[k] = it
	}
	gate := old.PriceGate
	gate.RequiredKeys = append([]string(nil), requiredKeys...)
	gate.Items = make([]model.ZTAPIReferralPriceGateItem, 0, len(requiredKeys))
	for _, k := range requiredKeys {
		it, ok := byKey[k]
		if !ok {
			return gate, fmt.Errorf("missing referral price gate item for required key %q", k)
		}
		gate.Items = append(gate.Items, it)
	}
	sort.Slice(gate.Items, func(i, j int) bool { return gate.Items[i].Key < gate.Items[j].Key })
	verdict, err := model.EvaluateZTAPIReferralPriceGate(gate)
	if err != nil {
		return gate, err
	}
	if !verdict.Allowed || len(verdict.BlockedReasons) != 0 {
		return gate, fmt.Errorf("prospective referral price gate blocked: %s", strings.Join(verdict.BlockedReasons, "; "))
	}
	return gate, nil
}

func runRebalance(cfg rebalanceFlags) (map[string]any, error) {
	if cfg.action != "apply" && cfg.action != "restore" {
		return nil, errors.New("action must be apply or restore")
	}
	if cfg.attestPath == "" || cfg.dsn == "" || cfg.sourceCommit == "" {
		return nil, errors.New("dsn, attestation, and source-commit are required")
	}
	rawOld, err := os.ReadFile(cfg.attestPath)
	if err != nil {
		return nil, fmt.Errorf("read attestation: %w", err)
	}
	var oldProof model.ZTAPIReferralCostAttestation
	if err := common.Unmarshal(rawOld, &oldProof); err != nil {
		return nil, fmt.Errorf("decode attestation: %w", err)
	}

	parsedDSN, err := driver.ParseDSN(cfg.dsn)
	if err != nil || parsedDSN.Net != "tcp" {
		return nil, errors.New("invalid MySQL TCP DSN")
	}
	if cfg.mysqlAddr != "" {
		_, port, splitErr := net.SplitHostPort(parsedDSN.Addr)
		if splitErr != nil || net.ParseIP(cfg.mysqlAddr) == nil {
			return nil, errors.New("invalid mysql-addr")
		}
		parsedDSN.Addr = net.JoinHostPort(cfg.mysqlAddr, port)
	}
	parsedDSN.Timeout = 5 * time.Second
	parsedDSN.ReadTimeout = 10 * time.Second
	parsedDSN.WriteTimeout = 10 * time.Second

	common.UsingMySQL = true
	common.UsingSQLite = false
	_ = os.Setenv("ZTAPI_SOURCE_COMMIT", cfg.sourceCommit)
	_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", cfg.attestPath)
	_ = os.Setenv("ZTAPI_REFERRAL_WORKER_ENABLED", "true")
	model.ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	model.ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }

	db, err := gorm.Open(mysql.Open(parsedDSN.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	defer sqlDB.Close()
	model.DB = db

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	preHash, _, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	if err != nil {
		return nil, fmt.Errorf("pre-rebalance catalog identity: %w", err)
	}

	var sealedFinal model.ZTAPIReferralCostAttestation
	var targetHash string
	var requiredCount int

	checkAndStageAttestation := func(tx *gorm.DB) error {
		var idErr error
		var targetKeys []string
		targetHash, targetKeys, idErr = model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if idErr != nil {
			return fmt.Errorf("target catalog identity: %w", idErr)
		}
		replacements, repErr := model.BuildZTAPIYunxinRebalancePriceGateItems20261210(tx)
		if repErr != nil {
			return fmt.Errorf("derive rebalance price gate items: %w", repErr)
		}
		targetGate, gateErr := buildTargetGate(oldProof, targetKeys, replacements)
		if gateErr != nil {
			return gateErr
		}
		requiredCount = len(targetKeys)
		now := time.Now().UTC()
		ttl := cfg.transitionTTL
		if ttl <= 0 || ttl > 86400 {
			ttl = 1800
		}
		transition := oldProof
		if referralValidHash(preHash) {
			transition.CatalogSHA256 = preHash
		}
		transition.TransitionCatalogSHA256 = targetHash
		transition.TransitionExpiresAt = min(oldProof.ExpiresAt, now.Unix()+ttl)
		gateCopy := targetGate
		transition.TransitionPriceGate = &gateCopy

		encodedTransition, encErr := json.MarshalIndent(transition, "", "  ")
		if encErr != nil {
			return encErr
		}
		encodedTransition = append(encodedTransition, '\n')
		if writeErr := atomicWrite0600PreserveOwner(cfg.attestPath, encodedTransition); writeErr != nil {
			return fmt.Errorf("install transition attestation: %w", writeErr)
		}

		readinessInput, blockers, readyErr := model.ProductionZTAPIReferralReadiness(ctx, tx, now)
		if readyErr != nil || len(blockers) != 0 || !readinessInput.FinanceReady || !readinessInput.PlatformFeeKnown {
			return fmt.Errorf("prospective referral readiness failed (finance=%t blockers=%v err=%v)", readinessInput.FinanceReady, blockers, readyErr)
		}

		sealedFinal = oldProof
		sealedFinal.CatalogSHA256 = targetHash
		sealedFinal.PriceGate = targetGate
		sealedFinal.TransitionCatalogSHA256 = ""
		sealedFinal.TransitionExpiresAt = 0
		sealedFinal.TransitionPriceGate = nil
		return nil
	}

	var payload any
	if cfg.action == "apply" {
		res, applyErr := model.ApplyZTAPIYunxinRebalance20261210(ctx, cfg.operatorID, checkAndStageAttestation)
		if applyErr != nil {
			return nil, applyErr
		}
		payload = res
	} else {
		snap, restoreErr := model.RestoreZTAPIYunxinFullCostGuard20261210(ctx, cfg.operatorID, cfg.configID, checkAndStageAttestation)
		if restoreErr != nil {
			return nil, restoreErr
		}
		payload = map[string]any{"config_id": cfg.configID, "restored_snapshot_id": snap.ID, "new_version": snap.ModelVersion}
	}

	encodedFinal, err := json.MarshalIndent(sealedFinal, "", "  ")
	if err != nil {
		return nil, err
	}
	encodedFinal = append(encodedFinal, '\n')
	if err := atomicWrite0600PreserveOwner(cfg.attestPath, encodedFinal); err != nil {
		return nil, fmt.Errorf("seal final attestation: %w", err)
	}

	return map[string]any{
		"action":                cfg.action,
		"source_commit":         cfg.sourceCommit,
		"pre_catalog_sha256":    preHash,
		"final_catalog_sha256":  targetHash,
		"required_key_count":    requiredCount,
		"price_gate_allowed":    true,
		"result":                payload,
	}, nil
}

func referralValidHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func main() {
	var cfg rebalanceFlags
	flag.StringVar(&cfg.action, "action", "apply", "apply | restore")
	flag.IntVar(&cfg.configID, "config-id", 0, "Config ID (48 or 49) when -action=restore")
	flag.IntVar(&cfg.operatorID, "operator", 1, "Operator user ID")
	flag.StringVar(&cfg.dsn, "dsn", os.Getenv("SQL_DSN"), "MySQL TCP DSN")
	flag.StringVar(&cfg.mysqlAddr, "mysql-addr", "", "Optional MySQL IP override")
	flag.StringVar(&cfg.attestPath, "attestation", os.Getenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE"), "Path to 0600 attestation.json")
	flag.StringVar(&cfg.sourceCommit, "source-commit", os.Getenv("ZTAPI_SOURCE_COMMIT"), "Public source commit SHA")
	flag.Int64Var(&cfg.transitionTTL, "transition-ttl", 1800, "Transition window TTL seconds")
	flag.Parse()

	out, err := runRebalance(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ztapi-yunxin-rebalance error: %v\n", err)
		os.Exit(1)
	}
	raw, _ := common.Marshal(out)
	fmt.Println(string(raw))
}
