package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	ZTAPIWorkbenchRC39VisionMaxNanoU  = 500_000_000
	ZTAPIWorkbenchRC39VisionMaxWires  = 17
	ZTAPIWorkbenchRC39VisionMaxOutput = 1024
	ZTAPIWorkbenchRC39VisionMaxWire   = 16 << 10
	// Fixed registry identity: changing config, task keys or listener restarts
	// must not grant another budget against the same wallet database.
	ZTAPIWorkbenchRC39VisionBatchID    = "b7f583e4-49c0-4c99-9ce7-945ffbf7b839"
	ZTAPIWorkbenchRC39VisionHDBatchID  = "b93ad48a-66c4-43bf-b871-d463f223c4f9"
	ZTAPIWorkbenchRC39VisionHDMaxNanoU = 4_000_000_000
	ZTAPIWorkbenchRC39VisionHDMaxQuota = 2_000_000
	ZTAPIWorkbenchRC39VisionHDMaxWire  = 64 << 10
	ZTAPIWorkbenchRC40VisionBatchID    = "9cb86cef-ddcf-4389-8d92-bc05e135c949"
	ZTAPIWorkbenchRC40VisionQAUsername = "rc40v9cb86cefdd"
)

func ZTAPIWorkbenchRC39VisionHDWalletQuota(nanoU int64) (int64, bool) {
	// The isolated HD authorizations fix both units independently of legacy caps.
	if nanoU != ZTAPIWorkbenchRC39VisionHDMaxNanoU || common.QuotaPerUnit != 500_000 {
		return 0, false
	}
	return ZTAPIWorkbenchRC39VisionHDMaxQuota, true
}

func (p ZTAPIWorkbenchPilotPolicy) IsRC39VisionHD() bool {
	return p.RC39VisionMetering && rc39VisionHDBatch(p.BatchID)
}

func rc39VisionHDBatch(batch string) bool {
	return batch == ZTAPIWorkbenchRC39VisionHDBatchID || batch == ZTAPIWorkbenchRC40VisionBatchID || batch == ZTAPIWorkbenchRC40VisionSupplementBatchID
}

func (p ZTAPIWorkbenchPilotPolicy) IsRC40VisionMetering() bool {
	return p.RC39VisionMetering && p.BatchID == ZTAPIWorkbenchRC40VisionBatchID
}

func (p ZTAPIWorkbenchPilotPolicy) RC40VisionQAUsername() string {
	switch {
	case p.IsRC40VisionMetering():
		return ZTAPIWorkbenchRC40VisionQAUsername
	case p.IsRC40VisionSupplement():
		return ZTAPIWorkbenchRC40VisionSupplementQAUsername
	default:
		return ""
	}
}

// CheckRC40VisionIndependentAccount rejects reusing a prior QA even after a rename.
func (p ZTAPIWorkbenchPilotPolicy) CheckRC40VisionIndependentAccount(tx *gorm.DB) error {
	priorBatches := []string{ZTAPIWorkbenchRC39VisionBatchID, ZTAPIWorkbenchRC39VisionHDBatchID}
	if p.IsRC40VisionSupplement() {
		if p.UserID == ztapiWorkbenchRC40PriorQAUserID {
			return ErrZTAPISettlementConflict
		}
		priorBatches = append(priorBatches, ZTAPIWorkbenchRC40VisionBatchID)
	}
	var prior int64
	if err := tx.Model(&ZTAPIWorkbenchTask{}).Where("user_id = ? AND pilot_batch_id IN ?", p.UserID, priorBatches).Count(&prior).Error; err != nil {
		return err
	}
	if prior != 0 {
		return ErrZTAPISettlementConflict
	}
	return nil
}

func rc40VisionOwnersMatch(p ZTAPIWorkbenchPilotPolicy, user *User, token *Token) bool {
	keyID, isWorkbenchName := strings.CutPrefix(token.Name, "workbench-r37-")
	return user.Id == p.UserID && user.Username == p.RC40VisionQAUsername() && user.Group == p.QAGroup &&
		user.Role == common.RoleCommonUser && user.Status == common.UserStatusEnabled && !user.DeletedAt.Valid &&
		token.WorkbenchOnly && token.Group == "" && !token.CrossGroupRetry && token.ModelLimitsEnabled && token.ModelLimits == p.PublicModel &&
		isWorkbenchName && workbenchTaskPattern.MatchString(keyID)
}

func rc39VisionRoute(public string) (approvedWorkbenchRouteSpec, string, bool) {
	switch public {
	case "zt-claude-fable-5", "zt-claude-haiku-4.5", "zt-claude-opus-4.6", "zt-claude-opus-4.7",
		"zt-claude-opus-4.8", "zt-claude-opus-5", "zt-claude-opus-5.5", "zt-claude-sonnet-4.6", "zt-claude-sonnet-5",
		"zt-claude-fable-5-1", "zt-claude-fable-5-2", "zt-claude-haiku-5.5", "zt-claude-sonnet-5.5",
		"zt-gpt-6.1-terra", "zt-gpt-6.2-astra", "zt-gpt-6.2-sol", "zt-kimi-k2.5":
	default:
		return approvedWorkbenchRouteSpec{}, "", false
	}
	spec, ok := approvedJointWorkbenchRoutes[public]
	prefix := ""
	if strings.HasSuffix(spec.Origin, "/hub") {
		prefix = "/hub"
	}
	switch spec.UpstreamProtocol {
	case "messages":
		return spec, prefix + ZTAPIWorkbenchMessagesPath, ok
	case "chat-completions":
		return spec, prefix + ZTAPIWorkbenchChatPath, ok
	case "responses":
		return spec, prefix + "/v1/responses", ok
	default:
		return spec, "", false
	}
}

func (p ZTAPIWorkbenchPilotPolicy) validRC39VisionPolicy() bool {
	spec, path, ok := rc39VisionRoute(p.PublicModel)
	ceiling, quotaOK := ZTAPIWorkbenchPilotWalletQuota(ZTAPIWorkbenchRC39VisionMaxNanoU)
	validBatchBudget := quotaOK && p.BatchID == ZTAPIWorkbenchRC39VisionBatchID && p.BudgetQuota <= ceiling
	if p.IsRC40VisionSupplement() {
		quota, ok := ZTAPIWorkbenchRC40VisionSupplementWalletQuota(ZTAPIWorkbenchRC40VisionSupplementNanoU)
		validBatchBudget = ok && p.BudgetQuota == quota && p.QAGroup == "default" &&
			p.UserID != ztapiWorkbenchRC40PriorQAUserID && p.MaxRequests == ZTAPIWorkbenchRC40VisionSupplementMaxRequests &&
			rc40VisionSupplementModel(p.PublicModel)
	} else if p.IsRC39VisionHD() {
		quota, ok := ZTAPIWorkbenchRC39VisionHDWalletQuota(ZTAPIWorkbenchRC39VisionHDMaxNanoU)
		validBatchBudget = ok && p.BudgetQuota == quota
	}
	if p.IsRC40VisionMetering() && (p.MaxRequests != ZTAPIWorkbenchRC39VisionMaxWires || p.QAGroup != "default") {
		return false
	}
	return ok && validBatchBudget && p.Native && !p.MeteringSample && !p.MeteringImage &&
		(p.QAGroup == "test" || p.QAGroup == "default") &&
		p.UpstreamPath == "" && p.ChannelID == spec.ChannelID &&
		p.SourceModel == spec.SourceModel && p.UpstreamOrigin == spec.Origin && p.UpstreamModel == spec.UpstreamModel && p.WirePath == path &&
		workbenchHashPattern.MatchString(p.ProbeBodySHA256) && p.ProbeBodySHA256 != strings.Repeat("0", 64) &&
		workbenchHashPattern.MatchString(p.CredentialSHA256) && p.CredentialSHA256 != strings.Repeat("0", 64)
}

// BindRC39VisionExecution creates a runtime-only capability. JSON cannot
// grant it and the normal platform approval predicate is not involved.
func (p ZTAPIWorkbenchPilotPolicy) BindRC39VisionExecution(e ZTAPIWorkbenchExecution, now time.Time) (ZTAPIWorkbenchExecution, string, bool) {
	spec, _, ok := rc39VisionRoute(p.PublicModel)
	if !ok || !p.RC39VisionMetering || !p.ValidAt(now) || e.Role != "project" ||
		e.ClientProtocol != spec.ClientProtocol || e.UpstreamProtocol != spec.UpstreamProtocol ||
		e.SourceModel != spec.SourceModel || e.UpstreamModel != spec.UpstreamModel || e.PinnedChannelID != p.ChannelID ||
		e.ImageInputs != ZTAPIWorkbenchInlineImageInputs || e.ImageReceiptSHA256 != "" || e.ImageProbeBodySHA256 != p.ProbeBodySHA256 ||
		e.MaxInputTokensPerImage < 1 || e.MaxInputTokensPerImage > ZTAPIWorkbenchMaxInputTokensPerImage {
		return ZTAPIWorkbenchExecution{}, "", false
	}
	e.rc39VisionBatchID = p.BatchID
	return e, spec.ProviderFamily, true
}

func (e ZTAPIWorkbenchExecution) IsRC39VisionMetering() bool { return e.rc39VisionBatchID != "" }

func (e ZTAPIWorkbenchExecution) IsRC39VisionHD() bool {
	return rc39VisionHDBatch(e.rc39VisionBatchID)
}

func (e ZTAPIWorkbenchExecution) MatchesRC39VisionMetering(p ZTAPIWorkbenchPilotPolicy) bool {
	return e.IsRC39VisionMetering() && p.RC39VisionMetering && e.rc39VisionBatchID == p.BatchID
}

// RC39VisionWireLimit is zero for non-RC39 routes.
func (e ZTAPIWorkbenchExecution) RC39VisionWireLimit() int {
	if e.IsRC39VisionHD() {
		return ZTAPIWorkbenchRC39VisionHDMaxWire
	}
	if e.IsRC39VisionMetering() {
		return ZTAPIWorkbenchRC39VisionMaxWire
	}
	return 0
}
