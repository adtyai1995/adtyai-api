package middleware

import (
	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
)

// I18n middleware detects and sets the language preference for the request
func I18n() gin.HandlerFunc {
	return func(c *gin.Context) {
		refreshRequestLanguage(c)
		c.Next()
	}
}

// refreshRequestLanguage recomputes and stores ContextKeyLanguage so that
// authentication middlewares injecting ContextKeyUserSetting activate the user's
// saved language preference for downstream handlers and error messages.
func refreshRequestLanguage(c *gin.Context) {
	if c == nil {
		return
	}
	c.Set(string(constant.ContextKeyLanguage), detectLanguage(c))
}

// detectLanguage returns the language the request states, or "" when it states
// none. Priority: 1. User setting (if logged in) -> 2. Accept-Language header
func detectLanguage(c *gin.Context) string {
	// 1. Try to get language from user setting (set by auth middleware)
	if userSetting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting); ok {
		if userSetting.Language != "" && i18n.IsSupported(userSetting.Language) {
			return i18n.OfficialLanguage(userSetting.Language)
		}
	}

	// 2. Parse Accept-Language header
	return i18n.ParseAcceptLanguage(c.GetHeader("Accept-Language"))
}
