package model

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ZTAPIWorkbenchFableMaxRequests = 14
	ZTAPIWorkbenchFableMaxNanoU    = 3_000_000_000
	ZTAPIWorkbenchMeteringMaxNanoU = 300_000_000
)

var ErrZTAPIWorkbenchPilotLimit = errors.New("workbench pilot dispatch limit reached")

type ZTAPIWorkbenchPilotSpend struct {
	ID           string `gorm:"type:varchar(36);primaryKey"`
	PolicySHA256 string `gorm:"type:varchar(64);not null"`
	ClaimsJSON   string `gorm:"type:text;not null"`
}

type ZTAPIWorkbenchPilotPolicy struct {
	BatchID            string
	PolicySHA256       string
	ExpiresAt          int64
	MaxRequests        int
	BudgetQuota        int64
	UserID             int
	ChannelID          int
	PublicModel        string // Empty only for the legacy Fable Chat Completions pilot.
	UpstreamPath       string // Empty uses the default for the selected pilot protocol.
	WirePath           string // Optional physical path of a pinned Chat Completions endpoint.
	UpstreamModel      string // Required when a non-default wire path has a pinned mapping.
	Native             bool   // Joint mode preserves native protocol and remains wallet capped.
	ProbeBodySHA256    string // If present, exactly one hash-bound request per model may dispatch.
	MeteringSample     bool   // Isolated text or image sample sharing a 0.30 U wallet ceiling.
	MeteringImage      bool   // A metering sample must match this image requirement.
	RC39VisionMetering bool   // Dedicated, image-only batch; never a generic sample.
	SourceModel        string
	UpstreamOrigin     string
	CredentialSHA256   string
	QAGroup            string
}

const (
	ZTAPIWorkbenchMessagesPath = "/v1/messages"
	ZTAPIWorkbenchChatPath     = "/v1/chat/completions"
	ZTAPIWorkbenchHubChatPath  = "/hub/v1/chat/completions"
)

var workbenchMappedClaudePattern = regexp.MustCompile(`^claude-[a-z0-9][a-z0-9.-]{0,63}$`)

func (p ZTAPIWorkbenchPilotPolicy) ExpectedUpstreamPath() string {
	if p.Native && p.PublicModel == "zt-gpt-6.1-sol" {
		return "/v1/responses"
	}
	if p.PublicModel == "" || p.UpstreamPath == ZTAPIWorkbenchChatPath {
		return ZTAPIWorkbenchChatPath
	}
	return ZTAPIWorkbenchMessagesPath
}

func (p ZTAPIWorkbenchPilotPolicy) permitsProbeOutput(output int) bool {
	if p.RC39VisionMetering {
		return output >= 1 && output <= ZTAPIWorkbenchRC39VisionMaxOutput
	}
	if p.PublicModel == "zt-gpt-6.1-sol" {
		return output == ZTAPIReasoningOutputFloor
	}
	if p.MeteringSample {
		return output >= 1 && output <= 1024
	}
	return output >= 1 && output <= 64
}

func (p ZTAPIWorkbenchPilotPolicy) ExpectedWirePath() string {
	if p.WirePath != "" {
		return p.WirePath
	}
	return p.ExpectedUpstreamPath()
}

func (p ZTAPIWorkbenchPilotPolicy) validWireBinding() bool {
	if p.WirePath == "" {
		return p.UpstreamModel == ""
	}
	return p.PublicModel != "" && p.UpstreamPath == ZTAPIWorkbenchChatPath &&
		p.WirePath == ZTAPIWorkbenchHubChatPath && workbenchMappedClaudePattern.MatchString(p.UpstreamModel)
}

func (p ZTAPIWorkbenchPilotPolicy) allowsModel(publicModel string) bool {
	if p.PublicModel == "" {
		return publicModel == "zt-claude-fable-5"
	}
	return publicModel == p.PublicModel
}

type workbenchPilotClaim struct {
	SettlementID uint   `json:"settlement_id"`
	ReserveQuota int64  `json:"reserve_quota"`
	PublicModel  string `json:"public_model,omitempty"`
}

func ZTAPIWorkbenchPilotWalletQuota(nanoU int64) (int64, bool) {
	unit := common.QuotaPerUnit
	if nanoU < 1 || nanoU > ZTAPIWorkbenchFableMaxNanoU || unit <= 0 || math.IsNaN(unit) || math.IsInf(unit, 0) {
		return 0, false
	}
	// Floor the maximum authorized debit; never round the cap up.
	q := decimal.NewFromInt(nanoU).Mul(decimal.NewFromFloat(unit)).Shift(-9).Floor()
	if !q.IsPositive() || q.GreaterThan(decimal.NewFromInt(maxBalanceLedgerQuota)) {
		return 0, false
	}
	return q.IntPart(), true
}

func (p ZTAPIWorkbenchPilotPolicy) ValidAt(now time.Time) bool {
	maxQuota, ok := ZTAPIWorkbenchPilotWalletQuota(ZTAPIWorkbenchFableMaxNanoU)
	if p.IsRC40VisionSupplement() {
		maxQuota, ok = ZTAPIWorkbenchRC40VisionSupplementWalletQuota(ZTAPIWorkbenchRC40VisionSupplementNanoU)
	} else if p.IsRC39VisionHD() {
		maxQuota, ok = ZTAPIWorkbenchRC39VisionHDWalletQuota(ZTAPIWorkbenchRC39VisionHDMaxNanoU)
	}
	maxRequests := ZTAPIWorkbenchFableMaxRequests
	if p.RC39VisionMetering {
		maxRequests = ZTAPIWorkbenchRC39VisionMaxWires
	}
	valid := ok && workbenchTaskPattern.MatchString(p.BatchID) &&
		p.BatchID != "00000000-0000-0000-0000-000000000000" &&
		workbenchHashPattern.MatchString(p.PolicySHA256) && p.PolicySHA256 != strings.Repeat("0", 64) &&
		p.ExpiresAt > now.Unix() && p.ExpiresAt <= now.Add(30*time.Minute).Unix() &&
		p.MaxRequests > 0 && p.MaxRequests <= maxRequests &&
		p.BudgetQuota > 0 && p.BudgetQuota <= maxQuota && p.UserID > 0 && p.ChannelID > 0
	if !valid {
		return false
	}
	if p.RC39VisionMetering {
		return p.validRC39VisionPolicy()
	}
	if p.BatchID == ZTAPIWorkbenchRC39VisionBatchID || rc39VisionHDBatch(p.BatchID) {
		return false
	}
	if p.MeteringSample {
		ceiling, _ := ZTAPIWorkbenchPilotWalletQuota(ZTAPIWorkbenchMeteringMaxNanoU)
		return p.Native && p.BudgetQuota <= ceiling && p.MaxRequests <= 8 && p.UpstreamPath == "" &&
			workbenchHashPattern.MatchString(p.ProbeBodySHA256) && p.ProbeBodySHA256 != strings.Repeat("0", 64) &&
			p.validMeteringWire()
	}
	if p.MeteringImage {
		return false
	}
	if !p.Native {
		return p.ProbeBodySHA256 == "" && p.validWireBinding() &&
			(p.PublicModel == "" && p.UpstreamPath == "" || strings.HasPrefix(p.PublicModel, "zt-claude-") &&
				len(p.PublicModel) > len("zt-claude-") && (p.UpstreamPath == "" || p.UpstreamPath == ZTAPIWorkbenchChatPath))
	}
	ceiling, _ := ZTAPIWorkbenchPilotWalletQuota(500_000_000)
	if p.ProbeBodySHA256 != "" {
		ceiling, _ = ZTAPIWorkbenchPilotWalletQuota(100_000_000)
		singleGPT := p.MaxRequests == 1 && p.PublicModel == "zt-gpt-6.1-sol"
		if (!singleGPT && p.MaxRequests != 2) || !workbenchHashPattern.MatchString(p.ProbeBodySHA256) || p.ProbeBodySHA256 == strings.Repeat("0", 64) {
			return false
		}
	}
	if p.BudgetQuota > ceiling || p.UpstreamPath != "" {
		return false
	}
	switch p.PublicModel {
	case "zt-gpt-6.1-sol":
		return p.ChannelID == 2 && p.WirePath == "/hub/v1/responses" && p.UpstreamModel == "gpt-6.1-sol-hc"
	case ZTAPIWorkbenchDeepSeekModel:
		return p.ProbeBodySHA256 == "" && p.ChannelID == 2 && p.WirePath == "/hub/v1/responses" &&
			p.UpstreamModel == ZTAPIWorkbenchDeepSeekSource
	case ZTAPIWorkbenchNativeSonnetModel:
		return p.ChannelID == ZTAPIWorkbenchNativeSonnetChannel && p.WirePath == ZTAPIWorkbenchMessagesPath && p.UpstreamModel == ZTAPIWorkbenchNativeSonnetSource
	}
	return false
}

func (p ZTAPIWorkbenchPilotPolicy) validMeteringWire() bool {
	if p.UpstreamModel == "" {
		return false
	}
	responses := p.WirePath == "/v1/responses" || p.WirePath == "/hub/v1/responses"
	switch p.PublicModel {
	case ZTAPIWorkbenchNativeSonnetModel:
		return p.ChannelID == ZTAPIWorkbenchNativeSonnetChannel && p.WirePath == ZTAPIWorkbenchMessagesPath && p.UpstreamModel == ZTAPIWorkbenchNativeSonnetSource
	case "zt-gpt-6.1-sol":
		return p.ChannelID == 2 && p.WirePath == "/hub/v1/responses" && p.UpstreamModel == "gpt-6.1-sol-hc"
	case "zt-gpt-6.2-astra", "zt-gpt-6.2-sol", "zt-gemini-3.5-flash":
		return responses
	case ZTAPIWorkbenchDeepSeekModel:
		return responses && !p.MeteringImage
	case "zt-glm-5.3":
		return p.ChannelID == 8 && responses && !p.MeteringImage
	case ZTAPIWorkbenchKimiResponsesModel:
		return p.ChannelID == ZTAPIWorkbenchKimiResponsesChannel && p.UpstreamModel == ZTAPIWorkbenchKimiResponsesSource &&
			p.WirePath == ZTAPIWorkbenchHubChatPath && !p.MeteringImage
	default:
		return false
	}
}

// Take this lock before task, settlement, or owner locks in both admission paths.
func lockZTAPIWorkbenchPilot(tx *gorm.DB, p ZTAPIWorkbenchPilotPolicy) (*ZTAPIWorkbenchPilotSpend, error) {
	if !p.ValidAt(time.Now()) {
		return nil, ErrZTAPIWorkbenchPilotLimit
	}
	batch := ZTAPIWorkbenchPilotSpend{ID: p.BatchID, PolicySHA256: p.PolicySHA256, ClaimsJSON: "[]"}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&batch).Error; err != nil {
		return nil, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", p.BatchID).Take(&batch).Error; err != nil {
		return nil, err
	}
	if batch.PolicySHA256 != p.PolicySHA256 {
		return nil, ErrZTAPISettlementConflict
	}
	if p.ExpiresAt <= time.Now().Unix() {
		return nil, ErrZTAPIWorkbenchPilotLimit
	}
	return &batch, nil
}

func checkZTAPIWorkbenchPilotWallet(tx *gorm.DB, p ZTAPIWorkbenchPilotPolicy, legs []ZTAPIRequestSettlement) error {
	var spent int64
	tasks := tx.Model(&ZTAPIWorkbenchTask{}).Select("id").Where("pilot_batch_id = ?", p.BatchID)
	if err := tx.Model(&ZTAPIRequestSettlement{}).
		Select("COALESCE(SUM(CASE WHEN status = ? THEN charged_quota ELSE reserved_quota END), 0)", ZTAPISettlementSettled).
		Where("workbench_task_id IN (?) AND status <> ?", tasks, ZTAPISettlementReleased).Scan(&spent).Error; err != nil {
		return err
	}
	if spent < 0 || spent > p.BudgetQuota {
		return ErrZTAPIWorkbenchBudget
	}
	remaining := p.BudgetQuota - spent
	for _, leg := range legs {
		if leg.ReservedQuota <= 0 || leg.ReservedQuota > remaining {
			return ErrZTAPIWorkbenchBudget
		}
		remaining -= leg.ReservedQuota
	}
	return nil
}

// RC39 conservatively spends the full reservation at the moment of claim,
// even if the result is unbillable or subsequently released. That durable
// allowance never reopens when supplier costs are still unknown.
func rc39VisionClaimRoom(batch *ZTAPIWorkbenchPilotSpend, p ZTAPIWorkbenchPilotPolicy, next int64) ([]workbenchPilotClaim, error) {
	var claims []workbenchPilotClaim
	if common.Unmarshal([]byte(batch.ClaimsJSON), &claims) != nil || claims == nil {
		return nil, ErrZTAPISettlementConflict
	}
	remaining := p.BudgetQuota
	models, ids := map[string]bool{}, map[uint]bool{}
	for _, claim := range claims {
		if _, _, ok := rc39VisionRoute(claim.PublicModel); !ok || models[claim.PublicModel] || claim.SettlementID == 0 ||
			ids[claim.SettlementID] || claim.ReserveQuota <= 0 || claim.ReserveQuota > remaining {
			return nil, ErrZTAPISettlementConflict
		}
		models[claim.PublicModel], ids[claim.SettlementID] = true, true
		remaining -= claim.ReserveQuota
	}
	if models[p.PublicModel] || len(claims) >= p.MaxRequests {
		return nil, ErrZTAPIWorkbenchPilotLimit
	}
	if next <= 0 || next > remaining {
		return nil, ErrZTAPIWorkbenchBudget
	}
	return claims, nil
}

func recordZTAPIWorkbenchPilotClaim(tx *gorm.DB, batch *ZTAPIWorkbenchPilotSpend, row *ZTAPIRequestSettlement, p ZTAPIWorkbenchPilotPolicy) error {
	if row.ReservedQuota < 1 || row.ReservedQuota > p.BudgetQuota {
		return ErrZTAPIWorkbenchBudget
	}
	if p.IsRC40VisionSupplement() {
		return claimRC40VisionSupplementReservation(tx, batch, p, row)
	}
	var claims []workbenchPilotClaim
	if common.Unmarshal([]byte(batch.ClaimsJSON), &claims) != nil || claims == nil {
		return ErrZTAPISettlementConflict
	}
	seen := make(map[uint]bool, len(claims))
	for _, claim := range claims {
		if claim.SettlementID == 0 || claim.SettlementID == row.ID || seen[claim.SettlementID] ||
			claim.ReserveQuota <= 0 || claim.ReserveQuota > p.BudgetQuota {
			return ErrZTAPISettlementConflict
		}
		seen[claim.SettlementID] = true
	}
	if p.ProbeBodySHA256 != "" {
		if row.WorkbenchBodySHA256 != p.ProbeBodySHA256 || row.WorkbenchStage != "main" || !p.permitsProbeOutput(row.WorkbenchOutputMax) {
			return ErrZTAPIWorkbenchPilotLimit
		}
		if p.IsRC39VisionHD() && (row.WorkbenchOutboundMax < 1 || row.WorkbenchOutboundMax > ZTAPIWorkbenchRC39VisionHDMaxWire) {
			return ErrZTAPIWorkbenchPilotLimit
		}
		if p.RC39VisionMetering {
			var err error
			claims, err = rc39VisionClaimRoom(batch, p, row.ReservedQuota)
			if err != nil {
				return err
			}
		} else if len(claims) != 0 {
			ids := make([]uint, 0, len(claims))
			for _, claim := range claims {
				ids = append(ids, claim.SettlementID)
			}
			var count int64
			if err := tx.Model(&ZTAPIRequestSettlement{}).Where("id IN ? AND public_model = ?", ids, row.PublicModel).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrZTAPIWorkbenchPilotLimit
			}
		}
	}
	if len(claims) >= p.MaxRequests || p.ExpiresAt <= time.Now().Unix() {
		return ErrZTAPIWorkbenchPilotLimit
	}
	claim := workbenchPilotClaim{SettlementID: row.ID, ReserveQuota: row.ReservedQuota}
	if p.RC39VisionMetering {
		claim.PublicModel = row.PublicModel
	}
	updated, err := common.Marshal(append(claims, claim))
	if err != nil {
		return err
	}
	result := tx.Model(batch).Where("claims_json = ?", batch.ClaimsJSON).Update("claims_json", string(updated))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrZTAPISettlementConflict
	}
	return nil
}

func checkZTAPIWorkbenchPilotFinalDebit(tx *gorm.DB, row *ZTAPIRequestSettlement, actual int64) error {
	if row.WorkbenchTaskID == "" || actual <= row.ReservedQuota {
		return nil
	}
	var task ZTAPIWorkbenchTask
	if err := tx.Select("pilot_batch_id").Where("id = ?", row.WorkbenchTaskID).Take(&task).Error; err != nil {
		return err
	}
	if task.PilotBatchID != "" {
		return ErrZTAPIWorkbenchBudget
	}
	return nil
}
