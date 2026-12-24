package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// RequestAdtySiteClose 是站长申请关站：只记下申请时间。关闭仍由 Root 在主站后台确认，客户一律由主站继承。
func RequestAdtySiteClose(ownerUserId int, reason string) (*model.AdtySite, error) {
	var site model.AdtySite
	var closeRequestAudit *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).Where("owner_user_id = ? AND status IN ?", ownerUserId,
			[]string{model.AdtySiteStatusActive, model.AdtySiteStatusPending}).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				var closingSite model.AdtySite
				if closingErr := model.AdtyLockForUpdate(tx).Select("id").Where("owner_user_id = ? AND status = ?", ownerUserId, model.AdtySiteStatusClosing).First(&closingSite).Error; closingErr == nil {
					return ErrAdtySiteClosing
				} else if !errors.Is(closingErr, gorm.ErrRecordNotFound) {
					return closingErr
				}
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.CloseRequestedAt > 0 {
			return nil
		}
		now := time.Now().Unix()
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
			"close_requested_at": now, "close_reason": truncateText(reason, 1000),
		}).Error; err != nil {
			return err
		}
		site.CloseRequestedAt = now
		var auditErr error
		closeRequestAudit, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "close_request", ownerUserId, nil, map[string]any{"close_requested_at": now}, reason)
		return auditErr
	})
	if err != nil {
		return nil, err
	}
	if closeRequestAudit != nil {
		deliverAdtyCommittedAudit(*closeRequestAudit)
	}
	return &site, nil
}

// AdtySiteClosePlan 是管理员定下的关站方式。
type AdtySiteClosePlan struct {
	ExecuteAt         int64 // Explicit revised deadline; zero requests the original notice.
	ExpectedExecuteAt int64
	TransferTo        int  // 只能是 0（主站）；非 0 会被拒绝，不会改写后继续关站
	ClawBack          bool // 兼容字段：G.7 / SITE-010 不允许因关站作废或扣回收益，传入也会被忽略
	Immediate         bool // 不等 close_notice_days，立即执行（例如违规）
	Reason            string
}

// A replay can omit the reason and use the original (now past) deadline.
// Recheck against the locked site and receipt when applying the change.
func CheckAdtyClosePlan(siteID int, plan AdtySiteClosePlan) error {
	var site model.AdtySite
	if err := model.DB.Select("status", "close_execute_at").First(&site, siteID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAdtySiteNotFound
		}
		return err
	}
	now := time.Now().Unix()
	closing := site.Status == model.AdtySiteStatusClosing
	if site.Status == model.AdtySiteStatusDeleting {
		return ErrAdtySiteStatus
	}
	if closing || site.Status == model.AdtySiteStatusClosed {
		if plan.ExecuteAt == 0 {
			if !(closing && plan.Immediate && site.CloseExecuteAt > now) {
				return nil
			}
		} else {
			var count int64
			if err := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND site_id = ? AND execute_at = ? AND previous_execute_at = ?", model.AdtyOutboxChannelSiteCloseBatch, siteID, plan.ExecuteAt, plan.ExpectedExecuteAt).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return nil
			}
			if !closing || plan.Immediate || plan.ExpectedExecuteAt != site.CloseExecuteAt || plan.ExecuteAt < now+int64(adty_setting.MinCloseNoticeDays)*86400 {
				return ErrAdtySiteStatus
			}
		}
	} else if plan.ExecuteAt != 0 {
		return ErrAdtySiteStatus
	}
	if strings.TrimSpace(plan.Reason) == "" {
		return ErrAdtySiteStatus
	}
	return nil
}

func ScheduleAdtySiteCloseWithAudit(siteId, adminId int, plan AdtySiteClosePlan) (*model.AdtySite, string, bool, error) {
	return scheduleAdtySiteCloseWithAudit(siteId, adminId, plan, "")
}

func scheduleAdtySiteCloseWithAudit(siteId, adminId int, plan AdtySiteClosePlan, requiredStatus string) (*model.AdtySite, string, bool, error) {
	now := time.Now().Unix()
	immediate := plan.Immediate
	wasPending := false
	replay := false
	stillClosing := false
	ownerUserID := 0
	var receipt model.AdtySiteCloseMailBatch
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		ownerUserID = site.OwnerUserId
		if requiredStatus != "" && site.Status != requiredStatus {
			return ErrAdtySiteStatus
		}
		if site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		if plan.TransferTo != 0 {
			return ErrAdtySiteTransfer
		}
		closingOrClosed := site.Status == model.AdtySiteStatusClosing || site.Status == model.AdtySiteStatusClosed
		// Root's emergency close during a running notice period is a new action that
		// brings the deadline forward to now, not a replay of the original schedule request.
		// Once the deadline has reached "now" the same request is an ordinary replay.
		escalate := closingOrClosed && immediate && plan.ExecuteAt == 0 &&
			site.Status == model.AdtySiteStatusClosing && site.CloseExecuteAt > now
		if closingOrClosed {
			// Before the first reschedule the locked site still contains the original
			// deadline. Later revisions carry the prior deadline explicitly.
			if err := model.BackfillAdtyCloseMailDeadline(tx, site.Id); err != nil {
				return err
			}
			if !escalate {
				q := tx.Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, siteId)
				if plan.ExecuteAt == 0 {
					q = q.Order("revision DESC")
				} else {
					q = q.Where("execute_at = ? AND previous_execute_at = ?", plan.ExecuteAt, plan.ExpectedExecuteAt)
				}
				var rawReceipt model.AdtyOutboxDelivery
				if err := q.Limit(1).Find(&rawReceipt).Error; err != nil {
					return err
				}
				receipt = rawReceipt.ToAdtySiteCloseMailBatch()
				if plan.ExecuteAt == 0 || receipt.Id != 0 {
					replay = true
					stillClosing = site.Status == model.AdtySiteStatusClosing
					return nil
				}
				if site.Status == model.AdtySiteStatusClosed || plan.ExpectedExecuteAt != site.CloseExecuteAt || plan.ExecuteAt <= now || plan.ExecuteAt < now+int64(adty_setting.MinCloseNoticeDays)*86400 || immediate {
					return ErrAdtySiteStatus
				}
			}
		} else if plan.ExecuteAt != 0 {
			return ErrAdtySiteStatus
		}
		if strings.TrimSpace(plan.Reason) == "" {
			return ErrAdtySiteStatus
		}
		if site.Status == model.AdtySiteStatusPending {
			wasPending = true
			immediate = true
		}
		executeAt := now + int64(max(resellerSetting().CloseNoticeDays, adty_setting.MinCloseNoticeDays))*86400
		if plan.ExecuteAt > 0 {
			if !immediate && plan.ExecuteAt < now+int64(adty_setting.MinCloseNoticeDays)*86400 {
				return ErrAdtySiteStatus
			}
			executeAt = plan.ExecuteAt
		}
		if immediate {
			executeAt = now
		}
		updates := map[string]any{
			"status": model.AdtySiteStatusClosing, "close_execute_at": executeAt, "close_transfer_to": 0,
			"close_claw_back": false, "close_reason": truncateText(plan.Reason, 1000),
		}
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
			return err
		}
		if !wasPending {
			var lastRaw model.AdtyOutboxDelivery
			if err := tx.Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, site.Id).Order("revision DESC").Limit(1).Find(&lastRaw).Error; err != nil {
				return err
			}
			last := lastRaw.ToAdtySiteCloseMailBatch()
			batch := model.AdtySiteCloseMailBatch{SiteId: site.Id, Revision: last.Revision + 1, PreviousExecuteAt: site.CloseExecuteAt, ExecuteAt: executeAt, RetryStatus: model.AdtySiteCloseMailRetryNone, CreatedAt: now, UpdatedAt: now}
			if last.Id != 0 {
				if err := tx.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", last.Id, model.AdtyOutboxChannelSiteCloseBatch).Updates(map[string]any{"status": "superseded"}).Error; err != nil {
					return err
				}
			}
			batchRow := model.FromAdtySiteCloseMailBatch(batch)
			if err := tx.Create(&batchRow).Error; err != nil {
				return err
			}
			batch.Id = batchRow.Id
			receipt = batch
		}
		action := "close_schedule"
		if plan.ExecuteAt > 0 || escalate {
			action = "close_reschedule"
		}
		afterSnap := make(map[string]any, len(updates)+2)
		for k, v := range updates {
			afterSnap[k] = v
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, action, adminId, map[string]any{"status": site.Status, "close_execute_at": site.CloseExecuteAt}, afterSnap, plan.Reason)
		return auditErr
	})
	if err != nil {
		return nil, "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	result := func() (*model.AdtySite, string, bool, error) {
		site, err := GetAdtySite(siteId)
		if err == nil {
			site.CloseMailBatchId = receipt.Id
			if receipt.Id > 0 {
				site.CloseExecuteAt = receipt.ExecuteAt
			}
		}
		return site, eventID, replay, err
	}
	if replay {
		if immediate && stillClosing {
			if err := ExecuteAdtySiteClose(siteId, now); err != nil {
				return nil, eventID, true, err
			}
		}
		return result()
	}
	InvalidateAdtySiteCache()
	if ownerUserID > 0 {
		InvalidateAdtySiteOwnerCache(ownerUserID)
	}
	if immediate {
		if err := ExecuteAdtySiteClose(siteId, now); err != nil {
			return nil, eventID, false, err
		}
	}
	return result()
}

var (
	ErrAdtySiteCloseBlocked      = common.NewMessage("Site cannot be closed while unresolved payment orphans, fund anomalies, earning reviews, or gift fulfillments remain")
	errRetryAdtySiteCloseChildLk = errors.New("retry adty site close child lock")
)

// checkAdtySiteCloseBlockersTx reports unresolved items that must be cleared
// before a site closes or its archived margin is refunded. Every open anomaly
// blocks unless its kind is listed in ignoredAnomalyKinds; only the margin
// refund passes a kind, so the site close path is unchanged.
func checkAdtySiteCloseBlockersTx(tx *gorm.DB, siteID int, ignoredAnomalyKinds ...string) error {
	if tx == nil || siteID <= 0 {
		return nil
	}
	var orphanCount, anomalyCount, reviewCount, giftCount int64
	if hasOrphan, err := model.AdtyTableExists(tx, &model.PaymentOrphanEvent{}); err != nil {
		return err
	} else if hasOrphan {
		if hasOrders, ordErr := model.AdtyTableExists(tx, &model.PaymentOrder{}); ordErr != nil {
			return ordErr
		} else if hasOrders {
			if err := tx.Model(&model.PaymentOrphanEvent{}).
				Where("status = ? AND EXISTS (SELECT 1 FROM payment_orders a WHERE a.site_id = ? AND (a.trade_no = adty_payment_orphan_events.reference_id OR adty_payment_orphan_events.reference_id LIKE ('channel:%:' || a.trade_no) OR (adty_payment_orphan_events.session_id <> '' AND (a.trade_no = adty_payment_orphan_events.session_id OR (a.provider = adty_payment_orphan_events.provider AND (a.gateway_trade_id = adty_payment_orphan_events.session_id OR a.paid_tx_hash = adty_payment_orphan_events.session_id))))))",
					model.PaymentOrphanStatusPendingReview, siteID).
				Count(&orphanCount).Error; err != nil {
				return err
			}
		}
	}
	if hasAnomaly, err := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); err != nil {
		return err
	} else if hasAnomaly {
		anomalies := tx.Model(&model.AdtyAnomalyDisposition{}).
			Where("site_id = ? AND status IN ?", siteID, []string{"open", "reviewing"})
		if len(ignoredAnomalyKinds) > 0 {
			anomalies = anomalies.Where("kind NOT IN ?", ignoredAnomalyKinds)
		}
		if err := anomalies.Count(&anomalyCount).Error; err != nil {
			return err
		}
	}
	if hasEarn, err := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{}); err != nil {
		return err
	} else if hasEarn {
		if err := tx.Model(&model.AdtySiteEarningEvent{}).
			Where("site_id = ? AND review_status = ?", siteID, model.AdtyEarningNeedsReview).
			Count(&reviewCount).Error; err != nil {
			return err
		}
	}
	if hasGift, err := model.AdtyTableExists(tx, &model.AdtyGiftFulfillment{}); err != nil {
		return err
	} else if hasGift {
		if err := tx.Model(&model.AdtyGiftFulfillment{}).
			Where("site_id = ? AND status IN ?", siteID, []string{model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentPendingReview}).
			Count(&giftCount).Error; err != nil {
			return err
		}
	}
	if orphanCount > 0 || anomalyCount > 0 || reviewCount > 0 || giftCount > 0 {
		common.SysError(common.LogText(
			"site close blocked by unresolved items site=%d pending_orphans=%d open_anomalies=%d needs_review_earnings=%d pending_gifts=%d",
			siteID, orphanCount, anomalyCount, reviewCount, giftCount,
		))
		return ErrAdtySiteCloseBlocked
	}
	return nil
}

// ExecuteAdtySiteClose 执行到期的关站：客户、团队一律由主站继承，站点改 closed。可重复调用。
// 已排期但 close_transfer_to 仍指向其他站的 in-flight 关站同样只继承到主站，不会再分流。
// 迁入账号保留独立 user_id、inherited_from_site_id、迁移身份映射，并把原站 AdtySiteCustomer 归档而不是删除。
// 关站不会作废未结收益，也不会扣回已结算佣金；这些金额继续按原来源持有，后续结算、转余额、提现或退款走原规则。
func ExecuteAdtySiteClose(siteId int, now int64) error {
	var preCheck model.AdtySite
	if err := model.DB.Select("id", "status", "close_execute_at").Where("id = ?", siteId).First(&preCheck).Error; err != nil {
		return err
	}
	if preCheck.Status != model.AdtySiteStatusClosing || preCheck.CloseExecuteAt > now {
		return nil
	}
	if err := checkAdtySiteCloseBlockersTx(model.DB, siteId); err != nil {
		return err
	}
	if err := FlushAdtySiteBeforeClose(siteId, now); err != nil {
		return err
	}
	var peekChildIDs []int
	if err := model.DB.Model(&model.AdtySite{}).
		Where("referrer_site_id = ? AND referrer_stopped_at = 0 AND id <> ?", siteId, siteId).
		Order("id ASC").
		Pluck("id", &peekChildIDs).Error; err != nil {
		return err
	}

	var moved []int
	var revokedTokens []model.Token
	var disabledStaff []int
	var referredChildIDs []int
	var closed model.AdtySite
	var closeAudit *model.AuditLog
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		moved = nil
		revokedTokens = nil
		disabledStaff = nil
		referredChildIDs = nil
		closed = model.AdtySite{}
		closeAudit = nil
		var retryChildIDs []int
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			// NEW-P1-14 / Canonical Lock Order #1 -> #4: Pre-lock platform voucher liability
			// BEFORE AdtySite because InheritAdtyVouchersOnCloseTx revokes unused site_margin vouchers.
			if hasOpt, optErr := model.AdtyTableExists(tx, &model.Option{}); optErr != nil {
				return optErr
			} else if hasOpt {
				if _, err := lockAdtyVoucherLiabilityTx(tx); err != nil {
					return err
				}
			}
			// Canonical Lock Order #4: lock AdtySite rows (closing site + active referred child sites)
			// in strict ascending id ASC order BEFORE locking teams/users/tokens/vouchers/wallets.
			lockSiteIDs := make([]int, 0, len(peekChildIDs)+1)
			lockSiteIDs = append(lockSiteIDs, siteId)
			for _, cid := range peekChildIDs {
				if cid > 0 && cid != siteId && !slices.Contains(lockSiteIDs, cid) {
					lockSiteIDs = append(lockSiteIDs, cid)
				}
			}
			slices.Sort(lockSiteIDs)
			var site model.AdtySite
			foundSite := false
			for _, id := range lockSiteIDs {
				var row model.AdtySite
				res := model.AdtyLockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&row)
				if res.Error != nil {
					return res.Error
				}
				if id == siteId {
					if res.RowsAffected == 0 {
						return gorm.ErrRecordNotFound
					}
					site = row
					foundSite = true
				}
			}
			if !foundSite {
				return gorm.ErrRecordNotFound
			}
			if site.Status != model.AdtySiteStatusClosing || site.CloseExecuteAt > now {
				return nil
			}
			// Capture authoritative commit-time timestamp (>= scheduled/caller now)
			// after acquiring the site lock so in-flight consumption occurring between
			// FlushAdtySiteBeforeClose and tx commit is covered by closeAt and FlushAdtySiteAfterClose.
			closeAt := max(now, time.Now().Unix())
			// Re-verify child sites under lock; if any new referred child bound concurrently, retry in ascending order.
			var currentChildIDs []int
			if err := tx.Model(&model.AdtySite{}).
				Where("referrer_site_id = ? AND referrer_stopped_at = 0 AND id <> ?", site.Id, site.Id).
				Order("id ASC").
				Pluck("id", &currentChildIDs).Error; err != nil {
				return err
			}
			for _, cid := range currentChildIDs {
				if !slices.Contains(lockSiteIDs, cid) {
					retryChildIDs = currentChildIDs
					return errRetryAdtySiteCloseChildLk
				}
			}
			referredChildIDs = currentChildIDs

			if err := checkAdtySiteCloseBlockersTx(tx, site.Id); err != nil {
				return err
			}
			const target = 0
			// R4-007 / R5-004: Strictly follow canonical lock order:
			// AdtySite(id ASC) -> AdtyTeam -> User -> Token -> AdtyVoucher -> AdtySiteWallet(earnings -> margin -> operating) -> AdtyCommissionOffset.
			inheritedTeamIDs, err := inheritAdtyTeamsBeforeUsersOnCloseTx(tx, site.Id)
			if err != nil {
				return err
			}
			var movedPrincipal int64
			moved, movedPrincipal, revokedTokens, err = model.AdtySetUsersSiteWithMovedPrincipalTx(tx, site.Id, target, site.OwnerUserId)
			if err != nil {
				return err
			}
			if err := tx.Model(&model.User{}).Where("staff_site_id = ?", site.Id).Pluck("id", &disabledStaff).Error; err != nil {
				return err
			}
			teamRevokedTokens, err := disableAdtyTeamsKeysOnCloseTx(tx, inheritedTeamIDs)
			if err != nil {
				return err
			}
			if len(teamRevokedTokens) > 0 {
				revokedTokens = append(revokedTokens, teamRevokedTokens...)
			}
			// Disable any legacy API keys on the site owner account so an archived
			// owner retains zero live API tokens post-close.
			if site.OwnerUserId > 0 {
				var ownerTokens []model.Token
				if err := model.AdtyLockForUpdate(tx).
					Where("user_id = ? AND status = ?", site.OwnerUserId, common.TokenStatusEnabled).
					Order("id ASC").
					Find(&ownerTokens).Error; err != nil {
					return err
				}
				if len(ownerTokens) > 0 {
					if err := tx.Model(&model.Token{}).
						Where("user_id = ? AND status = ?", site.OwnerUserId, common.TokenStatusEnabled).
						Update("status", common.TokenStatusDisabled).Error; err != nil {
						return err
					}
					revokedTokens = append(revokedTokens, ownerTokens...)
				}
				hasPATTable, patTblErr := model.AdtyTableExists(tx, &model.UserAccessToken{})
				if patTblErr != nil {
					return patTblErr
				}
				if hasPATTable {
					if _, err := model.DeleteUserAccessTokensWithTx(tx, site.OwnerUserId); err != nil {
						return err
					}
				}
				if err := model.IncrementUsersAuthVersionBatchWithTx(tx, []int{site.OwnerUserId}); err != nil {
					return err
				}
			}
			if err := InheritAdtyVouchersOnCloseTx(tx, site.Id, moved); err != nil {
				return err
			}
			hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
			if err != nil {
				return err
			}
			shortfallHit := false
			if hasWalletTable {
				if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating); err != nil {
					return err
				}
				// Flush any in-flight operating principal events (consumes and refunds committed
				// between FlushAdtySiteBeforeClose and this close tx) into the operating wallet
				// BEFORE debiting movedPrincipal so in-flight refunds cannot trigger false
				// operating_shortfall or leave ghost operating balance post-close.
				preflushShortfall, flushErr := flushPendingOperatingPrincipalEventsTx(
					tx, site.Id, site.OwnerUserId, closeAt,
					"site_close", fmt.Sprintf("site:%d", site.Id),
					fmt.Sprintf("operating:close-preflush:%d", site.Id),
					fmt.Sprintf("site:%d:close-preflush", site.Id),
					"Site close in-flight operating principal flush",
					"site close in-flight operating debit exceeded operating wallet balance",
				)
				if flushErr != nil {
					return flushErr
				}
				if preflushShortfall {
					shortfallHit = true
				}
				if movedPrincipal > 0 {
					// R3-015: Debit the migrated customer principal from the closing site's operating
					// wallet so no ghost operating balance remains after principal lots move to site_id=0.
					requestedUSD := decimal.NewFromInt(movedPrincipal).Div(common.QuotaPerUnitDecimal()).Round(8)
					var opWallet model.AdtySiteWallet
					res := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).Limit(1).Find(&opWallet)
					if res.Error != nil {
						return res.Error
					}
					availOp := decimal.Zero
					if res.RowsAffected > 0 {
						availOp = decimal.Max(decimal.Zero, opWallet.Balance.Sub(opWallet.FrozenUSD).Sub(opWallet.ExcessFrozenUSD)).Round(8)
					}
					debitUSD := requestedUSD
					if debitUSD.GreaterThan(availOp) {
						shortfallHit = true
						shortfall := debitUSD.Sub(availOp).Round(8)
						debitUSD = availOp
						common.SysError(common.LogText(
							"site close operating shortfall persisted site=%d requested=%s available=%s shortfall=%s",
							site.Id, requestedUSD.StringFixed(8), availOp.StringFixed(8), shortfall.StringFixed(8),
						))
						if hasAnomalyTable, tblErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); tblErr != nil {
							return tblErr
						} else if hasAnomalyTable {
							if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
								Kind:       AdtyAnomalyOperatingShortfall,
								Ref:        fmt.Sprintf("site:%d:close", site.Id),
								OrderRef:   "",
								SiteID:     site.Id,
								AccountID:  0,
								Difference: shortfall.StringFixed(8),
								Evidence: mustAnomalyEvidence(map[string]any{
									"site_id":       site.Id,
									"owner_user_id": site.OwnerUserId,
									"requested_usd": requestedUSD.StringFixed(8),
									"available_usd": availOp.StringFixed(8),
									"posted_usd":    debitUSD.StringFixed(8),
									"shortfall_usd": shortfall.StringFixed(8),
									"reason":        "site close migrated customer principal exceeded operating wallet balance",
								}),
							}); err != nil {
								return err
							}
						}
					}
					if debitUSD.IsPositive() {
						if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletOperating, debitUSD.Neg(), AdtySiteWalletChange{
							Type:           "principal_site_close_migrate",
							RefType:        "site_close",
							RefID:          fmt.Sprintf("site:%d", site.Id),
							IdempotencyKey: fmt.Sprintf("operating:close-migrate:%d", site.Id),
						}); err != nil {
							return err
						}
					}
				}
				// Settle any residual PendingNegativeUSD from available earnings -> unencumbered margin.
				if err := settleAdtySiteCloseResidualNegativeTx(tx, &site, "close"); err != nil {
					return err
				}
			}
			if err := transferSiteTicketsToMainTx(tx, site.Id); err != nil {
				return err
			}
			// 主站没有在用的分站客户行；原站成员关系归档保留，不删除，以便追溯原始站点。
			if err := model.ArchiveAdtySiteCustomersOnCloseTx(tx, moved, site.Id, closeAt); err != nil {
				return err
			}
			// R14-031: Require reconfirmation of closed-site Telegram bindings after users
			// inherit to main site, and skip unsent closed-site deliveries cleanly.
			hasTgBindingTable, err := model.AdtyTableExists(tx, &model.AdtyTelegramBinding{})
			if err != nil {
				return err
			}
			if hasTgBindingTable {
				if err := tx.Model(&model.AdtyTelegramBinding{}).
					Where("site_id = ? AND status = ?", site.Id, model.AdtyTelegramBindActive).
					Update("status", model.AdtyTelegramBindConfirm).Error; err != nil {
					return err
				}
			}
			hasOutboxTable, err := model.AdtyTableExists(tx, &model.AdtyOutboxDelivery{})
			if err != nil {
				return err
			}
			if hasOutboxTable {
				if err := tx.Model(&model.AdtyOutboxDelivery{}).
					Where("channel = ? AND site_id = ? AND status IN ?", model.AdtyOutboxChannelTelegram, site.Id, []string{model.AdtyTelegramDeliveryWait, model.AdtyTelegramDeliveryFail}).
					Updates(map[string]any{"status": model.AdtyTelegramDeliverySkip, "last_error": "site closed"}).Error; err != nil {
					return err
				}
				// R7-27 & R8-16: Stop pending/failed/in-flight subsite system email retries once the site closes.
				if err := tx.Model(&model.AdtyOutboxDelivery{}).
					Where("channel = ? AND site_id = ? AND status IN ?", model.AdtyOutboxChannelEmail, site.Id, []string{AdtySystemEmailStatusPending, AdtySystemEmailStatusFailed, AdtySystemEmailStatusSending}).
					Updates(map[string]any{"status": AdtySystemEmailStatusDead, "body_cipher": "", "last_error": "site closed", "updated_at": closeAt}).Error; err != nil {
					return err
				}
			}
			hasTeamInviteTable, err := model.AdtyTableExists(tx, &model.AdtyTeamInvite{})
			if err != nil {
				return err
			}
			if hasTeamInviteTable {
				if err := tx.Model(&model.AdtyTeamInvite{}).
					Where("kind = ? AND site_id = ? AND used_at = 0 AND revoked_at = 0", model.AdtyTeamInviteKindRegistration, site.Id).
					Update("revoked_at", closeAt).Error; err != nil {
					return err
				}
			}
			siteCloseUpdates := map[string]any{
				"status":                      model.AdtySiteStatusClosed,
				"closed_at":                   closeAt,
				"close_transfer_to":           target,
				"pending_cost_factor":         gorm.Expr("NULL"),
				"pending_cost_factor_at":      0,
				"pending_tier_cost_factor":    gorm.Expr("NULL"),
				"pending_tier_cost_factor_at": 0,
			}
			if shortfallHit {
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldOperatingShortfall, AdtyAnomalyOperatingShortfall); err != nil {
					return err
				}
			}
			if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(siteCloseUpdates).Error; err != nil {
				return err
			}
			if err := StopAdtySitePartnerReferralsOnCloseTx(tx, site.Id, closeAt); err != nil {
				return err
			}
			hasSitePriceTable, err := model.AdtyTableExists(tx, &model.AdtySitePrice{})
			if err != nil {
				return err
			}
			if hasSitePriceTable {
				if err := tx.Model(&model.AdtySitePrice{}).
					Where("site_id = ? AND (pending_at > 0 OR pending_markup <> 0)", site.Id).
					Updates(map[string]any{"pending_markup": 0, "pending_at": 0}).Error; err != nil {
					return err
				}
			}
			site.Status, site.ClosedAt, site.CloseTransferTo = model.AdtySiteStatusClosed, closeAt, target
			closed = site
			if err := adtyCloseDomainIntentsTx(tx, site.Id); err != nil {
				return err
			}
			var auditErr error
			closeAudit, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "close", 0, nil, map[string]any{
				"transfer_to": target, "customers": len(moved), "archived_memberships": len(moved), "claw_back": false,
			}, "")
			return auditErr
		})
		if errors.Is(err, errRetryAdtySiteCloseChildLk) && len(retryChildIDs) > 0 {
			peekChildIDs = retryChildIDs
			continue
		}
		break
	}
	if err != nil {
		return err
	}
	if len(revokedTokens) > 0 {
		if invErr := model.AdtyInvalidateTokensCache(revokedTokens); invErr != nil {
			common.SysError(common.LogText("invalidate revoked token cache after site close site=%d: %s", closed.Id, invErr.Error()))
		}
	}
	if closeAudit != nil {
		deliverAdtyCommittedAudit(*closeAudit)
	}
	invalidateIDs := append([]int(nil), moved...)
	for _, sid := range disabledStaff {
		if sid > 0 && !slices.Contains(invalidateIDs, sid) {
			invalidateIDs = append(invalidateIDs, sid)
		}
	}
	if closed.OwnerUserId > 0 && !slices.Contains(invalidateIDs, closed.OwnerUserId) {
		invalidateIDs = append(invalidateIDs, closed.OwnerUserId)
	}
	model.AdtyInvalidateUserCaches(invalidateIDs)
	for _, sid := range disabledStaff {
		if sid > 0 {
			_, _ = model.RevokeAllUserSessions(sid, "site_closed")
			model.InvalidateUserTokensCache(sid)
		}
	}
	InvalidateAdtySiteCache()
	if closed.OwnerUserId > 0 {
		_, _ = model.RevokeAllUserSessions(closed.OwnerUserId, "site_closed")
		model.InvalidateUserTokensCache(closed.OwnerUserId)
		InvalidateAdtySiteOwnerCache(closed.OwnerUserId)
	}
	if closed.Id > 0 {
		model.InvalidateAdtyTelegramChallengesBySite(closed.Id)
		flushAt := max(now, closed.ClosedAt, time.Now().Unix())
		if tailErr := FlushAdtySiteAfterClose(closed.Id, referredChildIDs, flushAt); tailErr != nil {
			common.SysError(common.LogText("site close post-commit tail flush failed site=%d: %s", closed.Id, tailErr.Error()))
		}
		adtyRemoveDomainsOfClosedSite(&closed)
	}
	return nil
}

// RunAdtySiteCloseOnce 执行所有到期的关站，并由主节点任务回补已关站、仍占用冻结的站长自用/保证金未兑码。
func RunAdtySiteCloseOnce(now int64) error {
	var ids []int
	if err := model.DB.Model(&model.AdtySite{}).Where("status = ? AND close_execute_at <= ?", model.AdtySiteStatusClosing, now).Pluck("id", &ids).Error; err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		if err := ExecuteAdtySiteClose(id, now); err != nil {
			common.SysError(common.LogText("execute site close failed site=%d: %s", id, err.Error()))
			if first == nil {
				first = err
			}
		}
	}
	if err := RevokeUnusedOwnerAndMarginVouchersOnClosedSites(); err != nil {
		common.SysError(common.LogText("revoke leftover owner and margin vouchers on closed sites: %s", err.Error()))
		if first == nil {
			first = err
		}
	}
	return first
}

// flushPendingOperatingPrincipalEventsTx settles any unsettled operating
// principal events (consumes and refunds) for siteID into its operating wallet
// inside the caller's transaction so subsequent principal debits (site close or
// user-delete forfeit) never observe a stale operating balance or leave ghost
// operating funds behind.
func flushPendingOperatingPrincipalEventsTx(
	tx *gorm.DB,
	siteID int,
	ownerUserID int,
	flushAt int64,
	refType string,
	refID string,
	idemPrefix string,
	anomalyPrefix string,
	reason string,
	shortfallReason string,
) (bool, error) {
	hasOpTable, opTblErr := model.AdtyTableExists(tx, &model.AdtyOperatingPrincipalEvent{})
	if opTblErr != nil {
		return false, opTblErr
	}
	if !hasOpTable {
		return false, nil
	}
	var pendingOpEvents []model.AdtyOperatingPrincipalEvent
	if err := model.AdtyLockForUpdate(tx).
		Where("event_type = ? AND site_id = ? AND settled = ?", model.AdtyPrincipalEventTypeOperating, siteID, false).
		Order("id ASC").
		Find(&pendingOpEvents).Error; err != nil {
		return false, err
	}
	if len(pendingOpEvents) == 0 {
		return false, nil
	}
	var netOpQuota int64
	opIDs := make([]int64, 0, len(pendingOpEvents))
	for _, ev := range pendingOpEvents {
		netOpQuota += ev.Quota
		opIDs = append(opIDs, ev.Id)
	}
	opBatchHash := adtyHourlyInt64BatchHash(opIDs)
	hourSlot := time.Unix(flushAt, 0).In(model.AdtyBusinessLocation(nil)).Format("2006-01-02T15")
	shortfallHit := false
	if netOpQuota != 0 {
		netOpUSD := decimal.NewFromInt(netOpQuota).Div(common.QuotaPerUnitDecimal()).Round(8)
		if !netOpUSD.IsZero() {
			changeType := "principal_refund"
			if netOpUSD.IsNegative() {
				changeType = "principal_consume"
			}
			postDelta := netOpUSD
			if postDelta.IsNegative() {
				var opWallet model.AdtySiteWallet
				res := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletOperating).Limit(1).Find(&opWallet)
				if res.Error != nil {
					return false, res.Error
				}
				availOp := decimal.Zero
				if res.RowsAffected > 0 {
					availOp = decimal.Max(decimal.Zero, opWallet.Balance.Sub(opWallet.FrozenUSD).Sub(opWallet.ExcessFrozenUSD)).Round(8)
				}
				if postDelta.Abs().GreaterThan(availOp) {
					shortfallHit = true
					shortfall := postDelta.Abs().Sub(availOp).Round(8)
					if availOp.IsPositive() {
						postDelta = availOp.Neg()
					} else {
						postDelta = decimal.Zero
					}
					common.SysError(common.LogText(
						"%s site=%d requested=%s available=%s shortfall=%s",
						shortfallReason, siteID, netOpUSD.StringFixed(8), availOp.StringFixed(8), shortfall.StringFixed(8),
					))
					if hasAnomalyTable, tblErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); tblErr != nil {
						return false, tblErr
					} else if hasAnomalyTable {
						if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
							Kind:       AdtyAnomalyOperatingShortfall,
							Ref:        fmt.Sprintf("%s:%s", anomalyPrefix, opBatchHash),
							OrderRef:   "",
							SiteID:     siteID,
							AccountID:  0,
							Difference: shortfall.StringFixed(8),
							Evidence: mustAnomalyEvidence(map[string]any{
								"site_id":       siteID,
								"owner_user_id": ownerUserID,
								"requested_usd": netOpUSD.StringFixed(8),
								"available_usd": availOp.StringFixed(8),
								"posted_usd":    postDelta.StringFixed(8),
								"shortfall_usd": shortfall.StringFixed(8),
								"event_count":   len(opIDs),
								"reason":        shortfallReason,
							}),
						}); err != nil {
							return false, err
						}
					}
				}
			}
			if !postDelta.IsZero() {
				if _, err := applyAdtySiteWalletChangeTx(tx, siteID, model.AdtySiteWalletOperating, postDelta, AdtySiteWalletChange{
					Type:           changeType,
					RefType:        refType,
					RefID:          refID,
					Reason:         reason,
					IdempotencyKey: fmt.Sprintf("%s:%s", idemPrefix, opBatchHash),
					AllowOverdraft: false,
				}); err != nil {
					return false, err
				}
			}
		}
	}
	const opUpdateChunk = 1000
	for start := 0; start < len(opIDs); start += opUpdateChunk {
		end := min(start+opUpdateChunk, len(opIDs))
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
			Where("id IN ?", opIDs[start:end]).
			Updates(map[string]any{"settled": true, "hour_slot": hourSlot}).Error; err != nil {
			return false, err
		}
	}
	return shortfallHit, nil
}

// startAdtySiteCloseTask 在主节点每 10 分钟执行一次到期的关站。
func startAdtySiteCloseTask() {
	RunAdtyTickerTask("site_close", 10*time.Minute, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		if err := RunAdtySiteCloseOnce(time.Now().Unix()); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("site close task: %s", err.Error()))
		}
	})
}
