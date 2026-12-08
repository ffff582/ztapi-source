package service

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	ztapiSupplierBalancePollInterval      = 15 * time.Minute
	ztapiSupplierLowBalanceAlertCooldown  = 12 * time.Hour
	ztapiSupplierQuotaExhaustedCooldown   = 6 * time.Hour
	ztapiSupplierUnlimitedCacheTTL        = 6 * time.Hour
	defaultZTAPISupplierLowBalanceUSD     = 20.0
	defaultZTAPIDeepSeekLowBalanceCNY     = 50.0
	defaultZTAPITavilyLowCredits          = 100
	defaultZTAPITLSWarnDays               = 20
	ztapiTLSMonitorCooldown               = 24 * time.Hour
	defaultDeepSeekHostedSearchSecretPath = "/run/ztapi-secrets/deepseek-hosted-search.json"
)

var (
	ztapiLastTLSCheckUnix     atomic.Int64
	ztapiTLSAlertLastSentUnix atomic.Int64
)

var (
	ztapiLastSupplierBalancePollUnix atomic.Int64
	ztapiSupplierXcloudCursor        atomic.Uint64
	ztapiSupplierAlertMu             sync.Mutex
	ztapiSupplierLowAlertSentUnix    = map[string]int64{}
	ztapiSupplierQuotaAlertSentUnix  = map[int]int64{}
	ztapiSupplierUnlimitedUntilUnix  = map[string]int64{}
)

func ztapiSupplierLowBalanceThresholds() (usdThreshold float64, cnyThreshold float64) {
	usdThreshold = defaultZTAPISupplierLowBalanceUSD
	cnyThreshold = defaultZTAPIDeepSeekLowBalanceCNY
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("ZTAPI_SUPPLIER_LOW_BALANCE_USD")), 64); err == nil && v > 0 && v <= 100000 {
		usdThreshold = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("ZTAPI_DEEPSEEK_LOW_BALANCE_CNY")), 64); err == nil && v > 0 && v <= 1000000 {
		cnyThreshold = v
	}
	return usdThreshold, cnyThreshold
}

func ztapiOwnerSilentTelegramConfig() ZTAPIHealthWorkerConfig {
	cfg := DefaultZTAPIHealthWorkerConfig()
	cfg.TelegramBotToken = strings.TrimSpace(os.Getenv("ZTAPI_HEALTH_TELEGRAM_BOT_TOKEN"))
	cfg.TelegramChatID = strings.TrimSpace(os.Getenv("ZTAPI_HEALTH_TELEGRAM_CHAT_ID"))
	cfg.TelegramConfigured = true
	return cfg
}

func isZTAPISupplierQuotaExhaustedCode(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "insufficient_quota", "insufficient_user_quota", "pre_consume_token_quota_failed",
		"insufficient_balance", "credit_balance_too_low", "billing_hard_limit_reached", "quota_exceeded":
		return true
	default:
		return false
	}
}

func extractZTAPISupplierQuotaCode(err *types.NewAPIError) string {
	if err == nil {
		return ""
	}
	if err.StatusCode != http.StatusPaymentRequired && err.StatusCode != http.StatusForbidden && err.StatusCode != http.StatusTooManyRequests {
		return ""
	}
	wire := err.ToOpenAIError()
	for _, candidate := range []string{fmt.Sprint(wire.Code), string(err.GetErrorCode()), wire.Type} {
		norm := strings.ToLower(strings.TrimSpace(candidate))
		if isZTAPISupplierQuotaExhaustedCode(norm) {
			return norm
		}
	}
	return ""
}

// MaybeNotifyZTAPISupplierQuotaExhausted dispatches a non-blocking, silent,
// deduplicated owner Telegram warning whenever an upstream supplier rejects a
// request due to exhausted account or token quota/balance.
func MaybeNotifyZTAPISupplierQuotaExhausted(channelID int, channelName string, err *types.NewAPIError) {
	if os.Getenv("ZTAPI_ENV") != "production" || channelID <= 0 {
		return
	}
	cfg := ztapiOwnerSilentTelegramConfig()
	if !ztapiTelegramTokenPattern.MatchString(cfg.TelegramBotToken) || !ztapiTelegramChatPattern.MatchString(cfg.TelegramChatID) {
		return
	}
	if NotifyZTAPISupplierQuotaExhaustedWithConfig(context.Background(), cfg, channelID, channelName, err, time.Now(), true) {
		return
	}
}

func NotifyZTAPISupplierQuotaExhaustedWithConfig(ctx context.Context, cfg ZTAPIHealthWorkerConfig, channelID int, channelName string, err *types.NewAPIError, now time.Time, async bool) bool {
	code := extractZTAPISupplierQuotaCode(err)
	if channelID <= 0 || code == "" {
		return false
	}
	if !ztapiTelegramTokenPattern.MatchString(cfg.TelegramBotToken) || !ztapiTelegramChatPattern.MatchString(cfg.TelegramChatID) {
		return false
	}
	ztapiSupplierAlertMu.Lock()
	last := ztapiSupplierQuotaAlertSentUnix[channelID]
	if last > 0 && now.Unix()-last < int64(ztapiSupplierQuotaExhaustedCooldown/time.Second) {
		ztapiSupplierAlertMu.Unlock()
		return false
	}
	ztapiSupplierQuotaAlertSentUnix[channelID] = now.Unix()
	ztapiSupplierAlertMu.Unlock()

	label := strings.TrimSpace(channelName)
	if label == "" {
		label = fmt.Sprintf("通道 #%d", channelID)
	} else {
		label = fmt.Sprintf("%s（编号 %d）", label, channelID)
	}
	text := fmt.Sprintf("【ZTAPI 上游余额告警】\n通道：%s\n情况：上游返回账户余额或配额不足（%s，HTTP %d）\n时间（北京时间）：%s\n\n影响：系统已自动尝试切换可用备用线路（若该档位配置了备线），不会扣减失败尝试的客户余额。\n建议处理：请尽快登录该上游供应商后台核查账户余额并补充额度（同一通道 6 小时内静音防刷屏）。",
		label, code, err.StatusCode, now.In(ztapiBeijingTime).Format("2006-01-02 15:04:05"))

	deliver := func() {
		sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		ok, _, _ := sendZTAPITelegramTextWithOptions(sendCtx, cfg, text, true)
		if !ok {
			ztapiSupplierAlertMu.Lock()
			if ztapiSupplierQuotaAlertSentUnix[channelID] == now.Unix() {
				delete(ztapiSupplierQuotaAlertSentUnix, channelID)
			}
			ztapiSupplierAlertMu.Unlock()
		}
	}
	if async {
		gopool.Go(deliver)
	} else {
		deliver()
	}
	return true
}

func runZTAPISupplierBalanceMonitorIfDue(ctx context.Context) {
	if os.Getenv("ZTAPI_ENV") != "production" || model.DB == nil {
		return
	}
	now := time.Now()
	last := ztapiLastSupplierBalancePollUnix.Load()
	if last > 0 && now.Unix()-last < int64(ztapiSupplierBalancePollInterval/time.Second) {
		return
	}
	if !ztapiLastSupplierBalancePollUnix.CompareAndSwap(last, now.Unix()) {
		return
	}
	cfg := ztapiOwnerSilentTelegramConfig()
	if !ztapiTelegramTokenPattern.MatchString(cfg.TelegramBotToken) || !ztapiTelegramChatPattern.MatchString(cfg.TelegramChatID) {
		return
	}
	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	usdThreshold, cnyThreshold := ztapiSupplierLowBalanceThresholds()
	secretPath := strings.TrimSpace(os.Getenv("ZTAPI_DEEPSEEK_HOSTED_SEARCH_SECRET_FILE"))
	if secretPath == "" && os.Getenv("ZTAPI_HOSTED_SEARCH_ENABLED") == "1" {
		secretPath = strings.TrimSpace(os.Getenv("ZTAPI_HOSTED_SEARCH_KEY_FILE"))
		if secretPath == "" {
			secretPath = defaultDeepSeekHostedSearchSecretPath
		}
	}
	if alerts, err := CheckZTAPISupplierBalancesOnce(ctx, model.DB, client, cfg, now, usdThreshold, cnyThreshold, secretPath); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("ZTAPI supplier balance check warning: %v", err))
	} else if alerts > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("ZTAPI supplier balance monitor sent %d low-balance silent alert(s)", alerts))
	}
	checkZTAPITLSCertificateIfDue(ctx, cfg, now)
}

type deepSeekBalanceResponse struct {
	IsAvailable  bool `json:"is_available"`
	BalanceInfos []struct {
		Currency     string `json:"currency"`
		TotalBalance string `json:"total_balance"`
	} `json:"balance_infos"`
}

type tavilyUsageResponse struct {
	Key struct {
		Usage int64  `json:"usage"`
		Limit *int64 `json:"limit"`
	} `json:"key"`
	Account struct {
		CurrentPlan string `json:"current_plan"`
		PlanUsage   int64  `json:"plan_usage"`
		PlanLimit   *int64 `json:"plan_limit"`
		PaygoUsage  int64  `json:"paygo_usage"`
		PaygoLimit  *int64 `json:"paygo_limit"`
	} `json:"account"`
}

func ztapiTavilyLowCreditsThreshold() int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("ZTAPI_TAVILY_LOW_CREDITS")), 10, 64); err == nil && v >= 0 && v <= 1000000 {
		return v
	}
	return defaultZTAPITavilyLowCredits
}

func readHostedSearchSecret(path string) (apiKey string, origin string, isTavily bool) {
	if strings.TrimSpace(path) == "" {
		return "", "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > 65536 {
		return "", "", false
	}
	var doc struct {
		APIKey           string   `json:"api_key"`
		AllowedEndpoints []string `json:"allowed_endpoints"`
	}
	if common.Unmarshal(raw, &doc) != nil {
		return "", "", false
	}
	apiKey = strings.TrimSpace(doc.APIKey)
	if apiKey == "" {
		return "", "", false
	}
	for _, ep := range doc.AllowedEndpoints {
		if u, parseErr := url.Parse(strings.TrimSpace(ep)); parseErr == nil && u.Scheme != "" && u.Host != "" {
			origin = u.Scheme + "://" + u.Host
			if strings.Contains(strings.ToLower(u.Host), "tavily.com") || strings.Contains(strings.ToLower(u.Path), "/extract") {
				isTavily = true
			}
			break
		}
	}
	if strings.HasPrefix(apiKey, "tvly-") {
		isTavily = true
		if origin == "" {
			origin = "https://api.tavily.com"
		}
	} else if origin == "" {
		origin = "https://api.deepseek.com"
	}
	return apiKey, origin, isTavily
}

func shouldSendSupplierLowAlert(dedupKey string, now time.Time) bool {
	ztapiSupplierAlertMu.Lock()
	defer ztapiSupplierAlertMu.Unlock()
	last := ztapiSupplierLowAlertSentUnix[dedupKey]
	if last > 0 && now.Unix()-last < int64(ztapiSupplierLowBalanceAlertCooldown/time.Second) {
		return false
	}
	ztapiSupplierLowAlertSentUnix[dedupKey] = now.Unix()
	return true
}

func clearSupplierLowAlertIfHealthy(dedupKey string) {
	ztapiSupplierAlertMu.Lock()
	delete(ztapiSupplierLowAlertSentUnix, dedupKey)
	ztapiSupplierAlertMu.Unlock()
}

func rollbackSupplierLowAlertOnSendFailure(dedupKey string, stamp int64) {
	ztapiSupplierAlertMu.Lock()
	if ztapiSupplierLowAlertSentUnix[dedupKey] == stamp {
		delete(ztapiSupplierLowAlertSentUnix, dedupKey)
	}
	ztapiSupplierAlertMu.Unlock()
}

// CheckZTAPISupplierBalancesOnce performs read-only low-balance checks against
// supported upstream balance endpoints (DeepSeek /user/balance and finite-cap
// OneAPI/Xcloud /api/usage/token/) without ever logging or emitting credentials.
func CheckZTAPISupplierBalancesOnce(
	ctx context.Context,
	db *gorm.DB,
	client *http.Client,
	cfg ZTAPIHealthWorkerConfig,
	now time.Time,
	usdThreshold float64,
	cnyThreshold float64,
	deepSeekSecretFile string,
) (int, error) {
	if ctx == nil || client == nil {
		return 0, nil
	}
	sentCount := 0
	seenKeyHashes := map[string]bool{}

	checkDeepSeek := func(label, baseOrigin, apiKey string) {
		apiKey = strings.TrimSpace(apiKey)
		if apiKey == "" {
			return
		}
		sum := sha256.Sum256([]byte("deepseek:" + baseOrigin + ":" + apiKey))
		dedupKey := fmt.Sprintf("deepseek:%x", sum[:8])
		if seenKeyHashes[dedupKey] {
			return
		}
		seenKeyHashes[dedupKey] = true

		reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseOrigin, "/")+"/user/balance", nil)
		if err != nil {
			return
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 65536))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode != http.StatusOK {
			return
		}
		var doc deepSeekBalanceResponse
		if common.Unmarshal(raw, &doc) != nil {
			return
		}
		low := !doc.IsAvailable
		summaryParts := make([]string, 0, len(doc.BalanceInfos))
		for _, bi := range doc.BalanceInfos {
			cur := strings.ToUpper(strings.TrimSpace(bi.Currency))
			val, parseErr := strconv.ParseFloat(strings.TrimSpace(bi.TotalBalance), 64)
			if parseErr != nil {
				continue
			}
			summaryParts = append(summaryParts, fmt.Sprintf("%.2f %s", val, cur))
			if cur == "CNY" && val < cnyThreshold {
				low = true
			} else if (cur == "USD" || cur == "USDT") && val < usdThreshold {
				low = true
			}
		}
		if !low {
			if len(summaryParts) > 0 && doc.IsAvailable {
				clearSupplierLowAlertIfHealthy(dedupKey)
			}
			return
		}
		if !shouldSendSupplierLowAlert(dedupKey, now) {
			return
		}
		balSummary := strings.Join(summaryParts, " / ")
		if balSummary == "" {
			balSummary = "未返回金额明细"
		}
		availLabel := "正常"
		if !doc.IsAvailable {
			availLabel = "已停用/欠费（is_available=false）"
		}
		text := fmt.Sprintf("【ZTAPI 上游余额低水位提醒】\n通道：%s\n当前余额：%s（状态：%s）\n预警阈值：%.2f CNY / %.2f USD\n时间（北京时间）：%s\n\n建议处理：请及时登录 DeepSeek 开放平台充值，避免托管工具或关联调用因余额不足中断（12 小时内静音防刷屏）。",
			label, balSummary, availLabel, cnyThreshold, usdThreshold, now.In(ztapiBeijingTime).Format("2006-01-02 15:04:05"))
		ok, _, _ := sendZTAPITelegramTextWithOptions(ctx, cfg, text, true)
		if ok {
			sentCount++
		} else {
			rollbackSupplierLowAlertOnSendFailure(dedupKey, now.Unix())
		}
	}

	checkTavily := func(label, baseOrigin, apiKey string) {
		apiKey = strings.TrimSpace(apiKey)
		if apiKey == "" {
			return
		}
		sum := sha256.Sum256([]byte("tavily:" + baseOrigin + ":" + apiKey))
		dedupKey := fmt.Sprintf("tavily:%x", sum[:8])
		if seenKeyHashes[dedupKey] {
			return
		}
		seenKeyHashes[dedupKey] = true

		reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseOrigin, "/")+"/usage", nil)
		if err != nil {
			return
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := client.Do(req)
		if err != nil {
			return
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 65536))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode != http.StatusOK {
			return
		}
		var doc tavilyUsageResponse
		if common.Unmarshal(raw, &doc) != nil || doc.Account.PlanLimit == nil {
			return
		}
		totalLimit := *doc.Account.PlanLimit
		totalUsed := doc.Account.PlanUsage
		if doc.Account.PaygoLimit != nil && *doc.Account.PaygoLimit > 0 {
			totalLimit += *doc.Account.PaygoLimit
			totalUsed += doc.Account.PaygoUsage
		}
		remaining := totalLimit - totalUsed
		if doc.Key.Limit != nil {
			if keyRem := *doc.Key.Limit - doc.Key.Usage; keyRem < remaining {
				remaining = keyRem
			}
		}
		lowCredits := ztapiTavilyLowCreditsThreshold()
		if remaining > lowCredits {
			clearSupplierLowAlertIfHealthy(dedupKey)
			return
		}
		if !shouldSendSupplierLowAlert(dedupKey, now) {
			return
		}
		planName := strings.TrimSpace(doc.Account.CurrentPlan)
		if planName == "" {
			planName = "Default"
		}
		text := fmt.Sprintf("【ZTAPI 上游余额低水位提醒】\n通道：%s\n当前剩余额度：%d / %d 次（套餐：%s）\n预警阈值：%d 次\n时间（北京时间）：%s\n\n建议处理：Tavily 托管搜索当月剩余免费/套餐额度较低，如需扩容请前往 app.tavily.com 查看（12 小时内静音防刷屏）。",
			label, remaining, totalLimit, planName, lowCredits, now.In(ztapiBeijingTime).Format("2006-01-02 15:04:05"))
		ok, _, _ := sendZTAPITelegramTextWithOptions(ctx, cfg, text, true)
		if ok {
			sentCount++
		} else {
			rollbackSupplierLowAlertOnSendFailure(dedupKey, now.Unix())
		}
	}

	if hsKey, hsOrigin, isTavily := readHostedSearchSecret(deepSeekSecretFile); hsKey != "" {
		if isTavily {
			checkTavily("Tavily 托管搜索密钥", hsOrigin, hsKey)
		} else {
			checkDeepSeek("DeepSeek 官方托管工具密钥", hsOrigin, hsKey)
		}
	}

	if db == nil {
		return sentCount, nil
	}
	var ids []int
	if err := db.WithContext(ctx).Model(&model.Channel{}).Where("status = ?", common.ChannelStatusEnabled).Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return sentCount, err
	}
	type xcloudProbeCandidate struct {
		channelID   int
		channelName string
		base        string
		apiKey      string
		dedupKey    string
	}
	var xcloudCandidates []xcloudProbeCandidate
	for _, id := range ids {
		ch, err := model.GetChannelById(id, true)
		if err != nil || ch == nil {
			continue
		}
		base := strings.TrimRight(strings.TrimSpace(ch.GetBaseURL()), "/")
		if strings.HasPrefix(base, "https://api.deepseek.com") || (strings.HasPrefix(base, "http://127.0.0.1:") && strings.Contains(strings.ToLower(ch.Name), "deepseek")) {
			for _, rawKey := range strings.Split(ch.Key, "\n") {
				if k := strings.TrimSpace(rawKey); k != "" {
					checkDeepSeek(fmt.Sprintf("%s（编号 %d）", ch.Name, ch.Id), base, k)
				}
			}
			continue
		}
		if base == ztapiXcloudAutoReconcileOrigin || (strings.HasPrefix(base, "http://127.0.0.1:") && strings.Contains(strings.ToLower(ch.Name), "xcloud")) {
			for _, rawKey := range strings.Split(ch.Key, "\n") {
				k := strings.TrimSpace(rawKey)
				if k == "" {
					continue
				}
				sum := sha256.Sum256([]byte("xcloud:" + base + ":" + k))
				dedupKey := fmt.Sprintf("xcloud:%x", sum[:8])
				if seenKeyHashes[dedupKey] {
					continue
				}
				seenKeyHashes[dedupKey] = true

				ztapiSupplierAlertMu.Lock()
				unlimitedUntil := ztapiSupplierUnlimitedUntilUnix[dedupKey]
				ztapiSupplierAlertMu.Unlock()
				if unlimitedUntil > now.Unix() {
					continue
				}
				xcloudCandidates = append(xcloudCandidates, xcloudProbeCandidate{
					channelID:   ch.Id,
					channelName: ch.Name,
					base:        base,
					apiKey:      k,
					dedupKey:    dedupKey,
				})
			}
		}
	}
	// Space out token usage reads gently (at most 2 per cycle) while rotating a
	// round-robin cursor across all finite-quota Xcloud keys so higher-ID channels
	// are never starved behind lower-ID channels.
	probeBudget := len(xcloudCandidates)
	if probeBudget > 2 {
		probeBudget = 2
	}
	startIdx := 0
	if probeBudget > 0 {
		startIdx = int((ztapiSupplierXcloudCursor.Add(uint64(probeBudget)) - uint64(probeBudget)) % uint64(len(xcloudCandidates)))
	}
	for offset := 0; offset < probeBudget; offset++ {
		cand := xcloudCandidates[(startIdx+offset)%len(xcloudCandidates)]
		reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodGet, cand.base+"/api/usage/token/", nil)
		if reqErr != nil {
			cancel()
			continue
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+cand.apiKey)
		resp, doErr := client.Do(req)
		if doErr != nil {
			cancel()
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 65536))
		resp.Body.Close()
		cancel()
		if readErr != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		var env struct {
			Success bool `json:"success"`
			Data    struct {
				UnlimitedQuota bool  `json:"unlimited_quota"`
				TotalAvailable int64 `json:"total_available"`
			} `json:"data"`
		}
		if common.Unmarshal(raw, &env) != nil || !env.Success {
			continue
		}
		if env.Data.UnlimitedQuota {
			ztapiSupplierAlertMu.Lock()
			ztapiSupplierUnlimitedUntilUnix[cand.dedupKey] = now.Add(ztapiSupplierUnlimitedCacheTTL).Unix()
			ztapiSupplierAlertMu.Unlock()
			continue
		}
		availUSD := float64(env.Data.TotalAvailable) / 1000000.0
		if availUSD >= usdThreshold*1.1 {
			clearSupplierLowAlertIfHealthy(cand.dedupKey)
			continue
		}
		if availUSD >= usdThreshold {
			continue
		}
		if !shouldSendSupplierLowAlert(cand.dedupKey, now) {
			continue
		}
		text := fmt.Sprintf("【ZTAPI 上游余额低水位提醒】\n通道：%s（编号 %d）\n当前令牌可用额度：%.2f USD（预警阈值：%.2f USD）\n时间（北京时间）：%s\n\n建议处理：请及时为该上游令牌或账户补充额度，避免耗尽后触发 403 拒单（12 小时内静音防刷屏）。",
			cand.channelName, cand.channelID, availUSD, usdThreshold, now.In(ztapiBeijingTime).Format("2006-01-02 15:04:05"))
		ok, _, _ := sendZTAPITelegramTextWithOptions(ctx, cfg, text, true)
		if ok {
			sentCount++
		} else {
			rollbackSupplierLowAlertOnSendFailure(cand.dedupKey, now.Unix())
		}
	}
	return sentCount, nil
}

func ztapiTLSWarnDaysThreshold() int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("ZTAPI_TLS_WARN_DAYS"))); err == nil && v >= 1 && v <= 365 {
		return v
	}
	return defaultZTAPITLSWarnDays
}

func checkZTAPITLSCertificateIfDue(ctx context.Context, cfg ZTAPIHealthWorkerConfig, now time.Time) {
	last := ztapiLastTLSCheckUnix.Load()
	if last > 0 && now.Unix()-last < int64((6*time.Hour)/time.Second) {
		return
	}
	if !ztapiLastTLSCheckUnix.CompareAndSwap(last, now.Unix()) {
		return
	}
	certPath := strings.TrimSpace(os.Getenv("ZTAPI_TLS_CERT_FILE"))
	addr := strings.TrimSpace(os.Getenv("ZTAPI_TLS_MONITOR_ADDR"))
	serverName := "ztapi.vip"
	if pub := strings.TrimSpace(os.Getenv("ZTAPI_PUBLIC_ORIGIN")); pub != "" {
		if u, err := url.Parse(pub); err == nil && u.Hostname() != "" {
			serverName = u.Hostname()
		}
	}
	if addr == "" && certPath == "" {
		addr = "nginx:443"
	}
	_, _ = CheckZTAPITLSCertificateExpiryOnce(ctx, cfg, now, ztapiTLSWarnDaysThreshold(), certPath, addr, serverName)
}

// CheckZTAPITLSCertificateExpiryOnce inspects either a PEM certificate file or a
// live TLS endpoint and sends at most one silent owner alert per 24h when the
// leaf certificate expires within warnDays.
func CheckZTAPITLSCertificateExpiryOnce(
	ctx context.Context,
	cfg ZTAPIHealthWorkerConfig,
	now time.Time,
	warnDays int,
	certFile string,
	tlsAddr string,
	serverName string,
) (bool, error) {
	var leaf *x509.Certificate
	if certFile != "" {
		raw, err := os.ReadFile(certFile)
		if err != nil {
			return false, err
		}
		block, _ := pem.Decode(raw)
		if block == nil {
			return false, fmt.Errorf("no PEM block in %s", certFile)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return false, err
		}
		leaf = cert
	} else if tlsAddr != "" {
		dialer := &net.Dialer{Timeout: 6 * time.Second}
		conn, err := tls.DialWithDialer(dialer, "tcp", tlsAddr, &tls.Config{
			ServerName:         serverName,
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // Reading NotAfter timestamp only; Nginx terminates public TLS.
		})
		if err != nil {
			return false, err
		}
		peers := conn.ConnectionState().PeerCertificates
		_ = conn.Close()
		if len(peers) == 0 {
			return false, fmt.Errorf("no peer certificates from %s", tlsAddr)
		}
		leaf = peers[0]
	}
	if leaf == nil {
		return false, nil
	}
	daysLeft := int(math.Floor(leaf.NotAfter.Sub(now).Hours() / 24.0))
	if daysLeft > warnDays {
		ztapiTLSAlertLastSentUnix.Store(0)
		return false, nil
	}
	prev := ztapiTLSAlertLastSentUnix.Load()
	if prev > 0 && now.Unix()-prev < int64(ztapiTLSMonitorCooldown/time.Second) {
		return false, nil
	}
	if !ztapiTLSAlertLastSentUnix.CompareAndSwap(prev, now.Unix()) {
		return false, nil
	}
	label := serverName
	if label == "" {
		label = leaf.Subject.CommonName
	}
	text := fmt.Sprintf("【ZTAPI HTTPS 证书到期预警】\n域名：%s\n证书到期时间（北京时间）：%s\n当前剩余天数：%d 天（预警阈值：%d 天）\n\n建议处理：请检查宿主机 ztapi-tls-renew 定时续期任务状态，确保到期前完成自动续签与 Nginx 热重载（24 小时内静音防刷屏）。",
		label, leaf.NotAfter.In(ztapiBeijingTime).Format("2006-01-02 15:04:05"), daysLeft, warnDays)
	ok, _, _ := sendZTAPITelegramTextWithOptions(ctx, cfg, text, true)
	if !ok {
		ztapiTLSAlertLastSentUnix.CompareAndSwap(now.Unix(), prev)
		return false, nil
	}
	return true, nil
}
