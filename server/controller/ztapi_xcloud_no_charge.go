package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func ReconcileZTAPIXcloudSampleNoCharge(c *gin.Context) {
	if !ztapiSupplierRefundPermission(c, common.PermissionFinanceWrite) {
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	raw, ok := ztapiSupplierRefundReadBody(c, "supplier_request_id|evidence_sha256")
	var input struct {
		SupplierRequestID string `json:"supplier_request_id"`
		EvidenceSHA256    string `json:"evidence_sha256"`
	}
	if err != nil || id == 0 || !ok || common.Unmarshal(raw, &input) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid Xcloud evidence identity"})
		return
	}
	resolutionID, err := model.ReconcileZTAPIXcloudSampleNoCharge(uint(id), c.GetInt("id"), input.SupplierRequestID, input.EvidenceSHA256)
	if err == nil {
		common.ApiSuccess(c, gin.H{"id": id, "resolution_id": resolutionID, "monitor_status": "no_charge"})
		return
	}
	status, message := http.StatusServiceUnavailable, "Xcloud reconciliation temporarily unavailable"
	switch {
	case errors.Is(err, model.ErrZTAPISettlementInvalid):
		status, message = http.StatusBadRequest, "invalid Xcloud evidence identity"
	case errors.Is(err, model.ErrZTAPISettlementConflict):
		status, message = http.StatusConflict, "existing evidence does not authorize Xcloud monitor reconciliation"
	case errors.Is(err, model.ErrZTAPISupplierRefundUnauthorized):
		status, message = http.StatusForbidden, "permission denied"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, message = http.StatusNotFound, "request settlement not found"
	}
	c.JSON(status, gin.H{"success": false, "message": message})
}
