package service

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtySiteInviteWithdrawalInput is one site-customer commission withdrawal request.
type AdtySiteInviteWithdrawalInput struct {
	UserID          int
	SiteID          int
	Amount          decimal.Decimal
	Method          string
	Network         string
	AccountNo       string
	AccountName     string
	QRImageURL      string
	ExpectedQuoteID string
	RequireQuote    bool
	ExpectedCNYRate decimal.Decimal
	IdempotencyKey  string
}

// CreateAdtySiteInviteWithdrawal freezes available site invite commission.
// Balance completes immediately into quota. External payout methods are Alipay or USDT
// only (DEC-025); cash methods stay pending for that site's owner.
func CreateAdtySiteInviteWithdrawal(input AdtySiteInviteWithdrawalInput) (*model.AdtySiteInviteWithdrawal, error) {
	method := strings.TrimSpace(input.Method)
	scale := int32(2)
	switch method {
	case "usdt":
		scale = 6
	case "balance":
		scale = 6
	}
	if !input.Amount.Equal(input.Amount.Truncate(scale)) {
		return nil, common.NewMessage("Invalid parameters")
	}
	amount := input.Amount.Truncate(scale)
	key := strings.TrimSpace(input.IdempotencyKey)
	if input.UserID <= 0 || input.SiteID < 0 || !amount.IsPositive() || key == "" || len(key) > 128 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if isAdtySiteInviteWeChatMethod(method) {
		return nil, common.NewMessage("Unsupported withdrawal method")
	}
	row := &model.AdtySiteInviteWithdrawal{
		SiteId: input.SiteID, UserId: input.UserID, RequestedUSD: amount, AmountUSD: amount, NetUSD: amount,
		Method: method, Status: model.AdtySiteInviteWithdrawPending, IdempotencyKey: key,
	}
	// Resolve only the lock target here; recheck the live user inside the transaction.
	sourceSiteID := input.SiteID
	if sourceSiteID == 0 {
		var user model.User
		if err := model.DB.Select("site_id").First(&user, input.UserID).Error; err != nil {
			return nil, err
		}
		sourceSiteID = user.SiteId
	}
	var credit int
	marginChangedSiteID := 0
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		credit = 0
		marginChangedSiteID = 0
		if sourceSiteID > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id").First(&site, sourceSiteID).Error; err != nil {
				return err
			}
		}
		var user model.User
		if err := model.AdtyLockForUpdate(tx).Select("id", "site_id", "staff_site_id", "role", "status").First(&user, input.UserID).Error; err != nil {
			return err
		}
		if user.Role >= common.RoleAdminUser || user.StaffSiteId > 0 {
			return common.NewMessage("This feature is only available to regular customer accounts")
		}
		if err := checkSiteReferralAccounting(tx, input.UserID); err != nil {
			return err
		}
		if input.SiteID == 0 {
			input.SiteID = user.SiteId
			if input.SiteID != sourceSiteID {
				return common.NewMessage("No permission to perform this action")
			}
		}
		var existingRaw model.AdtyWithdrawal
		var lookup *gorm.DB
		if input.SiteID > 0 {
			scopedKey := adtySiteInviteWithdrawScopedKey(input.SiteID, input.UserID, key)
			lookup = tx.Where("domain = ? AND user_id = ? AND site_id = ? AND (idempotency_key = ? OR idempotency_key = ?)", model.AdtyWithdrawalDomainSiteInvite, input.UserID, input.SiteID, scopedKey, key).Limit(1).Find(&existingRaw)
			row.IdempotencyKey = scopedKey
		} else {
			lookup = tx.Where("domain = ? AND user_id = ? AND idempotency_key = ?", model.AdtyWithdrawalDomainSiteInvite, input.UserID, key).Limit(1).Find(&existingRaw)
		}
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			existing := existingRaw.ToAdtySiteInviteWithdrawal()
			if input.SiteID == 0 && existing.UserId == input.UserID {
				input.SiteID = existing.SiteId
			}
			requested := existing.RequestedUSD
			if !requested.IsPositive() {
				requested = existing.AmountUSD
			}
			if existing.SiteId != input.SiteID || existing.UserId != input.UserID || existing.Method != method || !requested.Equal(amount) || (input.ExpectedQuoteID != "" && existing.QuoteID != input.ExpectedQuoteID) || !sameSiteInviteDestination(tx, &existing, input) {
				return model.ErrAdtyIdempotencyConflict
			}
			row = &existing
			return nil
		}
		row.SiteId = input.SiteID
		if method == "balance" {
			if err := requirePersonalCommissionBalance(tx, input.UserID); err != nil {
				return err
			}
		}
		if input.SiteID > 0 {
			row.IdempotencyKey = adtySiteInviteWithdrawScopedKey(input.SiteID, input.UserID, key)
		}
		if err := authorizeCommissionSource(tx, input.UserID, user.SiteId, input.SiteID); err != nil {
			return err
		}
		if blocked, blockErr := isSiteReferralAffiliateWithdrawalBlockedTx(tx, input.SiteID, input.UserID); blockErr != nil {
			return blockErr
		} else if blocked {
			return common.NewMessage("Withdrawals are paused for this account")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: input.SiteID, AccountID: input.UserID}); err != nil {
			return err
		}
		var site model.AdtySite
		if err := tx.First(&site, input.SiteID).Error; err != nil {
			return err
		}
		row.CreatedAt = time.Now().Unix()
		row.CancelDeadline = siteInviteCancelDeadline(row.CreatedAt, site.MarketingPolicy.CancelWindowMinutes)
		switch method {
		case "balance":
			exact := amount.Mul(common.QuotaPerUnitDecimal())
			if !exact.Equal(exact.Floor()) {
				return common.NewMessage("Invalid parameters")
			}
			quota, err := common.WalletQuotaFromDecimalStrict(exact)
			if err != nil || quota <= 0 {
				return common.NewMessage("Invalid parameters")
			}
			row.Status = model.AdtySiteInviteWithdrawPaid
			row.PaidAt = time.Now().Unix()
		case "usdt", "alipay":
			quote, err := siteInviteQuote(&site, amount, method, input.Network)
			if err != nil {
				return err
			}
			if (input.RequireQuote || input.ExpectedQuoteID != "") && input.ExpectedQuoteID != quote.QuoteID {
				return &SiteInviteQuoteChanged{Quote: quote}
			}
			row.FeeUSD, row.NetUSD = quote.FeeUSD, amount.Sub(quote.FeeUSD)
			row.QuoteID, row.Rate = quote.QuoteID, quote.Rate.String()
			row.PayoutAmount, row.PayoutCurrency = quote.PayoutAmount, quote.PayoutCurrency
			if method == "usdt" {
				_, usdtNetworks := usableSiteInviteWithdrawConfig(site.MarketingPolicy)
				network, accountNo, err := validateAdtyCommissionUSDTWithdraw(input.Network, input.AccountNo, usdtNetworks)
				if err != nil {
					return err
				}
				row.Network, row.AccountNo = network, accountNo
			} else {
				trimmedName := strings.TrimSpace(input.AccountName)
				trimmedNo := strings.TrimSpace(input.AccountNo)
				if trimmedName == "" || trimmedNo == "" {
					return common.NewMessage("Enter the payee real name and Alipay account")
				}
				if utf8.RuneCountInString(trimmedName) > 64 || utf8.RuneCountInString(trimmedNo) > 128 {
					return common.NewMessage("Invalid parameters")
				}
				if input.ExpectedQuoteID == "" && !quote.Rate.Equal(input.ExpectedCNYRate) {
					return &RateChangedError{Change: ReferralRateChange{Rate: quote.Rate.String(), CNYAmount: quote.PayoutAmount}}
				}
				validName, validNo, canonicalQR, err := validateAdtyCommissionAlipayWithdrawTx(tx, input.UserID, trimmedName, trimmedNo, input.QRImageURL)
				if err != nil {
					return err
				}
				row.AccountName = validName
				row.AccountNo = validNo
				row.QRImageURL = canonicalQR
			}
		default:
			return common.NewMessage("Unsupported withdrawal method")
		}
		rawRow := model.FromAdtySiteInviteWithdrawal(row)
		if err := tx.Create(&rawRow).Error; err != nil {
			return err
		}
		row.Id = rawRow.Id
		row.CreatedAt = rawRow.CreatedAt
		marginChanged, err := allocateSiteInviteWithdrawalTx(tx, row, method == "balance")
		if err != nil {
			return err
		}
		if marginChanged && row.SiteId > 0 {
			marginChangedSiteID = row.SiteId
		}
		if method == "balance" {
			exact := amount.Mul(common.QuotaPerUnitDecimal())
			quota, err := common.WalletQuotaFromDecimalStrict(exact)
			if err != nil {
				return err
			}
			credit = quota
			ref := "site-invite-wd:" + strconv.FormatInt(row.Id, 10)
			before, err := model.AdtyCreditUserQuotaTx(tx, input.UserID, int64(quota))
			if err != nil {
				return err
			}
			if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
				UserId: input.UserID, DeltaQuota: int64(quota), BalanceBefore: before, BalanceAfter: before + int64(quota),
				Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "site_invite_withdrawal", RefId: strconv.FormatInt(row.Id, 10),
				Reason: "site invite commission to balance", IdempotencyKey: &ref,
			}); err != nil {
				return err
			}
			// R2-024: Only credit operating wallet if the site is not closed.
			siteClosed, err := adtySiteIsClosedTx(tx, row.SiteId)
			if err != nil {
				return err
			}
			if row.SiteId > 0 && !siteClosed {
				if err := adtyMoveOperatingPrincipalTx(tx, row.SiteId, int64(quota), "principal_credit", "site_invite_withdrawal", strconv.FormatInt(row.Id, 10), "operating:"+ref, false); err != nil {
					return err
				}
			}
			return nil
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if credit > 0 {
		model.AdtySyncCreditUserQuotaCache(input.UserID, int64(credit), "site invite commission to balance")
		if marginChangedSiteID > 0 {
			refreshAdtySiteAutoTierAfterMarginChange(marginChangedSiteID, "site invite balance withdrawal")
		}
	}
	return row, nil
}

func authorizeCommissionSource(tx *gorm.DB, userID, currentSite, source int) error {
	if source > 0 && currentSite == source {
		return nil
	}
	var count int64
	err := tx.Model(&model.ReferralCommission{}).Where("program_kind = ? AND affiliate_user_id = ? AND site_id = ? AND site_id IN (?)", model.ReferralProgramSiteInvite, userID, source, tx.Model(&model.AdtySite{}).Select("id").Where("status = ?", model.AdtySiteStatusClosed)).Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		return common.NewMessage("No permission to perform this action")
	}
	return nil
}

func sameSiteInviteDestination(tx *gorm.DB, row *model.AdtySiteInviteWithdrawal, input AdtySiteInviteWithdrawalInput) bool {
	switch row.Method {
	case "usdt":
		return row.Network == strings.ToUpper(strings.TrimSpace(input.Network)) && row.AccountNo == strings.TrimSpace(input.AccountNo)
	case "alipay":
		qr := ""
		if trimmedQR := strings.TrimSpace(input.QRImageURL); trimmedQR != "" {
			var ok bool
			qr, ok = IsOwnedReferralAssetTx(tx, input.UserID, model.ReferralAssetPurposeWithdrawalQR, trimmedQR)
			if !ok {
				return false
			}
		}
		rate, err := decimal.NewFromString(row.Rate)
		return row.QRImageURL == qr &&
			row.AccountName == strings.TrimSpace(input.AccountName) &&
			row.AccountNo == strings.TrimSpace(input.AccountNo) &&
			err == nil &&
			(input.ExpectedQuoteID != "" || rate.Equal(input.ExpectedCNYRate))
	default:
		return row.Method == "balance"
	}
}

func allocateSiteInviteWithdrawalTx(tx *gorm.DB, withdrawal *model.AdtySiteInviteWithdrawal, toBalance bool) (bool, error) {
	siteClosed := false
	if toBalance {
		var err error
		siteClosed, err = adtySiteIsClosedTx(tx, withdrawal.SiteId)
		if err != nil {
			return false, err
		}
	}
	var rawRows []model.ReferralCommission
	if err := model.AdtyLockForUpdate(tx).Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?", model.ReferralProgramSiteInvite, withdrawal.SiteId, withdrawal.UserId).Order("id").Find(&rawRows).Error; err != nil {
		return false, err
	}
	rows := make([]model.AdtySiteInviteCommission, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtySiteInviteCommission())
	}
	if toBalance && withdrawal.SiteId > 0 {
		if err := preLockAdtySiteWalletsTx(tx, withdrawal.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating); err != nil {
			return false, err
		}
	}
	now := time.Now()
	totalFree := decimal.Zero
	for i := range rows {
		if !SiteInviteCommissionWithdrawable(&rows[i], now) {
			continue
		}
		free := siteInviteCommissionFree(&rows[i])
		if free.IsPositive() {
			totalFree = totalFree.Add(free)
		}
	}
	pendingNeg, negErr := adtySiteInvitePendingNegativeTx(tx, withdrawal.SiteId, withdrawal.UserId, true)
	if negErr != nil {
		return false, negErr
	}
	netWithdrawable := totalFree.Sub(pendingNeg)
	if netWithdrawable.IsNegative() {
		netWithdrawable = decimal.Zero
	}
	if withdrawal.AmountUSD.GreaterThan(netWithdrawable) {
		return false, common.NewMessage("Not enough withdrawable commission")
	}
	left := withdrawal.AmountUSD
	marginChanged := false
	var items model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]
	for i := range rows {
		if !left.IsPositive() {
			break
		}
		if !SiteInviteCommissionWithdrawable(&rows[i], now) {
			continue
		}
		free := siteInviteCommissionFree(&rows[i])
		take := free
		if take.GreaterThan(left) {
			take = left
		}
		if !take.IsPositive() {
			continue
		}
		if err := checkReferralCommissionFundWriteTx(tx, &rawRows[i]); err != nil {
			return false, err
		}
		status := model.AdtySiteInviteWithdrawItemFrozen
		field := "frozen_usd"
		if toBalance {
			status = model.AdtySiteInviteWithdrawItemPaid
			field = "converted_usd"
		}
		items = append(items, model.AdtyWithdrawalItemEntry{
			Id:           model.NextAdtyWithdrawalItemID(withdrawal.Id, items),
			CommissionId: rows[i].Id,
			AmountUSD:    take,
			Status:       status,
			CreatedAt:    now.Unix(),
		})
		if toBalance {
			before := withdrawal.AmountUSD.Sub(left).Mul(common.QuotaPerUnitDecimal()).Floor()
			after := withdrawal.AmountUSD.Sub(left).Add(take).Mul(common.QuotaPerUnitDecimal()).Floor()
			quota, err := common.WalletQuotaFromDecimalStrict(after.Sub(before))
			if err != nil {
				return false, err
			}
			if quota > 0 {
				source := fmt.Sprintf("site-comm-wd:%d:%d", rows[i].Id, withdrawal.Id)
				batchSiteID := withdrawal.SiteId
				if siteClosed {
					batchSiteID = 0
				}
				if err := model.CreateAdtyFundBatchesWithSiteTx(tx, withdrawal.UserId, model.AdtyFundBatchSiteID(batchSiteID), source, int64(quota), 0); err != nil {
					return false, err
				}
			}
			beforeMarginHold := rows[i].MarginHoldUSD
			if err := consumeSiteCommissionHoldTx(tx, &rows[i], take, false, "wd:"+strconv.FormatInt(withdrawal.Id, 10)); err != nil {
				return false, err
			}
			if rows[i].MarginHoldUSD.LessThan(beforeMarginHold) {
				marginChanged = true
			}
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", rows[i].Id).Update(field, gorm.Expr(field+" + ?", take)).Error; err != nil {
			return false, err
		}
		left = left.Sub(take)
	}
	if left.IsPositive() {
		return false, common.NewMessage("Not enough withdrawable commission")
	}
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Where("id = ? AND domain = ?", withdrawal.Id, model.AdtyWithdrawalDomainSiteInvite).
		Update("items", items).Error; err != nil {
		return false, err
	}
	return marginChanged, nil
}

func siteInviteCommissionFree(row *model.AdtySiteInviteCommission) decimal.Decimal {
	if row == nil {
		return decimal.Zero
	}
	free := row.EarningsHoldUSD.Add(row.MarginHoldUSD).Sub(row.FrozenUSD)
	if free.IsNegative() {
		return decimal.Zero
	}
	return free
}

func ReviewAdtySiteInviteWithdrawalWithClientMeta(ownerID int, withdrawalID int64, approve bool, reason, ip, ua string) error {
	_, _, err := reviewSiteInviteWithdrawalWithAudit(ownerID, 0, false, withdrawalID, approve, reason, false, "", ip, ua)
	return err
}
func ReviewClosedAdtySiteInviteWithdrawalWithAuditForActorMeta(ownerID, actorRole int, denyAdminTarget bool, withdrawalID int64, approve bool, reason, ip, ua string) (string, bool, error) {
	return reviewSiteInviteWithdrawalWithAudit(ownerID, actorRole, denyAdminTarget, withdrawalID, approve, reason, true, model.AdtySiteInviteWithdrawPending, ip, ua)
}
func ConfirmClosedSiteInvitePayoutFailureWithAuditForActorMeta(actor, actorRole int, denyAdminTarget bool, id int64, approve bool, reason, ip, ua string) (string, bool, error) {
	if approve {
		return "", false, common.NewMessage("Invalid parameters")
	}
	return reviewSiteInviteWithdrawalWithAudit(actor, actorRole, denyAdminTarget, id, false, reason, true, model.AdtySiteInviteWithdrawApproved, ip, ua)
}

// lockSiteInviteWithdrawalCanonicalTx acquires locks in canonical global order
// (AdtySite -> User -> AdtySiteInviteCommission(id ASC) -> AdtyWithdrawal)
// after a non-locking pre-read to eliminate AB-BA deadlocks with refund clawbacks.
func lockSiteInviteWithdrawalCanonicalTx(tx *gorm.DB, withdrawalID int64, ownerID int, platform bool, checkUserID int) (*model.AdtyWithdrawal, error) {
	return lockSiteInviteWithdrawalCanonicalForActorTx(tx, withdrawalID, ownerID, 0, false, platform, checkUserID)
}

func lockSiteInviteWithdrawalCanonicalForActorTx(tx *gorm.DB, withdrawalID int64, ownerID, actorRole int, denyAdminTarget, platform bool, checkUserID int) (*model.AdtyWithdrawal, error) {
	raw, _, err := lockSiteInviteWithdrawalCanonicalWithCollateralTx(tx, withdrawalID, ownerID, actorRole, denyAdminTarget, platform, checkUserID, false)
	return raw, err
}

// lockSiteInviteWithdrawalCanonicalWithCollateralTx acquires locks in canonical global order:
// AdtySite -> User -> ReferralCommission(id ASC) -> AdtyWithdrawal.
// When lockAllAffiliateComms is true, it locks all site_invite commission rows of
// (stub.SiteId, stub.UserId) together with item commission IDs in a single ORDER BY id ASC
// query BEFORE locking AdtyWithdrawal, returning the affiliate's locked rows for
// PendingNegativeUSD collateral checks (R7-P0-02).
func lockSiteInviteWithdrawalCanonicalWithCollateralTx(tx *gorm.DB, withdrawalID int64, ownerID, actorRole int, denyAdminTarget, platform bool, checkUserID int, lockAllAffiliateComms bool) (*model.AdtyWithdrawal, []model.AdtySiteInviteCommission, error) {
	var stub model.AdtyWithdrawal
	if err := tx.Select("id", "site_id", "user_id", "items").
		Where("id = ? AND domain = ?", withdrawalID, model.AdtyWithdrawalDomainSiteInvite).
		First(&stub).Error; err != nil {
		return nil, nil, err
	}
	if checkUserID > 0 && stub.UserId != checkUserID {
		return nil, nil, gorm.ErrRecordNotFound
	}
	seenComm := make(map[int64]struct{}, len(stub.Items))
	commIDs := make([]int64, 0, len(stub.Items))
	for _, it := range stub.Items {
		if it.CommissionId > 0 {
			if _, ok := seenComm[it.CommissionId]; !ok {
				seenComm[it.CommissionId] = struct{}{}
				commIDs = append(commIDs, it.CommissionId)
			}
		}
	}
	slices.Sort(commIDs)
	if ownerID > 0 {
		if err := requireSiteInviteProcessor(tx, ownerID, stub.SiteId, platform); err != nil {
			return nil, nil, err
		}
	} else if stub.SiteId > 0 {
		// Lock Order #7: Always lock AdtySite BEFORE User -> ReferralCommission(id ASC) -> AdtyWithdrawal
		// so user-initiated CancelAdtySiteInviteWithdrawal serializes with hourly settlement.
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Select("id").Where("id = ?", stub.SiteId).First(&site).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, err
		}
	}
	if stub.UserId > 0 {
		var target model.User
		if err := model.AdtyLockForUpdate(tx).Select("id", "role").First(&target, stub.UserId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if platform && (actorRole > 0 || denyAdminTarget) {
					return nil, nil, err
				}
			} else {
				return nil, nil, err
			}
		} else if platform && (actorRole > 0 || denyAdminTarget) {
			if ownerID > 0 && ownerID == target.Id {
				return nil, nil, model.ErrUserQuotaPermission
			}
			if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= target.Role {
				return nil, nil, model.ErrUserQuotaPermission
			}
			if denyAdminTarget && target.Role >= common.RoleAdminUser {
				return nil, nil, model.ErrAdminTargetSessionRequired
			}
		}
	}
	var affRows []model.AdtySiteInviteCommission
	if lockAllAffiliateComms && stub.SiteId > 0 && stub.UserId > 0 {
		var lockedComms []model.ReferralCommission
		q := model.AdtyLockForUpdate(tx)
		if len(commIDs) > 0 {
			q = q.Where("program_kind = ? AND ((site_id = ? AND affiliate_user_id = ?) OR id IN ?)",
				model.ReferralProgramSiteInvite, stub.SiteId, stub.UserId, commIDs)
		} else {
			q = q.Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?",
				model.ReferralProgramSiteInvite, stub.SiteId, stub.UserId)
		}
		if err := q.Order("id ASC").Find(&lockedComms).Error; err != nil {
			return nil, nil, err
		}
		affRows = make([]model.AdtySiteInviteCommission, 0, len(lockedComms))
		for _, r := range lockedComms {
			if r.SiteId == stub.SiteId && r.AffiliateUserId == stub.UserId {
				affRows = append(affRows, r.ToAdtySiteInviteCommission())
			}
		}
	} else if len(commIDs) > 0 {
		var lockedComms []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("program_kind = ? AND id IN ?", model.ReferralProgramSiteInvite, commIDs).Order("id ASC").Find(&lockedComms).Error; err != nil {
			return nil, nil, err
		}
	}
	var raw model.AdtyWithdrawal
	q := model.AdtyLockForUpdate(tx).Where("id = ? AND domain = ?", withdrawalID, model.AdtyWithdrawalDomainSiteInvite)
	if checkUserID > 0 {
		q = q.Where("user_id = ?", checkUserID)
	}
	if err := q.First(&raw).Error; err != nil {
		return nil, nil, err
	}
	return &raw, affRows, nil
}

// verifySiteInviteWithdrawalCollateralTx checks that the affiliate's remaining
// unfrozen withdrawable site-invite commissions cover cross-bucket PendingNegativeUSD.
// Callers MUST already hold AdtySite -> User -> ReferralCommission(id ASC) -> AdtyWithdrawal
// (and AdtySiteWallet earnings->margin if the transaction touches wallets) per Lock Order #7.
func verifySiteInviteWithdrawalCollateralTx(tx *gorm.DB, siteID, userID int, affRows []model.AdtySiteInviteCommission) error {
	pendingNeg, err := adtySiteInvitePendingNegativeTx(tx, siteID, userID, true)
	if err != nil {
		return err
	}
	if !pendingNeg.IsPositive() {
		return nil
	}
	now := time.Now()
	totalFree := decimal.Zero
	for i := range affRows {
		if !SiteInviteCommissionWithdrawable(&affRows[i], now) {
			continue
		}
		free := siteInviteCommissionFree(&affRows[i])
		if free.IsPositive() {
			totalFree = totalFree.Add(free)
		}
	}
	if totalFree.LessThan(pendingNeg) {
		return common.NewMessage("Outstanding negative balance must be cleared before withdrawal payout")
	}
	return nil
}

func checkSiteInviteWithdrawalCommissionsFundWriteTx(tx *gorm.DB, raw *model.AdtyWithdrawal) error {
	if tx == nil || raw == nil || len(raw.Items) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(raw.Items))
	ids := make([]int64, 0, len(raw.Items))
	for _, it := range raw.Items {
		if it.CommissionId <= 0 {
			continue
		}
		if _, ok := seen[it.CommissionId]; ok {
			continue
		}
		seen[it.CommissionId] = struct{}{}
		ids = append(ids, it.CommissionId)
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	var comms []model.ReferralCommission
	if err := tx.Where("id IN ? AND program_kind = ?", ids, model.ReferralProgramSiteInvite).Order("id ASC").Find(&comms).Error; err != nil {
		return err
	}
	for i := range comms {
		if err := checkReferralCommissionFundWriteTx(tx, &comms[i]); err != nil {
			return err
		}
	}
	return nil
}

func reviewSiteInviteWithdrawalWithAudit(ownerID, actorRole int, denyAdminTarget bool, withdrawalID int64, approve bool, reason string, platform bool, requiredStatus, ip, ua string) (string, bool, error) {
	var auditEvent *model.AuditLog
	replayed := false
	marginChangedSiteID := 0
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		auditEvent = nil
		replayed = false
		marginChangedSiteID = 0
		lockedRaw, affRows, err := lockSiteInviteWithdrawalCanonicalWithCollateralTx(tx, withdrawalID, ownerID, actorRole, denyAdminTarget, platform, 0, approve)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteInviteWithdrawal()
		if !approve && row.Status == model.AdtySiteInviteWithdrawRejected && row.FailureAt > 0 && row.FailureBy == ownerID && row.RejectReason == strings.TrimSpace(reason) && requiredStatus != model.AdtySiteInviteWithdrawPending {
			replayed = true
			return nil
		}
		if requiredStatus != "" && row.Status != requiredStatus {
			return common.NewMessage("Only pending withdrawals can be reviewed")
		}
		if row.Method == "balance" || (approve && row.Status != model.AdtySiteInviteWithdrawPending) || (!approve && row.Status != model.AdtySiteInviteWithdrawPending && row.Status != model.AdtySiteInviteWithdrawApproved) {
			return common.NewMessage("Only pending withdrawals can be reviewed")
		}
		if approve && !payableSiteInviteWithdrawal(&row) {
			return common.NewMessage("The amount must be larger than the network fee")
		}
		if !approve && row.Status == model.AdtySiteInviteWithdrawApproved && strings.TrimSpace(reason) == "" {
			return common.NewMessage("Enter the failed payout reference")
		}
		beforeSnap := map[string]any{"id": row.Id, "site_id": row.SiteId, "status": row.Status, "amount_usd": row.AmountUSD.String()}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: row.UserId}); err != nil {
			return err
		}
		if approve {
			if err := checkSiteInviteWithdrawalCommissionsFundWriteTx(tx, lockedRaw); err != nil {
				return err
			}
			if err := verifySiteInviteWithdrawalCollateralTx(tx, row.SiteId, row.UserId, affRows); err != nil {
				return err
			}
			if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(map[string]any{
				"status": model.AdtySiteInviteWithdrawApproved, "reviewed_by": ownerID, "reviewed_at": time.Now().Unix(),
			}).Error; err != nil {
				return err
			}
			var auditErr error
			auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, ownerID, row.SiteId, "site_invite_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_invite_withdrawal.approve", strings.TrimSpace(reason), "", ip,
				beforeSnap, map[string]any{"id": row.Id, "site_id": row.SiteId, "status": model.AdtySiteInviteWithdrawApproved, "platform": platform}, model.AuditResultSuccess)
			if auditErr != nil {
				return auditErr
			}
			if !platform {
				return recordSiteReferralAuditTx(tx, row.SiteId, "withdrawal_approve", row.UserId, ownerID, strings.TrimSpace(reason), ip, ua, beforeSnap, map[string]any{"id": row.Id, "status": model.AdtySiteInviteWithdrawApproved})
			}
			return recordReferralAuditTx(tx, "site_invite_withdrawal_approve", row.UserId, 0, ownerID, strings.TrimSpace(reason), ip, ua, beforeSnap, map[string]any{"id": row.Id, "site_id": row.SiteId, "status": model.AdtySiteInviteWithdrawApproved})
		}
		// Red line: subsite invite withdrawal rejection NEVER auto-unfreezes site wallet holds.
		marginChanged, err := releaseSiteInviteWithdrawalTx(tx, lockedRaw)
		if err != nil {
			return err
		}
		if marginChanged && row.SiteId > 0 {
			marginChangedSiteID = row.SiteId
		}
		wasApproved := row.Status == model.AdtySiteInviteWithdrawApproved
		changes := map[string]any{"status": model.AdtySiteInviteWithdrawRejected, "reject_reason": strings.TrimSpace(reason)}
		action := "adty.site_invite_withdrawal.reject"
		referralAuditAction := "site_invite_withdrawal_reject"
		if wasApproved {
			changes["failure_by"], changes["failure_at"] = ownerID, time.Now().Unix()
			action = "adty.site_invite_withdrawal.failed"
			referralAuditAction = "site_invite_withdrawal_fail"
		} else {
			changes["reviewed_by"], changes["reviewed_at"] = ownerID, time.Now().Unix()
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(changes).Error; err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, ownerID, row.SiteId, "site_invite_withdrawal", strconv.FormatInt(row.Id, 10), action, strings.TrimSpace(reason), "", ip,
			beforeSnap, map[string]any{"id": row.Id, "site_id": row.SiteId, "status": model.AdtySiteInviteWithdrawRejected, "platform": platform}, model.AuditResultSuccess)
		if auditErr != nil {
			return auditErr
		}
		if !platform {
			siteAuditAction := "withdrawal_reject"
			if wasApproved {
				siteAuditAction = "withdrawal_fail"
			}
			return recordSiteReferralAuditTx(tx, row.SiteId, siteAuditAction, row.UserId, ownerID, strings.TrimSpace(reason), ip, ua, beforeSnap, map[string]any{"id": row.Id, "status": model.AdtySiteInviteWithdrawRejected})
		}
		return recordReferralAuditTx(tx, referralAuditAction, row.UserId, 0, ownerID, strings.TrimSpace(reason), ip, ua, beforeSnap, map[string]any{"id": row.Id, "site_id": row.SiteId, "status": model.AdtySiteInviteWithdrawRejected})
	})
	if err != nil {
		return "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if !replayed && marginChangedSiteID > 0 {
		refreshAdtySiteAutoTierAfterMarginChange(marginChangedSiteID, "site invite withdrawal reject")
	}
	return eventID, replayed, nil
}

func MarkAdtySiteInviteWithdrawalPaidWithClientMeta(ownerID int, withdrawalID int64, txID, proof, ip, ua string) error {
	_, _, err := paySiteInviteWithdrawalWithAudit(ownerID, 0, false, withdrawalID, txID, proof, false, ip, ua)
	return err
}
func MarkClosedAdtySiteInviteWithdrawalPaidWithAuditForActorMeta(ownerID, actorRole int, denyAdminTarget bool, withdrawalID int64, txID, proof, ip, ua string) (string, bool, error) {
	return paySiteInviteWithdrawalWithAudit(ownerID, actorRole, denyAdminTarget, withdrawalID, txID, proof, true, ip, ua)
}

func paySiteInviteWithdrawalWithAudit(ownerID, actorRole int, denyAdminTarget bool, withdrawalID int64, txID, proof string, platform bool, ip, ua string) (string, bool, error) {
	txID = strings.TrimSpace(txID)
	var auditEvent *model.AuditLog
	replayed := false
	marginChangedSiteID := 0
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		auditEvent = nil
		replayed = false
		marginChangedSiteID = 0
		lockedRaw, affRows, err := lockSiteInviteWithdrawalCanonicalWithCollateralTx(tx, withdrawalID, ownerID, actorRole, denyAdminTarget, platform, 0, true)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteInviteWithdrawal()
		cleanProof := strings.TrimSpace(proof)
		if strings.HasPrefix(cleanProof, "/api/referral-assets/") {
			canonicalProof, ok := IsOwnedReferralAssetTx(tx, ownerID, model.ReferralAssetPurposePaymentProof, cleanProof)
			if !ok {
				return common.NewMessage("Invalid parameters")
			}
			cleanProof = canonicalProof
		}
		if row.Status == model.AdtySiteInviteWithdrawPaid && row.Method != "balance" && canonicalWithdrawalReference(row.Method, row.TxID) == canonicalWithdrawalReference(row.Method, txID) && row.ProofNote == cleanProof {
			replayed = true
			return nil
		}
		if row.Status != model.AdtySiteInviteWithdrawApproved || !payableSiteInviteWithdrawal(&row) {
			return common.NewMessage("This withdrawal cannot be marked as paid")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: row.UserId}); err != nil {
			return err
		}
		if err := checkSiteInviteWithdrawalCommissionsFundWriteTx(tx, lockedRaw); err != nil {
			return err
		}
		// Pre-lock earnings -> margin BEFORE locking AdtyCommissionOffset so canonical Lock Order #7 holds.
		if row.SiteId > 0 {
			if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
		}
		if err := verifySiteInviteWithdrawalCollateralTx(tx, row.SiteId, row.UserId, affRows); err != nil {
			return err
		}
		if row.Method == "usdt" && txID == "" {
			return common.NewMessage("Enter the transaction hash")
		}
		if row.Method == "alipay" && txID == "" && !strings.HasPrefix(cleanProof, "/api/referral-assets/") {
			return common.NewMessage("Enter the payout reference")
		}
		reference := txID
		if reference == "" {
			reference = cleanProof
		}
		receiptKey := adtyWithdrawalReceiptKey(row.Method, row.Network, reference)
		if err := checkAdtyWithdrawalReceiptUniqueTx(tx, row.Method, row.Network, reference, row.Id); err != nil {
			return err
		}
		items := lockedRaw.CloneItems()
		allocated := decimal.Zero
		for _, item := range items {
			if item.Status == model.AdtySiteInviteWithdrawItemFrozen {
				allocated = allocated.Add(item.AmountUSD)
			}
		}
		if !allocated.IsPositive() || !allocated.Equal(row.AmountUSD) {
			return common.NewMessage("This withdrawal cannot be marked as paid")
		}
		for i := range items {
			if items[i].Status != model.AdtySiteInviteWithdrawItemFrozen {
				continue
			}
			item := items[i]
			var rawComm model.ReferralCommission
			if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ?", item.CommissionId, model.ReferralProgramSiteInvite).First(&rawComm).Error; err != nil {
				return err
			}
			commission := rawComm.ToAdtySiteInviteCommission()
			beforeMarginHold := commission.MarginHoldUSD
			if err := consumeSiteCommissionHoldWithTypeTx(tx, &commission, item.AmountUSD, !platform, "commission_closed_payout_deduct", "paid:"+strconv.FormatInt(row.Id, 10)+":"+strconv.FormatInt(item.Id, 10)); err != nil {
				return err
			}
			if row.SiteId > 0 && commission.MarginHoldUSD.LessThan(beforeMarginHold) {
				marginChangedSiteID = row.SiteId
			}
			if item.RefundUSD.IsPositive() {
				recRow := model.FromAdtyCommissionRecovery(model.AdtyCommissionRecovery{SiteId: row.SiteId, CommissionId: commission.Id, TradeNo: commission.TradeNo, AmountUSD: item.RefundUSD, Kind: "withdrawn", Status: "open", IdempotencyKey: fmt.Sprintf("payout-refund:%d", item.Id)})
				if err := tx.Create(&recRow).Error; err != nil {
					return err
				}
			}
			updates := map[string]any{
				"frozen_usd":              gorm.Expr("frozen_usd - ?", item.AmountUSD),
				"withdrawn_usd":           gorm.Expr("withdrawn_usd + ?", item.AmountUSD),
				"pending_payout_claw_usd": gorm.Expr("pending_payout_claw_usd - ?", item.RefundUSD),
			}
			if item.RefundUSD.IsPositive() {
				updates["recovery_usd"] = gorm.Expr("recovery_usd + ?", item.RefundUSD)
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(updates).Error; err != nil {
				return err
			}
			items[i].Status = model.AdtySiteInviteWithdrawItemPaid
		}
		beforeStatus := row.Status
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Updates(map[string]any{
			"status": model.AdtySiteInviteWithdrawPaid, "paid_at": time.Now().Unix(), "paid_by": ownerID,
			"tx_id": txID, "proof_note": cleanProof, "receipt_key": &receiptKey, "items": items,
		}).Error; err != nil {
			if isAdtyUniqueConflictError(err) {
				return common.NewMessage("This payout reference was already used for another withdrawal")
			}
			return err
		}
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(tx, ownerID, row.SiteId, "site_invite_withdrawal", strconv.FormatInt(row.Id, 10), "adty.site_invite_withdrawal.paid", "", "", ip,
			map[string]any{"id": row.Id, "site_id": row.SiteId, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"id": row.Id, "site_id": row.SiteId, "status": model.AdtySiteInviteWithdrawPaid, "tx_id": txID, "platform": platform}, model.AuditResultSuccess)
		if auditErr != nil {
			return auditErr
		}
		if !platform {
			return recordSiteReferralAuditTx(tx, row.SiteId, "withdrawal_pay", row.UserId, ownerID, cleanProof, ip, ua,
				map[string]any{"id": row.Id, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
				map[string]any{"id": row.Id, "status": model.AdtySiteInviteWithdrawPaid, "tx_id": txID})
		}
		return recordReferralAuditTx(tx, "site_invite_withdrawal_pay", row.UserId, 0, ownerID, cleanProof, ip, ua,
			map[string]any{"id": row.Id, "site_id": row.SiteId, "status": beforeStatus, "amount_usd": row.AmountUSD.String()},
			map[string]any{"id": row.Id, "site_id": row.SiteId, "status": model.AdtySiteInviteWithdrawPaid, "tx_id": txID})
	})
	if err != nil {
		return "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if !replayed && marginChangedSiteID > 0 {
		refreshAdtySiteAutoTierAfterMarginChange(marginChangedSiteID, "site invite withdrawal payout")
	}
	return eventID, replayed, nil
}

func requireSiteInviteProcessor(tx *gorm.DB, ownerID, siteID int, platform bool) error {
	var site model.AdtySite
	if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
		return err
	}
	if platform {
		if site.Status == model.AdtySiteStatusClosed && ownerID > 0 {
			return nil
		}
		return common.NewMessage("No permission to perform this action")
	}
	if site.OwnerUserId != ownerID || (site.Status != model.AdtySiteStatusActive && site.Status != model.AdtySiteStatusClosing) {
		return common.NewMessage("No permission to perform this action")
	}
	return nil
}

// Only the affected commission item can be resized. Approved amounts keep their
// original payable value until the owner reconciles the external result.
// Refund clawbacks consume unfrozen free hold first, then shrink pending
// withdrawals, and only mark approved withdrawals as deferred clawbacks as a last resort.
func releaseSiteInviteCommissionFreezeTx(tx *gorm.DB, commission *model.AdtySiteInviteCommission, amount decimal.Decimal) (decimal.Decimal, error) {
	unfrozenHold := decimal.Max(commission.EarningsHoldUSD.Add(commission.MarginHoldUSD).Sub(commission.FrozenUSD), decimal.Zero)
	needFromFreeze := decimal.Max(amount.Sub(unfrozenHold), decimal.Zero)
	left := decimal.Min(needFromFreeze, decimal.Max(commission.FrozenUSD.Sub(commission.PendingPayoutClawUSD), decimal.Zero))
	deferred := decimal.Zero
	if !left.IsPositive() {
		return deferred, nil
	}
	candidates, err := listSiteInviteWithdrawalsByScopeTx(tx, commission.SiteId, commission.InviterId, model.AdtySiteInviteWithdrawPending, model.AdtySiteInviteWithdrawApproved)
	if err != nil {
		return deferred, err
	}
	var matchingWDIDs []int64
	siblingSet := make(map[int64]struct{})
	for _, w := range candidates {
		touches := false
		for _, it := range w.Items {
			if it.CommissionId == commission.Id && it.Status == model.AdtySiteInviteWithdrawItemFrozen {
				touches = true
				break
			}
		}
		if !touches {
			continue
		}
		matchingWDIDs = append(matchingWDIDs, w.Id)
		for _, it := range w.Items {
			if it.Status == model.AdtySiteInviteWithdrawItemFrozen && it.CommissionId > 0 {
				siblingSet[it.CommissionId] = struct{}{}
			}
		}
	}
	if len(matchingWDIDs) == 0 {
		return deferred, nil
	}
	// Pre-lock all sibling commissions in ascending ID order BEFORE acquiring withdrawal row locks.
	if len(siblingSet) > 0 {
		siblingCommIDs := make([]int64, 0, len(siblingSet))
		for cid := range siblingSet {
			siblingCommIDs = append(siblingCommIDs, cid)
		}
		slices.Sort(siblingCommIDs)
		var preLocked []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("program_kind = ? AND id IN ?", model.ReferralProgramSiteInvite, siblingCommIDs).Order("id ASC").Find(&preLocked).Error; err != nil {
			return deferred, err
		}
	}
	slices.Sort(matchingWDIDs)
	var pendingWDs, approvedWDs []*model.AdtyWithdrawal
	for _, wid := range matchingWDIDs {
		locked, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainSiteInvite, wid, true)
		if err != nil {
			return deferred, err
		}
		switch locked.Status {
		case model.AdtySiteInviteWithdrawPending:
			pendingWDs = append(pendingWDs, locked)
		case model.AdtySiteInviteWithdrawApproved:
			approvedWDs = append(approvedWDs, locked)
		}
	}
	// Phase 1: shrink or cancel pending withdrawals first so funds return immediately.
	for _, w := range pendingWDs {
		if !left.IsPositive() {
			break
		}
		items := w.CloneItems()
		for i := range items {
			if !left.IsPositive() {
				break
			}
			if items[i].CommissionId != commission.Id || items[i].Status != model.AdtySiteInviteWithdrawItemFrozen {
				continue
			}
			take := decimal.Min(left, items[i].AmountUSD.Sub(items[i].RefundUSD))
			if !take.IsPositive() {
				continue
			}
			remaining := items[i].AmountUSD.Sub(take)
			items[i].AmountUSD = remaining
			items[i].ReleasedUSD = items[i].ReleasedUSD.Add(take)
			if remaining.IsZero() {
				items[i].Status = model.AdtySiteInviteWithdrawItemReleased
			}
			gross := w.AmountUSD.Sub(take)
			netUSD := decimal.Max(gross.Sub(w.FeeUSD), decimal.Zero)
			changes := map[string]any{"amount_usd": gross, "net_usd": netUSD, "items": items}
			if !w.RequestedUSD.IsPositive() {
				changes["requested_usd"] = w.AmountUSD
				w.RequestedUSD = w.AmountUSD
			}
			payoutZero := false
			if w.Method == "alipay" || w.Method == "usdt" {
				rate, err := decimal.NewFromString(w.Rate)
				if w.Method == "usdt" {
					rate, err = decimal.NewFromInt(1), nil
				}
				if err != nil {
					return deferred, err
				}
				payable := siteInvitePayable(gross, w.FeeUSD, rate, w.Method)
				changes["payout_amount"] = payable
				w.PayoutAmount = payable
				payableDec, parseErr := decimal.NewFromString(payable)
				payoutZero = parseErr != nil || !payableDec.IsPositive()
			}
			shouldCancel := gross.IsZero() || ((w.Method == "alipay" || w.Method == "usdt") && (!netUSD.IsPositive() || payoutZero))
			if shouldCancel {
				changes["status"] = model.AdtySiteInviteWithdrawCanceled
				w.Status = model.AdtySiteInviteWithdrawCanceled
			}
			w.AmountUSD = gross
			w.NetUSD = netUSD
			w.Items = items
			if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", w.Id).Updates(changes).Error; err != nil {
				return deferred, err
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("frozen_usd", gorm.Expr("frozen_usd - ?", take)).Error; err != nil {
				return deferred, err
			}
			commission.FrozenUSD = decimal.Max(commission.FrozenUSD.Sub(take), decimal.Zero)
			left = decimal.Max(left.Sub(take), decimal.Zero)
			if shouldCancel {
				if _, err := releaseSiteInviteWithdrawalTx(tx, w); err != nil {
					return deferred, err
				}
				if remaining.IsPositive() {
					commission.FrozenUSD = decimal.Max(commission.FrozenUSD.Sub(remaining), decimal.Zero)
				}
				break
			}
		}
	}
	// Phase 2: only if still short, mark approved withdrawals for deferred reconciliation.
	for _, w := range approvedWDs {
		if !left.IsPositive() {
			break
		}
		items := w.CloneItems()
		changed := false
		for i := range items {
			if !left.IsPositive() {
				break
			}
			if items[i].CommissionId != commission.Id || items[i].Status != model.AdtySiteInviteWithdrawItemFrozen {
				continue
			}
			take := decimal.Min(left, items[i].AmountUSD.Sub(items[i].RefundUSD))
			if !take.IsPositive() {
				continue
			}
			items[i].RefundUSD = items[i].RefundUSD.Add(take)
			changed = true
			deferred = deferred.Add(take)
			left = left.Sub(take)
		}
		if changed {
			w.Items = items
			if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", w.Id).Update("items", items).Error; err != nil {
				return deferred, err
			}
		}
	}
	return deferred, nil
}

func releaseSiteInviteWithdrawalTx(tx *gorm.DB, raw *model.AdtyWithdrawal) (bool, error) {
	if raw == nil {
		return false, nil
	}
	items := raw.CloneItems()
	type frozenRef struct {
		idx  int
		item model.AdtyWithdrawalItemEntry
	}
	var frozen []frozenRef
	seen := make(map[int64]struct{}, len(items))
	var commIDs []int64
	for i, it := range items {
		if it.Status != model.AdtySiteInviteWithdrawItemFrozen {
			continue
		}
		frozen = append(frozen, frozenRef{idx: i, item: it})
		if it.CommissionId > 0 {
			if _, dup := seen[it.CommissionId]; !dup {
				seen[it.CommissionId] = struct{}{}
				commIDs = append(commIDs, it.CommissionId)
			}
		}
	}
	if len(frozen) == 0 {
		return false, nil
	}
	slices.Sort(commIDs)
	if len(commIDs) > 0 {
		var lockedComms []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("program_kind = ? AND id IN ?", model.ReferralProgramSiteInvite, commIDs).Order("id ASC").Find(&lockedComms).Error; err != nil {
			return false, err
		}
	}
	// Process in deterministic commission_id ASC, id ASC order.
	slices.SortFunc(frozen, func(a, b frozenRef) int {
		if a.item.CommissionId != b.item.CommissionId {
			if a.item.CommissionId < b.item.CommissionId {
				return -1
			}
			return 1
		}
		if a.item.Id < b.item.Id {
			return -1
		}
		if a.item.Id > b.item.Id {
			return 1
		}
		return 0
	})
	marginChanged := false
	for _, ref := range frozen {
		item := ref.item
		if item.RefundUSD.IsPositive() {
			var rawComm model.ReferralCommission
			if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind = ?", item.CommissionId, model.ReferralProgramSiteInvite).First(&rawComm).Error; err != nil {
				return false, err
			}
			if err := checkReferralCommissionFundWriteTx(tx, &rawComm); err != nil {
				return false, err
			}
			commission := rawComm.ToAdtySiteInviteCommission()
			beforeMarginHold := commission.MarginHoldUSD
			if err := consumeSiteCommissionHoldTx(tx, &commission, item.RefundUSD, true, fmt.Sprintf("failed-payout:%d", item.Id)); err != nil {
				return false, err
			}
			if commission.MarginHoldUSD.LessThan(beforeMarginHold) {
				marginChanged = true
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(map[string]any{"pending_payout_claw_usd": gorm.Expr("pending_payout_claw_usd - ?", item.RefundUSD), "recovered_usd": gorm.Expr("recovered_usd + ?", item.RefundUSD)}).Error; err != nil {
				return false, err
			}
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", item.CommissionId).
			Update("frozen_usd", gorm.Expr("frozen_usd - ?", item.AmountUSD)).Error; err != nil {
			return false, err
		}
		items[ref.idx].Status = model.AdtySiteInviteWithdrawItemReleased
	}
	raw.Items = items
	if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", raw.Id).Update("items", items).Error; err != nil {
		return false, err
	}
	return marginChanged, nil
}

// AdtySiteInviteWithdrawRulesView reports the site-invite withdrawal methods and parameters enabled by the owner.
type AdtySiteInviteWithdrawRulesView struct {
	USDTNetworkFees common.USDTNetworkFees `json:"usdt_network_fees"`
	Configured      bool                   `json:"configured"`
	MinUSD          string                 `json:"min_usd,omitempty"`
	FeeUSD          string                 `json:"fee_usd,omitempty"`
	CNYRate         string                 `json:"cny_rate,omitempty"`
	Methods         []string               `json:"methods"`
	USDTNetworks    []string               `json:"usdt_networks"`
}

func LoadAdtyCustomerSiteInviteWithdrawRules(userID int, requested ...int) (AdtySiteInviteWithdrawRulesView, error) {
	view := AdtySiteInviteWithdrawRulesView{
		Methods:      adtySiteInviteWithdrawMethods(false),
		USDTNetworks: []string{},
	}
	user, err := RequireAdtySiteCommissionCustomerTx(model.DB, userID)
	if err != nil {
		return view, err
	}
	if len(requested) > 0 && requested[0] > 0 {
		if err := authorizeCommissionSource(model.DB, userID, user.SiteId, requested[0]); err != nil {
			return view, err
		}
		user.SiteId = requested[0]
	}
	if user.SiteId <= 0 {
		return view, nil
	}
	var site model.AdtySite
	if err := model.DB.First(&site, user.SiteId).Error; err != nil {
		return view, err
	}
	policy := site.MarketingPolicy
	externalMethods, usdtNetworks := usableSiteInviteWithdrawConfig(policy)
	if len(externalMethods) > 0 {
		view.Configured = true
		if policy.MinUSD != nil {
			view.MinUSD = policy.MinUSD.String()
		}
		if slices.Contains(externalMethods, adty_setting.ReferralWithdrawMethodUSDT) {
			view.USDTNetworkFees = policy.InviteNetworkFees()
			if policy.USDTNetworkFees == nil && policy.FeeUSD != nil {
				view.FeeUSD = policy.FeeUSD.String()
			}
			view.USDTNetworks = usdtNetworks
		}
		if slices.Contains(externalMethods, adty_setting.ReferralWithdrawMethodAlipay) && policy.CNYRate != nil {
			view.CNYRate = policy.CNYRate.String()
		}
		view.Methods = append([]string{"balance"}, externalMethods...)
	}
	return view, nil
}

// ListAdtySiteInviteWithdrawals returns the applicant's own requests.
func ListAdtySiteInviteWithdrawals(userID int) ([]model.AdtySiteInviteWithdrawal, error) {
	if _, err := RequireAdtySiteCommissionCustomerTx(model.DB, userID); err != nil {
		return nil, err
	}
	var rawRows []model.AdtyWithdrawal
	if err := model.DB.Where("domain = ? AND user_id = ?", model.AdtyWithdrawalDomainSiteInvite, userID).Order("id DESC").Find(&rawRows).Error; err != nil {
		return nil, err
	}
	rows := make([]model.AdtySiteInviteWithdrawal, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtySiteInviteWithdrawal())
	}
	return rows, nil
}

// ListAdtyOwnerSiteInviteWithdrawals returns withdrawals for the owner's site.
func ListAdtyOwnerSiteInviteWithdrawals(siteID int, status string, page *common.PageInfo) ([]model.AdtySiteInviteWithdrawal, int64, error) {
	return pageCommissionWithdrawals(model.DB.Model(&model.AdtyWithdrawal{}).Where("domain = ? AND site_id = ?", model.AdtyWithdrawalDomainSiteInvite, siteID), status, page)
}
func ListClosedSiteInviteWithdrawals(status string, page *common.PageInfo) ([]model.AdtySiteInviteWithdrawal, int64, error) {
	return pageCommissionWithdrawals(closedSiteInviteWithdrawalQuery(status), status, page)
}
func closedSiteInviteWithdrawalQuery(status string) *gorm.DB {
	query := model.DB.Model(&model.AdtyWithdrawal{}).
		Where("domain = ? AND site_id IN (?)", model.AdtyWithdrawalDomainSiteInvite, model.DB.Model(&model.AdtySite{}).Select("id").Where("status = ?", model.AdtySiteStatusClosed))
	if status == "actionable" || status == model.AdtySiteInviteWithdrawPending || status == model.AdtySiteInviteWithdrawApproved {
		return query.Where("method <> ?", "balance")
	}
	return query
}
func pageCommissionWithdrawals(query *gorm.DB, status string, page *common.PageInfo) ([]model.AdtySiteInviteWithdrawal, int64, error) {
	if page == nil || page.PageSize < 1 || page.PageSize > 100 || page.Page < 1 || page.Page > math.MaxInt/page.PageSize {
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	switch status {
	case "":
	case "actionable":
		query = query.Where("status IN ?", []string{model.AdtySiteInviteWithdrawPending, model.AdtySiteInviteWithdrawApproved})
	case model.AdtySiteInviteWithdrawPending, model.AdtySiteInviteWithdrawApproved, model.AdtySiteInviteWithdrawPaid, model.AdtySiteInviteWithdrawCanceled, model.AdtySiteInviteWithdrawRejected:
		query = query.Where("status = ?", status)
	default:
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rawRows []model.AdtyWithdrawal
	if err := query.Order("id DESC").Offset(page.GetStartIdx()).Limit(page.PageSize).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.AdtySiteInviteWithdrawal, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtySiteInviteWithdrawal())
	}
	return rows, total, nil
}

// CancelAdtySiteInviteWithdrawal lets the applicant cancel a pending request inside the main-site cancel window.
func CancelAdtySiteInviteWithdrawal(userID int, withdrawalID int64, now int64) error {
	if _, err := RequireAdtySiteCommissionCustomerTx(model.DB, userID); err != nil {
		return err
	}
	marginChangedSiteID := 0
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		marginChangedSiteID = 0
		lockedRaw, err := lockSiteInviteWithdrawalCanonicalTx(tx, withdrawalID, 0, false, userID)
		if err != nil {
			return err
		}
		row := lockedRaw.ToAdtySiteInviteWithdrawal()
		if state := SiteInviteCancellation(&row, now); !state.CanCancel {
			return common.NewMessage(state.CancelReason)
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: row.SiteId, AccountID: row.UserId}); err != nil {
			return err
		}
		marginChanged, err := releaseSiteInviteWithdrawalTx(tx, lockedRaw)
		if err != nil {
			return err
		}
		if marginChanged && row.SiteId > 0 {
			marginChangedSiteID = row.SiteId
		}
		return tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", row.Id).Update("status", model.AdtySiteInviteWithdrawCanceled).Error
	})
	if err != nil {
		return err
	}
	if marginChangedSiteID > 0 {
		refreshAdtySiteAutoTierAfterMarginChange(marginChangedSiteID, "site invite withdrawal cancel")
	}
	return nil
}

func adtySiteInviteWithdrawMethods(configured bool) []string {
	if !configured {
		return []string{"balance"}
	}
	return []string{"balance", "usdt", "alipay"}
}

func isAdtySiteInviteWeChatMethod(method string) bool {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "wechat", "weixin", "wei_xin", "wei-xin", "wx", "wxpay", "wechatpay", "weixinpay", "wechat_pay", "wechat-pay", "微信", "微信支付":
		return true
	default:
		return false
	}
}
