package service

import (
	"fmt"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const (
	ZTAPIWorkbenchParentBudgetCapability    = "wire-bound-v1"
	ZTAPIWorkbenchChannelAffinityCapability = "within-pin-v1"
	workbenchSessionAffinityKey             = "ztapi_workbench_session_affinity"
)

type workbenchSessionAffinity struct {
	sessionID string
	protocol  string
}

func BindZTAPIWorkbenchSessionAffinity(c *gin.Context, sessionID, protocol string) bool {
	if c == nil || !workbenchRelayUUID.MatchString(sessionID) || (protocol != "responses" && protocol != "messages") {
		return false
	}
	c.Set(workbenchSessionAffinityKey, workbenchSessionAffinity{
		sessionID: sessionID,
		protocol:  protocol,
	})
	return true
}

func ZTAPIWorkbenchSessionAffinityKey(c *gin.Context) string {
	if c == nil {
		return ""
	}
	raw, exists := c.Get(workbenchSessionAffinityKey)
	if !exists {
		return ""
	}
	aff, ok := raw.(workbenchSessionAffinity)
	if !ok || aff.sessionID == "" {
		return ""
	}
	userID := c.GetInt("id")
	pub := relaycommon.GetZTAPIPublicationSnapshot(c)
	if userID < 1 || pub == nil || pub.PublicName == "" || pub.PublicationID <= 0 || pub.Version == 0 {
		return ""
	}
	return fmt.Sprintf("ztapi-wb-affinity-v1/%d/%s/%s/%s/%d/%d",
		userID, aff.sessionID, pub.PublicName, aff.protocol, pub.PublicationID, pub.Version)
}
