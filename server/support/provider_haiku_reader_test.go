package support

import (
	"context"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestGrayHaikuLegacyReaderByCallID(t *testing.T) {
	ctx, s := context.Background(), testStore(t)
	start := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	keys := make(map[string]string)
	record := func(name, model string, dispatched bool, result ProviderResult) {
		t.Helper()
		at := start.Add(time.Duration(len(keys)) * time.Minute)
		c, err := s.CreateConversation(ctx, 1, "synthetic-"+name, at)
		require.NoError(t, err)
		job, err := s.BeginCall(ctx, BeginInput{UserID: 1, ConversationID: c.ID, IdempotencyKey: "synthetic-" + name, Content: "synthetic", Model: model, Supplier: "xcloud", ChannelID: 4, Environment: "fixture", Now: at})
		require.NoError(t, err)
		keys[name] = job.CallID
		if dispatched {
			require.NoError(t, s.MarkDispatched(ctx, job.CallID))
		}
		if name == "actual" {
			// Independent synthetic debit evidence, not an HTTP usage field.
			actual := "0.00009"
			require.NoError(t, s.db.Create(&callReceipt{CallID: job.CallID, ReplyMessageID: job.Message.ID, Outcome: result.Outcome, InputTokens: result.InputTokens, OutputTokens: result.OutputTokens, CacheReadTokens: result.CacheReadTokens, QuoteCostU: result.QuoteCostU, UpstreamCredit: result.UpstreamCredit, QuoteEvidence: result.QuoteEvidence, ActualCostU: &actual, ActualEvidence: "fixture-statement-17", CreatedAt: at.Add(time.Second)}).Error)
			return
		}
		_, err = s.FinishCall(ctx, job.CallID, result, at.Add(time.Second))
		require.NoError(t, err)
	}
	in, out, read, oldQuote := int64(100), int64(5), int64(20), "0.0123"
	record("legacy", "deepseek-flash", true, ProviderResult{Content: "synthetic", Outcome: "completed", InputTokens: &in, OutputTokens: &out, CacheReadTokens: &read, QuoteCostU: &oldQuote, QuoteEvidence: "synthetic-old-quote"})
	before, err := ReadFinancialUsage(ctx, s.db, start, end)
	require.NoError(t, err)
	require.Len(t, before, 1)
	quote := func(raw string) ProviderResult {
		t.Helper()
		r, err := grayMock(t, raw, nil).Complete(ctx, ProviderInput{})
		require.NoError(t, err)
		return r
	}
	regular := quote(grayInclusive)
	record("writes", HaikuModel, true, regular)
	record("zero_writes", HaikuModel, true, quote(`{"prompt_tokens":16,"completion_tokens":17,"prompt_tokens_details":{"cached_tokens":3,"cached_creation_tokens":0}}`))
	missing, err := grayMock(t, "null", nil).Complete(ctx, ProviderInput{})
	require.Error(t, err)
	record("missing", HaikuModel, true, missing)
	record("interrupted", HaikuModel, true, ProviderResult{Outcome: "upstream_transport"})
	record("not_dispatched", HaikuModel, false, ProviderResult{})
	record("actual", HaikuModel, true, regular)

	path := filepath.Join(t.TempDir(), "isolated-snapshot.db")
	require.NoError(t, s.db.Exec("VACUUM INTO ?", path).Error)
	uri := (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
	ro, err := gorm.Open(sqlite.Open("file:"+uri+"?mode=ro&_pragma=query_only(1)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	db, err := ro.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	rows, err := ReadFinancialUsage(ctx, ro, start, end)
	require.NoError(t, err)
	require.Len(t, rows, len(keys))
	byID := map[string]FinancialUsage{}
	for _, row := range rows {
		byID[row.CallID] = row
	}
	require.Equal(t, before[0], byID[keys["legacy"]])
	for name, id := range keys {
		t.Run(name, func(t *testing.T) {
			u, found := byID[id]
			require.True(t, found)
			require.Equal(t, "inclusive", u.InputTokenScope)
			require.Equal(t, name != "not_dispatched", u.Dispatched)
			if name != "actual" {
				require.Nil(t, u.ActualCostU)
				require.Empty(t, u.ActualEvidence)
			}
			switch name {
			case "writes", "zero_writes", "actual":
				in, w5, w1, quoted, credit := int64(28), int64(5), int64(7), "0.00008288", "0.0001184"
				if name == "zero_writes" {
					in, w5, w1, quoted, credit = 16, 0, 0, "0.00006216", "0.0000888"
				}
				require.Equal(t, &in, u.InputTokens)
				require.EqualValues(t, 17, *u.OutputTokens)
				require.EqualValues(t, 3, *u.CacheReadTokens)
				require.Equal(t, &quoted, u.QuoteCostU)
				require.Equal(t, &credit, u.UpstreamCredit)
				var evidence map[string]any
				require.NoError(t, common.UnmarshalJsonStr(u.QuoteEvidence, &evidence))
				require.Equal(t, float64(13), evidence["uncached_input_tokens"])
				require.Equal(t, float64(w5), evidence["cache_write_5m_tokens"])
				require.Equal(t, float64(w1), evidence["cache_write_1h_tokens"])
				if name == "actual" {
					require.Equal(t, "0.00009", *u.ActualCostU)
					require.Equal(t, "fixture-statement-17", u.ActualEvidence)
				}
			case "not_dispatched":
				require.Equal(t, "0", *u.QuoteCostU)
				require.Nil(t, u.InputTokens)
				require.Equal(t, "local_dispatch_log:not_dispatched", u.QuoteEvidence)
			case "missing", "interrupted":
				require.Nil(t, u.QuoteCostU)
				require.Nil(t, u.UpstreamCredit)
				require.Nil(t, u.InputTokens)
				require.Nil(t, u.CacheReadTokens)
				require.Nil(t, u.OutputTokens)
				require.Equal(t, map[string]string{"missing": "usage_missing", "interrupted": "upstream_transport"}[name], u.Outcome)
			case "legacy":
				require.Equal(t, &oldQuote, u.QuoteCostU)
			default:
				t.Fatalf("unexpected fixture %s", name)
			}
		})
	}
}
