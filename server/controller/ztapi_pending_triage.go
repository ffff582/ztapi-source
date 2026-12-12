package controller

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const pendingQueuePageSize = 30
const pendingQueueScanLimit = 1024

type pendingQueueItem struct {
	ID            uint   `json:"id"`
	CreatedAt     int64  `json:"created_at"`
	UserID        int    `json:"user_id"`
	Username      string `json:"username"`
	Internal      bool   `json:"internal"`
	Model         string `json:"model"`
	Channels      []int  `json:"channels"`
	HTTPStatus    []int  `json:"http_status"`
	Terminal      string `json:"terminal,omitempty"`
	WriteState    string `json:"write_state,omitempty"`
	ReservedQuota int64  `json:"reserved_quota"`
	Tier          string `json:"tier"`
	Reason        string `json:"reason"`
	ReadyAt       int64  `json:"ready_at,omitempty"`
	Xcloud        bool   `json:"xcloud"`
	BillCount     int64  `json:"bill_count"`
	CashMicroU    int64  `json:"cash_micro_u"`
	CanRelease    bool   `json:"can_release"`
	CanBill       bool   `json:"can_bill"`
}

func GetAdminZTAPIPendingQueue(c *gin.Context) {
	if !ztapiSupplierRefundPermission(c, common.PermissionFinanceRead) {
		return
	}
	filter := c.Query("tier")
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 1_000_000 || (filter != "" && filter != "A" && filter != "B" && filter != "C") {
		c.Status(http.StatusBadRequest)
		return
	}
	var totals struct {
		Count         int64
		Customers     int64
		ReservedQuota int64
	}
	counts := map[string]int{"A": 0, "B": 0, "C": 0}
	items := make([]pendingQueueItem, 0, pendingQueuePageSize)
	matching := 0
	err = model.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		pending := tx.Model(&model.ZTAPIRequestSettlement{}).Where("status = ?", model.ZTAPISettlementPending)
		if err := pending.Select("COUNT(*) AS count, COUNT(DISTINCT user_id) AS customers, COALESCE(SUM(reserved_quota),0) AS reserved_quota").Scan(&totals).Error; err != nil {
			return err
		}
		var rows []model.ZTAPIRequestSettlement
		if err := tx.Where("status = ?", model.ZTAPISettlementPending).Order("id desc").Limit(pendingQueueScanLimit).Find(&rows).Error; err != nil {
			return err
		}
		now := time.Now()
		for _, row := range rows {
			t, err := model.InspectZTAPIPendingTriage(tx, row, now)
			if err != nil {
				return err
			}
			_, canBill := service.BuildZTAPIPendingObservedProof(row, &t)
			counts[t.Tier]++
			if filter != "" && t.Tier != filter {
				continue
			}
			matching++
			if matching <= (page-1)*pendingQueuePageSize || len(items) >= pendingQueuePageSize {
				continue
			}
			var user struct {
				Username   string
				FundingTag model.FundingClass
			}
			q, expr, args := model.AdminFundingTagProjection(tx.Model(&model.User{}).Unscoped())
			if err := q.Where("users.id = ?", row.UserID).Select("users.username, "+expr+" AS funding_tag", args...).Scan(&user).Error; err != nil {
				return err
			}
			item := pendingQueueItem{ID: row.ID, CreatedAt: row.CreatedAt.Unix(), UserID: row.UserID, Username: user.Username,
				Internal: user.FundingTag == model.FundingInternalTest, Model: row.PublicModel, ReservedQuota: row.ReservedQuota,
				Tier: t.Tier, Reason: t.Reason, Xcloud: t.Xcloud, BillCount: t.BillCount, CashMicroU: t.CashMicroU, CanRelease: t.CanRelease, CanBill: canBill}
			if !t.NotBefore.IsZero() {
				item.ReadyAt = t.NotBefore.Unix()
			}
			if t.Evidence != nil {
				if safe := t.Evidence.Sanitized(); safe != nil {
					item.Terminal, item.WriteState = safe.UpstreamTerminal, safe.DownstreamWriteState
				}
			}
			for _, a := range t.Attempts {
				item.Channels = append(item.Channels, a.ChannelID)
				item.HTTPStatus = append(item.HTTPStatus, a.HTTPStatus)
			}
			items = append(items, item)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "待核队列暂不可用"})
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"total": totals.Count, "customers": totals.Customers, "reserved_quota": totals.ReservedQuota,
		"tiers": counts, "items": items, "page": page, "page_size": pendingQueuePageSize, "matching": matching, "classification_truncated": totals.Count > pendingQueueScanLimit})
}

func ApplyAdminZTAPIPendingQueue(c *gin.Context) {
	if !ztapiSupplierRefundPermission(c, common.PermissionFinanceWrite) {
		return
	}
	operator := c.GetInt("id")
	if operator <= 0 {
		c.Status(http.StatusForbidden)
		return
	}
	var input struct {
		Action string `json:"action"`
		IDs    []uint `json:"ids"`
	}
	raw, ok := ztapiSupplierRefundReadBody(c, "action|ids")
	if !ok || common.Unmarshal(raw, &input) != nil || len(input.IDs) < 1 || len(input.IDs) > 20 || (input.Action != "release" && input.Action != "bill") {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "不支持的核销指令"})
		return
	}
	type result struct {
		ID       uint   `json:"id"`
		Status   string `json:"status"`
		ProofID  uint   `json:"proof_id,omitempty"`
		LedgerID int    `json:"ledger_id,omitempty"`
	}
	seen := make(map[uint]bool, len(input.IDs))
	results := make([]result, 0, len(input.IDs))
	for _, id := range input.IDs {
		if id == 0 || seen[id] {
			c.Status(http.StatusBadRequest)
			return
		}
		seen[id] = true
	}
	for _, id := range input.IDs {
		if c.Request.Context().Err() != nil {
			break
		}
		res := result{ID: id, Status: "conflict"}
		if input.Action == "release" {
			row, err := model.ReleaseZTAPITriagedPending(id, operator, time.Now())
			if err == nil {
				res.Status = "released"
				res.LedgerID = row.LastLedgerID
				if row.CacheSyncPending {
					res.Status = "cache_pending"
				}
			}
		} else {
			proof, err := service.ConfirmZTAPIPendingObservedBilling(model.DB.WithContext(c.Request.Context()), id, operator, time.Now())
			res.ProofID = proof
			if err == nil {
				res.Status = "settled"
			} else if errors.Is(err, model.ErrBalanceLedgerCacheSync) {
				res.Status = "cache_pending"
			} else if errors.Is(err, model.ErrZTAPIAttemptBillingPending) {
				res.Status = "review_pending"
			}
		}
		results = append(results, res)
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"items": results})
}
