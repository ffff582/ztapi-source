package model

import (
	"context"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIWorkbenchModelSignals(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	raw, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	now := time.Unix(1796039000, 0)
	pubs := []ZTAPIRuntimePublication{
		{ModelConfigID: 1, Version: 2, PublicName: "zt-healthy", Modality: "text", AllowedChannelIDs: []int{5, 6}},
		{ModelConfigID: 2, Version: 2, PublicName: "zt-open", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 3, Version: 2, PublicName: "zt-inconclusive", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 4, Version: 2, PublicName: "zt-stale", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 5, Version: 2, PublicName: "zt-invalid", Modality: "image", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 6, Version: 2, PublicName: "zt-disabled", Modality: "text", AllowedChannelIDs: []int{7, 99}},
		{ModelConfigID: 7, Version: 2, PublicName: "zt-quiet", Modality: "text", AllowedChannelIDs: []int{5}},
		{ModelConfigID: 8, Version: 2, PublicName: "zt-disabled-fallback", Modality: "text", AllowedChannelIDs: []int{5, 7}},
	}
	_, err = workbenchModelSignals(context.Background(), db, pubs, now)
	require.Error(t, err, "DB failures must not become a silently all-unknown market")
	require.NoError(t, db.AutoMigrate(&Channel{}, &ZTAPIHealthState{}, &ZTAPIHealthEvent{}))
	require.NoError(t, db.Create(&[]Channel{
		{Id: 5, Status: 1}, {Id: 6, Status: 1}, {Id: 7, Status: 2},
	}).Error)
	for _, pub := range pubs {
		if pub.ModelConfigID == 7 {
			continue // Never observed: enabled and eligible, not an outage.
		}
		require.NoError(t, db.Create(&ZTAPIHealthState{ModelID: pub.ModelConfigID, Generation: 3,
			Open: pub.ModelConfigID == 2}).Error)
	}
	event := func(pub ZTAPIRuntimePublication, exec string, seq uint64) ZTAPIHealthEvent {
		return ZTAPIHealthEvent{ExecutionID: exec, ModelID: pub.ModelConfigID, PublicModel: pub.PublicName,
			ConfigVersion: pub.Version, Generation: 3, ChannelID: 5, CompletedAt: now.Unix() - 150,
			CompletionSequence: seq, Source: "real", Result: "success", Modality: pub.Modality}
	}
	green := event(pubs[0], "good", 1)
	otherRouteFailure := event(pubs[0], "other-route", 2)
	otherRouteFailure.Result, otherRouteFailure.ChannelID = "failure", 6
	red := event(pubs[1], "tripped", 1)
	beforeProblem, problem := event(pubs[2], "before-problem", 1), event(pubs[2], "problem", 2)
	problem.Result = "suspected"
	problem.CompletedAt++
	old := event(pubs[3], "old", 1)
	old.Result = "failure"
	old.CompletedAt = now.Add(-time.Hour).Unix()
	wrong := event(pubs[3], "old-version", 2)
	wrong.Result = "failure"
	wrong.ConfigVersion--
	stale := event(pubs[3], "old-generation", 3)
	stale.Result = "failure"
	stale.Generation--
	other := event(pubs[3], "removed-route", 4)
	other.Result = "failure"
	other.ChannelID = 9
	invalid := event(pubs[4], "invalid", 1)
	invalid.CompletionSequence = 3
	future := event(pubs[4], "future", 2)
	future.CompletedAt = now.Add(time.Minute).Unix()
	mediaFailure := event(pubs[4], "media-failure", 1)
	mediaFailure.Result = "failure"
	disabledSuccess := event(pubs[7], "disabled-success", 2)
	disabledSuccess.ChannelID = 7
	enabledFailure := event(pubs[7], "enabled-failure", 1)
	enabledFailure.Result = "failure"
	fixture := []ZTAPIHealthEvent{green, otherRouteFailure, red, beforeProblem, problem, old, wrong, stale, other, invalid, future, mediaFailure, disabledSuccess, enabledFailure}
	require.NoError(t, db.Create(&fixture).Error)
	got, err := workbenchModelSignals(context.Background(), db, pubs, now)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"zt-healthy": "available", "zt-open": "unavailable", "zt-inconclusive": "unavailable",
		"zt-stale": "available", "zt-invalid": "unavailable", "zt-disabled": "unavailable",
		"zt-quiet": "available", "zt-disabled-fallback": "unavailable",
	}, got)
	require.NoError(t, db.Migrator().DropTable(&Channel{}))
	_, err = workbenchModelSignals(context.Background(), db, pubs, now)
	require.Error(t, err, "a channel lookup failure must propagate")
}
