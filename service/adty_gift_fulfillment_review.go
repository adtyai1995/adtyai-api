package service

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"gorm.io/gorm"
)

const (
	adtyExpireReleaseBufferSeconds        int64 = 60
	adtyEpayZeroGiftConfirmTimeoutSeconds int64 = 30 * 60
	adtyRemoteUnpaidConfirmMaxAgeSeconds  int64 = 24 * 60 * 60
)

func adtyOrderHasSiteGiftReserve(ext *model.AdtyTopupOrder) bool {
	return ext != nil && (ext.GiftReserveEarning.IsPositive() || ext.GiftReserveMargin.IsPositive())
}

func adtyOrderRequiresRemoteUnpaidConfirmAt(tx *gorm.DB, ext *model.AdtyTopupOrder, now int64) (bool, error) {
	if ext == nil || tx == nil {
		return false, nil
	}
	switch ext.Provider {
	case model.PaymentProviderAdtyBEpusdt:
		if strings.TrimSpace(ext.GatewayTradeId) == "" || strings.TrimSpace(ext.PayAddress) == "" {
			return false, nil
		}
		checkout, err := url.Parse(strings.TrimSpace(ext.PayURL))
		if err != nil || checkout.Scheme != "https" || checkout.Host == "" || checkout.User != nil {
			return false, nil
		}
		endpoint, err := url.Parse(strings.TrimSpace(setting.GetBEpusdtSetting().BaseURL))
		if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return false, nil
		}
		return strings.EqualFold(checkout.Host, endpoint.Host) && AdtyBEpusdtGatewayMatchesCurrent(ext), nil
	case model.PaymentProviderAdtyEpay:
		if ext.ChannelId <= 0 {
			return false, nil
		}
		var channel model.AdtyEpayChannel
		if err := tx.Where("id = ?", ext.ChannelId).Limit(1).Find(&channel).Error; err != nil {
			return false, err
		}
		if channel.Id == 0 || channel.Status == model.AdtyEpayStatusRevoked || channel.Status == model.AdtyEpayStatusDisabled || !model.AdtyEpayOrderMatchesChannelMerchantGateway(ext, &channel) {
			return false, nil
		}
		endpoint, err := url.Parse(strings.TrimSpace(channel.GatewayURL))
		if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil {
			return false, nil
		}
		if channel.MerchantId == "" || !channel.HasCredentials() {
			return false, nil
		}
		if !adtyOrderHasSiteGiftReserve(ext) {
			if channel.Status == model.AdtyEpayStatusMaintenance {
				return false, nil
			}
			if ext.ExpireAt > 0 && now >= ext.ExpireAt+adtyEpayZeroGiftConfirmTimeoutSeconds {
				return false, nil
			}
		}
		return true, nil
	default:
		return false, nil
	}
}

// confirmTopUpUnpaidBeforeExpireTx enforces the post-expiry buffer and remote
// unpaid confirmation before ExpireAdtyTopUps releases site gift guarantees (ISS-R1-0010).
func confirmTopUpUnpaidBeforeExpireTx(tx *gorm.DB, _ *model.TopUp, ext *model.AdtyTopupOrder, now int64) (bool, error) {
	if ext == nil || ext.ExpireAt <= 0 {
		return true, nil
	}
	if now < ext.ExpireAt+adtyExpireReleaseBufferSeconds {
		return false, nil
	}
	requiresRemote, err := adtyOrderRequiresRemoteUnpaidConfirmAt(tx, ext, now)
	if err != nil {
		return false, err
	}
	if !requiresRemote {
		return true, nil
	}
	// Under R-41 #1, post-expiry late callbacks or conflicting recovery queries
	// are permanently barred from auto-credit and queued in PaymentOrphanEvent for
	// manual reconciliation. Check this BEFORE stale query confirming/paid states so
	// an order that moved from confirming -> post-expiry callback orphan still
	// expires and releases site gift guarantees instead of locking forever.
	hasOrphanTable, err := model.AdtyTableExists(tx, &model.PaymentOrphanEvent{})
	if err != nil {
		return false, err
	}
	if hasOrphanTable {
		var orphanCount int64
		if err := tx.Model(&model.PaymentOrphanEvent{}).
			Where("reference_id = ? AND provider = ? AND event_type IN ? AND event_id NOT LIKE ? AND status <> ?",
				ext.TradeNo, ext.Provider, []string{"payment_callback", "payment_query"}, "reversal:%", model.PaymentOrphanStatusDismissed).
			Count(&orphanCount).Error; err != nil {
			return false, err
		}
		if orphanCount > 0 {
			return true, nil
		}
	}
	var latest model.AdtyOrderPaymentEvent
	err = tx.Where("trade_no = ? AND source = ?", ext.TradeNo, model.AdtyPaymentSourceQuery).
		Order("id desc").Limit(1).Find(&latest).Error
	if err != nil {
		return false, err
	}
	if latest.Id > 0 && (latest.Outcome == "confirming" || latest.Outcome == "paid") {
		// Active on-chain confirmation or detected payment (with no orphan yet)
		// must never be expired/released even past the remote-failure max-age cap.
		return false, nil
	}
	if latest.Id > 0 && latest.Outcome == "unpaid" && latest.CreatedAt >= ext.ExpireAt {
		return true, nil
	}
	// Bounded max-age cap so orders on persistently dead/unqueryable remote
	// gateways do not remain trapped in pending forever.
	if now >= ext.ExpireAt+adtyRemoteUnpaidConfirmMaxAgeSeconds {
		return true, nil
	}
	return false, nil
}

// ListAdtyGiftFulfillments returns gift fulfillment records for Root finance review (R2-039).
func ListAdtyGiftFulfillments(status string, siteID int, pageInfo *common.PageInfo) ([]model.AdtyGiftFulfillment, int64, error) {
	if model.DB == nil {
		return nil, 0, common.NewMessage("Database is unavailable")
	}
	hasGiftTable, err := model.AdtyTableExists(model.DB, &model.AdtyGiftFulfillment{})
	if err != nil {
		return nil, 0, err
	}
	if !hasGiftTable {
		return []model.AdtyGiftFulfillment{}, 0, nil
	}
	q := model.DB.Model(&model.AdtyGiftFulfillment{})
	status = strings.TrimSpace(status)
	if status != "" && status != "all" {
		switch status {
		case model.AdtyGiftFulfillmentPendingReview, model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentFulfilled, model.AdtyGiftFulfillmentCanceled:
			q = q.Where("status = ?", status)
		default:
			return nil, 0, common.NewMessage("Invalid parameters")
		}
	}
	if siteID > 0 {
		q = q.Where("site_id = ?", siteID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.AdtyGiftFulfillment
	if pageInfo == nil {
		pageInfo = &common.PageInfo{Page: 1, PageSize: 20}
	}
	if err := q.Order("id DESC").Offset(pageInfo.GetStartIdx()).Limit(pageInfo.PageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func ReviewAdtyGiftFulfillmentWithAudit(id int64, action, note string, operatorID int) (*model.AdtyGiftFulfillment, bool, string, error) {
	if model.DB == nil || id <= 0 || operatorID <= 0 {
		return nil, false, "", common.NewMessage("Invalid parameters")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	note = strings.TrimSpace(note)
	if action != "approve" && action != "reject" {
		return nil, false, "", common.NewMessage("Invalid parameters")
	}
	if action == "reject" && note == "" {
		return nil, false, "", common.NewMessage("Please enter a review reason")
	}
	var row model.AdtyGiftFulfillment
	var beforeStatus string
	var auditEntry *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// R3-003: Pre-read IDs unlocked, then lock in canonical order:
		// AdtySite -> AdtyTopupOrder -> AdtyGiftFulfillment.
		var peek model.AdtyGiftFulfillment
		if err := tx.Select("id", "site_id", "trade_no").First(&peek, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Order not found")
			}
			return err
		}
		if peek.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", peek.SiteId).Limit(1).Find(&site).Error; err != nil {
				return err
			}
		}
		var ext model.AdtyTopupOrder
		if err := model.AdtyLockForUpdate(tx).Where("trade_no = ?", peek.TradeNo).Limit(1).Find(&ext).Error; err != nil {
			return err
		}
		if err := model.AdtyLockForUpdate(tx).First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Order not found")
			}
			return err
		}
		if row.Status != model.AdtyGiftFulfillmentPendingReview {
			return common.NewMessage("Only pending review records can be reviewed")
		}
		if action == "approve" {
			hasActiveRefund, err := model.HasActiveManualRefundOccupancyTx(tx, row.TradeNo)
			if err != nil {
				return err
			}
			if hasActiveRefund {
				return common.NewMessage("Complete or terminate the active refund before approving this gift")
			}
		}
		beforeStatus = row.Status
		nextStatus := model.AdtyGiftFulfillmentPending
		nextReason := "approved by root review"
		if note != "" {
			nextReason = note
		}
		if action == "reject" {
			nextStatus = model.AdtyGiftFulfillmentCanceled
		}
		history := adtyGiftFulfillmentHistory(row.History, map[string]any{
			"at":          time.Now().Unix(),
			"action":      "review_" + action,
			"operator_id": operatorID,
			"status":      nextStatus,
			"reason":      nextReason,
		})
		if err := tx.Model(&row).Updates(map[string]any{
			"status":  nextStatus,
			"reason":  nextReason,
			"history": history,
		}).Error; err != nil {
			return err
		}
		row.Status = nextStatus
		row.Reason = nextReason
		row.History = history
		if err := tx.Model(&model.AdtyTopupOrder{}).
			Where("trade_no = ?", row.TradeNo).
			Update("gift_fulfillment_status", nextStatus).Error; err != nil {
			return err
		}
		var auditErr error
		auditEntry, auditErr = appendAdtyGiftOfficialAuditWithParamsTx(tx, operatorID, row.SiteId, row.TradeNo, "adty.gift.fulfillment.review", note,
			map[string]any{"trade_no": row.TradeNo, "action": action},
			map[string]any{"id": row.Id, "status": beforeStatus},
			map[string]any{"id": row.Id, "trade_no": row.TradeNo, "action": action, "status": row.Status})
		return auditErr
	})
	if err != nil {
		return nil, false, "", err
	}
	eventID := ""
	if auditEntry != nil {
		eventID = auditEntry.EventId
		deliverAdtyCommittedAudit(*auditEntry)
	}
	fulfilled := false
	if action == "approve" {
		done, fErr := fulfillPendingAdtyGiftFulfillment(row.TradeNo)
		if fErr != nil && !errors.Is(fErr, errGiftGuaranteeShort) && !errors.Is(fErr, ErrAdtySiteWalletInsufficient) {
			common.SysLog(common.LogText("gift fulfillment: post-approve fulfill %s: %s", row.TradeNo, fErr.Error()))
		}
		fulfilled = done
		var refreshed model.AdtyGiftFulfillment
		if err := model.DB.First(&refreshed, row.Id).Error; err == nil {
			row = refreshed
		}
	}
	return &row, fulfilled, eventID, nil
}
