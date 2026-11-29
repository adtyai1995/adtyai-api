package service

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// ErrInvalidNotificationEmail marks a permanently invalid recipient email address.
var ErrInvalidNotificationEmail = errors.New("invalid notification email")

func notifyDeliveryLanguage(setting dto.UserSetting) string {
	return normalizeMailLanguage(setting.Language)
}

// ValidateSingleNotificationEmail ensures a user-configured notification email
// is strictly a single bare email address (rejecting semicolon/comma recipient
// lists, display names, whitespace, and control characters) (R4-049).
func ValidateSingleNotificationEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty notification email", ErrInvalidNotificationEmail)
	}
	if strings.ContainsAny(trimmed, ";, \t\r\n<>\"'\\") {
		return "", fmt.Errorf("%w: invalid email address", ErrInvalidNotificationEmail)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: invalid email address", ErrInvalidNotificationEmail)
		}
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr == nil || addr.Address != trimmed || addr.Name != "" {
		return "", fmt.Errorf("%w: invalid email address", ErrInvalidNotificationEmail)
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 || !strings.Contains(trimmed[at+1:], ".") {
		return "", fmt.Errorf("%w: invalid email address", ErrInvalidNotificationEmail)
	}
	return trimmed, nil
}

func NotifyUser(userId int, userEmail string, userSetting dto.UserSetting, data dto.Notify) error {
	notifyType := userSetting.NotifyType
	if notifyType == "" {
		notifyType = dto.NotifyTypeEmail
	}

	// Check notification limit
	canSend, err := CheckNotificationLimit(userId, data.Type)
	if err != nil {
		common.SysLog(common.LogText("failed to check notification limit: %s", err.Error()))
		return err
	}
	if !canSend {
		return fmt.Errorf("notification limit exceeded for user %d with type %s", userId, notifyType)
	}

	switch notifyType {
	case dto.NotifyTypeEmail:
		// 优先使用设置中的通知邮箱，如果为空则使用用户的默认邮箱
		emailToUse := strings.TrimSpace(userSetting.NotificationEmail)
		if emailToUse == "" {
			emailToUse = strings.TrimSpace(userEmail)
		}
		if emailToUse == "" {
			common.SysLog(common.LogText("user %d has no email, skip sending email", userId))
			return nil
		}
		validatedEmail, valErr := ValidateSingleNotificationEmail(emailToUse)
		if valErr != nil {
			return fmt.Errorf("%w for user %d", ErrInvalidNotificationEmail, userId)
		}
		return sendEmailNotify(AdtySiteForUser(userId), validatedEmail, data, notifyDeliveryLanguage(userSetting))
	default:
		return fmt.Errorf("unsupported notify type: %s", notifyType)
	}
}

// sendEmailNotify 二开：发件人和站名按用户所属站点（任务 11.3）。通知正文里的 {{SystemName}} 由调用方填好；
// 这里只换发件人，标题里的平台站名换成分站站名。
func sendEmailNotify(site *model.AdtySite, userEmail string, data dto.Notify, lang string) error {
	// make email content
	content := data.Content
	// 处理占位符
	for _, value := range data.Values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}
	title := data.Title
	if site != nil {
		title = strings.ReplaceAll(title, common.GetSystemName(), AdtyBrandFor(site).Name)
	}
	msg := AdtyMailMessage{Title: title, Paragraphs: strings.Split(content, "\n")}
	if data.Type == dto.NotifyTypeQuotaExceed && len(data.Values) >= 3 {
		if isChineseMailLanguage(lang) {
			msg.ActionLabel = "前往充值"
		} else {
			msg.ActionLabel = "Top up your balance"
		}
		msg.ActionURL, _ = data.Values[2].(string)
	}
	return AdtySendSiteEmail(site, title, userEmail, AdtyRenderMail(site, msg))
}
