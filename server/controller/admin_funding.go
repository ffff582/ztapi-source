package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func PatchUserFundingTag(c *gin.Context) {
	userID, ok := parseAdminUserID(c)
	if !ok {
		return
	}
	if !common.HasAdminPermission(c.GetInt("role"), common.PermissionBalanceWrite) {
		writeAdminUserError(c, model.ErrAdminUserForbidden)
		return
	}
	var request struct {
		FundingKind model.FundingClass `json:"funding_kind"`
		Reason      *string            `json:"reason"`
	}
	if err := decodeAdminFundingRequest(c, &request, false, "funding_kind", "reason"); err != nil {
		writeAdminUserError(c, err)
		return
	}
	reason := "manual admin funding classification"
	if request.Reason != nil {
		reason = *request.Reason
	}
	tag, err := model.SetAdminUserFundingTag(userID, c.GetInt("id"), c.GetInt("role"), request.FundingKind, reason)
	if err != nil {
		writeAdminUserError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"user_id": userID, "funding_kind": tag})
}

func decodeAdminFundingRequest(c *gin.Context, dst any, ignoreUnknown bool, allowed ...string) error {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10))
	if err != nil {
		return err
	}
	if err = common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)); err != nil {
		return err
	}
	// Go's JSON decoder also accepts case-insensitive aliases; financial input
	// must not allow conflicting spellings of the same field.
	var fields map[string]json.RawMessage
	if err = common.Unmarshal(body, &fields); err != nil || fields == nil {
		return errors.New("admin funding request must be a JSON object")
	}
	for name, value := range fields {
		known := false
		for _, field := range allowed {
			if name != field && strings.EqualFold(name, field) {
				return errors.New("invalid admin funding request field")
			}
			known = known || name == field
		}
		if (!known && !ignoreUnknown) || (known && bytes.Equal(bytes.TrimSpace(value), []byte("null"))) {
			return errors.New("invalid admin funding request field")
		}
	}
	return common.Unmarshal(body, dst)
}
