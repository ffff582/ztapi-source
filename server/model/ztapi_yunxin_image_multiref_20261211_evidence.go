package model

import (
	"bytes"
	"crypto/sha256"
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

const ZTAPIYunxinImageMultiRefEvidenceSHA20261211 = "cde33d24ebc8b6b214daaa75eee0afdb71daa921b4fbccb4e48ab45c33377df3"
const ZTAPIYunxinImageMultiRefBaselineSource20261211 = "3410bc65400472a829b2b76334623861c6921f44"

type ztapiYunxinImageMultiRefProbe20261211 struct {
	ID         int             `json:"config_id"`
	Model      string          `json:"model"`
	Alias      string          `json:"alias"`
	Tag        string          `json:"tag"`
	WireField  string          `json:"wire_field_name"`
	InputCount int             `json:"input_files_count"`
	InputMIMEs []string        `json:"input_mimes"`
	At         time.Time       `json:"dispatched_at_utc"`
	Latency    int64           `json:"elapsed_ms"`
	HTTP       int             `json:"http"`
	RequestID  string          `json:"request_id"`
	Usage      json.RawMessage `json:"usage"`
	Error      json.RawMessage `json:"error"`
	Image      struct {
		Delivery, Format, SHA256 string
		Width, Height, Bytes     int
	} `json:"image"`
	Before   string `json:"before_points"`
	After    string `json:"after_points"`
	Delta    string `json:"delta_points"`
	Expected string `json:"expected_points_040_fx6708"`
	Residual string `json:"points_residual"`
}

type ztapiYunxinImageMultiRefReport20261211 struct {
	Schema      int    `json:"schema_version"`
	Date        string `json:"date_beijing"`
	Status      string `json:"status"`
	BaseRelease string `json:"baseline_release_sha"`
	BaseSource  string `json:"baseline_source_sha"`
	WireField   string `json:"verified_multi_image_wire_field"`
	Supplier    struct {
		AppID   int    `json:"app_id"`
		TokenID int    `json:"test_token_id"`
		Start   int64  `json:"meter_period_start"`
		End     int64  `json:"meter_period_end"`
		Before  string `json:"baseline_points"`
		After   string `json:"final_meter_points"`
		Total   string `json:"total_incremental_points"`
		CNY     string `json:"total_incremental_cny"`
	} `json:"supplier"`
	References []struct {
		File, MIME, SHA256 string
		Bytes              int
	} `json:"reference_fixtures"`
	Probes []ztapiYunxinImageMultiRefProbe20261211 `json:"probes"`
}

func verifyZTAPIYunxinImageMultiRefEvidence20261211(raw []byte, now time.Time) (map[string]ztapiYunxinImageMultiRefProbe20261211, error) {
	var report ztapiYunxinImageMultiRefReport20261211
	if len(raw) == 0 || len(raw) > 512<<10 || fmt.Sprintf("%x", sha256.Sum256(raw)) != ZTAPIYunxinImageMultiRefEvidenceSHA20261211 ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.Unmarshal(raw, &report) != nil {
		return nil, errors.New("multiref_evidence_digest_mismatch")
	}
	return validateZTAPIYunxinImageMultiRefReport20261211(report, now)
}

func validateZTAPIYunxinImageMultiRefReport20261211(report ztapiYunxinImageMultiRefReport20261211, now time.Time) (map[string]ztapiYunxinImageMultiRefProbe20261211, error) {
	meter := report.Supplier
	if report.Schema != 2 || report.Date != "2026-12-11" || report.Status != "completed" || report.WireField != "image" ||
		report.BaseSource != ZTAPIYunxinImageMultiRefBaselineSource20261211 || report.BaseRelease != "fee6fc75d7ad09e73aadc47b5636d808efb74bfd" ||
		meter.AppID != 30586159 || meter.TokenID != 1466 || meter.Start <= 0 || meter.End <= meter.Start ||
		meter.Before != "167.32028645" || len(report.Probes) != 3 || len(report.References) != 3 {
		return nil, errors.New("multiref_evidence_identity_failed")
	}
	mimes := []string{"image/png", "image/jpeg", "image/webp"}
	refHashes := make(map[string]bool, 3)
	for i, ref := range report.References {
		if ref.File == "" || ref.Bytes <= 0 || ref.MIME != mimes[i] || !ztapiYunxinFullTierIsSHA20261211(ref.SHA256) || refHashes[ref.SHA256] {
			return nil, errors.New("multiref_evidence_reference_identity_failed")
		}
		refHashes[ref.SHA256] = true
	}

	want := []struct {
		source                    string
		text, imagePerRef, output int64
	}{
		{"gpt-image-2.5-flare", 33, 194, 2058},
		{"gpt-image-2", 69, 256, 258},
		{"gpt-image-2.5-sunburst", 33, 194, 2058},
	}
	proof := make(map[string]ztapiYunxinImageMultiRefProbe20261211, 3)
	requestIDs := make(map[string]bool, 3)
	last, total := meter.Before, decimal.Zero
	var previous time.Time
	for i, p := range report.Probes {
		sample := want[i]
		id := ztapiYunxinImageIdentities20261211[sample.source]
		if p.ID != id.id || p.Alias != id.public || p.Model != types.ZTAPIYunxinImagePhysicalModel20261211(sample.source) ||
			p.Tag != fmt.Sprintf("multiref3_%d_png_jpg_webp", id.id) || p.WireField != "image" || p.InputCount != 3 || !slices.Equal(p.InputMIMEs, mimes) ||
			p.HTTP != 200 || string(p.Error) != "null" || !strings.HasPrefix(p.RequestID, "req_") || len(p.RequestID) <= 4 || requestIDs[p.RequestID] ||
			p.Latency <= 0 || p.Latency > 300000 || !p.At.After(previous) || p.At.Before(now.Add(-ztapiPublicationEvidenceMaxAge)) ||
			p.At.UnixMilli() < meter.Start || p.At.Add(time.Duration(p.Latency)*time.Millisecond).UnixMilli() > meter.End ||
			p.At.Add(time.Duration(p.Latency)*time.Millisecond).After(now) || p.Image.Delivery != "b64_json" || p.Image.Format != "png" ||
			p.Image.Width <= 0 || p.Image.Height <= 0 || p.Image.Bytes <= 0 || !ztapiYunxinFullTierIsSHA20261211(p.Image.SHA256) {
			return nil, errors.New("multiref_evidence_request_failed")
		}
		usage, err := types.ParseZTAPIGPTImage2NativeUsage(string(p.Usage))
		if err != nil || usage["text_input"] != sample.text || usage["image_input"] != int64(p.InputCount)*sample.imagePerRef || usage["image_output"] != sample.output {
			return nil, errors.New("multiref_evidence_usage_failed")
		}
		// Supplier USD token prices, 0.40 B-tier factor, 6.708 CNY/USD, 100 points/CNY.
		points := decimal.NewFromInt(5*usage["text_input"] + 8*usage["image_input"] + 30*usage["image_output"]).
			Shift(-6).Mul(decimal.RequireFromString("268.32"))
		before, e1 := decimal.NewFromString(p.Before)
		after, e2 := decimal.NewFromString(p.After)
		delta, e3 := decimal.NewFromString(p.Delta)
		if e1 != nil || e2 != nil || e3 != nil || p.Before != last || before.IsNegative() || !points.Equal(delta) ||
			!after.Sub(before).Equal(delta) || points.StringFixed(8) != p.Expected || p.Residual != "0.00000000" {
			return nil, errors.New("multiref_evidence_debit_mismatch")
		}
		last, total, previous = p.After, total.Add(delta), p.At.Add(time.Duration(p.Latency)*time.Millisecond)
		requestIDs[p.RequestID], proof[sample.source] = true, p
	}
	if last != meter.After || meter.After != "206.85750677" || total.StringFixed(8) != meter.Total ||
		meter.Total != "39.53722032" || total.Shift(-2).StringFixed(8) != meter.CNY {
		return nil, errors.New("multiref_evidence_total_mismatch")
	}
	return proof, nil
}
