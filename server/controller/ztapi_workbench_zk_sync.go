package controller

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const workbenchZkMaxHTTPBody = 3 * 1024 * 1024

func GetZTAPIWorkbenchZkSyncSlot(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "code": "SIGN_IN_REQUIRED"})
		return
	}
	slotAuth := c.GetHeader("X-ZTAPI-ZK-Slot-Auth")
	env, err := model.GetZTAPIWorkbenchZkSyncSlot(userID, slotAuth)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrZTAPIWorkbenchZkAuthRejected):
			c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "ZK_SYNC_AUTH_REJECTED"})
		case errors.Is(err, model.ErrZTAPIWorkbenchZkInvalidInput):
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "ZK_SYNC_ENVELOPE_INVALID"})
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "code": "ZK_SYNC_TRANSPORT_UNAVAILABLE"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": env})
}

func PutZTAPIWorkbenchZkSyncSlot(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "code": "SIGN_IN_REQUIRED"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, workbenchZkMaxHTTPBody)
	var input model.ZTAPIWorkbenchZkEnvelopeInput
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "ZK_SYNC_ENVELOPE_INVALID"})
		return
	}
	rev, err := model.PutZTAPIWorkbenchZkSyncSlot(userID, input)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrZTAPIWorkbenchZkConflict):
			c.JSON(http.StatusConflict, gin.H{"success": false, "code": "ZK_SYNC_CONFLICT"})
		case errors.Is(err, model.ErrZTAPIWorkbenchZkAuthRejected):
			c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "ZK_SYNC_AUTH_REJECTED"})
		case errors.Is(err, model.ErrZTAPIWorkbenchZkQuotaRequired):
			c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "ZK_SYNC_QUOTA_REQUIRED"})
		case errors.Is(err, model.ErrZTAPIWorkbenchZkPayloadLimit):
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "code": "ZK_SYNC_QUOTA_EXCEEDED"})
		case errors.Is(err, model.ErrZTAPIWorkbenchZkInvalidInput):
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "ZK_SYNC_ENVELOPE_INVALID"})
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "code": "ZK_SYNC_TRANSPORT_UNAVAILABLE"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    gin.H{"ok": true, "revision": rev},
	})
}
