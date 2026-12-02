package router

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"math/rand"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func checkWorkbenchJointImageReserve(t *testing.T, db *gorm.DB, imagePolicy workbenchAcceptancePolicy, textPin WorkbenchAcceptanceModel, userID int) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchTask{}, &model.ZTAPIRequestSettlement{}, &model.BalanceLedger{}))
	plaintext, hash, prefix, err := common.GenerateZTAPIWorkbenchKey()
	require.NoError(t, err)
	const initialQuota = 5000
	key := model.Token{UserId: userID, KeyHash: hash, KeyPrefix: prefix,
		WorkbenchOnly: true, Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(10 * time.Minute).Unix(),
		ModelLimitsEnabled: true, ModelLimits: textPin.Model, RemainQuota: initialQuota}
	require.NoError(t, db.Create(&key).Error)

	mount := func(p workbenchAcceptancePolicy) *gin.Engine {
		r := gin.New()
		mountWorkbenchBudgetRoutesWithSelection(r, initialQuota, []gin.HandlerFunc{p.dispatchGate}, p.selectedChannelGate)
		return r
	}
	textPolicy := imagePolicy
	textPolicy.models = map[string]WorkbenchAcceptanceModel{textPin.Model: textPin}
	textOnly, images := mount(textPolicy), mount(imagePolicy)

	wire := func(imageURL string) string {
		return fmt.Sprintf(`{"model":%q,"max_output_tokens":64,"stream":true,"store":false,"input":[{"role":"user","content":[{"type":"input_image","image_url":%q,"detail":"auto"}]}]}`, textPin.Model, imageURL)
	}
	body := func(w string) string {
		return fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, uuid.NewString(), uuid.NewString(), textPin.Model, w)
	}
	reserve := func(r *gin.Engine, payload string, status int) []byte {
		t.Helper()
		rec := performZTAPIRouterRequest(r, http.MethodPost, "/__workbench_budget/reserve", payload, "Bearer "+plaintext, "127.0.0.1:1100")
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec.Body.Bytes()
	}
	pngURL := func(raster *image.Gray) string {
		t.Helper()
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, raster))
		return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	}

	raster := image.NewGray(image.Rect(0, 0, 1024, 1024))
	// Reproducible incompressible pixels cross the legacy outer reserve limit.
	_, err = rand.New(rand.NewSource(35)).Read(raster.Pix)
	require.NoError(t, err)
	largeWire := wire(pngURL(raster))
	largeBody := body(largeWire)
	require.Greater(t, len(largeWire), service.ZTAPIWorkbenchMaxWire)
	require.Greater(t, len(largeBody), 6*service.ZTAPIWorkbenchMaxWire+8192)

	reserve(images, body(wire("data:image/png;base64,AA==")), http.StatusBadRequest)
	reserve(images, body(wire("https://fixture.invalid/image.png")), http.StatusBadRequest)
	reserve(textOnly, body(wire(pngURL(image.NewGray(image.Rect(0, 0, 1, 1))))), http.StatusBadRequest)
	reserve(textOnly, largeBody, http.StatusRequestEntityTooLarge)
	for _, table := range []any{&model.ZTAPIRequestSettlement{}, &model.ZTAPIWorkbenchTask{}, &model.BalanceLedger{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}
	checkBalance := func(expected int) {
		t.Helper()
		var owner model.User
		require.NoError(t, db.First(&owner, userID).Error)
		require.Equal(t, expected, owner.Quota)
		var token model.Token
		require.NoError(t, db.First(&token, key.Id).Error)
		require.Equal(t, expected, token.RemainQuota)
	}
	checkBalance(initialQuota)

	var reply struct {
		Holds []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"holds"`
	}
	require.NoError(t, common.Unmarshal(reserve(images, largeBody, http.StatusOK), &reply))
	require.Len(t, reply.Holds, 1)
	require.Equal(t, "main", reply.Holds[0].Stage)
	var row model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("operation_id = ?", reply.Holds[0].ID).Take(&row).Error)
	require.Equal(t, model.ZTAPISettlementReserved, row.Status)
	require.False(t, row.Dispatched)
	require.Equal(t, common.HashZTAPIKey(largeWire), row.WorkbenchBodySHA256)
	require.Equal(t, len(largeWire), row.WorkbenchOutboundMax)
	require.Equal(t, 64, row.WorkbenchOutputMax)
	require.Positive(t, row.ReservedQuota)
	var debit model.BalanceLedger
	require.NoError(t, db.Where("request_id = ? AND user_id = ?", row.RequestID, userID).Take(&debit).Error)
	require.Equal(t, -row.ReservedQuota, debit.Delta)
	checkBalance(initialQuota - int(row.ReservedQuota))
}
