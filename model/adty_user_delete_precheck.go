package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Cancellation is refused until the named category is finished or formally
// terminated through an existing official flow. These errors do not settle funds.
var (
	ErrUserDeleteUnfinishedPayment     = errors.New("Finish unfinished payments before deleting this account")
	ErrUserDeleteInFlightBilling       = errors.New("Finish in-flight API billing before deleting this account")
	ErrUserDeleteOpenBillingHold       = errors.New("Resolve open shortfall holds before deleting this account")
	ErrUserDeleteUnfinishedRefund      = errors.New("Finish unfinished refunds before deleting this account")
	ErrUserDeleteUnfinishedWithdraw    = errors.New("Finish unfinished withdrawals before deleting this account")
	ErrUserDeletePendingBalanceReq     = errors.New("Finish pending staff balance-approval requests before deleting this account")
	ErrUserDeleteActiveStaff           = errors.New("Revoke the staff identity before deleting this account")
	ErrUserDeleteUnfinishedTeamFinance = errors.New("Finish unfinished team finance before deleting this account")
	ErrUserDeleteUnfinishedVoucher     = errors.New("Finish unredeemed or frozen vouchers before deleting this account")
	ErrUserDeleteUnsettledSiteEarning  = errors.New("Finish unsettled site earnings before deleting this account")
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
	if blocked, err := userDeleteHasRows(tx, &AdtyStaffBalanceRequest{},
		"status = ? AND (staff_user_id = ? OR customer_user_id = ?)",
		AdtyStaffBalancePending, userId, userId,
	); err != nil {
		return err
	} else if blocked {
		return ErrUserDeletePendingBalanceReq
	}
	if err := rejectUnfinishedVouchersForDelete(tx, userId); err != nil {
		return err
	}
	if err := rejectUnsettledSiteEarningsForDelete(tx, userId); err != nil {
		return err
	}
	return rejectAttributablePaymentOrphansForDelete(tx, userId)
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
	hasHoldTable, err := AdtyTableExists(tx, &AdtyBillingHold{})
	if err != nil {
		return false, err
	}
	if hasHoldTable {
		holdQ := tx.Model(&AdtyBillingHold{}).Where("status = ? AND request_id <> ''", AdtyBillingHoldOpen)
		if userId > 0 {
			holdQ = holdQ.Where("user_id = ? AND EXISTS (SELECT 1 FROM billing_operations bo WHERE bo.user_id = adty_billing_holds.user_id AND bo.payer_kind = ? AND (bo.operation_key = adty_billing_holds.request_id OR bo.operation_key = ('request:' || adty_billing_holds.request_id)))",
				userId, BillingPayerTeam)
		} else {
			holdQ = holdQ.Where("EXISTS (SELECT 1 FROM billing_operations bo WHERE bo.payer_kind = ? AND bo.payer_team_id IN ? AND (bo.operation_key = adty_billing_holds.request_id OR bo.operation_key = ('request:' || adty_billing_holds.request_id)))",
				BillingPayerTeam, teamIDs)
		}
		if hasOpen, err := adtyRowExists(holdQ); err != nil || hasOpen {
			return hasOpen, err
		}
	}
	opQ := tx.Model(&BillingOperation{}).
		Where("payer_kind = ? AND state = ? AND shortfall > 0", BillingPayerTeam, BillingSettled)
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
	if hasHoldTable {
		opQ = opQ.Where("NOT EXISTS (SELECT 1 FROM adty_billing_holds h WHERE h.user_id = billing_operations.user_id AND h.status = ? AND ("+
			"h.request_id = billing_operations.operation_key OR "+
			"('request:' || h.request_id) = billing_operations.operation_key OR "+
			"billing_operations.operation_key LIKE ('direct:' || h.request_id || ':%') OR "+
			"billing_operations.operation_key LIKE ('violation:' || h.request_id || ':%')))",
			AdtyBillingHoldResolved)
	}
	return adtyRowExists(opQ)
}

func userHasUnfinishedWithdrawals(tx *gorm.DB, userId int) (bool, error) {
	blocked, err := userDeleteHasRows(tx, &AdtySiteWithdrawal{},
		"owner_user_id = ? AND status IN ?", userId, []string{AdtySiteWithdrawPending, AdtySiteWithdrawPaying})
	if err != nil || blocked {
		return blocked, err
	}
	blocked, err = userDeleteHasRows(tx, &AdtySiteInviteWithdrawal{},
		"user_id = ? AND status IN ?", userId, []string{AdtySiteInviteWithdrawPending, AdtySiteInviteWithdrawApproved})
	if err != nil || blocked {
		return blocked, err
	}
	return userDeleteHasRows(tx, &ReferralWithdrawal{},
		"user_id = ? AND status IN ?", userId, []string{ReferralWithdrawalStatusPending, ReferralWithdrawalStatusApproved})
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
// earnings for this owner are still pending settlement, including leftovers
// after the site has already closed. It does not book, void, or pay out.
func rejectUnsettledSiteEarningsForDelete(tx *gorm.DB, userId int) error {
	blocked, err := userDeleteHasRows(tx, &AdtySiteEarningDaily{},
		"site_owner_user_id = ? AND status = ?", userId, AdtySiteEarningPending,
	)
	if err != nil {
		return err
	}
	if blocked {
		return ErrUserDeleteUnsettledSiteEarning
	}
	return nil
}

// userDeleteUnfinishedTopUpStatuses are the local order states that official
// payment recovery can still credit. A completed order is historical, not pending.
var userDeleteUnfinishedTopUpStatuses = []string{
	common.TopUpStatusPending, common.TopUpStatusFailed, common.TopUpStatusExpired, TopUpStatusCanceled,
}

// rejectAttributablePaymentOrphansForDelete refuses cancellation when a
// pending-review PaymentOrphanEvent can be tied to this account's unfinished
// order through existing association fields only. It does not credit, refund,
// dismiss, or guess a user_id on the event.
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
// event's ReferenceID is an existing trade_no of this user's unfinished order.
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
		Joins("JOIN payment_orders ON payment_orders.trade_no = adty_payment_orphan_events.reference_id").
		Where("adty_payment_orphan_events.status = ? AND adty_payment_orphan_events.reference_id <> ? AND payment_orders.user_id = ? AND payment_orders.status IN ?",
			PaymentOrphanStatusPendingReview, "", userId, userDeleteUnfinishedTopUpStatuses,
		))
}

// userHasSessionAttributedPaymentOrphan is true only when a pending-review
// event has no ReferenceID, and its SessionID uniquely matches one of this
// user's unfinished orders the same way official reversal recovery does:
// provider plus paid_tx_hash or gateway_trade_id, and exactly one row.
// Zero or multiple matches, a missing provider, or an order owned by someone
// else are not safe attribution (S03-P2-02: batched IN queries).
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
	var orders []PaymentOrder
	if err := tx.Model(&PaymentOrder{}).
		Select("trade_no", "user_id", "provider", "gateway_trade_id", "paid_tx_hash").
		Where("user_id = ? AND status IN ? AND (NULLIF(gateway_trade_id, '') IS NOT NULL OR NULLIF(paid_tx_hash, '') IS NOT NULL)",
			userId, userDeleteUnfinishedTopUpStatuses).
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
			Where("status = ? AND (reference_id IS NULL OR reference_id = ?) AND provider = ? AND session_id IN ?",
				PaymentOrphanStatusPendingReview, "", provider, uniqueVouchers,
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
