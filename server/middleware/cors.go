package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const defaultCORSAllowHeaders = "Authorization, Content-Type, Accept, X-Api-Key, Anthropic-Version, Anthropic-Beta, Anthropic-Dangerous-Direct-Browser-Access, X-Goog-Api-Key, X-Goog-Api-Client, OpenAI-Beta, OpenAI-Organization, OpenAI-Project, X-Requested-With, Cache-Control"

func isSafeCORSHeaderList(raw string) bool {
	if len(raw) == 0 || len(raw) > 2048 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') ||
			ch == '-' || ch == '_' || ch == ',' || ch == ' ' {
			continue
		}
		return false
	}
	return true
}

// CORS provides W3C Fetch-compliant cross-origin headers for token-authenticated
// API/relay routes. It explicitly avoids emitting Access-Control-Allow-Credentials: true
// alongside Access-Control-Allow-Origin: *, and explicitly lists/echoes Authorization
// and SDK headers so pure browser clients (NextChat, LobeChat, OpenWebUI, JS SDKs) succeed.
func CORS() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, PATCH, OPTIONS")
		c.Header("Access-Control-Expose-Headers", "X-Request-ID, X-Oneapi-Request-Id, Content-Type, Retry-After")
		c.Header("Access-Control-Max-Age", "43200")

		reqHeaders := strings.TrimSpace(c.GetHeader("Access-Control-Request-Headers"))
		if isSafeCORSHeaderList(reqHeaders) {
			c.Header("Access-Control-Allow-Headers", defaultCORSAllowHeaders+", "+reqHeaders)
		} else {
			c.Header("Access-Control-Allow-Headers", defaultCORSAllowHeaders)
		}

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func PoweredBy() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-New-Api-Version", common.Version)
		c.Next()
	}
}
