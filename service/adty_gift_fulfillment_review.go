package service

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	adtyExpireReleaseBufferSeconds        int64 = 60
	adtyEpayZeroGiftConfirmTimeoutSeconds int64 = 30 * 60
	adtyRemoteUnpaidConfirmMaxAgeSeconds  int64 = 24 * 60 * 60
)

func adtyOrderHasSiteGiftReserve(ext *model.PaymentOrder) bool {
	return ext != nil && (ext.GiftReserveEarning.IsPositive() || ext.GiftReserveMargin.IsPositive())
}

func adtyBEpusdtOrderHasRemotePayment(ext *model.PaymentOrder) bool {
	return ext != nil && ext.Provider == model.PaymentProviderAdtyBEpusdt &&
		(strings.TrimSpace(ext.GatewayTradeId) != "" || strings.TrimSpace(ext.PayAddress) != "")
}

func adtyOrderRequiresRemoteUnpaidConfirmAt(tx *gorm.DB, ext *model.PaymentOrder, now int64) (bool, error) {
	if ext == nil || tx == nil {
		return false, nil
	}
	switch ext.Provider {
	case model.PaymentProviderAdtyBEpusdt:
		_, ok := adtyBEpusdtQueryableEndpoint(ext)
		return ok, nil
	case model.PaymentProviderAdtyEpay:
		if ext.ChannelId <= 0 {
			return false, nil
		}
		var channel model.AdtyEpayChannel
		if err := tx.Where("id = ?", ext.ChannelId).Limit(1).Find(&channel).Error; err != nil {
			return false, err
		}
		// Keep remote unpaid verification required for disabled/maintenance Epay
		// channels whose credentials and identity still match the order. Only
		// deleted, revoked, mismatched/re-keyed, or unqueryable channels fall
		// through to manual_review orphan queuing.
		if channel.Id == 0 || channel.Status == model.AdtyEpayStatusRevoked || !model.AdtyEpayOrderMatchesChannelMerchantGateway(ext, &channel) {
			return false, nil
		}
		if channel.ConfigVersion > 0 && ext.ChannelConfigVersion != channel.ConfigVersion {
			return false, nil
		}
		if adtyEpayChannelQueryError(&channel) != nil {
			return false, nil
		}
		return true, nil
	default:
		return false, nil
	}
}

func ensureUnconfirmableExpireOrphanTx(tx *gorm.DB, ext *model.PaymentOrder, reason string) (bool, error) {
	if tx == nil || ext == nil {
		return false, nil
	}
	hasOrphanTable, err := model.AdtyTableExists(tx, &model.PaymentOrphanEvent{})
	if err != nil {
		return false, err
	}
	if !hasOrphanTable {
		return false, nil
	}
	var existingList []model.PaymentOrphanEvent
	if err := tx.Where("reference_id = ? AND provider = ? AND event_type = ?", ext.TradeNo, ext.Provider, "channel_deleted_unknown").
		Order("id DESC").Find(&existingList).Error; err != nil {
		return false, err
	}
	if len(existingList) > 0 {
		for i := range existingList {
			if existingList[i].Status != model.PaymentOrphanStatusDismissed && existingList[i].Status != model.PaymentOrphanStatusNeverCredited {
				return false, nil
			}
		}
		return true, nil
	}
	for _, eid := range []string{"unconfirmable-expire:" + ext.TradeNo, "epay-channel-unavailable:" + ext.TradeNo, "gateway-unavailable:" + ext.TradeNo, "epay-status:" + ext.TradeNo} {
		var existing model.PaymentOrphanEvent
		res := tx.Where("event_id = ?", eid).Limit(1).Find(&existing)
		if res.Error != nil {
			return false, res.Error
		}
		if res.RowsAffected > 0 {
			if existing.Status == model.PaymentOrphanStatusDismissed || existing.Status == model.PaymentOrphanStatusNeverCredited {
				return true, nil
			}
			return false, nil
		}
	}
	now := common.GetTimestamp()
	event := &model.PaymentOrphanEvent{
		Provider:    ext.Provider,
		EventID:     "unconfirmable-expire:" + ext.TradeNo,
		EventType:   "channel_deleted_unknown",
		ReferenceID: ext.TradeNo,
		SessionID:   strings.TrimSpace(ext.GatewayTradeId),
		Reason:      reason,
		Error:       reason,
		Status:      model.PaymentOrphanStatusPendingReview,
		CreateTime:  now,
		UpdateTime:  now,
	}
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(event).Error; err != nil {
		return false, err
	}
	return false, nil
}

// confirmTopUpUnpaidBeforeExpireTx enforces the post-expiry buffer and remote
// unpaid confirmation before ExpireAdtyTopUps releases site gift guarantees (ISS-R1-0010).
func confirmTopUpUnpaidBeforeExpireTx(tx *gorm.DB, ext *model.PaymentOrder, now int64) (bool, error) {
	if ext == nil || ext.ExpireAt <= 0 {
		return true, nil
	}
	if now < ext.ExpireAt+adtyExpireReleaseBufferSeconds {
		return false, nil
	}
	hasOrphanTable, err := model.AdtyTableExists(tx, &model.PaymentOrphanEvent{})
	if err != nil {
		return false, err
	}
	if hasOrphanTable {
		var pending int64
		err := tx.Model(&model.PaymentOrphanEvent{}).
			Where("reference_id = ? AND provider = ? AND event_type IN ? AND status = ? AND event_id NOT LIKE ?",
				ext.TradeNo, ext.Provider, []string{"payment_callback", "payment_query"}, model.PaymentOrphanStatusPendingReview, "reversal:%").
			Count(&pending).Error
		if err != nil || pending > 0 {
			return false, err
		}
		// Any open channel_deleted_unknown manual-review orphan (including a BEpusdt
		// checkout writeback failure whose gateway_trade_id was never persisted on the
		// order row) MUST block auto-expiry until Root resolves it as dismissed/never_credited.
		var openUnknownCount int64
		if err := tx.Model(&model.PaymentOrphanEvent{}).
			Where("reference_id = ? AND provider = ? AND (event_type = ? OR event_id LIKE ?) AND status NOT IN ?",
				ext.TradeNo, ext.Provider, "channel_deleted_unknown", "epay-status:%",
				[]string{model.PaymentOrphanStatusDismissed, model.PaymentOrphanStatusNeverCredited}).
			Count(&openUnknownCount).Error; err != nil {
			return false, err
		}
		if openUnknownCount > 0 {
			return false, nil
		}
	}
	requiresRemote, err := adtyOrderRequiresRemoteUnpaidConfirmAt(tx, ext, now)
	if err != nil {
		return false, err
	}
	if !requiresRemote {
		if !adtyOrderHasSiteGiftReserve(ext) && ext.Provider != model.PaymentProviderAdtyEpay && !adtyBEpusdtOrderHasRemotePayment(ext) {
			return true, nil
		}
		reason := "Expired order with site gift reserve cannot be verified unpaid remotely"
		if ext.Provider == model.PaymentProviderAdtyEpay && !adtyOrderHasSiteGiftReserve(ext) {
			reason = "Expired Epay order cannot be verified unpaid remotely"
		} else if adtyBEpusdtOrderHasRemotePayment(ext) && !adtyOrderHasSiteGiftReserve(ext) {
			reason = "Expired BEpusdt order cannot be verified unpaid remotely"
		}
		return ensureUnconfirmableExpireOrphanTx(tx, ext, reason)
	}
	// Under R-41 #1, post-expiry late callbacks or conflicting recovery queries
	// are permanently barred from auto-credit and queued in PaymentOrphanEvent for
	// manual reconciliation. However, open channel_deleted_unknown review orphans
	// mean remote verification is still unresolved and MUST block auto-expiry until
	// Root marks them dismissed/never_credited (R3-P1-13).
	if hasOrphanTable {
		var openUnknownCount int64
		if err := tx.Model(&model.PaymentOrphanEvent{}).
			Where("reference_id = ? AND provider = ? AND (event_type = ? OR event_id LIKE ?) AND status NOT IN ?",
				ext.TradeNo, ext.Provider, "channel_deleted_unknown", "epay-status:%",
				[]string{model.PaymentOrphanStatusDismissed, model.PaymentOrphanStatusNeverCredited}).
			Count(&openUnknownCount).Error; err != nil {
			return false, err
		}
		if openUnknownCount > 0 {
			return false, nil
		}
		var epayStatusNeverCredited int64
		if err := tx.Model(&model.PaymentOrphanEvent{}).
			Where("reference_id = ? AND provider = ? AND event_id LIKE ? AND status = ?",
				ext.TradeNo, ext.Provider, "epay-status:%", model.PaymentOrphanStatusNeverCredited).
			Count(&epayStatusNeverCredited).Error; err != nil {
			return false, err
		}
		if epayStatusNeverCredited > 0 {
			return true, nil
		}
		var orphanCount int64
		if err := tx.Model(&model.PaymentOrphanEvent{}).
			Where("reference_id = ? AND provider = ? AND event_type IN ? AND event_id NOT LIKE ? AND event_id NOT LIKE ? AND status <> ?",
				ext.TradeNo, ext.Provider, []string{"payment_callback", "payment_query"}, "reversal:%", "epay-status:%", model.PaymentOrphanStatusDismissed).
			Count(&orphanCount).Error; err != nil {
			return false, err
		}
		if orphanCount > 0 {
			return true, nil
		}
	}
	latest := model.LatestAdtyOrderPaymentEvent(ext, model.AdtyPaymentSourceQuery)
	if latest != nil && latest.Id > 0 && (latest.Outcome == "confirming" || latest.Outcome == "paid") {
		// Active on-chain confirmation or detected payment (with no orphan yet)
		// must never be expired/released even past the remote-failure max-age cap.
		return false, nil
	}
	latestCallback := model.LatestAdtyOrderPaymentOutcomeEvent(ext, model.AdtyPaymentSourceCallback)
	if latestCallback != nil && latestCallback.Id > 0 && (latestCallback.Outcome == "confirming" || latestCallback.Outcome == "paid") {
		// R3-P1-14: BEpusdt status=5 webhook records source=callback, outcome=confirming.
		// Hold expiry unless a newer post-expiry remote query explicitly confirmed unpaid.
		if latest == nil || latest.Id == 0 || latest.Outcome != "unpaid" || latest.CreatedAt < ext.ExpireAt || latest.CreatedAt <= latestCallback.CreatedAt {
			return false, nil
		}
	}
	if latest != nil && latest.Id > 0 && latest.Outcome == "unpaid" && latest.CreatedAt >= ext.ExpireAt {
		return true, nil
	}
	// Bounded max-age cap only for orders with no remote payment obligation;
	// Epay orders, BEpusdt orders with a created remote payment, and orders with
	// site gift reserves must queue a manual-review orphan past 24h instead of silently expiring.
	if now >= ext.ExpireAt+adtyRemoteUnpaidConfirmMaxAgeSeconds {
		if !adtyOrderHasSiteGiftReserve(ext) && ext.Provider != model.PaymentProviderAdtyEpay && !adtyBEpusdtOrderHasRemotePayment(ext) {
			return true, nil
		}
		reason := "Expired order with site gift reserve exceeded 24h confirmation window without confirmed unpaid status"
		if ext.Provider == model.PaymentProviderAdtyEpay && !adtyOrderHasSiteGiftReserve(ext) {
			reason = "Expired Epay order exceeded 24h confirmation window without confirmed unpaid status"
		} else if adtyBEpusdtOrderHasRemotePayment(ext) && !adtyOrderHasSiteGiftReserve(ext) {
			reason = "Expired BEpusdt order exceeded 24h confirmation window without confirmed unpaid status"
		}
		return ensureUnconfirmableExpireOrphanTx(tx, ext, reason)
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
		// P1-01: Pre-read IDs unlocked, then lock in canonical global order:
		// AdtySite -> PaymentOrder -> User -> AdtyManualRefund -> AdtyGiftFulfillment.
		var peek model.AdtyGiftFulfillment
		if err := tx.Select("id", "site_id", "user_id", "trade_no").First(&peek, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Order not found")
			}
			return err
		}
		siteClosed := false
		if peek.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", peek.SiteId).Limit(1).Find(&site).Error; err != nil {
				return err
			}
			siteClosed = site.Id == peek.SiteId && site.Status == model.AdtySiteStatusClosed
		}
		var ext model.PaymentOrder
		if err := model.AdtyLockForUpdate(tx).Where("trade_no = ?", peek.TradeNo).Limit(1).Find(&ext).Error; err != nil {
			return err
		}
		if peek.UserId > 0 {
			var u model.User
			if err := model.AdtyLockForUpdate(tx).Select("id").Where("id = ?", peek.UserId).Limit(1).Find(&u).Error; err != nil {
				return err
			}
		}
		hasActiveRefund := false
		if action == "approve" {
			var refundErr error
			hasActiveRefund, refundErr = model.HasActiveManualRefundOccupancyTx(tx, peek.TradeNo)
			if refundErr != nil {
				return refundErr
			}
			externalOffset, offsetErr := model.AdtyExternalRefundOffsetForRowsTx(tx, &ext, nil)
			if offsetErr != nil {
				return offsetErr
			}
			if externalOffset > 0 {
				return common.NewMessage("Resolve the external reversal before approving this gift")
			}
		}
		if err := model.AdtyLockForUpdate(tx).First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Order not found")
			}
			return err
		}
		canReviewPendingReview := row.Status == model.AdtyGiftFulfillmentPendingReview
		canRejectClosedPending := row.Status == model.AdtyGiftFulfillmentPending && siteClosed && action == "reject"
		if !canReviewPendingReview && !canRejectClosedPending {
			return common.NewMessage("Only pending review records can be reviewed")
		}
		if action == "approve" && siteClosed {
			targetBonusUSD := row.BonusUSD
			if !targetBonusUSD.IsPositive() {
				targetBonusUSD = adtyBonusUSDForSite(&ext)
			}
			held, holdErr := netGiftHoldTx(tx, peek.SiteId, row.TradeNo)
			if holdErr != nil {
				return holdErr
			}
			if targetBonusUSD.IsPositive() && held.LessThan(targetBonusUSD) {
				return common.NewMessage("Closed subsite gift without reserve cannot be approved; reject to cancel this bonus")
			}
		}
		if action == "approve" && hasActiveRefund {
			return common.NewMessage("Complete or terminate the active refund before approving this gift")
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
		if err := tx.Model(&model.PaymentOrder{}).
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
