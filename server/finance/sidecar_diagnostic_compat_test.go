package finance

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestStandaloneDiagnosticCannotBorrowPreviousFact(t *testing.T) {
	base, token := api(t, common.RoleRootUser)
	h := base.(*handler)
	source := &testSource{verificationCostSnapshot(), common.RoleRootUser}
	h.source = source
	ctx := context.Background()
	post := func(in Submission, want int) {
		t.Helper()
		w := request(h, token, http.MethodPost, prefix+"facts", verificationCostBody(t, in), h.origin)
		require.Equal(t, want, w.Code, w.Body.String())
	}
	invoice := Submission{Kind: "cost", Ref: "2026-09:7", IdempotencyKey: "diag-compat-month",
		Cost: &Cost{Month: "2026-09", ChannelID: 7, Supplier: "Xcloud", Gross: "1", Refund: "0",
			Currency: "USDT", Rate: "1", Complete: true, Evidence: "September invoice"}}
	month, err := h.store.Append(ctx, invoice, 1, h.now())
	require.NoError(t, err)
	cost := diagnosticExample()
	in := Submission{Kind: "direct_cost", DirectCost: &cost, IdempotencyKey: "diag-compat-initial"}
	t.Setenv(directDiagnosticApprovalEnv, "")
	post(in, http.StatusBadRequest)
	in.PreviousID = month.ID
	post(in, http.StatusBadRequest) // An ID alone is not even an invoice-only amendment.
	cost.Coverage, cost.CoverageEvidence, cost.MonthCostFactID = "included", invoice.Cost.Evidence, month.ID
	post(in, http.StatusConflict) // Real matching invoice, but no approved diagnostic predecessor.
	rows, err := h.store.List(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	cost.Coverage, cost.CoverageEvidence, cost.MonthCostFactID = "unknown", "", 0
	in.PreviousID = 0
	// Independent SHA-256 of diagnosticExample in the 9d77e68 v1 approval format.
	const syntheticV1Approval = "e053707fe655d3407e083ac6e740610cc88dfed5b088fbc424633f4391e045ae"
	t.Setenv(directDiagnosticApprovalEnv, syntheticV1Approval)
	source.s.Channels[0].BaseURL = "https://www.xcloudtoken.com.invalid"
	post(in, http.StatusBadRequest)
	source.s.Channels[0].BaseURL = "https://www.xcloudtoken.com"
	post(in, http.StatusCreated)
	approved, err := h.store.Append(ctx, in, 1, h.now()) // Exact retry, same fact.
	require.NoError(t, err)
	t.Setenv(directDiagnosticApprovalEnv, "")
	in.PreviousID, in.IdempotencyKey = approved.ID, "diag-compat-reconciliation"
	cost.Coverage, cost.CoverageEvidence, cost.MonthCostFactID = "included", invoice.Cost.Evidence, month.ID
	source.role = common.RoleFinanceUser
	post(in, http.StatusForbidden)
	source.role = common.RoleRootUser
	added := int64(2)
	cost.CacheWrite5m = &added
	post(in, http.StatusConflict)
	cost.CacheWrite5m = nil
	cost.CacheWrite1h = &added
	post(in, http.StatusConflict)
	cost.CacheWrite1h = nil
	invoice.PreviousID, invoice.IdempotencyKey = month.ID, "diag-compat-invoice-revision"
	invoice.Cost.ExcludedDirectBillRefs = []string{directCostRef(&cost)}
	current, err := h.store.Append(ctx, invoice, 1, h.now())
	require.NoError(t, err)
	post(in, http.StatusConflict) // Superseded invoice.
	cost.MonthCostFactID = current.ID
	post(in, http.StatusConflict) // Current invoice explicitly excludes this bill.
	cost.Coverage = "extra"
	post(in, http.StatusConflict) // The excluded bill requires independent evidence.
	cost.CoverageEvidence = "independent supplier charge receipt"
	post(in, http.StatusCreated)
	post(in, http.StatusCreated)
	rows, err = h.store.List(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 4) // Two invoices, one diagnostic, one reconciliation.
}

func TestStandaloneDiagnosticAndManagedVerificationShareSupplierBillIdentity(t *testing.T) {
	for _, diagnosticFirst := range []bool{false, true} {
		name := "verification-first"
		if diagnosticFirst {
			name = "diagnostic-first"
		}
		t.Run(name, func(t *testing.T) {
			base, token := api(t, common.RoleRootUser)
			h := base.(*handler)
			h.source = &testSource{verificationCostSnapshot(), common.RoleRootUser}
			cost := diagnosticExample()
			t.Setenv(directDiagnosticApprovalEnv, directDiagnosticDigest(&cost))
			diagnostic := Submission{Kind: "direct_cost", DirectCost: &cost, IdempotencyKey: "diag-compat-collision"}
			verification := verificationCostSubmission(t, 41)
			verification.TestCost.Status, verification.TestCost.EvidenceType = "confirmed", "supplier_statement"
			verification.TestCost.Evidence, verification.TestCost.SupplierBillID = "supplier statement", strings.ToUpper(cost.BillID)
			first, second := verification, diagnostic
			if diagnosticFirst {
				first, second = second, first
			}
			for _, step := range []struct {
				in   Submission
				want int
			}{{first, http.StatusCreated}, {second, http.StatusConflict}} {
				w := request(h, token, http.MethodPost, prefix+"facts", verificationCostBody(t, step.in), h.origin)
				require.Equal(t, step.want, w.Code, w.Body.String())
			}
			rows, err := h.store.List(context.Background())
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, first.Kind, rows[0].Kind)
		})
	}
}
