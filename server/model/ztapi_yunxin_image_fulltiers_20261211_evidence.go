package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

const ZTAPIYunxinImageFullTierEvidenceSHA20261211 = "4afccc9aca4e948301ae55d96bd7f396f5b50ccd30a364a5035f70de830ba802"
const ZTAPIYunxinImageFullTierBaselineSource20261211 = "de36c7db86e93a5d1156ce6bb0a42faaefed9e95"

type ztapiYunxinImageFullTierProbe20261211 struct {
	Op           string          `json:"op"`
	ID           int             `json:"config_id"`
	Model        string          `json:"model"`
	Alias        string          `json:"alias"`
	Size         string          `json:"size"`
	Quality      string          `json:"quality"`
	Endpoint     string          `json:"endpoint"`
	ContentType  string          `json:"wire_content_type"`
	ReferenceSHA string          `json:"reference_png_sha256"`
	RequestID    string          `json:"request_id"`
	At           time.Time       `json:"dispatched_at_utc"`
	Latency      int64           `json:"elapsed_ms"`
	HTTP         int             `json:"http"`
	Usage        json.RawMessage `json:"usage"`
	Error        json.RawMessage `json:"error"`
	Before       string          `json:"before_points"`
	After        string          `json:"after_points"`
	Delta        string          `json:"delta_points"`
	Expected     string          `json:"expected_points_040_fx6708"`
	Residual     string          `json:"points_residual"`
	Structure    struct {
		Items  int      `json:"data_items"`
		Fields []string `json:"first_data_fields"`
	} `json:"structure"`
	Image struct {
		Format, Delivery, SHA256 string
		Width, Height, Bytes     int
	} `json:"image"`
}

type ztapiYunxinImageFullTierReport20261211 struct {
	Schema      int    `json:"schema_version"`
	Status      string `json:"status"`
	BaseRelease string `json:"baseline_release_sha"`
	BaseSource  string `json:"baseline_source_sha"`
	Supplier    struct {
		AppID   int    `json:"app_id"`
		TokenID int    `json:"test_token_id"`
		Start   int64  `json:"meter_period_start"`
		End     int64  `json:"meter_period_end"`
		Before  string `json:"baseline_points"`
		After   string `json:"final_meter_points"`
		Total   string `json:"total_incremental_points"`
	} `json:"supplier"`
	Budget struct {
		Calls   int `json:"paid_calls_sent"`
		Retries int `json:"automatic_retries"`
	} `json:"budget"`
	Reference struct {
		MIME, SHA256         string
		Width, Height, Bytes int
	} `json:"edit_reference_fixture"`
	Probes []ztapiYunxinImageFullTierProbe20261211 `json:"probes"`
}

func verifyZTAPIYunxinImageFullTierEvidence20261211(raw []byte, now time.Time) (map[string][]ztapiYunxinImageFullTierProbe20261211, error) {
	var report ztapiYunxinImageFullTierReport20261211
	if len(raw) == 0 || len(raw) > 512<<10 || fmt.Sprintf("%x", sha256.Sum256(raw)) != ZTAPIYunxinImageFullTierEvidenceSHA20261211 ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.Unmarshal(raw, &report) != nil {
		return nil, errors.New("fulltiers_evidence_digest_mismatch")
	}
	return validateZTAPIYunxinImageFullTierReport20261211(report, now)
}

func validateZTAPIYunxinImageFullTierReport20261211(report ztapiYunxinImageFullTierReport20261211, now time.Time) (map[string][]ztapiYunxinImageFullTierProbe20261211, error) {
	meter := report.Supplier
	if report.Schema != 2 || report.Status != "completed" || report.BaseSource != ZTAPIYunxinImageFullTierBaselineSource20261211 ||
		report.BaseRelease != "0e137187ae470199ade37ca20090944895fd0ec7" || meter.AppID != 30586159 || meter.TokenID != 1466 ||
		meter.Start <= 0 || meter.End <= meter.Start || report.Budget.Calls != 11 || report.Budget.Retries != 0 || len(report.Probes) != 11 ||
		report.Reference.MIME != "image/png" || report.Reference.Width != 256 || report.Reference.Height != 256 ||
		report.Reference.Bytes <= 0 || !ztapiYunxinFullTierIsSHA20261211(report.Reference.SHA256) {
		return nil, errors.New("fulltiers_evidence_identity_failed")
	}

	// The old V2 proof supplies square/low generation. These are the eight
	// other generation combinations across models and one square/low edit each.
	type sample struct{ op, size, quality string }
	want := map[int][]sample{
		85:  {{"edit", "1024x1024", "low"}, {"generation", "1536x1024", "medium"}, {"generation", "1024x1024", "high"}},
		119: {{"edit", "1024x1024", "low"}, {"generation", "1536x1024", "low"}, {"generation", "1024x1536", "medium"}, {"generation", "1536x1024", "high"}},
		120: {{"edit", "1024x1024", "low"}, {"generation", "1024x1536", "low"}, {"generation", "1024x1024", "medium"}, {"generation", "1024x1536", "high"}},
	}
	byModel := make(map[string][]ztapiYunxinImageFullTierProbe20261211, 3)
	ids := make(map[string]bool, 11)
	last, total := meter.Before, decimal.Zero
	var previous time.Time
	for _, p := range report.Probes {
		source := strings.TrimSuffix(p.Model, "-hc")
		id := ztapiYunxinImageIdentities20261211[source]
		index := len(byModel[source])
		if id.id <= 0 || p.ID != id.id || p.Alias != id.public || p.Model != types.ZTAPIYunxinImagePhysicalModel20261211(source) ||
			index >= len(want[p.ID]) || want[p.ID][index] != (sample{p.Op, p.Size, p.Quality}) ||
			p.HTTP != 200 || string(p.Error) != "null" || !strings.HasPrefix(p.RequestID, "req_") || len(p.RequestID) <= 4 || ids[p.RequestID] ||
			p.Latency <= 0 || p.Latency > 300000 || !p.At.After(previous) || p.At.Before(now.Add(-ztapiPublicationEvidenceMaxAge)) ||
			p.At.UnixMilli() < meter.Start || p.At.Add(time.Duration(p.Latency)*time.Millisecond).UnixMilli() > meter.End ||
			p.At.Add(time.Duration(p.Latency)*time.Millisecond).After(now) ||
			p.Structure.Items != 1 || !slices.Contains(p.Structure.Fields, "b64_json") || p.Image.Format != "png" || p.Image.Delivery != "b64_json" ||
			p.Image.Width <= 0 || p.Image.Height <= 0 || p.Image.Bytes <= 0 || !ztapiYunxinFullTierIsSHA20261211(p.Image.SHA256) {
			return nil, errors.New("fulltiers_evidence_request_failed")
		}
		usage, err := types.ParseZTAPIGPTImage2NativeUsage(string(p.Usage))
		if err != nil || usage["text_input"] <= 0 || usage["text_input"] > 32000 || usage["image_output"] <= 0 || usage["image_output"] > 8192 {
			return nil, errors.New("fulltiers_evidence_usage_failed")
		}
		if p.Op == "edit" {
			if p.Endpoint != "/v1/images/edits" || p.ContentType != "multipart/form-data (field=image)" ||
				p.ReferenceSHA != report.Reference.SHA256 || usage["image_input"] <= 0 || usage["image_input"] > 16384 {
				return nil, errors.New("fulltiers_evidence_edit_failed")
			}
		} else if p.Endpoint != "/v1/images/generations" || p.ContentType != "application/json" || p.ReferenceSHA != "" || usage["image_input"] != 0 {
			return nil, errors.New("fulltiers_evidence_generation_failed")
		}

		quote := decimal.NewFromInt(5*usage["text_input"] + 8*usage["image_input"] + 30*usage["image_output"]).
			Shift(-6).Mul(decimal.RequireFromString("268.32"))
		before, e1 := decimal.NewFromString(p.Before)
		after, e2 := decimal.NewFromString(p.After)
		delta, e3 := decimal.NewFromString(p.Delta)
		if e1 != nil || e2 != nil || e3 != nil || p.Before != last || before.IsNegative() || !quote.Equal(delta) ||
			!after.Sub(before).Equal(delta) || quote.StringFixed(8) != p.Expected || p.Residual != "0.00000000" {
			return nil, errors.New("fulltiers_evidence_debit_mismatch")
		}
		last, total, previous, ids[p.RequestID] = p.After, total.Add(delta), p.At.Add(time.Duration(p.Latency)*time.Millisecond), true
		byModel[source] = append(byModel[source], p)
	}
	if last != meter.After || total.StringFixed(8) != meter.Total || meter.Total != "99.93497904" {
		return nil, errors.New("fulltiers_evidence_total_mismatch")
	}
	return byModel, nil
}

func ztapiYunxinFullTierIsSHA20261211(s string) bool {
	decoded, err := hex.DecodeString(s)
	return err == nil && len(decoded) == 32 && hex.EncodeToString(decoded) == s
}
