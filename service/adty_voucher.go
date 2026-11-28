package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	adtyVoucherTradeNoAttempts = 8
	adtyVoucherGuessMax        = 8
	adtyVoucherGuessWindow     = 15 * 60
)

const adtyVoucherGuessKeyPrefix = "adty:voucher:guess:"

// adtyVoucherGuessAllowScript counts timestamps in the sliding window
// without recording a new guess, so a later successful redeem is not charged.
const adtyVoucherGuessAllowScript = `
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local max = tonumber(ARGV[3])
local items = redis.call('LRANGE', key, 0, -1)
local kept = 0
for i = 1, #items do
  if now - tonumber(items[i]) < window then
    kept = kept + 1
  end
end
if kept < max then
  return 1
end
return 0
`

const adtyVoucherGuessNoteScript = `
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local items = redis.call('LRANGE', key, 0, -1)
redis.call('DEL', key)
for i = 1, #items do
  if now - tonumber(items[i]) < window then
    redis.call('RPUSH', key, items[i])
  end
end
redis.call('RPUSH', key, now)
redis.call('EXPIRE', key, window)
return 1
`

var adtyVoucherTradeNoTestHook func(hash string, attempt int) string

var (
	ErrAdtyVoucherInvalid        = common.NewMessage("Voucher code is invalid")
	ErrAdtyVoucherUsed           = common.NewMessage("Voucher code has already been used")
	ErrAdtyVoucherFrozen         = common.NewMessage("Voucher code is frozen")
	ErrAdtyVoucherCancelled      = common.NewMessage("Voucher code is cancelled")
	ErrAdtyVoucherWrongAccount   = common.NewMessage("This voucher cannot be used on this account")
	ErrAdtyVoucherDenied         = common.NewMessage("Please redeem margin recharge codes from Site Owner Wallets")
	ErrAdtyVoucherMarginOnly     = common.NewMessage("Only margin recharge codes can be redeemed from Site Owner Wallets")
	ErrAdtyVoucherLimit               = common.NewMessage("Issuance limit is not configured")
	ErrAdtyVoucherLimitExceeded       = common.NewMessage("Voucher issuance limit exceeded")
	ErrAdtyVoucherLimitBelowCommitted = common.NewMessage("Issuance limit cannot be lower than already held and redeemed codes")
	ErrAdtyVoucherFunds          = common.NewMessage("Insufficient available funds")
	ErrAdtyVoucherRate           = common.NewMessage("Too many voucher attempts. Try again later")
	ErrAdtyVoucherIntentConflict = common.NewMessage("Voucher issuance intent parameters do not match")
)

type AdtyVoucherRedeemed struct {
	TradeNo   string          `json:"trade_no"`
	Purpose   string          `json:"purpose"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
	Quota     int64           `json:"quota"`
	Replayed  bool            `json:"replayed"`
}

var voucherGuess struct {
	mu    sync.Mutex
	fails map[int][]int64
}

func ResetAdtyVoucherGuesses() {
	voucherGuess.mu.Lock()
	voucherGuess.fails = nil
	voucherGuess.mu.Unlock()
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx := context.Background()
	var cursor uint64
	pattern := adtyVoucherGuessKeyPrefix + "*"
	for {
		keys, next, err := common.RDB.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return
		}
		if len(keys) > 0 {
			_ = common.RDB.Del(ctx, keys...).Err()
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
}

func adtyVoucherGuessKey(userId int) string {
	return fmt.Sprintf("%s%d", adtyVoucherGuessKeyPrefix, userId)
}

func checkAdtyVoucherPurposeScope(purpose string, allowedPurposes []string) error {
	if len(allowedPurposes) == 0 {
		return nil
	}
	if slices.Contains(allowedPurposes, purpose) {
		return nil
	}
	if purpose == model.AdtyVoucherPurposeSiteMargin {
		return ErrAdtyVoucherDenied
	}
	return ErrAdtyVoucherMarginOnly
}

func RedeemAdtyVoucherWithScope(userId, requestSiteID int, code string, allowedPurposes []string) (*AdtyVoucherRedeemed, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if userId <= 0 || len(code) < 8 || len(code) > 64 {
		return nil, ErrAdtyVoucherInvalid
	}
	if !allowAdtyVoucherGuess(userId, time.Now().Unix()) {
		return nil, ErrAdtyVoucherRate
	}
	hash := model.AdtyVoucherCodeHash(code)
	var result *AdtyVoucherRedeemed
	var credit int64
	var marginResumedSiteID int
	var err error
	for attempt := 0; attempt < adtyVoucherTradeNoAttempts; attempt++ {
		result, credit, marginResumedSiteID, err = redeemAdtyVoucherOnce(userId, requestSiteID, hash, attempt, allowedPurposes)
		if err == nil {
			break
		}
		if !model.IsAdtyVoucherTradeNoUniqueViolation(err) {
			noteAdtyVoucherGuess(userId, time.Now().Unix())
			return nil, err
		}
		replay, lookErr := loadAdtyVoucherRedeemReplay(userId, requestSiteID, hash, allowedPurposes)
		if lookErr != nil {
			noteAdtyVoucherGuess(userId, time.Now().Unix())
			return nil, lookErr
		}
		if replay != nil {
			return replay, nil
		}
		// Still pending: the generated trade number collided with another
		// formal order. Retry with a new number so this code is not credited
		// twice and a unique violation is not returned as a raw 500 after a
		// second order was inserted.
	}
	if err != nil {
		noteAdtyVoucherGuess(userId, time.Now().Unix())
		return nil, err
	}
	if credit > 0 {
		model.AdtySyncCreditUserQuotaCache(userId, credit, "voucher redemption")
	}
	if marginResumedSiteID > 0 && result != nil && !result.Replayed {
		if _, resumeErr := ResumePendingAdtyGiftFulfillments(marginResumedSiteID); resumeErr != nil {
			common.SysError(common.LogText("resume pending gifts after margin voucher redeem failed for site %d: %s", marginResumedSiteID, resumeErr.Error()))
		}
		if covErr := ResumeAdtySiteInviteCoverage(marginResumedSiteID, time.Now()); covErr != nil {
			common.SysError(common.LogText("resume site invite coverage after margin voucher redeem failed for site %d: %s", marginResumedSiteID, covErr.Error()))
		}
	}
	return result, nil
}

func redeemAdtyVoucherOnce(userId, requestSiteID int, hash string, attempt int, allowedPurposes []string) (*AdtyVoucherRedeemed, int64, int, error) {
	var result *AdtyVoucherRedeemed
	var credit int64
	var voucherHint model.AdtyVoucher
	_ = model.DB.Select("target_site_id", "source_site_id").Where("code_hash = ?", hash).Limit(1).Find(&voucherHint).Error
	preLockSiteID := voucherHint.TargetSiteId
	if preLockSiteID == 0 {
		preLockSiteID = voucherHint.SourceSiteId
	}
	var marginResumedSiteID int
	var redeemAudit map[string]any
	var redeemAuditEntry *model.AuditLog
	var redeemVoucherID int64
	var redeemSiteID int
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var lockedSite *model.AdtySite
		if preLockSiteID > 0 {
			var s model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&s, preLockSiteID).Error; err != nil {
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			} else {
				lockedSite = &s
			}
		}
		user, err := lockAdtyVoucherUser(tx, userId)
		if err != nil {
			return err
		}
		var voucher model.AdtyVoucher
		lookup := model.AdtyLockForUpdate(tx).Where("code_hash = ?", hash).Limit(1).Find(&voucher)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return ErrAdtyVoucherInvalid
		}
		actualSiteID := voucher.TargetSiteId
		if actualSiteID == 0 {
			actualSiteID = voucher.SourceSiteId
		}
		if actualSiteID > 0 && (lockedSite == nil || lockedSite.Id != actualSiteID) {
			return ErrAdtyVoucherInvalid
		}
		if voucher.Status == model.AdtyVoucherStatusRedeemed {
			if voucher.RedeemerId == user.Id {
				if requestSiteID > 0 && voucher.Purpose == model.AdtyVoucherPurposeSiteMargin && voucher.TargetSiteId != requestSiteID {
					return ErrAdtyVoucherWrongAccount
				}
				if err := checkAdtyVoucherPurposeScope(voucher.Purpose, allowedPurposes); err != nil {
					return err
				}
				result = &AdtyVoucherRedeemed{TradeNo: voucher.TradeNo, Purpose: voucher.Purpose, AmountUSD: voucher.AmountUSD, Quota: voucher.Quota, Replayed: true}
				return nil
			}
			return ErrAdtyVoucherUsed
		}
		if voucher.Status == model.AdtyVoucherStatusFrozen {
			return ErrAdtyVoucherFrozen
		}
		if voucher.Status == model.AdtyVoucherStatusCancelled {
			return ErrAdtyVoucherCancelled
		}
		if voucher.Status != model.AdtyVoucherStatusPending {
			return ErrAdtyVoucherInvalid
		}
		if err := adtyVoucherRedeemAllowed(tx, user, &voucher, lockedSite); err != nil {
			return err
		}
		if requestSiteID > 0 && voucher.Purpose == model.AdtyVoucherPurposeSiteMargin && voucher.TargetSiteId != requestSiteID {
			return ErrAdtyVoucherWrongAccount
		}
		if err := checkAdtyVoucherPurposeScope(voucher.Purpose, allowedPurposes); err != nil {
			return err
		}
		trade, err := allocateAdtyVoucherTradeNo(tx, hash, attempt)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		updated := tx.Model(&model.AdtyVoucher{}).Where("id = ? AND status = ?", voucher.Id, model.AdtyVoucherStatusPending).
			Updates(map[string]any{"status": model.AdtyVoucherStatusRedeemed, "redeemer_id": user.Id, "trade_no": trade, "redeemed_at": now})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrAdtyVoucherUsed
		}
		if err := spendAdtyVoucherSourceTx(tx, &voucher); err != nil {
			return err
		}
		if voucher.Purpose == model.AdtyVoucherPurposeSiteMargin {
			if err := creditAdtyVoucherMarginTx(tx, voucher.TargetSiteId, voucher.AmountUSD, trade); err != nil {
				return err
			}
			marginResumedSiteID = voucher.TargetSiteId
		} else {
			before, err := model.AdtyCreditUserQuotaTx(tx, user.Id, voucher.Quota)
			if err != nil {
				return err
			}
			key := "voucher:" + trade
			if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
				UserId: user.Id, DeltaQuota: voucher.Quota, BalanceBefore: before, BalanceAfter: before + voucher.Quota,
				Type: model.AdtyLedgerTypeVoucher, RefType: "voucher", RefId: trade, IdempotencyKey: &key,
			}); err != nil {
				return err
			}
			// 币值批次的站点取券的目标站，没有目标站时退回来源站（与下面审计行
			// 的口径一致）。主站承接的关站兑换码归入主站（0），且绝不入账原已关站 operating 钱包。
			batchSite := voucher.TargetSiteId
			if batchSite == 0 {
				batchSite = voucher.SourceSiteId
			}
			if voucher.InheritedByMain {
				batchSite = 0
			}
			if err := model.CreateAdtyFundBatchesWithSiteTx(tx, user.Id, model.AdtyFundBatchSiteID(batchSite), trade, voucher.Quota, 0); err != nil {
				return err
			}
			if !voucher.InheritedByMain && (voucher.Purpose == model.AdtyVoucherPurposeSiteCustomer || voucher.Purpose == model.AdtyVoucherPurposeSiteOwner) {
				if err := adtyMoveOperatingPrincipalTx(tx, batchSite, voucher.Quota, "principal_credit", "voucher", trade, "operating:voucher:"+trade, false); err != nil {
					return err
				}
			}
			credit = voucher.Quota
		}
		if err := insertAdtyVoucherOrderTx(tx, user.Id, trade, &voucher, now); err != nil {
			return err
		}
		result = &AdtyVoucherRedeemed{TradeNo: trade, Purpose: voucher.Purpose, AmountUSD: voucher.AmountUSD, Quota: voucher.Quota}
		redeemVoucherID = voucher.Id
		redeemSiteID = voucher.TargetSiteId
		if redeemSiteID == 0 {
			redeemSiteID = voucher.SourceSiteId
		}
		redeemAudit = map[string]any{
			"voucher_id": voucher.Id, "purpose": voucher.Purpose, "amount_usd": voucher.AmountUSD.String(),
			"quota": voucher.Quota, "status": model.AdtyVoucherStatusRedeemed, "trade_no": trade,
			"redeemer_id": user.Id, "source_kind": voucher.SourceKind, "source_site_id": voucher.SourceSiteId,
			"target_site_id": voucher.TargetSiteId,
		}
		var auditErr error
		redeemAuditEntry, auditErr = appendAdtyOfficialAuditTx(tx, userId, redeemSiteID, "voucher", strconv.FormatInt(redeemVoucherID, 10), "adty.voucher.redeem", "", "",
			map[string]any{"status": model.AdtyVoucherStatusPending},
			redeemAudit,
			model.AuditResultSuccess)
		if auditErr != nil {
			return auditErr
		}
		return nil
	})
	if err == nil && result != nil && !result.Replayed && redeemAuditEntry != nil {
		deliverAdtyCommittedAudit(*redeemAuditEntry)
	}
	return result, credit, marginResumedSiteID, err
}

func loadAdtyVoucherRedeemReplay(userId, requestSiteID int, hash string, allowedPurposes []string) (*AdtyVoucherRedeemed, error) {
	var voucher model.AdtyVoucher
	lookup := model.DB.Where("code_hash = ?", hash).Limit(1).Find(&voucher)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 || voucher.Status != model.AdtyVoucherStatusRedeemed {
		return nil, nil
	}
	if voucher.RedeemerId == userId {
		if requestSiteID > 0 && voucher.Purpose == model.AdtyVoucherPurposeSiteMargin && voucher.TargetSiteId != requestSiteID {
			return nil, ErrAdtyVoucherWrongAccount
		}
		if err := checkAdtyVoucherPurposeScope(voucher.Purpose, allowedPurposes); err != nil {
			return nil, err
		}
		return &AdtyVoucherRedeemed{TradeNo: voucher.TradeNo, Purpose: voucher.Purpose, AmountUSD: voucher.AmountUSD, Quota: voucher.Quota, Replayed: true}, nil
	}
	return nil, ErrAdtyVoucherUsed
}

func allocateAdtyVoucherTradeNo(tx *gorm.DB, hash string, attemptSeed int) (string, error) {
	for attempt := 0; attempt < adtyVoucherTradeNoAttempts; attempt++ {
		trade := generateAdtyVoucherTradeNo(hash, attemptSeed*adtyVoucherTradeNoAttempts+attempt)
		if trade == "" {
			continue
		}
		taken, err := model.AdtyVoucherTradeNoTaken(tx, trade)
		if err != nil {
			return "", err
		}
		if !taken {
			return trade, nil
		}
	}
	return "", fmt.Errorf("allocate voucher trade_no: no unused order number available")
}

func generateAdtyVoucherTradeNo(hash string, attempt int) string {
	if adtyVoucherTradeNoTestHook != nil {
		if trade := strings.TrimSpace(adtyVoucherTradeNoTestHook(hash, attempt)); trade != "" {
			return trade
		}
	}
	nonce := fmt.Sprintf("%s:%s:%d", hash, time.Now().Format(time.RFC3339Nano), attempt)
	sum := strings.ToUpper(common.Sha1([]byte(nonce)))
	if len(sum) < 20 {
		return ""
	}
	return "VCH" + sum[:20]
}

func lockAdtyVoucherUser(tx *gorm.DB, id int) (*model.User, error) {
	var user model.User
	if err := model.AdtyLockForUpdate(tx).First(&user, id).Error; err != nil {
		return nil, err
	}
	if user.Status != common.UserStatusEnabled {
		return nil, common.NewMessage("No permission to perform this action")
	}
	return &user, nil
}

func lockAdtyVoucherSite(tx *gorm.DB, id int) (*model.AdtySite, error) {
	var site model.AdtySite
	if err := model.AdtyLockForUpdate(tx).First(&site, id).Error; err != nil {
		return nil, err
	}
	return &site, nil
}

func spendAdtyVoucherSourceTx(tx *gorm.DB, voucher *model.AdtyVoucher) error {
	if voucher.SourceKind == model.AdtyVoucherSourcePlatform {
		return spendAdtyVoucherLiabilityTx(tx, voucher.AmountUSD)
	}
	earnUSD, marginUSD, legacySingleMargin := adtyVoucherFrozenSplit(voucher)
	if marginUSD.IsPositive() && !earnUSD.IsPositive() && voucher.SourceSiteId > 0 {
		if err := preLockAdtySiteWalletsTx(tx, voucher.SourceSiteId, model.AdtySiteWalletEarnings); err != nil {
			return err
		}
	}
	if earnUSD.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, voucher.SourceSiteId, model.AdtySiteWalletEarnings, earnUSD.Neg(), AdtySiteWalletChange{
			Type: "voucher_spend", RefType: "voucher", RefID: voucher.CodeHash[:16], Reason: "voucher redeem spend", IdempotencyKey: "voucher-spend:" + voucher.CodeHash,
			HoldDelta: earnUSD.Neg(),
		}); err != nil {
			if errors.Is(err, ErrAdtySiteWalletInsufficient) {
				return ErrAdtyVoucherFunds
			}
			return err
		}
	}
	if marginUSD.IsPositive() {
		marginKey := "voucher-spend:" + voucher.CodeHash + ":margin"
		if legacySingleMargin {
			marginKey = "voucher-spend:" + voucher.CodeHash
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, voucher.SourceSiteId, model.AdtySiteWalletMargin, marginUSD.Neg(), AdtySiteWalletChange{
			Type: "voucher_spend", RefType: "voucher", RefID: voucher.CodeHash[:16], Reason: "voucher redeem spend", IdempotencyKey: marginKey,
			HoldDelta: marginUSD.Neg(), MarginExcessOnly: !legacySingleMargin,
		}); err != nil {
			if errors.Is(err, ErrAdtySiteWalletInsufficient) {
				return ErrAdtyVoucherFunds
			}
			return err
		}
	}
	return nil
}

func creditAdtyVoucherMarginTx(tx *gorm.DB, siteId int, amount decimal.Decimal, trade string) error {
	if err := ensureAdtySiteWalletsTx(tx, siteId); err != nil {
		return err
	}
	_, err := applyAdtySiteWalletChangeTx(tx, siteId, model.AdtySiteWalletMargin, amount, AdtySiteWalletChange{
		Type: "voucher_margin", RefType: "voucher", RefID: trade, Reason: "voucher margin credit", IdempotencyKey: "voucher-margin:" + trade,
		OpenMarginCycle: true,
	})
	return err
}

func adtyVoucherRedeemAllowed(tx *gorm.DB, user *model.User, voucher *model.AdtyVoucher, lockedSite *model.AdtySite) error {
	if isEmp, empErr := adtyIsIndependentTeamEmployeeTx(tx, user.Id); empErr != nil {
		return empErr
	} else if isEmp {
		return ErrAdtyVoucherWrongAccount
	}
	switch voucher.Purpose {
	case model.AdtyVoucherPurposeMainUser:
		if user.SiteId != 0 || user.StaffSiteId != 0 || user.Role != common.RoleCommonUser {
			return ErrAdtyVoucherWrongAccount
		}
		isOwner, ownerErr := AdtyIsSiteOwnerStrictTx(tx, user.Id)
		if ownerErr != nil {
			return ownerErr
		}
		if isOwner {
			return ErrAdtyVoucherWrongAccount
		}
	case model.AdtyVoucherPurposeSiteMargin:
		if voucher.DesignatedOwnerId <= 0 || user.Id != voucher.DesignatedOwnerId {
			return ErrAdtyVoucherWrongAccount
		}
		if lockedSite == nil || lockedSite.Id != voucher.TargetSiteId || lockedSite.Status != model.AdtySiteStatusActive {
			return ErrAdtyVoucherWrongAccount
		}
	case model.AdtyVoucherPurposeSiteCustomer:
		if user.StaffSiteId != 0 {
			return ErrAdtyVoucherWrongAccount
		}
		if voucher.InheritedByMain {
			var grants int64
			if err := tx.Model(&model.AdtyVoucherCloseGrant{}).Where("site_id = ? AND user_id = ?", voucher.TargetSiteId, user.Id).Count(&grants).Error; err != nil {
				return err
			}
			if grants == 0 {
				return ErrAdtyVoucherWrongAccount
			}
			return nil
		}
		if user.SiteId != voucher.TargetSiteId {
			return ErrAdtyVoucherWrongAccount
		}
	case model.AdtyVoucherPurposeSiteOwner:
		return ErrAdtyVoucherWrongAccount
	default:
		return ErrAdtyVoucherInvalid
	}
	return nil
}

func insertAdtyVoucherOrderTx(tx *gorm.DB, userId int, trade string, voucher *model.AdtyVoucher, now int64) error {
	siteOwnerUserID := voucher.IssuerId
	if voucher.Purpose == model.AdtyVoucherPurposeSiteMargin && voucher.DesignatedOwnerId > 0 {
		siteOwnerUserID = voucher.DesignatedOwnerId
	}
	business := model.AdtyBusinessWalletTopup
	if voucher.Purpose == model.AdtyVoucherPurposeSiteMargin {
		business = model.AdtyBusinessOwnerMarginTopup
	}
	// Official decimal amounts and the already-determined credit are the
	// source of truth. Wallet and ledger credit use voucher.Quota / AmountUSD
	// directly; this formal order does not go through float or IntPart.
	if err := tx.Create(&model.AdtyTopupOrder{
		TradeNo: trade, UserId: userId, Business: business, Provider: model.AdtyVoucherProvider, Method: voucher.Purpose,
		FaceUSD: voucher.AmountUSD, CreditQuota: voucher.Quota, PayAmount: voucher.AmountUSD, PayCurrency: "USD",
		PaidAmount: voucher.AmountUSD, PaidCurrency: "USD", PaidSource: "voucher", SiteId: voucher.TargetSiteId,
		SiteOwnerUserId: siteOwnerUserID, TopupGroupRatio: decimal.NewFromInt(1),
	}).Error; err != nil {
		return err
	}
	// TopUp is only a compatibility projection for the unified order list.
	// MoneyExact stores the exact face amount so this row does not treat
	// float64 or IntPart as the authoritative face. Money is still filled
	// as a legacy display projection for the existing list JSON field and
	// is not used to credit the wallet or ledger. Amount is the already-
	// determined exact credit quota and is likewise not the credited source.
	// Exact values used for crediting live on AdtyTopupOrder and the voucher.
	topUp := model.TopUp{
		UserId: userId, Amount: voucher.Quota, MoneyExact: voucher.AmountUSD,
		TradeNo: trade, PaymentMethod: voucher.Purpose, PaymentProvider: model.AdtyVoucherProvider,
		CreateTime: now, CompleteTime: now, Status: common.TopUpStatusSuccess,
	}
	if f, exact := voucher.AmountUSD.Float64(); exact {
		topUp.Money = f
	} else {
		topUp.Money = voucher.AmountUSD.InexactFloat64()
	}
	return tx.Create(&topUp).Error
}

func allowAdtyVoucherGuess(userId int, now int64) bool {
	if common.RedisEnabled {
		ok, err := allowAdtyVoucherGuessRedis(userId, now)
		if err != nil {
			return false
		}
		return ok
	}
	voucherGuess.mu.Lock()
	defer voucherGuess.mu.Unlock()
	return len(recentAdtyVoucherGuesses(userId, now)) < adtyVoucherGuessMax
}

func noteAdtyVoucherGuess(userId int, now int64) {
	if common.RedisEnabled {
		if err := noteAdtyVoucherGuessRedis(userId, now); err != nil {
			common.SysLog(common.LogText("official voucher guess limiter write failed: %s", err.Error()))
		}
		return
	}
	voucherGuess.mu.Lock()
	defer voucherGuess.mu.Unlock()
	if voucherGuess.fails == nil {
		voucherGuess.fails = map[int][]int64{}
	}
	voucherGuess.fails[userId] = append(recentAdtyVoucherGuesses(userId, now), now)
}

func recentAdtyVoucherGuesses(userId int, now int64) []int64 {
	var kept []int64
	for _, at := range voucherGuess.fails[userId] {
		if now-at < adtyVoucherGuessWindow {
			kept = append(kept, at)
		}
	}
	return kept
}

func allowAdtyVoucherGuessRedis(userId int, now int64) (bool, error) {
	if common.RDB == nil {
		return false, errors.New("Redis client is not initialized")
	}
	result, err := common.RDB.Eval(
		context.Background(),
		adtyVoucherGuessAllowScript,
		[]string{adtyVoucherGuessKey(userId)},
		now,
		adtyVoucherGuessWindow,
		adtyVoucherGuessMax,
	).Int64()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func noteAdtyVoucherGuessRedis(userId int, now int64) error {
	if common.RDB == nil {
		return errors.New("Redis client is not initialized")
	}
	return common.RDB.Eval(
		context.Background(),
		adtyVoucherGuessNoteScript,
		[]string{adtyVoucherGuessKey(userId)},
		now,
		adtyVoucherGuessWindow,
	).Err()
}
