package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func StartAdtyTelegramBind(userId int, purpose string) (string, string, int64, error) {
	if !adtyValidTelegramPurpose(purpose) {
		return "", "", 0, ErrAdtyTelegramInvalid
	}
	var user model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "status", "role").First(&user, userId).Error; err != nil {
		return "", "", 0, err
	}
	if user.Status != common.UserStatusEnabled {
		return "", "", 0, ErrAdtyTelegramForbidden
	}
	if user.StaffSiteId > 0 && purpose != model.AdtyTelegramPurposeAdmin {
		return "", "", 0, ErrAdtyTelegramForbidden
	}
	siteForAccess := user.SiteId
	if user.StaffSiteId > 0 {
		siteForAccess = user.StaffSiteId
	}
	if siteOpen, err := adtyTelegramSiteAccess(model.DB, siteForAccess); err != nil {
		return "", "", 0, err
	} else if !siteOpen {
		return "", "", 0, ErrAdtyTelegramForbidden
	}
	if purpose == model.AdtyTelegramPurposeAdmin {
		if adminOK, err := adtyTelegramAdminAccess(model.DB, &user); err != nil {
			return "", "", 0, err
		} else if !adminOK {
			return "", "", 0, ErrAdtyTelegramForbidden
		}
	}
	var bot model.AdtyTelegramBot
	if err := model.DB.Where("purpose = ? AND enabled = ?", purpose, true).Limit(1).Find(&bot).Error; err != nil {
		return "", "", 0, err
	}
	if bot.Id == 0 {
		return "", "", 0, ErrAdtyTelegramInvalid
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", "", 0, err
	}
	code := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(code))
	now := time.Now().Unix()
	expires := now + int64((15 * time.Minute).Seconds())
	row := model.AdtyTelegramChallenge{
		UserId: user.Id, SiteId: user.SiteId, Purpose: purpose,
		CodeHash: hex.EncodeToString(sum[:]), BotIdentity: bot.IdentityHash, ExpiresAt: expires,
	}
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		// R8-20: Expire prior unused challenges for the same (user_id, purpose)
		// so repeated bind starts cannot accumulate unbounded active rows.
		if err := tx.Model(&model.AdtyTelegramChallenge{}).
			Where("user_id = ? AND purpose = ? AND used_at = 0 AND expires_at > ?", user.Id, purpose, now).
			Update("expires_at", now).Error; err != nil {
			return err
		}
		return tx.Create(&row).Error
	}); err != nil {
		return "", "", 0, err
	}
	return code, bot.Username, expires, nil
}

func ConfirmAdtyTelegramBind(userId int, purpose, code string, telegramUserId int64) (*model.AdtyTelegramBinding, error) {
	if !adtyValidTelegramPurpose(purpose) {
		return nil, ErrAdtyTelegramInvalid
	}
	code = strings.TrimSpace(code)
	if telegramUserId <= 0 || len(code) < 16 {
		return nil, ErrAdtyTelegramInvalid
	}
	sum := sha256.Sum256([]byte(code))
	var binding *model.AdtyTelegramBinding
	var boundSiteID int
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := model.AdtyLockForUpdate(tx).First(&user, userId).Error; err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled {
			return ErrAdtyTelegramForbidden
		}
		if user.StaffSiteId > 0 && purpose != model.AdtyTelegramPurposeAdmin {
			return ErrAdtyTelegramForbidden
		}
		siteForAccess := user.SiteId
		if user.StaffSiteId > 0 {
			siteForAccess = user.StaffSiteId
		}
		boundSiteID = siteForAccess
		if siteOpen, err := adtyTelegramSiteAccess(tx, siteForAccess); err != nil {
			return err
		} else if !siteOpen {
			return ErrAdtyTelegramForbidden
		}
		if purpose == model.AdtyTelegramPurposeAdmin {
			if adminOK, err := adtyTelegramAdminAccess(tx, &user); err != nil {
				return err
			} else if !adminOK {
				return ErrAdtyTelegramForbidden
			}
		}
		var challenge model.AdtyTelegramChallenge
		lookup := model.AdtyLockForUpdate(tx).Where("code_hash = ?", hex.EncodeToString(sum[:])).Limit(1).Find(&challenge)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || challenge.UsedAt != 0 || challenge.ExpiresAt < time.Now().Unix() || challenge.SeenAt == 0 {
			return ErrAdtyTelegramInvalid
		}
		if challenge.UserId != user.Id || challenge.SiteId != user.SiteId || challenge.Purpose != purpose || challenge.TelegramUserId != telegramUserId {
			return ErrAdtyTelegramForbidden
		}
		var bot model.AdtyTelegramBot
		if err := tx.Where("purpose = ? AND enabled = ?", purpose, true).Limit(1).Find(&bot).Error; err != nil {
			return err
		}
		if bot.Id == 0 || bot.IdentityHash != challenge.BotIdentity {
			return ErrAdtyTelegramInvalid
		}
		row := model.AdtyTelegramBinding{
			UserId: user.Id, Purpose: purpose, SiteId: user.SiteId,
			TelegramUserId: telegramUserId, BotIdentity: challenge.BotIdentity, Status: model.AdtyTelegramBindActive,
		}
		var existing model.AdtyTelegramBinding
		found := model.AdtyLockForUpdate(tx).Where("user_id = ? AND purpose = ?", user.Id, purpose).Limit(1).Find(&existing)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			binding = &row
		} else if existing.TelegramUserId != telegramUserId || existing.SiteId != user.SiteId || existing.BotIdentity != challenge.BotIdentity {
			// Prevent already-queued deliveries bound to the previous Telegram identity
			// from being rerouted to the newly bound Telegram account.
			if err := tx.Model(&model.AdtyTelegramDelivery{}).
				Where("binding_id = ? AND status IN ?", existing.Id, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}).
				Updates(map[string]any{
					"status":     model.AdtyTelegramDeliverySkip,
					"last_error": "binding replaced",
				}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&existing).Error; err != nil {
				return err
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			binding = &row
		} else {
			existing.SiteId = user.SiteId
			existing.TelegramUserId = telegramUserId
			existing.BotIdentity = challenge.BotIdentity
			existing.Status = model.AdtyTelegramBindActive
			if err := tx.Save(&existing).Error; err != nil {
				return err
			}
			binding = &existing
		}
		return tx.Model(&challenge).Update("used_at", time.Now().Unix()).Error
	})
	if err == nil && binding != nil {
		siteName := adtyTelegramSiteDisplayName(boundSiteID)
		if _, body, renderErr := RenderAdtyBilingualNotice("telegram_bind_confirm", nil, siteName); renderErr == nil && strings.TrimSpace(body) != "" {
			_ = QueueAdtyTelegramNotice(userId, purpose, body, fmt.Sprintf("tg-bind:%d:%s:%d", userId, purpose, time.Now().UnixNano()))
		}
	}
	return binding, err
}

func GetAdtyTelegramBind(userId int, purpose string) (*AdtyTelegramBindView, error) {
	if !adtyValidTelegramPurpose(purpose) {
		return nil, ErrAdtyTelegramInvalid
	}
	var u model.User
	if userId > 0 && model.DB != nil {
		if err := model.DB.Select("id", "site_id", "staff_site_id").Where("id = ?", userId).Limit(1).Find(&u).Error; err != nil {
			return nil, err
		}
		if u.StaffSiteId > 0 && purpose != model.AdtyTelegramPurposeAdmin {
			return nil, ErrAdtyTelegramForbidden
		}
	}
	view := &AdtyTelegramBindView{Status: "unbound", Purpose: purpose}
	var row model.AdtyTelegramBinding
	lookup := model.DB.Where("user_id = ? AND purpose = ?", userId, purpose).Limit(1).Find(&row)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return view, nil
	}
	view.Status = row.Status
	// R14-031: If the user's current site or active bot identity no longer matches
	// the binding, report needs_reconfirm so the UI exposes the rebind entry point.
	if row.Status == model.AdtyTelegramBindActive {
		if u.Id > 0 && row.SiteId != u.SiteId {
			view.Status = model.AdtyTelegramBindConfirm
		} else {
			var bot model.AdtyTelegramBot
			if err := model.DB.Where("purpose = ? AND enabled = ?", purpose, true).Limit(1).Find(&bot).Error; err == nil && bot.Id != 0 && bot.IdentityHash != row.BotIdentity {
				view.Status = model.AdtyTelegramBindConfirm
			}
		}
	}
	if row.Status != "revoked" {
		view.TelegramUserId = row.TelegramUserId
	}
	return view, nil
}

// RevokeAdtyTelegramBind serializes with confirmation on the same user row.
func RevokeAdtyTelegramBind(userID int, purpose string, audit *model.AuditLog) error {
	if userID <= 0 || !adtyValidTelegramPurpose(purpose) || audit == nil {
		return ErrAdtyTelegramInvalid
	}
	var (
		wasActive          bool
		prevTelegramUserID int64
		prevBotIdentity    string
		prevSiteID         int
	)
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := model.AdtyLockForUpdate(tx).First(&user, userID).Error; err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled {
			return ErrAdtyTelegramForbidden
		}
		if user.StaffSiteId > 0 && purpose != model.AdtyTelegramPurposeAdmin {
			return ErrAdtyTelegramForbidden
		}
		prevSiteID = user.SiteId
		if user.StaffSiteId > 0 {
			prevSiteID = user.StaffSiteId
		}
		var row model.AdtyTelegramBinding
		before := map[string]any{"purpose": purpose, "status": "unbound"}
		hasBindingTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramBinding{})
		if err != nil {
			return err
		}
		if hasBindingTable {
			found := model.AdtyLockForUpdate(tx).Where("user_id = ? AND purpose = ?", userID, purpose).Limit(1).Find(&row)
			if found.Error != nil {
				return found.Error
			}
			if found.RowsAffected > 0 {
				before["status"] = row.Status
				if row.Status == model.AdtyTelegramBindActive && row.TelegramUserId > 0 {
					wasActive = true
					prevTelegramUserID = row.TelegramUserId
					prevBotIdentity = row.BotIdentity
				}
				if err := tx.Model(&row).Update("status", "revoked").Error; err != nil {
					return err
				}
			}
		}
		hasChallengeTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramChallenge{})
		if err != nil {
			return err
		}
		if hasChallengeTable {
			if err := tx.Model(&model.AdtyTelegramChallenge{}).Where("user_id = ? AND purpose = ? AND used_at = 0", userID, purpose).Update("used_at", time.Now().Unix()).Error; err != nil {
				return err
			}
		}
		hasDeliveryTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramDelivery{})
		if err != nil {
			return err
		}
		if hasDeliveryTable {
			if err := tx.Model(&model.AdtyTelegramDelivery{}).Where("user_id = ? AND purpose = ? AND public = ? AND status IN ?", userID, purpose, false, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}).Updates(map[string]any{"status": model.AdtyTelegramDeliverySkip, "last_error": "binding revoked"}).Error; err != nil {
				return err
			}
		}
		if purpose == model.AdtyTelegramPurposeUser && strings.TrimSpace(user.TelegramId) != "" {
			if before["status"] == "unbound" {
				before["status"] = model.AdtyTelegramBindActive
			}
			if !wasActive {
				if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(user.TelegramId), 10, 64); parseErr == nil && parsed > 0 {
					wasActive = true
					prevTelegramUserID = parsed
				}
			}
			if err := tx.Model(&model.User{}).Where("id = ?", userID).Update("telegram_id", "").Error; err != nil {
				return err
			}
		}
		audit.SiteId = model.OfficialAuditSiteIDPointer(row.SiteId)
		audit.ObjectType, audit.ObjectId = "telegram_binding", strconv.FormatInt(row.Id, 10)
		audit.BeforeValue = common.GetJsonString(before)
		audit.AfterValue = common.GetJsonString(map[string]any{"purpose": purpose, "status": "revoked"})
		return model.AppendAuditIntentTx(tx, *audit)
	})
	if err == nil && audit.EventId != "" {
		deliverAdtyCommittedAudit(*audit)
	}
	if err == nil && wasActive && prevTelegramUserID > 0 && AdtyTelegramSender != nil && model.DB != nil {
		hasBotTable, botTableErr := model.AdtyTableExists(model.DB, &model.AdtyTelegramBot{})
		if botTableErr != nil {
			common.SysError(common.LogText("check telegram bot table for unbind notice failed: %s", botTableErr.Error()))
		} else if hasBotTable {
			var bot model.AdtyTelegramBot
			botLookup := model.DB.Where("purpose = ? AND enabled = ?", purpose, true).Limit(1).Find(&bot)
			if botLookup.Error != nil {
				common.SysError(common.LogText("load telegram bot for unbind notice failed: %s", botLookup.Error.Error()))
			} else if botLookup.RowsAffected > 0 &&
				(prevBotIdentity == "" || bot.IdentityHash == prevBotIdentity) {
				if token := mustOpenTelegramToken(bot); token != "" {
					siteName := adtyTelegramSiteDisplayName(prevSiteID)
					if _, body, renderErr := RenderAdtyBilingualNotice("telegram_unbind_confirm", nil, siteName); renderErr == nil && strings.TrimSpace(body) != "" {
						sender := AdtyTelegramSender
						chat := strconv.FormatInt(prevTelegramUserID, 10)
						GoAdtySafe("telegram_unbind_notice", func() {
							_ = sender(token, chat, body)
						})
					}
				}
			}
		}
	}
	return err
}

// RevokeAllAdtyTelegramBindings revokes all Telegram bindings for a user when
// an administrator clears the user's Telegram binding.
func RevokeAllAdtyTelegramBindings(userID int) error {
	if model.DB == nil || userID <= 0 {
		return nil
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := model.AdtyLockForUpdate(tx).First(&user, userID).Error; err != nil {
			return err
		}
		hasBindingTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramBinding{})
		if err != nil {
			return err
		}
		if hasBindingTable {
			if err := tx.Model(&model.AdtyTelegramBinding{}).
				Where("user_id = ? AND status <> ?", userID, "revoked").
				Update("status", "revoked").Error; err != nil {
				return err
			}
		}
		hasChallengeTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramChallenge{})
		if err != nil {
			return err
		}
		if hasChallengeTable {
			if err := tx.Model(&model.AdtyTelegramChallenge{}).
				Where("user_id = ? AND used_at = 0", userID).
				Update("used_at", time.Now().Unix()).Error; err != nil {
				return err
			}
		}
		hasDeliveryTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramDelivery{})
		if err != nil {
			return err
		}
		if hasDeliveryTable {
			if err := tx.Model(&model.AdtyTelegramDelivery{}).
				Where("user_id = ? AND public = ? AND status IN ?", userID, false, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}).
				Updates(map[string]any{"status": model.AdtyTelegramDeliverySkip, "last_error": "binding revoked"}).Error; err != nil {
				return err
			}
		}
		if strings.TrimSpace(user.TelegramId) != "" {
			if err := tx.Model(&model.User{}).Where("id = ?", userID).Update("telegram_id", "").Error; err != nil {
				return err
			}
		}
		return nil
	})
}
