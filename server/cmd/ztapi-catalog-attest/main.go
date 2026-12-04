package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	driver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type attestConfig struct {
	mode           string
	dsn            string
	mysqlAddr      string
	attestPath     string
	sourceCommit   string
	excludeRaw     string
	extraItemsPath string
	ttlSeconds     int64
}

func parseExcludeIDs(raw string) ([]int, error) {
	if strings.TrimSpace(raw) == "" {
		return []int{-1}, nil
	}
	var ids []int
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.Atoi(part)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid config id %q", part)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return []int{-1}, nil
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func deriveAttestedGate(proof model.ZTAPIReferralCostAttestation, requiredKeys []string) (model.ZTAPIReferralPriceGateInput, error) {
	gate := proof.PriceGate
	gate.RequiredKeys = requiredKeys
	gate.Items = nil
	required := make(map[string]bool, len(requiredKeys))
	for _, key := range requiredKeys {
		required[key] = true
	}
	for _, item := range proof.PriceGate.Items {
		if required[item.Key] {
			gate.Items = append(gate.Items, item)
		}
	}
	report, err := model.EvaluateZTAPIReferralPriceGate(gate)
	if err != nil {
		return gate, err
	}
	if !report.Allowed || len(report.BlockedReasons) != 0 {
		return gate, fmt.Errorf("price gate blocked: %s", strings.Join(report.BlockedReasons, "; "))
	}
	return gate, nil
}

func buildUpdatedAttestation(old model.ZTAPIReferralCostAttestation, currentHash, targetHash string, targetGate model.ZTAPIReferralPriceGateInput, mode string, now, ttlSeconds int64) (model.ZTAPIReferralCostAttestation, error) {
	if old.Version != 1 || old.VerifiedAt <= 0 || now < old.VerifiedAt || now >= old.ExpiresAt {
		return model.ZTAPIReferralCostAttestation{}, errors.New("existing attestation version or time window invalid")
	}
	out := old
	switch mode {
	case "transition":
		if ttlSeconds <= 0 || ttlSeconds > 86400 {
			ttlSeconds = 3600
		}
		out.CatalogSHA256 = currentHash
		out.TransitionCatalogSHA256 = targetHash
		out.TransitionExpiresAt = min(old.ExpiresAt, now+ttlSeconds)
		gateCopy := targetGate
		out.TransitionPriceGate = &gateCopy
	case "final":
		out.CatalogSHA256 = targetHash
		out.PriceGate = targetGate
		out.TransitionCatalogSHA256 = ""
		out.TransitionExpiresAt = 0
		out.TransitionPriceGate = nil
	case "verify":
		out.CatalogSHA256 = targetHash
		out.PriceGate = targetGate
	default:
		return model.ZTAPIReferralCostAttestation{}, fmt.Errorf("unsupported mode %q", mode)
	}
	return out, nil
}

func atomicReplacePreserveStat(path string, payload []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("attestation target must be a regular 0600 file")
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".attest-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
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

func runAttest(cfg attestConfig) (map[string]any, error) {
	excluded, err := parseExcludeIDs(cfg.excludeRaw)
	if err != nil {
		return nil, err
	}
	rawProof, err := os.ReadFile(cfg.attestPath)
	if err != nil {
		return nil, fmt.Errorf("read attestation: %w", err)
	}
	var proof model.ZTAPIReferralCostAttestation
	if err := common.Unmarshal(rawProof, &proof); err != nil {
		return nil, fmt.Errorf("decode attestation: %w", err)
	}
	if strings.TrimSpace(cfg.extraItemsPath) != "" {
		rawExtra, extraErr := os.ReadFile(cfg.extraItemsPath)
		if extraErr != nil {
			return nil, fmt.Errorf("read extra items: %w", extraErr)
		}
		var extraItems []model.ZTAPIReferralPriceGateItem
		if extraErr = common.Unmarshal(rawExtra, &extraItems); extraErr != nil {
			return nil, fmt.Errorf("decode extra items: %w", extraErr)
		}
		byKey := make(map[string]int, len(proof.PriceGate.Items))
		for idx, it := range proof.PriceGate.Items {
			byKey[it.Key] = idx
		}
		for _, it := range extraItems {
			if idx, exists := byKey[it.Key]; exists {
				proof.PriceGate.Items[idx] = it
			} else {
				byKey[it.Key] = len(proof.PriceGate.Items)
				proof.PriceGate.Items = append(proof.PriceGate.Items, it)
			}
		}
	}
	parsedDSN, err := driver.ParseDSN(cfg.dsn)
	if err != nil || parsedDSN.Net != "tcp" {
		return nil, errors.New("invalid MySQL TCP DSN")
	}
	if cfg.mysqlAddr != "" {
		_, port, splitErr := net.SplitHostPort(parsedDSN.Addr)
		if splitErr != nil || net.ParseIP(cfg.mysqlAddr) == nil {
			return nil, errors.New("invalid override mysql address")
		}
		parsedDSN.Addr = net.JoinHostPort(cfg.mysqlAddr, port)
	}
	parsedDSN.Timeout = 5 * time.Second
	parsedDSN.ReadTimeout = 8 * time.Second
	parsedDSN.WriteTimeout = 8 * time.Second

	common.UsingMySQL = true
	common.UsingSQLite = false
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	baseDB, err := gorm.Open(mysql.Open(parsedDSN.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	sqlBase, err := baseDB.DB()
	if err != nil {
		return nil, err
	}
	defer sqlBase.Close()
	baseTx := baseDB.WithContext(ctx).Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if baseTx.Error != nil {
		return nil, baseTx.Error
	}
	defer baseTx.Rollback()

	if cfg.sourceCommit != "" {
		_ = os.Setenv("ZTAPI_SOURCE_COMMIT", cfg.sourceCommit)
	}
	currentHash, currentKeys, err := model.ZTAPIReferralCatalogIdentity(ctx, baseTx)
	if err != nil {
		return nil, fmt.Errorf("current catalog identity: %w", err)
	}

	targetHash, targetKeys := currentHash, currentKeys
	if !(len(excluded) == 1 && excluded[0] == -1) {
		simDB, err := gorm.Open(mysql.Open(parsedDSN.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		if err != nil {
			return nil, err
		}
		sqlSim, err := simDB.DB()
		if err != nil {
			return nil, err
		}
		defer sqlSim.Close()
		_ = simDB.Callback().Query().Before("gorm:query").Register("attest_exclude_configs", func(d *gorm.DB) {
			if d.Statement != nil && (d.Statement.Table == "ztapi_model_configs" || (d.Statement.Schema != nil && d.Statement.Schema.Table == "ztapi_model_configs")) {
				d.Where("id NOT IN ?", excluded)
			}
		})
		simTx := simDB.WithContext(ctx).Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if simTx.Error != nil {
			return nil, simTx.Error
		}
		defer simTx.Rollback()
		targetHash, targetKeys, err = model.ZTAPIReferralCatalogIdentity(ctx, simTx)
		if err != nil {
			return nil, fmt.Errorf("target catalog identity: %w", err)
		}
	}

	if _, err := deriveAttestedGate(proof, currentKeys); err != nil && cfg.mode == "transition" {
		return nil, fmt.Errorf("current catalog gate failed: %w", err)
	}
	targetGate, err := deriveAttestedGate(proof, targetKeys)
	if err != nil {
		return nil, fmt.Errorf("target catalog gate failed: %w", err)
	}

	updated, err := buildUpdatedAttestation(proof, currentHash, targetHash, targetGate, cfg.mode, time.Now().Unix(), cfg.ttlSeconds)
	if err != nil {
		return nil, err
	}
	if cfg.mode != "verify" {
		encoded, err := json.MarshalIndent(updated, "", "  ")
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, '\n')
		if err := atomicReplacePreserveStat(cfg.attestPath, encoded); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"mode":                  cfg.mode,
		"source_commit":         os.Getenv("ZTAPI_SOURCE_COMMIT"),
		"current_catalog_sha256": currentHash,
		"target_catalog_sha256":  targetHash,
		"required_key_count":     len(targetKeys),
		"price_gate_allowed":     true,
	}, nil
}

func main() {
	var cfg attestConfig
	flag.StringVar(&cfg.mode, "mode", "verify", "verify | transition | final")
	flag.StringVar(&cfg.dsn, "dsn", os.Getenv("SQL_DSN"), "MySQL DSN")
	flag.StringVar(&cfg.mysqlAddr, "mysql-addr", "", "Optional verified MySQL IP override")
	flag.StringVar(&cfg.attestPath, "attestation", os.Getenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE"), "Path to attestation.json")
	flag.StringVar(&cfg.sourceCommit, "source-commit", os.Getenv("ZTAPI_SOURCE_COMMIT"), "Target public source commit SHA")
	flag.StringVar(&cfg.excludeRaw, "exclude-config-ids", "", "Comma-separated ztapi_model_configs IDs to exclude during transition simulation")
	flag.StringVar(&cfg.extraItemsPath, "extra-items", "", "Optional JSON file of ZTAPIReferralPriceGateItem entries to merge")
	flag.Int64Var(&cfg.ttlSeconds, "transition-ttl", 3600, "Transition window TTL in seconds")
	flag.Parse()

	out, err := runAttest(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ztapi-catalog-attest error: %v\n", err)
		os.Exit(1)
	}
	raw, _ := common.Marshal(out)
	fmt.Println(string(raw))
}
