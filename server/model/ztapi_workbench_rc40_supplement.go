package model

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	ZTAPIWorkbenchRC40VisionSupplementBatchID     = "df4facd8-1c6c-4da1-91b5-5b368a2a7b5d"
	ZTAPIWorkbenchRC40VisionSupplementQAUsername  = "rc40vdf4facd81c"
	ZTAPIWorkbenchRC40VisionSupplementNanoU       = 250_000_000
	ZTAPIWorkbenchRC40VisionSupplementQuota       = 125_000
	ZTAPIWorkbenchRC40VisionSupplementMaxRequests = 2
	ztapiWorkbenchRC40PriorQAUserID               = 264
)

func ZTAPIWorkbenchRC40VisionSupplementWalletQuota(nanoU int64) (int64, bool) {
	if nanoU != ZTAPIWorkbenchRC40VisionSupplementNanoU || common.QuotaPerUnit != 500_000 {
		return 0, false
	}
	return ZTAPIWorkbenchRC40VisionSupplementQuota, true
}

func (p ZTAPIWorkbenchPilotPolicy) IsRC40VisionSupplement() bool {
	return p.RC39VisionMetering && p.BatchID == ZTAPIWorkbenchRC40VisionSupplementBatchID
}

func rc40VisionSupplementModel(public string) bool {
	return public == ZTAPIWorkbenchNativeSonnetModel || public == "zt-kimi-k2.5"
}

// V4 records the actual hold at admission. It is never removed or discounted,
// including when the request never reaches the HTTP client or is refunded.
type rc40VisionSupplementReservation struct {
	SettlementID   uint   `json:"settlement_id"`
	ReserveQuota   int64  `json:"reserve_quota"`
	PublicModel    string `json:"public_model"`
	AttemptClaimed bool   `json:"attempt_claimed"`
}

func loadRC40VisionSupplementReservations(batch *ZTAPIWorkbenchPilotSpend, p ZTAPIWorkbenchPilotPolicy) ([]rc40VisionSupplementReservation, int64, error) {
	var rows []rc40VisionSupplementReservation
	if common.Unmarshal([]byte(batch.ClaimsJSON), &rows) != nil || rows == nil || len(rows) > p.MaxRequests {
		return nil, 0, ErrZTAPISettlementConflict
	}
	remaining := p.BudgetQuota
	for i, row := range rows {
		if !rc40VisionSupplementModel(row.PublicModel) || row.SettlementID == 0 || row.ReserveQuota <= 0 || row.ReserveQuota > remaining {
			return nil, 0, ErrZTAPISettlementConflict
		}
		for _, earlier := range rows[:i] {
			if earlier.PublicModel == row.PublicModel || earlier.SettlementID == row.SettlementID {
				return nil, 0, ErrZTAPISettlementConflict
			}
		}
		remaining -= row.ReserveQuota
	}
	return rows, remaining, nil
}

func rc40VisionSupplementReserveRoom(batch *ZTAPIWorkbenchPilotSpend, p ZTAPIWorkbenchPilotPolicy, next int64) ([]rc40VisionSupplementReservation, error) {
	rows, remaining, err := loadRC40VisionSupplementReservations(batch, p)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.PublicModel == p.PublicModel {
			return nil, ErrZTAPIWorkbenchPilotLimit
		}
	}
	if len(rows) >= p.MaxRequests || p.ExpiresAt <= time.Now().Unix() {
		return nil, ErrZTAPIWorkbenchPilotLimit
	}
	if next <= 0 || next > remaining {
		return nil, ErrZTAPIWorkbenchBudget
	}
	return rows, nil
}

func rc40VisionSupplementPendingReservation(batch *ZTAPIWorkbenchPilotSpend, p ZTAPIWorkbenchPilotPolicy, row *ZTAPIRequestSettlement) ([]rc40VisionSupplementReservation, int, error) {
	if row.Status != ZTAPISettlementReserved || row.Dispatched || p.ExpiresAt <= time.Now().Unix() {
		return nil, 0, ErrZTAPIWorkbenchPilotLimit
	}
	rows, _, err := loadRC40VisionSupplementReservations(batch, p)
	if err != nil {
		return nil, 0, err
	}
	for i, saved := range rows {
		if saved.SettlementID != row.ID {
			continue
		}
		if saved.AttemptClaimed || saved.PublicModel != p.PublicModel || saved.PublicModel != row.PublicModel ||
			saved.ReserveQuota != row.InitialReservedQuota || saved.ReserveQuota != row.ReservedQuota {
			return nil, 0, ErrZTAPISettlementConflict
		}
		return rows, i, nil
	}
	return nil, 0, ErrZTAPISettlementConflict
}

func storeRC40VisionSupplementReservations(tx *gorm.DB, batch *ZTAPIWorkbenchPilotSpend, rows []rc40VisionSupplementReservation) error {
	updated, err := common.Marshal(rows)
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

func claimRC40VisionSupplementReservation(tx *gorm.DB, batch *ZTAPIWorkbenchPilotSpend, p ZTAPIWorkbenchPilotPolicy, row *ZTAPIRequestSettlement) error {
	if row.WorkbenchBodySHA256 != p.ProbeBodySHA256 || row.WorkbenchStage != "main" || !p.permitsProbeOutput(row.WorkbenchOutputMax) ||
		row.WorkbenchOutboundMax < 1 || row.WorkbenchOutboundMax > ZTAPIWorkbenchRC39VisionHDMaxWire {
		return ErrZTAPIWorkbenchPilotLimit
	}
	rows, i, err := rc40VisionSupplementPendingReservation(batch, p, row)
	if err != nil {
		return err
	}
	rows[i].AttemptClaimed = true
	return storeRC40VisionSupplementReservations(tx, batch, rows)
}
