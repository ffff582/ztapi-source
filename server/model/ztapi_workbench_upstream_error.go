package model

import (
	"context"
	"encoding/json"
	"net/http"
)

type ZTAPIWorkbenchUpstreamError struct {
	Type  string `json:"type,omitempty"`
	Code  string `json:"code,omitempty"`
	Param string `json:"param,omitempty"`
}

// RecordZTAPIWorkbenchUpstreamError annotates an existing, owner-bound attempt.
// It cannot create an attempt, change its observed status, or move funds.
func RecordZTAPIWorkbenchUpstreamError(ctx context.Context, task, hold string, userID, tokenID, status int, metadata ZTAPIWorkbenchUpstreamError) error {
	if metadata == (ZTAPIWorkbenchUpstreamError{}) {
		return nil
	}
	if DB == nil || task == "" || hold == "" || userID <= 0 || tokenID <= 0 || status < http.StatusBadRequest || status >= http.StatusInternalServerError {
		return ErrZTAPISettlementInvalid
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	settlement := DB.WithContext(ctx).Model(&ZTAPIRequestSettlement{}).Select("id").
		Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND dispatched = ?", hold, task, userID, tokenID, true)
	result := DB.WithContext(ctx).Model(&ZTAPIRequestAttempt{}).
		Where("settlement_id IN (?) AND attempt = 1 AND http_status = ? AND workbench_upstream_error IS NULL", settlement, status).
		UpdateColumn("workbench_upstream_error", string(data))
	return result.Error
}
