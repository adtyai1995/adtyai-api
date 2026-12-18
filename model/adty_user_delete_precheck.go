package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Cancellation is refused until the named category is finished or formally
// terminated through an existing official flow. These errors do not settle funds.
var (
	ErrUserDeleteUnfinishedPayment      = errors.New("Finish unfinished payments before deleting this account")
	ErrUserDeleteInFlightBilling        = errors.New("Finish in-flight API billing before deleting this account")
	ErrUserDeleteOpenBillingHold        = errors.New("Resolve open shortfall holds before deleting this account")
	ErrUserDeleteUnfinishedRefund       = errors.New("Finish unfinished refunds before deleting this account")
	ErrUserDeleteUnfinishedWithdraw     = errors.New("Finish unfinished withdrawals before deleting this account")
	ErrUserDeletePendingBalanceReq      = errors.New("Finish pending staff balance-approval requests before deleting this account")
	ErrUserDeleteActiveStaff            = errors.New("Revoke the staff identity before deleting this account")
	ErrUserDeleteUnfinishedTeamFinance  = errors.New("Finish unfinished team finance before deleting this account")
	ErrUserDeleteUnfinishedVoucher      = errors.New("Finish unredeemed or frozen vouchers before deleting this account")
	ErrUserDeletePendingGiftFulfillment = errors.New("Wait for pending recharge bonuses to finish before deleting this account")
	ErrUserDeleteUnsettledSiteEarning   = errors.New("Finish unsettled site earnings before deleting this account")
	ErrUserDeleteArchivedSiteNotCleared = errors.New("Clear archived site funds, freezes, negative balances, and custom domains before deleting this account")
	ErrUserDeleteAssetsRequireWaiver    = errors.New("Confirm forfeiture of remaining balance and commissions before deleting this account")
	ErrUserDeleteAssetsRequireRoot      = errors.New("This user still has a balance or unsettled commission. Ask Root to settle it before deleting.")
)

// CheckUserDeletePreconditions performs a read-only eligibility check so
// self-deletion can reject blocked accounts before consuming one-time proofs
// or email verification codes. The deletion transaction still enforces every
// check under row locks.
func CheckUserDeletePreconditions(userId int) error {
	if DB == nil || userId <= 0 {
		return common.NewMessage("ID is empty!")
	}
	var user User
	if err := DB.Select("id", "role").First(&user, userId).Error; err != nil {
		return err
	}
	if user.Role == common.RoleRootUser {
		return ErrCannotDeleteRootUser
	}
	ownsSite, err := userOwnsOpenSite(DB, userId)
	if err != nil {
		return err
	}
	if ownsSite {
		return ErrSiteOwnerCannotDelete
	}
	return rejectUserDeletePreconditions(DB, userId)
}

// rejectUserDeletePreconditions blocks soft-delete and hard-delete when the
// account still has an active staff binding or unfinished financial work.
// It does not refund, pay out, forfeit, or rewrite ledgers.
func rejectUserDeletePreconditions(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	if err := rejectActiveStaffIdentityForDelete(tx, userId); err != nil {
		return err
	}
	if err := rejectUnfinishedTeamFinanceForDelete(tx, userId); err != nil {
		return err
	}
	if blocked, err := userDeleteHasRows(tx, &PaymentOrder{}, "user_id = ? AND status = ?", userId, common.TopUpStatusPending); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedPayment
	}
	// BillingDead 也算未了结：钱还停在这条 op 里，删号就把唯一的线索一起删了。
	if blocked, err := userDeleteHasRows(tx, &BillingOperation{}, "user_id = ? AND state IN ?", userId, []string{
		BillingReserved, BillingSettlePending, BillingRefundPending, BillingDead,
	}); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteInFlightBilling
	}
	if blocked, err := HasPendingSiteInviteFundingForInviterTx(tx, userId); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteInFlightBilling
	}
	// R9-P1-07: Block deletion while unsettled operating/consume principal events
	// remain for this user so forfeiture cannot drift operating wallet balances or
	// swallow earned referral commissions prior to hourly settlement.
	if blocked, err := userDeleteHasRows(tx, &AdtyOperatingPrincipalEvent{}, "user_id = ? AND settled = ?", userId, false); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteInFlightBilling
	}
	if hasHold, err := HasOpenAdtyBillingHoldTx(tx, userId); err != nil {
		return err
	} else if hasHold {
		return ErrUserDeleteOpenBillingHold
	}
	if blocked, err := userDeleteHasRows(tx, &AdtyManualRefund{},
		"user_id = ? AND (status IN ? OR (payout_status = ? AND status NOT IN ?))",
		userId,
		[]string{AdtyManualRefundStatusSubmitted, AdtyManualRefundStatusApproved},
		AdtyManualRefundPayoutUnknown,
		[]string{AdtyManualRefundStatusCompleted, AdtyManualRefundStatusTerminated},
	); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedRefund
	}
	if blocked, err := userHasUnfinishedWithdrawals(tx, userId); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedWithdraw
	}
	if err := rejectUnfinishedVouchersForDelete(tx, userId); err != nil {
		return err
	}
	if blocked, err := userDeleteHasRows(tx, &AdtyGiftFulfillment{},
		"user_id = ? AND status IN ?",
		userId, []string{AdtyGiftFulfillmentPending, AdtyGiftFulfillmentPendingReview},
	); err != nil {
		return err
	} else if blocked {
		return ErrUserDeletePendingGiftFulfillment
	}
	if err := rejectUnsettledSiteEarningsForDelete(tx, userId); err != nil {
		return err
	}
	if err := rejectArchivedSiteNotClearedForDelete(tx, userId); err != nil {
		return err
	}
	if err := rejectRestrictedFundWritesForDelete(tx, userId); err != nil {
		return err
	}
	return rejectAttributablePaymentOrphansForDelete(tx, userId)
}

func rejectRestrictedFundWritesForDelete(tx *gorm.DB, userId int) error {
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{AccountID: userId}); err != nil {
		return err
	}
	hasAnom, err := AdtyTableExists(tx, &AdtyAnomalyDisposition{})
	if err != nil {
		return err
	}
	if hasAnom {
		// R17-01: User deletion forfeits all batches/commissions and soft-deletes the account,
		// so any reviewing anomaly tied directly to this account (including order-scoped ones),
		// any of this user's payment_orders, or any remaining fund batch source/originating site
		// must block deletion until the Finance review is closed.
		var accountOrderBlocked int64
		if err := tx.Model(&AdtyAnomalyDisposition{}).
			Where("status = ? AND account_id = ?", "reviewing", userId).
			Limit(1).Count(&accountOrderBlocked).Error; err != nil {
			return err
		}
		if accountOrderBlocked > 0 {
			return ErrAdtyFundWriteRestricted
		}
		if hasOrders, oErr := AdtyTableExists(tx, &PaymentOrder{}); oErr != nil {
			return oErr
		} else if hasOrders {
			var orderBlocked int64
			if err := tx.Model(&AdtyAnomalyDisposition{}).
				Joins("JOIN payment_orders ON payment_orders.trade_no = adty_anomaly_dispositions.order_ref").
				Where("adty_anomaly_dispositions.status = ? AND adty_anomaly_dispositions.order_ref <> '' AND payment_orders.user_id = ?", "reviewing", userId).
				Limit(1).Count(&orderBlocked).Error; err != nil {
				return err
			}
			if orderBlocked > 0 {
				return ErrAdtyFundWriteRestricted
			}
		}
		if hasBatches, bErr := AdtyTableExists(tx, &AdtyFundBatch{}); bErr != nil {
			return bErr
		} else if hasBatches {
			var batchOrderBlocked int64
			if err := tx.Model(&AdtyAnomalyDisposition{}).
				Joins("JOIN adty_fund_batches ON adty_fund_batches.source = adty_anomaly_dispositions.order_ref").
				Where("adty_anomaly_dispositions.status = ? AND adty_anomaly_dispositions.order_ref <> '' AND adty_fund_batches.user_id = ? AND adty_fund_batches.remaining > 0 AND adty_fund_batches.source <> ''", "reviewing", userId).
				Limit(1).Count(&batchOrderBlocked).Error; err != nil {
				return err
			}
			if batchOrderBlocked > 0 {
				return ErrAdtyFundWriteRestricted
			}
			siteSet := map[int]struct{}{}
			var batchSites []int
			if err := tx.Model(&AdtyFundBatch{}).
				Where("user_id = ? AND remaining > 0 AND site_id IS NOT NULL AND site_id > 0", userId).
				Distinct("site_id").Pluck("site_id", &batchSites).Error; err != nil {
				return err
			}
			for _, sid := range batchSites {
				if sid > 0 {
					siteSet[sid] = struct{}{}
				}
			}
			var sources []string
			if err := tx.Model(&AdtyFundBatch{}).
				Where("user_id = ? AND remaining > 0 AND source <> '' AND (kind = ? OR site_id IS NULL)", userId, AdtyFundBatchKindBonus).
				Distinct("source").Pluck("source", &sources).Error; err != nil {
				return err
			}
			if len(sources) > 0 {
				if hasOrders, oErr := AdtyTableExists(tx, &PaymentOrder{}); oErr != nil {
					return oErr
				} else if hasOrders {
					var originSites []int
					if err := tx.Model(&PaymentOrder{}).
						Where("trade_no IN ? AND site_id > 0", sources).
						Distinct("site_id").Pluck("site_id", &originSites).Error; err != nil {
						return err
					}
					for _, sid := range originSites {
						if sid > 0 {
							siteSet[sid] = struct{}{}
						}
					}
				}
			}
			for sid := range siteSet {
				if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{
					SiteID:    sid,
					AccountID: userId,
				}); err != nil {
					return err
				}
			}
		}
	}
	hasComm, err := AdtyTableExists(tx, &ReferralCommission{})
	if err != nil || !hasComm {
		return err
	}
	var comms []ReferralCommission
	if err := tx.Select("site_id", "source_trade_no").
		Where("affiliate_user_id = ? AND ((program_kind = ? AND (status IN ? OR (status IN ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)))) OR ((program_kind = '' OR program_kind = ?) AND status IN ?))",
			userId,
			ReferralProgramSiteInvite,
			[]string{AdtySiteCommissionPendingCoverage, AdtySiteCommissionRiskHeld},
			[]string{AdtySiteCommissionCovered, AdtySiteCommissionAvailable},
			ReferralProgramMain,
			[]string{ReferralCommissionStatusPending, ReferralCommissionStatusRiskHeld, ReferralCommissionStatusAvailable},
		).
		Order("id ASC").
		Find(&comms).Error; err != nil {
		return err
	}
	for _, c := range comms {
		if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{
			SiteID:    c.SiteId,
			AccountID: userId,
			OrderRef:  c.SourceTradeNo,
		}); err != nil {
			return err
		}
	}
	return nil
}

func rejectActiveStaffIdentityForDelete(tx *gorm.DB, userId int) error {
	var staffSiteId int
	if err := tx.Model(&User{}).Where("id = ?", userId).Select("staff_site_id").Scan(&staffSiteId).Error; err != nil {
		return err
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return err
	}
	if !hasStaffTable {
		if staffSiteId != 0 {
			return ErrUserDeleteActiveStaff
		}
		return nil
	}
	var active int64
	if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ? AND status <> ?", userId, "deleted").Count(&active).Error; err != nil {
		return err
	}
	if active > 0 {
		return ErrUserDeleteActiveStaff
	}
	if staffSiteId == 0 {
		return nil
	}
	// Official staff delete leaves StaffSiteId set and a deleted membership
	// tombstone. That is already revoked. A leftover binding without a
	// tombstone is still treated as an active staff identity.
	var recorded int64
	if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ?", userId).Count(&recorded).Error; err != nil {
		return err
	}
	if recorded == 0 {
		return ErrUserDeleteActiveStaff
	}
	return nil
}

func rejectUnfinishedTeamFinanceForDelete(tx *gorm.DB, userId int) error {
	// Check whether userId (as a team member) has any unresolved team-paid shortfall
	// hold or unprojected settled team billing shortfall. HasOpenAdtyBillingHoldTx
	// intentionally excludes payer_kind='team' for personal holds, so enforce it here.
	if hasMemberShortfall, err := userHasOpenTeamShortfallTx(tx, userId, nil); err != nil {
		return err
	} else if hasMemberShortfall {
		return ErrUserDeleteOpenBillingHold
	}

	hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
	if err != nil {
		return err
	}
	if !hasTeamTable {
		return nil
	}
	var ownedTeams []AdtyTeam
	if err := tx.Select("id", "status").Where("leader_user_id = ?", userId).Find(&ownedTeams).Error; err != nil {
		return err
	}
	if len(ownedTeams) == 0 {
		return nil
	}
	teamIDs := make([]int64, 0, len(ownedTeams))
	activeTeamIDs := make([]int64, 0, len(ownedTeams))
	for _, team := range ownedTeams {
		teamIDs = append(teamIDs, team.Id)
		if team.Status == AdtyTeamStatusActive {
			activeTeamIDs = append(activeTeamIDs, team.Id)
		}
	}
	// Block leader deletion while any team member has in-flight team-paid billing operations.
	if blocked, err := userDeleteHasRows(tx, &BillingOperation{}, "payer_kind = ? AND payer_team_id IN ? AND state IN ?",
		BillingPayerTeam, teamIDs, []string{
			BillingReserved, BillingSettlePending, BillingRefundPending, BillingDead,
		}); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedTeamFinance
	}
	// Block leader deletion while any led team still has an unresolved team shortfall.
	if hasTeamShortfall, err := userHasOpenTeamShortfallTx(tx, 0, teamIDs); err != nil {
		return err
	} else if hasTeamShortfall {
		return ErrUserDeleteUnfinishedTeamFinance
	}
	if len(activeTeamIDs) == 0 {
		return nil
	}
	hasOrderTable, err := AdtyTableExists(tx, &PaymentOrder{})
	if err != nil {
		return err
	}
	if !hasOrderTable {
		return nil
	}
	var count int64
	err = tx.Model(&PaymentOrder{}).
		Where("team_id IN ? AND status = ?", activeTeamIDs, common.TopUpStatusPending).
		Count(&count).Error
	if err != nil {
		return err
	}
	if count > 0 {
		return ErrUserDeleteUnfinishedTeamFinance
	}
	return nil
}

// userHasOpenTeamShortfallTx reports unresolved team-paid billing shortfalls
// either for a specific member (userId > 0) or across a set of led teams (len(teamIDs) > 0).
func userHasOpenTeamShortfallTx(tx *gorm.DB, userId int, teamIDs []int64) (bool, error) {
	if tx == nil || (userId <= 0 && len(teamIDs) == 0) {
		return false, nil
	}
	hasOpTable, err := AdtyTableExists(tx, &BillingOperation{})
	if err != nil {
		return false, err
	}
	if !hasOpTable {
		return false, nil
	}
	opQ := tx.Model(&BillingOperation{}).
		Where("payer_kind = ? AND (hold_status = ? OR (state = ? AND shortfall > 0 AND hold_status <> ?))",
			BillingPayerTeam, AdtyBillingHoldOpen, BillingSettled, AdtyBillingHoldResolved)
	if userId > 0 {
		opQ = opQ.Where("user_id = ?", userId)
	} else {
		opQ = opQ.Where("payer_team_id IN ?", teamIDs)
	}
	opQ = opQ.Where("NOT (billing_operations.operation_key LIKE 'direct:%' AND EXISTS ("+
		"SELECT 1 FROM billing_operations root WHERE root.user_id = billing_operations.user_id "+
		"AND root.state IN (?, ?) AND root.operation_key LIKE 'request:%' "+
		"AND billing_operations.operation_key LIKE ('direct:' || SUBSTR(root.operation_key, 9) || ':%')))",
		BillingSettled, BillingRefunded)
	opQ = opQ.Where("NOT (billing_operations.operation_key LIKE 'violation:%' AND EXISTS ("+
		"SELECT 1 FROM billing_operations root WHERE root.user_id = billing_operations.user_id "+
		"AND root.hold_status IN (?, ?) AND root.operation_key LIKE 'request:%' "+
		"AND (root.operation_key = billing_operations.earning_root_key OR billing_operations.operation_key LIKE ('violation:' || SUBSTR(root.operation_key, 9) || ':%'))))",
		AdtyBillingHoldOpen, AdtyBillingHoldResolved)
	return adtyRowExists(opQ)
}

func userHasUnfinishedWithdrawals(tx *gorm.DB, userId int) (bool, error) {
	return userDeleteHasRows(tx, &AdtyWithdrawal{},
		"user_id = ? AND ((domain IN ? AND status IN ?) OR (domain IN ? AND status IN ?))",
		userId,
		[]string{AdtyWithdrawalDomainSiteOwner, AdtyWithdrawalDomainSiteOwnerMarginRefund}, []string{AdtyWithdrawalStatusPending, AdtyWithdrawalStatusPaying},
		[]string{AdtyWithdrawalDomainSiteInvite, AdtyWithdrawalDomainMainReferral}, []string{AdtyWithdrawalStatusPending, AdtyWithdrawalStatusApproved},
	)
}

// rejectUnfinishedVouchersForDelete refuses cancellation when the user is the
// issuer of a pending or frozen code, or the owner of a site (including a
// closed site) that still has a bound unredeemed owner/margin code. It does
// not cancel or redeem the codes; G.8.15 remains the official cancel path.
func rejectUnfinishedVouchersForDelete(tx *gorm.DB, userId int) error {
	if blocked, err := userDeleteHasRows(tx, &AdtyVoucher{},
		"issuer_id = ? AND status IN ?", userId, []string{AdtyVoucherStatusPending, AdtyVoucherStatusFrozen},
	); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedVoucher
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return err
	}
	hasVoucherTable, err := AdtyTableExists(tx, &AdtyVoucher{})
	if err != nil {
		return err
	}
	if !hasSiteTable || !hasVoucherTable {
		return nil
	}
	var siteIDs []int
	if err := tx.Model(&AdtySite{}).Where("owner_user_id = ?", userId).Pluck("id", &siteIDs).Error; err != nil {
		return err
	}
	if len(siteIDs) == 0 {
		return nil
	}
	blocked, err := userDeleteHasRows(tx, &AdtyVoucher{},
		"target_site_id IN ? AND purpose IN ? AND status IN ?",
		siteIDs,
		[]string{AdtyVoucherPurposeSiteOwner, AdtyVoucherPurposeSiteMargin},
		[]string{AdtyVoucherStatusPending, AdtyVoucherStatusFrozen},
	)
	if err != nil {
		return err
	}
	if blocked {
		return ErrUserDeleteUnfinishedVoucher
	}
	return nil
}

// rejectUnsettledSiteEarningsForDelete refuses cancellation when daily site
// earnings or R-49 hourly earning events for this owner are still unsettled or
// awaiting review, including leftovers after the site has already closed (R7-P1-03).
func rejectUnsettledSiteEarningsForDelete(tx *gorm.DB, userId int) error {
	blocked, err := userDeleteHasRows(tx, &AdtySiteEarningDaily{},
		"site_owner_user_id = ? AND kind IN ? AND status = ?",
		userId, []string{AdtySiteEarningUsage, AdtySiteEarningRefund}, AdtySiteEarningPending,
	)
	if err != nil {
		return err
	}
	if blocked {
		return ErrUserDeleteUnsettledSiteEarning
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil || !hasSiteTable {
		return err
	}
	hasEventTable, err := AdtyTableExists(tx, &AdtySiteEarningEvent{})
	if err != nil || !hasEventTable {
		return err
	}
	var ownedSiteIDs []int
	if err := tx.Model(&AdtySite{}).
		Where("owner_user_id = ?", userId).
		Pluck("id", &ownedSiteIDs).Error; err != nil {
		return err
	}
	if len(ownedSiteIDs) == 0 {
		return nil
	}
	var pendingEvents int64
	if err := tx.Model(&AdtySiteEarningEvent{}).
		Where("site_id IN ? AND (projected = ? OR review_status = ?)", ownedSiteIDs, false, AdtyEarningNeedsReview).
		Count(&pendingEvents).Error; err != nil {
		return err
	}
	if pendingEvents > 0 {
		return ErrUserDeleteUnsettledSiteEarning
	}
	hasChildNeg, err := HasAdtyEligibleUnprojectedChildNegativesTx(tx, ownedSiteIDs)
	if err != nil {
		return err
	}
	if hasChildNeg {
		return ErrUserDeleteUnsettledSiteEarning
	}
	hasChildPos, err := HasAdtyEligibleUnsettledChildPositivesTx(tx, ownedSiteIDs)
	if err != nil {
		return err
	}
	if hasChildPos {
		return ErrUserDeleteUnsettledSiteEarning
	}
	return nil
}

func adtyUnsettledPartnerEventSQL(tx *gorm.DB, alias string) string {
	col := "partner_accounting"
	if alias != "" {
		col = alias + ".partner_accounting"
	}
	if tx != nil && tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
		return `COALESCE(` + col + ` ->> 'settled', 'false') <> 'true'`
	}
	return `COALESCE(CAST(json_extract(` + col + `, '$.settled') AS TEXT), 'false') NOT IN ('true', '1')`
}

// HasAdtyEligibleUnprojectedChildNegativesTx reports whether any child site referred by
// referrerSiteIDs has unprojected OR deferred-unsettled (projected=true with unsettled
// partner_accounting) negative earning events that could still claw back historical
// partner commissions earned before the referral stopped or referrer closed.
func HasAdtyEligibleUnprojectedChildNegativesTx(tx *gorm.DB, referrerSiteIDs []int) (bool, error) {
	if tx == nil || len(referrerSiteIDs) == 0 {
		return false, nil
	}
	hasEarnEvents, err := AdtyTableExists(tx, &AdtySiteEarningEvent{})
	if err != nil || !hasEarnEvents {
		return false, err
	}
	var referrers []AdtySite
	if err := tx.Select("id", "closed_at").Where("id IN ?", referrerSiteIDs).Find(&referrers).Error; err != nil {
		return false, err
	}
	closedAtByReferrer := make(map[int]int64, len(referrers))
	for _, ref := range referrers {
		closedAtByReferrer[ref.Id] = ref.ClosedAt
	}
	var children []AdtySite
	if err := tx.Select("id", "referrer_site_id", "referrer_bound_at", "referrer_stopped_at").
		Where("referrer_site_id IN ?", referrerSiteIDs).
		Find(&children).Error; err != nil {
		return false, err
	}
	if len(children) == 0 {
		return false, nil
	}
	hasCommTable, err := AdtyTableExists(tx, &ReferralCommission{})
	if err != nil {
		return false, err
	}
	type pairKey struct {
		referrer int
		child    int
	}
	netCapByPair := make(map[pairKey]decimal.Decimal, len(children))
	if hasCommTable {
		childIDs := make([]int, 0, len(children))
		for _, ch := range children {
			childIDs = append(childIDs, ch.Id)
		}
		var rows []ReferralCommission
		if err := tx.Select("site_id", "referred_site_id", "status", "commission_amount", "credited_usd", "offset_applied_usd", "clawed_usd").
			Where("program_kind = ? AND site_id IN ? AND referred_site_id IN ? AND status <> ?",
				ReferralProgramSitePartner, referrerSiteIDs, childIDs, ReferralCommissionStatusClawedBack).
			Find(&rows).Error; err != nil {
			return false, err
		}
		for _, r := range rows {
			k := pairKey{referrer: r.SiteId, child: r.ReferredSiteId}
			cur := netCapByPair[k]
			if r.Status == ReferralCommissionStatusVoid {
				// Match settleSitePartnerHourTxWithCutoff: include prior clawed_usd and
				// offset_applied_usd on void rows (capped at gross commission_amount).
				delivered := r.CreditedUSD.Add(r.OffsetAppliedUSD).Add(r.ClawedUSD)
				if delivered.GreaterThan(r.CommissionAmount) {
					delivered = r.CommissionAmount
				}
				cur = cur.Add(delivered)
			} else {
				cur = cur.Add(r.CommissionAmount)
			}
			netCapByPair[k] = cur
		}
	}
	unsettledPartnerCond := adtyUnsettledPartnerEventSQL(tx, "")
	skippedStatuses := []string{AdtyEarningOriginalSkipped, AdtyEarningTaskUnearned}
	for _, ch := range children {
		cutoff := ch.ReferrerStoppedAt
		if refClosed := closedAtByReferrer[ch.ReferrerSiteId]; refClosed > 0 && (cutoff == 0 || refClosed < cutoff) {
			cutoff = refClosed
		}
		// If the referral has stopped or the referrer closed and there is zero positive
		// historical net partner commission cap, no child refund can ever claw back funds.
		if cutoff > 0 && hasCommTable {
			if capVal := netCapByPair[pairKey{referrer: ch.ReferrerSiteId, child: ch.Id}]; !capVal.IsPositive() {
				continue
			}
		}
		var negEvents []AdtySiteEarningEvent
		if err := tx.Select("operation_key", "root_operation_key", "created_at", "projected", "partner_accounting").
			Where("site_id = ? AND quota < 0 AND (projected = ? OR (projected = ? AND hour_slot <> '' AND partner_accounting IS NOT NULL AND (review_status IS NULL OR review_status NOT IN ?) AND "+unsettledPartnerCond+"))",
				ch.Id, false, true, skippedStatuses).
			Find(&negEvents).Error; err != nil {
			return false, err
		}
		if len(negEvents) == 0 {
			continue
		}
		rootKeys := make([]string, 0, len(negEvents))
		seenRoot := make(map[string]struct{}, len(negEvents))
		addRootKey := func(rk string) {
			if rk == "" {
				return
			}
			if _, ok := seenRoot[rk]; !ok {
				seenRoot[rk] = struct{}{}
				rootKeys = append(rootKeys, rk)
			}
		}
		hasUnprojectedWithRoot := make(map[string]bool)
		for _, evt := range negEvents {
			rk := strings.TrimSpace(evt.RootOperationKey)
			hasExplicitSources := evt.PartnerAccounting.Data != nil && len(evt.PartnerAccounting.Data.Sources) > 0
			if !evt.Projected {
				if cutoff <= 0 {
					return true, nil
				}
				if evt.CreatedAt <= cutoff {
					return true, nil
				}
				if rk == "" || strings.HasPrefix(rk, "legacy:") || rk == evt.OperationKey {
					return true, nil
				}
				addRootKey(rk)
				hasUnprojectedWithRoot[rk] = true
				continue
			}
			// Projected=true deferred partner negative event: evaluate actual source/root
			// timestamps against [ReferrerBoundAt, cutoff] so out-of-window projected refunds
			// (which settleAdtyPartnerEventsTx intentionally skips) never cause false blocks.
			if hasExplicitSources {
				for _, src := range evt.PartnerAccounting.Data.Sources {
					if srcKey := strings.TrimSpace(src.OperationKey); srcKey != "" {
						addRootKey(srcKey)
					}
				}
				continue
			}
			if rk == "" || strings.HasPrefix(rk, "legacy:") || rk == evt.OperationKey {
				continue
			}
			addRootKey(rk)
		}
		if len(rootKeys) == 0 {
			continue
		}
		var roots []AdtySiteEarningEvent
		if err := tx.Select("operation_key", "created_at", "review_status").
			Where("site_id = ? AND operation_key IN ?", ch.Id, rootKeys).
			Find(&roots).Error; err != nil {
			return false, err
		}
		rootByKey := make(map[string]AdtySiteEarningEvent, len(roots))
		for _, r := range roots {
			rootByKey[r.OperationKey] = r
		}
		for _, rk := range rootKeys {
			root, ok := rootByKey[rk]
			if !ok {
				if hasUnprojectedWithRoot[rk] {
					// Conservative for unprojected refunds whose original root cannot be resolved.
					return true, nil
				}
				continue
			}
			if AdtyEarningIsSkipped(root.ReviewStatus) {
				continue
			}
			if ch.ReferrerBoundAt > 0 && root.CreatedAt < ch.ReferrerBoundAt {
				continue
			}
			if cutoff > 0 && root.CreatedAt > cutoff {
				continue
			}
			return true, nil
		}
	}
	return false, nil
}

// HasAdtyEligibleUnsettledChildPositivesTx reports whether any child site referred by
// referrerSiteIDs has unprojected, needs_review, or deferred-unsettled positive earning
// events within [ReferrerBoundAt, min(ReferrerStoppedAt, referrer.ClosedAt)] that could
// still settle into partner commissions after the referrer owner deletes their account.
func HasAdtyEligibleUnsettledChildPositivesTx(tx *gorm.DB, referrerSiteIDs []int) (bool, error) {
	if tx == nil || len(referrerSiteIDs) == 0 {
		return false, nil
	}
	hasEarnEvents, err := AdtyTableExists(tx, &AdtySiteEarningEvent{})
	if err != nil || !hasEarnEvents {
		return false, err
	}
	var referrers []AdtySite
	if err := tx.Select("id", "closed_at").Where("id IN ?", referrerSiteIDs).Find(&referrers).Error; err != nil {
		return false, err
	}
	closedAtByReferrer := make(map[int]int64, len(referrers))
	for _, ref := range referrers {
		closedAtByReferrer[ref.Id] = ref.ClosedAt
	}
	var children []AdtySite
	if err := tx.Select("id", "referrer_site_id", "referrer_bound_at", "referrer_stopped_at").
		Where("referrer_site_id IN ?", referrerSiteIDs).
		Find(&children).Error; err != nil {
		return false, err
	}
	if len(children) == 0 {
		return false, nil
	}
	unsettledPartnerCond := adtyUnsettledPartnerEventSQL(tx, "")
	skippedStatuses := []string{AdtyEarningOriginalSkipped, AdtyEarningTaskUnearned}
	for _, ch := range children {
		cutoff := ch.ReferrerStoppedAt
		if refClosed := closedAtByReferrer[ch.ReferrerSiteId]; refClosed > 0 && (cutoff == 0 || refClosed < cutoff) {
			cutoff = refClosed
		}
		q := tx.Model(&AdtySiteEarningEvent{}).
			Where("site_id = ? AND quota > 0 AND (review_status IS NULL OR review_status NOT IN ?) AND (projected = ? OR review_status = ? OR (projected = ? AND hour_slot <> '' AND partner_accounting IS NOT NULL AND "+unsettledPartnerCond+"))",
				ch.Id, skippedStatuses, false, AdtyEarningNeedsReview, true)
		if ch.ReferrerBoundAt > 0 {
			q = q.Where("created_at >= ?", ch.ReferrerBoundAt)
		}
		if cutoff > 0 {
			q = q.Where("created_at <= ?", cutoff)
		}
		var cnt int64
		if err := q.Count(&cnt).Error; err != nil {
			return false, err
		}
		if cnt > 0 {
			return true, nil
		}
	}
	return false, nil
}

// rejectAttributablePaymentOrphansForDelete refuses cancellation when a
// pending-review PaymentOrphanEvent can be tied to any of this account's orders
// (including replaced, succeeded, or refunded orders carrying reversal,
// duplicate-payment, or late-credit orphans) through existing association
// fields only. It does not credit, refund, dismiss, or guess a user_id on the event.
func rejectAttributablePaymentOrphansForDelete(tx *gorm.DB, userId int) error {
	if blocked, err := userHasReferenceAttributedPaymentOrphan(tx, userId); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedPayment
	}
	if blocked, err := userHasSessionAttributedPaymentOrphan(tx, userId); err != nil {
		return err
	} else if blocked {
		return ErrUserDeleteUnfinishedPayment
	}
	return nil
}

// userHasReferenceAttributedPaymentOrphan is true when a pending-review
// event's ReferenceID is an existing trade_no of any order owned by this user
// (R17-02: do not restrict to unfinished order statuses so replaced/succeeded/
// refunded orders with reversal or duplicate-payment orphans still block delete).
// ReferenceID is never treated as a user_id, even when it happens to be numeric.
func userHasReferenceAttributedPaymentOrphan(tx *gorm.DB, userId int) (bool, error) {
	hasOrphanTable, err := AdtyTableExists(tx, &PaymentOrphanEvent{})
	if err != nil {
		return false, err
	}
	hasOrderTable, err := AdtyTableExists(tx, &PaymentOrder{})
	if err != nil {
		return false, err
	}
	if !hasOrphanTable || !hasOrderTable {
		return false, nil
	}
	return adtyRowExists(tx.Model(&PaymentOrphanEvent{}).
		Joins("JOIN payment_orders ON (payment_orders.trade_no = adty_payment_orphan_events.reference_id OR adty_payment_orphan_events.reference_id LIKE ('channel:%:' || payment_orders.trade_no))").
		Where("adty_payment_orphan_events.status = ? AND adty_payment_orphan_events.reference_id <> ? AND payment_orders.user_id = ?",
			PaymentOrphanStatusPendingReview, "", userId,
		))
}

// userHasSessionAttributedPaymentOrphan is true only when a pending-review
// event has no plain ReferenceID (empty or channel:%), and its SessionID
// matches this user's order trade_no or uniquely matches one of this user's
// orders the same way official reversal recovery does: provider plus
// paid_tx_hash or gateway_trade_id, and exactly one row (R17-02: all order
// statuses included so succeeded/replaced/refunded orders with pending-review
// reversal/duplicate-payment orphans are never bypassed).
func userHasSessionAttributedPaymentOrphan(tx *gorm.DB, userId int) (bool, error) {
	hasOrphanTable, err := AdtyTableExists(tx, &PaymentOrphanEvent{})
	if err != nil {
		return false, err
	}
	hasOrderTable, err := AdtyTableExists(tx, &PaymentOrder{})
	if err != nil {
		return false, err
	}
	if !hasOrphanTable || !hasOrderTable {
		return false, nil
	}
	if matchedTradeNo, err := adtyRowExists(tx.Model(&PaymentOrphanEvent{}).
		Joins("JOIN payment_orders ON payment_orders.trade_no = adty_payment_orphan_events.session_id").
		Where("adty_payment_orphan_events.status = ? AND (adty_payment_orphan_events.reference_id IS NULL OR adty_payment_orphan_events.reference_id = ? OR adty_payment_orphan_events.reference_id LIKE ?) AND adty_payment_orphan_events.session_id <> ? AND payment_orders.user_id = ?",
			PaymentOrphanStatusPendingReview, "", "channel:%", "", userId,
		)); err != nil || matchedTradeNo {
		return matchedTradeNo, err
	}
	var orders []PaymentOrder
	if err := tx.Model(&PaymentOrder{}).
		Select("trade_no", "user_id", "provider", "gateway_trade_id", "paid_tx_hash").
		Where("user_id = ? AND (NULLIF(gateway_trade_id, '') IS NOT NULL OR NULLIF(paid_tx_hash, '') IS NOT NULL)",
			userId).
		Find(&orders).Error; err != nil {
		return false, err
	}
	if len(orders) == 0 {
		return false, nil
	}
	vouchersByProvider := make(map[string][]string)
	seen := make(map[string]struct{})
	for _, order := range orders {
		provider := strings.TrimSpace(order.Provider)
		if provider == "" {
			continue
		}
		for _, voucher := range []string{strings.TrimSpace(order.GatewayTradeId), strings.TrimSpace(order.PaidTxHash)} {
			if voucher == "" {
				continue
			}
			key := provider + "\x00" + voucher
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			vouchersByProvider[provider] = append(vouchersByProvider[provider], voucher)
		}
	}
	for provider, vouchers := range vouchersByProvider {
		var matchedOrders []PaymentOrder
		if err := tx.Model(&PaymentOrder{}).
			Select("trade_no", "gateway_trade_id", "paid_tx_hash").
			Where("provider = ? AND (paid_tx_hash IN ? OR gateway_trade_id IN ?)", provider, vouchers, vouchers).
			Find(&matchedOrders).Error; err != nil {
			return false, err
		}
		voucherCount := make(map[string]int, len(vouchers))
		for _, m := range matchedOrders {
			g := strings.TrimSpace(m.GatewayTradeId)
			p := strings.TrimSpace(m.PaidTxHash)
			if g != "" {
				voucherCount[g]++
			}
			if p != "" && p != g {
				voucherCount[p]++
			}
		}
		uniqueVouchers := make([]string, 0, len(vouchers))
		for _, v := range vouchers {
			if voucherCount[v] == 1 {
				uniqueVouchers = append(uniqueVouchers, v)
			}
		}
		if len(uniqueVouchers) == 0 {
			continue
		}
		exists, err := adtyRowExists(tx.Model(&PaymentOrphanEvent{}).
			Where("status = ? AND (reference_id IS NULL OR reference_id = ? OR reference_id LIKE ?) AND provider = ? AND session_id IN ?",
				PaymentOrphanStatusPendingReview, "", "channel:%", provider, uniqueVouchers,
			))
		if err != nil {
			return false, err
		}
		if exists {
			return true, nil
		}
	}
	return false, nil
}

func userDeleteHasRows(tx *gorm.DB, model any, query string, args ...any) (bool, error) {
	hasTable, err := AdtyTableExists(tx, model)
	if err != nil {
		return false, err
	}
	if !hasTable {
		return false, nil
	}
	return adtyRowExists(tx.Model(model).Where(query, args...))
}

func pendingSiteInviteFundingQuery(tx *gorm.DB, inviterID int) (*gorm.DB, bool, error) {
	if tx == nil || inviterID <= 0 {
		return nil, false, nil
	}
	hasTable, err := AdtyTableExists(tx, &BillingOperation{})
	if err != nil || !hasTable {
		return nil, false, err
	}
	hasEvents, err := AdtyTableExists(tx, &AdtyOperatingPrincipalEvent{})
	if err != nil {
		return nil, false, err
	}
	hasTasks, err := AdtyTableExists(tx, &Task{})
	if err != nil {
		return nil, false, err
	}
	isPG := tx.Dialector != nil && tx.Dialector.Name() == "postgres"
	legacySettledParts := []string{
		"(billing_operations.task_delivery_required = true AND billing_operations.reference_id = 0)",
	}
	legacyArgs := []any{
		fmt.Sprint(SiteInviteFundingLegacy),
		BillingSettled,
	}
	if hasEvents {
		legacySettledParts = append(legacySettledParts,
			`EXISTS (
				SELECT 1 FROM adty_operating_principal_events e
				WHERE e.event_type = ? AND e.site_id = billing_operations.site_id AND e.user_id = billing_operations.user_id AND e.settled = false
				AND (
					e.operation_key = billing_operations.operation_key
					OR e.operation_key IN (
						SELECT c.operation_key FROM billing_operations c
						WHERE c.user_id = billing_operations.user_id AND c.earning_root_key = billing_operations.operation_key
					)
				)
			)`)
		legacyArgs = append(legacyArgs, AdtyPrincipalEventTypeConsume)
	}
	if hasTasks {
		reviewCond := `(t.private_data IS NOT NULL AND t.private_data <> '' AND TRIM(COALESCE(json_extract(t.private_data, '$.billing_review_reason'), '')) <> '')`
		if isPG {
			reviewCond = `TRIM(COALESCE(t.private_data::jsonb ->> 'billing_review_reason', '')) <> ''`
		}
		legacySettledParts = append(legacySettledParts,
			`(billing_operations.reference_id > 0 AND EXISTS (
				SELECT 1 FROM tasks t
				WHERE t.id = billing_operations.reference_id AND t.user_id = billing_operations.user_id
				AND (
					t.billing_pending = true
					OR t.billing_initial_pending = true
					OR t.status NOT IN ?
					OR `+reviewCond+`
				)
			))`)
		legacyArgs = append(legacyArgs, []string{TaskStatusSuccess, TaskStatusFailure})
	}
	var predicate string
	if isPG {
		predicate = `kind IN ? AND site_id > 0 AND state IN ? AND site_invite_funding IS NOT NULL
			AND COALESCE(site_invite_funding ->> 'posted', 'false') <> 'true'
			AND site_invite_funding ->> 'inviter_id' = ?
			AND (
				(COALESCE(site_invite_funding ->> 'version', '0') = ? AND COALESCE(site_invite_funding ->> 'reason', '') = ''
					AND CAST(COALESCE(site_invite_funding ->> 'earnings_usd', '0') AS NUMERIC) + CAST(COALESCE(site_invite_funding ->> 'margin_usd', '0') AS NUMERIC) > 0)
				OR (COALESCE(site_invite_funding ->> 'version', '0') = ?
					AND COALESCE(site_invite_funding ->> 'terms_captured', 'false') = 'true'
					AND COALESCE(site_invite_funding ->> 'eligible', 'false') = 'true'
					AND (state <> ? OR (` + strings.Join(legacySettledParts, " OR ") + `)))
			)`
	} else {
		predicate = `kind IN ? AND site_id > 0 AND state IN ? AND site_invite_funding IS NOT NULL
			AND COALESCE(CAST(json_extract(site_invite_funding, '$.posted') AS TEXT), 'false') NOT IN ('true', '1')
			AND CAST(json_extract(site_invite_funding, '$.inviter_id') AS TEXT) = ?
			AND (
				(COALESCE(CAST(json_extract(site_invite_funding, '$.version') AS TEXT), '0') = ? AND COALESCE(CAST(json_extract(site_invite_funding, '$.reason') AS TEXT), '') = ''
					AND CAST(COALESCE(json_extract(site_invite_funding, '$.earnings_usd'), '0') AS REAL) + CAST(COALESCE(json_extract(site_invite_funding, '$.margin_usd'), '0') AS REAL) > 0)
				OR (COALESCE(CAST(json_extract(site_invite_funding, '$.version') AS TEXT), '0') = ?
					AND COALESCE(CAST(json_extract(site_invite_funding, '$.terms_captured') AS TEXT), 'false') IN ('true', '1')
					AND COALESCE(CAST(json_extract(site_invite_funding, '$.eligible') AS TEXT), 'false') IN ('true', '1')
					AND (state <> ? OR (` + strings.Join(legacySettledParts, " OR ") + `)))
			)`
	}
	args := make([]any, 0, 6+len(legacyArgs))
	args = append(args,
		[]string{"request", "mj_charge"},
		[]string{BillingReserved, BillingSettlePending, BillingRefundPending, BillingDead, BillingSettled},
		fmt.Sprint(inviterID),
		fmt.Sprint(SiteInviteFundingV1),
	)
	args = append(args, legacyArgs...)
	return tx.Model(&BillingOperation{}).Where(predicate, args...), true, nil
}

// HasPendingSiteInviteFundingForInviterTx keeps an inviter from being deleted
// while a funded request or a captured legacy entitlement is unposted.
func HasPendingSiteInviteFundingForInviterTx(tx *gorm.DB, inviterID int) (bool, error) {
	q, ok, err := pendingSiteInviteFundingQuery(tx, inviterID)
	if err != nil || !ok {
		return false, err
	}
	return adtyRowExists(q)
}

// PendingSiteInviteFundingSitesTx returns the site locks needed before user
// deletion rechecks unposted inviter commitments inside its write transaction.
func PendingSiteInviteFundingSitesTx(tx *gorm.DB, inviterID int) ([]int, error) {
	q, ok, err := pendingSiteInviteFundingQuery(tx, inviterID)
	if err != nil || !ok {
		return nil, err
	}
	var siteIDs []int
	err = q.Distinct("site_id").Order("site_id ASC").Pluck("site_id", &siteIDs).Error
	return siteIDs, err
}

func revokeLiveAPIKeysWithTx(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	hasTokenTable, err := AdtyTableExists(tx, &Token{})
	if err != nil {
		return err
	}
	if !hasTokenTable {
		return nil
	}
	return tx.Model(&Token{}).Where("user_id = ? AND status = ?", userId, common.TokenStatusEnabled).
		Update("status", common.TokenStatusDisabled).Error
}

// rejectArchivedSiteNotClearedForDelete ensures an archived (closed) site owner
// cannot self-delete until ALL wallets, freezes, negative offsets, open
// withdrawals, unredeemed site_customer vouchers, open anomalies/orphans, and
// non-removed custom domains on their closed site(s) are completely cleared (GAP-P1-12 / A.16.6).
func rejectArchivedSiteNotClearedForDelete(tx *gorm.DB, userId int) error {
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil || !hasSiteTable {
		return err
	}
	var closedSiteIDs []int
	if err := tx.Model(&AdtySite{}).
		Where("owner_user_id = ? AND status = ?", userId, AdtySiteStatusClosed).
		Pluck("id", &closedSiteIDs).Error; err != nil {
		return err
	}
	if len(closedSiteIDs) == 0 {
		return nil
	}
	// 0. Closed sites must not have an active settlement hold (e.g. operating_shortfall).
	var heldSites int64
	if err := tx.Model(&AdtySite{}).
		Where("id IN ? AND "+AdtySettlementHeldSQL(""), closedSiteIDs).
		Count(&heldSites).Error; err != nil {
		return err
	}
	if heldSites > 0 {
		return ErrUserDeleteArchivedSiteNotCleared
	}
	// 1. All site wallets (earnings, margin, operating) must have zero balance & zero freezes.
	if hasAcc, err := AdtyTableExists(tx, &AdtyAccount{}); err != nil {
		return err
	} else if hasAcc {
		var nonZeroWallets int64
		if err := tx.Model(&AdtyAccount{}).
			Where("domain = ? AND site_id IN ? AND (balance <> 0 OR frozen_usd <> 0 OR excess_frozen_usd <> 0)",
				AdtyAccountDomainSiteOwner, closedSiteIDs).
			Count(&nonZeroWallets).Error; err != nil {
			return err
		}
		if nonZeroWallets > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 2. All pending negative offsets belonging to these closed sites must be zero.
	if hasOffsets, err := AdtyTableExists(tx, &AdtyCommissionOffset{}); err != nil {
		return err
	} else if hasOffsets {
		for _, sid := range closedSiteIDs {
			siteKey := fmt.Sprintf("site:%d", sid)
			partnerPrefix := fmt.Sprintf("partner:%d:%%", sid)
			var negCount int64
			if err := tx.Model(&AdtyCommissionOffset{}).
				Where("pending_negative_usd > 0 AND ((scope = ? AND owner_key = ?) OR (scope = ? AND owner_key LIKE ?))",
					AdtyCommissionOffsetScopeSiteEarning, siteKey,
					AdtyCommissionOffsetScopeSitePartner, partnerPrefix).
				Count(&negCount).Error; err != nil {
				return err
			}
			if negCount > 0 {
				return ErrUserDeleteArchivedSiteNotCleared
			}
		}
	}
	// 3. No open site owner / margin refund / site invite withdrawals.
	if hasWds, err := AdtyTableExists(tx, &AdtyWithdrawal{}); err != nil {
		return err
	} else if hasWds {
		var openWds int64
		if err := tx.Model(&AdtyWithdrawal{}).
			Where("site_id IN ? AND domain IN ? AND status IN ?",
				closedSiteIDs,
				[]string{AdtyWithdrawalDomainSiteOwner, AdtyWithdrawalDomainSiteOwnerMarginRefund, AdtyWithdrawalDomainSiteInvite},
				[]string{AdtyWithdrawalStatusPending, AdtyWithdrawalStatusApproved, AdtyWithdrawalStatusPaying}).
			Count(&openWds).Error; err != nil {
			return err
		}
		if openWds > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 4. No unredeemed/frozen site_customer vouchers.
	if hasVouchers, err := AdtyTableExists(tx, &AdtyVoucher{}); err != nil {
		return err
	} else if hasVouchers {
		var openVouchers int64
		if err := tx.Model(&AdtyVoucher{}).
			Where("source_site_id IN ? AND purpose = ? AND status IN ?",
				closedSiteIDs, AdtyVoucherPurposeSiteCustomer, []string{AdtyVoucherStatusPending, AdtyVoucherStatusFrozen}).
			Count(&openVouchers).Error; err != nil {
			return err
		}
		if openVouchers > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 5. No open anomalies or pending-review orphans on these sites.
	if hasAnom, err := AdtyTableExists(tx, &AdtyAnomalyDisposition{}); err != nil {
		return err
	} else if hasAnom {
		var openAnom int64
		if err := tx.Model(&AdtyAnomalyDisposition{}).
			Where("site_id IN ? AND status IN ?", closedSiteIDs, []string{"open", "reviewing"}).
			Count(&openAnom).Error; err != nil {
			return err
		}
		if openAnom > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	hasOrphan, err := AdtyTableExists(tx, &PaymentOrphanEvent{})
	if err != nil {
		return err
	}
	hasOrder, err := AdtyTableExists(tx, &PaymentOrder{})
	if err != nil {
		return err
	}
	if hasOrphan && hasOrder {
		var openOrphans int64
		if err := tx.Model(&PaymentOrphanEvent{}).
			Where("status = ? AND EXISTS (SELECT 1 FROM payment_orders a WHERE a.site_id IN ? AND (a.trade_no = adty_payment_orphan_events.reference_id OR adty_payment_orphan_events.reference_id LIKE ('channel:%:' || a.trade_no) OR (adty_payment_orphan_events.session_id <> '' AND (a.trade_no = adty_payment_orphan_events.session_id OR (a.provider = adty_payment_orphan_events.provider AND (a.gateway_trade_id = adty_payment_orphan_events.session_id OR a.paid_tx_hash = adty_payment_orphan_events.session_id))))))",
				PaymentOrphanStatusPendingReview, closedSiteIDs).
			Count(&openOrphans).Error; err != nil {
			return err
		}
		if openOrphans > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 5b. No pending/pending_review gift fulfillments or pending_coverage/risk_held/covered site_invite commissions.
	if hasGift, err := AdtyTableExists(tx, &AdtyGiftFulfillment{}); err != nil {
		return err
	} else if hasGift {
		var openGifts int64
		if err := tx.Model(&AdtyGiftFulfillment{}).
			Where("site_id IN ? AND status IN ?", closedSiteIDs, []string{AdtyGiftFulfillmentPending, AdtyGiftFulfillmentPendingReview}).
			Count(&openGifts).Error; err != nil {
			return err
		}
		if openGifts > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	if hasComm, err := AdtyTableExists(tx, &ReferralCommission{}); err != nil {
		return err
	} else if hasComm {
		var openComms int64
		if err := tx.Model(&ReferralCommission{}).
			Where("program_kind = ? AND site_id IN ? AND status IN ?",
				ReferralProgramSiteInvite, closedSiteIDs, []string{AdtySiteCommissionPendingCoverage, AdtySiteCommissionRiskHeld, AdtySiteCommissionCovered}).
			Count(&openComms).Error; err != nil {
			return err
		}
		if openComms > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
		var pendingPartnerComms int64
		if err := tx.Model(&ReferralCommission{}).
			Where("program_kind = ? AND site_id IN ? AND status = ?",
				ReferralProgramSitePartner, closedSiteIDs, ReferralCommissionStatusPending).
			Count(&pendingPartnerComms).Error; err != nil {
			return err
		}
		if pendingPartnerComms > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 5c. No unprojected or needs_review R-49 earning events (or child-site unprojected negative events).
	if hasEarnEvents, err := AdtyTableExists(tx, &AdtySiteEarningEvent{}); err != nil {
		return err
	} else if hasEarnEvents {
		var pendingEvents int64
		if err := tx.Model(&AdtySiteEarningEvent{}).
			Where("site_id IN ? AND (projected = ? OR review_status = ?)", closedSiteIDs, false, AdtyEarningNeedsReview).
			Count(&pendingEvents).Error; err != nil {
			return err
		}
		if pendingEvents > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
		hasChildNeg, err := HasAdtyEligibleUnprojectedChildNegativesTx(tx, closedSiteIDs)
		if err != nil {
			return err
		}
		if hasChildNeg {
			return ErrUserDeleteArchivedSiteNotCleared
		}
		hasChildPos, err := HasAdtyEligibleUnsettledChildPositivesTx(tx, closedSiteIDs)
		if err != nil {
			return err
		}
		if hasChildPos {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 5d. No unsettled operating principal events.
	if hasOp, err := AdtyTableExists(tx, &AdtyOperatingPrincipalEvent{}); err != nil {
		return err
	} else if hasOp {
		var unsettledOp int64
		if err := tx.Model(&AdtyOperatingPrincipalEvent{}).
			Where("site_id IN ? AND settled = ?", closedSiteIDs, false).
			Count(&unsettledOp).Error; err != nil {
			return err
		}
		if unsettledOp > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 5e. No in-flight or dead billing operations on closed sites.
	if hasBO, err := AdtyTableExists(tx, &BillingOperation{}); err != nil {
		return err
	} else if hasBO {
		var inFlight int64
		if err := tx.Model(&BillingOperation{}).
			Where("site_id IN ? AND state IN ?", closedSiteIDs, []string{
				BillingReserved,
				BillingSettlePending,
				BillingRefundPending,
				BillingDead,
			}).
			Count(&inFlight).Error; err != nil {
			return err
		}
		if inFlight > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	// 6. All custom domains on archived sites must be unbound (removed).
	if hasDom, err := AdtyTableExists(tx, &AdtySiteDomain{}); err != nil {
		return err
	} else if hasDom {
		var boundCustom int64
		if err := tx.Model(&AdtySiteDomain{}).
			Where("site_id IN ? AND managed_by <> ? AND status <> ?", closedSiteIDs, "platform", AdtySiteDomainRemoved).
			Count(&boundCustom).Error; err != nil {
			return err
		}
		if boundCustom > 0 {
			return ErrUserDeleteArchivedSiteNotCleared
		}
	}
	return nil
}

// UserDeletePrecheckSummary describes deletion eligibility, forfeitable personal
// balance/commissions (requiring explicit user waiver), and active led teams.
type UserDeletePrecheckSummary struct {
	CanDelete              bool              `json:"can_delete"`
	BlockReason            string            `json:"block_reason,omitempty"`
	PersonalBalanceQuota   int64             `json:"personal_balance_quota"`
	PersonalBalanceUSD     string            `json:"personal_balance_usd"`
	CommissionsByStatus    map[string]string `json:"commissions_by_status"`
	PendingNegativeUSD     string            `json:"pending_negative_usd"`
	HasForfeitableAssets   bool              `json:"has_forfeitable_assets"`
	WaiverRequired         bool              `json:"waiver_required"`
	HasActiveLedTeam       bool              `json:"has_active_led_team"`
	TeamLockedBalanceQuota int64             `json:"team_locked_balance_quota"`
	TeamLockedBalanceUSD   string            `json:"team_locked_balance_usd"`
}

func inspectUserForfeitableAssetsTx(tx *gorm.DB, userId int) (balanceQuota int64, commByStatus map[string]decimal.Decimal, negTotal decimal.Decimal, err error) {
	commByStatus = map[string]decimal.Decimal{}
	var user User
	if err = tx.Unscoped().Select("id", "quota", "quota_pending").First(&user, userId).Error; err != nil {
		return 0, commByStatus, decimal.Zero, err
	}
	balanceQuota = int64(user.Quota) + int64(user.QuotaPending)
	if balanceQuota < 0 {
		balanceQuota = 0
	}
	if hasBatch, bErr := AdtyTableExists(tx, &AdtyFundBatch{}); bErr != nil {
		return 0, commByStatus, decimal.Zero, bErr
	} else if hasBatch {
		var batchRem int64
		if err = tx.Model(&AdtyFundBatch{}).Where("user_id = ? AND remaining > 0", userId).Select("COALESCE(SUM(remaining), 0)").Scan(&batchRem).Error; err != nil {
			return 0, commByStatus, decimal.Zero, err
		}
		if batchRem > balanceQuota {
			balanceQuota = batchRem
		}
	}
	// R3-P1-03: Check authoritative main_referral adty_accounts balance/pending so
	// admin_adjust balances (without ReferralCommission rows) trigger waiver and
	// partially-withdrawn main commissions are not over-counted.
	var affIDs []int
	if hasAff, aErr := AdtyTableExists(tx, &ReferralAffiliate{}); aErr == nil && hasAff {
		_ = tx.Model(&ReferralAffiliate{}).Where("user_id = ?", userId).Pluck("id", &affIDs).Error
	}
	hasMainAccRow := false
	mainAccAvail := decimal.Zero
	mainAccPending := decimal.Zero
	if len(affIDs) > 0 {
		if hasAcc, aErr := AdtyTableExists(tx, &AdtyAccount{}); aErr != nil {
			return 0, commByStatus, decimal.Zero, aErr
		} else if hasAcc {
			var accRows []AdtyAccount
			if err = tx.Where("domain = ? AND owner_id IN ? AND kind = ?", AdtyAccountDomainMainReferral, affIDs, AdtyAccountKindCommission).
				Find(&accRows).Error; err != nil {
				return 0, commByStatus, decimal.Zero, err
			}
			for _, row := range accRows {
				hasMainAccRow = true
				acc := row.ToReferralCommissionAccount()
				if acc.AvailableAmount.IsPositive() {
					mainAccAvail = mainAccAvail.Add(acc.AvailableAmount)
				}
				if acc.PendingAmount.IsPositive() {
					mainAccPending = mainAccPending.Add(acc.PendingAmount)
				}
			}
		}
	}
	if hasComm, cErr := AdtyTableExists(tx, &ReferralCommission{}); cErr != nil {
		return 0, commByStatus, decimal.Zero, cErr
	} else if hasComm {
		// R2-P1-02 / R3-P0-02: For site_invite covered & available rows, remaining unclaimed
		// value is (earnings_hold_usd + margin_hold_usd); settled/paid rows with zero remaining
		// hold must NOT be treated as forfeitable or voided.
		var mainRows []struct {
			Status string
			Total  decimal.Decimal
		}
		mainStatuses := []string{
			ReferralCommissionStatusPending,
			ReferralCommissionStatusRiskHeld,
			ReferralCommissionStatusAvailable,
		}
		if err = tx.Model(&ReferralCommission{}).
			Select("status, COALESCE(SUM(commission_amount), 0) AS total").
			Where("affiliate_user_id = ? AND (program_kind = '' OR program_kind = ?) AND status IN ?", userId, ReferralProgramMain, mainStatuses).
			Group("status").Scan(&mainRows).Error; err != nil {
			return 0, commByStatus, decimal.Zero, err
		}
		mainPendingRowsTotal := decimal.Zero
		for _, r := range mainRows {
			if !r.Total.IsPositive() {
				continue
			}
			if r.Status == ReferralCommissionStatusAvailable && hasMainAccRow {
				// Use authoritative adty_accounts balance instead of raw row sum so
				// partial withdrawals are not double-counted.
				continue
			}
			commByStatus[r.Status] = commByStatus[r.Status].Add(r.Total)
			if r.Status == ReferralCommissionStatusPending || r.Status == ReferralCommissionStatusRiskHeld {
				mainPendingRowsTotal = mainPendingRowsTotal.Add(r.Total)
			}
		}
		if hasMainAccRow {
			if mainAccAvail.IsPositive() {
				commByStatus[ReferralCommissionStatusAvailable] = commByStatus[ReferralCommissionStatusAvailable].Add(mainAccAvail)
			}
			if extraPending := mainAccPending.Sub(mainPendingRowsTotal); extraPending.IsPositive() {
				commByStatus[ReferralCommissionStatusPending] = commByStatus[ReferralCommissionStatusPending].Add(extraPending)
			}
		}
		var siteUnheldRows []struct {
			Status string
			Total  decimal.Decimal
		}
		if err = tx.Model(&ReferralCommission{}).
			Select("status, COALESCE(SUM(commission_amount), 0) AS total").
			Where("affiliate_user_id = ? AND program_kind = ? AND status IN ?",
				userId, ReferralProgramSiteInvite, []string{AdtySiteCommissionPendingCoverage, AdtySiteCommissionRiskHeld}).
			Group("status").Scan(&siteUnheldRows).Error; err != nil {
			return 0, commByStatus, decimal.Zero, err
		}
		for _, r := range siteUnheldRows {
			if r.Total.IsPositive() {
				commByStatus[r.Status] = commByStatus[r.Status].Add(r.Total)
			}
		}
		var siteHeldRows []struct {
			Status string
			Total  decimal.Decimal
		}
		if err = tx.Model(&ReferralCommission{}).
			Select("status, COALESCE(SUM(earnings_hold_usd + margin_hold_usd), 0) AS total").
			Where("affiliate_user_id = ? AND program_kind = ? AND status IN ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)",
				userId, ReferralProgramSiteInvite, []string{AdtySiteCommissionCovered, AdtySiteCommissionAvailable}).
			Group("status").Scan(&siteHeldRows).Error; err != nil {
			return 0, commByStatus, decimal.Zero, err
		}
		for _, r := range siteHeldRows {
			if r.Total.IsPositive() {
				commByStatus[r.Status] = commByStatus[r.Status].Add(r.Total)
			}
		}
	} else if hasMainAccRow {
		if mainAccAvail.IsPositive() {
			commByStatus[ReferralCommissionStatusAvailable] = commByStatus[ReferralCommissionStatusAvailable].Add(mainAccAvail)
		}
		if mainAccPending.IsPositive() {
			commByStatus[ReferralCommissionStatusPending] = commByStatus[ReferralCommissionStatusPending].Add(mainAccPending)
		}
	}
	if hasOff, oErr := AdtyTableExists(tx, &AdtyCommissionOffset{}); oErr != nil {
		return 0, commByStatus, decimal.Zero, oErr
	} else if hasOff {
		var negSum decimal.Decimal
		for _, aid := range affIDs {
			var s decimal.Decimal
			if err = tx.Model(&AdtyCommissionOffset{}).
				Where("scope = ? AND owner_key LIKE ? AND pending_negative_usd > 0",
					AdtyCommissionOffsetScopeMainReferral, fmt.Sprintf("mref:%d:%%", aid)).
				Select("COALESCE(SUM(pending_negative_usd), 0)").Scan(&s).Error; err != nil {
				return 0, commByStatus, decimal.Zero, err
			}
			negSum = negSum.Add(s)
		}
		var sinvSum decimal.Decimal
		if err = tx.Model(&AdtyCommissionOffset{}).
			Where("scope = ? AND owner_key LIKE ? AND pending_negative_usd > 0",
				AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%%:%d:%%", userId)).
			Select("COALESCE(SUM(pending_negative_usd), 0)").Scan(&sinvSum).Error; err != nil {
			return 0, commByStatus, decimal.Zero, err
		}
		negTotal = negSum.Add(sinvSum)
	}
	return balanceQuota, commByStatus, negTotal, nil
}

func hasForfeitableAssets(balanceQuota int64, commByStatus map[string]decimal.Decimal, negTotal decimal.Decimal) bool {
	if balanceQuota > 0 || negTotal.IsPositive() {
		return true
	}
	for _, amt := range commByStatus {
		if amt.IsPositive() {
			return true
		}
	}
	return false
}

// GetUserDeletePrecheckSummary computes read-only precheck data for GET /api/user/self/delete-precheck.
func GetUserDeletePrecheckSummary(userId int) (*UserDeletePrecheckSummary, error) {
	summary := &UserDeletePrecheckSummary{
		CanDelete:            true,
		CommissionsByStatus:  map[string]string{},
		PersonalBalanceUSD:   "0",
		PendingNegativeUSD:   "0",
		TeamLockedBalanceUSD: "0",
	}
	if err := CheckUserDeletePreconditions(userId); err != nil {
		summary.CanDelete = false
		summary.BlockReason = err.Error()
	}
	balQ, commMap, negTotal, err := inspectUserForfeitableAssetsTx(DB, userId)
	if err != nil {
		return nil, err
	}
	summary.PersonalBalanceQuota = balQ
	perUnit := common.QuotaPerUnitDecimal()
	if perUnit.IsPositive() {
		summary.PersonalBalanceUSD = decimal.NewFromInt(balQ).Div(perUnit).Round(6).String()
	}
	for st, amt := range commMap {
		summary.CommissionsByStatus[st] = amt.Round(8).String()
	}
	summary.PendingNegativeUSD = negTotal.Round(8).String()
	summary.HasForfeitableAssets = hasForfeitableAssets(balQ, commMap, negTotal)
	summary.WaiverRequired = summary.HasForfeitableAssets

	if hasTeam, tErr := AdtyTableExists(DB, &AdtyTeam{}); tErr == nil && hasTeam {
		var teams []AdtyTeam
		if err := DB.Select("id", "shared_quota").Where("leader_user_id = ? AND status = ?", userId, AdtyTeamStatusActive).Find(&teams).Error; err == nil && len(teams) > 0 {
			summary.HasActiveLedTeam = true
			var totalTeamQ int64
			for _, tm := range teams {
				if tm.SharedQuota > 0 {
					totalTeamQ += tm.SharedQuota
				}
			}
			summary.TeamLockedBalanceQuota = totalTeamQ
			if perUnit.IsPositive() {
				summary.TeamLockedBalanceUSD = decimal.NewFromInt(totalTeamQ).Div(perUnit).Round(6).String()
			}
		}
	}
	return summary, nil
}

// AdtyForfeitUserAssetsHook is registered by service/adty_init.go to conserve
// subsite operating wallets, gift_reserve holds, site_invite commission holds,
// and main referral commission accounts when a user's remaining assets are
// forfeited upon account deletion.
var AdtyForfeitUserAssetsHook func(tx *gorm.DB, userId int) error

// forfeitUserAssetsForAdminDeleteTx runs the delete-time asset forfeiture for an
// administrator-initiated delete. Only Root, or an internal call without an
// actor (actorRole <= 0), may write off a user's remaining balance and
// commissions. Any other administrator is refused while assets remain, and an
// account with nothing to forfeit deletes as usual. The refusal comes from the
// same read that decides the forfeiture, so a concurrent credit cannot slip in
// between the check and the write-off.
func forfeitUserAssetsForAdminDeleteTx(tx *gorm.DB, userId int, actorID int, actorRole int) error {
	mayForfeit := actorRole <= 0 || actorRole == common.RoleRootUser
	err := forfeitUserAssetsOnDeleteByTx(tx, userId, mayForfeit, &forfeitActor{ID: actorID, Role: actorRole})
	if !mayForfeit && errors.Is(err, ErrUserDeleteAssetsRequireWaiver) {
		return ErrUserDeleteAssetsRequireRoot
	}
	return err
}

// forfeitActor names who wrote a deleted account's remaining assets off. A nil
// actor means the user did it themselves by confirming the waiver.
type forfeitActor struct {
	ID   int
	Role int
}

// forfeitUserAssetsOnDeleteTx is the user's own deletion: the waiver they
// confirmed is what authorises the write-off.
func forfeitUserAssetsOnDeleteTx(tx *gorm.DB, userId int, waiveAssets bool) error {
	return forfeitUserAssetsOnDeleteByTx(tx, userId, waiveAssets, nil)
}

// forfeitUserAssetsOnDeleteByTx enforces explicit waiver confirmation when the user
// still has personal balance or any-state referral/site-invite commissions, then
// atomically zeroes balances/batches, voids commissions (releasing upstream holds),
// and writes an audit record. The balance ledger entry and the audit record name
// the actor: the user for their own deletion, otherwise the administrator who
// deleted the account, so a write-off by Root is never recorded as the user's waiver.
func forfeitUserAssetsOnDeleteByTx(tx *gorm.DB, userId int, waiveAssets bool, actor *forfeitActor) error {
	balQ, commMap, negTotal, err := inspectUserForfeitableAssetsTx(tx, userId)
	if err != nil {
		return err
	}
	var user User
	if err := tx.Unscoped().Select("id", "username", "role", "site_id", "quota", "quota_pending").First(&user, userId).Error; err != nil {
		return err
	}
	if !hasForfeitableAssets(balQ, commMap, negTotal) {
		// Even when quota + quota_pending == 0 (e.g. +X / -X unmerged batch delta),
		// clear both columns so the periodic batch updater never touches a deleted user (R8-P1-02).
		if user.Quota != 0 || user.QuotaPending != 0 {
			if err := tx.Unscoped().Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
				"quota":         0,
				"quota_pending": 0,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	}
	if !waiveAssets {
		return ErrUserDeleteAssetsRequireWaiver
	}
	// R8-P1-02: Compute live balance across quota + quota_pending and atomically clear
	// BOTH columns so BATCH_UPDATE_ENABLED=true never revives ghost quota or conflicts on HardDelete.
	liveQuota := int64(user.Quota) + int64(user.QuotaPending)
	if user.Quota != 0 || user.QuotaPending != 0 {
		if err := tx.Unscoped().Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
			"quota":         0,
			"quota_pending": 0,
		}).Error; err != nil {
			return err
		}
	}
	if liveQuota > 0 {
		if hasLedger, lErr := AdtyTableExists(tx, &AdtyBalanceLedger{}); lErr == nil && hasLedger {
			idem := fmt.Sprintf("account-delete-forfeit:%d", userId)
			operatorID, ledgerReason := userId, "user confirmed forfeiture on account deletion"
			if actor != nil {
				operatorID, ledgerReason = actor.ID, "forfeited by an administrator on account deletion"
			}
			entry := &AdtyBalanceLedger{
				UserId:         userId,
				DeltaQuota:     -liveQuota,
				BalanceBefore:  liveQuota,
				BalanceAfter:   0,
				Type:           AdtyLedgerTypeManualAdjust,
				RefType:        "account_delete_forfeit",
				RefId:          strconv.Itoa(userId),
				Reason:         ledgerReason,
				OperatorId:     operatorID,
				IdempotencyKey: &idem,
			}
			if err := InsertAdtyLedgerTx(tx, entry); err != nil {
				return err
			}
		}
	}
	if AdtyForfeitUserAssetsHook != nil {
		if err := AdtyForfeitUserAssetsHook(tx, userId); err != nil {
			return err
		}
	} else {
		if hasBatch, bErr := AdtyTableExists(tx, &AdtyFundBatch{}); bErr == nil && hasBatch {
			if err := tx.Model(&AdtyFundBatch{}).Where("user_id = ? AND remaining > 0", userId).
				Updates(map[string]any{"remaining": 0, "status": AdtyFundBatchStatusExhausted}).Error; err != nil {
				return err
			}
		}
		if hasComm, cErr := AdtyTableExists(tx, &ReferralCommission{}); cErr == nil && hasComm {
			if err := tx.Model(&ReferralCommission{}).
				Where("affiliate_user_id = ? AND ((program_kind = ? AND (status IN ? OR (status IN ? AND (earnings_hold_usd > 0 OR margin_hold_usd > 0)))) OR ((program_kind = '' OR program_kind = ?) AND status IN ?))",
					userId,
					ReferralProgramSiteInvite,
					[]string{AdtySiteCommissionPendingCoverage, AdtySiteCommissionRiskHeld},
					[]string{AdtySiteCommissionCovered, AdtySiteCommissionAvailable},
					ReferralProgramMain,
					[]string{ReferralCommissionStatusPending, ReferralCommissionStatusRiskHeld, ReferralCommissionStatusAvailable},
				).
				Updates(map[string]any{
					"status":            ReferralCommissionStatusVoid,
					"earnings_hold_usd": decimal.Zero,
					"margin_hold_usd":   decimal.Zero,
				}).Error; err != nil {
				return err
			}
		}
	}
	if hasOff, oErr := AdtyTableExists(tx, &AdtyCommissionOffset{}); oErr == nil && hasOff {
		var affIDs []int
		if hasAff, aErr := AdtyTableExists(tx, &ReferralAffiliate{}); aErr == nil && hasAff {
			if err := tx.Model(&ReferralAffiliate{}).Where("user_id = ?", userId).Order("id ASC").Pluck("id", &affIDs).Error; err != nil {
				return err
			}
		}
		// Canonical lock order (NEW-P2-05): acquire FOR UPDATE locks on all matching
		// adty_commission_offsets rows in a single (scope ASC, owner_key ASC) query
		// before updating by locked primary keys so concurrent hourly settlement cannot deadlock.
		cond := tx.Session(&gorm.Session{NewDB: true}).Where("scope = ? AND owner_key LIKE ?", AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%%:%d:%%", userId))
		for _, aid := range affIDs {
			cond = cond.Or("scope = ? AND owner_key LIKE ?", AdtyCommissionOffsetScopeMainReferral, fmt.Sprintf("mref:%d:%%", aid))
		}
		var lockedOffsets []AdtyCommissionOffset
		if err := AdtyLockForUpdate(tx).Select("id").Where(cond).Order("scope ASC, owner_key ASC").Find(&lockedOffsets).Error; err != nil {
			return err
		}
		if len(lockedOffsets) > 0 {
			ids := make([]int64, 0, len(lockedOffsets))
			for _, row := range lockedOffsets {
				ids = append(ids, row.Id)
			}
			if err := tx.Model(&AdtyCommissionOffset{}).Where("id IN ?", ids).Update("pending_negative_usd", decimal.Zero).Error; err != nil {
				return err
			}
		}
	}
	if hasIntent, iErr := AdtyTableExists(tx, &AuditIntent{}); iErr == nil && hasIntent {
		commSnap := map[string]string{}
		for st, amt := range commMap {
			commSnap[st] = amt.Round(8).String()
		}
		auditActorID, auditUsername, auditRole := userId, user.Username, user.Role
		auditReason, auditContent := "user_self_delete_waiver", "Forfeited remaining personal balance and commissions on account deletion"
		if actor != nil {
			auditActorID, auditUsername, auditRole = actor.ID, "", actor.Role
			auditReason = "system_delete_forfeit"
			auditContent = "Forfeited remaining personal balance and commissions when the account was deleted by an administrator"
			if actor.ID > 0 {
				auditReason = "admin_delete_forfeit"
				if err := tx.Unscoped().Model(&User{}).Where("id = ?", actor.ID).Limit(1).Pluck("username", &auditUsername).Error; err != nil {
					return err
				}
			}
		}
		audit, aErr := PrepareOfficialAuditLog(nil, OfficialAuditWrite{
			UserId:     auditActorID,
			Username:   auditUsername,
			ActorRole:  auditRole,
			SiteID:     OfficialAuditSiteIDPointer(user.SiteId),
			ObjectType: "user",
			ObjectID:   strconv.Itoa(userId),
			Action:     "user.account_delete.asset_forfeit",
			Category:   AuditCategorySecurity,
			Content:    auditContent,
			Before: map[string]any{
				"personal_balance_quota": balQ,
				"commissions_by_status":  commSnap,
				"pending_negative_usd":   negTotal.Round(8).String(),
			},
			After: map[string]any{
				"personal_balance_quota": 0,
				"forfeited":              true,
			},
			Reason:  auditReason,
			Result:  AuditResultSuccess,
			Success: true,
		})
		if aErr != nil {
			return aErr
		}
		if err := AppendAuditIntentTx(tx, audit); err != nil {
			return err
		}
	}
	return nil
}
