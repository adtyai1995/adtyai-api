package service

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// AdtyBilingualNoticeTemplate stores fixed Chinese/English system notice templates
// maintained by Root (G.11.4 / A.18.4 / ISS-R1-0151).
type AdtyBilingualNoticeTemplate = model.AdtyBilingualNoticeTemplate

const adtyStoreNoticeTemplatesKey = model.AdtyStoreOptionPrefix + "notice_templates"

func ensureAdtyNoticeTemplateTable(db *gorm.DB) error {
	if db == nil {
		return common.NewMessage("Database is not initialized")
	}
	return nil
}

var defaultAdtyBilingualNoticeTemplates = map[string]AdtyBilingualNoticeTemplate{
	"channel_disabled": {
		Key:       "channel_disabled",
		Category:  "channel",
		TitleZh:   "通道「{{1}}」（#{{2}}）已被禁用",
		ContentZh: "通道「{{1}}」（#{{2}}）已被禁用，原因：{{3}}",
		TitleEn:   `Channel "{{1}}" (#{{2}}) has been disabled`,
		ContentEn: `Channel "{{1}}" (#{{2}}) has been disabled, reason: {{3}}`,
		Revision:  1,
	},
	"channel_enabled": {
		Key:       "channel_enabled",
		Category:  "channel",
		TitleZh:   "通道「{{1}}」（#{{2}}）已被启用",
		ContentZh: "通道「{{1}}」（#{{2}}）已被恢复启用",
		TitleEn:   `Channel "{{1}}" (#{{2}}) has been enabled`,
		ContentEn: `Channel "{{1}}" (#{{2}}) has been enabled`,
		Revision:  1,
	},
	"channel_test": {
		Key:       "channel_test",
		Category:  "channel",
		TitleZh:   "通道测试完成",
		ContentZh: "全部通道可用性测试已完成",
		TitleEn:   "Channel test completed",
		ContentEn: "All channel availability tests have completed",
		Revision:  1,
	},
	"channel_update": {
		Key:       "channel_update",
		Category:  "channel",
		TitleZh:   "上游模型变更通知",
		ContentZh: "检测到上游渠道模型列表变更：{{1}}",
		TitleEn:   "Upstream model update notice",
		ContentEn: "Detected upstream channel model changes: {{1}}",
		Revision:  1,
	},
	"quota_exceed": {
		Key:       "quota_exceed",
		Category:  "wallet",
		TitleZh:   "{{SystemName}} 余额不足提醒",
		ContentZh: "您的账户当前余额为 {{1}}，已低于预警阈值 {{2}}，请及时充值。",
		TitleEn:   "{{SystemName}} Low balance reminder",
		ContentEn: "Your account balance is {{1}}, which is below the threshold {{2}}. Please top up soon.",
		Revision:  1,
	},
	"telegram_bind_confirm": {
		Key:       "telegram_bind_confirm",
		Category:  "telegram",
		TitleZh:   "Telegram 通知绑定成功",
		ContentZh: "您的账号已成功绑定 Telegram 通知（站点：{{1}}）。",
		TitleEn:   "Telegram notification bound",
		ContentEn: "Your account is now bound to Telegram notifications (site: {{1}}).",
		Revision:  1,
	},
	"telegram_unbind_confirm": {
		Key:       "telegram_unbind_confirm",
		Category:  "telegram",
		TitleZh:   "Telegram 通知已解绑",
		ContentZh: "您的账号已解除 Telegram 通知绑定（站点：{{1}}）。",
		TitleEn:   "Telegram notification unbound",
		ContentEn: "Your account has been unbound from Telegram notifications (site: {{1}}).",
		Revision:  1,
	},
	"site_close_migration": {
		Key:       "site_close_migration",
		Category:  "site",
		TitleZh:   "分站关闭与主站承接通知",
		ContentZh: "您所在的分站 {{1}} 已关闭，账户及剩余可用余额已由主站承接。",
		TitleEn:   "Subsite closure and main-site takeover notice",
		ContentEn: "Your subsite {{1}} has closed; your account and remaining balance are now served by the main site.",
		Revision:  1,
	},
	"telegram_bot_reply": {
		Key:       "telegram_bot_reply",
		Category:  "telegram",
		TitleZh:   "此机器人仅用于通知",
		ContentZh: "此机器人仅用于通知，请前往网站操作",
		TitleEn:   "Notifications only",
		ContentEn: "This bot only sends notifications. Please use the website.",
		Revision:  1,
	},
	"telegram_bind_staged": {
		Key:       "telegram_bind_staged",
		Category:  "telegram",
		TitleZh:   "绑定请求已收到",
		ContentZh: "已收到绑定请求，请回到网站确认。",
		TitleEn:   "Binding request received",
		ContentEn: "Binding request received. Confirm it on the website.",
		Revision:  1,
	},
	"telegram_test_notice": {
		Key:       "telegram_test_notice",
		Category:  "telegram",
		TitleZh:   "测试通知",
		ContentZh: "测试通知",
		TitleEn:   "Test notice",
		ContentEn: "Test notice",
		Revision:  1,
	},
}

var adtyNoticePlaceholderPattern = regexp.MustCompile(`\{\{[A-Za-z0-9_.]+\}\}|\{[A-Za-z0-9_.]+\}`)

func extractAdtyNoticePlaceholders(texts ...string) []string {
	seen := map[string]struct{}{}
	for _, text := range texts {
		for _, match := range adtyNoticePlaceholderPattern.FindAllString(text, -1) {
			seen[match] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ValidateAdtyNoticeTemplatePlaceholders verifies that Chinese and English templates
// preserve the exact same placeholder tokens (ADTY-19-10 / G.11.4).
func ValidateAdtyNoticeTemplatePlaceholders(titleZh, contentZh, titleEn, contentEn string) error {
	zhTokens := extractAdtyNoticePlaceholders(titleZh, contentZh)
	enTokens := extractAdtyNoticePlaceholders(titleEn, contentEn)
	if len(zhTokens) != len(enTokens) {
		return common.NewMessage("Chinese and English template placeholders do not match")
	}
	for i := range zhTokens {
		if zhTokens[i] != enTokens[i] {
			return common.NewMessage("Chinese and English template placeholders do not match")
		}
	}
	if strings.Count(titleZh, "{{value}}") != strings.Count(titleEn, "{{value}}") ||
		strings.Count(contentZh, "{{value}}") != strings.Count(contentEn, "{{value}}") {
		return common.NewMessage("Chinese and English template placeholders do not match")
	}
	return nil
}

const adtyNoticeTemplateMaxContentRunes = 8000

func SaveAdtyNoticeTemplateWithAudit(actorID, actorRole int, key, titleZh, contentZh, titleEn, contentEn string, clientIP ...string) (*AdtyBilingualNoticeTemplate, string, error) {
	if actorID <= 0 || actorRole != common.RoleRootUser {
		return nil, "", common.NewMessage("No permission to perform this action")
	}
	key = strings.TrimSpace(key)
	titleZh, contentZh = strings.TrimSpace(titleZh), strings.TrimSpace(contentZh)
	titleEn, contentEn = strings.TrimSpace(titleEn), strings.TrimSpace(contentEn)
	def, ok := defaultAdtyBilingualNoticeTemplates[key]
	if !ok || key == "" || len(key) > 128 || titleZh == "" || contentZh == "" || titleEn == "" || contentEn == "" ||
		utf8.RuneCountInString(titleZh) > 255 || utf8.RuneCountInString(titleEn) > 255 ||
		utf8.RuneCountInString(contentZh) > adtyNoticeTemplateMaxContentRunes || utf8.RuneCountInString(contentEn) > adtyNoticeTemplateMaxContentRunes {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	if err := ValidateAdtyNoticeTemplatePlaceholders(titleZh, contentZh, titleEn, contentEn); err != nil {
		return nil, "", err
	}
	if adtyTextHasOutboundSecret(titleZh) || adtyTextHasOutboundSecret(contentZh) ||
		adtyTextHasOutboundSecret(titleEn) || adtyTextHasOutboundSecret(contentEn) {
		return nil, "", common.NewMessage("Notice template appears to contain sensitive credentials or secrets")
	}
	allowedTokens := map[string]bool{"{{SystemName}}": true}
	for _, tok := range extractAdtyNoticePlaceholders(def.TitleZh, def.ContentZh, def.TitleEn, def.ContentEn) {
		allowedTokens[tok] = true
	}
	for _, tok := range extractAdtyNoticePlaceholders(titleZh, contentZh, titleEn, contentEn) {
		if !allowedTokens[tok] {
			return nil, "", common.NewMessage("Invalid parameters")
		}
	}
	defTitleValueCount := max(strings.Count(def.TitleZh, "{{value}}"), strings.Count(def.TitleEn, "{{value}}"))
	defContentValueCount := max(strings.Count(def.ContentZh, "{{value}}"), strings.Count(def.ContentEn, "{{value}}"))
	if strings.Count(titleZh, "{{value}}") != defTitleValueCount ||
		strings.Count(titleEn, "{{value}}") != defTitleValueCount ||
		strings.Count(contentZh, "{{value}}") != defContentValueCount ||
		strings.Count(contentEn, "{{value}}") != defContentValueCount {
		return nil, "", common.NewMessage("Chinese and English template placeholders do not match")
	}
	if err := ensureAdtyNoticeTemplateTable(model.DB); err != nil {
		return nil, "", err
	}
	now := time.Now().Unix()
	var saved *AdtyBilingualNoticeTemplate
	var beforeSnap any
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		stored := map[string]AdtyBilingualNoticeTemplate{}
		if _, err := model.ReadOptionStoreJSONForUpdate(tx, adtyStoreNoticeTemplatesKey, &stored); err != nil {
			return err
		}
		category := "system"
		if def.Category != "" {
			category = def.Category
		}
		existing, found := stored[key]
		if !found {
			row := AdtyBilingualNoticeTemplate{
				Id:        int64(len(stored) + 1),
				Key:       key,
				Category:  category,
				TitleZh:   titleZh,
				ContentZh: contentZh,
				TitleEn:   titleEn,
				ContentEn: contentEn,
				Revision:  1,
				UpdatedBy: actorID,
				UpdatedAt: now,
			}
			stored[key] = row
			saved = &row
		} else {
			beforeSnap = existing
			existing.TitleZh = titleZh
			existing.ContentZh = contentZh
			existing.TitleEn = titleEn
			existing.ContentEn = contentEn
			existing.Revision++
			existing.UpdatedBy = actorID
			existing.UpdatedAt = now
			stored[key] = existing
			saved = &existing
		}
		if err := model.WriteOptionStoreJSON(tx, adtyStoreNoticeTemplatesKey, stored); err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, actorID, 0, "notice_template", saved.Key, "adty.notice_template.save", "", "", firstAdtyAuditIP(clientIP...), beforeSnap, saved, model.AuditResultSuccess)
		return auditErr
	})
	if err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return saved, eventID, nil
}

// GetAdtyNoticeTemplate returns a customized or default bilingual system notice template by key.
// The second return value is true when a Root-customized row exists in the database.
func GetAdtyNoticeTemplate(key string) (*AdtyBilingualNoticeTemplate, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, false, common.NewMessage("Invalid parameters")
	}
	if model.DB != nil {
		stored := map[string]AdtyBilingualNoticeTemplate{}
		found, err := model.ReadOptionStoreJSON(model.DB, adtyStoreNoticeTemplatesKey, &stored)
		if err != nil {
			return nil, false, err
		}
		if found {
			if row, ok := stored[key]; ok {
				return &row, true, nil
			}
		}
	}
	if def, ok := defaultAdtyBilingualNoticeTemplates[key]; ok {
		copyDef := def
		return &copyDef, false, nil
	}
	return nil, false, nil
}

// ListAdtyNoticeTemplates lists all fixed bilingual system templates with any Root overrides merged.
func ListAdtyNoticeTemplates() ([]AdtyBilingualNoticeTemplate, error) {
	merged := make(map[string]AdtyBilingualNoticeTemplate, len(defaultAdtyBilingualNoticeTemplates))
	for k, v := range defaultAdtyBilingualNoticeTemplates {
		merged[k] = v
	}
	if model.DB != nil {
		stored := map[string]AdtyBilingualNoticeTemplate{}
		found, err := model.ReadOptionStoreJSON(model.DB, adtyStoreNoticeTemplatesKey, &stored)
		if err != nil {
			return nil, err
		}
		if found {
			for k, r := range stored {
				merged[k] = r
			}
		}
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]AdtyBilingualNoticeTemplate, 0, len(keys))
	for _, k := range keys {
		out = append(out, merged[k])
	}
	return out, nil
}

func applyAdtyNoticeVars(text string, vars map[string]string, args ...any) string {
	if text == "" {
		return ""
	}
	sysName := common.GetSystemName()
	argStrings := make([]string, len(args))
	for i, arg := range args {
		argStrings[i] = fmt.Sprintf("%v", arg)
	}
	valueIdx := 0
	return adtyNoticePlaceholderPattern.ReplaceAllStringFunc(text, func(token string) string {
		if token == "{{SystemName}}" {
			if vars != nil {
				if val := strings.TrimSpace(vars["SystemName"]); val != "" {
					return val
				}
			}
			if sysName != "" {
				return sysName
			}
		}
		var name string
		if strings.HasPrefix(token, "{{") && strings.HasSuffix(token, "}}") {
			name = token[2 : len(token)-2]
		} else if strings.HasPrefix(token, "{") && strings.HasSuffix(token, "}") {
			name = token[1 : len(token)-1]
		} else {
			return token
		}
		if vars != nil {
			if val, ok := vars[name]; ok {
				return val
			}
		}
		if idx, err := strconv.Atoi(name); err == nil && idx >= 1 && idx <= len(argStrings) {
			return argStrings[idx-1]
		}
		if token == "{{value}}" && valueIdx < len(argStrings) {
			val := argStrings[valueIdx]
			valueIdx++
			return val
		}
		return token
	})
}

func isChineseNoticeLang(lang string) bool {
	norm := strings.ToLower(strings.TrimSpace(lang))
	return strings.HasPrefix(norm, "zh")
}

// RenderAdtyBilingualNotice renders a combined Chinese + English notice from the template.
func RenderAdtyBilingualNotice(key string, vars map[string]string, args ...any) (string, string, error) {
	trimmedKey := strings.TrimSpace(key)
	tpl, customized, err := GetAdtyNoticeTemplate(trimmedKey)
	if err != nil {
		return "", "", err
	}
	if tpl == nil {
		return "", "", common.NewMessage("Notice template not found")
	}
	if customized && hasUnfilledNoticePlaceholderWithVars([]string{tpl.TitleZh, tpl.ContentZh, tpl.TitleEn, tpl.ContentEn}, vars, len(args)) {
		if def, ok := defaultAdtyBilingualNoticeTemplates[trimmedKey]; ok {
			copyDef := def
			tpl = &copyDef
		}
	}
	zhTitle := applyAdtyNoticeVars(tpl.TitleZh, vars, args...)
	zhBody := applyAdtyNoticeVars(tpl.ContentZh, vars, args...)
	enTitle := applyAdtyNoticeVars(tpl.TitleEn, vars, args...)
	enBody := applyAdtyNoticeVars(tpl.ContentEn, vars, args...)
	title := zhTitle
	if enTitle != "" && enTitle != zhTitle {
		title = zhTitle + " / " + enTitle
	}
	body := zhBody
	if enBody != "" && enBody != zhBody {
		body = zhBody + "\n\n" + enBody
	}
	return title, body, nil
}

func normalizeNoticeTemplateKeyForNotifyType(notifyType string) string {
	notifyType = strings.TrimSpace(notifyType)
	if strings.HasPrefix(notifyType, "channel_status:") {
		parts := strings.Split(notifyType, ":")
		if len(parts) >= 3 && parts[2] == strconv.Itoa(common.ChannelStatusEnabled) {
			return "channel_enabled"
		}
		return "channel_disabled"
	}
	// formatNotifyType writes channel_update_{id}_{status}. A saved channel_disabled
	// or channel_enabled row is the production template for that committed transition.
	if strings.HasPrefix(notifyType, "channel_update_") {
		parts := strings.Split(notifyType, "_")
		if len(parts) >= 4 {
			if parts[len(parts)-1] == strconv.Itoa(common.ChannelStatusEnabled) {
				return "channel_enabled"
			}
			return "channel_disabled"
		}
	}
	return notifyType
}

// SavedAdtyBilingualNoticeText returns the saved Chinese and English lines for key.
// In-memory defaults are not production copy. An empty or missing saved row returns false.
func SavedAdtyBilingualNoticeText(key string) (string, bool) {
	tpl, customized, err := GetAdtyNoticeTemplate(key)
	if err != nil || !customized || tpl == nil {
		return "", false
	}
	zh := strings.TrimSpace(tpl.ContentZh)
	if zh == "" {
		zh = strings.TrimSpace(tpl.TitleZh)
	}
	en := strings.TrimSpace(tpl.ContentEn)
	if en == "" {
		en = strings.TrimSpace(tpl.TitleEn)
	}
	if hasUnfilledNoticePlaceholder([]string{zh, en}, 0) {
		return "", false
	}
	zh = strings.TrimSpace(applyAdtyNoticeVars(zh, nil))
	en = strings.TrimSpace(applyAdtyNoticeVars(en, nil))
	var out string
	switch {
	case zh != "" && en != "":
		out = zh + "\n\n" + en
	case zh != "":
		out = zh
	case en != "":
		out = en
	default:
		return "", false
	}
	if adtyTextHasOutboundSecret(out) {
		return "", false
	}
	return out, true
}

func hasUnfilledNoticePlaceholder(rawTexts []string, valueCount int) bool {
	return hasUnfilledNoticePlaceholderWithVars(rawTexts, nil, valueCount)
}

func hasUnfilledNoticePlaceholderWithVars(rawTexts []string, vars map[string]string, valueCount int) bool {
	for _, raw := range rawTexts {
		valueUses := 0
		for _, token := range adtyNoticePlaceholderPattern.FindAllString(raw, -1) {
			if token == "{{SystemName}}" {
				if common.GetSystemName() != "" {
					continue
				}
				if vars != nil {
					if _, ok := vars["SystemName"]; ok {
						continue
					}
				}
				return true
			}
			if token == "{{value}}" {
				valueUses++
				if valueUses <= valueCount {
					continue
				}
				if vars != nil {
					if _, ok := vars["value"]; ok {
						continue
					}
				}
				return true
			}
			name := strings.TrimSuffix(strings.TrimPrefix(token, "{{"), "}}")
			if name == token {
				name = strings.TrimSuffix(strings.TrimPrefix(token, "{"), "}")
			}
			if vars != nil {
				if _, ok := vars[name]; ok {
					continue
				}
			}
			if idx, err := strconv.Atoi(name); err == nil && idx >= 1 && idx <= valueCount {
				continue
			}
			return true
		}
	}
	return false
}

// ResolveAdtyNoticeTemplateForNotify checks if Root has configured a custom bilingual
// template for notifyType in the database, and if so renders it in lang; otherwise
// returns defaultSubject and defaultContent unchanged.
func ResolveAdtyNoticeTemplateForNotify(notifyType, lang, defaultSubject, defaultContent string, values []any) (string, string) {
	return ResolveAdtyNoticeTemplateForSiteNotify(nil, notifyType, lang, defaultSubject, defaultContent, values)
}

// ResolveAdtyNoticeTemplateForSiteNotify resolves a custom bilingual template while
// binding {{SystemName}} to the subsite's white-label brand name when site != nil (R7-P2-03).
func ResolveAdtyNoticeTemplateForSiteNotify(site *model.AdtySite, notifyType, lang, defaultSubject, defaultContent string, values []any) (string, string) {
	if model.DB == nil {
		return defaultSubject, defaultContent
	}
	var vars map[string]string
	if site != nil {
		if brandName := strings.TrimSpace(AdtyBrandFor(site).Name); brandName != "" {
			vars = map[string]string{"SystemName": brandName}
		}
	}
	for _, candidate := range []string{strings.TrimSpace(notifyType), normalizeNoticeTemplateKeyForNotifyType(notifyType)} {
		if candidate == "" {
			continue
		}
		tpl, customized, err := GetAdtyNoticeTemplate(candidate)
		if err != nil || !customized || tpl == nil {
			continue
		}
		rawTitle, rawContent := tpl.TitleEn, tpl.ContentEn
		if isChineseNoticeLang(lang) {
			rawTitle, rawContent = tpl.TitleZh, tpl.ContentZh
		}
		// A saved row with unfilled placeholders must not replace already rendered copy (R4-048).
		if hasUnfilledNoticePlaceholderWithVars([]string{rawTitle, rawContent}, vars, len(values)) {
			continue
		}
		subject, content := applyAdtyNoticeVars(rawTitle, vars, values...), applyAdtyNoticeVars(rawContent, vars, values...)
		return subject, content
	}
	return defaultSubject, defaultContent
}
