package service

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// ErrInvalidNotificationEmail marks a permanently invalid recipient email address.
var ErrInvalidNotificationEmail = errors.New("invalid notification email")

func notifyDeliveryLanguage(setting dto.UserSetting) string {
	if setting.NotifyType == "" || setting.NotifyType == dto.NotifyTypeEmail {
		return "en"
	}
	return setting.Language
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
		return sendEmailNotify(AdtySiteForUser(userId), validatedEmail, data)
	case dto.NotifyTypeWebhook:
		webhookURLStr := userSetting.WebhookUrl
		if webhookURLStr == "" {
			common.SysLog(common.LogText("user %d has no webhook url, skip sending webhook", userId))
			return nil
		}

		// 获取并解密 webhook secret（兼容历史明文）
		webhookSecret, secErr := openUserNotifySecret(userId, "webhook_secret", userSetting.WebhookSecret)
		if secErr != nil {
			common.SysError(common.LogText("failed to decrypt webhook secret for user %d: %s", userId, secErr.Error()))
			return secErr
		}
		return SendWebhookNotify(webhookURLStr, webhookSecret, data)
	case dto.NotifyTypeBark:
		barkURL, secErr := openUserNotifySecret(userId, "bark_url", userSetting.BarkUrl)
		if secErr != nil {
			common.SysError(common.LogText("failed to decrypt bark url for user %d: %s", userId, secErr.Error()))
			return secErr
		}
		if barkURL == "" {
			common.SysLog(common.LogText("user %d has no bark url, skip sending bark", userId))
			return nil
		}
		return sendBarkNotify(barkURL, data)
	case dto.NotifyTypeGotify:
		gotifyUrl := userSetting.GotifyUrl
		gotifyToken, secErr := openUserNotifySecret(userId, "gotify_token", userSetting.GotifyToken)
		if secErr != nil {
			common.SysError(common.LogText("failed to decrypt gotify token for user %d: %s", userId, secErr.Error()))
			return secErr
		}
		if gotifyUrl == "" || gotifyToken == "" {
			common.SysLog(common.LogText("user %d has no gotify url or token, skip sending gotify", userId))
			return nil
		}
		return sendGotifyNotify(gotifyUrl, gotifyToken, userSetting.GotifyPriority, data)
	}
	return nil
}

func openUserNotifySecret(userId int, field, stored string) (string, error) {
	if !strings.HasPrefix(stored, "adty:secret:v1:") {
		return stored, nil
	}
	return model.OpenAdtyPurposeSecret(fmt.Sprintf("user_notify:%d:%s", userId, field), stored)
}

// sendEmailNotify 二开：发件人和站名按用户所属站点（任务 11.3）。通知正文里的 {{SystemName}} 由调用方填好；
// 这里只换发件人，标题里的平台站名换成分站站名。
func sendEmailNotify(site *model.AdtySite, userEmail string, data dto.Notify) error {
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
		msg.ActionLabel = "Top up your balance"
		msg.ActionURL, _ = data.Values[2].(string)
	}
	return AdtySendSiteEmail(site, title, userEmail, AdtyRenderMail(site, msg))
}

var notifyEmbeddedURLPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

func scrubEmbeddedURLs(s string) string {
	return notifyEmbeddedURLPattern.ReplaceAllStringFunc(s, func(raw string) string {
		if parsed, err := url.Parse(raw); err == nil && parsed.Scheme != "" && parsed.Host != "" {
			return parsed.Scheme + "://" + parsed.Host + "/[redacted]"
		}
		return "[redacted-url]"
	})
}

// scrubNotifyHTTPError strips secret-bearing URLs (Gotify ?token=, Bark device key,
// Webhook credentials) from *url.Error and embedded URLs before errors hit logs or outbox last_error (R3-029 / R4-004).
func scrubNotifyHTTPError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Err != nil {
			return fmt.Errorf("%s (%s): %s", prefix, urlErr.Op, redactAdtySecrets(scrubEmbeddedURLs(urlErr.Err.Error())))
		}
		return fmt.Errorf("%s (%s)", prefix, urlErr.Op)
	}
	return fmt.Errorf("%s: %s", prefix, redactAdtySecrets(scrubEmbeddedURLs(err.Error())))
}

func sendBarkNotify(barkURL string, data dto.Notify) error {
	// 处理占位符
	content := data.Content
	for _, value := range data.Values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}

	// 替换模板变量
	finalURL := strings.ReplaceAll(barkURL, "{{title}}", url.QueryEscape(data.Title))
	finalURL = strings.ReplaceAll(finalURL, "{{content}}", url.QueryEscape(content))

	// 发送GET请求到Bark
	var req *http.Request
	var resp *http.Response
	var err error

	if system_setting.EnableWorker() {
		// 使用worker发送请求
		workerReq := &WorkerRequest{
			URL:    finalURL,
			Key:    system_setting.GetWorkerValidKey(),
			Method: http.MethodGet,
			Headers: map[string]string{
				"User-Agent": "ADTYAI-Bark-Notify/1.0",
			},
		}

		resp, err = DoWorkerRequest(workerReq)
		if err != nil {
			return scrubNotifyHTTPError("failed to send bark request through worker", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("bark request failed with status code: %d", resp.StatusCode)
		}
	} else {
		// SSRF防护：验证Bark URL（非Worker模式）
		if err := ValidateSSRFProtectedFetchURL(finalURL); err != nil {
			return scrubNotifyHTTPError("request reject", err)
		}

		// 直接发送请求
		req, err = http.NewRequest(http.MethodGet, finalURL, nil)
		if err != nil {
			return scrubNotifyHTTPError("failed to create bark request", err)
		}

		// 设置User-Agent
		req.Header.Set("User-Agent", "ADTYAI-Bark-Notify/1.0")

		// 发送请求（R4-004: 禁重定向 + 强制校验 TLS + 有限超时 + SSRF 校验）
		client := GetVerifiedNoRedirectSSRFProtectedHTTPClient(30 * time.Second)
		resp, err = client.Do(req)
		if err != nil {
			return scrubNotifyHTTPError("failed to send bark request", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("bark request failed with status code: %d", resp.StatusCode)
		}
	}

	return nil
}

func sendGotifyNotify(gotifyUrl string, gotifyToken string, priority int, data dto.Notify) error {
	// 处理占位符
	content := data.Content
	for _, value := range data.Values {
		content = strings.Replace(content, dto.ContentValueParam, fmt.Sprintf("%v", value), 1)
	}

	// 构建完整的 Gotify API URL
	// 确保 URL 以 /message 结尾
	finalURL := strings.TrimSuffix(gotifyUrl, "/") + "/message?token=" + url.QueryEscape(gotifyToken)

	// Gotify优先级范围0-10，如果超出范围则使用默认值5
	if priority < 0 || priority > 10 {
		priority = 5
	}

	// 构建 JSON payload
	type GotifyMessage struct {
		Title    string `json:"title"`
		Message  string `json:"message"`
		Priority int    `json:"priority"`
	}

	payload := GotifyMessage{
		Title:    data.Title,
		Message:  content,
		Priority: priority,
	}

	// 序列化为 JSON
	payloadBytes, err := common.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal gotify payload: %v", err)
	}

	var req *http.Request
	var resp *http.Response

	if system_setting.EnableWorker() {
		// 使用worker发送请求
		workerReq := &WorkerRequest{
			URL:    finalURL,
			Key:    system_setting.GetWorkerValidKey(),
			Method: http.MethodPost,
			Headers: map[string]string{
				"Content-Type": "application/json; charset=utf-8",
				"User-Agent":   "ADTYAI-Gotify-Notify/1.0",
			},
			Body: payloadBytes,
		}

		resp, err = DoWorkerRequest(workerReq)
		if err != nil {
			return scrubNotifyHTTPError("failed to send gotify request through worker", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("gotify request failed with status code: %d", resp.StatusCode)
		}
	} else {
		// SSRF防护：验证Gotify URL（非Worker模式）
		if err := ValidateSSRFProtectedFetchURL(finalURL); err != nil {
			return scrubNotifyHTTPError("request reject", err)
		}

		// 直接发送请求
		req, err = http.NewRequest(http.MethodPost, finalURL, bytes.NewBuffer(payloadBytes))
		if err != nil {
			return scrubNotifyHTTPError("failed to create gotify request", err)
		}

		// 设置请求头
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("User-Agent", "ADTYAI-Gotify-Notify/1.0")

		// 发送请求（R4-004: 禁重定向 + 强制校验 TLS + 有限超时 + SSRF 校验）
		client := GetVerifiedNoRedirectSSRFProtectedHTTPClient(30 * time.Second)
		resp, err = client.Do(req)
		if err != nil {
			return scrubNotifyHTTPError("failed to send gotify request", err)
		}
		defer resp.Body.Close()

		// 检查响应状态
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("gotify request failed with status code: %d", resp.StatusCode)
		}
	}

	return nil
}
