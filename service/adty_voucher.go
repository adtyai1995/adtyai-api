package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	adtyVoucherGuessMaxUsers   = 4096
)

const adtyVoucherGuessKeyPrefix = "adty:voucher:guess:"

// adtyVoucherGuessReserveScript atomically prunes expired entries, enforces the
// sliding-window cap, and reserves a unique slot ("<ts>:<nonce>") before DB lookup
// so concurrent brute-force bursts cannot bypass the 8-attempt/15m limit via TOCTOU.
const adtyVoucherGuessReserveScript = `
local key = KEYS[1]
local now = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local max = tonumber(ARGV[3])
local entry = ARGV[4]
local items = redis.call('LRANGE', key, 0, -1)
local kept = {}
for i = 1, #items do
  local ts = tonumber(string.match(items[i], '^(%d+)'))
  if ts ~= nil and now - ts < window then
    kept[#kept + 1] = items[i]
  end
end
if #kept >= max then
  redis.call('DEL', key)
  for i = 1, #kept do
    redis.call('RPUSH', key, kept[i])
  end
  if #kept > 0 then
    redis.call('EXPIRE', key, window)
  end
  return 0
end
redis.call('DEL', key)
for i = 1, #kept do
  redis.call('RPUSH', key, kept[i])
end
redis.call('RPUSH', key, entry)
redis.call('EXPIRE', key, window)
return 1
`

// adtyVoucherGuessReleaseScript removes the specific reserved slot after a
// successful (or idempotently replayed) redemption so valid redemptions never
// consume a user's failed-guess quota.
const adtyVoucherGuessReleaseScript = `
local key = KEYS[1]
local entry = ARGV[1]
redis.call('LREM', key, 1, entry)
return 1
`

var (
	ErrAdtyVoucherInvalid             = common.NewMessage("Voucher code is invalid")
	ErrAdtyVoucherUsed                = common.NewMessage("Voucher code has already been used")
	ErrAdtyVoucherFrozen              = common.NewMessage("Voucher code is frozen")
	ErrAdtyVoucherCancelled           = common.NewMessage("Voucher code is cancelled")
	ErrAdtyVoucherWrongAccount        = common.NewMessage("This voucher cannot be used on this account")
	ErrAdtyVoucherDenied              = common.NewMessage("Please redeem margin recharge codes from Site Owner Wallets")
	ErrAdtyVoucherMarginOnly          = common.NewMessage("Only margin recharge codes can be redeemed from Site Owner Wallets")
	ErrAdtyVoucherLimit               = common.NewMessage("Issuance limit is not configured")
	ErrAdtyVoucherLimitExceeded       = common.NewMessage("Voucher issuance limit exceeded")
	ErrAdtyVoucherLimitBelowCommitted = common.NewMessage("Issuance limit cannot be lower than already held and redeemed codes")
	ErrAdtyVoucherFunds               = common.NewMessage("Insufficient available funds")
	ErrAdtyVoucherRate                = common.NewMessage("Too many voucher attempts. Try again later")
	ErrAdtyVoucherIntentConflict      = common.NewMessage("Voucher issuance intent parameters do not match")
)

type AdtyVoucherRedeemed struct {
	TradeNo   string          `json:"trade_no"`
	Purpose   string          `json:"purpose"`
	AmountUSD decimal.Decimal `json:"amount_usd"`
	Quota     int64           `json:"quota"`
	Replayed  bool            `json:"replayed"`
}

type adtyVoucherGuessEntry struct {
	at    int64
	token string
}

var voucherGuess struct {
	mu    sync.Mutex
	fails map[int][]adtyVoucherGuessEntry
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

func RedeemAdtyVoucherWithScope(userId, requestSiteID int, code string, allowedPurposes []string, clientIP ...string) (*AdtyVoucherRedeemed, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if userId <= 0 || len(code) < 8 || len(code) > 64 {
		return nil, ErrAdtyVoucherInvalid
	}
	guessToken, allowed := reserveAdtyVoucherGuess(userId, time.Now().Unix())
	if !allowed {
		return nil, ErrAdtyVoucherRate
	}
	hash := model.AdtyVoucherCodeHash(code)
	auditIP := firstAdtyAuditIP(clientIP...)
	var result *AdtyVoucherRedeemed
	var credit int64
	var marginResumedSiteID int
	var tierRefreshSiteID int
	var marginTierChanged bool
	var marginCostFactorChanged bool
	var marginTierSite *model.AdtySite
	var err error
	for attempt := range adtyVoucherTradeNoAttempts {
		result, credit, marginResumedSiteID, tierRefreshSiteID, marginTierChanged, marginCostFactorChanged, marginTierSite, err = redeemAdtyVoucherOnce(userId, requestSiteID, hash, attempt, allowedPurposes, auditIP)
		if err == nil {
			break
		}
		if !model.IsAdtyVoucherTradeNoUniqueViolation(err) {
			return nil, err
		}
		replay, lookErr := loadAdtyVoucherRedeemReplay(userId, requestSiteID, hash, allowedPurposes)
		if lookErr != nil {
			return nil, lookErr
		}
		if replay != nil {
			releaseAdtyVoucherGuess(userId, guessToken)
			return replay, nil
		}
		// Still pending: the generated trade number collided with another
		// formal order. Retry with a new number so this code is not credited
		// twice and a unique violation is not returned as a raw 500 after a
		// second order was inserted.
	}
	if err != nil {
		return nil, err
	}
	releaseAdtyVoucherGuess(userId, guessToken)
	if credit > 0 {
		model.AdtySyncCreditUserQuotaCache(userId, credit, "voucher redemption")
	}
	if result != nil && !result.Replayed {
		if marginTierChanged {
			InvalidateAdtySiteCache()
			if marginCostFactorChanged && marginTierSite != nil {
				adtyNotifySiteCostFactor(marginTierSite)
			}
		}
		// Refresh auto-tier BEFORE resuming pending gift fulfillments and invite
		// coverage (for customer vouchers that boost principal).
		if tierRefreshSiteID > 0 {
			if _, tierErr := RefreshAdtySiteAutoTier(tierRefreshSiteID, time.Now().Unix()); tierErr != nil {
				common.SysLog(common.LogText("site auto tier refresh after voucher redeem failed for site %d: %s", tierRefreshSiteID, tierErr.Error()))
			}
		}
		if marginResumedSiteID > 0 {
			if _, resumeErr := ResumePendingAdtyGiftFulfillments(marginResumedSiteID); resumeErr != nil {
				common.SysError(common.LogText("resume pending gifts after margin voucher redeem failed for site %d: %s", marginResumedSiteID, resumeErr.Error()))
			}
			if covErr := ResumeAdtySiteInviteCoverage(marginResumedSiteID, time.Now()); covErr != nil {
				common.SysError(common.LogText("resume site invite coverage after margin voucher redeem failed for site %d: %s", marginResumedSiteID, covErr.Error()))
			}
		}
	}
	return result, nil
}

func redeemAdtyVoucherOnce(userId, requestSiteID int, hash string, attempt int, allowedPurposes []string, clientIP string) (*AdtyVoucherRedeemed, int64, int, int, bool, bool, *model.AdtySite, error) {
	var result *AdtyVoucherRedeemed
	var credit int64
	var voucherHint model.AdtyVoucher
	if err := model.DB.Select("target_site_id", "source_site_id", "source_kind", "purpose").Where("code_hash = ?", hash).Limit(1).Find(&voucherHint).Error; err != nil {
		return nil, 0, 0, 0, false, false, nil, err
	}
	preLockSiteID := voucherHint.TargetSiteId
	if preLockSiteID == 0 {
		preLockSiteID = voucherHint.SourceSiteId
	}
	preLockPlatformLiability := voucherHint.SourceKind == model.AdtyVoucherSourcePlatform
	preLockTiers := voucherHint.Purpose == model.AdtyVoucherPurposeSiteMargin && preLockSiteID > 0
	var marginResumedSiteID int
	var tierRefreshSiteID int
	var marginTierChanged bool
	var marginCostFactorChanged bool
	var marginTierSite *model.AdtySite
	var redeemAudit map[string]any
	var redeemAuditEntry *model.AuditLog
	var redeemVoucherID int64
	var redeemSiteID int
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Canonical Lock Order #2 / #5: AdtyVoucherLiability -> AdtySiteTier (FOR SHARE, code ASC)
		// -> AdtySite -> User -> AdtyVoucher -> AdtySiteWallet.
		if preLockPlatformLiability {
			if _, err := lockAdtyVoucherLiabilityTx(tx); err != nil {
				return err
			}
		}
		var lockedTiers []model.AdtySiteTier
		if preLockTiers {
			var tierErr error
			lockedTiers, tierErr = lockReadyAdtySiteTiersForShareTx(tx)
			if tierErr != nil {
				return tierErr
			}
		}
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
		if voucher.SourceKind == model.AdtyVoucherSourcePlatform && !preLockPlatformLiability {
			return ErrAdtyVoucherInvalid
		}
		if voucher.Purpose == model.AdtyVoucherPurposeSiteMargin && voucher.TargetSiteId > 0 && !preLockTiers {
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
			changed, costChanged, mErr := creditAdtyVoucherMarginTx(tx, lockedSite, lockedTiers, voucher.TargetSiteId, user.Id, voucher.AmountUSD, trade, now)
			if mErr != nil {
				return mErr
			}
			marginResumedSiteID = voucher.TargetSiteId
			marginTierChanged = changed
			marginCostFactorChanged = costChanged
			if lockedSite != nil {
				cp := *lockedSite
				marginTierSite = &cp
			}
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
			if !voucher.InheritedByMain && voucher.Purpose == model.AdtyVoucherPurposeSiteCustomer && batchSite > 0 {
				tierRefreshSiteID = batchSite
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
		redeemAuditEntry, auditErr = appendAdtyOfficialAuditWithIPTx(tx, userId, redeemSiteID, "voucher", strconv.FormatInt(redeemVoucherID, 10), "adty.voucher.redeem", "", "", clientIP,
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
	return result, credit, marginResumedSiteID, tierRefreshSiteID, marginTierChanged, marginCostFactorChanged, marginTierSite, err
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

func creditAdtyVoucherMarginTx(tx *gorm.DB, lockedSite *model.AdtySite, lockedTiers []model.AdtySiteTier, siteId, redeemerID int, amount decimal.Decimal, trade string, now int64) (bool, bool, error) {
	if err := ensureAdtySiteWalletsTx(tx, siteId); err != nil {
		return false, false, err
	}
	accountID := redeemerID
	if lockedSite != nil && lockedSite.OwnerUserId > 0 {
		accountID = lockedSite.OwnerUserId
	}
	var tierChanged, costFactorChanged bool
	var afterUpdate func(*gorm.DB) error
	if lockedSite != nil && lockedSite.Id == siteId && len(lockedTiers) > 0 {
		afterUpdate = func(innerTx *gorm.DB) error {
			var refreshErr error
			tierChanged, costFactorChanged, refreshErr = refreshAdtySiteAutoTierTx(innerTx, lockedSite, lockedTiers, now)
			return refreshErr
		}
	}
	_, err := applyAdtySiteWalletChangeTx(tx, siteId, model.AdtySiteWalletMargin, amount, AdtySiteWalletChange{
		Type: "voucher_margin", RefType: "voucher", RefID: trade, Reason: "voucher margin credit", AccountID: accountID, IdempotencyKey: "voucher-margin:" + trade,
		OpenMarginCycle:     true,
		AfterWalletUpdateTx: afterUpdate,
	})
	return tierChanged, costFactorChanged, err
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
			if user.InheritedFromSiteId == voucher.TargetSiteId {
				return nil
			}
			hasSiteCustTable, tblErr := model.AdtyTableExists(tx, &model.AdtySiteCustomer{})
			if tblErr != nil {
				return tblErr
			}
			if hasSiteCustTable {
				var custCount int64
				if err := tx.Model(&model.AdtySiteCustomer{}).Where("site_id = ? AND user_id = ?", voucher.TargetSiteId, user.Id).Count(&custCount).Error; err != nil {
					return err
				}
				if custCount > 0 {
					return nil
				}
			}
			return ErrAdtyVoucherWrongAccount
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
	return tx.Create(&model.PaymentOrder{
		TradeNo:         trade,
		UserId:          userId,
		Status:          common.TopUpStatusSuccess,
		CompleteTime:    now,
		CreatedAt:       now,
		Business:        business,
		Provider:        model.AdtyVoucherProvider,
		Method:          voucher.Purpose,
		FaceUSD:         voucher.AmountUSD,
		CreditQuota:     voucher.Quota,
		PayAmount:       voucher.AmountUSD,
		PayCurrency:     "USD",
		PaidAmount:      voucher.AmountUSD,
		PaidCurrency:    "USD",
		PaidSource:      "voucher",
		SiteId:          voucher.TargetSiteId,
		SiteOwnerUserId: siteOwnerUserID,
		TopupGroupRatio: decimal.NewFromInt(1),
	}).Error
}

func newAdtyVoucherGuessToken(now int64) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d:%d", now, time.Now().UnixNano())
	}
	return fmt.Sprintf("%d:%s", now, hex.EncodeToString(buf[:]))
}

func reserveAdtyVoucherGuess(userId int, now int64) (string, bool) {
	token := newAdtyVoucherGuessToken(now)
	if common.RedisEnabled {
		ok, err := reserveAdtyVoucherGuessRedis(userId, now, token)
		if err != nil {
			return "", false
		}
		return token, ok
	}
	voucherGuess.mu.Lock()
	defer voucherGuess.mu.Unlock()
	if voucherGuess.fails == nil {
		voucherGuess.fails = map[int][]adtyVoucherGuessEntry{}
	}
	kept := recentAdtyVoucherGuessesLocked(userId, now)
	if len(kept) >= adtyVoucherGuessMax {
		voucherGuess.fails[userId] = kept
		return "", false
	}
	if len(voucherGuess.fails) >= adtyVoucherGuessMaxUsers {
		pruneAdtyVoucherGuessMapLocked(now, userId)
	}
	voucherGuess.fails[userId] = append(kept, adtyVoucherGuessEntry{at: now, token: token})
	return token, true
}

func releaseAdtyVoucherGuess(userId int, token string) {
	if token == "" {
		return
	}
	if common.RedisEnabled {
		if err := releaseAdtyVoucherGuessRedis(userId, token); err != nil {
			common.SysLog(common.LogText("official voucher guess limiter release failed: %s", err.Error()))
		}
		return
	}
	voucherGuess.mu.Lock()
	defer voucherGuess.mu.Unlock()
	entries := voucherGuess.fails[userId]
	if len(entries) == 0 {
		return
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].token == token {
			entries = slices.Delete(entries, i, i+1)
			break
		}
	}
	if len(entries) == 0 {
		delete(voucherGuess.fails, userId)
	} else {
		voucherGuess.fails[userId] = entries
	}
}

func recentAdtyVoucherGuessesLocked(userId int, now int64) []adtyVoucherGuessEntry {
	var kept []adtyVoucherGuessEntry
	for _, entry := range voucherGuess.fails[userId] {
		if now-entry.at < adtyVoucherGuessWindow {
			kept = append(kept, entry)
		}
	}
	return kept
}

func pruneAdtyVoucherGuessMapLocked(now int64, keepUserID int) {
	for uid := range voucherGuess.fails {
		if uid == keepUserID {
			continue
		}
		kept := recentAdtyVoucherGuessesLocked(uid, now)
		if len(kept) == 0 {
			delete(voucherGuess.fails, uid)
		} else {
			voucherGuess.fails[uid] = kept
		}
	}
	if len(voucherGuess.fails) < adtyVoucherGuessMaxUsers {
		return
	}
	oldestUID := 0
	var oldestAt int64
	for uid, entries := range voucherGuess.fails {
		if uid == keepUserID || len(entries) == 0 {
			continue
		}
		lastAt := entries[len(entries)-1].at
		if oldestUID == 0 || lastAt < oldestAt {
			oldestUID = uid
			oldestAt = lastAt
		}
	}
	if oldestUID != 0 {
		delete(voucherGuess.fails, oldestUID)
	}
}

func reserveAdtyVoucherGuessRedis(userId int, now int64, token string) (bool, error) {
	if common.RDB == nil {
		return false, errors.New("Redis client is not initialized")
	}
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	result, err := common.RDB.Eval(
		ctx,
		adtyVoucherGuessReserveScript,
		[]string{adtyVoucherGuessKey(userId)},
		now,
		adtyVoucherGuessWindow,
		adtyVoucherGuessMax,
		token,
	).Int64()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func releaseAdtyVoucherGuessRedis(userId int, token string) error {
	if common.RDB == nil {
		return errors.New("Redis client is not initialized")
	}
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	return common.RDB.Eval(
		ctx,
		adtyVoucherGuessReleaseScript,
		[]string{adtyVoucherGuessKey(userId)},
		token,
	).Err()
}
