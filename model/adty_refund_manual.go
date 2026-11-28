package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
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

// R4-006 / R11-003: Lock AdtySite BEFORE TopUp/AdtyTopupOrder when an owner route
// or subsite order is involved, preserving global canonical lock order:
// AdtySite -> TopUp -> AdtyTopupOrder -> (AdtyTeam ->) User -> AdtyManualRefund -> earnings -> margin -> operating.
func lockAdtyRefundOrderForActorTx(tx *gorm.DB, tradeNo string, actor AdtyRefundActor) (*TopUp, *AdtyTopupOrder, error) {
	if actor.OwnerSiteID < 0 {
		return nil, nil, common.NewMessage("No permission to perform this action")
	}
	if actor.OwnerSiteID > 0 {
		var site AdtySite
		if err := lockForUpdate(tx).Where("id = ? AND owner_user_id = ? AND status IN ?", actor.OwnerSiteID, actor.OperatorID,
			[]string{AdtySiteStatusActive, AdtySiteStatusPaused}).First(&site).Error; err != nil {
			return nil, nil, common.NewMessage("No permission to perform this action")
		}
		var user User
		if err := tx.Select("id", "status").First(&user, actor.OperatorID).Error; err != nil {
			return nil, nil, err
		}
		if user.Status != common.UserStatusEnabled {
			return nil, nil, common.NewMessage("No permission to perform this action")
		}
	} else {
		// R6-018: Root/Admin manual refunds also lock AdtySite BEFORE TopUp/AdtyTopupOrder
		// when the order belongs to a subsite, matching CompleteAdtyTopUpTx and
		// coverAdtySiteInviteCommissionTx canonical lock order.
		var hint AdtyTopupOrder
		if err := tx.Select("site_id").Where("trade_no = ?", tradeNo).Limit(1).Find(&hint).Error; err != nil {
			return nil, nil, err
		}
		if hint.SiteId > 0 {
			var site AdtySite
			if err := lockForUpdate(tx).Select("id").Where("id = ?", hint.SiteId).Limit(1).Find(&site).Error; err != nil {
				return nil, nil, err
			}
		}
	}
	topUp, ext, err := lockAdtyRefundOrderForOperatorTx(tx, tradeNo, actor.OperatorID)
	if err != nil {
		return nil, nil, err
	}
	if actor.OwnerSiteID > 0 {
		if ext.SiteId != actor.OwnerSiteID || ext.IsOwnerBusiness() {
			return nil, nil, common.NewMessage("No permission to perform this action")
		}
		return topUp, ext, nil
	}
	if actor.Role > 0 || actor.DenyAdminTarget {
		if ext.TeamId > 0 {
			hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
			if err != nil {
				return nil, nil, err
			}
			if hasTeamTable {
				var team AdtyTeam
				if err := lockForUpdate(tx).Select("id").Where("id = ?", ext.TeamId).Limit(1).Find(&team).Error; err != nil {
					return nil, nil, err
				}
			}
		}
		// Preserve R2-022 canonical ascending user_id lock order when an invite
		// commission exists on this subsite or main-site order so locking the
		// target user here never inverts [inviter, invitee] locking later in Complete (R12-014).
		var inviterID int
		if ext.TeamId == 0 && ext.SiteId > 0 {
			hasSiteInviteCommTable, err := AdtyTableExists(tx, &AdtySiteInviteCommission{})
			if err != nil {
				return nil, nil, err
			}
			if hasSiteInviteCommTable {
				var commStub AdtySiteInviteCommission
				if err := tx.Select("inviter_id").Where("trade_no = ?", ext.TradeNo).Limit(1).Find(&commStub).Error; err != nil {
					return nil, nil, err
				}
				if commStub.InviterId > 0 && commStub.InviterId != topUp.UserId {
					inviterID = commStub.InviterId
				}
			}
		} else if ext.TeamId == 0 && ext.SiteId == 0 {
			hasRefCommTable, err := AdtyTableExists(tx, &ReferralCommission{})
			if err != nil {
				return nil, nil, err
			}
			if hasRefCommTable {
				var refStub ReferralCommission
				if err := tx.Select("affiliate_user_id").Where("source_type = ? AND source_trade_no = ?", ReferralSourceTopup, ext.TradeNo).Limit(1).Find(&refStub).Error; err != nil {
					return nil, nil, err
				}
				if refStub.AffiliateUserId > 0 && refStub.AffiliateUserId != topUp.UserId {
					inviterID = refStub.AffiliateUserId
				}
			}
		}
		if inviterID > 0 && inviterID < topUp.UserId {
			var inviter User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", inviterID).Limit(1).Find(&inviter).Error; err != nil {
				return nil, nil, err
			}
		}
		var target User
		if err := lockForUpdate(tx).Select("id", "role").First(&target, topUp.UserId).Error; err != nil {
			return nil, nil, err
		}
		if inviterID > topUp.UserId {
			var inviter User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", inviterID).Limit(1).Find(&inviter).Error; err != nil {
				return nil, nil, err
			}
		}
		if actor.OperatorID > 0 && actor.OperatorID == target.Id {
			return nil, nil, ErrUserQuotaPermission
		}
		if actor.Role > 0 && actor.Role != common.RoleRootUser && actor.Role <= target.Role {
			return nil, nil, ErrUserQuotaPermission
		}
		if actor.DenyAdminTarget && target.Role >= common.RoleAdminUser {
			return nil, nil, ErrAdminTargetSessionRequired
		}
	}
	return topUp, ext, nil
}

func AdtyExternalRefundOffsetTx(tx *gorm.DB, ext *AdtyTopupOrder) (int64, error) {
	return adtyExternalRefundOffsetTx(tx, ext)
}

func AdtyExternalRefundOffsetForRowsTx(tx *gorm.DB, ext *AdtyTopupOrder, rows []AdtyManualRefund) (int64, error) {
	return adtyExternalRefundOffsetForRowsTx(tx, ext, rows, 0, 0)
}

func adtyComputeManualRefundOccupancyTx(tx *gorm.DB, ext *AdtyTopupOrder, rows []AdtyManualRefund, extraHeld int64) (*AdtyManualRefundOccupancy, error) {
	return adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, ext, rows, extraHeld, 0, 0)
}

func adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx *gorm.DB, ext *AdtyTopupOrder, rows []AdtyManualRefund, extraHeld, extraReconcileOrphanID, extraReconcileQuota int64) (*AdtyManualRefundOccupancy, error) {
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
func adtyCheckManualRefundReconcileActor(row *AdtyManualRefund, ext *AdtyTopupOrder, actor AdtyRefundActor) error {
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
// Caller must already hold the canonical order lock (AdtySite -> TopUp -> AdtyTopupOrder).
func adtyValidateReconcileOrphanTx(tx *gorm.DB, ext *AdtyTopupOrder, rows []AdtyManualRefund, currentRefundID string, orphanID, currentRequestQuota int64) (int64, error) {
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
	hasOrphanReviewTable, err := AdtyTableExists(tx, &PaymentOrphanReview{})
	if err != nil {
		return 0, err
	}
	if hasOrphanReviewTable {
		var reviews []PaymentOrphanReview
		if err := tx.Where("trade_no = ? AND status IN ?", ext.TradeNo, []string{PaymentOrphanStatusPendingReview, PaymentOrphanStatusRefunded}).
			Order("id ASC").Find(&reviews).Error; err != nil {
			return 0, err
		}
		for _, r := range reviews {
			reviewByID[r.ID] = r
		}
		if orphan.ReviewID > 0 {
			if _, ok := reviewByID[orphan.ReviewID]; !ok {
				var rev PaymentOrphanReview
				if err := tx.Where("id = ?", orphan.ReviewID).Limit(1).Find(&rev).Error; err != nil {
					return 0, err
				}
				if rev.ID > 0 {
					reviewByID[rev.ID] = rev
				}
			}
		}
	}
	if orphan.ReviewID > 0 {
		if rev, ok := reviewByID[orphan.ReviewID]; ok {
			if rev.Status == PaymentOrphanStatusDismissed || rev.Status == PaymentOrphanStatusNeverCredited || !rev.ExternalAmount.IsPositive() {
				return 0, common.NewMessage("This external reversal event cannot be reconciled by a manual refund")
			}
		}
	}
	orphanCap := adtyOrphanAuthorizedReconcileQuota(ext, *orphan, reviewByID)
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
	for _, ev := range siblingEvents {
		q := adtyOrphanAuthorizedReconcileQuota(ext, ev, reviewByID)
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
func moveCustomerRefundOperatingTx(tx *gorm.DB, ext *AdtyTopupOrder, row *AdtyManualRefund, quota int64, operatorID int, release bool) error {
	if tx == nil || ext == nil || row == nil || ext.SiteId <= 0 || ext.TeamId > 0 || ext.IsOwnerSelfUse() || quota <= 0 {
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
		return nil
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
func releaseCustomerManualRefundTx(tx *gorm.DB, ext *AdtyTopupOrder, row *AdtyManualRefund, operatorID int) (bool, error) {
	if tx == nil || ext == nil || row == nil || ext.TeamId > 0 || ext.IsOwnerSelfUse() || row.ReclaimedAt == 0 || row.DeductedPrincipalQuota <= 0 {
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
	var ext AdtyTopupOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&ext).Error; err != nil {
		return nil, err
	}
	if ext.IsOwnerMargin() {
		return nil, common.NewMessage("Margin top-up orders cannot be refunded through customer refund")
	}
	var user User
	if ext.TeamId == 0 {
		if err := DB.Select("id", "quota", "quota_pending", "checkin_quota").First(&user, ext.UserId).Error; err != nil {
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
	if ext.IsOwnerSelfUse() {
		balance, err := userWalletBalance(user.Quota, user.QuotaPending)
		if err != nil {
			return nil, err
		}
		_, available, err := ownerRefundCapacity(DB, &ext, adtySpendableQuota(int64(balance), int64(max(0, user.CheckinQuota))))
		if err != nil {
			return nil, err
		}
		occupancy.RemainingQuota = ownerRefundApplicationLimit(available, occupancy, refunds)
		occupancy.RemainingUSD = adtyQuotaUSDString(occupancy.RemainingQuota)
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
			var ledgers []AdtyTeamLedger
			if err := DB.Where("team_id=? AND type=? AND ref_id IN ?", ext.TeamId, "refund_release", ids).Find(&ledgers).Error; err != nil {
				return nil, err
			}
			facts.TeamReleases = map[string]AdtyRefundTeamRelease{}
			for _, entry := range ledgers {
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
		var lot AdtyTeamFundLot
		q := DB.Where("team_id = ? AND kind = ? AND source = ?", ext.TeamId, "topup", tradeNo).Limit(1).Find(&lot)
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
			facts.PrincipalConsumedUSD = adtyQuotaUSDString(lot.Original - lot.Available - lot.Reclaimed - held)
			facts.PrincipalRemainingUSD = adtyQuotaUSDString(lot.Available)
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
		if requestQuota > occupancy.RemainingQuota || (ext.IsOwnerSelfUse() && !requestUSD.Mul(common.QuotaPerUnitDecimal()).Equal(decimal.NewFromInt(requestQuota))) {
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

func attachAdtyManualRefundFacts(result *AdtyManualRefundResult, tradeNo string, requestUSD decimal.Decimal) error {
	facts, err := LoadAdtyRefundPageFacts(tradeNo, requestUSD)
	if err != nil {
		return err
	}
	result.Facts = facts
	if facts != nil {
		result.Commission = facts.Commission
		if result.Occupancy == nil {
			result.Occupancy = facts.Occupancy
		}
	}
	return nil
}

func adtyManualRefundView(refund *AdtyManualRefund, occupancy *AdtyManualRefundOccupancy, ledger *AdtyBalanceLedger) *AdtyManualRefundResult {
	return &AdtyManualRefundResult{Refund: refund, Occupancy: occupancy, Ledger: ledger}
}

// adtyManualRefundOrderCurrencyDelta returns the amount in the order's payment
// currency that a manual refund row will add to adty_topup_orders.refund_amount
// upon completion. Same-currency confirmed offline payouts use PayoutAmount;
// cross-currency payouts, orphan reconciliations, and pending applications fall
// back to the pro-rata order-currency reference amount.
func adtyManualRefundOrderCurrencyDelta(ext *AdtyTopupOrder, row AdtyManualRefund) decimal.Decimal {
	if ext == nil || !ext.PaidAmount.IsPositive() {
		return decimal.Zero
	}
	if row.PayoutStatus == AdtyManualRefundPayoutSuccess && row.PayoutAmount.IsPositive() && strings.EqualFold(row.PayoutCurrency, ext.refundCurrency()) {
		return row.PayoutAmount
	}
	return adtyRefundAmount(ext, row.RequestQuota, ext.FaceQuota())
}

// adtyManualRefundCumulativeOrderCurrencyAmount sums completed refund_amount,
// extraDelta for the candidate refund being evaluated, and every other active
// (non-completed, non-terminated) sibling refund row in the order's payment
// currency so Apply and RecordPayout cannot accept combinations that fail at Complete.
func adtyManualRefundCumulativeOrderCurrencyAmount(ext *AdtyTopupOrder, rows []AdtyManualRefund, excludeRefundID string, extraDelta decimal.Decimal) decimal.Decimal {
	if ext == nil {
		return extraDelta
	}
	total := ext.RefundAmount.Add(extraDelta)
	for _, other := range rows {
		if other.RefundId == excludeRefundID ||
			other.Status == AdtyManualRefundStatusCompleted ||
			other.Status == AdtyManualRefundStatusTerminated {
			continue
		}
		total = total.Add(adtyManualRefundOrderCurrencyDelta(ext, other))
	}
	return total
}

func adtyNormalizeRefundID(refundID string) (string, error) {
	refundID = strings.TrimSpace(refundID)
	if refundID == "" || len(refundID) > 64 {
		return "", common.NewMessage("Invalid idempotency key")
	}
	return refundID, nil
}

func adtyNormalizeStepIdemKey(refundID, step, idemKey string) (string, error) {
	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		idemKey = refundID + ":" + step
	}
	if len(idemKey) > 64 {
		return "", common.NewMessage("Invalid idempotency key")
	}
	return idemKey, nil
}

func adtyOrderLotRemainingTx(tx *gorm.DB, userID int, tradeNo string) (principal, bonus int64, err error) {
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return 0, 0, err
	}
	var lots []AdtyFundBatch
	if err := tx.Where("user_id = ? AND source = ?", userID, tradeNo).Find(&lots).Error; err != nil {
		return 0, 0, err
	}
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return 0, 0, err
	}
	for _, lot := range lots {
		avail := lot.Remaining - heldByBatch[lot.Id]
		if avail <= 0 {
			continue
		}
		switch lot.Kind {
		case AdtyFundBatchKindPrincipal:
			principal += avail
		case AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus:
			bonus += avail
		}
	}
	return principal, bonus, nil
}

// HasActiveManualRefundOccupancyTx reports whether the order has any manual
// refund row occupying H (in-progress) or U (unknown payout) quota.
func HasActiveManualRefundOccupancyTx(tx *gorm.DB, tradeNo string) (bool, error) {
	if tx == nil || tradeNo == "" {
		return false, nil
	}
	hasManualRefundTable, err := AdtyTableExists(tx, &AdtyManualRefund{})
	if err != nil {
		return false, err
	}
	if !hasManualRefundTable {
		return false, nil
	}
	var rows []AdtyManualRefund
	if err := AdtyLockForUpdate(tx).Where("trade_no = ?", tradeNo).Find(&rows).Error; err != nil {
		return false, err
	}
	held, unknown := adtySumManualRefundOccupancy(rows)
	return held > 0 || unknown > 0, nil
}

func adtySpendableQuota(before, checkinQuota int64) int64 {
	spendable := before - checkinQuota
	if spendable < 0 {
		return 0
	}
	return spendable
}

func adtyDebitUserQuotaTx(tx *gorm.DB, userID int, deducted int64) error {
	if deducted <= 0 {
		return nil
	}
	res := tx.Model(&User{}).
		Where("id = ? AND quota + quota_pending >= ?", userID, deducted).
		Update("quota", gorm.Expr("quota - ?", deducted))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return common.NewMessage("Insufficient user quota")
	}
	return clampCheckinQuotaDB(tx, userID)
}

func adtyManualRefundLedger(userID int, deducted, before int64, typRef, reason string, operatorID int, key string) *AdtyBalanceLedger {
	ledgerKey := key
	return &AdtyBalanceLedger{
		UserId: userID, DeltaQuota: -deducted, BalanceBefore: before, BalanceAfter: before - deducted,
		Type: AdtyLedgerTypeRefund, RefType: "topup", RefId: typRef,
		Reason: reason, OperatorId: operatorID, IdempotencyKey: &ledgerKey,
	}
}

func adtyEnsureCreditedOrder(topUp *TopUp, ext *AdtyTopupOrder) error {
	if topUp.Status != common.TopUpStatusSuccess && topUp.Status != TopUpStatusRefunded {
		return common.NewMessage("Only credited orders can be refunded")
	}
	// 人工退款的职责是「把收到过的钱退回去」，不是修正入账。
	// 兑换码订单和无实付金额的入账属于非现金权益入账，钱从未进入平台账户；
	// 外部现金充值的团队订单可按实付本金走人工退款并从团队共享余额回收。
	if ext == nil {
		return ErrAdtyRefundNotCashBacked
	}
	if ext.IsOwnerMargin() {
		return common.NewMessage("Margin top-up orders cannot be refunded through customer refund")
	}
	if ext.Provider == AdtyVoucherProvider {
		return ErrAdtyRefundNotCashBacked
	}
	if !ext.PayAmount.IsPositive() {
		// 没有收款金额的订单不能退现金，这条兜住遗漏的其它非现金来源。
		return ErrAdtyRefundNotCashBacked
	}
	return nil
}

// ErrAdtyRefundNotCashBacked 表示这笔订单不是用收到过的现金入账的（如兑换码等非现金入账），
// 因此不能走人工现金退款。
var ErrAdtyRefundNotCashBacked = common.NewMessage("This order was credited without a cash payment and cannot be refunded in cash")

func adtyRequireApprovedManualRefund(row *AdtyManualRefund) error {
	if row.Status == AdtyManualRefundStatusTerminated {
		return common.NewMessage("This refund has been terminated")
	}
	if row.Status == AdtyManualRefundStatusCompleted {
		return common.NewMessage("This refund is already complete")
	}
	if row.ApprovedAt == 0 {
		return common.NewMessage("This refund has not been approved")
	}
	return nil
}

// ApplyAdtyTopUpManualRefund files a manual refund application. The authorized
// amount occupies H and is capped by S+H+U+r ≤ L. It does not debit the wallet,
// reclaim gift, handle commission, or record an offline payout.
func ApplyAdtyTopUpManualRefund(tradeNo, reason string, operatorID int, refundID string, requestUSD decimal.Decimal, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ApplyAdtyTopUpManualRefundForOrphan(tradeNo, reason, operatorID, refundID, requestUSD, 0, ownerSiteID...)
}

// ApplyAdtyTopUpManualRefundForOrphan files a manual refund application and,
// when reconcileOrphanID > 0 (platform operators only), binds it to a specific
// pending_review external-reversal orphan so internal bookkeeping can complete
// without double-counting that orphan's X offset or requiring a second payout (R8-009).
func ApplyAdtyTopUpManualRefundForOrphan(tradeNo, reason string, operatorID int, refundID string, requestUSD decimal.Decimal, reconcileOrphanID int64, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ApplyAdtyTopUpManualRefundForActor(tradeNo, reason, adtyRefundActorFromScope(operatorID, ownerSiteID), refundID, requestUSD, reconcileOrphanID)
}

func ApplyAdtyTopUpManualRefundForActor(tradeNo, reason string, actor AdtyRefundActor, refundID string, requestUSD decimal.Decimal, reconcileOrphanID int64) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, common.NewMessage("A refund reason is required")
	}
	if reconcileOrphanID < 0 || (reconcileOrphanID > 0 && actor.OwnerSiteID != 0) {
		return nil, common.NewMessage("Invalid parameters")
	}
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		existing, err := adtyFindManualRefundByIDTx(tx, refundID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.TradeNo != tradeNo || !existing.RequestUSD.Equal(requestUSD) || existing.Reason != reason || existing.ApplyOperatorId != operatorID || existing.ReconcileOrphanId != reconcileOrphanID {
				return ErrAdtyIdempotencyConflict
			}
			rows, err := lockAdtyManualRefundsTx(tx, tradeNo)
			if err != nil {
				return err
			}
			occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(existing, occ, nil)
			return nil
		}
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		rows, err := lockAdtyManualRefundsTx(tx, tradeNo)
		if err != nil {
			return err
		}
		var availOrphanCap int64
		if reconcileOrphanID > 0 {
			if actor.Role > 0 && actor.Role != common.RoleRootUser && ext.SiteId != 0 {
				return ErrUserQuotaPermission
			}
			availOrphanCap, err = adtyValidateReconcileOrphanTx(tx, ext, rows, refundID, reconcileOrphanID, 0)
			if err != nil {
				return err
			}
		}
		occupancy, err := adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, ext, rows, 0, reconcileOrphanID, availOrphanCap)
		if err != nil {
			return err
		}
		requestQuota, err := ManualRefundUSDQuota(ext.FaceUSD, decimal.NewFromInt(occupancy.OccupiedQuota).Div(common.QuotaPerUnitDecimal()), requestUSD)
		if err != nil {
			return err
		}
		if reconcileOrphanID > 0 && requestQuota > availOrphanCap {
			return common.NewMessage("Refund amount exceeds the verified external reversal amount")
		}
		afterOcc, err := adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, ext, rows, requestQuota, reconcileOrphanID, requestQuota)
		if err != nil {
			return err
		}
		if requestQuota > occupancy.RemainingQuota || afterOcc.OccupiedQuota > afterOcc.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		if ext.PaidAmount.IsPositive() {
			candidateDelta := adtyManualRefundOrderCurrencyDelta(ext, AdtyManualRefund{
				RequestQuota: requestQuota,
				RequestUSD:   requestUSD,
			})
			if adtyManualRefundCumulativeOrderCurrencyAmount(ext, rows, "", candidateDelta).GreaterThan(ext.PaidAmount) {
				return common.NewMessage("Refund amount exceeds the paid order amount")
			}
		}
		if ext.IsOwnerSelfUse() {
			balance, checkin, err := lockUserQuotaForRefundTx(tx, ext.UserId)
			if err != nil {
				return err
			}
			_, available, err := ownerRefundCapacity(tx, ext, adtySpendableQuota(balance, checkin))
			if err != nil {
				return err
			}
			if requestQuota > ownerRefundApplicationLimit(available, occupancy, rows) || !requestUSD.Mul(common.QuotaPerUnitDecimal()).Equal(decimal.NewFromInt(requestQuota)) {
				return ownerRefundQuotaError()
			}
		}
		now := common.GetTimestamp()
		row := &AdtyManualRefund{
			RefundId:          refundID,
			TradeNo:           tradeNo,
			UserId:            topUp.UserId,
			SiteId:            ext.SiteId,
			Status:            AdtyManualRefundStatusSubmitted,
			RequestUSD:        requestUSD,
			RequestQuota:      requestQuota,
			Reason:            reason,
			ForeignReference:  adtyRefundAmount(ext, requestQuota, ext.FaceQuota()),
			ReconcileOrphanId: reconcileOrphanID,
			ApplyOperatorId:   operatorID,
			AppliedAt:         now,
			ApplyIdemKey:      refundID,
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		result = adtyManualRefundView(row, afterOcc, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero); err != nil {
		return nil, err
	}
	return result, nil
}

// ApproveAdtyTopUpManualRefund authorizes a submitted refund. Occupancy stays in H/U.
func ApproveAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey, note string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ApproveAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey, note)
}

func ApproveAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey, note string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepApprove, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		trimmedNote := strings.TrimSpace(note)
		if row.ApprovedAt > 0 {
			if (row.ApproveIdemKey != "" && row.ApproveIdemKey != idemKey) ||
				row.ApproveOperatorId != operatorID || row.ApproveNote != trimmedNote {
				return ErrAdtyIdempotencyConflict
			}
			result = adtyManualRefundView(row, occupancy, nil)
			return nil
		}
		if row.Status != AdtyManualRefundStatusSubmitted {
			return common.NewMessage("This refund cannot be approved")
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		// S+H+U+X <= L must still hold at approval time (R1-004).
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		// 与申请、完成两处同一道闸：审批推进前必须自己确认这笔单有现金背书。
		// 补丁之前就已经 submitted 的行绕过了申请阶段的门，只能在这里拦。
		// 幂等重放分支在上面已经 return，已审批的单不受影响。
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		if ext.IsOwnerSelfUse() {
			if err := reserveOwnerRefundTx(tx, ext, row); err != nil {
				return err
			}
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"status":              AdtyManualRefundStatusApproved,
			"approve_operator_id": operatorID,
			"approved_at":         now,
			"approve_idem_key":    idemKey,
			"approve_note":        trimmedNote,
		}).Error; err != nil {
			return err
		}
		row.Status = AdtyManualRefundStatusApproved
		row.ApproveOperatorId, row.ApprovedAt, row.ApproveIdemKey = operatorID, now, idemKey
		row.ApproveNote = trimmedNote
		result = adtyManualRefundView(row, occupancy, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// ReclaimAdtyTopUpManualRefund records internal principal reclaim. Customer
// refunds record a shortage as 人工处理差额. Owner self-use refunds require the
// exact approved share in full and cannot record a shortage or use other lots.
func ReclaimAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ReclaimAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func ReclaimAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepReclaim, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	var userID int
	var deducted int64
	replay := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		if ext.TeamId > 0 {
			var err error
			result, replay, err = adtyReclaimTeamManualRefundTx(tx, ext, refundID, actor, idemKey)
			return err
		}
		before, checkinQuota, err := lockUserQuotaForRefundTx(tx, topUp.UserId)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if row.ReclaimedAt > 0 {
			if (row.ReclaimIdemKey != "" && row.ReclaimIdemKey != idemKey) || row.ReclaimOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			existing, err := FindAdtyLedgerByIdemKeyTx(tx, row.ReclaimIdemKey)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(row, occupancy, existing)
			replay = true
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		if existing, err := FindAdtyLedgerByIdemKeyTx(tx, idemKey); err != nil {
			return err
		} else if existing != nil {
			return ErrAdtyIdempotencyConflict
		}
		spendable := adtySpendableQuota(before, checkinQuota)
		remainingPrincipal, reclaimable := row.RequestQuota, row.RequestQuota
		if ext.IsOwnerSelfUse() {
			if err := reclaimOwnerRefundTx(tx, ext, row, spendable, operatorID); err != nil {
				return err
			}
		} else {
			if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
				return err
			}
			remainingPrincipal, _, err = adtyOrderLotRemainingTx(tx, topUp.UserId, tradeNo)
			if err != nil {
				return err
			}
			reclaimable = max(0, min(remainingPrincipal, spendable, row.RequestQuota))
			if taken, err := ReclaimAdtyFundBatchesBySourceTx(tx, topUp.UserId, tradeNo, reclaimable, 0); err != nil {
				return err
			} else if taken != reclaimable {
				return common.NewMessage("Internal principal reclaim could not be applied to this order")
			}
			// Ordinary personal subsite customer principal reclaim must debit the
			// subsite's operating wallet atomically in the same transaction (R1-005).
			if ext.SiteId > 0 && reclaimable > 0 {
				if err := moveCustomerRefundOperatingTx(tx, ext, row, reclaimable, operatorID, false); err != nil {
					return err
				}
			}
		}
		if err := adtyDebitUserQuotaTx(tx, topUp.UserId, reclaimable); err != nil {
			return err
		}
		consumed := max(0, row.RequestQuota-remainingPrincipal)
		shortfall := row.RequestQuota - reclaimable
		ledger := adtyManualRefundLedger(topUp.UserId, reclaimable, before, tradeNo,
			row.Reason+" [manual_usd="+row.RequestUSD.String()+" shortfall="+adtyQuotaUSDString(shortfall)+" refund_id="+refundID+"]",
			operatorID, idemKey)
		if err := InsertAdtyLedgerTx(tx, ledger); err != nil {
			return err
		}
		if err := adtySaveManualRefundReclaimTx(tx, row, operatorID, idemKey, remainingPrincipal, reclaimable, consumed, shortfall); err != nil {
			return err
		}
		userID, deducted = topUp.UserId, reclaimable
		result = adtyManualRefundView(row, occupancy, ledger)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !replay && deducted > 0 {
		if err := invalidateUserCache(userID); err != nil {
			common.SysError(common.LogText("refund cache update failed user_id=%d: %s", userID, err.Error()))
			recordWalletCacheReview(userID, -deducted, "manual refund reclaim", err)
		}
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

func adtySaveManualRefundReclaimTx(tx *gorm.DB, row *AdtyManualRefund, operatorID int, idemKey string, reclaimablePrincipal, reclaimable, consumed, shortfall int64) error {
	now := common.GetTimestamp()
	shortfallUSD := decimal.NewFromInt(shortfall).Div(common.QuotaPerUnitDecimal())
	if err := tx.Model(row).Updates(map[string]any{
		"reclaim_operator_id":         operatorID,
		"reclaimed_at":                now,
		"reclaim_idem_key":            idemKey,
		"reclaimable_principal_quota": reclaimablePrincipal,
		"deducted_principal_quota":    reclaimable,
		"consumed_principal_quota":    consumed,
		"shortfall_quota":             shortfall,
		"shortfall_usd":               shortfallUSD,
	}).Error; err != nil {
		return err
	}
	row.ReclaimOperatorId, row.ReclaimedAt, row.ReclaimIdemKey = operatorID, now, idemKey
	row.ReclaimablePrincipalQuota, row.DeductedPrincipalQuota = reclaimablePrincipal, reclaimable
	row.ConsumedPrincipalQuota, row.ShortfallQuota = consumed, shortfall
	row.ShortfallUSD = shortfallUSD
	return nil
}

func adtyReclaimTeamManualRefundTx(tx *gorm.DB, ext *AdtyTopupOrder, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, bool, error) {
	operatorID := actor.OperatorID
	var team AdtyTeam
	if err := AdtyLockForUpdate(tx).First(&team, ext.TeamId).Error; err != nil {
		return nil, false, err
	}
	row, rows, err := lockAdtyManualRefundByIDTx(tx, ext.TradeNo, refundID)
	if err != nil {
		return nil, false, err
	}
	if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
		return nil, false, err
	}
	occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
	if err != nil {
		return nil, false, err
	}
	if row.ReclaimedAt > 0 {
		if (row.ReclaimIdemKey != "" && row.ReclaimIdemKey != idemKey) || row.ReclaimOperatorId != operatorID {
			return nil, false, ErrAdtyIdempotencyConflict
		}
		return adtyManualRefundView(row, occupancy, nil), true, nil
	}
	if err := adtyRequireApprovedManualRefund(row); err != nil {
		return nil, false, err
	}
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
		return nil, false, err
	}
	if row.ReconcileOrphanId > 0 {
		if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
			return nil, false, err
		}
	}
	if occupancy.OccupiedQuota > occupancy.FaceQuota {
		return nil, false, common.NewMessage("Refund amount exceeds the remaining principal")
	}
	teamKey := "manual_refund:" + idemKey
	var dup AdtyTeamLedger
	dupRes := tx.Where("idempotency_key = ?", teamKey).Limit(1).Find(&dup)
	if dupRes.Error != nil {
		return nil, false, dupRes.Error
	}
	if dupRes.RowsAffected > 0 {
		return nil, false, ErrAdtyIdempotencyConflict
	}
	reclaimablePrincipal, err := reclaimAdtyTeamLotTx(tx, &team, ext.TradeNo, row.RequestQuota)
	if err != nil {
		return nil, false, err
	}
	reclaimable := min(row.RequestQuota, reclaimablePrincipal)
	consumed := max(row.RequestQuota-reclaimablePrincipal, int64(0))
	shortfall := row.RequestQuota - reclaimable
	if reclaimable > 0 {
		res := tx.Model(&AdtyTeam{}).
			Where("id = ? AND shared_quota >= ?", team.Id, reclaimable).
			Update("shared_quota", gorm.Expr("shared_quota - ?", reclaimable))
		if res.Error != nil {
			return nil, false, res.Error
		}
		if res.RowsAffected != 1 {
			return nil, false, common.NewMessage("Team principal reclaim could not be applied to this order")
		}
		if err := tx.Create(&AdtyTeamLedger{
			TeamId:         team.Id,
			DeltaQuota:     -reclaimable,
			BalanceBefore:  team.SharedQuota,
			BalanceAfter:   team.SharedQuota - reclaimable,
			Type:           "manual_refund",
			RefId:          refundID,
			ActorUserId:    operatorID,
			IdempotencyKey: teamKey,
			CreatedAt:      common.GetTimestamp(),
		}).Error; err != nil {
			return nil, false, err
		}
	}
	if err := adtySaveManualRefundReclaimTx(tx, row, operatorID, idemKey, reclaimablePrincipal, reclaimable, consumed, shortfall); err != nil {
		return nil, false, err
	}
	return adtyManualRefundView(row, occupancy, nil), false, nil
}

func adtyEffectiveGrantedBonusQuotaTx(tx *gorm.DB, ext *AdtyTopupOrder) (int64, error) {
	if ext == nil || ext.TeamId > 0 || !ext.BonusUSD.IsPositive() {
		return 0, nil
	}
	fullDec, err := common.WalletQuotaFromDecimalStrict(ext.BonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	fullQuota := int64(fullDec)
	// Pending / pending_review / canceled / fulfilled deferred gift: always check actual
	// granted bonus batches so ungranted or shrunk-before-fulfill gift is never over-reclaimed (R1-048 / R5-002).
	switch ext.GiftFulfillmentStatus {
	case AdtyGiftFulfillmentPending, AdtyGiftFulfillmentPendingReview, AdtyGiftFulfillmentCanceled, AdtyGiftFulfillmentFulfilled:
		if tx != nil {
			hasFundBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
			if err != nil {
				return 0, err
			}
			if hasFundBatchTable {
				var granted int64
				if err := tx.Model(&AdtyFundBatch{}).
					Where("user_id = ? AND source = ? AND kind IN ?", ext.UserId, ext.TradeNo, []string{AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus}).
					Select("COALESCE(SUM(original), 0)").Scan(&granted).Error; err != nil {
					return 0, err
				}
				return min(fullQuota, max(granted, int64(0))), nil
			}
		}
		if ext.GiftFulfillmentStatus == AdtyGiftFulfillmentFulfilled {
			return fullQuota, nil
		}
		return 0, nil
	}
	return fullQuota, nil
}

func adtyPlannedBonusQuotaTx(tx *gorm.DB, ext *AdtyTopupOrder, rows []AdtyManualRefund, refundID string, requestQuota int64, requestUSD decimal.Decimal) (int64, error) {
	if ext == nil || ext.TeamId > 0 || !ext.BonusUSD.IsPositive() {
		return 0, nil
	}
	effectiveBonusQuota, err := adtyEffectiveGrantedBonusQuotaTx(tx, ext)
	if err != nil {
		return 0, err
	}
	if effectiveBonusQuota <= 0 {
		return 0, nil
	}
	face := ext.FaceQuota()
	if face <= 0 {
		return 0, nil
	}
	fullDec, err := common.WalletQuotaFromDecimalStrict(ext.BonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	fullQuota := int64(fullDec)
	// R5-002: When a pending gift was shrunk by earlier partial refunds and later fulfilled
	// at a reduced amount, account for the already-canceled portion (priorShrunk) so subsequent
	// refunds never over-reclaim valid remaining gift or record phantom shortfall.
	priorShrunk := int64(0)
	basisQuota := effectiveBonusQuota
	if ext.GiftFulfillmentStatus == AdtyGiftFulfillmentFulfilled && effectiveBonusQuota < fullQuota {
		priorShrunk = fullQuota - effectiveBonusQuota
		basisQuota = fullQuota
	}
	// Unified cumulative floor formula minus prior accounted gift across ALL
	// partial and final refunds (G.9.4 / R1-048), closing rounding dust on full refund.
	var priorReq int64
	var priorBonusAccounted int64
	for _, r := range rows {
		if r.RefundId == refundID || r.Status != AdtyManualRefundStatusCompleted {
			continue
		}
		priorReq += r.RequestQuota
		priorBonusAccounted += r.BonusDeductedQuota + r.BonusShortfallQuota
	}
	if legacyRefundQuota := ext.RefundQuota - priorReq; legacyRefundQuota > 0 {
		legacyTarget := decimal.NewFromInt(basisQuota).Mul(decimal.NewFromInt(min(legacyRefundQuota, face))).Div(decimal.NewFromInt(face)).Floor().IntPart()
		priorBonusAccounted += max(legacyTarget-priorShrunk, int64(0))
	}
	cumRefund := ext.RefundQuota + requestQuota
	var cumTarget int64
	if cumRefund >= face {
		cumTarget = basisQuota
	} else {
		cumTarget = decimal.NewFromInt(basisQuota).Mul(decimal.NewFromInt(max(cumRefund, int64(0)))).Div(decimal.NewFromInt(face)).Floor().IntPart()
	}
	planned := max(cumTarget-priorBonusAccounted-priorShrunk, int64(0))
	remainingGranted := max(effectiveBonusQuota-priorBonusAccounted, int64(0))
	return min(planned, remainingGranted), nil
}

// PlanAdtyTopUpManualRefundBonus records the official cumulative-ratio gift
// reclaim expected when this refund later completes. It does not debit gift
// early and does not treat H/U as completed S.
func PlanAdtyTopUpManualRefundBonus(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return PlanAdtyTopUpManualRefundBonusForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func PlanAdtyTopUpManualRefundBonusForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepBonus, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		_, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if row.BonusAt > 0 {
			if (row.BonusIdemKey != "" && row.BonusIdemKey != idemKey) || row.BonusOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			result = adtyManualRefundView(row, occupancy, nil)
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		planned, err := adtyPlannedBonusQuotaTx(tx, ext, rows, row.RefundId, row.RequestQuota, row.RequestUSD)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"bonus_operator_id":   operatorID,
			"bonus_at":            now,
			"bonus_idem_key":      idemKey,
			"bonus_planned_quota": planned,
		}).Error; err != nil {
			return err
		}
		row.BonusOperatorId, row.BonusAt, row.BonusIdemKey, row.BonusPlannedQuota = operatorID, now, idemKey, planned
		result = adtyManualRefundView(row, occupancy, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// PlanAdtyTopUpManualRefundCommission records the official itemized commission
// preview for S plus this refund. Fund movement happens only at completion.
func PlanAdtyTopUpManualRefundCommission(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return PlanAdtyTopUpManualRefundCommissionForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func PlanAdtyTopUpManualRefundCommissionForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepCommission, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		_, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if row.CommissionAt > 0 {
			if (row.CommissionIdemKey != "" && row.CommissionIdemKey != idemKey) || row.CommissionOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			result = adtyManualRefundView(row, occupancy, nil)
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		preview, err := LoadSiteInviteCommissionRefundPreview(tx, tradeNo, ext.RefundQuota+row.RequestQuota, ext.FaceQuota())
		if err != nil {
			return err
		}
		snapshot, err := common.Marshal(preview)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"commission_operator_id": operatorID,
			"commission_at":          now,
			"commission_idem_key":    idemKey,
			"commission_snapshot":    string(snapshot),
		}).Error; err != nil {
			return err
		}
		row.CommissionOperatorId, row.CommissionAt, row.CommissionIdemKey = operatorID, now, idemKey
		row.CommissionSnapshot = string(snapshot)
		result = adtyManualRefundView(row, occupancy, nil)
		result.Commission = preview
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// AdtyManualRefundPayout is the offline payment recorded by authorized staff.
type AdtyManualRefundPayout struct {
	Status   string
	Currency string
	Amount   decimal.Decimal
	PaidAt   int64
	Voucher  string
}

// RecordAdtyTopUpManualRefundPayout records the independent offline payout fact.
// A successful payout does not complete internal bookkeeping, and an internal
// shortfall does not change the authorized amount or mark payout done.
func RecordAdtyTopUpManualRefundPayout(tradeNo, refundID string, operatorID int, idemKey string, payout AdtyManualRefundPayout, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return RecordAdtyTopUpManualRefundPayoutForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey, payout)
}

func RecordAdtyTopUpManualRefundPayoutForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string, payout AdtyManualRefundPayout) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepPayout, idemKey)
	if err != nil {
		return nil, err
	}
	status := strings.TrimSpace(payout.Status)
	switch status {
	case AdtyManualRefundPayoutSuccess, AdtyManualRefundPayoutUnknown, AdtyManualRefundPayoutFailed:
	default:
		return nil, common.NewMessage("Invalid payout status")
	}
	currency := strings.TrimSpace(payout.Currency)
	voucher := strings.TrimSpace(payout.Voucher)
	if len(voucher) > 255 || len(currency) > 16 || payout.Amount.IsNegative() {
		return nil, common.NewMessage("Invalid parameters")
	}
	maxDecimal20x8 := decimal.New(1, 12).Sub(decimal.New(1, -8))
	if !payout.Amount.IsZero() && (payout.Amount.GreaterThan(maxDecimal20x8) || !payout.Amount.Equal(payout.Amount.Truncate(8))) {
		return nil, common.NewMessage("Invalid parameters")
	}
	if status == AdtyManualRefundPayoutSuccess {
		if currency == "" || !payout.Amount.IsPositive() || payout.PaidAt <= 0 || voucher == "" {
			return nil, common.NewMessage("Invalid parameters")
		}
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		// Idempotency & retry semantics (R1-049):
		// - Same idemKey: replay only when parameters match identically, else 409 conflict.
		// - Different idemKey: rejected if already succeeded; allowed as a new payout
		//   attempt when the prior payout outcome was failed or unknown.
		if row.PayoutRecordedAt > 0 {
			if row.PayoutIdemKey == idemKey {
				if row.PayoutStatus != status ||
					row.PayoutCurrency != currency ||
					!row.PayoutAmount.Equal(payout.Amount) ||
					row.PayoutAt != payout.PaidAt ||
					row.PayoutVoucher != voucher ||
					row.PayoutOperatorId != operatorID {
					return ErrAdtyIdempotencyConflict
				}
				occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
				if err != nil {
					return err
				}
				result = adtyManualRefundView(row, occ, nil)
				return nil
			}
			if row.PayoutStatus == AdtyManualRefundPayoutSuccess {
				return ErrAdtyIdempotencyConflict
			}
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if status == AdtyManualRefundPayoutSuccess && ext.PaidAmount.IsPositive() {
			candidate := *row
			candidate.PayoutStatus = status
			candidate.PayoutAmount = payout.Amount
			candidate.PayoutCurrency = currency
			candidateDelta := adtyManualRefundOrderCurrencyDelta(ext, candidate)
			if adtyManualRefundCumulativeOrderCurrencyAmount(ext, rows, row.RefundId, candidateDelta).GreaterThan(ext.PaidAmount) {
				return common.NewMessage("Refund amount exceeds the paid order amount")
			}
		}
		// S+H+U+X <= L must still hold before recording a non-failed payout (R1-004).
		if status != AdtyManualRefundPayoutFailed {
			if row.ReconcileOrphanId > 0 {
				if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
					return err
				}
			}
			occCheck, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			if occCheck.OccupiedQuota > occCheck.FaceQuota {
				return common.NewMessage("Refund amount exceeds the remaining principal")
			}
		}
		// 与申请、完成两处同一道闸：记录打款前必须自己确认这笔单有现金背书。
		// 补丁之前就已经 approved 的行到这里会直接落一个线下付款事实。
		// 幂等重放分支（PayoutRecordedAt > 0）在上面已经 return，不受影响。
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		if ext.IsOwnerSelfUse() && status != AdtyManualRefundPayoutFailed {
			if _, err := confirmOwnerRefundBackingTx(tx, ext, row); err != nil {
				return err
			}
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"payout_status":      status,
			"payout_currency":    currency,
			"payout_amount":      payout.Amount,
			"payout_at":          payout.PaidAt,
			"payout_recorded_at": now,
			"payout_voucher":     voucher,
			"payout_operator_id": operatorID,
			"payout_idem_key":    idemKey,
		}).Error; err != nil {
			return err
		}
		if voucher != "" {
			if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Update("refund_proof", voucher).Error; err != nil {
				return err
			}
		}
		row.PayoutStatus, row.PayoutCurrency, row.PayoutAmount = status, currency, payout.Amount
		row.PayoutAt, row.PayoutRecordedAt, row.PayoutVoucher = payout.PaidAt, now, voucher
		row.PayoutOperatorId, row.PayoutIdemKey = operatorID, idemKey
		for i := range rows {
			if rows[i].RefundId == row.RefundId {
				rows[i] = *row
			}
		}
		occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		result = adtyManualRefundView(row, occ, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// CompleteAdtyTopUpManualRefund marks the refund overall complete only after
// apply, approve, internal reclaim, bonus plan, commission plan, and a
// successful offline payout have been persisted. Gift reclaim and commission
// fund movement use completed S, including this refund in the same transaction.
func CompleteAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return CompleteAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func CompleteAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepComplete, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	var userID int
	var deducted int64
	var committedTopUp *TopUp
	var committedExt *AdtyTopupOrder
	replay := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		if row.Status == AdtyManualRefundStatusCompleted {
			if (row.CompleteIdemKey != "" && row.CompleteIdemKey != idemKey) || row.CompleteOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			var existing *AdtyBalanceLedger
			if ext.TeamId == 0 {
				existing, err = FindAdtyLedgerByIdemKeyTx(tx, row.CompleteIdemKey)
				if err != nil {
					return err
				}
			}
			occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(row, occ, existing)
			replay = true
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		// S+H+U+X <= L must still hold at completion time (R1-004).
		hasConfirmedOfflinePayout := row.PayoutRecordedAt > 0 && row.PayoutStatus == AdtyManualRefundPayoutSuccess
		if row.ReconcileOrphanId > 0 && !hasConfirmedOfflinePayout {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		occCheck, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if occCheck.OccupiedQuota > occCheck.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		// 申请阶段的那道闸挡不住「补丁之前就已经 approved」的单：它们仍在流程里，
		// 完成时会直接走到付款。这里必须复核一次，而且要在任何扣减/写账之前。
		// 幂等重放分支在上面已经 return，不会到这里，所以已完成的单不受影响。
		// 本校验不是完成阶段专属：申请、审批、记录打款、完成四个入口各有一份（ISS-R4-0053）。
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		var before, checkinQuota int64
		if ext.TeamId == 0 {
			// R2-022 / R3-08: Pre-read commission inviter_id (both subsite and main-site)
			// and lock [invitee, inviter] in strict ascending user_id order to prevent
			// AB-BA deadlocks with commission clawback and referral write transactions.
			var inviterID int
			if ext.SiteId > 0 {
				hasSiteInviteCommTable, err := AdtyTableExists(tx, &AdtySiteInviteCommission{})
				if err != nil {
					return err
				}
				if hasSiteInviteCommTable {
					var commStub AdtySiteInviteCommission
					if err := tx.Select("inviter_id").Where("trade_no = ?", ext.TradeNo).Limit(1).Find(&commStub).Error; err != nil {
						return err
					}
					inviterID = commStub.InviterId
				}
			} else if ext.SiteId == 0 {
				hasRefCommTable, err := AdtyTableExists(tx, &ReferralCommission{})
				if err != nil {
					return err
				}
				if hasRefCommTable {
					var refStub ReferralCommission
					if err := tx.Select("affiliate_user_id").Where("source_type = ? AND source_trade_no = ?", ReferralSourceTopup, ext.TradeNo).Limit(1).Find(&refStub).Error; err != nil {
						return err
					}
					inviterID = refStub.AffiliateUserId
				}
			}
			if inviterID > 0 && inviterID < topUp.UserId {
				var inviter User
				if err := AdtyLockForUpdate(tx).Select("id").First(&inviter, inviterID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
			before, checkinQuota, err = lockUserQuotaForRefundTx(tx, topUp.UserId)
			if err != nil {
				return err
			}
			if inviterID > topUp.UserId {
				var inviter User
				if err := AdtyLockForUpdate(tx).Select("id").First(&inviter, inviterID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
		} else {
			var team AdtyTeam
			if err := AdtyLockForUpdate(tx).First(&team, ext.TeamId).Error; err != nil {
				return err
			}
			if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
				return err
			}
		}
		if row.ReclaimedAt == 0 {
			return common.NewMessage("Internal principal reclaim has not been recorded")
		}
		if row.BonusAt == 0 {
			return common.NewMessage("Gift reclaim has not been recorded")
		}
		if row.CommissionAt == 0 {
			return common.NewMessage("Commission handling has not been recorded")
		}
		if row.ReconcileOrphanId > 0 {
			if row.PayoutStatus == AdtyManualRefundPayoutUnknown {
				return common.NewMessage("Offline payout has not been confirmed")
			}
		} else if row.PayoutRecordedAt == 0 || row.PayoutStatus != AdtyManualRefundPayoutSuccess {
			return common.NewMessage("Offline payout has not been confirmed")
		}
		var ownerLot *AdtyFundBatch
		if ext.IsOwnerSelfUse() {
			var err error
			ownerLot, err = confirmOwnerRefundBackingTx(tx, ext, row)
			if err != nil {
				return err
			}
		}
		var planned, bonusTaken, bonusShortfall int64
		var ledger *AdtyBalanceLedger
		if ext.TeamId == 0 {
			if !ext.IsOwnerSelfUse() {
				if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
					return err
				}
			}
			if existing, err := FindAdtyLedgerByIdemKeyTx(tx, idemKey); err != nil {
				return err
			} else if existing != nil {
				return ErrAdtyIdempotencyConflict
			}
			planned, err = adtyPlannedBonusQuotaTx(tx, ext, rows, row.RefundId, row.RequestQuota, row.RequestUSD)
			if err != nil {
				return err
			}
			_, remainingBonus, err := adtyOrderLotRemainingTx(tx, topUp.UserId, tradeNo)
			if err != nil {
				return err
			}
			spendable := adtySpendableQuota(before, checkinQuota)
			bonusTaken = planned
			if remainingBonus < bonusTaken {
				bonusTaken = remainingBonus
			}
			if spendable < bonusTaken {
				bonusTaken = spendable
			}
			if bonusTaken < 0 {
				bonusTaken = 0
			}
			bonusShortfall = planned - bonusTaken
			if err := adtyDebitUserQuotaTx(tx, topUp.UserId, bonusTaken); err != nil {
				return err
			}
			if bonusTaken > 0 {
				if taken, err := ReclaimAdtyFundBatchesBySourceTx(tx, topUp.UserId, tradeNo, 0, bonusTaken); err != nil {
					return err
				} else if taken != bonusTaken {
					return common.NewMessage("Gift reclaim could not be applied to this order")
				}
			}
			ledger = adtyManualRefundLedger(topUp.UserId, bonusTaken, before, tradeNo,
				row.Reason+" [manual_bonus="+adtyQuotaUSDString(bonusTaken)+" refund_id="+refundID+"]",
				operatorID, idemKey)
			if err := InsertAdtyLedgerTx(tx, ledger); err != nil {
				return err
			}
		} else {
			for _, other := range rows {
				if other.RefundId != row.RefundId && other.CompleteIdemKey == idemKey {
					return ErrAdtyIdempotencyConflict
				}
			}
		}
		now := common.GetTimestamp()
		newRefundQuota := ext.RefundQuota + row.RequestQuota
		status := topUp.Status
		if newRefundQuota >= ext.FaceQuota() {
			status = TopUpStatusRefunded
		}
		if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", status).Error; err != nil {
			return err
		}
		// R4-013 / R13-026: Accumulate adty_topup_orders.refund_amount in the order's
		// payment currency via the shared helper used by Apply and RecordPayout.
		refundAmountDelta := adtyManualRefundOrderCurrencyDelta(ext, *row)
		nextRefundAmount := ext.RefundAmount.Add(refundAmountDelta)
		if ext.PaidAmount.IsPositive() && nextRefundAmount.GreaterThan(ext.PaidAmount) {
			return common.NewMessage("Refund amount exceeds the paid order amount")
		}
		if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Updates(map[string]any{
			"refunded_at":   now,
			"refund_reason": row.Reason,
			"refund_quota":  newRefundQuota,
			"refund_amount": nextRefundAmount,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(row).Updates(map[string]any{
			"status":                AdtyManualRefundStatusCompleted,
			"bonus_planned_quota":   planned,
			"bonus_deducted_quota":  bonusTaken,
			"bonus_shortfall_quota": bonusShortfall,
			"complete_operator_id":  operatorID,
			"completed_at":          now,
			"complete_idem_key":     idemKey,
		}).Error; err != nil {
			return err
		}
		row.Status = AdtyManualRefundStatusCompleted
		row.BonusPlannedQuota = planned
		row.BonusDeductedQuota, row.BonusShortfallQuota = bonusTaken, bonusShortfall
		row.CompleteOperatorId, row.CompletedAt, row.CompleteIdemKey = operatorID, now, idemKey
		topUp.Status = status
		ext.RefundedAt, ext.RefundReason = now, row.Reason
		ext.RefundQuota, ext.RefundAmount = newRefundQuota, nextRefundAmount
		ext.RefundDeductedQuota = row.DeductedPrincipalQuota + bonusTaken
		ext.RefundBonusQuota = bonusTaken
		if AdtyAfterTopUpRefundedTx != nil {
			if err := AdtyAfterTopUpRefundedTx(tx, topUp, ext); err != nil {
				return err
			}
		}
		if ext.IsOwnerSelfUse() && ownerLot != nil {
			if err := migrateClosedOwnerLotIfUnencumberedTx(tx, ext, ownerLot, row, operatorID, "complete"); err != nil {
				return err
			}
		}
		userID, deducted = topUp.UserId, bonusTaken
		committedTopUp, committedExt = topUp, ext
		for i := range rows {
			if rows[i].RefundId == row.RefundId {
				rows[i] = *row
			}
		}
		occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		result = adtyManualRefundView(row, occ, ledger)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !replay && deducted > 0 {
		if err := invalidateUserCache(userID); err != nil {
			common.SysError(common.LogText("refund cache update failed user_id=%d: %s", userID, err.Error()))
			recordWalletCacheReview(userID, -deducted, "manual refund complete", err)
		}
	}
	if !replay && AdtyAfterTopUpRefundCommitted != nil && committedTopUp != nil {
		AdtyAfterTopUpRefundCommitted(committedTopUp, committedExt)
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// TerminateAdtyTopUpManualRefund formally ends a refund after payout failure
// (or before payout confirmation) and releases H/U. Team, owner self-use, and
// ordinary personal customer refunds all atomically reverse any internal
// principal reclaim and symmetric operating wallet movement (R1-006).
func TerminateAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey, note string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return TerminateAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey, note)
}

func TerminateAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey, note string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepTerminate, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	var releasedUserID int
	trimmedNote := strings.TrimSpace(note)
	err = DB.Transaction(func(tx *gorm.DB) error {
		_, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		if row.Status == AdtyManualRefundStatusTerminated {
			if (row.TerminateIdemKey != "" && row.TerminateIdemKey != idemKey) ||
				row.TerminateOperatorId != operatorID || row.TerminateNote != trimmedNote {
				return ErrAdtyIdempotencyConflict
			}
			// Older releases closed the refund without reversing the reclaim.
			if ext.TeamId > 0 && row.DeductedPrincipalQuota > 0 {
				if err := releaseAdtyTeamRefundTx(tx, ext, row, operatorID); err != nil {
					return err
				}
			} else if ext.TeamId == 0 && !ext.IsOwnerSelfUse() && row.ReclaimedAt > 0 && row.DeductedPrincipalQuota > 0 {
				restored, err := releaseCustomerManualRefundTx(tx, ext, row, operatorID)
				if err != nil {
					return err
				}
				if restored {
					releasedUserID = row.UserId
				}
			}
			occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(row, occ, nil)
			return nil
		}
		if row.Status == AdtyManualRefundStatusCompleted {
			return common.NewMessage("This refund is already complete")
		}
		if row.PayoutStatus == AdtyManualRefundPayoutSuccess {
			return common.NewMessage("A confirmed offline payout cannot be terminated")
		}
		if row.PayoutStatus == AdtyManualRefundPayoutUnknown {
			return common.NewMessage("An unknown offline payout cannot be terminated before failure is confirmed")
		}
		if row.PayoutRecordedAt > 0 && row.PayoutStatus != AdtyManualRefundPayoutFailed {
			return common.NewMessage("This refund cannot be terminated")
		}
		if ext.TeamId > 0 && row.DeductedPrincipalQuota > 0 {
			if err := releaseAdtyTeamRefundTx(tx, ext, row, operatorID); err != nil {
				return err
			}
		} else if ext.IsOwnerSelfUse() && row.ApprovedAt > 0 {
			if err := releaseOwnerRefundTx(tx, ext, row, operatorID, idemKey); err != nil {
				return err
			}
			if row.ReclaimedAt > 0 {
				releasedUserID = row.UserId
			}
		} else if ext.IsOwnerSelfUse() {
			var owner User
			if err := lockForUpdate(tx).Select("id").First(&owner, ext.UserId).Error; err != nil {
				return err
			}
			var lot AdtyFundBatch
			lres := lockForUpdate(tx).
				Where("user_id = ? AND source = ? AND kind = ? AND site_id = ?", ext.UserId, ext.TradeNo, AdtyFundBatchKindPrincipal, ext.SiteId).
				Limit(1).Find(&lot)
			if lres.Error != nil {
				return lres.Error
			}
			if lres.RowsAffected > 0 {
				if err := migrateClosedOwnerLotIfUnencumberedTx(tx, ext, &lot, row, operatorID, "terminate"); err != nil {
					return err
				}
			}
		} else if ext.TeamId == 0 && !ext.IsOwnerSelfUse() && row.ReclaimedAt > 0 && row.DeductedPrincipalQuota > 0 {
			restored, err := releaseCustomerManualRefundTx(tx, ext, row, operatorID)
			if err != nil {
				return err
			}
			if restored {
				releasedUserID = row.UserId
			}
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"status":                AdtyManualRefundStatusTerminated,
			"terminate_operator_id": operatorID,
			"terminated_at":         now,
			"terminate_idem_key":    idemKey,
			"terminate_note":        trimmedNote,
		}).Error; err != nil {
			return err
		}
		row.Status = AdtyManualRefundStatusTerminated
		row.TerminateOperatorId, row.TerminatedAt, row.TerminateIdemKey = operatorID, now, idemKey
		row.TerminateNote = trimmedNote
		for i := range rows {
			if rows[i].RefundId == row.RefundId {
				rows[i] = *row
			}
		}
		occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		result = adtyManualRefundView(row, occ, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if releasedUserID > 0 {
		if err := invalidateUserCache(releasedUserID); err != nil {
			common.SysError(common.LogText("refund cache update failed user_id=%d: %s", releasedUserID, err.Error()))
			recordWalletCacheReview(releasedUserID, 0, "manual refund terminate", err)
		}
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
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
