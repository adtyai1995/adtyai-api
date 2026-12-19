package service

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 三种提现（任务 6.4）：转入余额（立即完成）、USDT（人工审核）、支付宝（人工审核，汇率提交时查库锁定）。

var (
	ErrReferralRateChanged   = errors.New("rate_changed")
	ErrReferralRateUnset     = errors.New("withdrawal exchange rate is not set")
	tronAddressPattern       = regexp.MustCompile(`^T[1-9A-HJ-NP-Za-km-z]{33}$`)
	evmAddressPattern        = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	referralWithdrawNetworks = map[string]*regexp.Regexp{
		"TRC20": tronAddressPattern, "BEP20": evmAddressPattern,
		"POLYGON": evmAddressPattern, "XLAYER": evmAddressPattern,
	}
)

// ReferralWithdrawalCreateInput 是一笔提现申请。
type ReferralWithdrawalCreateInput struct {
	UserId          int
	Amount          decimal.Decimal
	AccountType     string // balance | usdt | alipay
	AccountNetwork  string // TRC20 | BEP20 | POLYGON | XLAYER（只有 usdt 用）
	AccountNo       string // USDT 地址或支付宝账号
	AccountName     string // 收款人真实姓名（支付宝必填）
	QRImageURL      string // 支付宝收款码（选填）
	ExpectedUSDTFee *common.BoundedDecimal
	ExpectedUSDTNet *common.BoundedDecimal
	ExpectedCNYRate decimal.Decimal
	IdempotencyKey  string
}

type ReferralUSDTFeeChanged struct {
	Network string `json:"network"`
	Fee     string `json:"fee"`
	Net     string `json:"net"`
}

func (*ReferralUSDTFeeChanged) Error() string { return "fee_changed" }

// ReferralRateChange 是 rate_changed 时返回给前端的新汇率。
type ReferralRateChange struct {
	Rate      string `json:"rate"`
	CNYAmount string `json:"cny_amount"`
	UpdatedAt int64  `json:"updated_at"`
}

// RateChangedError 带上新的汇率和人民币金额。
type RateChangedError struct{ Change ReferralRateChange }

func (e *RateChangedError) Error() string { return ErrReferralRateChanged.Error() }

func (e *RateChangedError) Unwrap() error { return ErrReferralRateChanged }

// CurrentWithdrawCNYRate 直接查库读提现汇率（只读无锁）：行不存在、解析不了或不大于 0 都算未设置。
func CurrentWithdrawCNYRate() (rate decimal.Decimal, updatedAt int64, err error) {
	return currentWithdrawCNYRateTx(model.DB, false)
}

// currentWithdrawCNYRateTx reads the withdrawal CNY rate, optionally locking
// the option rows inside a write transaction so an accepted application has
// one durable rate snapshot without acquiring FOR UPDATE locks on GET paths.
func currentWithdrawCNYRateTx(tx *gorm.DB, lock bool) (decimal.Decimal, int64, error) {
	var (
		raw string
		ok  bool
		err error
	)
	if lock {
		raw, ok, err = model.ReadOptionForUpdate(tx, adty_setting.ReferralKeyWithdrawCNYRate)
	} else {
		raw, ok, err = model.ReadOptionInTx(tx, adty_setting.ReferralKeyWithdrawCNYRate)
	}
	if err != nil {
		return decimal.Zero, 0, err
	}
	if !ok {
		return decimal.Zero, 0, ErrReferralRateUnset
	}
	rate, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil || !rate.IsPositive() {
		return decimal.Zero, 0, ErrReferralRateUnset
	}
	var updatedRaw string
	if lock {
		updatedRaw, _, err = model.ReadOptionForUpdate(tx, adty_setting.ReferralKeyWithdrawCNYRateUpdatedAt)
	} else {
		updatedRaw, _, err = model.ReadOptionInTx(tx, adty_setting.ReferralKeyWithdrawCNYRateUpdatedAt)
	}
	if err != nil {
		return decimal.Zero, 0, err
	}
	updated, _ := decimal.NewFromString(strings.TrimSpace(updatedRaw))
	return rate, updated.IntPart(), nil
}

// ValidateUSDTAddress 按链校验地址：TRC20 是 T 开头的 base58；BEP20、Polygon 和 X Layer 是 0x 开头的 40 位十六进制。
func ValidateUSDTAddress(network, address string) bool {
	pattern, ok := referralWithdrawNetworks[strings.ToUpper(network)]
	return ok && pattern.MatchString(strings.TrimSpace(address))
}

// validReferralQR checks format only; DB ownership and purpose are enforced by IsOwnedReferralAssetTx inside the transaction.
func validReferralQR(raw string) bool {
	_, ok := extractReferralAssetName(raw)
	return ok
}

// CreateWithdrawal 建提现单。所有去向都在事务里锁佣金账户行；防超提靠条件更新 available_amount >= ?；
// 幂等键先查后写（审阅重点 3、10）。
func (s *ReferralService) CreateWithdrawal(input ReferralWithdrawalCreateInput) (*model.ReferralWithdrawal, error) {
	cfg := referralSetting()
	scale := int32(2)
	if input.AccountType == model.ReferralWithdrawToUSDT {
		scale = 6
	}
	if !input.Amount.Equal(input.Amount.Truncate(scale)) {
		return nil, common.NewMessage("Invalid parameters")
	}
	amount := input.Amount.Truncate(scale)
	if !amount.IsPositive() {
		return nil, common.NewMessage("Enter a withdrawal amount")
	}
	key := strings.TrimSpace(input.IdempotencyKey)
	if key == "" || len(key) > 128 {
		return nil, common.NewMessage("Invalid idempotency key")
	}
	withdrawal := &model.ReferralWithdrawal{
		UserId: input.UserId, SettlementCurrency: "USD", RequestedAmount: amount, Amount: amount, NetAmount: amount,
		AccountType: input.AccountType, SubmittedAt: time.Now().Unix(), Status: model.ReferralWithdrawalStatusPending,
	}
	switch input.AccountType {
	case model.ReferralWithdrawToBalance, model.ReferralWithdrawToUSDT, model.ReferralWithdrawToAlipay:
	default:
		return nil, common.NewMessage("Unsupported withdrawal method")
	}
	normalizedNetwork := strings.ToUpper(strings.TrimSpace(input.AccountNetwork))
	trimmedAccountNo := strings.TrimSpace(input.AccountNo)
	trimmedAccountName := strings.TrimSpace(input.AccountName)
	normalizedQR := adtyCanonicalReferralQR(input.QRImageURL)

	var result *model.ReferralWithdrawal
	var creditQuota int64
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// External withdrawals use the committed withdrawal settings, read under
		// the same settings lock the save path takes before writing options.
		if input.AccountType == model.ReferralWithdrawToUSDT || input.AccountType == model.ReferralWithdrawToAlipay {
			if err := lockReferralSettingsTx(tx, true); err != nil {
				return err
			}
			if err := LoadMainReferralWithdrawalOptions(tx, cfg); err != nil {
				return err
			}
		}
		// GAP-P1-01: Pre-lock options (CNY rate) BEFORE users -> referral_affiliates ->
		// referral_commissions -> adty_accounts to follow canonical global lock order #1 -> #8.
		var lockedCNYRate decimal.Decimal
		var lockedCNYUpdatedAt int64
		var lockedCNYRateErr error
		if input.AccountType == model.ReferralWithdrawToAlipay {
			lockedCNYRate, lockedCNYUpdatedAt, lockedCNYRateErr = currentWithdrawCNYRateTx(tx, true)
			if lockedCNYRateErr != nil && !errors.Is(lockedCNYRateErr, ErrReferralRateUnset) {
				return lockedCNYRateErr
			}
		}
		// R3-08: Acquire users(UserId) BEFORE referral affiliate/commission/account locks
		// to match canonical global User -> Affiliate -> Commission -> Withdrawal -> Account order.
		var lockedOwner model.User
		if err := model.AdtyLockForUpdate(tx).Select("id", "site_id").First(&lockedOwner, input.UserId).Error; err != nil {
			return err
		}
		affiliate, err := s.lockAffiliateByUserTx(tx, input.UserId)
		if err != nil {
			return err
		}
		var lockedCommissions []model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("program_kind IN ('', ?) AND affiliate_id = ? AND status IN ?", model.ReferralProgramMain, affiliate.Id,
			[]string{model.ReferralCommissionStatusAvailable, model.ReferralCommissionStatusFrozen}).
			Order("id").Find(&lockedCommissions).Error; err != nil {
			return err
		}
		account, err := lockReferralAccountTx(tx, affiliate.Id)
		if err != nil {
			return err
		}
		// R4-044 / R7-29: Scope idempotency keys per user so one caller cannot
		// block or probe another user's withdrawal keys, while still matching
		// historical raw keys owned by this user.
		scopedKey := adtyReferralWithdrawScopedKey(input.UserId, key)
		var existingRaw []model.AdtyWithdrawal
		if err := tx.Where("domain = ? AND user_id = ? AND (idempotency_key = ? OR idempotency_key = ?)", model.AdtyWithdrawalDomainMainReferral, input.UserId, scopedKey, key).Limit(1).Find(&existingRaw).Error; err != nil {
			return err
		}
		if len(existingRaw) > 0 {
			existingRow := existingRaw[0].ToReferralWithdrawal()
			existingQR := adtyCanonicalReferralQR(existingRow.QRImageURL)
			requestedAmount := normalizeReferralMoney(existingRow.RequestedAmount)
			if !requestedAmount.IsPositive() {
				requestedAmount = normalizeReferralMoney(existingRow.Amount)
			}
			sameDest := existingRow.UserId == input.UserId &&
				existingRow.AccountType == input.AccountType &&
				requestedAmount.Equal(amount) &&
				strings.ToUpper(strings.TrimSpace(existingRow.AccountNetwork)) == normalizedNetwork &&
				strings.TrimSpace(existingRow.AccountNo) == trimmedAccountNo &&
				strings.TrimSpace(existingRow.AccountName) == trimmedAccountName &&
				existingQR == normalizedQR
			if sameDest && input.AccountType == model.ReferralWithdrawToAlipay {
				existingRate, err := common.ParseBoundedDecimalString(existingRow.CNYRate, 18, 8)
				if err != nil || !existingRate.Equal(input.ExpectedCNYRate) {
					sameDest = false
				}
			}
			if sameDest && input.AccountType == model.ReferralWithdrawToUSDT && input.ExpectedUSDTNet != nil {
				sameDest = requestedAmount.Sub(existingRow.FeeAmount).Round(6).Equal(input.ExpectedUSDTNet.Decimal)
			}
			if sameDest && input.AccountType == model.ReferralWithdrawToUSDT && input.ExpectedUSDTFee != nil {
				sameDest = existingRow.FeeAmount.Equal(input.ExpectedUSDTFee.Decimal)
			}
			if !sameDest {
				return model.ErrAdtyIdempotencyConflict
			}
			result = &existingRow
			return nil
		}
		if lockedCNYRateErr != nil {
			return lockedCNYRateErr
		}
		if !affiliate.WithdrawalEnabled || affiliate.Status != model.ReferralAffiliateStatusApproved {
			return ErrReferralWithdrawBlocked
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: input.UserId}); err != nil {
			return err
		}
		switch input.AccountType {
		case model.ReferralWithdrawToBalance:
			if err := requirePersonalCommissionBalance(tx, input.UserId); err != nil {
				return err
			}
			withdrawal.Status = model.ReferralWithdrawalStatusPaid
			withdrawal.PaidAt = withdrawal.SubmittedAt
		case model.ReferralWithdrawToUSDT:
			usableMethods, usdtNetworks := cfg.UsableWithdrawConfig(false)
			if cfg.MinWithdrawUSD == nil || !slices.Contains(usableMethods, adty_setting.ReferralWithdrawMethodUSDT) {
				return ErrReferralWithdrawUnavailable
			}
			if !slices.Contains(usdtNetworks, normalizedNetwork) {
				return common.NewMessage("This USDT network is not enabled")
			}
			if amount.LessThan(cfg.MinWithdrawUSD.Decimal) {
				return common.NewMessage("The minimum withdrawal is ${{amount}}", map[string]any{"amount": cfg.MinWithdrawUSD.String()})
			}
			validNetwork, validAddr, err := validateAdtyCommissionUSDTWithdraw(normalizedNetwork, trimmedAccountNo, usdtNetworks)
			if err != nil {
				return err
			}
			fee := cfg.EffectiveUSDTNetworkFees().Fee(validNetwork)
			if !fee.Equal(fee.Truncate(6)) {
				return common.NewMessage("USDT network fee can have at most 6 decimal places")
			}
			net := decimal.Max(amount.Sub(fee).Round(6), decimal.Zero)
			if input.ExpectedUSDTFee == nil || !input.ExpectedUSDTFee.Equal(fee) || input.ExpectedUSDTNet == nil || !input.ExpectedUSDTNet.Equal(net) {
				return &ReferralUSDTFeeChanged{Network: validNetwork, Fee: fee.String(), Net: net.String()}
			}
			if !net.IsPositive() {
				return common.NewMessage("The amount must be larger than the network fee")
			}
			withdrawal.AccountNetwork = validNetwork
			withdrawal.AccountNo = validAddr
			withdrawal.FeeAmount = fee
			withdrawal.NetAmount = net
		case model.ReferralWithdrawToAlipay:
			if cfg.MinWithdrawUSD == nil {
				return ErrReferralWithdrawUnavailable
			}
			effectiveMethods, _ := cfg.EffectiveWithdrawConfig(true)
			if !slices.Contains(effectiveMethods, adty_setting.ReferralWithdrawMethodAlipay) {
				return ErrReferralWithdrawUnavailable
			}
			if amount.LessThan(cfg.MinWithdrawUSD.Decimal) {
				return common.NewMessage("The minimum withdrawal is ${{amount}}", map[string]any{"amount": cfg.MinWithdrawUSD.String()})
			}
			validName, validNo, canonicalQR, err := validateAdtyCommissionAlipayWithdrawTx(tx, input.UserId, trimmedAccountName, trimmedAccountNo, input.QRImageURL)
			if err != nil {
				return err
			}
			withdrawal.AccountName = validName
			withdrawal.AccountNo = validNo
			withdrawal.QRImageURL = canonicalQR
		}
		if input.AccountType == model.ReferralWithdrawToAlipay {
			rate, updatedAt := lockedCNYRate, lockedCNYUpdatedAt
			cny := amount.Mul(rate).Round(2)
			if !rate.Equal(input.ExpectedCNYRate) {
				return &RateChangedError{Change: ReferralRateChange{Rate: rate.String(), CNYAmount: cny.StringFixed(2), UpdatedAt: updatedAt}}
			}
			if !cny.IsPositive() {
				return common.NewMessage("Withdrawal payout amount must be positive")
			}
			withdrawal.CNYRate = rate.String()
			withdrawal.CNYAmount = cny.StringFixed(2)
		}
		var closing int64
		if err := tx.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status = ?", input.UserId, model.AdtySiteStatusClosing).Count(&closing).Error; err != nil {
			return err
		}
		if closing > 0 {
			return common.NewMessage("Withdrawals are paused while the site is closing")
		}
		// P0-08: Exact decimal balance check under FOR UPDATE row lock (eliminating float8 drift
		// and SQLite TEXT/NUMERIC comparison quirks) with PostgreSQL numeric guard.
		// Also lock and deduct all main_referral PendingNegativeUSD buckets for this affiliate.
		pendingNeg, negErr := adtyMainReferralPendingNegativeTx(tx, affiliate.Id, true)
		if negErr != nil {
			return negErr
		}
		avail := normalizeReferralMoney(account.AvailableAmount)
		withdrawable := normalizeReferralMoney(avail.Sub(pendingNeg))
		if withdrawable.IsNegative() {
			withdrawable = decimal.Zero
		}
		if withdrawable.LessThan(amount) {
			return ErrReferralInsufficient
		}
		nextAvail := normalizeReferralMoney(avail.Sub(amount))
		update := tx.Model(&model.AdtyAccount{}).Where("id = ? AND domain = ?", account.Id, model.AdtyAccountDomainMainReferral)
		if tx.Dialector.Name() == "postgres" {
			update = update.Where("balance >= ?", amount)
		}
		if withdrawal.AccountType == model.ReferralWithdrawToBalance {
			nextWithdrawn := normalizeReferralMoney(account.WithdrawnAmount.Add(amount))
			update = update.Updates(map[string]any{
				"balance":       nextAvail,
				"withdrawn_usd": nextWithdrawn,
			})
		} else {
			nextFrozen := normalizeReferralMoney(account.FrozenAmount.Add(amount))
			update = update.Updates(map[string]any{
				"balance":    nextAvail,
				"frozen_usd": nextFrozen,
			})
		}
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected == 0 {
			return ErrReferralInsufficient
		}
		withdrawal.AffiliateId = affiliate.Id
		withdrawal.IdempotencyKey = &scopedKey
		if withdrawal.AccountType != model.ReferralWithdrawToBalance {
			// GAP-P2-10: Freeze cancel_deadline per withdrawal order at creation time
			// so subsequent CancelWindowMinutes config changes do not mutate existing orders.
			cancelWinSec := int64(max(cfg.CancelWindowMinutes, 0)) * 60
			withdrawal.CancelDeadline = withdrawal.SubmittedAt + cancelWinSec
		}
		rawWithdrawal := model.FromReferralWithdrawal(withdrawal)
		if err := tx.Create(&rawWithdrawal).Error; err != nil {
			return err
		}
		withdrawal.Id = int(rawWithdrawal.Id)
		withdrawal.CreatedAt = rawWithdrawal.CreatedAt
		withdrawal.UpdatedAt = rawWithdrawal.UpdatedAt
		allocatedItems, err := s.allocateWithdrawalItemsTx(tx, affiliate.Id, withdrawal.Id, amount)
		if err != nil {
			return err
		}
		ledgerType, deltaFrozen, deltaWithdrawn := "withdraw_freeze", amount, decimal.Zero
		if withdrawal.AccountType == model.ReferralWithdrawToBalance {
			ledgerType, deltaFrozen, deltaWithdrawn = "withdraw_to_balance", decimal.Zero, amount
			if err := s.markWithdrawalItemsPaidTx(tx, withdrawal.Id); err != nil {
				return err
			}
			creditQuotaInt, convErr := common.WalletQuotaFromDecimalStrict(amount.Mul(common.QuotaPerUnitDecimal()).Floor())
			if convErr != nil {
				return convErr
			}
			if creditQuotaInt <= 0 {
				return common.NewMessage("Invalid withdrawal amount")
			}
			creditQuota = int64(creditQuotaInt)
			before, err := model.AdtyCreditUserQuotaTx(tx, input.UserId, creditQuota)
			if err != nil {
				return err
			}
			ref := fmt.Sprintf("referral-withdrawal-%d", withdrawal.Id)
			if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
				UserId: input.UserId, DeltaQuota: creditQuota, BalanceBefore: before, BalanceAfter: before + creditQuota,
				Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "referral_withdrawal", RefId: ref,
				Reason: "commission transferred to balance", IdempotencyKey: &ref,
			}); err != nil {
				return err
			}
			var batchOwner model.User
			if err := tx.Select("id", "site_id").First(&batchOwner, input.UserId).Error; err != nil {
				return err
			}
			type batchSlice struct {
				source string
				quota  int64
			}
			slicesToCreate := make([]batchSlice, 0, len(allocatedItems))
			var allocatedSum int64
			for _, item := range allocatedItems {
				itemAmt := normalizeReferralMoney(item.AllocatedAmount)
				if !itemAmt.IsPositive() {
					continue
				}
				qInt, qErr := common.WalletQuotaFromDecimalStrict(itemAmt.Mul(common.QuotaPerUnitDecimal()).Floor())
				if qErr != nil {
					return qErr
				}
				src := ref
				if item.CommissionId > 0 {
					src = fmt.Sprintf("referral-withdrawal-%d-c-%d", withdrawal.Id, item.CommissionId)
				}
				slicesToCreate = append(slicesToCreate, batchSlice{source: src, quota: int64(qInt)})
				allocatedSum += int64(qInt)
			}
			if len(slicesToCreate) == 0 {
				slicesToCreate = append(slicesToCreate, batchSlice{source: ref, quota: creditQuota})
			} else if diff := creditQuota - allocatedSum; diff != 0 {
				slicesToCreate[len(slicesToCreate)-1].quota += diff
			}
			sitePtr := model.AdtyFundBatchSiteID(batchOwner.SiteId)
			for _, part := range slicesToCreate {
				if part.quota <= 0 {
					continue
				}
				if err := model.CreateAdtyFundBatchesWithSiteTx(tx, input.UserId,
					sitePtr, part.source, part.quota, 0); err != nil {
					return err
				}
			}
		}
		if err := addReferralLedgerTx(tx, &model.ReferralCommissionLedger{
			AffiliateId: affiliate.Id, UserId: input.UserId, WithdrawalId: withdrawal.Id, Type: ledgerType,
			RefType: "withdrawal", RefId: fmt.Sprint(withdrawal.Id), ExternalRefId: fmt.Sprintf("withdraw:%d", withdrawal.Id),
			DeltaAvailable: normalizeReferralMoney(amount.Neg()), DeltaFrozen: normalizeReferralMoney(deltaFrozen), DeltaWithdrawn: normalizeReferralMoney(deltaWithdrawn),
			Remark: input.AccountType,
		}); err != nil {
			return err
		}
		result = withdrawal
		return nil
	})
	if err != nil {
		return nil, err
	}
	if creditQuota > 0 && result == withdrawal {
		model.AdtySyncCreditUserQuotaCache(input.UserId, creditQuota, "referral commission to balance")
		model.AdtyRecordUserLog(input.UserId, common.NewMessage("Commission transferred to balance: ${{amount}}", map[string]any{"amount": amount.StringFixed(2)}), "")
	}
	return result, nil
}

func (s *ReferralService) lockAffiliateByUserTx(tx *gorm.DB, userId int) (*model.ReferralAffiliate, error) {
	var affiliate model.ReferralAffiliate
	if err := model.AdtyLockForUpdate(tx).Where("site_id = 0 AND user_id = ?", userId).First(&affiliate).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrReferralNotAffiliate
		}
		return nil, err
	}
	return &affiliate, nil
}

// CancelWithdrawal 在提交后 cancel_window_minutes 内撤回待审核的提现，撤回即解冻。
func (s *ReferralService) CancelWithdrawal(withdrawalId, userId int, now int64) error {
	window := int64(max(referralSetting().CancelWindowMinutes, 0)) * 60
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var peekRaw model.AdtyWithdrawal
		if err := tx.Where("id = ? AND domain = ? AND user_id = ?", withdrawalId, model.AdtyWithdrawalDomainMainReferral, userId).First(&peekRaw).Error; err != nil {
			return err
		}
		// Lock Order #6: Lock User -> ReferralAffiliate BEFORE ReferralCommission(id ASC) ->
		// AdtyWithdrawal -> AdtyAccount so CancelWithdrawal serializes with hourly settlement.
		if err := lockMainReferralWithdrawalPrincipalTx(tx, peekRaw.UserId, peekRaw.AffiliateId); err != nil {
			return err
		}
		if err := lockWithdrawalCommissionRowsTx(tx, int(peekRaw.Id)); err != nil {
			return err
		}
		var raw model.AdtyWithdrawal
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND domain = ? AND user_id = ?", withdrawalId, model.AdtyWithdrawalDomainMainReferral, userId).First(&raw).Error; err != nil {
			return err
		}
		withdrawal := raw.ToReferralWithdrawal()
		if withdrawal.Status != model.ReferralWithdrawalStatusPending {
			return common.NewMessage("Only pending withdrawals can be canceled")
		}
		if raw.CancelDeadline > 0 {
			if now > raw.CancelDeadline {
				return common.NewMessage("The cancel window has passed")
			}
		} else if now-withdrawal.SubmittedAt > window {
			return common.NewMessage("The cancel window has passed")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: withdrawal.UserId}); err != nil {
			return err
		}
		return s.releaseWithdrawalTx(tx, &withdrawal, model.ReferralWithdrawalStatusCanceled, userId, "user canceled", now)
	})
}
