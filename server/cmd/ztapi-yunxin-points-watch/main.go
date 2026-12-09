package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	driver "github.com/go-sql-driver/mysql"
	"github.com/shopspring/decimal"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	defaultYunxinBaseURL   = "https://app.yunxin.163.com"
	yunxinPointsPerCNY     = 100
	yunxinFixedCNYPerUSD   = "6.708"
	defaultPlatformCNYRate = "6.63"
	alertCooldownSeconds   = 1800
)

type watchConfig struct {
	AID                    string `json:"aid"`
	BaseURL                string `json:"base_url,omitempty"`
	SessionFile            string `json:"session_file"`
	MySQLDSN               string `json:"mysql_dsn"`
	MySQLAddr              string `json:"mysql_addr,omitempty"`
	ChannelID              int    `json:"channel_id"`
	ProductionTokenID      int64  `json:"production_token_id"`
	CanaryTokenName        string `json:"canary_token_name,omitempty"`
	StateFile              string `json:"state_file"`
	PlatformCNYPerUnit     string `json:"platform_cny_per_unit,omitempty"`
	MinBalancePoints       string `json:"min_balance_points,omitempty"`
	MaxOverchargeRatio     string `json:"max_overcharge_ratio,omitempty"`
	MaxCostToRevenueRatio  string `json:"max_cost_to_revenue_ratio,omitempty"`
	MinDeltaPointsForAlert string `json:"min_delta_points_for_alert,omitempty"`
	TelegramBotToken       string `json:"telegram_bot_token,omitempty"`
	TelegramChatID         string `json:"telegram_chat_id,omitempty"`
	TelegramAPIBase        string `json:"telegram_api_base,omitempty"`
	PollIntervalSeconds    int    `json:"poll_interval_seconds,omitempty"`
}

type sessionPayload struct {
	Cookie string `json:"cookie"`
}

type yunxinTokenQuotaWindow struct {
	Limit       json.Number `json:"limit"`
	Used        json.Number `json:"used"`
	PeriodStart int64       `json:"periodStart"`
}

type yunxinTokenEntry struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     int    `json:"status"`
	QuotaUsage struct {
		Day   yunxinTokenQuotaWindow `json:"day"`
		Month yunxinTokenQuotaWindow `json:"month"`
		Total yunxinTokenQuotaWindow `json:"total"`
	} `json:"quotaUsage"`
}

type yunxinObservation struct {
	ObservedAt         int64
	BalancePoints      decimal.Decimal
	DebtPoints         decimal.Decimal
	ProductionTokenID  int64
	ProductionName     string
	DayUsedPoints      decimal.Decimal
	DayPeriodStartSec  int64
	CanaryTokenID      int64
	CanaryName         string
	CanaryDayPoints    decimal.Decimal
	CanaryTotalPoints  decimal.Decimal
}

type stationLogRow struct {
	ID               int64  `gorm:"column:id"`
	CreatedAt        int64  `gorm:"column:created_at"`
	ModelName        string `gorm:"column:model_name"`
	Quota            int64  `gorm:"column:quota"`
	PromptTokens     int64  `gorm:"column:prompt_tokens"`
	CompletionTokens int64  `gorm:"column:completion_tokens"`
	Other            string `gorm:"column:other"`
}

type modelCostRate struct {
	PublicName             string
	SourceModel            string
	PricePolicy            string
	Currency               string
	PlatformCNYPerUnit     decimal.Decimal
	UpstreamCNYPerUSD      decimal.Decimal
	InputCNYPerMillion     decimal.Decimal
	OutputCNYPerMillion    decimal.Decimal
	CacheReadCNYPerMillion decimal.Decimal
	CacheWriteCNY          decimal.Decimal
	CacheWrite5mCNY        decimal.Decimal
	CacheWrite1hCNY        decimal.Decimal
	InputSaleUSD           decimal.Decimal
}

type stationWindowSummary struct {
	LogCount            int               `json:"log_count"`
	MaxLogID            int64             `json:"max_log_id"`
	CustomerRevenueU    string            `json:"customer_revenue_u"`
	CustomerRevenueCNY  string            `json:"customer_revenue_cny"`
	ExpectedPoints      string            `json:"expected_points"`
	ExpectedCostCNY     string            `json:"expected_cost_cny"`
	ByModelExpectedPts  map[string]string `json:"by_model_expected_points"`
	ByModelCallCounts   map[string]int    `json:"by_model_call_counts"`
	UnmappedModels      []string          `json:"unmapped_models,omitempty"`
}

type persistedCheckpoint struct {
	PeriodStartSec     int64  `json:"period_start_sec"`
	MaxLogID           int64  `json:"max_log_id"`
	DayUsedPoints      string `json:"day_used_points"`
	ExpectedPoints     string `json:"expected_points"`
	CustomerRevenueCNY string `json:"customer_revenue_cny"`
	ObservedAt         int64  `json:"observed_at"`
}

type watchStatus struct {
	UpdatedAt              string               `json:"updated_at"`
	ObservedAtUnix         int64                `json:"observed_at_unix"`
	AID                    string               `json:"aid"`
	SessionValid           bool                 `json:"session_valid"`
	Healthy                bool                 `json:"healthy"`
	ErrorMessage           string               `json:"error_message,omitempty"`
	BalancePoints          string               `json:"balance_points"`
	BalanceCNY             string               `json:"balance_cny"`
	DebtPoints             string               `json:"debt_points"`
	ProductionTokenID      int64                `json:"production_token_id"`
	ProductionTokenName    string               `json:"production_token_name"`
	DayPeriodStartBeijing  string               `json:"day_period_start_beijing"`
	ActualDayPoints        string               `json:"actual_day_points"`
	ActualDayCNY           string               `json:"actual_day_cny"`
	CanaryTokenID          int64                `json:"canary_token_id,omitempty"`
	CanaryTokenName        string               `json:"canary_token_name,omitempty"`
	CanaryDayPoints        string               `json:"canary_day_points,omitempty"`
	CanaryTotalPoints      string               `json:"canary_total_points,omitempty"`
	StationDay             stationWindowSummary `json:"station_day"`
	DayOverchargeRatio     string               `json:"day_overcharge_ratio"`
	DayGrossMarginRatio    string               `json:"day_gross_margin_ratio"`
	DeltaActualPoints      string               `json:"delta_actual_points"`
	DeltaExpectedPoints    string               `json:"delta_expected_points"`
	DeltaCustomerRevCNY    string               `json:"delta_customer_revenue_cny"`
	DeltaOverchargeRatio   string               `json:"delta_overcharge_ratio,omitempty"`
	ActiveAlerts           []string             `json:"active_alerts,omitempty"`
	LastAlertSentAtByKey   map[string]int64     `json:"last_alert_sent_at_by_key,omitempty"`
	Checkpoint             *persistedCheckpoint `json:"checkpoint,omitempty"`
}

func readPrivateJSON(path string, target any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 || !enforcePrivateFilePerm(info) {
		return fmt.Errorf("file %s must be a regular 0600 file", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)); err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func writePrivateJSON(path string, value any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".yx-watch-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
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
	syncDir(dir)
	return nil
}

func fetchYunxinJSON(ctx context.Context, client *http.Client, endpoint, cookie string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", strings.TrimSpace(cookie))
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("International-Sites", "false")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("yunxin console request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("yunxin console HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func observeYunxin(ctx context.Context, client *http.Client, cfg watchConfig, cookie string, now time.Time) (yunxinObservation, error) {
	var obs yunxinObservation
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = defaultYunxinBaseURL
	}
	aidQ := url.QueryEscape(strings.TrimSpace(cfg.AID))

	tokenBody, err := fetchYunxinJSON(ctx, client, base+"/frontApi/app/maasApi/queryTokenList?aid="+aidQ+"&isAll=true&limit=100&offset=0", cookie)
	if err != nil {
		return obs, err
	}
	var tokenResp struct {
		Res    int    `json:"res"`
		ErrMsg string `json:"errmsg"`
		Msg    struct {
			List []yunxinTokenEntry `json:"list"`
		} `json:"msg"`
	}
	if err := json.Unmarshal(tokenBody, &tokenResp); err != nil || tokenResp.Res != 200 {
		return obs, fmt.Errorf("yunxin queryTokenList rejected (res=%d)", tokenResp.Res)
	}

	balBody, err := fetchYunxinJSON(ctx, client, base+"/frontApi/app/maasApi/queryResourcePackageBalance?aid="+aidQ, cookie)
	if err != nil {
		return obs, err
	}
	var balResp struct {
		Res int `json:"res"`
		Msg struct {
			Balance    json.Number `json:"balance"`
			DebtAmount json.Number `json:"debtAmount"`
		} `json:"msg"`
	}
	if err := json.Unmarshal(balBody, &balResp); err != nil || balResp.Res != 200 {
		return obs, fmt.Errorf("yunxin queryResourcePackageBalance rejected (res=%d)", balResp.Res)
	}

	bal, err := decimal.NewFromString(strings.TrimSpace(balResp.Msg.Balance.String()))
	if err != nil {
		return obs, errors.New("invalid yunxin balance decimal")
	}
	debt := decimal.Zero
	if rawDebt := strings.TrimSpace(balResp.Msg.DebtAmount.String()); rawDebt != "" {
		if parsed, dErr := decimal.NewFromString(rawDebt); dErr == nil {
			debt = parsed
		}
	}

	var prodFound bool
	for _, item := range tokenResp.Msg.List {
		if item.ID == cfg.ProductionTokenID {
			used, uErr := decimal.NewFromString(strings.TrimSpace(item.QuotaUsage.Day.Used.String()))
			if uErr != nil {
				return obs, errors.New("invalid production token day.used decimal")
			}
			periodSec := item.QuotaUsage.Day.PeriodStart / 1000
			if periodSec <= 0 {
				loc := time.FixedZone("CST", 8*3600)
				bj := now.In(loc)
				periodSec = time.Date(bj.Year(), bj.Month(), bj.Day(), 0, 0, 0, 0, loc).Unix()
			}
			obs.ProductionTokenID = item.ID
			obs.ProductionName = item.Name
			obs.DayUsedPoints = used
			obs.DayPeriodStartSec = periodSec
			prodFound = true
		} else if cfg.CanaryTokenName != "" && item.Name == cfg.CanaryTokenName {
			dayUsed, _ := decimal.NewFromString(strings.TrimSpace(item.QuotaUsage.Day.Used.String()))
			totUsed, _ := decimal.NewFromString(strings.TrimSpace(item.QuotaUsage.Total.Used.String()))
			obs.CanaryTokenID = item.ID
			obs.CanaryName = item.Name
			obs.CanaryDayPoints = dayUsed
			obs.CanaryTotalPoints = totUsed
		}
	}
	if !prodFound {
		return obs, fmt.Errorf("production token id %d not found in yunxin app %s", cfg.ProductionTokenID, cfg.AID)
	}
	obs.ObservedAt = now.Unix()
	obs.BalancePoints = bal
	obs.DebtPoints = debt
	return obs, nil
}

func parseLogOtherTokens(raw string) (cacheRead, cacheWrite, cacheWrite5m, cacheWrite1h int64) {
	if strings.TrimSpace(raw) == "" {
		return 0, 0, 0, 0
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return 0, 0, 0, 0
	}
	toInt := func(k string) int64 {
		v, ok := m[k]
		if !ok || v == nil {
			return 0
		}
		switch n := v.(type) {
		case float64:
			return int64(n)
		case string:
			parsed, _ := strconv.ParseInt(n, 10, 64)
			return parsed
		}
		return 0
	}
	return toInt("cache_tokens"), toInt("cache_creation_tokens"), toInt("cache_creation_5m_tokens"), toInt("cache_creation_1h_tokens")
}

func estimateRowYunxinPoints(row stationLogRow, rate modelCostRate, defaultPlatformRate decimal.Decimal) decimal.Decimal {
	yunxinFX := decimal.RequireFromString(yunxinFixedCNYPerUSD)
	ptsPerCNY := decimal.NewFromInt(yunxinPointsPerCNY)

	fxAdjust := decimal.NewFromInt(1)
	if rate.Currency == "CNY" && rate.UpstreamCNYPerUSD.IsPositive() {
		// Normalize stored upstream FX ceiling (e.g. 6.7208) to Yunxin's observed 6.708 billing FX.
		fxAdjust = yunxinFX.Div(rate.UpstreamCNYPerUSD)
	} else if rate.Currency == "USD" {
		fxAdjust = yunxinFX
	}

	cacheRead, cacheWrite, cw5m, cw1h := parseLogOtherTokens(row.Other)
	if cw5m == 0 && cw1h == 0 && cacheWrite > 0 {
		if rate.CacheWriteCNY.IsPositive() {
			// Generic cache_write bucket
		} else {
			cw5m = cacheWrite
			cacheWrite = 0
		}
	}
	uncachedInput := row.PromptTokens - cacheRead - cacheWrite - cw5m - cw1h
	if uncachedInput < 0 {
		// Some adapters store exclusive prompt_tokens in logs; never go negative.
		uncachedInput = row.PromptTokens
	}

	if (row.PromptTokens > 0 || row.CompletionTokens > 0) && (rate.InputCNYPerMillion.IsPositive() || rate.OutputCNYPerMillion.IsPositive()) {
		cny := decimal.NewFromInt(uncachedInput).Mul(rate.InputCNYPerMillion).
			Add(decimal.NewFromInt(row.CompletionTokens).Mul(rate.OutputCNYPerMillion)).
			Add(decimal.NewFromInt(cacheRead).Mul(rate.CacheReadCNYPerMillion)).
			Add(decimal.NewFromInt(cacheWrite).Mul(rate.CacheWriteCNY)).
			Add(decimal.NewFromInt(cw5m).Mul(rate.CacheWrite5mCNY)).
			Add(decimal.NewFromInt(cw1h).Mul(rate.CacheWrite1hCNY)).
			Shift(-6).Mul(fxAdjust)
		return cny.Mul(ptsPerCNY).Round(8)
	}

	// Media / fallback: derive expected CNY cost proportionally from quota revenue * (cost/sale) ratio.
	revU := decimal.NewFromInt(row.Quota).Div(decimal.NewFromInt(500000))
	platform := rate.PlatformCNYPerUnit
	if !platform.IsPositive() {
		platform = defaultPlatformRate
	}
	if rate.InputSaleUSD.IsPositive() && rate.InputCNYPerMillion.IsPositive() {
		costPerSaleU := rate.InputCNYPerMillion.Mul(fxAdjust).Div(rate.InputSaleUSD)
		return revU.Mul(costPerSaleU).Mul(ptsPerCNY).Round(8)
	}
	return revU.Mul(platform).Mul(decimal.RequireFromString("0.55")).Mul(ptsPerCNY).Round(8)
}

func computeStationWindow(rows []stationLogRow, rates map[string]modelCostRate, platformRate decimal.Decimal) stationWindowSummary {
	sum := stationWindowSummary{
		LogCount:           len(rows),
		ByModelExpectedPts: map[string]string{},
		ByModelCallCounts:  map[string]int{},
	}
	totalQuota := int64(0)
	totalExpectedPts := decimal.Zero
	byModelPts := map[string]decimal.Decimal{}
	unmappedSet := map[string]bool{}

	for _, r := range rows {
		if r.ID > sum.MaxLogID {
			sum.MaxLogID = r.ID
		}
		totalQuota += r.Quota
		sum.ByModelCallCounts[r.ModelName]++
		rate, ok := rates[r.ModelName]
		if !ok {
			unmappedSet[r.ModelName] = true
		}
		pts := estimateRowYunxinPoints(r, rate, platformRate)
		totalExpectedPts = totalExpectedPts.Add(pts)
		byModelPts[r.ModelName] = byModelPts[r.ModelName].Add(pts)
	}
	for m, p := range byModelPts {
		sum.ByModelExpectedPts[m] = p.StringFixed(8)
	}
	for m := range unmappedSet {
		sum.UnmappedModels = append(sum.UnmappedModels, m)
	}
	sort.Strings(sum.UnmappedModels)

	revU := decimal.NewFromInt(totalQuota).Div(decimal.NewFromInt(500000))
	revCNY := revU.Mul(platformRate)
	expCNY := totalExpectedPts.Div(decimal.NewFromInt(yunxinPointsPerCNY))
	sum.CustomerRevenueU = revU.StringFixed(6)
	sum.CustomerRevenueCNY = revCNY.StringFixed(4)
	sum.ExpectedPoints = totalExpectedPts.StringFixed(8)
	sum.ExpectedCostCNY = expCNY.StringFixed(4)
	return sum
}

func loadActiveChannel2Rates(ctx context.Context, db *gorm.DB) (map[string]modelCostRate, error) {
	type dbRow struct {
		PublicName          string  `gorm:"column:public_name"`
		SourceModel         string  `gorm:"column:source_model"`
		PricePolicy         string  `gorm:"column:price_policy"`
		Currency            string  `gorm:"column:currency"`
		PlatformCNYPerUnit  string  `gorm:"column:platform_cny_per_unit"`
		UpstreamCNYPerUSD   string  `gorm:"column:upstream_cny_per_usd"`
		InputPerMillion     string  `gorm:"column:input_per_million"`
		OutputPerMillion    string  `gorm:"column:output_per_million"`
		CacheReadPerMillion string  `gorm:"column:cache_read_per_million"`
		CacheWritePerMil    string  `gorm:"column:cache_write_per_million"`
		CacheWrite5mPerMil  string  `gorm:"column:cache_write_5m_per_million"`
		CacheWrite1hPerMil  string  `gorm:"column:cache_write_1h_per_million"`
		InputSalePerMil     float64 `gorm:"column:input_price_per_million"`
		TokenPriceRulesJSON string  `gorm:"column:token_price_rules_json"`
	}
	var rows []dbRow
	err := db.WithContext(ctx).Table("ztapi_model_configs AS c").
		Select("c.public_name, c.source_model, s.price_policy, s.currency, s.platform_cny_per_unit, s.upstream_cny_per_usd, s.input_per_million, s.output_per_million, s.cache_read_per_million, s.cache_write_per_million, s.cache_write_5m_per_million, s.cache_write_1h_per_million, p.input_price_per_million, p.token_price_rules_json").
		Joins("JOIN ztapi_model_publication_snapshots AS p ON p.id = c.publication_snapshot_id").
		Joins("JOIN ztapi_model_price_sources AS s ON s.id = p.price_source_id").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	parseDec := func(s string) decimal.Decimal {
		d, _ := decimal.NewFromString(strings.TrimSpace(s))
		return d
	}
	out := make(map[string]modelCostRate, len(rows))
	for _, r := range rows {
		if r.PublicName == "" {
			continue
		}
		rate := modelCostRate{
			PublicName:             r.PublicName,
			SourceModel:            r.SourceModel,
			PricePolicy:            r.PricePolicy,
			Currency:               strings.ToUpper(strings.TrimSpace(r.Currency)),
			PlatformCNYPerUnit:     parseDec(r.PlatformCNYPerUnit),
			UpstreamCNYPerUSD:      parseDec(r.UpstreamCNYPerUSD),
			InputCNYPerMillion:     parseDec(r.InputPerMillion),
			OutputCNYPerMillion:    parseDec(r.OutputPerMillion),
			CacheReadCNYPerMillion: parseDec(r.CacheReadPerMillion),
			CacheWriteCNY:          parseDec(r.CacheWritePerMil),
			CacheWrite5mCNY:        parseDec(r.CacheWrite5mPerMil),
			CacheWrite1hCNY:        parseDec(r.CacheWrite1hPerMil),
			InputSaleUSD:           decimal.NewFromFloat(r.InputSalePerMil),
		}
		// Multi-tier supplier_admission_20261019 stores max tier (Tier 2 >272K) in InputPerMillion;
		// normal requests (<272K) are Tier 1 (half of Tier 2 for 2-tier GPT models).
		if r.TokenPriceRulesJSON != "" {
			var rules []struct {
				Conditions []string          `json:"conditions"`
				Sale       map[string]string `json:"sale"`
			}
			if json.Unmarshal([]byte(r.TokenPriceRulesJSON), &rules) == nil && len(rules) == 2 {
				t1In, e1 := decimal.NewFromString(rules[0].Sale["input_tokens"])
				t2In, e2 := decimal.NewFromString(rules[1].Sale["input_tokens"])
				t1Out, e3 := decimal.NewFromString(rules[0].Sale["output_tokens"])
				t2Out, e4 := decimal.NewFromString(rules[1].Sale["output_tokens"])
				if e1 == nil && e2 == nil && t2In.IsPositive() && t1In.LessThan(t2In) {
					inRatio := t1In.Div(t2In)
					rate.InputCNYPerMillion = rate.InputCNYPerMillion.Mul(inRatio)
					rate.CacheReadCNYPerMillion = rate.CacheReadCNYPerMillion.Mul(inRatio)
					rate.CacheWriteCNY = rate.CacheWriteCNY.Mul(inRatio)
					rate.InputSaleUSD = t1In
				}
				if e3 == nil && e4 == nil && t2Out.IsPositive() && t1Out.LessThan(t2Out) {
					outRatio := t1Out.Div(t2Out)
					rate.OutputCNYPerMillion = rate.OutputCNYPerMillion.Mul(outRatio)
				}
			}
		}
		out[r.PublicName] = rate
	}
	return out, nil
}

type alertItem struct {
	Key     string
	Message string
}

func evaluateReconciliationAlerts(cfg watchConfig, obs yunxinObservation, day stationWindowSummary, prev *persistedCheckpoint) (watchStatus, []alertItem) {
	loc := time.FixedZone("CST", 8*3600)
	minBal := decimal.RequireFromString("50000")
	if cfg.MinBalancePoints != "" {
		if d, err := decimal.NewFromString(cfg.MinBalancePoints); err == nil && d.IsPositive() {
			minBal = d
		}
	}
	maxOver := decimal.RequireFromString("0.05")
	if cfg.MaxOverchargeRatio != "" {
		if d, err := decimal.NewFromString(cfg.MaxOverchargeRatio); err == nil && d.IsPositive() {
			maxOver = d
		}
	}
	maxCostRev := decimal.RequireFromString("0.85")
	if cfg.MaxCostToRevenueRatio != "" {
		if d, err := decimal.NewFromString(cfg.MaxCostToRevenueRatio); err == nil && d.IsPositive() {
			maxCostRev = d
		}
	}
	minDeltaPts := decimal.RequireFromString("25")
	if cfg.MinDeltaPointsForAlert != "" {
		if d, err := decimal.NewFromString(cfg.MinDeltaPointsForAlert); err == nil && d.IsPositive() {
			minDeltaPts = d
		}
	}

	ptsPerCNY := decimal.NewFromInt(yunxinPointsPerCNY)
	actualDayCNY := obs.DayUsedPoints.Div(ptsPerCNY)
	expDayPts := decimal.RequireFromString(day.ExpectedPoints)
	revDayCNY := decimal.RequireFromString(day.CustomerRevenueCNY)

	dayOverRatio := decimal.Zero
	if expDayPts.IsPositive() {
		dayOverRatio = obs.DayUsedPoints.Sub(expDayPts).Div(expDayPts)
	}
	dayMargin := decimal.Zero
	if revDayCNY.IsPositive() {
		dayMargin = revDayCNY.Sub(actualDayCNY).Div(revDayCNY)
	}

	deltaActual := obs.DayUsedPoints
	deltaExpected := expDayPts
	deltaRevCNY := revDayCNY
	if prev != nil && prev.PeriodStartSec == obs.DayPeriodStartSec {
		prevUsed, _ := decimal.NewFromString(prev.DayUsedPoints)
		prevExp, _ := decimal.NewFromString(prev.ExpectedPoints)
		prevRev, _ := decimal.NewFromString(prev.CustomerRevenueCNY)
		if obs.DayUsedPoints.GreaterThanOrEqual(prevUsed) && expDayPts.GreaterThanOrEqual(prevExp) {
			deltaActual = obs.DayUsedPoints.Sub(prevUsed)
			deltaExpected = expDayPts.Sub(prevExp)
			deltaRevCNY = revDayCNY.Sub(prevRev)
		}
	}

	var alerts []alertItem
	if obs.DebtPoints.IsPositive() {
		alerts = append(alerts, alertItem{
			Key:     "yunxin_debt",
			Message: fmt.Sprintf("【云信对账告警】账户出现欠费积分：%s 积分（余额 %s 积分）", obs.DebtPoints.StringFixed(4), obs.BalancePoints.StringFixed(2)),
		})
	} else if obs.BalancePoints.LessThan(minBal) {
		alerts = append(alerts, alertItem{
			Key:     "yunxin_low_balance",
			Message: fmt.Sprintf("【云信余额预警】当前剩余 %s 积分（约 %s 元），低于安全线 %s 积分", obs.BalancePoints.StringFixed(2), obs.BalancePoints.Div(ptsPerCNY).StringFixed(2), minBal.StringFixed(0)),
		})
	}

	deltaOverStr := ""
	if deltaExpected.IsPositive() {
		dOver := deltaActual.Sub(deltaExpected).Div(deltaExpected)
		deltaOverStr = dOver.StringFixed(4)
		if deltaActual.GreaterThanOrEqual(minDeltaPts) && dOver.GreaterThan(maxOver) {
			alerts = append(alerts, alertItem{
				Key: "yunxin_delta_overcharge",
				Message: fmt.Sprintf("【云信实扣超标告警】最近窗口实扣 %s 积分（%s 元），预期 %s 积分，偏高 +%s%%（阈值 +%s%%），请核查上游折扣是否被改回原价！",
					deltaActual.StringFixed(4), deltaActual.Div(ptsPerCNY).StringFixed(4), deltaExpected.StringFixed(4),
					dOver.Mul(decimal.NewFromInt(100)).StringFixed(1), maxOver.Mul(decimal.NewFromInt(100)).StringFixed(1)),
			})
		}
	} else if deltaActual.GreaterThanOrEqual(minDeltaPts) && prev != nil && prev.PeriodStartSec == obs.DayPeriodStartSec {
		alerts = append(alerts, alertItem{
			Key:     "yunxin_unmatched_spend",
			Message: fmt.Sprintf("【云信异常扣分告警】站内无新增通道2消耗，但云信实扣新增 %s 积分（%s 元），请检查是否有外部调用！", deltaActual.StringFixed(4), deltaActual.Div(ptsPerCNY).StringFixed(4)),
		})
	}

	deltaActualCNY := deltaActual.Div(ptsPerCNY)
	if deltaActual.GreaterThanOrEqual(minDeltaPts) && deltaRevCNY.IsPositive() && deltaActualCNY.GreaterThan(deltaRevCNY.Mul(maxCostRev)) {
		alerts = append(alerts, alertItem{
			Key: "yunxin_margin_breach",
			Message: fmt.Sprintf("【云信毛利跌破红线】最近窗口站内实收 %s 元，云信实扣 %s 元（成本占比 %s%% > %s%%）！",
				deltaRevCNY.StringFixed(4), deltaActualCNY.StringFixed(4),
				deltaActualCNY.Div(deltaRevCNY).Mul(decimal.NewFromInt(100)).StringFixed(1),
				maxCostRev.Mul(decimal.NewFromInt(100)).StringFixed(0)),
		})
	}

	var keys []string
	for _, a := range alerts {
		keys = append(keys, a.Key)
	}
	status := watchStatus{
		UpdatedAt:             time.Unix(obs.ObservedAt, 0).In(loc).Format(time.RFC3339),
		ObservedAtUnix:        obs.ObservedAt,
		AID:                   cfg.AID,
		SessionValid:          true,
		Healthy:               len(alerts) == 0,
		BalancePoints:         obs.BalancePoints.StringFixed(8),
		BalanceCNY:            obs.BalancePoints.Div(ptsPerCNY).StringFixed(4),
		DebtPoints:            obs.DebtPoints.StringFixed(8),
		ProductionTokenID:     obs.ProductionTokenID,
		ProductionTokenName:   obs.ProductionName,
		DayPeriodStartBeijing: time.Unix(obs.DayPeriodStartSec, 0).In(loc).Format("2006-01-02 15:04:05"),
		ActualDayPoints:       obs.DayUsedPoints.StringFixed(8),
		ActualDayCNY:          actualDayCNY.StringFixed(4),
		CanaryTokenID:         obs.CanaryTokenID,
		CanaryTokenName:       obs.CanaryName,
		StationDay:            day,
		DayOverchargeRatio:    dayOverRatio.StringFixed(4),
		DayGrossMarginRatio:   dayMargin.StringFixed(4),
		DeltaActualPoints:     deltaActual.StringFixed(8),
		DeltaExpectedPoints:   deltaExpected.StringFixed(8),
		DeltaCustomerRevCNY:   deltaRevCNY.StringFixed(4),
		DeltaOverchargeRatio:  deltaOverStr,
		ActiveAlerts:          keys,
		Checkpoint: &persistedCheckpoint{
			PeriodStartSec:     obs.DayPeriodStartSec,
			MaxLogID:           day.MaxLogID,
			DayUsedPoints:      obs.DayUsedPoints.StringFixed(8),
			ExpectedPoints:     day.ExpectedPoints,
			CustomerRevenueCNY: day.CustomerRevenueCNY,
			ObservedAt:         obs.ObservedAt,
		},
	}
	if obs.CanaryTokenID > 0 {
		status.CanaryDayPoints = obs.CanaryDayPoints.StringFixed(8)
		status.CanaryTotalPoints = obs.CanaryTotalPoints.StringFixed(8)
	}
	return status, alerts
}

func sendTelegramAlert(ctx context.Context, client *http.Client, cfg watchConfig, text string) error {
	if strings.TrimSpace(cfg.TelegramBotToken) == "" || strings.TrimSpace(cfg.TelegramChatID) == "" {
		return nil
	}
	apiBase := strings.TrimRight(cfg.TelegramAPIBase, "/")
	if apiBase == "" {
		apiBase = "https://api.telegram.org"
	}
	payload, _ := json.Marshal(map[string]any{
		"chat_id":                  cfg.TelegramChatID,
		"text":                     text,
		"disable_web_page_preview": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/bot"+cfg.TelegramBotToken+"/sendMessage", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("telegram send failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("telegram HTTP %d", resp.StatusCode)
	}
	return nil
}

func runOnce(ctx context.Context, cfgPath string, canaryOnly bool) (watchStatus, error) {
	var cfg watchConfig
	if err := readPrivateJSON(cfgPath, &cfg); err != nil {
		return watchStatus{}, fmt.Errorf("load config: %w", err)
	}
	if cfg.ChannelID <= 0 {
		cfg.ChannelID = 2
	}
	var sess sessionPayload
	if err := readPrivateJSON(cfg.SessionFile, &sess); err != nil || strings.TrimSpace(sess.Cookie) == "" {
		return watchStatus{}, errors.New("yunxin session file missing or empty")
	}

	var prevState watchStatus
	if cfg.StateFile != "" {
		_ = readPrivateJSON(cfg.StateFile, &prevState)
	}
	if prevState.LastAlertSentAtByKey == nil {
		prevState.LastAlertSentAtByKey = map[string]int64{}
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	now := time.Now().UTC()
	obs, err := observeYunxin(ctx, httpClient, cfg, sess.Cookie, now)
	if err != nil {
		loc := time.FixedZone("CST", 8*3600)
		failStatus := prevState
		failStatus.UpdatedAt = now.In(loc).Format(time.RFC3339)
		failStatus.ObservedAtUnix = now.Unix()
		failStatus.AID = cfg.AID
		failStatus.SessionValid = false
		failStatus.Healthy = false
		failStatus.ErrorMessage = err.Error()
		failStatus.ActiveAlerts = []string{"yunxin_session_or_api_error"}
		if now.Unix()-failStatus.LastAlertSentAtByKey["yunxin_session_or_api_error"] >= alertCooldownSeconds {
			if sendTelegramAlert(ctx, httpClient, cfg, "【云信对账哨兵】无法读取云信实时积分接口（"+err.Error()+"），请检查云信控制台登录态 session.json。") == nil {
				failStatus.LastAlertSentAtByKey["yunxin_session_or_api_error"] = now.Unix()
			}
		}
		if cfg.StateFile != "" && !canaryOnly {
			_ = writePrivateJSON(cfg.StateFile, failStatus)
		}
		return failStatus, err
	}

	if canaryOnly {
		return watchStatus{
			ObservedAtUnix:      obs.ObservedAt,
			AID:                 cfg.AID,
			SessionValid:        true,
			Healthy:             true,
			BalancePoints:       obs.BalancePoints.StringFixed(8),
			ProductionTokenID:   obs.ProductionTokenID,
			ProductionTokenName: obs.ProductionName,
			ActualDayPoints:     obs.DayUsedPoints.StringFixed(8),
			CanaryTokenID:       obs.CanaryTokenID,
			CanaryTokenName:     obs.CanaryName,
			CanaryDayPoints:     obs.CanaryDayPoints.StringFixed(8),
			CanaryTotalPoints:   obs.CanaryTotalPoints.StringFixed(8),
		}, nil
	}

	parsedDSN, err := driver.ParseDSN(cfg.MySQLDSN)
	if err != nil || parsedDSN.Net != "tcp" {
		return watchStatus{}, errors.New("invalid MySQL TCP DSN")
	}
	if cfg.MySQLAddr != "" {
		_, port, splitErr := net.SplitHostPort(parsedDSN.Addr)
		if splitErr != nil || net.ParseIP(cfg.MySQLAddr) == nil {
			return watchStatus{}, errors.New("invalid mysql_addr")
		}
		parsedDSN.Addr = net.JoinHostPort(cfg.MySQLAddr, port)
	}
	parsedDSN.Timeout = 5 * time.Second
	parsedDSN.ReadTimeout = 10 * time.Second
	db, err := gorm.Open(mysql.Open(parsedDSN.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return watchStatus{}, errors.New("open mysql failed")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return watchStatus{}, err
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)

	rates, err := loadActiveChannel2Rates(ctx, db)
	if err != nil {
		return watchStatus{}, fmt.Errorf("load model rates: %w", err)
	}
	var logRows []stationLogRow
	if err := db.WithContext(ctx).Table("logs").
		Select("id, created_at, model_name, quota, prompt_tokens, completion_tokens, other").
		Where("channel_id = ? AND type = 2 AND created_at >= ?", cfg.ChannelID, obs.DayPeriodStartSec).
		Order("id ASC").Find(&logRows).Error; err != nil {
		return watchStatus{}, fmt.Errorf("query station logs: %w", err)
	}

	platformRate := decimal.RequireFromString(defaultPlatformCNYRate)
	if cfg.PlatformCNYPerUnit != "" {
		if d, pErr := decimal.NewFromString(cfg.PlatformCNYPerUnit); pErr == nil && d.IsPositive() {
			platformRate = d
		}
	}
	windowSum := computeStationWindow(logRows, rates, platformRate)
	status, alerts := evaluateReconciliationAlerts(cfg, obs, windowSum, prevState.Checkpoint)
	status.LastAlertSentAtByKey = prevState.LastAlertSentAtByKey

	for _, a := range alerts {
		if now.Unix()-status.LastAlertSentAtByKey[a.Key] >= alertCooldownSeconds {
			if sendTelegramAlert(ctx, httpClient, cfg, a.Message) == nil {
				status.LastAlertSentAtByKey[a.Key] = now.Unix()
			}
		}
	}
	if cfg.StateFile != "" {
		if err := writePrivateJSON(cfg.StateFile, status); err != nil {
			return status, err
		}
	}
	return status, nil
}

func main() {
	var cfgPath string
	var watchMode bool
	var canaryOnly bool
	flag.StringVar(&cfgPath, "config", "/etc/ztapi-yunxin-points-watch/config.json", "Path to 0600 JSON config")
	flag.BoolVar(&watchMode, "watch", false, "Run continuously at poll_interval_seconds")
	flag.BoolVar(&canaryOnly, "snapshot-canary", false, "Read live Yunxin token balances without updating state_file")
	flag.Parse()

	root, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	for {
		ctx, cancel := context.WithTimeout(root, 45*time.Second)
		st, err := runOnce(ctx, cfgPath, canaryOnly)
		cancel()
		raw, _ := json.Marshal(st)
		fmt.Println(string(raw))
		if !watchMode {
			if err != nil {
				os.Exit(1)
			}
			return
		}
		var cfg watchConfig
		interval := 180 * time.Second
		if readPrivateJSON(cfgPath, &cfg) == nil && cfg.PollIntervalSeconds >= 30 {
			interval = time.Duration(cfg.PollIntervalSeconds) * time.Second
		}
		select {
		case <-root.Done():
			return
		case <-time.After(interval):
		}
	}
}
