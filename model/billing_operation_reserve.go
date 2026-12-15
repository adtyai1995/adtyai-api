package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

var errRetrySiteInviteFundingLock = errors.New("retry site invite admission with write lock")

// FitsSiteInvitePromise checks a retry against an existing funded request.
// Older guarantees cover the entire range of a single terminal charge.
func (spec *BillingOperation) FitsSiteInvitePromise(siteID int, ceiling int64) bool {
	if spec.SiteId != siteID {
		return false
	}
	return ceiling == common.MaxQuota || spec.SiteInviteQuotaCeiling > 0 && spec.SiteInviteQuotaCeiling <= ceiling
}

func ReserveBillingOperation(spec BillingOperation, target int) (*BillingOperation, error) {
	return ReserveBillingOperationChecked(spec, target, false)
}

// ReserveBillingOperationChecked atomically reserves quota for a request.
// When requirePositiveBalance is true and no quota has been reserved yet
// (target == 0, ReservedQuota == 0, e.g. auto_group switching from a free
// group to a paid group with a zero estimated pre-consume), it enforces
// positive payer wallet and limited-token balance inside the same row-locked
// transaction instead of short-circuiting.
func ReserveBillingOperationChecked(spec BillingOperation, target int, requirePositiveBalance bool) (*BillingOperation, error) {
	if spec.OperationKey == "" || spec.UserId <= 0 || target < 0 {
		return nil, ErrBillingOperationConflict
	}
	return reserveBillingOperationCheckedWithSiteLock(spec, target, requirePositiveBalance, false)
}

func reserveBillingOperationCheckedWithSiteLock(spec BillingOperation, target int, requirePositiveBalance, forceWriteLock bool) (*BillingOperation, error) {
	var result BillingOperation
	err := DB.Transaction(func(tx *gorm.DB) error {
		var fundingSite AdtySite
		if AdtyReserveSiteInviteFundingTx != nil && spec.SiteId > 0 {
			var observed AdtySite
			if err := tx.Where("id = ?", spec.SiteId).Limit(1).Find(&observed).Error; err != nil {
				return err
			}
			requireWriteLock := forceWriteLock || siteInviteAdmissionMayPause(&observed)
			lockSite := lockForShare
			if requireWriteLock {
				lockSite = lockForNoKeyUpdate
			}
			if err := lockSite(tx).Where("id = ?", spec.SiteId).Limit(1).Find(&fundingSite).Error; err != nil {
				return err
			}
			if !requireWriteLock && siteInviteAdmissionMayPause(&fundingSite) {
				// First enable may have committed between the unlocked observation
				// and SHARE lock. Retry before acquiring payer or wallet locks.
				return errRetrySiteInviteFundingLock
			}
		}
		spec.State, spec.Kind = BillingReserved, "request"
		spec.SiteInviteFunding = AdtyJSONObject[SiteInviteFundingSnapshot]{}
		if spec.SiteId > 0 && AdtyReserveSiteInviteFundingTx != nil {
			// Preserve an explicit pre-cutover decision so hourly posting never
			// has to infer a same-second request's version from CreatedAt.
			spec.SiteInviteFunding.Data = &SiteInviteFundingSnapshot{Version: SiteInviteFundingLegacy, Reason: "pre_cutover"}
		}
		spec.PayerKind, spec.PayerTeamId = "", 0
		spec.SiteOwnerUserId = 0
		if err := freezeBillingSiteOwnerTx(tx, &spec, true); err != nil {
			return err
		}
		inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&spec)
		if inserted.Error != nil {
			return inserted.Error
		}
		if err := lockForUpdate(tx).Where("operation_key = ?", spec.OperationKey).First(&result).Error; err != nil {
			return err
		}
		if result.UserId != spec.UserId || result.TokenId != spec.TokenId || result.Kind != "request" || result.State != BillingReserved {
			return ErrBillingOperationConflict
		}
		// A new session can replay the same operation key. Check the original
		// promise under the operation lock before changing any payer balance
		// or pricing fields. Never reprice or refreeze the accepted decision.
		if hold := result.SiteInviteFunding.Data; hold != nil && hold.Version == SiteInviteFundingV1 && hold.Reason == "" {
			if spec.TaskDeliveryRequired != result.TaskDeliveryRequired || int64(target) > hold.QuotaCeiling ||
				!spec.FitsSiteInvitePromise(result.SiteId, hold.QuotaCeiling) {
				return ErrBillingOperationConflict
			}
		}
		if err := freezeBillingPayerTx(tx, &result, inserted.RowsAffected == 1); err != nil {
			return err
		}
		if result.PayerKind == BillingPayerOwner && result.SiteId != spec.SiteId {
			return ErrBillingOperationConflict
		}
		saveReservation := func() error {
			if inserted.RowsAffected == 1 && AdtyReserveSiteInviteFundingTx != nil && result.SiteId > 0 {
				if err := AdtyReserveSiteInviteFundingTx(tx, &fundingSite, &result, spec.SiteInviteQuotaCeiling); err != nil {
					return err
				}
			}
			return tx.Save(&result).Error
		}
		snapshotWritten := false
		if result.SiteId != spec.SiteId || result.SiteMarkup != spec.SiteMarkup || result.SiteCostFactor != spec.SiteCostFactor {
			result.SiteId, result.SiteMarkup, result.SiteCostFactor = spec.SiteId, spec.SiteMarkup, spec.SiteCostFactor
			snapshotWritten = true
		}
		// The G.2-11 snapshot is immutable once written. Fill it only when the
		// reserved row was created without one.
		if result.PriceSnapshot == "" && spec.PriceSnapshot != "" {
			result.PriceSnapshot = spec.PriceSnapshot
			snapshotWritten = true
		}
		if snapshotWritten {
			if err := tx.Save(&result).Error; err != nil {
				return err
			}
		}
		needPositiveAdmission := requirePositiveBalance && result.ReservedQuota == 0
		if inserted.RowsAffected == 1 || target > result.ReservedQuota || needPositiveAdmission {
			if result.PayerKind == BillingPayerTeam && result.PayerTeamId > 0 {
				var team AdtyTeam
				if err := tx.Select("id", "site_id", "leader_user_id").First(&team, result.PayerTeamId).Error; err != nil {
					return err
				}
				siteID := team.SiteId
				if siteID == 0 {
					siteID = result.SiteId
				}
				if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{
					SiteID:                        siteID,
					AccountID:                     result.UserId,
					OrderRef:                      result.OperationKey,
					AllowOperatingShortfallReview: true,
				}); err != nil {
					return err
				}
				if team.LeaderUserId > 0 && team.LeaderUserId != result.UserId {
					if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{
						SiteID:                        siteID,
						AccountID:                     team.LeaderUserId,
						OrderRef:                      result.OperationKey,
						AllowOperatingShortfallReview: true,
					}); err != nil {
						return err
					}
				}
			} else {
				if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{
					SiteID:                        result.SiteId,
					AccountID:                     result.UserId,
					OrderRef:                      result.OperationKey,
					AllowOperatingShortfallReview: true,
				}); err != nil {
					return err
				}
			}
		}
		if target <= result.ReservedQuota {
			if needPositiveAdmission {
				if err := verifyPositiveBillingAdmissionTx(tx, &result); err != nil {
					return err
				}
			}
			if err := freezeBillingEarningRiskTx(tx, &result); err != nil {
				return err
			}
			return saveReservation()
		}
		delta := target - result.ReservedQuota
		if result.PayerKind == BillingPayerTeam {
			if AdtyTeamReserveHook == nil {
				return ErrBillingOperationConflict
			}
			// R4-007: Canonical lock order across billing & team lifecycle is
			// adty_teams -> users -> tokens.
			var team AdtyTeam
			if err := lockForUpdate(tx).First(&team, result.PayerTeamId).Error; err != nil {
				return err
			}
			var user User
			if err := lockForUpdate(tx).First(&user, result.UserId).Error; err != nil {
				return err
			}
			var token Token
			if result.TokenId > 0 {
				// Migration may soft-delete the accepted key; its quota facts still
				// belong to this request and do not authorize a new request.
				if err := lockForUpdate(tx.Unscoped()).First(&token, result.TokenId).Error; err != nil {
					return err
				}
				if token.UserId != result.UserId {
					return ErrBillingOperationConflict
				}
				remain, _, err := tokenQuotaBalance(&token)
				if err != nil {
					return err
				}
				if !result.TokenUnlimited && remain < delta {
					return ErrBillingTokenInsufficient
				}
			}
			handled, err := AdtyTeamReserveHook(tx, result.PayerTeamId, result.UserId, delta, result.OperationKey)
			if err != nil {
				return err
			}
			if !handled {
				return ErrBillingOperationConflict
			}
			tokenDelta := 0
			if result.TokenId > 0 {
				if err := applyTokenQuotaDeltaTx(tx.Unscoped(), &token, -delta, common.BatchUpdateEnabled && common.RedisEnabled); err != nil {
					return err
				}
				result.TokenReservedQuota += delta
				tokenDelta = -delta
			}
			result.ReservedQuota = target
			if err := freezeBillingEarningRiskTx(tx, &result); err != nil {
				return err
			}
			if tokenDelta != 0 {
				if err := recordBillingMovementTx(tx, &result, fmt.Sprintf("reserve:%d", target), 0, tokenDelta); err != nil {
					return err
				}
			}
			return saveReservation()
		}
		var user User
		if err := lockForUpdate(tx).First(&user, result.UserId).Error; err != nil {
			return err
		}
		if result.PayerKind != BillingPayerOwner {
			if expired, err := ExpireOverdueAdtyGiftBatchesForUserTx(tx, result.UserId, time.Now()); err != nil {
				return err
			} else if expired > 0 {
				if err := lockForUpdate(tx).First(&user, result.UserId).Error; err != nil {
					return err
				}
			}
		}
		balance, err := userWalletBalance(user.Quota, user.QuotaPending)
		if err != nil {
			return err
		}
		balance, err = ownerScopedWallet(tx, &result, balance)
		if err != nil {
			return err
		}
		if balance < delta {
			return ErrBillingWalletInsufficient
		}
		if result.TokenId > 0 {
			var token Token
			if err := lockForUpdate(tx).First(&token, result.TokenId).Error; err != nil {
				return err
			}
			if token.UserId != result.UserId {
				return ErrBillingOperationConflict
			}
			remain, _, err := tokenQuotaBalance(&token)
			if err != nil {
				return err
			}
			if !result.TokenUnlimited && remain < delta {
				return ErrBillingTokenInsufficient
			}
			if err := applyTokenQuotaDeltaTx(tx, &token, -delta, common.BatchUpdateEnabled && common.RedisEnabled); err != nil {
				return err
			}
			result.TokenReservedQuota += delta
		}
		if err := applyUserQuotaDeltaTx(tx, &user, -delta, common.BatchUpdateEnabled && common.RedisEnabled); err != nil {
			return err
		}
		// 补扣同样要登记分摊：结算时按「预扣 + 补扣」总额扣批次，漏登记会让
		// 实际消耗大于已登记额度。传累计 target，函数内部只补差额。
		scopedTx, err := withOwnerFundScope(tx, &result)
		if err != nil {
			return err
		}
		if err := AllocateAdtyFundAllocationsTx(scopedTx, result.UserId, result.OperationKey, int64(target), int64(balance)); err != nil {
			return err
		}
		result.ReservedQuota = target
		if err := freezeBillingEarningRiskTx(tx, &result); err != nil {
			return err
		}
		tokenDelta := 0
		if result.TokenId > 0 {
			tokenDelta = -delta
		}
		if err := recordBillingMovementTx(tx, &result, fmt.Sprintf("reserve:%d", target), -delta, tokenDelta); err != nil {
			return err
		}
		return saveReservation()
	})
	if errors.Is(err, errRetrySiteInviteFundingLock) && !forceWriteLock {
		return reserveBillingOperationCheckedWithSiteLock(spec, target, requirePositiveBalance, true)
	}
	if err != nil {
		return nil, err
	}
	refreshBillingProjections(&result)
	return &result, nil
}

func siteInviteAdmissionMayPause(site *AdtySite) bool {
	return site != nil && site.InviteFundingStartedAtUS > 0 &&
		site.ReferralRateConfig.Data != nil && site.ReferralRateConfig.Data.Enabled && !site.InviteFundingPaused &&
		!site.HasAdtySettlementHold()
}

func verifyPositiveBillingAdmissionTx(tx *gorm.DB, result *BillingOperation) error {
	if result.PayerKind == BillingPayerTeam {
		if AdtyTeamReserveHook == nil {
			return ErrBillingOperationConflict
		}
		// Canonical lock order across billing & team lifecycle: adty_teams -> users -> tokens.
		var team AdtyTeam
		if err := lockForUpdate(tx).First(&team, result.PayerTeamId).Error; err != nil {
			return err
		}
		var user User
		if err := lockForUpdate(tx).First(&user, result.UserId).Error; err != nil {
			return err
		}
		if result.TokenId > 0 {
			var token Token
			if err := lockForUpdate(tx.Unscoped()).First(&token, result.TokenId).Error; err != nil {
				return err
			}
			if token.UserId != result.UserId {
				return ErrBillingOperationConflict
			}
			remain, _, err := tokenQuotaBalance(&token)
			if err != nil {
				return err
			}
			if !result.TokenUnlimited && remain <= 0 {
				return ErrBillingTokenInsufficient
			}
		}
		handled, err := AdtyTeamReserveHook(tx, result.PayerTeamId, result.UserId, 0, result.OperationKey)
		if err != nil {
			return err
		}
		if !handled {
			return ErrBillingOperationConflict
		}
		return nil
	}
	var user User
	if err := lockForUpdate(tx).First(&user, result.UserId).Error; err != nil {
		return err
	}
	if result.PayerKind != BillingPayerOwner {
		if expired, err := ExpireOverdueAdtyGiftBatchesForUserTx(tx, result.UserId, time.Now()); err != nil {
			return err
		} else if expired > 0 {
			if err := lockForUpdate(tx).First(&user, result.UserId).Error; err != nil {
				return err
			}
		}
	}
	balance, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		return err
	}
	balance, err = ownerScopedWallet(tx, result, balance)
	if err != nil {
		return err
	}
	if balance <= 0 {
		return ErrBillingWalletInsufficient
	}
	if result.TokenId > 0 {
		var token Token
		if err := lockForUpdate(tx).First(&token, result.TokenId).Error; err != nil {
			return err
		}
		if token.UserId != result.UserId {
			return ErrBillingOperationConflict
		}
		remain, _, err := tokenQuotaBalance(&token)
		if err != nil {
			return err
		}
		if !result.TokenUnlimited && remain <= 0 {
			return ErrBillingTokenInsufficient
		}
	}
	return nil
}

// QueueBillingSettlement commits the decision before any asynchronous work.
// A refund and a successful settlement cannot both win the same reservation.
func QueueBillingSettlement(key string, target int, refund bool, streamQuota ...int) error {
	walletStream, tokenStream := 0, 0
	if len(streamQuota) != 0 {
		if len(streamQuota) != 2 {
			return ErrBillingOperationConflict
		}
		walletStream, tokenStream = streamQuota[0], streamQuota[1]
	}
	if target < 0 || walletStream < 0 || tokenStream < 0 || walletStream > common.MaxWalletQuota || tokenStream > common.MaxWalletQuota || refund && (target != 0 || walletStream != 0 || tokenStream != 0) {
		return ErrBillingOperationConflict
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		task, _, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{OperationKey: key})
		if err != nil {
			return err
		}
		if task != nil && task.BillingResolution.Data != nil {
			return ErrBillingOperationConflict
		}
		var row BillingOperation
		if err := lockForUpdate(tx).Where("operation_key = ?", key).First(&row).Error; err != nil {
			return err
		}
		state, final := BillingSettlePending, BillingSettled
		if refund {
			state, final = BillingRefundPending, BillingRefunded
		}
		if row.State != BillingReserved {
			if (row.State == state || row.State == final) && row.ActualQuota == target && row.StreamWalletQuota == walletStream && row.StreamTokenQuota == tokenStream {
				return nil
			}
			return ErrBillingOperationConflict
		}
		return tx.Model(&row).Updates(map[string]any{"actual_quota": target, "state": state, "stream_wallet_quota": walletStream, "stream_token_quota": tokenStream}).Error
	})
}

// QueueExpiredBillingRefund uses a conditional update against the heartbeat.
// An active request that renewed after the scan cannot be reclaimed.
func QueueExpiredBillingRefund(key string, cutoff int64) error {
	return DB.Model(&BillingOperation{}).Where("operation_key = ? AND state = ? AND updated_at < ? AND reference_id = 0", key, BillingReserved, cutoff).
		Updates(map[string]any{"state": BillingRefundPending, "actual_quota": 0}).Error
}

// QueueDirectBillingDelta records a stable request child operation for legacy
// direct charges and realtime chunks. Negative deltas represent a refund of
// the explicitly recorded base, never arithmetic overflow.
func QueueDirectBillingDelta(spec BillingOperation, delta int) error {
	spec.Kind, spec.State = "direct", BillingSettlePending
	spec.PayerKind, spec.PayerTeamId = "", 0
	if delta < 0 {
		if delta == -int(^uint(0)>>1)-1 {
			return ErrBillingOperationConflict
		}
		spec.ReservedQuota = -delta
		if spec.TokenId > 0 {
			spec.TokenReservedQuota = -delta
		}
	} else {
		spec.ActualQuota = delta
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := freezeBillingSiteOwnerTx(tx, &spec, true); err != nil {
			return err
		}
		inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&spec)
		if inserted.Error != nil || inserted.RowsAffected == 0 {
			return inserted.Error
		}
		if err := freezeBillingPayerTx(tx, &spec, delta >= 0); err != nil {
			return err
		}
		return tx.Save(&spec).Error
	}); err != nil {
		return err
	}
	existing, err := GetBillingOperation(spec.OperationKey)
	if err != nil {
		return err
	}
	if existing.UserId != spec.UserId || existing.TokenId != spec.TokenId || existing.Kind != spec.Kind || existing.ActualQuota != spec.ActualQuota || existing.ReservedQuota != spec.ReservedQuota {
		return ErrBillingOperationConflict
	}
	return nil
}

// QueueTaskBillingOperation preserves the final target and normalized pricing
// snapshot independently of optional logs. The task row is re-read on apply.
func QueueTaskBillingOperation(task *Task, target int, refund bool) (string, error) {
	return QueueTaskBillingOperationTx(DB, task, target, refund)
}

func QueueTaskBillingOperationTx(db *gorm.DB, task *Task, target int, refund bool) (string, error) {
	if task == nil || task.ID == 0 || target < 0 {
		return "", ErrBillingOperationConflict
	}
	stage := fmt.Sprintf("adjust:%d", target)
	if refund {
		stage = "refund"
	}
	row := BillingOperation{OperationKey: fmt.Sprintf("task:%d:%s", task.ID, stage), UserId: task.UserId,
		TokenId: task.PrivateData.TokenId, Kind: "task", ReferenceId: task.ID, ActualQuota: target, State: BillingSettlePending,
		EarningRootKey: task.PrivateData.BillingOperationKey}
	if refund {
		row.State = BillingRefundPending
	}
	if bc := task.PrivateData.BillingContext; bc != nil {
		row.SiteId, row.SiteMarkup, row.SiteCostFactor = bc.SiteId, bc.SiteMarkup, bc.SiteCostFactor
		row.SiteOwnerUserId = bc.SiteOwnerUserId
		if encoded, err := EncodeRequestPriceSnapshot(bc.PriceSnapshot); err != nil {
			return "", err
		} else if encoded != "" {
			row.PriceSnapshot = encoded
		}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		current, _, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{TaskID: task.ID})
		if err != nil {
			return err
		}
		if current.BillingResolution.Data != nil {
			return ErrBillingOperationConflict
		}
		if err := freezeBillingPayerTx(tx, &row, false); err != nil {
			return err
		}
		if err := freezeBillingTokenUnlimitedTx(tx, &row); err != nil {
			return err
		}
		if err := freezeBillingSiteOwnerTx(tx, &row, false); err != nil {
			return err
		}
		if bc := task.PrivateData.BillingContext; bc != nil {
			snapshot := *bc
			snapshot.SiteOwnerUserId = row.SiteOwnerUserId
			encoded, err := common.Marshal(snapshot)
			if err != nil {
				return err
			}
			row.BillingContext = string(encoded)
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	})
	return row.OperationKey, err
}

func QueueMidjourneyBillingOperation(task *Midjourney, refund bool) (string, error) {
	return QueueMidjourneyBillingOperationTx(DB, task, refund)
}

func QueueMidjourneyBillingOperationTx(db *gorm.DB, task *Midjourney, refund bool) (string, error) {
	if task == nil || task.Id == 0 {
		return "", ErrBillingOperationConflict
	}
	key, kind, state, target := task.BillingOperationKey, "mj_charge", BillingSettlePending, task.Quota
	if key == "" {
		key = fmt.Sprintf("mj:%d:charge", task.Id)
	}
	if refund {
		key, kind, state, target = fmt.Sprintf("mj:%d:refund", task.Id), "mj_refund", BillingRefundPending, 0
	}
	row := BillingOperation{OperationKey: key, UserId: task.UserId, TokenId: task.TokenId, Kind: kind, ReferenceId: int64(task.Id),
		ActualQuota: target, State: state, SiteId: task.BillingSiteId, SiteMarkup: task.BillingSiteMarkup, SiteCostFactor: task.BillingSiteCostFactor,
		EarningRootKey: task.BillingOperationKey, PriceSnapshot: task.BillingPriceSnapshot,
		PayerKind: task.BillingPayerKind, PayerTeamId: task.BillingPayerTeamId}
	row.SiteOwnerUserId = task.BillingSiteOwnerUserId
	err := db.Transaction(func(tx *gorm.DB) error {
		current, _, err := LockTaskBillingReviewTx(tx, TaskBillingTarget{TaskID: int64(task.Id)})
		if err != nil {
			return err
		}
		if current.BillingResolution.Data != nil {
			return ErrBillingOperationConflict
		}
		if !refund {
			var existing []BillingOperation
			if err := lockForUpdate(tx).Where("operation_key = ?", key).Limit(1).Find(&existing).Error; err != nil {
				return err
			}
			if len(existing) > 0 {
				cur := existing[0]
				if cur.UserId != task.UserId {
					return ErrBillingOperationConflict
				}
				if cur.State == BillingReserved {
					updates := map[string]any{
						"kind":         "mj_charge",
						"reference_id": int64(task.Id),
						"actual_quota": target,
						"state":        BillingSettlePending,
					}
					if cur.EarningRootKey == "" {
						updates["earning_root_key"] = key
					}
					return tx.Model(&cur).Updates(updates).Error
				}
				return nil
			}
		}
		if err := freezeBillingPayerTx(tx, &row, false); err != nil {
			return err
		}
		if err := freezeBillingTokenUnlimitedTx(tx, &row); err != nil {
			return err
		}
		if err := freezeBillingSiteOwnerTx(tx, &row, false); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	})
	return key, err
}
