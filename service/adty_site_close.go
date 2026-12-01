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

func ScheduleAdtySiteCloseWithAudit(siteId, adminId int, plan AdtySiteClosePlan) (*model.AdtySite, string, bool, error) {
	return scheduleAdtySiteCloseWithAudit(siteId, adminId, plan, "")
}

func scheduleAdtySiteCloseWithAudit(siteId, adminId int, plan AdtySiteClosePlan, requiredStatus string) (*model.AdtySite, string, bool, error) {
	now := time.Now().Unix()
	immediate := plan.Immediate
	wasPending := false
	replay := false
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
		if site.Status == model.AdtySiteStatusClosing || site.Status == model.AdtySiteStatusClosed {
			q := tx.Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, siteId)
			// Before the first reschedule the locked site still contains the original
			// deadline. Later revisions carry the prior deadline explicitly.
			if err := model.BackfillAdtyCloseMailDeadline(tx, site.Id); err != nil {
				return err
			}
			if plan.ExecuteAt == 0 {
				q = q.Where("revision = 1")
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
				return nil
			}
			if site.Status == model.AdtySiteStatusClosed || plan.ExpectedExecuteAt != site.CloseExecuteAt || plan.ExecuteAt <= now || strings.TrimSpace(plan.Reason) == "" || immediate {
				return ErrAdtySiteStatus
			}
		} else if plan.ExecuteAt != 0 {
			return ErrAdtySiteStatus
		}
		if site.Status == model.AdtySiteStatusPending {
			wasPending = true
			immediate = true
		}
		executeAt := now + int64(max(resellerSetting().CloseNoticeDays, 0))*86400
		if plan.ExecuteAt > 0 {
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
		if plan.ExecuteAt > 0 {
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
	if err := FlushAdtySiteBeforeClose(siteId, now); err != nil {
		return err
	}
	var moved []int
	var revokedTokens []model.Token
	var disabledStaff []int
	var referredChildIDs []int
	var closed model.AdtySite
	var closeAudit *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			return err
		}
		if site.Status != model.AdtySiteStatusClosing || site.CloseExecuteAt > now {
			return nil
		}
		const target = 0
		// R4-007 / R5-004: Strictly follow canonical lock order:
		// AdtySite -> AdtyTeam -> User -> Token -> AdtyVoucher -> AdtySiteWallet(earnings -> margin -> operating).
		inheritedTeamIDs, err := inheritAdtyTeamsBeforeUsersOnCloseTx(tx, site.Id)
		if err != nil {
			return err
		}
		var movedPrincipal int64
		moved, movedPrincipal, revokedTokens, err = model.AdtySetUsersSiteWithMovedPrincipalTx(tx, site.Id, target)
		if err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("staff_site_id = ?", site.Id).Pluck("id", &disabledStaff).Error; err != nil {
			return err
		}
		if err := disableAdtyTeamsKeysOnCloseTx(tx, inheritedTeamIDs); err != nil {
			return err
		}
		if err := InheritAdtyVouchersOnCloseTx(tx, site.Id, moved); err != nil {
			return err
		}
		if movedPrincipal > 0 {
			hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
			if err != nil {
				return err
			}
			if hasWalletTable {
				// R3-015: Debit the migrated customer principal from the closing site's operating
				// wallet so no ghost operating balance remains after principal lots move to site_id=0.
				debitUSD := decimal.NewFromInt(movedPrincipal).Div(common.QuotaPerUnitDecimal())
				var opWallet model.AdtySiteWallet
				res := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).Limit(1).Find(&opWallet)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected > 0 && opWallet.Balance.IsPositive() {
					if debitUSD.GreaterThan(opWallet.Balance) {
						debitUSD = opWallet.Balance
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
			}
		}
		if err := transferSiteTicketsToMainTx(tx, site.Id); err != nil {
			return err
		}
		// 主站没有在用的分站客户行；原站成员关系归档保留，不删除，以便追溯原始站点。
		if err := model.ArchiveAdtySiteCustomersOnCloseTx(tx, moved, site.Id, now); err != nil {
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
				Updates(map[string]any{"status": AdtySystemEmailStatusDead, "body_cipher": "", "last_error": "site closed", "updated_at": now}).Error; err != nil {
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
				Update("revoked_at", now).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
			"status":                      model.AdtySiteStatusClosed,
			"closed_at":                   now,
			"close_transfer_to":           target,
			"pending_cost_factor":         gorm.Expr("NULL"),
			"pending_cost_factor_at":      0,
			"pending_tier_cost_factor":    gorm.Expr("NULL"),
			"pending_tier_cost_factor_at": 0,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.AdtySite{}).
			Where("referrer_site_id = ? AND referrer_stopped_at = 0 AND id <> ?", site.Id, site.Id).
			Order("id ASC").
			Pluck("id", &referredChildIDs).Error; err != nil {
			return err
		}
		if err := StopAdtySitePartnerReferralsOnCloseTx(tx, site.Id, now); err != nil {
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
		site.Status, site.ClosedAt, site.CloseTransferTo = model.AdtySiteStatusClosed, now, target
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
		InvalidateAdtySiteOwnerCache(closed.OwnerUserId)
	}
	if closed.Id > 0 {
		model.InvalidateAdtyTelegramChallengesBySite(closed.Id)
		if tailErr := FlushAdtySiteAfterClose(closed.Id, referredChildIDs, now); tailErr != nil {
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
