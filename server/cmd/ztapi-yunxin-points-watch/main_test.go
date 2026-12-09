package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestEstimateRowYunxinPointsMatchesLiveFormula8Decimals(t *testing.T) {
	// Reproduce verified live calls #19317 + #19318 on zt-gpt-6.1-sol (28% discount):
	// Official USD total = $0.1249249 -> 0.1249249 * 6.708 * 100 * 0.28 = 23.46389442 points.
	// Suppose 50,000 uncached input ($2/1M -> $0.1000000) + 2,492.49 equivalent output:
	// Let's test 50,000 uncached input + 2,400 output + 9,249 cache_read:
	// Official USD = 50000*2e-6 + 2400*10e-6 + 9249*0.1e-6 = 0.10 + 0.024 + 0.0009249 = 0.1249249 USD!
	rate := modelCostRate{
		PublicName:             "zt-gpt-6.1-sol",
		SourceModel:            "gpt-6.1-sol",
		PricePolicy:            "supplier_admission_20261019",
		Currency:               "CNY",
		PlatformCNYPerUnit:     decimal.RequireFromString("6.63"),
		UpstreamCNYPerUSD:      decimal.RequireFromString("6.7208"),
		InputCNYPerMillion:     decimal.RequireFromString("2").Mul(decimal.RequireFromString("0.28")).Mul(decimal.RequireFromString("6.7208")),
		OutputCNYPerMillion:    decimal.RequireFromString("10").Mul(decimal.RequireFromString("0.28")).Mul(decimal.RequireFromString("6.7208")),
		CacheReadCNYPerMillion: decimal.RequireFromString("0.1").Mul(decimal.RequireFromString("0.28")).Mul(decimal.RequireFromString("6.7208")),
		InputSaleUSD:           decimal.RequireFromString("1.56"),
	}
	row := stationLogRow{
		ID:               19318,
		ModelName:        "zt-gpt-6.1-sol",
		Quota:            48721, // ~0.097442 U retail
		PromptTokens:     59249, // 50,000 uncached + 9,249 cache_read
		CompletionTokens: 2400,
		Other:            `{"cache_tokens":9249}`,
	}
	pts := estimateRowYunxinPoints(row, rate, decimal.RequireFromString("6.63"))
	require.Equal(t, "23.46389442", pts.StringFixed(8))

	// Healthy evaluation when actual == 23.46389443
	obs := yunxinObservation{
		ObservedAt:        1796835000,
		BalancePoints:     decimal.RequireFromString("155147.44581528"),
		DebtPoints:        decimal.Zero,
		ProductionTokenID: 429,
		ProductionName:    "号池key",
		DayUsedPoints:     decimal.RequireFromString("23.46389443"),
		DayPeriodStartSec: 1796745600,
	}
	sum := computeStationWindow([]stationLogRow{row}, map[string]modelCostRate{"zt-gpt-6.1-sol": rate}, decimal.RequireFromString("6.63"))
	st, alerts := evaluateReconciliationAlerts(watchConfig{AID: "30586159"}, obs, sum, nil)
	require.Empty(t, alerts)
	require.True(t, st.Healthy)

	// Simulate Yunxin silently flipping discount from 28% to 100% (83.79962292 points deducted!)
	obsOver := obs
	obsOver.DayUsedPoints = decimal.RequireFromString("83.79962292")
	stOver, alertsOver := evaluateReconciliationAlerts(watchConfig{AID: "30586159"}, obsOver, sum, nil)
	require.False(t, stOver.Healthy)
	require.Contains(t, stOver.ActiveAlerts, "yunxin_delta_overcharge")
	require.Contains(t, stOver.ActiveAlerts, "yunxin_margin_breach")
	require.NotEmpty(t, alertsOver)
}

func TestObserveYunxinParsesRealTimeTokenListAndBalance(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "XMLHttpRequest", r.Header.Get("X-Requested-With"))
		switch r.URL.Path {
		case "/frontApi/app/maasApi/queryTokenList":
			_, _ = w.Write([]byte(`{"res":200,"msg":{"list":[
				{"id":429,"name":"号池key","status":1,"quotaUsage":{"day":{"limit":0,"used":"403.31034337","periodStart":1796745600000},"total":{"used":"12000.5"}}},
				{"id":512,"name":"验价专用key","status":1,"quotaUsage":{"day":{"limit":0,"used":"0.12345678","periodStart":1796745600000},"total":{"used":"0.12345678"}}}
			]}}`))
		case "/frontApi/app/maasApi/queryResourcePackageBalance":
			_, _ = w.Write([]byte(`{"res":200,"msg":{"balance":"155147.44581528","debtAmount":"0"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	obs, err := observeYunxin(context.Background(), srv.Client(), watchConfig{
		AID:               "30586159",
		BaseURL:           srv.URL,
		ProductionTokenID: 429,
		CanaryTokenName:   "验价专用key",
	}, "SESSION=ok", time.Unix(1796835000, 0))
	require.NoError(t, err)
	require.Equal(t, "403.31034337", obs.DayUsedPoints.StringFixed(8))
	require.Equal(t, int64(512), obs.CanaryTokenID)
	require.Equal(t, "0.12345678", obs.CanaryDayPoints.StringFixed(8))
	require.Equal(t, "155147.44581528", obs.BalancePoints.StringFixed(8))
}
