package middleware

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const RouteTagKey = "route_tag"

var accessLogCRLFReplacer = strings.NewReplacer("\r", "", "\n", "")

func sanitizeAccessLogQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return relaycommon.SanitizeURLForLog("?" + rawQuery)
	}
	for key := range values {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "access", "turnstile", "sign", "code":
			values.Set(key, "***masked***")
		}
	}
	return relaycommon.SanitizeURLForLog("?" + values.Encode())
}

func RouteTag(tag string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(RouteTagKey, tag)
		c.Next()
	}
}

func SetUpLogger(server *gin.Engine) {
	server.Use(redactTaskArtifactAccessQuery())
	server.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		Output: common.LogWriter,
		Formatter: func(param gin.LogFormatterParams) string {
			var requestID string
			if param.Keys != nil {
				requestID, _ = param.Keys[common.RequestIdKey].(string)
			}
			tag, _ := param.Keys[RouteTagKey].(string)
			if tag == "" {
				tag = "web"
			}
			var escapedPath string
			var rawQuery string
			if param.Request != nil && param.Request.URL != nil {
				escapedPath = param.Request.URL.EscapedPath()
				rawQuery = param.Request.URL.RawQuery
			} else {
				escapedPath, rawQuery, _ = strings.Cut(param.Path, "?")
			}
			path := escapedPath
			// Redact Telegram webhook path secret before writing access logs (R10-038).
			const tgWebhookPrefix = "/api/adty/telegram/webhook/"
			const payResultPrefix = "/pay/result/"
			const teamRegisterPrefix = "/team-register/"
			if strings.HasPrefix(escapedPath, tgWebhookPrefix) {
				rest := strings.TrimPrefix(escapedPath, tgWebhookPrefix)
				if purpose, _, hasSecret := strings.Cut(rest, "/"); hasSecret {
					path = tgWebhookPrefix + purpose + "/[REDACTED]"
				}
			} else if strings.HasPrefix(escapedPath, payResultPrefix) && len(escapedPath) > len(payResultPrefix) {
				path = payResultPrefix + "[REDACTED]"
			} else if strings.HasPrefix(escapedPath, teamRegisterPrefix) && len(escapedPath) > len(teamRegisterPrefix) {
				path = teamRegisterPrefix + "[REDACTED]"
			} else if strings.HasPrefix(escapedPath, "/api/oauth/") || strings.HasPrefix(escapedPath, "/oauth/") {
				// OAuth callbacks carry one-time codes and state in the query string.
				// Redact the log value only; the handler still needs the original query.
				path = escapedPath
			} else if rawQuery != "" {
				path = escapedPath + sanitizeAccessLogQuery(rawQuery)
			}
			path = accessLogCRLFReplacer.Replace(path)
			requestID = accessLogCRLFReplacer.Replace(requestID)
			tag = accessLogCRLFReplacer.Replace(tag)
			return fmt.Sprintf("[GIN] %s | %s | %s | %3d | %13v | %15s | %7s %s\n",
				param.TimeStamp.In(common.BusinessLocation).Format("2006/01/02 - 15:04:05"),
				tag,
				requestID,
				param.StatusCode,
				param.Latency,
				param.ClientIP,
				param.Method,
				path,
			)
		},
	}))
}
