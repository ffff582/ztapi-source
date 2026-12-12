package helper

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelMappedHelperYunxinBTierRoutesIncludingGLM53Flash20261210(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name         string
		sourceModel  string
		publicName   string
		modelMapping string
		channelID    int
		baseURL      string
		allowed      []int
		wantUpstream string
		wantErr      bool
	}{
		{
			name:         "glm53_flash_permitted_on_yunxin_channel_2",
			sourceModel:  "glm-5.3-flash",
			publicName:   "zt-glm-5.3-flash",
			modelMapping: `{}`,
			channelID:    2,
			baseURL:      "https://ai.yunxinapi.com/hub",
			allowed:      []int{2},
			wantUpstream: "glm-5.3-flash",
			wantErr:      false,
		},
		{
			name:         "glm53_flash_rejected_on_wrong_channel",
			sourceModel:  "glm-5.3-flash",
			publicName:   "zt-glm-5.3-flash",
			modelMapping: `{}`,
			channelID:    1,
			baseURL:      "https://ark.cn-beijing.volces.com/api/v3",
			allowed:      []int{1},
			wantUpstream: "glm-5.3-flash",
			wantErr:      true,
		},
		{
			name:         "deepseek_v4_pro_mapped_to_prime",
			sourceModel:  "deepseek-v4-pro",
			publicName:   "zt-deepseek-v4-pro",
			modelMapping: `{"deepseek-v4-pro":"deepseek-v4-pro-prime"}`,
			channelID:    2,
			baseURL:      "https://ai.yunxinapi.com/hub",
			allowed:      []int{2},
			wantUpstream: "deepseek-v4-pro-prime",
			wantErr:      false,
		},
		{
			name:         "deepseek_v4_pro_unmapped_plain_rejected",
			sourceModel:  "deepseek-v4-pro",
			publicName:   "zt-deepseek-v4-pro",
			modelMapping: `{}`,
			channelID:    2,
			baseURL:      "https://ai.yunxinapi.com/hub",
			allowed:      []int{2},
			wantUpstream: "deepseek-v4-pro",
			wantErr:      true,
		},
		{
			name:         "kimi_k31_pro_mapped_to_prime",
			sourceModel:  "kimi-k3.1-pro",
			publicName:   "zt-kimi-k3.1-pro",
			modelMapping: `{"kimi-k3.1-pro":"kimi-k3.1-pro-prime"}`,
			channelID:    2,
			baseURL:      "https://ai.yunxinapi.com/hub",
			allowed:      []int{2},
			wantUpstream: "kimi-k3.1-pro-prime",
			wantErr:      false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("model_mapping", tc.modelMapping)
			info := &common.RelayInfo{
				OriginModelName: tc.sourceModel,
				ChannelMeta: &common.ChannelMeta{
					ChannelId:         tc.channelID,
					ChannelBaseUrl:    tc.baseURL,
					UpstreamModelName: tc.sourceModel,
				},
				ZTAPIPublicationSnapshot: &common.ZTAPIPublicationSnapshot{
					SourceModel:       tc.sourceModel,
					PublicName:        tc.publicName,
					PricePolicy:       types.ZTAPIYunxinBTierPolicy20261210,
					AllowedChannelIDs: tc.allowed,
				},
			}
			err := ModelMappedHelper(c, info, nil)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantUpstream, info.UpstreamModelName)
		})
	}
}
