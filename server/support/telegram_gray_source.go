package support

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
)

var grayModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`)

// One service-wide sliding window in addition to Telegram's per-sender limits.
// No sender-controlled map, and misses consume the same budget as hits.
type grayPublicBudget struct {
	mu    sync.Mutex
	times [60]time.Time
	next  int
}

func (r *Reader) admitPublic() (time.Time, error) {
	if r == nil || r.DB == nil {
		return time.Time{}, errSourceUnavailable
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	b := &r.publicBudget
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.times[b.next]; !t.IsZero() && now.Sub(t) < time.Minute {
		return now, ErrRateLimited
	}
	b.times[b.next] = now
	b.next = (b.next + 1) % len(b.times)
	return now, nil
}

type grayCatalogRow struct {
	Model string `json:"model_name"`
	Light string `json:"connectivity_status"`
}

// Anonymous, fixed deployment URL only. Never forward sessions, cookies,
// redirects, catalog metadata or upstream response bodies.
func (r *Reader) grayCatalog(ctx context.Context) (map[string]string, error) {
	u, err := url.Parse(r.CatalogURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") || u.EscapedPath() != "/api/pricing" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errSourceUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		return nil, errSourceUnavailable
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{}
	if r.HTTPClient != nil {
		client = *r.HTTPClient
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, sourceError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > knowledgeResponseBytes {
		return nil, errSourceUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, knowledgeResponseBytes+1))
	if err != nil || len(raw) > knowledgeResponseBytes {
		return nil, errSourceUnavailable
	}
	var doc struct {
		Success bool             `json:"success"`
		Data    []grayCatalogRow `json:"data"`
	}
	if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || common.Unmarshal(raw, &doc) != nil || !doc.Success || doc.Data == nil || len(doc.Data) > knowledgeMaxCatalogRows {
		return nil, errSourceUnavailable
	}
	models := make(map[string]string, len(doc.Data))
	for _, row := range doc.Data {
		if !grayModelName.MatchString(row.Model) || redactSource(row.Model) != row.Model {
			continue
		}
		if _, dup := models[row.Model]; dup {
			return nil, errSourceUnavailable
		}
		switch row.Light {
		case "green", "standby", "yellow", "red", "gray":
			models[row.Model] = row.Light
		default:
			models[row.Model] = "unknown"
		}
	}
	return models, nil
}

type grayEventRow struct {
	RequestID, PublicModel, Result, Reason string
	HTTPStatus                             int
	CompletedAt                            int64
	ResultValid                            bool
}

func (e grayEventRow) systemFailure() bool {
	// Real traffic is persisted as suspected even when the wire classifier
	// identified an upstream failure. The reason must independently match.
	if (e.Result != "suspected" && e.Result != "failure") || (e.HTTPStatus != 403 && (e.HTTPStatus < 500 || e.HTTPStatus > 599)) {
		return false
	}
	switch e.Reason {
	case "upstream_auth", "upstream_model_permission", "upstream_quota", "upstream_rate_limit", "upstream_error":
		return true
	case "upstream_http_error":
		return e.HTTPStatus >= 500
	default:
		return false
	}
}
func (r *Reader) PublicModelHealth(ctx context.Context, model string) (bridgeapi.PublicHealth, error) {
	var out bridgeapi.PublicHealth
	now, err := r.admitPublic()
	if err != nil {
		return out, err
	}
	if !grayModelName.MatchString(model) {
		return out, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, sourceQueryTimeout)
	defer cancel()
	models, err := r.grayCatalog(ctx)
	if err != nil {
		return out, err
	}
	light, ok := models[model]
	if !ok {
		return out, ErrNotFound
	}
	var events []grayEventRow
	err = r.DB.WithContext(ctx).Table("ztapi_health_events").
		Select("request_id, public_model, completed_at, result, reason, http_status, result_valid").
		Where("public_model = ? AND completed_at BETWEEN ? AND ? AND source = ? AND stale_generation = ?", model, now.Unix()-300, now.Unix(), "real", false).
		Order("completed_at DESC, id DESC").Limit(256).Find(&events).Error
	if err != nil {
		return out, sourceError(ctx, err)
	}
	out = bridgeapi.PublicHealth{Model: model, Light: light, Summary: "近五分钟暂无可核实的请求结果。"}
	streak := true
	seen := map[string]bool{}
	success, failure := false, false
	for _, e := range events {
		if e.PublicModel != model {
			continue
		}
		sys := e.systemFailure()
		failure = failure || sys
		success = success || (e.Result == "success" && e.ResultValid)
		if !sys || e.RequestID == "" || e.CompletedAt < now.Unix()-180 {
			streak = false
		}
		if streak {
			seen[e.RequestID] = true
			if len(seen) >= 3 {
				out.Escalate = true
			}
		}
	}
	switch {
	case out.Escalate:
		out.Summary = "近三分钟连续出现系统侧错误，建议人工核查。"
	case failure && success:
		out.Summary = "近五分钟既有成功结果，也有未成功的请求。"
	case failure:
		out.Summary = "近五分钟有未成功的请求记录。"
	case success:
		out.Summary = "近五分钟有已核实的成功结果。"
	}
	return out, nil
}

func (r *Reader) readSnapshot(ctx context.Context, fn func(*gorm.DB) error) error {
	opts := sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if r.DB.Dialector.Name() == "sqlite" {
		opts.Isolation = sql.LevelDefault
	}
	err := r.DB.WithContext(ctx).Transaction(fn, &opts)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return sourceError(ctx, err)
	}
	return err
}

func (r *Reader) PublicDiagnoseRequest(ctx context.Context, id string) (bridgeapi.PublicDiagnosis, error) {
	var out bridgeapi.PublicDiagnosis
	if _, err := r.admitPublic(); err != nil {
		return out, err
	}
	if !bridgeapi.ValidPublicRequestID(id) {
		return out, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, sourceQueryTimeout)
	defer cancel()
	models, err := r.grayCatalog(ctx)
	if err != nil {
		return out, err
	}
	err = r.readSnapshot(ctx, func(tx *gorm.DB) error {
		var admissions []struct {
			RequestID, PublicModel string
			UserID, HTTPStatus     int
			StartedAt              int64
		}
		err := tx.Table("ztapi_health_requests AS h").Select("h.request_id, h.public_model, h.user_id, h.started_at, e.http_status").
			Joins("LEFT JOIN ztapi_health_events AS e ON h.execution_id=e.execution_id AND h.request_id=e.request_id AND h.public_model=e.public_model").
			Where("h.request_id = ?", id).Limit(2).Find(&admissions).Error
		if err != nil {
			return err
		}
		var ss []sourceSettlementRow
		err = tx.Table("ztapi_request_settlements").Select("id, request_id, user_id, public_model, created_at, status, operation_id, initial_reserved_quota, reserved_quota, charged_quota, token_charged_quota, refunded_quota, last_ledger_id, (charged_quota IS NOT NULL AND token_charged_quota IS NOT NULL AND refunded_quota IS NOT NULL) AS amounts_known").
			Where("request_id = ?", id).Limit(2).Find(&ss).Error
		if err != nil {
			return err
		}
		if len(admissions) > 1 || len(ss) > 1 || len(admissions)+len(ss) == 0 {
			return ErrNotFound
		}
		var at time.Time
		out.Settlement = "unknown"
		if len(ss) != 0 {
			s := ss[0]
			if s.RequestID != id || s.UserID <= 0 {
				return ErrNotFound
			}
			out.Model, at = s.PublicModel, s.CreatedAt
		}
		if len(admissions) != 0 {
			h := admissions[0]
			if h.RequestID != id || h.UserID <= 0 || (len(ss) != 0 && (ss[0].UserID != h.UserID || ss[0].PublicModel != h.PublicModel)) {
				return ErrNotFound
			}
			out.Model = h.PublicModel
			if h.StartedAt > 0 {
				at = time.Unix(h.StartedAt, 0)
			}
			if h.HTTPStatus >= 100 && h.HTTPStatus <= 599 {
				out.HTTPStatus = h.HTTPStatus
			}
		}
		if _, ok := models[out.Model]; !ok {
			return ErrNotFound
		}
		if !at.IsZero() {
			out.Time = at.UTC().Format(time.RFC3339)
		}
		if len(ss) != 0 {
			s := ss[0]
			switch s.Status {
			case "reserved", "pending":
				out.Settlement = "pending"
			case "settled":
				if !s.AmountsKnown {
					break
				}
				net, _, err := (&Reader{DB: tx}).netCharge(ctx, s.UserID, s)
				if err != nil {
					return err
				}
				if net != "" {
					out.Settlement = "settled"
				}
			case "released":
				if grayFullRelease(tx, s) {
					out.Settlement = "released"
				}
			}
		}
		return nil
	})
	if err != nil {
		return bridgeapi.PublicDiagnosis{}, err
	}
	return out, nil
}

func grayFullRelease(tx *gorm.DB, s sourceSettlementRow) bool {
	if !s.AmountsKnown || s.OperationID == "" || s.InitialReservedQuota <= 0 || s.ReservedQuota < s.InitialReservedQuota || s.ChargedQuota != 0 || s.TokenChargedQuota != 0 || s.RefundedQuota != 0 || s.LastLedgerID <= 0 {
		return false
	}
	var rows []struct {
		ID, Delta                  int64
		IdempotencyKey, SourceType string
	}
	if tx.Table("balance_ledgers").Select("id, delta, idempotency_key, source_type").Where("user_id = ? AND request_id = ?", s.UserID, s.RequestID).Order("id").Limit(65).Find(&rows).Error != nil || len(rows) < 2 || len(rows) > 64 {
		return false
	}
	prefix := "ztapi:" + s.OperationID + ":"
	reserved := int64(0)
	for i, row := range rows {
		if i == len(rows)-1 {
			if reserved != s.ReservedQuota || row.ID != s.LastLedgerID || row.SourceType != "billing_refund" || row.Delta != reserved {
				return false
			}
			switch row.IdempotencyKey {
			case prefix + "release", prefix + "no-charge", prefix + "media-no-charge", prefix + "upstream-rejected":
				return true
			}
			return false
		}
		if row.SourceType != "usage_reservation" || row.Delta >= 0 || row.Delta < -(s.ReservedQuota-reserved) {
			return false
		}
		reserved -= row.Delta
		if i == 0 {
			if reserved != s.InitialReservedQuota || row.IdempotencyKey != prefix+"begin" {
				return false
			}
		} else if row.IdempotencyKey != prefix+"reserve:"+strconv.FormatInt(reserved, 10) {
			return false
		}
	}
	return false
}

func (r *Reader) accountSnapshot(ctx context.Context, user int) (bridgeapi.AccountSnapshot, error) {
	var out bridgeapi.AccountSnapshot
	if user <= 0 {
		return out, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, sourceQueryTimeout)
	defer cancel()
	err := r.readSnapshot(ctx, func(tx *gorm.DB) error {
		var rows []struct{ Quota *int64 }
		if err := tx.Table("users").Select("quota").Where("id = ? AND status = ? AND deleted_at IS NULL", user, common.UserStatusEnabled).Limit(1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 {
			return ErrNotFound
		}
		out.UserID = user
		if rows[0].Quota != nil {
			out.BalanceU = sourceBalanceU(*rows[0].Quota)
		}
		recent, err := (&Reader{DB: tx, Now: r.Now}).recentRequests(ctx, user, 5)
		if err != nil {
			return err
		}
		out.Requests = make([]bridgeapi.Diagnosis, 0, len(recent))
		for _, d := range recent {
			out.Requests = append(out.Requests, bridgeapi.Diagnosis(d))
		}
		return nil
	})
	if err != nil {
		return bridgeapi.AccountSnapshot{}, err
	}
	return out, nil
}
