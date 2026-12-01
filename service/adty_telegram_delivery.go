package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func QueueAdtyTelegramNotice(userId int, purpose, body, eventKey string) error {
	if !adtyTelegramNetworkEnabled() {
		return nil
	}
	if !adtyValidTelegramPurpose(purpose) {
		return ErrAdtyTelegramInvalid
	}
	body = strings.TrimSpace(body)
	if userId <= 0 || strings.TrimSpace(eventKey) == "" || body == "" || adtyTextHasOutboundSecret(body) {
		return ErrAdtyTelegramInvalid
	}
	body = adtyEnsureTelegramBilingualFallback(body)
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var existing model.AdtyOutboxDelivery
		lookup := tx.Where("channel = ? AND event_key = ?", model.AdtyOutboxChannelTelegram, eventKey).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			return nil
		}
		delivery := model.AdtyTelegramDelivery{
			EventKey: eventKey, UserId: userId, Purpose: purpose, Body: body, Status: model.AdtyTelegramDeliverySkip,
		}
		var user model.User
		if err := tx.Select("id", "site_id", "staff_site_id", "status", "role").Where("id = ?", userId).Limit(1).Find(&user).Error; err != nil {
			return err
		}
		if purpose == model.AdtyTelegramPurposeUser && user.StaffSiteId > 0 {
			delivery.LastError = "staff cannot use user bot"
			rec := model.FromAdtyTelegramDelivery(delivery)
			return tx.Create(&rec).Error
		}
		var binding model.AdtyTelegramBinding
		found := tx.Where("user_id = ? AND purpose = ? AND status = ?", userId, purpose, model.AdtyTelegramBindActive).Limit(1).Find(&binding)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected > 0 && user.Id > 0 && user.Status == common.UserStatusEnabled && user.SiteId == binding.SiteId {
			siteOpen, err := adtyTelegramSiteAccess(tx, binding.SiteId)
			if err != nil {
				return err
			}
			adminOK := true
			if siteOpen && purpose == model.AdtyTelegramPurposeAdmin {
				adminOK, err = adtyTelegramAdminAccess(tx, &user)
				if err != nil {
					return err
				}
			}
			if siteOpen && adminOK {
				bot, botFound, err := model.GetEnabledAdtyTelegramBot(tx, purpose)
				if err != nil {
					return err
				}
				if botFound && bot != nil && bot.IdentityHash == binding.BotIdentity && binding.TelegramUserId > 0 {
					delivery.Status = model.AdtyTelegramDeliveryWait
					delivery.BindingId = binding.Id
					delivery.SiteId = binding.SiteId
				}
			}
		}
		rec := model.FromAdtyTelegramDelivery(delivery)
		return tx.Create(&rec).Error
	})
}

var (
	adtyPublicTelegramChannelPattern = regexp.MustCompile(`^@[A-Za-z][A-Za-z0-9_]{3,31}$`)
	adtyPublicTelegramChatIDPattern  = regexp.MustCompile(`^-100\d{5,}$`)
)

func adtyValidPublicTelegramChannel(channel string) bool {
	channel = strings.TrimSpace(channel)
	if channel == "" || strings.EqualFold(channel, adtyPrivateTelegramMarker) {
		return false
	}
	return adtyPublicTelegramChannelPattern.MatchString(channel) || adtyPublicTelegramChatIDPattern.MatchString(channel)
}

func queueAdtyPublicTelegramTx(tx *gorm.DB, channel, purpose, body, eventKey string) error {
	if !adtyTelegramNetworkEnabled() {
		return nil
	}
	channel, body = strings.TrimSpace(channel), strings.TrimSpace(body)
	if !adtyValidPublicTelegramChannel(channel) || utf8.RuneCountInString(channel) > 128 || body == "" || purpose != model.AdtyTelegramPurposeAdmin {
		return ErrAdtyTelegramInvalid
	}
	if adtyTelegramPrivateWords.MatchString(body) {
		return ErrAdtyTelegramPrivate
	}
	body = adtyEnsureTelegramBilingualFallback(redactAdtySecrets(body))
	if strings.TrimSpace(eventKey) == "" {
		// EventKey 必须把 channel 算进去：同一段文字发到两个频道是两条投递，
		// 只哈希 body 会让第二条被唯一索引当成重复丢掉。
		sum := sha256.Sum256([]byte(channel + "\n" + body))
		eventKey = "public:" + hex.EncodeToString(sum[:16])
	}
	rec := model.FromAdtyTelegramDelivery(model.AdtyTelegramDelivery{
		EventKey: eventKey,
		Purpose:  purpose, Body: body, Channel: channel,
		Status: model.AdtyTelegramDeliveryWait, Public: true,
	})
	return tx.Create(&rec).Error
}

func adtyAuthorizeTelegramEventAccess(row *model.AdtyTelegramDelivery, user *model.User) (bool, error) {
	if row == nil || user == nil {
		return false, nil
	}
	key := strings.TrimSpace(row.EventKey)
	if strings.HasPrefix(key, "ticket:") {
		parts := strings.Split(key, ":")
		if len(parts) < 2 {
			return false, nil
		}
		ticketID, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || ticketID <= 0 {
			return false, nil
		}
		var ticket model.AdtyTicket
		if err := model.DB.Where("id = ?", ticketID).Limit(1).Find(&ticket).Error; err != nil {
			return false, err
		}
		if ticket.Id == 0 {
			return false, nil
		}
		actor, err := loadAdtyTicketActor(user.Id)
		if err == ErrAdtyTicketForbidden || err == gorm.ErrRecordNotFound {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !actor.canRead(ticket) {
			return false, nil
		}
		if row.Purpose == model.AdtyTelegramPurposeAdmin {
			if !actor.canManage(ticket) {
				return false, nil
			}
		} else if !actor.canReadOwnTicket(ticket) && !(ticket.TeamShared && actor.TeamId == ticket.TeamId && actor.TeamRole == model.AdtyTeamRoleLeader && actor.Staff == nil && actor.User.StaffSiteId == 0) {
			return false, nil
		}
		if len(parts) >= 4 && parts[2] == "msg" {
			msgID, err := strconv.ParseInt(parts[3], 10, 64)
			if err != nil || msgID <= 0 {
				return false, nil
			}
			var msg model.AdtyTicketMessage
			if err := model.DB.Where("id = ? AND ticket_id = ? AND message_type <> ?", msgID, ticket.Id, model.AdtyTicketMsgTypeSystemEvent).Limit(1).Find(&msg).Error; err != nil {
				return false, err
			}
			if msg.Id == 0 {
				return false, nil
			}
			if row.Purpose == model.AdtyTelegramPurposeUser && msg.Visibility != model.AdtyTicketVisibilityPublic {
				return false, nil
			}
		}
		return true, nil
	}
	if strings.HasPrefix(key, "pub:") || strings.HasPrefix(key, "notification:") {
		parts := strings.Split(key, ":")
		if len(parts) < 2 {
			return false, nil
		}
		pubID, err := strconv.Atoi(parts[1])
		if err != nil || pubID <= 0 {
			return false, nil
		}
		var pub model.AdtyNotificationPublication
		if err := model.DB.Where("id = ?", pubID).Limit(1).Find(&pub).Error; err != nil {
			return false, err
		}
		if pub.Id == 0 {
			return false, nil
		}
		if pub.Status != "published" {
			return false, nil
		}
		return adtyUserCanReadPublicationWithErr(user, &pub)
	}
	return true, nil
}

const telegramAuthorizationUnavailable = "delivery authorization unavailable"

func authorizeAndResolveAdtyTelegramDelivery(row *model.AdtyTelegramDelivery) (token string, chat string, skipReason string, failReason string) {
	if !adtyValidTelegramPurpose(row.Purpose) {
		return "", "", "invalid purpose", ""
	}
	bot, botFound, err := model.GetAdtyTelegramBot(model.DB, row.Purpose)
	if err != nil {
		return "", "", "", telegramAuthorizationUnavailable
	}
	if !botFound || bot == nil || !bot.Enabled {
		return "", "", "bot disabled", ""
	}
	plainToken, err := model.OpenAdtyPurposeSecret("telegram:"+row.Purpose, bot.TokenCipher)
	if err != nil || strings.TrimSpace(plainToken) == "" {
		return "", "", "", "bot token unavailable"
	}
	if row.Public {
		channel := strings.TrimSpace(row.Channel)
		if channel == "" {
			return "", "", "", "channel missing"
		}
		if row.Purpose != model.AdtyTelegramPurposeAdmin || !adtyValidPublicTelegramChannel(channel) {
			return "", "", "invalid public channel", ""
		}
		if strings.HasPrefix(row.EventKey, "pub:") {
			parts := strings.Split(row.EventKey, ":")
			if len(parts) >= 2 {
				if pubID, err := strconv.Atoi(parts[1]); err == nil && pubID > 0 {
					var pub model.AdtyNotificationPublication
					if err := model.DB.Where("id = ?", pubID).Limit(1).Find(&pub).Error; err != nil {
						return "", "", "", telegramAuthorizationUnavailable
					}
					if pub.Id == 0 || pub.Status != "published" {
						return "", "", "publication withdrawn", ""
					}
					if pub.IssuerSiteId > 0 {
						return "", "", "subsite public channel unsupported", ""
					}
					if pub.Audience == "user" || pub.Audience == "team" {
						return "", "", "publication audience restricted", ""
					}
					if strings.TrimSpace(pub.TelegramChannel) != channel {
						return "", "", "publication channel changed", ""
					}
				}
			}
		}
		return plainToken, channel, "", ""
	}
	if row.BindingId <= 0 || row.UserId <= 0 {
		return "", "", "binding missing", ""
	}
	var binding model.AdtyTelegramBinding
	if err := model.DB.Where("id = ?", row.BindingId).Limit(1).Find(&binding).Error; err != nil {
		return "", "", "", telegramAuthorizationUnavailable
	}
	if binding.Id == 0 {
		return "", "", "binding not found", ""
	}
	if binding.Status != model.AdtyTelegramBindActive ||
		binding.UserId != row.UserId ||
		binding.Purpose != row.Purpose ||
		binding.SiteId != row.SiteId ||
		binding.BotIdentity == "" ||
		binding.BotIdentity != bot.IdentityHash ||
		binding.TelegramUserId <= 0 {
		return "", "", "binding inactive or mismatched", ""
	}
	var user model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "status", "role").Where("id = ?", row.UserId).Limit(1).Find(&user).Error; err != nil {
		return "", "", "", telegramAuthorizationUnavailable
	}
	if user.Id == 0 {
		return "", "", "user not found", ""
	}
	if user.Status != common.UserStatusEnabled {
		return "", "", "user disabled or site changed", ""
	}
	if row.Purpose == model.AdtyTelegramPurposeUser && user.StaffSiteId > 0 {
		return "", "", "staff cannot use user bot", ""
	}
	if user.SiteId != binding.SiteId || user.SiteId != row.SiteId {
		return "", "", "user disabled or site changed", ""
	}
	if open, err := adtyTelegramSiteAccess(model.DB, binding.SiteId); err != nil {
		return "", "", "", telegramAuthorizationUnavailable
	} else if !open {
		return "", "", "site not active", ""
	}
	if row.Purpose == model.AdtyTelegramPurposeAdmin {
		ok, err := adtyTelegramAdminAccess(model.DB, &user)
		if err != nil {
			return "", "", "", telegramAuthorizationUnavailable
		}
		if !ok {
			return "", "", "admin permission revoked", ""
		}
	}
	if ok, err := adtyAuthorizeTelegramEventAccess(row, &user); err != nil {
		return "", "", "", telegramAuthorizationUnavailable
	} else if !ok {
		return "", "", "business access revoked", ""
	}
	return plainToken, strconv.FormatInt(binding.TelegramUserId, 10), "", ""
}

const adtyTelegramChunkCursorPrefix = "chunk_sent:"

func adtyTelegramParseSentChunkCursor(lastError string) int {
	trimmed := strings.TrimSpace(lastError)
	if !strings.HasPrefix(trimmed, adtyTelegramChunkCursorPrefix) {
		return 0
	}
	rest := strings.TrimPrefix(trimmed, adtyTelegramChunkCursorPrefix)
	if idx := strings.IndexByte(rest, ';'); idx >= 0 {
		rest = rest[:idx]
	}
	n, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

const adtyTelegramOutboxRecoverInterval = 5 * time.Minute

var adtyTelegramOutboxLastRecoverUnix atomic.Int64

func maybeRecoverAdtyNotificationTelegramOutbox(now int64) {
	last := adtyTelegramOutboxLastRecoverUnix.Load()
	if last > 0 && now-last < int64(adtyTelegramOutboxRecoverInterval.Seconds()) {
		return
	}
	if adtyTelegramOutboxLastRecoverUnix.CompareAndSwap(last, now) {
		RecoverAdtyNotificationTelegramOutbox()
	}
}

func RetryAdtyTelegram() (int, error) {
	return RetryAdtyTelegramWithContext(context.Background())
}

func RetryAdtyTelegramWithContext(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	// S05-P1-05: Short-circuit without consuming or advancing attempts when no sender
	// is wired so valid queued messages are never marked dead while network delivery is off.
	if AdtyTelegramSender == nil {
		return 0, nil
	}
	maybeRecoverAdtyNotificationTelegramOutbox(time.Now().Unix())
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	now := time.Now().Unix()
	var rawRows []model.AdtyOutboxDelivery
	if err := model.DB.WithContext(ctx).
		Where("channel = ? AND status IN ? AND (next_retry_at = 0 OR next_retry_at <= ?)", model.AdtyOutboxChannelTelegram, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}, now).
		Order("id ASC").
		Limit(20).
		Find(&rawRows).Error; err != nil {
		return 0, err
	}
	n := 0
	for _, rawRow := range rawRows {
		row := rawRow.ToAdtyTelegramDelivery()
		if ctx.Err() != nil {
			break
		}
		// R6-032: Atomically claim a 120s lease before invoking the external Telegram API
		// so multi-replica retries never double-send the same delivery row.
		claimNow := time.Now().Unix()
		claim := model.DB.WithContext(ctx).Model(&model.AdtyOutboxDelivery{}).
			Where("id = ? AND channel = ? AND status = ? AND attempts = ? AND (next_retry_at = 0 OR next_retry_at <= ?)",
				row.Id, model.AdtyOutboxChannelTelegram, row.Status, row.Attempts, claimNow).
			Update("next_retry_at", claimNow+120)
		if claim.Error != nil {
			return n, claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}

		status := model.AdtyTelegramDeliveryFail
		last := "sender unavailable"
		if AdtyTelegramSender != nil {
			token, chat, skipReason, failReason := authorizeAndResolveAdtyTelegramDelivery(&row)
			switch {
			case skipReason != "":
				status = model.AdtyTelegramDeliverySkip
				last = skipReason
			case failReason != "":
				status = model.AdtyTelegramDeliveryFail
				last = failReason
			default:
				// S05-P2-06: Resume multi-chunk deliveries from the last sent chunk cursor
				// so partial failures never re-deliver already-sent leading chunks.
				startChunk := adtyTelegramParseSentChunkCursor(row.LastError)
				chunks := splitAdtyTelegramMessage(row.Body, adtyTelegramMaxMessageUnits)
				var sendErr error
				sentChunks := startChunk
				if len(chunks) <= 1 {
					sendErr = AdtyTelegramSender(token, chat, row.Body)
				} else {
					if startChunk > len(chunks) {
						startChunk = len(chunks)
						sentChunks = startChunk
					}
					for idx := startChunk; idx < len(chunks); idx++ {
						if ctx.Err() != nil {
							sendErr = ctx.Err()
							break
						}
						sendErr = AdtyTelegramSender(token, chat, chunks[idx])
						if sendErr != nil {
							break
						}
						sentChunks = idx + 1
					}
				}
				if sendErr == nil {
					status, last = model.AdtyTelegramDeliverySent, ""
				} else {
					baseErr := "private send failed"
					if row.Public {
						baseErr = "channel send failed"
					}
					if len(chunks) > 1 && sentChunks > 0 {
						last = fmt.Sprintf("%s%d; %s", adtyTelegramChunkCursorPrefix, sentChunks, baseErr)
					} else {
						last = baseErr
					}
				}
			}
		}
		attempts := row.Attempts + 1
		nextRetryAt := int64(0)
		if last == telegramAuthorizationUnavailable {
			attempts = row.Attempts
			nextRetryAt = time.Now().Unix() + 60
		} else if status != model.AdtyTelegramDeliverySent && status != model.AdtyTelegramDeliverySkip {
			if attempts >= 5 {
				status = model.AdtyTelegramDeliveryDead
			} else {
				shift := attempts - 1
				if shift < 0 {
					shift = 0
				}
				if shift > 4 {
					shift = 4
				}
				nextRetryAt = time.Now().Unix() + int64(60<<shift)
			}
		}
		upd := model.DB.WithContext(ctx).Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", row.Id, model.AdtyOutboxChannelTelegram)
		if status != model.AdtyTelegramDeliverySent {
			upd = upd.Where("status IN ?", []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail})
		}
		if err := upd.Updates(map[string]any{
			"status":        status,
			"attempts":      attempts,
			"last_error":    last,
			"next_retry_at": nextRetryAt,
		}).Error; err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func adtyTelegramRuneUnits(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}

func adtyTelegramTextUnits(text string) int {
	units := 0
	for _, r := range text {
		units += adtyTelegramRuneUnits(r)
	}
	return units
}

// splitAdtyTelegramMessage splits text into sequential chunks whose UTF-16 code unit
// count stays within maxUnits (safely below Telegram's 4096-character sendMessage limit),
// preferring paragraph breaks ("\n\n"), then line breaks ("\n"), and finally rune boundaries.
func splitAdtyTelegramMessage(text string, maxUnits int) []string {
	if text == "" {
		return nil
	}
	if maxUnits <= 0 {
		maxUnits = adtyTelegramMaxMessageUnits
	}
	if adtyTelegramTextUnits(text) <= maxUnits {
		return []string{text}
	}
	chunks := make([]string, 0, 2)
	rem := text
	for rem != "" {
		if adtyTelegramTextUnits(rem) <= maxUnits {
			if strings.TrimSpace(rem) != "" {
				chunks = append(chunks, rem)
			}
			break
		}
		limitByte := 0
		units := 0
		for limitByte < len(rem) {
			r, size := utf8.DecodeRuneInString(rem[limitByte:])
			u := adtyTelegramRuneUnits(r)
			if limitByte > 0 && units+u > maxUnits {
				break
			}
			units += u
			limitByte += size
		}
		if limitByte <= 0 || limitByte >= len(rem) {
			if strings.TrimSpace(rem) != "" {
				chunks = append(chunks, rem)
			}
			break
		}
		window := rem[:limitByte]
		rest := rem[limitByte:]
		var chunk string
		var next string

		switch {
		case strings.HasPrefix(rest, "\n\n") && strings.TrimSpace(window) != "":
			chunk = strings.TrimRight(window, "\n")
			next = strings.TrimLeft(rest[2:], "\n")
		case strings.HasSuffix(window, "\n") && strings.HasPrefix(rest, "\n") && strings.TrimSpace(window[:len(window)-1]) != "":
			chunk = strings.TrimRight(window[:len(window)-1], "\n")
			next = strings.TrimLeft(rest[1:], "\n")
		default:
			if pos := strings.LastIndex(window, "\n\n"); pos > 0 && strings.TrimSpace(window[:pos]) != "" {
				chunk = strings.TrimRight(window[:pos], "\n")
				next = strings.TrimLeft(rem[pos+2:], "\n")
			} else if strings.HasPrefix(rest, "\n") && strings.TrimSpace(window) != "" {
				chunk = window
				next = rest[1:]
			} else if pos := strings.LastIndex(window, "\n"); pos > 0 && strings.TrimSpace(window[:pos]) != "" {
				chunk = window[:pos]
				next = rem[pos+1:]
			} else {
				chunk = window
				next = rest
			}
		}

		if strings.TrimSpace(chunk) != "" {
			chunks = append(chunks, chunk)
		}
		rem = next
	}
	if len(chunks) == 0 {
		return []string{text}
	}
	return chunks
}

// adtyTelegramSendMessageHTTP 发一条消息到 chat（`@name` 或数字 id）。
// 只在 ADTY_TELEGRAM_ALLOW_NETWORK=1 时被装上，测试里永远是 nil。
// 超过 Telegram 4096 字符安全边界时自动按段落、换行或 rune 边界拆分为多段顺序发送。
func adtyTelegramSendMessageHTTP(token, chat, text string) error {
	chunks := splitAdtyTelegramMessage(text, adtyTelegramMaxMessageUnits)
	if len(chunks) == 0 {
		return adtyTelegramSendSingleMessageHTTP(token, chat, text)
	}
	for _, chunk := range chunks {
		if err := adtyTelegramSendSingleMessageHTTP(token, chat, chunk); err != nil {
			return err
		}
	}
	return nil
}

func adtyTelegramSendSingleMessageHTTP(token, chat, text string) error {
	return adtyTelegramSendSingleMessageHTTPWithContext(context.Background(), token, chat, text)
}

func adtyTelegramSendSingleMessageHTTPWithContext(ctx context.Context, token, chat, text string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	payload := url.Values{}
	payload.Set("chat_id", chat)
	payload.Set("text", text)
	payload.Set("disable_web_page_preview", "true")
	endpoint := adtyTelegramAPIBase + "/bot" + token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(payload.Encode()))
	if err != nil {
		return common.NewMessage("Telegram send failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := adtyTelegramHTTP.Do(req)
	if err != nil {
		// R2-026: Never return raw *url.Error which embeds /bot<TOKEN>/sendMessage.
		return common.NewMessage("Telegram send failed")
	}
	defer response.Body.Close()
	var body struct {
		Ok          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if response.StatusCode != http.StatusOK {
		return common.NewMessage("Telegram API returned HTTP {{status}}", map[string]any{"status": response.StatusCode})
	}
	if err := common.DecodeJson(io.LimitReader(response.Body, 1<<20), &body); err != nil {
		return common.NewMessage("Invalid Telegram API response")
	}
	if !body.Ok {
		if strings.TrimSpace(body.Description) != "" {
			return common.NewMessage("Telegram sendMessage rejected: {{error}}", map[string]any{"error": body.Description})
		}
		return common.NewMessage("Telegram send failed")
	}
	return nil
}

// startAdtyTelegramDeliveryTask schedules periodic Telegram outbox retries on
// the unified ADTY ticker scheduler (S05-P3-01).
var adtyTelegramDeliveryRunning atomic.Bool

func adtyTelegramNetworkEnabled() bool {
	return os.Getenv("ADTY_TELEGRAM_ALLOW_NETWORK") == "1" || AdtyTelegramSender != nil
}

func startAdtyTelegramDeliveryTask() {
	// GAP-P2-03: Do not start an idle retry worker goroutine when Telegram
	// network delivery is disabled (ADTY_TELEGRAM_ALLOW_NETWORK != "1").
	if !adtyTelegramNetworkEnabled() {
		if adtyTelegramHasConfiguredBots() {
			common.SysError(common.LogText(
				"telegram delivery is disabled but a bot is configured: ADTY_TELEGRAM_ALLOW_NETWORK is not \"1\"; queued deliveries will stay pending until network delivery is enabled"))
		}
		return
	}
	if !adtyTelegramDeliveryRunning.CompareAndSwap(false, true) {
		return
	}
	ctx := adtyBackgroundContext()
	GoAdtySafe("telegram_delivery_guard", func() {
		<-ctx.Done()
		adtyTelegramDeliveryRunning.Store(false)
	})
	runAdtyTickerTaskWithOptions("telegram_delivery", 0, time.Minute, false, func(tickCtx context.Context) {
		if AdtyTelegramSender == nil {
			return
		}
		if _, err := RetryAdtyTelegramWithContext(tickCtx); err != nil && tickCtx.Err() == nil {
			common.SysError(common.LogText("telegram delivery task: %s", err.Error()))
		}
	})
}
