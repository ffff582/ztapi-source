package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
)

const workbenchSignalFreshness = 15 * time.Minute

type ZTAPIWorkbenchMarketItem struct {
	ModelName string `json:"model_name"`
	Modality  string `json:"modality"`
	Signal    string `json:"signal"`
}

// ZTAPIWorkbenchMarket projects existing health evidence, without running a
// probe or enabling health admission on the workbench process.
func ZTAPIWorkbenchMarket(ctx context.Context, listing []ZTAPIPublicCatalogItem) ([]ZTAPIWorkbenchMarketItem, error) {
	if DB == nil {
		return nil, errors.New("workbench market database unavailable")
	}
	pubs, err := ListZTAPIActiveRuntimePublications()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	signals, err := workbenchModelSignals(ctx, DB, pubs, time.Now())
	if err != nil {
		return nil, err
	}
	rows := make([]ZTAPIWorkbenchMarketItem, 0, len(listing))
	for _, item := range listing {
		signal := signals[item.ModelName]
		if signal == "" {
			signal = "unknown"
		}
		rows = append(rows, ZTAPIWorkbenchMarketItem{ModelName: item.ModelName, Modality: item.Modality, Signal: signal})
	}
	return rows, nil
}

func workbenchModelSignals(ctx context.Context, db *gorm.DB, pubs []ZTAPIRuntimePublication, now time.Time) (map[string]string, error) {
	ids := make([]int, 0, len(pubs))
	byID := make(map[int]ZTAPIRuntimePublication, len(pubs))
	for _, pub := range pubs {
		ids = append(ids, pub.ModelConfigID)
		byID[pub.ModelConfigID] = pub
	}
	signals := make(map[string]string)
	if len(ids) == 0 {
		return signals, nil
	}
	var routes []struct {
		ModelID       int
		CircuitOpen   bool
		ConfigVersion uint64
		ChannelID     int
		PublicModel   string
		Modality      string
		LastSuccess   uint64
		LastProblem   uint64
	}
	// One read keeps circuit state and its generation consistent with the events.
	err := db.WithContext(ctx).Table("ztapi_health_states AS s").
		Select(`s.model_id, s.open AS circuit_open, COALESCE(e.config_version, 0) AS config_version,
			COALESCE(e.channel_id, 0) AS channel_id, COALESCE(e.public_model, '') AS public_model, COALESCE(e.modality, '') AS modality,
			MAX(CASE WHEN e.result = 'success' AND (e.modality = 'text' OR e.result_valid = ?) THEN e.completion_sequence ELSE 0 END) AS last_success,
			MAX(CASE WHEN e.result IN ('failure', 'suspected') THEN e.completion_sequence ELSE 0 END) AS last_problem`, true).
		Joins(`LEFT JOIN ztapi_health_events AS e ON e.model_id = s.model_id AND e.generation = s.generation
			AND e.completed_at BETWEEN ? AND ? AND e.stale_generation = ? AND e.source IN ?
			AND e.result IN ?`, now.Add(-workbenchSignalFreshness).Unix(), now.Unix(), false,
			[]string{"real", "probe"}, []string{"success", "failure", "suspected"}).
		Where("s.model_id IN ?", ids).
		Group("s.model_id, s.open, e.config_version, e.channel_id, e.public_model, e.modality").Scan(&routes).Error
	if err != nil {
		return nil, err
	}
	for _, route := range routes {
		pub := byID[route.ModelID]
		if route.CircuitOpen {
			signals[pub.PublicName] = "unavailable"
		} else if route.ConfigVersion == pub.Version && route.PublicModel == pub.PublicName && route.Modality == pub.Modality &&
			route.LastSuccess > route.LastProblem && slices.Contains(pub.AllowedChannelIDs, route.ChannelID) {
			signals[pub.PublicName] = "available"
		}
	}
	return signals, nil
}
