package router

import (
	"errors"
	"net/url"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type workbenchRC39VisionMetering struct {
	Version     int    `json:"version"`
	QAGroup     string `json:"qa_group"`
	ExpiresAt   int64  `json:"expires_at"`
	BudgetNanoU int64  `json:"budget_nano_u"`
	MaxRequests int    `json:"max_requests"`
}

func (config workbenchPilotConfig) rc39VisionPolicies(now time.Time) (map[string]model.ZTAPIWorkbenchPilotPolicy, error) {
	invalid := errors.New("invalid RC39 vision metering scope")
	cap := config.RC39VisionMetering
	if cap == nil || !config.validMode() || !config.DispatchEnabled || config.ReadOnly || config.DrainOnly ||
		!config.OpusBeta || !config.JointExecution || config.AllActiveUsers || config.WalletCap != nil || config.FableCap != nil ||
		len(config.UserIDs) != 1 || len(config.Models) == 0 || cap.MaxRequests != len(config.Models) {
		return nil, invalid
	}
	var quota int64
	var ok bool
	var batchID, domain string
	switch cap.Version {
	case 1:
		if cap.BudgetNanoU > model.ZTAPIWorkbenchRC39VisionMaxNanoU {
			return nil, invalid
		}
		quota, ok = model.ZTAPIWorkbenchPilotWalletQuota(cap.BudgetNanoU)
		batchID, domain = model.ZTAPIWorkbenchRC39VisionBatchID, "rc39-vision-metering-v1/"
	case 2:
		quota, ok = model.ZTAPIWorkbenchRC39VisionHDWalletQuota(cap.BudgetNanoU)
		batchID, domain = model.ZTAPIWorkbenchRC39VisionHDBatchID, "rc39-vision-metering-v2/"
	case 3:
		if cap.MaxRequests != model.ZTAPIWorkbenchRC39VisionMaxWires || cap.QAGroup != "default" {
			return nil, invalid
		}
		quota, ok = model.ZTAPIWorkbenchRC39VisionHDWalletQuota(cap.BudgetNanoU)
		batchID, domain = model.ZTAPIWorkbenchRC40VisionBatchID, "rc40-vision-metering-v3/"
	case 4:
		if cap.MaxRequests != model.ZTAPIWorkbenchRC40VisionSupplementMaxRequests || cap.QAGroup != "default" {
			return nil, invalid
		}
		quota, ok = model.ZTAPIWorkbenchRC40VisionSupplementWalletQuota(cap.BudgetNanoU)
		batchID, domain = model.ZTAPIWorkbenchRC40VisionSupplementBatchID, "rc40-vision-metering-v4/"
	default:
		return nil, invalid
	}
	if !ok || config.TaskLimitQuota < 1 || config.TaskLimitQuota > quota {
		return nil, invalid
	}
	raw, err := common.Marshal(struct {
		Config workbenchPilotConfig
		Quota  int64
	}{config, quota})
	if err != nil {
		return nil, err
	}
	digest := common.HashZTAPIKey(domain + string(raw))
	result := make(map[string]model.ZTAPIWorkbenchPilotPolicy, len(config.Models))
	bodies := make(map[string]bool, len(config.Models))
	for _, pin := range config.Models {
		e := pin.Execution
		if !validWorkbenchExecutionBase(pin) || result[pin.Model].BatchID != "" || bodies[e.ImageProbeBodySHA256] {
			return nil, invalid
		}
		origin, err := url.Parse(pin.UpstreamOrigin)
		if err != nil {
			return nil, invalid
		}
		wire := ""
		switch e.UpstreamProtocol {
		case "messages":
			wire = model.ZTAPIWorkbenchMessagesPath
		case "chat-completions":
			wire = model.ZTAPIWorkbenchChatPath
		case "responses":
			wire = "/v1/responses"
		}
		p := model.ZTAPIWorkbenchPilotPolicy{BatchID: batchID, PolicySHA256: digest,
			ExpiresAt: cap.ExpiresAt, MaxRequests: cap.MaxRequests, BudgetQuota: quota, UserID: config.UserIDs[0],
			ChannelID: pin.ChannelID, PublicModel: pin.Model, Native: true, WirePath: origin.Path + wire,
			SourceModel: e.SourceModel, UpstreamModel: e.UpstreamModel, UpstreamOrigin: pin.UpstreamOrigin,
			CredentialSHA256: pin.CredentialSHA256, ProbeBodySHA256: e.ImageProbeBodySHA256, RC39VisionMetering: true, QAGroup: cap.QAGroup}
		execution := *e
		execution.PinnedChannelID = pin.ChannelID
		if _, _, ok := p.BindRC39VisionExecution(execution, now); !ok {
			return nil, invalid
		}
		result[pin.Model], bodies[p.ProbeBodySHA256] = p, true
	}
	return result, nil
}

// MountZTAPIWorkbenchRC39VisionMetering is only called by the isolated listener.
func MountZTAPIWorkbenchRC39VisionMetering(r gin.IRouter, path string, expectedUserID int) error {
	if expectedUserID <= 0 || !filepath.IsAbs(path) {
		return errors.New("explicit RC39 vision test account and config required")
	}
	config, err := readWorkbenchPilotFile(path)
	if err != nil {
		return err
	}
	if len(config.UserIDs) != 1 || config.UserIDs[0] != expectedUserID || model.DB == nil {
		return errors.New("unapproved RC39 vision account")
	}
	caps, err := config.rc39VisionPolicies(time.Now())
	if err != nil {
		return err
	}
	p, err := newWorkbenchPolicyWithCaps(config.WorkbenchAcceptanceConfig, false, true, caps)
	if err != nil {
		return err
	}
	if _, ok := p.allowedAccount(expectedUserID); !ok {
		return errors.New("RC39 vision requires an enabled ordinary test account")
	}
	if !workbenchPilotSchemaReady(model.DB) || !workbenchPilotWalletSchemaReady(model.DB) {
		return errors.New("RC39 vision workbench schema unavailable")
	}
	var batch model.ZTAPIWorkbenchPilotSpend
	cap := caps[config.Models[0].Model]
	if cap.RC40VisionQAUsername() != "" {
		if err := cap.CheckRC40VisionIndependentAccount(model.DB); err != nil {
			return errors.New("RC40 vision requires an independent QA account")
		}
	}
	registry := model.DB.Where("id = ?", cap.BatchID).Limit(1).Find(&batch)
	if registry.Error != nil || registry.RowsAffected != 0 && batch.PolicySHA256 != cap.PolicySHA256 {
		return errors.New("RC39 vision batch policy differs from the wallet registry")
	}
	mountWorkbenchFirstPartyPilot(r, config, p, model.ZTAPIWorkbenchPilotPolicy{})
	return nil
}
