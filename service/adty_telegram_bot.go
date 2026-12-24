package service

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"gorm.io/gorm"
)

const adtyTelegramReply = "此机器人仅用于通知，请前往网站操作\n\nThis bot only sends notifications. Please use the website."

const adtyTelegramStaged = "已收到绑定请求，请回到网站确认。\n\nBinding request received. Confirm it on the website."

const adtyTranslationNotReadyEn = "English is not ready"

func adtyContainsASCIILatin(text string) bool {
	for i := 0; i < len(text); i++ {
		c := text[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			return true
		}
	}
	return false
}

func adtyIsURLToken(token string) bool {
	trimmed := strings.Trim(token, "()[]{}<>\"'`,.;:!?")
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "www.") ||
		strings.HasPrefix(lower, "ftp://") ||
		strings.HasPrefix(lower, "mailto:")
}

func adtyIsASCIIEnglishWord(token string) bool {
	if token == "" || adtyIsURLToken(token) {
		return false
	}
	hasLetter := false
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c > 127 {
			return false
		}
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			hasLetter = true
		}
	}
	return hasLetter
}

func adtyHasStandaloneEnglishParagraph(body string) bool {
	normalized := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	for _, para := range strings.Split(normalized, "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" || adtyContainsChinese(para) || isAdtyTranslationNotReadyText(para) {
			continue
		}
		englishWords := 0
		for _, token := range strings.Fields(para) {
			if adtyIsASCIIEnglishWord(token) {
				englishWords++
				if englishWords >= 2 {
					return true
				}
			}
		}
	}
	return false
}

func adtyEnsureTelegramBilingualFallback(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	if !adtyContainsChinese(body) && !strings.Contains(body, AdtyTranslationNotReady) {
		return body
	}
	if strings.Contains(strings.ToLower(body), strings.ToLower(adtyTranslationNotReadyEn)) {
		return body
	}
	if strings.Contains(body, AdtyTranslationNotReady) || !adtyHasStandaloneEnglishParagraph(body) {
		return body + "\n\n" + adtyTranslationNotReadyEn
	}
	return body
}

var (
	ErrAdtyTelegramInvalid    = common.NewMessage("Invalid parameters")
	ErrAdtyTelegramForbidden  = common.NewMessage("No permission to perform this action")
	ErrAdtyTelegramUnverified = common.NewMessage("Bot identity is not verified")
	ErrAdtyTelegramPrivate    = common.NewMessage("Private notices stay in a private chat")
	adtyTelegramTokenPattern  = regexp.MustCompile(`^(\d{6,12}):[A-Za-z0-9_-]{20,}$`)
	adtyTelegramPrivateWords  = regexp.MustCompile(`(?i)(订单|退款|保证金|兑换码|\b(?:refund|deposit|voucher|order)\b)`)
)

// AdtyTelegramGetMe verifies a bot token. The default does not dial Telegram.
var AdtyTelegramGetMe = func(string) (int64, string, error) {
	return 0, "", ErrAdtyTelegramUnverified
}

// adtyTelegramHTTP 是所有出站 Telegram 调用共用的 client，**必须带 Timeout**。
//
// 投递任务是一条单线程串行的 goroutine（ticker 每分钟一次，逐条发 20 行）。
// 用 `http.DefaultClient`（无 timeout）时，一次 TCP 卡住（对端不响应 / 丢包 /
// DNS 卡住）就会让它永久停在那行，而且：
//   - 队列只增不减；
//   - 没有任何错误日志（函数没返回，SysError 不执行）；
//   - ticker 也不再触发（goroutine 卡在上一次循环里）。
//
// 「没有新消息发出」的外观和「没有消息要发」一模一样，不会自愈。
//
// 所以超时不是「让失败更快」，是让整条重试机制保持活着。
var adtyTelegramHTTP = NewVerifiedDirectNoRedirectHTTPClient(15 * time.Second)

// adtyTelegramInteractiveHTTP 用于**交互式**调用（保存 bot token 时验证身份）。
//
// 它和投递那个 15 秒的 client 分开，是因为等待的人不同：投递是后台 goroutine，
// 15 秒没人等；而 `getMe` 是用户点了「保存」之后同步等结果——**15 秒会让人以为
// 卡死，然后重复点，产生第二个保存请求。**
var adtyTelegramInteractiveHTTP = NewVerifiedDirectNoRedirectHTTPClient(5 * time.Second)

// adtyTelegramAPIBase 是出站 API 的根地址，**留作变量给测试替换**。
//
// 写死字面量时，验超时的用例只能自己拼一个 URL 去调 client——那样验的是
// `http.Client` 的通用行为，**不是「这两处调用真的走这个 client」**。
// 同仓库的 `adtyModelsDevURL`（`service/adty_official_price.go`）就是这个形态。
var adtyTelegramAPIBase = "https://api.telegram.org"

// AdtyTelegramSender delivers a notice. Tests leave it unset so no message leaves the process.
//
// chat 是字符串而不是 int64：公告要发到分站自己的频道，站长手里只有 `@their_channel`
// 这类名字，让他们自己去翻数字 id 会让每个分站都来问一遍。数字 id（`-100…`）一样
// 能放进字符串，两种写法都只是 Telegram API 的 chat_id 参数。
var AdtyTelegramSender func(botToken string, chat string, text string) error

type AdtyTelegramBotView struct {
	Purpose           string `json:"purpose"`
	BotId             int64  `json:"bot_id"`
	Username          string `json:"username"`
	TokenMask         string `json:"token_mask"`
	Enabled           bool   `json:"enabled"`
	IdentityVerified  bool   `json:"identity_verified"`
	SavedAt           int64  `json:"saved_at"`
	TestedAt          int64  `json:"tested_at"`
	Pending           int64  `json:"pending"`
	WebhookConfigured bool   `json:"webhook_configured"`
}

type AdtyTelegramSaved struct {
	View          AdtyTelegramBotView `json:"bot"`
	WebhookSecret string              `json:"webhook_secret,omitempty"`
}

type AdtyTelegramMessage struct {
	Text          string `json:"text"`
	ForwardFrom   any    `json:"forward_from"`
	ForwardOrigin any    `json:"forward_origin"`
	From          struct {
		Id       int64  `json:"id"`
		Username string `json:"username"`
	} `json:"from"`
	Chat struct {
		Id   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
}

type AdtyTelegramUpdate struct {
	UpdateId      int64                `json:"update_id"`
	Message       *AdtyTelegramMessage `json:"message"`
	CallbackQuery any                  `json:"callback_query"`
}

type AdtyTelegramBindView struct {
	Status         string `json:"status"`
	TelegramUserId int64  `json:"telegram_user_id"`
	Username       string `json:"username"`
	Purpose        string `json:"purpose"`
}

func ListAdtyTelegramBots() ([]AdtyTelegramBotView, error) {
	out := make([]AdtyTelegramBotView, 0, 2)
	for _, purpose := range []string{model.AdtyTelegramPurposeUser, model.AdtyTelegramPurposeAdmin} {
		view, err := adtyTelegramView(purpose)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func adtyValidTelegramPurpose(purpose string) bool {
	return purpose == model.AdtyTelegramPurposeUser || purpose == model.AdtyTelegramPurposeAdmin
}

func adtyTelegramSiteAccess(tx *gorm.DB, siteID int) (bool, error) {
	if siteID <= 0 {
		return true, nil
	}
	var count int64
	err := tx.Model(&model.AdtySite{}).Where("id=? AND status IN ?", siteID, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Count(&count).Error
	return count > 0, err
}

// CheckAdtyTelegramAdminAccess verifies whether userID (Root, platform ticket
// admin, site owner, or ticket-handling site staff) may bind the Admin Bot (R2-054).
func CheckAdtyTelegramAdminAccess(userID int) error {
	if model.DB == nil || userID <= 0 {
		return ErrAdtyTelegramForbidden
	}
	var user model.User
	if err := model.DB.First(&user, userID).Error; err != nil {
		return ErrAdtyTelegramForbidden
	}
	ok, err := adtyTelegramAdminAccess(model.DB, &user)
	if err != nil {
		return err
	}
	if !ok {
		return ErrAdtyTelegramForbidden
	}
	return nil
}

func adtyTelegramAdminAccess(tx *gorm.DB, user *model.User) (bool, error) {
	if user == nil || user.Id <= 0 || user.Status != common.UserStatusEnabled {
		return false, nil
	}
	// 1. 现役有效 Root 或具备平台工单处理权限的平台管理员（且未被撤权）
	if user.SiteId == 0 && user.StaffSiteId == 0 && user.Role >= common.RoleAdminUser {
		if user.Role >= common.RoleRootUser {
			return true, nil
		}
		hasPolicyTable, err := model.AdtyTableExists(tx, &model.AuthzPolicy{})
		if err != nil {
			return false, err
		}
		if hasPolicyTable {
			check, err := authz.PermissionCheckerForResourceInTx(tx, authz.ResourceAdtyTicket)
			if err != nil {
				return false, err
			}
			if check(user.Id, user.Role, authz.AdtyTicketManageAll) || check(user.Id, user.Role, authz.AdtyTicketManage) {
				return true, nil
			}
		}
	}
	// 2. 现役活跃分站站长
	activeStatuses := []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}
	hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil {
		return false, err
	}
	if hasSiteTable {
		var site model.AdtySite
		owned := tx.Where("owner_user_id = ? AND status IN ?", user.Id, activeStatuses).Limit(1).Find(&site)
		if owned.Error != nil {
			return false, owned.Error
		}
		if owned.RowsAffected > 0 {
			return true, nil
		}
		// 3. 具备分站工单权限的现役员工
		hasStaffTable, err := model.AdtyTableExists(tx, &model.AdtySiteStaff{})
		if err != nil {
			return false, err
		}
		if hasStaffTable {
			var staff model.AdtySiteStaff
			lookup := tx.Where("user_id = ? AND status = ?", user.Id, "enabled").Limit(1).Find(&staff)
			if lookup.Error != nil {
				return false, lookup.Error
			}
			if lookup.RowsAffected > 0 && staff.SiteId > 0 &&
				user.StaffSiteId == staff.SiteId && user.SiteId == staff.SiteId &&
				user.Role == common.RoleCommonUser &&
				slices.Contains(AdtyStaffViewOf(staff).Permissions, AdtyStaffTicketManage) {
				var staffSite model.AdtySite
				res := tx.Where("id = ? AND owner_user_id = ? AND status IN ?", staff.SiteId, staff.OwnerUserId, activeStatuses).Limit(1).Find(&staffSite)
				if res.Error != nil {
					return false, res.Error
				}
				if res.RowsAffected == 1 {
					var owner model.User
					ownerRes := tx.Select("id", "status", "staff_site_id").Where("id = ?", staffSite.OwnerUserId).Limit(1).Find(&owner)
					if ownerRes.Error != nil {
						return false, ownerRes.Error
					}
					if ownerRes.RowsAffected == 1 && owner.Status == common.UserStatusEnabled && owner.StaffSiteId == 0 {
						return true, nil
					}
				}
			}
		}
	}
	return false, nil
}

func ValidateAdtyTelegramBot(purpose, token string) error {
	token = strings.TrimSpace(token)
	if !adtyValidTelegramPurpose(purpose) || (token != "" && !adtyTelegramTokenPattern.MatchString(token)) {
		return ErrAdtyTelegramInvalid
	}
	return nil
}

func SaveAdtyTelegramBot(purpose, token string, enabled bool, audits ...model.AuditLog) (*AdtyTelegramSaved, error) {
	if err := ValidateAdtyTelegramBot(purpose, token); err != nil {
		return nil, err
	}
	token = strings.TrimSpace(token)
	var (
		botId        int64
		username     string
		verified     bool
		cipher       string
		secret       string
		webhookHash  string
		identityHash string
	)
	if token != "" {
		match := adtyTelegramTokenPattern.FindStringSubmatch(token)
		if match == nil {
			return nil, ErrAdtyTelegramInvalid
		}
		botId, _ = strconv.ParseInt(match[1], 10, 64)
		if id, name, err := AdtyTelegramGetMe(token); err == nil && id > 0 && strings.TrimSpace(name) != "" {
			botId, username, verified = id, strings.TrimSpace(name), true
		} else if enabled {
			return nil, ErrAdtyTelegramUnverified
		}
		var err error
		cipher, err = model.SealAdtyPurposeSecret("telegram:"+purpose, token)
		if err != nil {
			return nil, err
		}
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		secret = hex.EncodeToString(raw)
		sum := sha256.Sum256([]byte(secret))
		identity := sha256.Sum256([]byte(strconv.FormatInt(botId, 10)))
		webhookHash = hex.EncodeToString(sum[:])
		identityHash = hex.EncodeToString(identity[:])
	}
	var saved *AdtyTelegramSaved
	errRetryVerify := errors.New("telegram bot token rotated during verify")
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var (
			preVerifyCipher   string
			preVerifiedID     int64
			preVerifiedName   string
			preVerifyComplete bool
		)
		if token == "" && enabled {
			currentPtr, found, getErr := model.GetAdtyTelegramBot(model.DB, purpose)
			if getErr != nil {
				return nil, getErr
			}
			if !found || currentPtr == nil {
				return nil, ErrAdtyTelegramInvalid
			}
			current := *currentPtr
			if !current.IdentityVerified || strings.TrimSpace(current.Username) == "" {
				// Perform token decryption and external Telegram getMe HTTP call outside
				// the DB transaction so no row lock or connection is held across network I/O (R1-P1-20).
				existingToken := mustOpenTelegramToken(current)
				if existingToken == "" {
					return nil, ErrAdtyTelegramUnverified
				}
				id, name, verifyErr := AdtyTelegramGetMe(existingToken)
				if verifyErr != nil || id <= 0 || strings.TrimSpace(name) == "" {
					return nil, ErrAdtyTelegramUnverified
				}
				preVerifyCipher = current.TokenCipher
				preVerifiedID = id
				preVerifiedName = strings.TrimSpace(name)
				preVerifyComplete = true
			}
		}
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			existing, found, err := model.LockAdtyTelegramBotTx(tx, purpose)
			if err != nil {
				return err
			}
			var row model.AdtyTelegramBot
			if found && existing != nil {
				row = *existing
			}
			before := map[string]any{"enabled": row.Enabled, "bot_id": row.BotId, "configured": row.TokenCipher != ""}
			if token != "" {
				row.Purpose = purpose
				row.BotId = botId
				row.Username = username
				row.TokenCipher = cipher
				row.TokenMask = adtyMaskTail(token)
				row.WebhookHash = webhookHash
				row.IdentityHash = identityHash
				row.IdentityVerified = verified
				row.Enabled = enabled
				row.SavedAt = time.Now().Unix()
				if err := model.SaveAdtyTelegramBotRow(tx, row); err != nil {
					return err
				}
				var staleBindingIDs []int64
				if err := tx.Model(&model.AdtyTelegramBinding{}).
					Where("purpose = ? AND bot_identity <> ? AND status = ?", purpose, row.IdentityHash, model.AdtyTelegramBindActive).
					Pluck("id", &staleBindingIDs).Error; err != nil {
					return err
				}
				if err := tx.Model(&model.AdtyTelegramBinding{}).
					Where("purpose = ? AND bot_identity <> ? AND status = ?", purpose, row.IdentityHash, model.AdtyTelegramBindActive).
					Update("status", model.AdtyTelegramBindConfirm).Error; err != nil {
					return err
				}
				if len(staleBindingIDs) > 0 {
					if err := tx.Model(&model.AdtyOutboxDelivery{}).
						Where("channel = ? AND purpose = ? AND binding_id IN ? AND status IN ?",
							model.AdtyOutboxChannelTelegram, purpose, staleBindingIDs, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}).
						Updates(map[string]any{
							"status":     model.AdtyTelegramDeliverySkip,
							"last_error": "bot identity changed",
						}).Error; err != nil {
						return err
					}
				}
			} else if !found {
				return ErrAdtyTelegramInvalid
			} else {
				if enabled && (!row.IdentityVerified || strings.TrimSpace(row.Username) == "") {
					if !preVerifyComplete || row.TokenCipher != preVerifyCipher {
						return errRetryVerify
					}
					row.BotId = preVerifiedID
					row.Username = preVerifiedName
					row.IdentityVerified = true
					row.Enabled = true
				} else {
					row.Enabled = enabled
				}
				if err := model.SaveAdtyTelegramBotRow(tx, row); err != nil {
					return err
				}
			}
			view, err := adtyTelegramViewTx(tx, purpose)
			if err != nil {
				return err
			}
			saved = &AdtyTelegramSaved{View: view, WebhookSecret: secret}
			var committedAudits []model.AuditLog
			for _, event := range audits {
				event.BeforeValue = common.GetJsonString(before)
				event.AfterValue = common.GetJsonString(map[string]any{"enabled": enabled, "bot_id": row.BotId, "configured": row.TokenCipher != ""})
				if err := model.AppendAuditIntentTx(tx, event); err != nil {
					return err
				}
				committedAudits = append(committedAudits, event)
			}
			_ = committedAudits
			return nil
		})
		if errors.Is(err, errRetryVerify) {
			continue
		}
		break
	}
	if errors.Is(err, errRetryVerify) {
		err = ErrAdtyTelegramUnverified
	}
	if err == nil && len(audits) > 0 {
		DeliverAdtyCommittedAudits(audits)
	}
	return saved, err
}

func TestAdtyTelegramBot(purpose string, userId int) error {
	if !adtyValidTelegramPurpose(purpose) || userId <= 0 {
		return ErrAdtyTelegramInvalid
	}
	rowPtr, botFound, err := model.GetAdtyTelegramBot(model.DB, purpose)
	if err != nil {
		return err
	}
	if !botFound || rowPtr == nil || rowPtr.TokenCipher == "" {
		return ErrAdtyTelegramInvalid
	}
	row := *rowPtr
	if !row.Enabled {
		return common.NewMessage("Telegram bot is disabled")
	}
	token := mustOpenTelegramToken(row)
	if token == "" {
		return ErrAdtyTelegramInvalid
	}
	var user model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "status", "role").First(&user, userId).Error; err != nil {
		return err
	}
	if user.Status != common.UserStatusEnabled {
		return ErrAdtyTelegramForbidden
	}
	if siteOpen, err := adtyTelegramSiteAccess(model.DB, user.SiteId); err != nil {
		return err
	} else if !siteOpen {
		return ErrAdtyTelegramForbidden
	}
	if purpose == model.AdtyTelegramPurposeAdmin {
		adminOK, err := adtyTelegramAdminAccess(model.DB, &user)
		if err != nil {
			return err
		}
		if !adminOK {
			return ErrAdtyTelegramForbidden
		}
	}
	var binding model.AdtyTelegramBinding
	found := model.DB.Where("user_id = ? AND purpose = ? AND status = ?", userId, purpose, model.AdtyTelegramBindActive).Limit(1).Find(&binding)
	if found.Error != nil {
		return found.Error
	}
	if found.RowsAffected == 0 || binding.BotIdentity != row.IdentityHash || binding.TelegramUserId <= 0 || binding.SiteId != user.SiteId {
		return common.NewMessage("Bind your Telegram account first before sending a test message")
	}
	if AdtyTelegramSender == nil {
		return common.NewMessage("Telegram outbound sending is disabled")
	}
	botID, username, err := AdtyTelegramGetMe(token)
	if err != nil {
		return err
	}
	if botID <= 0 {
		return ErrAdtyTelegramUnverified
	}
	if err := AdtyTelegramSender(token, strconv.FormatInt(binding.TelegramUserId, 10), adtyTelegramSavedOr("telegram_test_notice", "测试通知\n\nTest notice")); err != nil {
		return err
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		locked, ok, lockErr := model.LockAdtyTelegramBotTx(tx, purpose)
		if lockErr != nil || !ok || locked == nil {
			return lockErr
		}
		locked.TestedAt = time.Now().Unix()
		locked.IdentityVerified = true
		if username != "" {
			locked.Username = username
		}
		return model.SaveAdtyTelegramBotRow(tx, *locked)
	})
}

func VerifyAdtyTelegramWebhook(purpose, secret string) error {
	_, err := verifyAdtyTelegramWebhookBot(purpose, secret)
	return err
}

func verifyAdtyTelegramWebhookBot(purpose, secret string) (*model.AdtyTelegramBot, error) {
	if !adtyValidTelegramPurpose(purpose) {
		return nil, ErrAdtyTelegramInvalid
	}
	bot, found, err := model.GetAdtyTelegramBot(model.DB, purpose)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(secret))
	if !found || bot == nil || !bot.Enabled || subtle.ConstantTimeCompare([]byte(bot.WebhookHash), []byte(hex.EncodeToString(sum[:]))) != 1 {
		return nil, ErrAdtyTelegramForbidden
	}
	return bot, nil
}

func HandleAdtyTelegramUpdate(purpose, secret string, update AdtyTelegramUpdate) (string, error) {
	bot, err := verifyAdtyTelegramWebhookBot(purpose, secret)
	if err != nil {
		return "", err
	}
	if update.Message == nil || update.Message.Chat.Type != "private" || update.Message.From.Id <= 0 {
		return adtyTelegramSavedOr("telegram_bot_reply", adtyTelegramReply), nil
	}
	text := strings.TrimSpace(update.Message.Text)
	code, ok := strings.CutPrefix(text, "/start ")
	forwarded := update.Message.ForwardFrom != nil || update.Message.ForwardOrigin != nil || update.CallbackQuery != nil
	if !ok || forwarded || strings.TrimSpace(code) == "" {
		return adtyTelegramSavedOr("telegram_bot_reply", adtyTelegramReply), nil
	}
	hash := sha256.Sum256([]byte(strings.TrimSpace(code)))
	staged, err := model.StageAdtyTelegramChallenge(
		hex.EncodeToString(hash[:]),
		purpose,
		bot.IdentityHash,
		update.Message.From.Id,
		update.Message.From.Username,
		func(challenge model.AdtyTelegramChallenge) error {
			var user model.User
			if err := model.DB.Select("id", "site_id", "staff_site_id", "status", "role").Where("id = ?", challenge.UserId).Limit(1).Find(&user).Error; err != nil {
				return err
			}
			if user.Id == 0 || user.Status != common.UserStatusEnabled || user.SiteId != challenge.SiteId {
				return ErrAdtyTelegramForbidden
			}
			if siteOpen, err := adtyTelegramSiteAccess(model.DB, user.SiteId); err != nil {
				return err
			} else if !siteOpen {
				return ErrAdtyTelegramForbidden
			}
			if purpose == model.AdtyTelegramPurposeAdmin {
				if adminOK, err := adtyTelegramAdminAccess(model.DB, &user); err != nil {
					return err
				} else if !adminOK {
					return ErrAdtyTelegramForbidden
				}
			}
			return nil
		},
	)
	if err != nil || !staged {
		return adtyTelegramSavedOr("telegram_bot_reply", adtyTelegramReply), nil
	}
	return adtyTelegramSavedOr("telegram_bind_staged", adtyTelegramStaged), nil
}

func adtyTelegramSavedOr(key, fallback string) string {
	if text, ok := SavedAdtyBilingualNoticeText(key); ok {
		return text
	}
	return fallback
}

func adtyTelegramSiteDisplayName(siteID int) string {
	if siteID > 0 {
		if site, err := GetAdtySite(siteID); err == nil && site != nil {
			if name := strings.TrimSpace(AdtyBrandFor(site).Name); name != "" {
				return name
			}
			if sub := strings.TrimSpace(site.Subdomain); sub != "" {
				return sub
			}
		}
	}
	if name := strings.TrimSpace(common.GetSystemName()); name != "" {
		return name
	}
	return common.AdtyBrandName
}

func adtyTelegramView(purpose string) (AdtyTelegramBotView, error) {
	return adtyTelegramViewTx(model.DB, purpose)
}

func adtyTelegramViewTx(tx *gorm.DB, purpose string) (AdtyTelegramBotView, error) {
	view := AdtyTelegramBotView{Purpose: purpose}
	row, found, err := model.GetAdtyTelegramBot(tx, purpose)
	if err != nil {
		return view, err
	}
	if !found || row == nil {
		return view, nil
	}
	var pending int64
	if err := tx.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND purpose = ? AND status IN ?", model.AdtyOutboxChannelTelegram, purpose, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}).Count(&pending).Error; err != nil {
		return view, err
	}
	view.BotId = row.BotId
	view.Username = row.Username
	view.TokenMask = row.TokenMask
	view.Enabled = row.Enabled
	view.IdentityVerified = row.IdentityVerified
	view.SavedAt = row.SavedAt
	view.TestedAt = row.TestedAt
	view.Pending = pending
	view.WebhookConfigured = row.WebhookHash != ""
	return view, nil
}

func adtyMaskTail(value string) string {
	runes := []rune(value)
	if len(runes) <= 4 {
		return "••••"
	}
	return "••••" + string(runes[len(runes)-4:])
}

func mustOpenTelegramToken(row model.AdtyTelegramBot) string {
	plain, err := model.OpenAdtyPurposeSecret("telegram:"+row.Purpose, row.TokenCipher)
	if err != nil {
		return ""
	}
	return plain
}

const adtyTelegramMaxMessageUnits = 3800

func adtyTelegramGetMeHTTP(token string) (int64, string, error) {
	request, err := http.NewRequest(http.MethodGet, adtyTelegramAPIBase+"/bot"+token+"/getMe", nil)
	if err != nil {
		return 0, "", ErrAdtyTelegramUnverified
	}
	response, err := adtyTelegramInteractiveHTTP.Do(request)
	if err != nil || response.StatusCode != http.StatusOK {
		if response != nil {
			_ = response.Body.Close()
		}
		return 0, "", ErrAdtyTelegramUnverified
	}
	defer response.Body.Close()
	var body struct {
		Ok     bool `json:"ok"`
		Result struct {
			Id       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"result"`
	}
	if common.DecodeJson(io.LimitReader(response.Body, 1<<20), &body) != nil || !body.Ok || body.Result.Id <= 0 {
		return 0, "", ErrAdtyTelegramUnverified
	}
	return body.Result.Id, body.Result.Username, nil
}

// adtyTelegramHasConfiguredBots 说明库里是否真的配过「启用且带 token」的 bot。
//
// 它只回答一个问题：**这个部署本来是想发 Telegram 的吗？** 不是的话，
// 「sender 为 nil」是正常状态，不该报警。
//
// 库不可用时返回 false —— 启动阶段库还没好是常态，那种情况下打一条
// 「Telegram 没配」是噪音，而真正的连接问题有它自己的日志。
func adtyTelegramHasConfiguredBots() bool {
	return model.HasConfiguredAdtyTelegramBots(model.DB)
}
