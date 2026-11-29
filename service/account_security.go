package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func defaultMailLanguage() string {
	return i18n.OfficialLanguage(common.DefaultLanguage)
}

func normalizeMailLanguage(lang string) string {
	if strings.TrimSpace(lang) == "" {
		return defaultMailLanguage()
	}
	return i18n.OfficialLanguage(lang)
}

func isChineseMailLanguage(lang string) bool {
	return normalizeMailLanguage(lang) == i18n.LangZhCN
}

func lookupUserPreferredLanguage(userID int) string {
	if userID <= 0 || model.DB == nil {
		return ""
	}
	if hasUserTable, err := model.AdtyTableExists(model.DB, &model.User{}); err != nil || !hasUserTable {
		return ""
	}
	return strings.TrimSpace(model.GetUserLanguage(userID))
}

// AccountMailLanguageForContext resolves the transactional email language from
// the active request context (explicit ?lang=, user setting, request language,
// Accept-Language), falling back to common.DefaultLanguage ("en" when unset).
func AccountMailLanguageForContext(c *gin.Context) string {
	if c != nil {
		if c.Request != nil {
			if lang := strings.TrimSpace(c.Query("lang")); lang != "" && i18n.IsSupported(lang) {
				return i18n.OfficialLanguage(lang)
			}
			if lang := strings.TrimSpace(i18n.StatedLang(c)); lang != "" {
				return i18n.OfficialLanguage(lang)
			}
		} else if lang := strings.TrimSpace(c.GetString(string(constant.ContextKeyLanguage))); lang != "" {
			return i18n.OfficialLanguage(lang)
		}
	}
	return defaultMailLanguage()
}

// AccountMailLanguageForUser resolves the transactional email language for a
// loaded user, falling back to common.DefaultLanguage ("en" when unset).
func AccountMailLanguageForUser(user *model.User) string {
	if user != nil {
		if lang := strings.TrimSpace(user.GetSetting().Language); lang != "" {
			return i18n.OfficialLanguage(lang)
		}
	}
	return defaultMailLanguage()
}

// AccountMailLanguageForUserAndContext prefers the user's saved language,
// then the active HTTP request context, then common.DefaultLanguage.
func AccountMailLanguageForUserAndContext(user *model.User, c *gin.Context) string {
	if user != nil {
		if lang := strings.TrimSpace(user.GetSetting().Language); lang != "" {
			return i18n.OfficialLanguage(lang)
		}
	}
	return AccountMailLanguageForContext(c)
}

// AccountMailLanguage resolves the transactional email language from the user's
// saved language preference, then the request context, and finally
// common.DefaultLanguage ("en" when unset).
func AccountMailLanguage(c *gin.Context, userID int) string {
	if lang := lookupUserPreferredLanguage(userID); lang != "" {
		return i18n.OfficialLanguage(lang)
	}
	return AccountMailLanguageForContext(c)
}

// NotifyAccountSecurityChange never includes credentials or tokens. The caller
// records delivery failure independently from the already-committed change.
func NotifyAccountSecurityChange(lang string, email string, userID int, eventKey string, eventArgs ...map[string]any) error {
	if email == "" {
		return nil
	}
	user, err := model.GetUserById(userID, false)
	if err != nil {
		return err
	}
	site := AdtySiteById(user.SiteId)
	if user.SiteId > 0 && !AdtySiteServesCustomers(site) {
		return ErrAdtySiteNotFound
	}
	resolvedLang := strings.TrimSpace(lang)
	if resolvedLang == "" {
		resolvedLang = AccountMailLanguageForUser(user)
	} else {
		resolvedLang = i18n.OfficialLanguage(resolvedLang)
	}
	_ = i18n.Init()
	eventText := i18n.Translate(resolvedLang, eventKey, eventArgs...)
	brandName := AdtyBrandFor(site).Name
	var subject string
	var msg AdtyMailMessage
	if resolvedLang == i18n.LangZhCN {
		subject = brandName + " 账号安全通知"
		msg = AdtyMailMessage{
			Title:    "账号安全通知",
			Intro:    "您的账号安全设置已发生变更：" + eventText + "。",
			Footnote: "如果这不是您本人的操作，请立即前往账号安全设置撤销其他登录会话，并联系管理员。",
		}
	} else {
		subject = brandName + " account security notification"
		msg = AdtyMailMessage{
			Title:    "Account security notification",
			Intro:    "Your account security settings have changed: " + eventText + ".",
			Footnote: "If you did not make this change, open your account security settings, revoke other login sessions, and contact your administrator.",
		}
	}
	content := AdtyRenderMail(site, msg)
	return AdtySendSiteEmail(site, subject, email, content)
}
