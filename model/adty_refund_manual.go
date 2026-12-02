package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"strings"
)

// AdtyRefundActor captures the authenticated operator's identity, role, PAT
// status, and optional subsite-owner scope for manual refund operations (R11-003).
type AdtyRefundActor struct {
	OperatorID      int
	Role            int
	DenyAdminTarget bool
	OwnerSiteID     int
}

func adtyRefundActorFromScope(operatorID int, ownerSiteID []int) AdtyRefundActor {
	actor := AdtyRefundActor{OperatorID: operatorID}
	if len(ownerSiteID) == 1 {
		actor.OwnerSiteID = ownerSiteID[0]
	} else if len(ownerSiteID) > 1 {
		actor.OwnerSiteID = -1
	}
	return actor
}

// R4-006 / R11-003: Lock AdtySite BEFORE PaymentOrder when an owner route
// or subsite order is involved, preserving global canonical lock order:
// AdtySite -> PaymentOrder -> (AdtyTeam ->) User -> AdtyManualRefund -> earnings -> margin -> operating.
func lockAdtyRefundOrderForActorTx(tx *gorm.DB, tradeNo string, actor AdtyRefundActor) (*PaymentOrder, error) {
	if actor.OwnerSiteID < 0 {
		return nil, common.NewMessage("No permission to perform this action")
	}
	if actor.OwnerSiteID > 0 {
		var site AdtySite
		if err := lockForUpdate(tx).Where("id = ? AND owner_user_id = ? AND status = ?", actor.OwnerSiteID, actor.OperatorID,
			AdtySiteStatusActive).First(&site).Error; err != nil {
			return nil, common.NewMessage("No permission to perform this action")
		}
		var user User
		if err := tx.Select("id", "status").First(&user, actor.OperatorID).Error; err != nil {
			return nil, err
		}
		if user.Status != common.UserStatusEnabled {
			return nil, common.NewMessage("No permission to perform this action")
		}
	} else {
		// R6-018: Root/Admin manual refunds also lock AdtySite BEFORE PaymentOrder
		// when the order belongs to a subsite, matching CompleteAdtyTopUpTx and
		// coverAdtySiteInviteCommissionTx canonical lock order.
		var hint PaymentOrder
		if err := tx.Select("site_id").Where("trade_no = ?", tradeNo).Limit(1).Find(&hint).Error; err != nil {
			return nil, err
		}
		if hint.SiteId > 0 {
			var site AdtySite
			if err := lockForUpdate(tx).Select("id").Where("id = ?", hint.SiteId).Limit(1).Find(&site).Error; err != nil {
				return nil, err
			}
		}
	}
	ext, err := lockPaymentOrderTx(tx, tradeNo)
	if err != nil {
		return nil, err
	}
	if actor.OwnerSiteID > 0 {
		if ext.SiteId != actor.OwnerSiteID || ext.IsOwnerBusiness() {
			return nil, common.NewMessage("No permission to perform this action")
		}
		// P1-01: Pre-lock AdtyTeam and [inviter, ext.UserId] in ascending user_id order
		// on the site-owner path too, matching Root/Admin and Reclaim lock order.
		if ext.TeamId > 0 {
			if hasTeam, tblErr := AdtyTableExists(tx, &AdtyTeam{}); tblErr != nil {
				return nil, tblErr
			} else if hasTeam {
				var team AdtyTeam
				if err := lockForUpdate(tx).Select("id").Where("id = ?", ext.TeamId).Limit(1).Find(&team).Error; err != nil {
					return nil, err
				}
			}
		} else {
			var inviterID int
			if hasSiteInviteCommTable, tblErr := AdtyTableExists(tx, &ReferralCommission{}); tblErr != nil {
				return nil, tblErr
			} else if hasSiteInviteCommTable {
				var commStub ReferralCommission
				if err := tx.Select("affiliate_user_id").Where("program_kind = ? AND source_trade_no = ?", ReferralProgramSiteInvite, ext.TradeNo).Limit(1).Find(&commStub).Error; err != nil {
					return nil, err
				}
				if commStub.AffiliateUserId > 0 && commStub.AffiliateUserId != ext.UserId {
					inviterID = commStub.AffiliateUserId
				}
			}
			if inviterID > 0 && inviterID < ext.UserId {
				var inv User
				if err := lockForUpdate(tx).Select("id").Where("id = ?", inviterID).Limit(1).Find(&inv).Error; err != nil {
					return nil, err
				}
			}
			var target User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", ext.UserId).Limit(1).Find(&target).Error; err != nil {
				return nil, err
			}
			if inviterID > ext.UserId {
				var inv User
				if err := lockForUpdate(tx).Select("id").Where("id = ?", inviterID).Limit(1).Find(&inv).Error; err != nil {
					return nil, err
				}
			}
		}
		return ext, nil
	}
	// B2-P1-05: Always pre-lock AdtyTeam / [inviter, target] User rows in ascending
	// user_id order BEFORE locking AdtyManualRefund, even when actor is the zero
	// struct (CompleteAdtyTopUpManualRefund), eliminating the AB-BA deadlock cycle
	// against reclaim. Also remove the retired source_type='topup' main-site query.
	if ext.TeamId > 0 {
		hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
		if err != nil {
			return nil, err
		}
		if hasTeamTable {
			var team AdtyTeam
			if err := lockForUpdate(tx).Select("id").Where("id = ?", ext.TeamId).Limit(1).Find(&team).Error; err != nil {
				return nil, err
			}
		}
	}
	var inviterID int
	if ext.TeamId == 0 {
		hasCommTable, err := AdtyTableExists(tx, &ReferralCommission{})
		if err != nil {
			return nil, err
		}
		if hasCommTable {
			var commStub ReferralCommission
			if ext.SiteId > 0 {
				if err := tx.Select("affiliate_user_id").Where("program_kind = ? AND source_trade_no = ?", ReferralProgramSiteInvite, ext.TradeNo).Limit(1).Find(&commStub).Error; err != nil {
					return nil, err
				}
			} else {
				// R9-P2-07: Pre-lock legacy R-49-pre main-site topup affiliate in ascending
				// user_id order BEFORE AdtyManualRefund so adtyReferralAfterRefundTx never
				// back-locks User descending after AdtyManualRefund.
				if err := tx.Select("affiliate_user_id").
					Where("program_kind IN ? AND source_type = ? AND source_trade_no = ?",
						[]string{"", ReferralProgramMain}, "topup", ext.TradeNo).
					Limit(1).Find(&commStub).Error; err != nil {
					return nil, err
				}
			}
			if commStub.AffiliateUserId > 0 && commStub.AffiliateUserId != ext.UserId {
				inviterID = commStub.AffiliateUserId
			}
		}
	}
	checkActorPerm := actor.Role > 0 || actor.DenyAdminTarget
	if ext.TeamId == 0 || checkActorPerm {
		if inviterID > 0 && inviterID < ext.UserId {
			var inviter User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", inviterID).Limit(1).Find(&inviter).Error; err != nil {
				return nil, err
			}
		}
		var target User
		if err := lockForUpdate(tx).Select("id", "role").First(&target, ext.UserId).Error; err != nil {
			if checkActorPerm || !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
		if inviterID > ext.UserId {
			var inviter User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", inviterID).Limit(1).Find(&inviter).Error; err != nil {
				return nil, err
			}
		}
		if checkActorPerm {
			if actor.OperatorID > 0 && actor.OperatorID == target.Id {
				return nil, ErrUserQuotaPermission
			}
			if actor.Role > 0 && actor.Role != common.RoleRootUser && actor.Role <= target.Role {
				return nil, ErrUserQuotaPermission
			}
			if actor.DenyAdminTarget && target.Role >= common.RoleAdminUser {
				return nil, ErrAdminTargetSessionRequired
			}
		}
	}
	return ext, nil
}

func AdtyExternalRefundOffsetForRowsTx(tx *gorm.DB, ext *PaymentOrder, rows []AdtyManualRefund) (int64, error) {
	return adtyExternalRefundOffsetForRowsTx(tx, ext, rows, 0, 0)
}

func adtyComputeManualRefundOccupancyTx(tx *gorm.DB, ext *PaymentOrder, rows []AdtyManualRefund, extraHeld int64) (*AdtyManualRefundOccupancy, error) {
	return adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, ext, rows, extraHeld, 0, 0)
}

func adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx *gorm.DB, ext *PaymentOrder, rows []AdtyManualRefund, extraHeld, extraReconcileOrphanID, extraReconcileQuota int64) (*AdtyManualRefundOccupancy, error) {
	held, unknown := adtySumManualRefundOccupancy(rows)
	externalOffset, err := adtyExternalRefundOffsetForRowsTx(tx, ext, rows, extraReconcileOrphanID, extraReconcileQuota)
	if err != nil {
		return nil, err
	}
	return adtyBuildManualRefundOccupancy(ext, held+extraHeld, unknown, externalOffset), nil
}

// adtyCheckManualRefundReconcileActor enforces that external-reversal
// orphan-reconciliation refunds on subsites are exclusively mutated by Root
// (never by subsite owners or non-Root main-site admins) (R13-005 / R14-003).
func adtyCheckManualRefundReconcileActor(row *AdtyManualRefund, ext *PaymentOrder, actor AdtyRefundActor) error {
	if row == nil || row.ReconcileOrphanId <= 0 {
		return nil
	}
	if actor.OwnerSiteID != 0 {
		return ErrUserQuotaPermission
	}
	if actor.Role > 0 && actor.Role != common.RoleRootUser && ext != nil && ext.SiteId != 0 {
		return ErrUserQuotaPermission
	}
	return nil
}

// adtyValidateReconcileOrphanTx locks and verifies a pending_review external
// reversal orphan event bound to a manual refund reconciling it (R8-009 / R9-015 / R9-016).
// Returns the remaining reconcilable quota capacity on this orphan (excluding currentRefundID).
// Caller must already hold the canonical order lock (AdtySite -> PaymentOrder).
func adtyValidateReconcileOrphanTx(tx *gorm.DB, ext *PaymentOrder, rows []AdtyManualRefund, currentRefundID string, orphanID, currentRequestQuota int64) (int64, error) {
	if orphanID <= 0 {
		return 0, nil
	}
	// R14-026: Non-locking pre-check prevents AB-BA deadlock on (PaymentOrphanEvent, User)
	// when a request binds an orphan belonging to another order of the same user.
	var observed PaymentOrphanEvent
	if err := tx.Select("id", "provider", "reference_id").Where("id = ?", orphanID).First(&observed).Error; err != nil {
		return 0, err
	}
	if observed.ReferenceID != ext.TradeNo || !strings.EqualFold(observed.Provider, ext.Provider) {
		return 0, ErrPaymentMethodMismatch
	}
	orphan, err := LockPaymentOrphanTx(tx, orphanID)
	if err != nil {
		return 0, err
	}
	if orphan.ReferenceID != ext.TradeNo || !strings.EqualFold(orphan.Provider, ext.Provider) {
		return 0, ErrPaymentMethodMismatch
	}
	if orphan.Status != PaymentOrphanStatusPendingReview || !isExternalReversalEventType(orphan.EventID, orphan.EventType) {
		return 0, common.NewMessage("This external reversal event cannot be reconciled by a manual refund")
	}
	reviewByID := map[int64]PaymentOrphanReview{}
	for _, storedRev := range orphan.Reviews {
		r := storedRev.ToModel()
		reviewByID[r.ID] = r
	}
	if orphan.ReviewID > 0 {
		if rev, ok := reviewByID[orphan.ReviewID]; ok {
			if rev.Status == PaymentOrphanStatusDismissed || rev.Status == PaymentOrphanStatusNeverCredited || !rev.ExternalAmount.IsPositive() {
				return 0, common.NewMessage("This external reversal event cannot be reconciled by a manual refund")
			}
		}
	}
	orphanCap, err := adtyOrphanAuthorizedReconcileQuota(ext, *orphan, reviewByID)
	if err != nil {
		return 0, err
	}
	if orphanCap <= 0 {
		return 0, common.NewMessage("This external reversal event cannot be reconciled by a manual refund")
	}
	// External reversal amounts are cumulative per order, never additive across
	// duplicate/sibling reversal notifications. Bound reconciliation by both the
	// target orphan cap and order-wide (maxExternalQuota - ext.RefundQuota - otherActive) (R10-018).
	maxExternalQuota := orphanCap
	var siblingEvents []PaymentOrphanEvent
	if err := tx.Where("reference_id = ? AND status IN ?", ext.TradeNo, []string{PaymentOrphanStatusPendingReview, PaymentOrphanStatusRefunded}).
		Order("id ASC").Find(&siblingEvents).Error; err != nil {
		return 0, err
	}
	// R7-P1-06: Merge inline Reviews from every sibling orphan event so each sibling's
	// ReviewID resolves to its reviewed ExternalAmount instead of falling back to full face.
	for _, ev := range siblingEvents {
		for _, storedRev := range ev.Reviews {
			r := storedRev.ToModel()
			reviewByID[r.ID] = r
		}
	}
	for _, ev := range siblingEvents {
		q, err := adtyOrphanAuthorizedReconcileQuota(ext, ev, reviewByID)
		if err != nil {
			return 0, err
		}
		if q > maxExternalQuota {
			maxExternalQuota = q
		}
	}
	var boundSameOrphan, otherActiveReconcile int64
	for _, other := range rows {
		if other.RefundId == currentRefundID || other.Status == AdtyManualRefundStatusTerminated {
			continue
		}
		if other.ReconcileOrphanId == orphanID {
			boundSameOrphan += other.RequestQuota
		}
		if other.ReconcileOrphanId > 0 && other.Status != AdtyManualRefundStatusCompleted {
			otherActiveReconcile += other.RequestQuota
		}
	}
	sameOrphanAvail := orphanCap - boundSameOrphan
	orderWideAvail := maxExternalQuota - ext.RefundQuota - otherActiveReconcile
	avail := min(sameOrphanAvail, orderWideAvail)
	if avail <= 0 || (currentRequestQuota > 0 && currentRequestQuota > avail) {
		return 0, common.NewMessage("Refund amount exceeds the verified external reversal amount")
	}
	return avail, nil
}

// moveCustomerRefundOperatingTx atomically adjusts a subsite's operating wallet
// when reclaiming or releasing ordinary personal subsite customer principal
// (R1-005 / R1-006 / A.11 / DEC-004).
func moveCustomerRefundOperatingTx(tx *gorm.DB, ext *PaymentOrder, row *AdtyManualRefund, quota int64, operatorID int, release bool) error {
	if tx == nil || ext == nil || row == nil || ext.SiteId <= 0 || ext.TeamId > 0 || quota <= 0 {
		return nil
	}
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
		return err
	}
	hasWalletTable, err := AdtyTableExists(tx, &AdtySiteWallet{})
	if err != nil {
		return err
	}
	hasWalletLedgerTable, err := AdtyTableExists(tx, &AdtySiteWalletLedger{})
	if err != nil {
		return err
	}
	if !hasWalletTable || !hasWalletLedgerTable {
		return nil
	}
	// R3-015: Once a subsite has closed and migrated customer principal lots to site_id=0,
	// its operating wallet has already been debited for those lots; skip touching it again.
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return err
	}
	if hasSiteTable {
		var site AdtySite
		if err := tx.Select("id", "status").Where("id = ?", ext.SiteId).Limit(1).Find(&site).Error; err != nil {
			return err
		}
		if site.Status == AdtySiteStatusClosed {
			return nil
		}
	}
	hasFundBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return err
	}
	if hasFundBatchTable {
		var batch AdtyFundBatch
		if err := tx.Select("id", "site_id").
			Where("user_id = ? AND source = ? AND kind = ?", ext.UserId, ext.TradeNo, AdtyFundBatchKindPrincipal).
			Limit(1).Find(&batch).Error; err != nil {
			return err
		}
		if batch.Id > 0 && batch.SiteId != nil && *batch.SiteId == 0 {
			return nil
		}
	}
	usd := decimal.NewFromInt(quota).Div(common.QuotaPerUnitDecimal())
	if !usd.IsPositive() {
		return nil
	}
	kind := "customer_topup_refund"
	delta := usd.Neg()
	if release {
		kind = "customer_topup_refund_release"
		delta = usd
	}
	idemKey := kind + ":" + row.RefundId
	var existing int64
	if err := tx.Model(&AdtySiteWalletLedger{}).Where("idempotency_key = ?", idemKey).Count(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	var wallet AdtySiteWallet
	res := lockForUpdate(tx).Where("site_id = ? AND kind = ?", ext.SiteId, AdtySiteWalletOperating).Limit(1).Find(&wallet)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return common.NewMessage("Site operating wallet not found")
	}
	before := wallet.Balance
	after := before.Add(delta)
	if !release && after.LessThan(wallet.FrozenUSD) {
		return common.NewMessage("Site operating wallet balance is insufficient for principal refund")
	}
	if err := tx.Model(&wallet).Update("balance", after).Error; err != nil {
		return err
	}
	return tx.Create(&AdtySiteWalletLedger{
		SiteId:         ext.SiteId,
		WalletId:       wallet.Id,
		WalletKind:     wallet.Kind,
		Delta:          delta,
		BalanceBefore:  before,
		BalanceAfter:   after,
		Type:           kind,
		RefType:        "topup",
		RefId:          ext.TradeNo,
		OperatorId:     operatorID,
		Reason:         row.Reason,
		IdempotencyKey: idemKey,
	}).Error
}

// releaseCustomerManualRefundTx atomically restores an ordinary personal
// customer's reclaimed principal, fund batch, ledger, and subsite operating
// wallet when a manual refund is terminated after internal reclaim (R1-006).
func releaseCustomerManualRefundTx(tx *gorm.DB, ext *PaymentOrder, row *AdtyManualRefund, operatorID int) (bool, error) {
	if tx == nil || ext == nil || row == nil || ext.TeamId > 0 || row.ReclaimedAt == 0 || row.DeductedPrincipalQuota <= 0 {
		return false, nil
	}
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
		return false, err
	}
	releaseKey := "customer_refund_release:" + row.RefundId
	if existing, err := FindAdtyLedgerByIdemKeyTx(tx, releaseKey); err != nil {
		return false, err
	} else if existing != nil {
		return false, nil
	}
	var user User
	if err := lockForUpdate(tx).First(&user, ext.UserId).Error; err != nil {
		return false, err
	}
	before, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		return false, err
	}
	if err := applyUserQuotaDeltaTx(tx, &user, int(row.DeductedPrincipalQuota), false); err != nil {
		return false, err
	}
	hasFundBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return false, err
	}
	if hasFundBatchTable {
		var lots []AdtyFundBatch
		if err := lockForUpdate(tx).Where("user_id = ? AND source = ? AND kind = ?", ext.UserId, ext.TradeNo, AdtyFundBatchKindPrincipal).
			Order("id ASC").Find(&lots).Error; err != nil {
			return false, err
		}
		remaining := row.DeductedPrincipalQuota
		for i := range lots {
			if remaining <= 0 {
				break
			}
			room := lots[i].Original - lots[i].Remaining
			if room <= 0 {
				continue
			}
			restore := min(room, remaining)
			if err := tx.Model(&AdtyFundBatch{}).Where("id = ?", lots[i].Id).
				Update("remaining", gorm.Expr("remaining + ?", restore)).Error; err != nil {
				return false, err
			}
			remaining -= restore
		}
		if remaining > 0 {
			return false, common.NewMessage("Original principal fund batch cannot accommodate refund restoration")
		}
	}
	ledger := adtyManualRefundLedger(ext.UserId, -row.DeductedPrincipalQuota, int64(before), ext.TradeNo,
		row.Reason+" [refund release: "+row.RefundId+"]", operatorID, releaseKey)
	if err := InsertAdtyLedgerTx(tx, ledger); err != nil {
		return false, err
	}
	if err := moveCustomerRefundOperatingTx(tx, ext, row, row.DeductedPrincipalQuota, operatorID, true); err != nil {
		return false, err
	}
	return true, nil
}

// CumulativeGiftReclaim is this refund's gift recovery:
// gift * min(cumulativeRefundedPrincipal / originalPrincipal, 1) minus earlier recoveries.
// cumulativeRefundedPrincipal must be completed refund principal (S) only.
func CumulativeGiftReclaim(gift, principal, refundedBefore, refundNow decimal.Decimal) decimal.Decimal {
	if !gift.IsPositive() || !principal.IsPositive() || !refundNow.IsPositive() {
		return decimal.Zero
	}
	ratio := func(refunded decimal.Decimal) decimal.Decimal {
		if refunded.IsNegative() {
			return decimal.Zero
		}
		value := refunded.Div(principal)
		if value.GreaterThan(decimal.NewFromInt(1)) {
			return decimal.NewFromInt(1)
		}
		return value
	}
	return gift.Mul(ratio(refundedBefore.Add(refundNow)).Sub(ratio(refundedBefore))).Round(8)
}

// ManualRefundUSDQuota converts an admin-entered USD amount into principal quota.
// occupiedUSD is S+H+U already occupying the original order's paid principal L.
func ManualRefundUSDQuota(faceUSD, occupiedUSD, requestUSD decimal.Decimal) (int64, error) {
	if !requestUSD.IsPositive() {
		return 0, common.NewMessage("Refund amount must be positive")
	}
	remaining := faceUSD.Sub(occupiedUSD)
	if requestUSD.GreaterThan(remaining) {
		return 0, common.NewMessage("Refund amount exceeds the remaining principal")
	}
	quota, err := common.WalletQuotaFromDecimalStrict(requestUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	if quota <= 0 {
		return 0, common.NewMessage("Refund amount must be positive")
	}
	return int64(quota), nil
}

// AdtyRefundPageFacts is the recorded refund-page check. Amounts come from the
// order and its fund lots. A blank lot field means that lot was not recorded.
type AdtyRefundTeamRelease struct {
	LedgerID  int64  `json:"ledger_id"`
	AmountUSD string `json:"amount_usd"`
}

type AdtyRefundPageFacts struct {
	TeamID             int64                            `json:"team_id,omitempty"`
	TeamLotID          int64                            `json:"team_lot_id,omitempty"`
	TeamReleases       map[string]AdtyRefundTeamRelease `json:"team_releases,omitempty"`
	TeamReleaseReviews map[string]bool                  `json:"team_release_reviews,omitempty"`

	TeamPrincipalReviewRequired bool                             `json:"team_principal_review_required,omitempty"`
	TradeNo                     string                           `json:"trade_no"`
	SiteId                      int                              `json:"site_id"`
	UserId                      int                              `json:"user_id"`
	FaceUSD                     string                           `json:"face_usd"`
	PayCurrency                 string                           `json:"pay_currency"`
	PaidAmount                  string                           `json:"paid_amount"`
	PaidCurrency                string                           `json:"paid_currency"`
	OrderRate                   string                           `json:"order_rate"`
	PrincipalConsumedUSD        string                           `json:"principal_consumed_usd,omitempty"`
	PrincipalRemainingUSD       string                           `json:"principal_remaining_usd,omitempty"`
	PendingQuota                int64                            `json:"pending_quota"`
	RefundOccupiedQuota         int64                            `json:"refund_occupied_quota"`
	RefundCompletedQuota        int64                            `json:"refund_completed_quota"`
	RefundInProgressQuota       int64                            `json:"refund_in_progress_quota"`
	RefundUnknownQuota          int64                            `json:"refund_unknown_quota"`
	RefundExternalOffsetQuota   int64                            `json:"refund_external_offset_quota"`
	RefundRemainingQuota        int64                            `json:"refund_remaining_quota"`
	RefundCompletedUSD          string                           `json:"refund_completed_usd,omitempty"`
	RefundInProgressUSD         string                           `json:"refund_in_progress_usd,omitempty"`
	RefundUnknownUSD            string                           `json:"refund_unknown_usd,omitempty"`
	RefundExternalOffsetUSD     string                           `json:"refund_external_offset_usd,omitempty"`
	RefundRemainingUSD          string                           `json:"refund_remaining_usd,omitempty"`
	ManualShortfallQuota        int64                            `json:"manual_shortfall_quota"`
	ManualShortfallUSD          string                           `json:"manual_shortfall_usd,omitempty"`
	BonusUSD                    string                           `json:"bonus_usd"`
	BonusUsedQuota              int64                            `json:"bonus_used_quota"`
	BonusRemainingQuota         int64                            `json:"bonus_remaining_quota"`
	CumulativeRefundUSD         string                           `json:"cumulative_refund_usd"`
	ForeignReference            string                           `json:"foreign_reference,omitempty"`
	RefundProof                 string                           `json:"refund_proof,omitempty"`
	Commission                  *AdtySiteCommissionRefundPreview `json:"commission,omitempty"`
	ManualRefunds               []AdtyManualRefund               `json:"manual_refunds,omitempty"`
	Occupancy                   *AdtyManualRefundOccupancy       `json:"occupancy,omitempty"`
}

// LoadAdtyRefundPageFacts reads the order, its fund lots, the customer's
// in-flight precharge, official occupancy, and the site-invite commission
// breakdown. requestUSD, when positive, adds the foreign reference and the
// expected commission split as if this incremental refund later completes.
// In-progress and unknown occupancy is not included in that ratio preview.
// It does not write.
func LoadAdtyRefundPageFacts(tradeNo string, requestUSD decimal.Decimal) (*AdtyRefundPageFacts, error) {
	return LoadAdtyRefundPageFactsWithReconcile(tradeNo, requestUSD, 0)
}

// LoadAdtyRefundPageFactsWithReconcile reads the order refund page facts and,
// when reconcileOrphanID > 0, previews the occupancy and commission split as if
// the requested refund is bound to that pending_review external reversal orphan.
// It does not write.
func LoadAdtyRefundPageFactsWithReconcile(tradeNo string, requestUSD decimal.Decimal, reconcileOrphanID int64) (*AdtyRefundPageFacts, error) {
	tradeNo = strings.TrimSpace(tradeNo)
	if tradeNo == "" || reconcileOrphanID < 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	var ext PaymentOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&ext).Error; err != nil {
		return nil, err
	}
	if ext.IsOwnerMargin() {
		return nil, common.NewMessage("Margin top-up orders cannot be refunded through customer refund")
	}
	var user User
	if ext.TeamId == 0 {
		if err := DB.Select("id", "quota", "quota_pending").First(&user, ext.UserId).Error; err != nil {
			return nil, err
		}
	}
	if err := adtyRequireManualRefundTable(DB); err != nil {
		return nil, err
	}
	var refunds []AdtyManualRefund
	if err := DB.Where("trade_no = ?", tradeNo).Order("id").Find(&refunds).Error; err != nil {
		return nil, err
	}
	var availOrphanCap int64
	var occupancy *AdtyManualRefundOccupancy
	var err error
	if reconcileOrphanID > 0 {
		err = DB.Transaction(func(tx *gorm.DB) error {
			capVal, valErr := adtyValidateReconcileOrphanTx(tx, &ext, refunds, "", reconcileOrphanID, 0)
			if valErr != nil {
				return valErr
			}
			availOrphanCap = capVal
			occupancy, valErr = adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, &ext, refunds, 0, reconcileOrphanID, availOrphanCap)
			return valErr
		})
	} else {
		occupancy, err = adtyComputeManualRefundOccupancyTx(DB, &ext, refunds, 0)
	}
	if err != nil {
		return nil, err
	}
	var shortfall int64
	for _, row := range refunds {
		shortfall += row.ShortfallQuota
	}
	facts := &AdtyRefundPageFacts{
		TradeNo: tradeNo, SiteId: ext.SiteId, UserId: ext.UserId,
		FaceUSD: ext.FaceUSD.String(), PayCurrency: ext.PayCurrency,
		PaidAmount: ext.PaidAmount.String(), PaidCurrency: ext.PaidCurrency,
		OrderRate: ext.PriceSnapshot.String(), PendingQuota: int64(user.QuotaPending),
		RefundOccupiedQuota:       occupancy.OccupiedQuota,
		RefundCompletedQuota:      occupancy.CompletedQuota,
		RefundInProgressQuota:     occupancy.InProgressQuota,
		RefundUnknownQuota:        occupancy.UnknownQuota,
		RefundExternalOffsetQuota: occupancy.ExternalOffsetQuota,
		RefundRemainingQuota:      occupancy.RemainingQuota,
		RefundCompletedUSD:        occupancy.CompletedUSD,
		RefundInProgressUSD:       occupancy.InProgressUSD,
		RefundUnknownUSD:          occupancy.UnknownUSD,
		RefundExternalOffsetUSD:   occupancy.ExternalOffsetUSD,
		RefundRemainingUSD:        occupancy.RemainingUSD,
		ManualShortfallQuota:      shortfall,
		ManualShortfallUSD:        adtyQuotaUSDString(shortfall),
		BonusUSD:                  ext.BonusUSD.String(),
		CumulativeRefundUSD:       occupancy.CompletedUSD,
		RefundProof:               ext.RefundProof,
		ManualRefunds:             refunds,
		Occupancy:                 occupancy,
	}
	if ext.TeamId > 0 {
		facts.TeamID = ext.TeamId
		ids := make([]string, 0, len(refunds))
		for _, row := range refunds {
			if row.Status == AdtyManualRefundStatusTerminated {
				ids = append(ids, row.RefundId)
			}
		}
		if len(ids) > 0 {
			var rawLedgers []AdtyBalanceLedger
			if err := DB.Where("owner_type=? AND owner_id=? AND type=? AND ref_id IN ?", AdtyBalanceOwnerTeam, ext.TeamId, "refund_release", ids).Find(&rawLedgers).Error; err != nil {
				return nil, err
			}
			facts.TeamReleases = map[string]AdtyRefundTeamRelease{}
			for _, raw := range rawLedgers {
				entry := raw.ToAdtyTeamLedger()
				facts.TeamReleases[entry.RefId] = AdtyRefundTeamRelease{entry.Id, adtyQuotaUSDString(entry.DeltaQuota)}
			}
			var reviews []string
			if err := DB.Model(&AdtyAnomalyDisposition{}).Where("team_id=? AND kind=? AND ref IN ? AND status<>?", ext.TeamId, "team_refund_release_review", ids, "closed").Pluck("ref", &reviews).Error; err != nil {
				return nil, err
			}
			facts.TeamReleaseReviews = map[string]bool{}
			for _, id := range reviews {
				facts.TeamReleaseReviews[id] = true
			}
		}
		var lot AdtyFundBatch
		q := DB.Where("owner_type = ? AND owner_id = ? AND kind = ? AND source = ?", AdtyBalanceOwnerTeam, ext.TeamId, "topup", tradeNo).Limit(1).Find(&lot)
		if q.Error != nil {
			return nil, q.Error
		}
		if q.RowsAffected > 0 {
			facts.TeamLotID = lot.Id
			held, err := adtyTeamLotReserved(DB, lot.Id)
			if err != nil {
				return nil, err
			}
			facts.PendingQuota = held
			facts.PrincipalConsumedUSD = adtyQuotaUSDString(lot.Original - lot.Remaining - lot.Reclaimed - held)
			facts.PrincipalRemainingUSD = adtyQuotaUSDString(lot.Remaining)
		} else {
			facts.PendingQuota = 0
			facts.TeamPrincipalReviewRequired = true
		}
	}
	if ext.TeamId == 0 {
		var lots []AdtyFundBatch
		if err := DB.Where("user_id = ? AND source = ?", ext.UserId, tradeNo).Find(&lots).Error; err != nil {
			return nil, err
		}
		heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(DB, ext.UserId)
		if err != nil {
			return nil, err
		}
		var alreadyRefundedPrincipal int64
		for _, row := range refunds {
			if row.Status != AdtyManualRefundStatusTerminated && row.ReclaimedAt > 0 && row.DeductedPrincipalQuota > 0 {
				alreadyRefundedPrincipal += row.DeductedPrincipalQuota
			}
		}
		var principalOriginal, principalRemaining, heldPrincipal, bonusOriginal, bonusRemaining int64
		var sawPrincipal, sawBonus bool
		for _, lot := range lots {
			switch lot.Kind {
			case AdtyFundBatchKindPrincipal:
				principalOriginal += lot.Original
				held := max(int64(0), heldByBatch[lot.Id])
				if held > lot.Remaining {
					held = lot.Remaining
				}
				heldPrincipal += held
				principalRemaining += max(int64(0), lot.Remaining-held)
				sawPrincipal = true
			case AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus:
				bonusOriginal += lot.Original
				bonusRemaining += lot.Remaining
				sawBonus = true
			}
		}
		if sawPrincipal {
			principalConsumed := max(int64(0), principalOriginal-principalRemaining-alreadyRefundedPrincipal-heldPrincipal)
			facts.PrincipalConsumedUSD = decimal.NewFromInt(principalConsumed).Div(common.QuotaPerUnitDecimal()).String()
			facts.PrincipalRemainingUSD = decimal.NewFromInt(principalRemaining).Div(common.QuotaPerUnitDecimal()).String()
		}
		if sawBonus {
			facts.BonusUsedQuota = bonusOriginal - bonusRemaining
			facts.BonusRemainingQuota = bonusRemaining
		}
	}
	previewQuota := ext.RefundQuota
	if requestUSD.IsPositive() {
		requestQuota, err := ManualRefundUSDQuota(ext.FaceUSD, decimal.NewFromInt(occupancy.OccupiedQuota).Div(common.QuotaPerUnitDecimal()), requestUSD)
		if err != nil {
			return nil, err
		}
		if reconcileOrphanID > 0 && requestQuota > availOrphanCap {
			return nil, common.NewMessage("Refund amount exceeds the verified external reversal amount")
		}
		if requestQuota > occupancy.RemainingQuota {
			return nil, common.NewMessage("Refund amount exceeds the remaining principal")
		}
		facts.ForeignReference = adtyRefundAmount(&ext, requestQuota, ext.FaceQuota()).String()
		previewQuota = ext.RefundQuota + requestQuota
	}
	commission, err := LoadSiteInviteCommissionRefundPreview(DB, tradeNo, previewQuota, ext.FaceQuota())
	if err != nil {
		return nil, err
	}
	facts.Commission = commission
	return facts, nil
}

// ListAdtyTopUpManualRefunds returns occupancy and all machine rows for an order.
func ListAdtyTopUpManualRefunds(tradeNo string) (*AdtyManualRefundResult, error) {
	facts, err := LoadAdtyRefundPageFacts(tradeNo, decimal.Zero)
	if err != nil {
		return nil, err
	}
	return &AdtyManualRefundResult{Occupancy: facts.Occupancy, Facts: facts, Commission: facts.Commission}, nil
}

func GetAdtyTopUpManualRefund(tradeNo, refundID string) (*AdtyManualRefundResult, error) {
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	if err := adtyRequireManualRefundTable(DB); err != nil {
		return nil, err
	}
	var row AdtyManualRefund
	if err := DB.Where("trade_no = ? AND refund_id = ?", tradeNo, refundID).First(&row).Error; err != nil {
		return nil, err
	}
	facts, err := LoadAdtyRefundPageFacts(tradeNo, decimal.Zero)
	if err != nil {
		return nil, err
	}
	return &AdtyManualRefundResult{Refund: &row, Occupancy: facts.Occupancy, Facts: facts, Commission: facts.Commission}, nil
}
