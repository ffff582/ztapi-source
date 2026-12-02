package controller_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestXcloudSampleReviewedNoChargeHTTPAuthorization(t *testing.T) {
	db, engine := setupBalanceLedgerControllerTest(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}))
	finance, financeAuth := createBalanceLedgerOperator(t, db, "xcloud-wire-finance", common.RoleFinanceUser)
	support, supportAuth := createBalanceLedgerOperator(t, db, "xcloud-wire-support", common.RoleSupportUser)
	path := "/api/admin/request-settlements/10260/reconcile-xcloud-no-charge"
	payload := `{"supplier_request_id":"wire-abcd","evidence_sha256":"` + strings.Repeat("a", 64) + `"}`
	assertBalanceLedgerDenied(t, performBalanceLedgerRequest(t, engine, http.MethodPost, path, support, supportAuth, payload))
	for _, bad := range []string{`{}`, `{"supplier_request_id":"wire-abcd","evidence_sha256":"bad"}`, payload[:len(payload)-1] + `,"trusted":true}`} {
		response := performBalanceLedgerRequest(t, engine, http.MethodPost, path, finance, financeAuth, bad)
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	}
	response := performBalanceLedgerRequest(t, engine, http.MethodPost, path, finance, financeAuth, payload)
	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
}
