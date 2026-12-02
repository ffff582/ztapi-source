package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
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
func ZTAPIWorkbenchMarket(ctx context.Context) ([]ZTAPIWorkbenchMarketItem, error) {
	if DB == nil {
		return nil, errors.New("workbench market database unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	return workbenchMarket(ctx, DB, time.Now())
}

func workbenchMarket(ctx context.Context, db *gorm.DB, now time.Time) ([]ZTAPIWorkbenchMarketItem, error) {
	pubs, err := workbenchMarketPublications(ctx, db)
	if err != nil {
		return nil, err
	}
	signals, err := workbenchModelSignals(ctx, db, pubs, now)
	if err != nil {
		return nil, err
	}
	rows := make([]ZTAPIWorkbenchMarketItem, 0, len(pubs))
	for _, pub := range pubs {
		rows = append(rows, ZTAPIWorkbenchMarketItem{ModelName: pub.PublicName, Modality: pub.Modality, Signal: signals[pub.PublicName]})
	}
	return rows, nil
}

func workbenchMarketPublications(ctx context.Context, db *gorm.DB) ([]ZTAPIRuntimePublication, error) {
	// A newer publisher can have policies this Workbench cannot quote. Only
	// the read-only market uses these identities; execution still validates pricing.
	var snapshots []ZTAPIModelPublicationSnapshot
	err := db.WithContext(ctx).Table("ztapi_model_publication_snapshots AS s").
		Select("s.model_config_id, s.model_version, s.public_name, s.source_model, s.allowed_channel_ids").
		Joins(`JOIN ztapi_model_configs AS c ON c.publication_snapshot_id = s.id
			AND c.id = s.model_config_id AND c.version = s.model_version
			AND c.source_model = s.source_model AND c.protocol = s.protocol AND c.provider_family = s.provider_family`).
		Where("c.published = ?", true).Order("s.public_name").Scan(&snapshots).Error
	if err != nil {
		return nil, err
	}
	pubs := make([]ZTAPIRuntimePublication, 0, len(snapshots))
	seen := make(map[string]bool, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot.PublicName == "" || seen[snapshot.PublicName] {
			return nil, errors.New("invalid workbench market publication identity")
		}
		seen[snapshot.PublicName] = true
		pubs = append(pubs, ZTAPIRuntimePublication{
			ModelConfigID: snapshot.ModelConfigID, Version: snapshot.ModelVersion,
			PublicName: snapshot.PublicName, Modality: ZTAPIModelModality(snapshot.SourceModel),
			AllowedChannelIDs: snapshot.ChannelIDs(),
		})
	}
	return pubs, nil
}

func workbenchModelSignals(ctx context.Context, db *gorm.DB, pubs []ZTAPIRuntimePublication, now time.Time) (map[string]string, error) {
	ids := make([]int, 0, len(pubs))
	byID := make(map[int]ZTAPIRuntimePublication, len(pubs))
	channelIDs := make([]int, 0)
	seen := make(map[int]bool)
	for _, pub := range pubs {
		ids = append(ids, pub.ModelConfigID)
		byID[pub.ModelConfigID] = pub
		for _, channelID := range pub.AllowedChannelIDs {
			if !seen[channelID] {
				seen[channelID] = true
				channelIDs = append(channelIDs, channelID)
			}
		}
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
	var enabledIDs []int
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Channel{}).Where("id IN ? AND status = ?", channelIDs, common.ChannelStatusEnabled).
			Pluck("id", &enabledIDs).Error; err != nil {
			return err
		}
		return tx.Table("ztapi_health_states AS s").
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
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	enabled := make(map[int]bool, len(enabledIDs))
	for _, id := range enabledIDs {
		enabled[id] = true
	}
	type evidence struct{ open, recentProblem, recovered bool }
	byModel := make(map[int]evidence, len(pubs))
	for _, route := range routes {
		pub := byID[route.ModelID]
		observed := byModel[route.ModelID]
		observed.open = observed.open || route.CircuitOpen
		if route.ConfigVersion == pub.Version && route.PublicModel == pub.PublicName && route.Modality == pub.Modality &&
			enabled[route.ChannelID] && slices.Contains(pub.AllowedChannelIDs, route.ChannelID) {
			observed.recentProblem = observed.recentProblem || route.LastProblem > 0
			observed.recovered = observed.recovered || route.LastSuccess > route.LastProblem
		}
		byModel[route.ModelID] = observed
	}
	for _, pub := range pubs {
		observed := byModel[pub.ModelConfigID]
		signals[pub.PublicName] = "unavailable"
		if !observed.open && (!observed.recentProblem || observed.recovered) &&
			slices.ContainsFunc(pub.AllowedChannelIDs, func(id int) bool { return enabled[id] }) {
			signals[pub.PublicName] = "available"
		}
	}
	return signals, nil
}
