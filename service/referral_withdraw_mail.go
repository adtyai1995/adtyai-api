package service

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func renderReferralWithdrawalMail(site *model.AdtySite, withdrawal *model.ReferralWithdrawal, paid bool, reason, lang string) (subject, body string) {
	if withdrawal == nil {
		return "", ""
	}
	scale := int32(2)
	if withdrawal.AccountType == model.ReferralWithdrawToUSDT {
		scale = 6
	}
	amount := "$" + strings.TrimRight(strings.TrimRight(normalizeReferralMoney(withdrawal.Amount).StringFixed(scale), "0"), ".")
	if withdrawal.AccountType != model.ReferralWithdrawToUSDT {
		amount = "$" + normalizeReferralMoney(withdrawal.Amount).StringFixed(2)
	}
	var message AdtyMailMessage
	if isChineseMailLanguage(lang) {
		if paid {
			message.Title = "您的 " + amount + " 佣金提现已打款"
			message.Intro = "您的 " + amount + " 佣金提现已完成打款。"
			message.Paragraphs = []string{"打款凭证号：" + withdrawal.PaymentTxnNo}
		} else {
			message.Title = "您的 " + amount + " 佣金提现申请已被驳回"
			message.Intro = "您的 " + amount + " 佣金提现申请已被驳回，对应金额已退回至可提现余额。"
			message.Paragraphs = []string{"驳回原因：" + reason}
		}
	} else {
		if paid {
			message.Title = "Your withdrawal of " + amount + " has been paid"
			message.Intro = "Your commission withdrawal of " + amount + " has been paid."
			message.Paragraphs = []string{"Reference: " + withdrawal.PaymentTxnNo}
		} else {
			message.Title = "Your withdrawal of " + amount + " was rejected"
			message.Intro = "Your commission withdrawal of " + amount + " was rejected. The amount is available again."
			message.Paragraphs = []string{"Reason: " + reason}
		}
	}
	return message.Title, AdtyRenderMail(site, message)
}

// sendReferralWithdrawalEmail 给用户发打款或驳回邮件。失败只记日志。
func sendReferralWithdrawalEmail(userId int, withdrawal *model.ReferralWithdrawal, paid bool, reason string) {
	user, err := model.GetUserById(userId, false)
	if err != nil || strings.TrimSpace(user.Email) == "" {
		return
	}
	lang := AccountMailLanguageForUser(user)
	GoAdtySafe("referral_withdrawal_email", func() {
		// 二开：发件人按用户所属站点（任务 11.3）
		site := AdtySiteById(user.SiteId)
		subject, body := renderReferralWithdrawalMail(site, withdrawal, paid, reason, lang)
		if err := AdtySendSiteEmail(site, subject, user.Email, body); err != nil {
			common.SysError(common.LogText("referral withdrawal email failed user=%d: %s", userId, err.Error()))
		}
	})
}

// allocateWithdrawalItemsTx 按可提现的佣金顺序冻结明细；后台调整出来的余额没有对应佣金，记一条 commission_id=0 的明细。
func (s *ReferralService) allocateWithdrawalItemsTx(tx *gorm.DB, affiliateId, withdrawalId int, amount decimal.Decimal) ([]model.ReferralWithdrawalItem, error) {
	remaining := amount
	var commissions []model.ReferralCommission
	if err := model.AdtyLockForUpdate(tx).Where("program_kind IN ('', ?) AND affiliate_id = ? AND status IN ?", model.ReferralProgramMain, affiliateId,
		[]string{model.ReferralCommissionStatusAvailable, model.ReferralCommissionStatusFrozen}).
		Order("available_at, id").Find(&commissions).Error; err != nil {
		return nil, err
	}
	allocatedByCommID := make(map[int]decimal.Decimal, len(commissions))
	activeCountByCommID := make(map[int]int, len(commissions))
	if len(commissions) > 0 {
		affiliateUserID := 0
		for _, c := range commissions {
			if c.AffiliateUserId > 0 {
				affiliateUserID = c.AffiliateUserId
				break
			}
		}
		withdrawals, err := listMainReferralWithdrawalsForAffiliateTx(tx, affiliateId, affiliateUserID)
		if err != nil {
			return nil, err
		}
		for _, w := range withdrawals {
			for _, item := range w.Items {
				cid := int(item.CommissionId)
				if cid <= 0 {
					continue
				}
				switch item.Status {
				case model.ReferralWithdrawalItemStatusFrozen:
					amt := normalizeReferralMoney(item.AmountUSD)
					allocatedByCommID[cid] = allocatedByCommID[cid].Add(amt)
					if amt.IsPositive() {
						activeCountByCommID[cid]++
					}
				case model.ReferralWithdrawalItemStatusWithdrawn:
					allocatedByCommID[cid] = allocatedByCommID[cid].Add(normalizeReferralMoney(item.AmountUSD))
				}
			}
		}
	}
	now := time.Now().Unix()
	var items model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]
	touchedComms := make([]model.ReferralCommission, 0, len(commissions))
	for _, commission := range commissions {
		if !remaining.IsPositive() {
			break
		}
		free := normalizeReferralMoney(commission.CommissionAmount).Sub(allocatedByCommID[commission.Id])
		if !free.IsPositive() {
			continue
		}
		if err := checkReferralCommissionFundWriteTx(tx, &commission); err != nil {
			return nil, err
		}
		use := normalizeReferralMoney(decimal.Min(free, remaining))
		items = append(items, model.AdtyWithdrawalItemEntry{
			Id:           model.NextAdtyWithdrawalItemID(int64(withdrawalId), items),
			CommissionId: int64(commission.Id),
			AmountUSD:    use,
			Status:       model.ReferralWithdrawalItemStatusFrozen,
			CreatedAt:    now,
		})
		allocatedByCommID[commission.Id] = allocatedByCommID[commission.Id].Add(use)
		if use.IsPositive() {
			activeCountByCommID[commission.Id]++
		}
		touchedComms = append(touchedComms, commission)
		remaining = remaining.Sub(use)
	}
	if remaining.IsPositive() {
		items = append(items, model.AdtyWithdrawalItemEntry{
			Id:        model.NextAdtyWithdrawalItemID(int64(withdrawalId), items),
			AmountUSD: normalizeReferralMoney(remaining),
			Status:    model.ReferralWithdrawalItemStatusFrozen,
			CreatedAt: now,
		})
	}
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Where("id = ? AND domain = ?", withdrawalId, model.AdtyWithdrawalDomainMainReferral).
		Update("items", items).Error; err != nil {
		return nil, err
	}
	var freezeWithNowIDs, freezeKeepAtIDs []int
	for _, commission := range touchedComms {
		if activeCountByCommID[commission.Id] <= 0 {
			continue
		}
		if commission.Status == model.ReferralCommissionStatusFrozen && commission.FrozenAt > 0 {
			continue
		}
		if commission.FrozenAt == 0 {
			freezeWithNowIDs = append(freezeWithNowIDs, commission.Id)
		} else {
			freezeKeepAtIDs = append(freezeKeepAtIDs, commission.Id)
		}
	}
	const updateChunk = 1000
	for start := 0; start < len(freezeWithNowIDs); start += updateChunk {
		end := min(start+updateChunk, len(freezeWithNowIDs))
		if err := tx.Model(&model.ReferralCommission{}).
			Where("id IN ?", freezeWithNowIDs[start:end]).
			Updates(map[string]any{"status": model.ReferralCommissionStatusFrozen, "frozen_at": now}).Error; err != nil {
			return nil, err
		}
	}
	for start := 0; start < len(freezeKeepAtIDs); start += updateChunk {
		end := min(start+updateChunk, len(freezeKeepAtIDs))
		if err := tx.Model(&model.ReferralCommission{}).
			Where("id IN ?", freezeKeepAtIDs[start:end]).
			Update("status", model.ReferralCommissionStatusFrozen).Error; err != nil {
			return nil, err
		}
	}
	stub := model.AdtyWithdrawal{Id: int64(withdrawalId), Items: items}
	return stub.ToReferralWithdrawalItems(), nil
}

func (s *ReferralService) releaseWithdrawalItemsTx(tx *gorm.DB, withdrawalId int) error {
	return s.updateWithdrawalItemsTx(tx, withdrawalId, model.ReferralWithdrawalItemStatusReleased)
}

func (s *ReferralService) markWithdrawalItemsPaidTx(tx *gorm.DB, withdrawalId int) error {
	return s.updateWithdrawalItemsTx(tx, withdrawalId, model.ReferralWithdrawalItemStatusWithdrawn)
}

func (s *ReferralService) updateWithdrawalItemsTx(tx *gorm.DB, withdrawalId int, status string) error {
	raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawalId), false)
	if err != nil {
		return err
	}
	items := raw.CloneItems()
	var touchedCommIDs []int
	changed := false
	for i := range items {
		if items[i].Status != model.ReferralWithdrawalItemStatusFrozen {
			continue
		}
		items[i].Status = status
		items[i].PendingClawbackAmount = decimal.Zero
		items[i].ProviderClawbackUSD = decimal.Zero
		if status == model.ReferralWithdrawalItemStatusReleased {
			items[i].AmountUSD = decimal.Zero
		}
		changed = true
		if items[i].CommissionId > 0 {
			touchedCommIDs = append(touchedCommIDs, int(items[i].CommissionId))
		}
	}
	if !changed {
		return nil
	}
	if err := tx.Model(&model.AdtyWithdrawal{}).
		Where("id = ? AND domain = ?", withdrawalId, model.AdtyWithdrawalDomainMainReferral).
		Update("items", items).Error; err != nil {
		return err
	}
	if len(touchedCommIDs) == 0 {
		return nil
	}
	return syncCommissionStatusesForAffiliateTx(tx, raw.AffiliateId, raw.UserId, touchedCommIDs)
}

func syncCommissionStatusesForAffiliateTx(tx *gorm.DB, affiliateID, userID int, commissionIDs []int) error {
	if tx == nil || len(commissionIDs) == 0 {
		return nil
	}
	uniqueIDs := make([]int, 0, len(commissionIDs))
	seen := make(map[int]struct{}, len(commissionIDs))
	for _, cid := range commissionIDs {
		if cid <= 0 {
			continue
		}
		if _, dup := seen[cid]; !dup {
			seen[cid] = struct{}{}
			uniqueIDs = append(uniqueIDs, cid)
		}
	}
	if len(uniqueIDs) == 0 {
		return nil
	}
	const chunkSize = 1000
	commissions := make([]model.ReferralCommission, 0, len(uniqueIDs))
	for start := 0; start < len(uniqueIDs); start += chunkSize {
		end := min(start+chunkSize, len(uniqueIDs))
		var chunk []model.ReferralCommission
		if err := tx.Where("id IN ?", uniqueIDs[start:end]).Find(&chunk).Error; err != nil {
			return err
		}
		commissions = append(commissions, chunk...)
	}
	if len(commissions) == 0 {
		return nil
	}
	if affiliateID == 0 || userID == 0 {
		for _, c := range commissions {
			if affiliateID == 0 && c.AffiliateId > 0 {
				affiliateID = c.AffiliateId
			}
			if userID == 0 && c.AffiliateUserId > 0 {
				userID = c.AffiliateUserId
			}
			if affiliateID > 0 && userID > 0 {
				break
			}
		}
	}
	withdrawals, err := listMainReferralWithdrawalsForAffiliateTx(tx, affiliateID, userID)
	if err != nil {
		return err
	}
	frozenByCommID := make(map[int]decimal.Decimal, len(commissions))
	withdrawnByCommID := make(map[int]decimal.Decimal, len(commissions))
	activeCountByCommID := make(map[int]int, len(commissions))
	for _, w := range withdrawals {
		for _, item := range w.Items {
			cid := int(item.CommissionId)
			if _, ok := seen[cid]; !ok {
				continue
			}
			switch item.Status {
			case model.ReferralWithdrawalItemStatusFrozen:
				amt := normalizeReferralMoney(item.AmountUSD)
				frozenByCommID[cid] = frozenByCommID[cid].Add(amt)
				if amt.IsPositive() {
					activeCountByCommID[cid]++
				}
			case model.ReferralWithdrawalItemStatusWithdrawn:
				withdrawnByCommID[cid] = withdrawnByCommID[cid].Add(normalizeReferralMoney(item.AmountUSD))
			}
		}
	}
	now := time.Now().Unix()
	var toAvailableIDs, toPaidIDs, toFrozenWithNowIDs, toFrozenKeepAtIDs []int
	for _, commission := range commissions {
		switch commission.Status {
		case model.ReferralCommissionStatusPending, model.ReferralCommissionStatusRiskHeld, model.ReferralCommissionStatusVoid, model.ReferralCommissionStatusClawedBack:
			continue
		}
		status := model.ReferralCommissionStatusAvailable
		switch {
		case activeCountByCommID[commission.Id] > 0 || frozenByCommID[commission.Id].IsPositive():
			status = model.ReferralCommissionStatusFrozen
		case withdrawnByCommID[commission.Id].GreaterThanOrEqual(normalizeReferralMoney(commission.CommissionAmount)):
			status = model.ReferralCommissionStatusPaid
		}
		switch status {
		case model.ReferralCommissionStatusFrozen:
			if commission.Status == model.ReferralCommissionStatusFrozen && commission.FrozenAt > 0 {
				continue
			}
			if commission.FrozenAt == 0 {
				toFrozenWithNowIDs = append(toFrozenWithNowIDs, commission.Id)
			} else {
				toFrozenKeepAtIDs = append(toFrozenKeepAtIDs, commission.Id)
			}
		case model.ReferralCommissionStatusPaid:
			if commission.Status == model.ReferralCommissionStatusPaid && commission.FrozenAt == 0 {
				continue
			}
			toPaidIDs = append(toPaidIDs, commission.Id)
		default:
			if commission.Status == model.ReferralCommissionStatusAvailable && commission.FrozenAt == 0 {
				continue
			}
			toAvailableIDs = append(toAvailableIDs, commission.Id)
		}
	}
	applyBatch := func(ids []int, updates map[string]any) error {
		for start := 0; start < len(ids); start += chunkSize {
			end := min(start+chunkSize, len(ids))
			if err := tx.Model(&model.ReferralCommission{}).Where("id IN ?", ids[start:end]).Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	}
	if err := applyBatch(toAvailableIDs, map[string]any{"status": model.ReferralCommissionStatusAvailable, "frozen_at": int64(0)}); err != nil {
		return err
	}
	if err := applyBatch(toPaidIDs, map[string]any{"status": model.ReferralCommissionStatusPaid, "frozen_at": int64(0)}); err != nil {
		return err
	}
	if err := applyBatch(toFrozenWithNowIDs, map[string]any{"status": model.ReferralCommissionStatusFrozen, "frozen_at": now}); err != nil {
		return err
	}
	if err := applyBatch(toFrozenKeepAtIDs, map[string]any{"status": model.ReferralCommissionStatusFrozen}); err != nil {
		return err
	}
	return nil
}

type referralConvertedWithdrawalItem struct {
	WithdrawalId    int
	AllocatedAmount decimal.Decimal
}

func commissionAllocatedByChannelTx(tx *gorm.DB, commissionId int) (frozen, converted, externalWithdrawn decimal.Decimal, balanceItems []referralConvertedWithdrawalItem, err error) {
	withdrawals, err := listMainReferralWithdrawalsByCommissionTx(tx, commissionId)
	if err != nil {
		return
	}
	for _, w := range withdrawals {
		for _, item := range w.Items {
			if int(item.CommissionId) != commissionId {
				continue
			}
			amt := normalizeReferralMoney(item.AmountUSD)
			switch item.Status {
			case model.ReferralWithdrawalItemStatusFrozen:
				frozen = frozen.Add(decimal.Max(amt.Sub(normalizeReferralMoney(item.PendingClawbackAmount)), decimal.Zero))
			case model.ReferralWithdrawalItemStatusWithdrawn:
				if w.Method == model.ReferralWithdrawToBalance {
					converted = converted.Add(amt)
					if amt.IsPositive() {
						balanceItems = append(balanceItems, referralConvertedWithdrawalItem{
							WithdrawalId:    int(w.Id),
							AllocatedAmount: amt,
						})
					}
				} else {
					externalWithdrawn = externalWithdrawn.Add(amt)
				}
			}
		}
	}
	return
}

func commissionAllocatedTx(tx *gorm.DB, commissionId int) (frozen, withdrawn decimal.Decimal, err error) {
	withdrawals, err := listMainReferralWithdrawalsByCommissionTx(tx, commissionId)
	if err != nil {
		return
	}
	for _, w := range withdrawals {
		for _, item := range w.Items {
			if int(item.CommissionId) != commissionId {
				continue
			}
			switch item.Status {
			case model.ReferralWithdrawalItemStatusFrozen:
				frozen = frozen.Add(normalizeReferralMoney(item.AmountUSD))
			case model.ReferralWithdrawalItemStatusWithdrawn:
				withdrawn = withdrawn.Add(normalizeReferralMoney(item.AmountUSD))
			}
		}
	}
	return
}

// syncCommissionStatusTx 按提现明细推佣金状态。pending、risk_held、void、clawed_back 不动，否则提现释放或打款时会把它们改回去。
func syncCommissionStatusTx(tx *gorm.DB, commissionId int) error {
	var commission model.ReferralCommission
	if err := tx.Where("id = ?", commissionId).First(&commission).Error; err != nil {
		return err
	}
	switch commission.Status {
	case model.ReferralCommissionStatusPending, model.ReferralCommissionStatusRiskHeld, model.ReferralCommissionStatusVoid, model.ReferralCommissionStatusClawedBack:
		return nil
	}
	frozen, withdrawn, err := commissionAllocatedTx(tx, commissionId)
	if err != nil {
		return err
	}
	status := model.ReferralCommissionStatusAvailable
	switch {
	case frozen.IsPositive():
		status = model.ReferralCommissionStatusFrozen
	case withdrawn.GreaterThanOrEqual(normalizeReferralMoney(commission.CommissionAmount)):
		status = model.ReferralCommissionStatusPaid
	}
	frozenAt := commission.FrozenAt
	if status == model.ReferralCommissionStatusFrozen && frozenAt == 0 {
		frozenAt = time.Now().Unix()
	}
	if status != model.ReferralCommissionStatusFrozen {
		frozenAt = 0
	}
	return tx.Model(&model.ReferralCommission{}).Where("id = ?", commissionId).Updates(map[string]any{"status": status, "frozen_at": frozenAt}).Error
}

// referralProgramCanStayOn 用数据库里的当前值加上这次要写的字段，判断开着的时候是否还有默认比例。
func referralProgramCanStayOn(tx *gorm.DB, values map[string]string) error {
	rate, _, err := model.ReadOptionForUpdate(tx, "adty_referral_setting.default_rate")
	if err != nil {
		return err
	}
	enabled, _, err := model.ReadOptionForUpdate(tx, "adty_referral_setting.enabled")
	if err != nil {
		return err
	}
	if incoming, ok := values["adty_referral_setting.default_rate"]; ok {
		rate = incoming
	}
	if incoming, ok := values["adty_referral_setting.enabled"]; ok {
		enabled = incoming
	}
	rate = strings.TrimSpace(rate)
	if enabled == "true" && (rate == "" || rate == "null") {
		return common.NewMessage("Set the default commission rate before turning the referral program on")
	}
	return nil
}

// classifyWithdrawCNYRate 只检查汇率，不写库。空串和 0 表示这次不改汇率。
func classifyWithdrawCNYRate(raw string) (rate decimal.Decimal, write bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return decimal.Zero, false, nil
	}
	rate, err = common.ParseBoundedDecimalString(raw, 6, 6)
	if err != nil {
		return decimal.Zero, false, common.NewMessage("The exchange rate must be a number")
	}
	if rate.IsZero() {
		return decimal.Zero, false, nil
	}
	if !rate.IsPositive() {
		return decimal.Zero, false, common.NewMessage("The exchange rate must be greater than 0")
	}
	return rate, true, nil
}

// persistWithdrawCNYRateTx 在调用方事务里写汇率和审计。和库里相同则什么都不写。
func (s *ReferralService) persistWithdrawCNYRateTx(tx *gorm.DB, rate decimal.Decimal, adminId int, ip, ua string) (map[string]string, error) {
	old, _, err := model.ReadOptionForUpdate(tx, adty_setting.ReferralKeyWithdrawCNYRate)
	if err != nil {
		return nil, err
	}
	if oldRate, parseErr := decimal.NewFromString(strings.TrimSpace(old)); parseErr == nil && oldRate.Equal(rate) {
		return nil, nil
	}
	now := time.Now().Unix()
	values := map[string]string{
		adty_setting.ReferralKeyWithdrawCNYRate:          rate.String(),
		adty_setting.ReferralKeyWithdrawCNYRateUpdatedAt: fmt.Sprint(now),
	}
	if err := model.SaveOptionsTx(tx, values); err != nil {
		return nil, err
	}
	if _, err := model.RecordReferralAdminAuditTx(tx, model.ReferralAdminAuditLog{
		Action: "withdraw_cny_rate", AdminUserId: adminId, Ip: ip, UserAgent: truncateText(ua, 512),
		OldValue: old, NewValue: rate.String(),
	}); err != nil {
		return nil, err
	}
	return values, nil
}

// UpdateWithdrawCNYRate 改提现汇率。汇率和审计同一个事务，提交后才改内存。为空、为 0 或和库里相同都不写。
func (s *ReferralService) UpdateWithdrawCNYRate(raw string, adminId int, ip, ua string) error {
	rate, write, err := classifyWithdrawCNYRate(raw)
	if err != nil || !write {
		return err
	}
	var written map[string]string
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		written, txErr = s.persistWithdrawCNYRateTx(tx, rate, adminId, ip, ua)
		return txErr
	})
	if err != nil {
		return err
	}
	return model.ApplyOptionValues(written)
}

// Keep local option publication in the same order as database commits.
var referralSettingsWriteMu sync.Mutex

// A stable lock also covers options that have never been inserted. The option
// SELECT runs as a separate statement after the lock is acquired.
func lockReferralSettingsTx(tx *gorm.DB, shared bool) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	if shared {
		return tx.Exec("SELECT pg_advisory_xact_lock_shared(hashtext(?))", adty_setting.ReferralKeyPrefix).Error
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", adty_setting.ReferralKeyPrefix).Error
}

// SaveReferralSettings 一次提交推广设置和提现汇率。汇率不合法或后半段写库失败时，设置也不落库、内存也不改。
func (s *ReferralService) SaveReferralSettings(values map[string]string, rawRate string, adminId int, ip, ua string) error {
	return s.SaveReferralSettingsWithFeeChanges(values, nil, nil, rawRate, adminId, ip, ua)
}

// SaveReferralSettingsWithFeeChanges merges individual chain edits with the committed schedule inside the settings transaction.
func (s *ReferralService) SaveReferralSettingsWithFeeChanges(values map[string]string, changes, expected common.USDTNetworkFees, rawRate string, adminId int, ip, ua string) error {
	referralSettingsWriteMu.Lock()
	defer referralSettingsWriteMu.Unlock()
	rate, writeRate, err := classifyWithdrawCNYRate(rawRate)
	if err != nil {
		return err
	}
	if values == nil {
		values = map[string]string{}
	} else {
		values = maps.Clone(values)
	}
	written := map[string]string{}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockReferralSettingsTx(tx, false); err != nil {
			return err
		}
		// Pre-lock all referral setting keys touched or read in sorted order at
		// transaction start so concurrent setting writes cannot deadlock.
		preLockSet := map[string]struct{}{
			"adty_referral_setting.enabled":                  {},
			"adty_referral_setting.default_rate":             {},
			"adty_referral_setting.min_withdraw_usd":         {},
			"adty_referral_setting.usdt_withdraw_fee":        {},
			adty_setting.ReferralKeyWithdrawCNYRate:          {},
			adty_setting.ReferralKeyWithdrawCNYRateUpdatedAt: {},
			adty_setting.ReferralKeyWithdrawMethods:          {},
			adty_setting.ReferralKeyWithdrawUSDTNetworks:     {},
			adty_setting.ReferralKeyUSDTNetworkFees:          {},
		}
		for key := range values {
			preLockSet[key] = struct{}{}
		}
		allLockKeys := make([]string, 0, len(preLockSet))
		for key := range preLockSet {
			allLockKeys = append(allLockKeys, key)
		}
		slices.Sort(allLockKeys)
		oldValues := map[string]string{}
		for _, key := range allLockKeys {
			raw, ok, readErr := model.ReadOptionForUpdate(tx, key)
			if readErr != nil {
				return readErr
			}
			if ok {
				oldValues[key] = raw
			}
		}
		if err := referralProgramCanStayOn(tx, values); err != nil {
			return err
		}
		// Freeze the old network selection before a write changes it. A map,
		// including {}, is the durable migration marker.
		if err := prepareReferralNetworkFees(oldValues, values, changes, expected); err != nil {
			return err
		}
		if err := validateReferralWithdrawSettingsTx(tx, values, writeRate); err != nil {
			return err
		}
		if err := model.SaveOptionsTx(tx, values); err != nil {
			return err
		}
		for key, value := range values {
			written[key] = value
		}
		if len(values) > 0 {
			previous := map[string]string{}
			for key := range values {
				if old, ok := oldValues[key]; ok {
					previous[key] = old
				}
			}
			oldJSON, _ := common.Marshal(previous)
			newJSON, _ := common.Marshal(values)
			if _, err := model.RecordReferralAdminAuditTx(tx, model.ReferralAdminAuditLog{
				Action:      "settings_update",
				AdminUserId: adminId,
				Ip:          ip,
				UserAgent:   truncateText(ua, 512),
				OldValue:    string(oldJSON),
				NewValue:    string(newJSON),
			}); err != nil {
				return err
			}
		}
		if !writeRate {
			return nil
		}
		extra, err := s.persistWithdrawCNYRateTx(tx, rate, adminId, ip, ua)
		if err != nil {
			return err
		}
		for key, value := range extra {
			written[key] = value
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := model.ApplyOptionValues(written); err != nil {
		return err
	}
	return refreshReferralGateOptions()
}

func prepareReferralNetworkFees(previous, patch map[string]string, changes, expected common.USDTNetworkFees) error {
	key := adty_setting.ReferralKeyUSDTNetworkFees
	legacyKey := adty_setting.ReferralKeyPrefix + "usdt_withdraw_fee"
	raw, replace := patch[key]
	if len(previous) == 0 && patch[legacyKey] == "" && !replace && changes == nil {
		return nil
	}
	var cfg adty_setting.ReferralSetting
	if err := applyReferralWithdrawalOptions(&cfg, previous); err != nil {
		return err
	}
	migrated := cfg.USDTNetworkFees != nil
	fees := cfg.EffectiveUSDTNetworkFees()
	if replace || changes != nil {
		if replace && changes != nil {
			return common.NewMessage("Invalid parameters")
		}
		if replace {
			if err := common.UnmarshalJsonStr(raw, &changes); err != nil || changes == nil {
				return common.NewMessage("Invalid parameters")
			}
		}
		merged, err := applyReferralNetworkFeeEdit(fees, changes, expected, replace)
		if err != nil {
			return err
		}
		encoded, err := common.Marshal(merged)
		if err == nil {
			patch[key] = string(encoded)
		}
		return err
	}
	if _, editsLegacyFee := patch[legacyKey]; editsLegacyFee {
		_, hadFee := previous[legacyKey]
		oldMethods, _ := cfg.EffectiveWithdrawConfig(false)
		oldFee := common.CloneDecimalNumberPtr(cfg.USDTWithdrawFee)
		if err := applyReferralWithdrawalOptions(&cfg, patch); err != nil {
			return err
		}
		switch {
		case !migrated && !hadFee && !slices.Contains(oldMethods, adty_setting.ReferralWithdrawMethodUSDT):
			// A legacy form may configure USDT withdrawals for the first time.
			fees = cfg.EffectiveUSDTNetworkFees()
			if err := fees.ValidateChanges(nil); err != nil {
				return common.NewMessage("Invalid parameters")
			}
		case !sameLegacyReferralFee(oldFee, cfg.USDTWithdrawFee):
			// Older forms clear the unused fee when explicitly disabling USDT.
			methods, _ := cfg.EffectiveWithdrawConfig(false)
			_, selectsMethods := patch[adty_setting.ReferralKeyWithdrawMethods]
			if !selectsMethods || cfg.USDTWithdrawFee != nil || slices.Contains(methods, adty_setting.ReferralWithdrawMethodUSDT) {
				return common.NewMessage("Refresh the settings page to edit fees by network.")
			}
		}
	}
	if migrated {
		return nil
	}
	encoded, err := common.Marshal(fees)
	if err == nil {
		patch[key] = string(encoded)
	}
	return err
}

// A missing entry in a whole schedule represents a free chain. Incremental
// edits must supply the original price for each chain they intend to change.
func applyReferralNetworkFeeEdit(current, changes, expected common.USDTNetworkFees, replace bool) (common.USDTNetworkFees, error) {
	desired, err := changes.Normalize()
	if err != nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	if err := desired.ValidateChanges(current); err != nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	baseline, err := expected.Normalize()
	if err != nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	for _, network := range adty_setting.AllReferralWithdrawUSDTNetworks() {
		_, edits := desired[network]
		if (!replace && !edits) || desired.Fee(network).Equal(current.Fee(network)) {
			continue
		}
		_, hasOriginal := baseline[network]
		if expected == nil || (!replace && !hasOriginal) || !baseline.Fee(network).Equal(current.Fee(network)) {
			return nil, ErrAdtyWithdrawPolicyChanged
		}
	}
	if replace {
		return desired, nil
	}
	maps.Copy(current, desired)
	return current, nil
}

func sameLegacyReferralFee(a, b *common.DecimalNumber) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(b.Decimal)
}

func applyReferralWithdrawalOptions(cfg *adty_setting.ReferralSetting, rows map[string]string) error {
	fields := make(map[string]string, len(rows))
	for key, value := range rows {
		fields[strings.TrimPrefix(key, adty_setting.ReferralKeyPrefix)] = value
	}
	return config.UpdateConfigFromMap(cfg, fields)
}

// LoadMainReferralWithdrawalOptions reads the schedule and its legacy fallback in
// one database snapshot, including changes committed on other instances.
func LoadMainReferralWithdrawalOptions(db *gorm.DB, cfg *adty_setting.ReferralSetting) error {
	keys := []string{
		adty_setting.ReferralKeyPrefix + "min_withdraw_usd", adty_setting.ReferralKeyPrefix + "usdt_withdraw_fee",
		adty_setting.ReferralKeyUSDTNetworkFees, adty_setting.ReferralKeyWithdrawMethods, adty_setting.ReferralKeyWithdrawUSDTNetworks,
	}
	var rows []model.Option
	if err := db.Where(db.Statement.Quote("key")+" IN ?", keys).Find(&rows).Error; err != nil {
		return err
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	var fresh adty_setting.ReferralSetting
	if err := applyReferralWithdrawalOptions(&fresh, values); err != nil {
		return err
	}
	cfg.MinWithdrawUSD, cfg.USDTWithdrawFee = fresh.MinWithdrawUSD, fresh.USDTWithdrawFee
	cfg.USDTNetworkFees = fresh.USDTNetworkFees
	cfg.WithdrawMethods, cfg.WithdrawUSDTNetworks = fresh.WithdrawMethods, fresh.WithdrawUSDTNetworks
	return nil
}

// validateReferralWithdrawSettingsTx 校验主站外部提现方式及对应参数的完整性（USDT 与支付宝互相解耦）。
func validateReferralWithdrawSettingsTx(tx *gorm.DB, values map[string]string, writeRate bool) error {
	const (
		minKey = "adty_referral_setting.min_withdraw_usd"
		feeKey = "adty_referral_setting.usdt_withdraw_fee"
	)
	touched := writeRate
	for _, key := range []string{
		minKey,
		feeKey,
		adty_setting.ReferralKeyUSDTNetworkFees,
		adty_setting.ReferralKeyWithdrawCNYRate,
		adty_setting.ReferralKeyWithdrawMethods,
		adty_setting.ReferralKeyWithdrawUSDTNetworks,
	} {
		if _, ok := values[key]; ok {
			touched = true
			break
		}
	}
	if !touched {
		return nil
	}
	readOpt := func(key string) (string, bool, error) {
		if raw, ok := values[key]; ok {
			return raw, true, nil
		}
		return model.ReadOptionForUpdate(tx, key)
	}
	if rawNets, ok := values[adty_setting.ReferralKeyWithdrawUSDTNetworks]; ok {
		trimmed := strings.TrimSpace(rawNets)
		if trimmed != "" && !strings.EqualFold(trimmed, "null") {
			var parsed []string
			if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil {
				return common.NewMessage("Invalid parameters")
			}
			norm, valid := adty_setting.NormalizeReferralWithdrawUSDTNetworks(parsed)
			if !valid {
				return common.NewMessage("Invalid parameters")
			}
			encoded, err := common.Marshal(norm)
			if err != nil {
				return err
			}
			values[adty_setting.ReferralKeyWithdrawUSDTNetworks] = string(encoded)
		}
	}
	readSetDecimal := func(key string, allowZero bool) (decimal.Decimal, bool, error) {
		raw, ok, err := readOpt(key)
		if err != nil {
			return decimal.Zero, false, err
		}
		trimmed := strings.TrimSpace(raw)
		if !ok || trimmed == "" || strings.EqualFold(trimmed, "null") {
			return decimal.Zero, false, nil
		}
		val, err := common.ParseBoundedDecimalString(trimmed, 12, 8)
		if err != nil || val.IsNegative() || (!allowZero && !val.IsPositive()) {
			return decimal.Zero, false, common.NewMessage("Invalid parameters")
		}
		return val, true, nil
	}
	_, minSet, err := readSetDecimal(minKey, false)
	if err != nil {
		return err
	}
	_, _, err = readSetDecimal(feeKey, true)
	if err != nil {
		return err
	}
	rawMethods, hasMethodsOpt, err := readOpt(adty_setting.ReferralKeyWithdrawMethods)
	if err != nil {
		return err
	}
	trimmedMethods := strings.TrimSpace(rawMethods)
	if !hasMethodsOpt || trimmedMethods == "" || strings.EqualFold(trimmedMethods, "null") {
		return nil
	}
	var parsedMethods []string
	if err := common.UnmarshalJsonStr(trimmedMethods, &parsedMethods); err != nil {
		return common.NewMessage("Unsupported withdrawal method")
	}
	methods, valid := adty_setting.NormalizeReferralWithdrawMethods(parsedMethods)
	if !valid {
		return common.NewMessage("Unsupported withdrawal method")
	}
	if _, ok := values[adty_setting.ReferralKeyWithdrawMethods]; ok {
		encoded, err := common.Marshal(methods)
		if err != nil {
			return err
		}
		values[adty_setting.ReferralKeyWithdrawMethods] = string(encoded)
	}
	if slices.Contains(methods, adty_setting.ReferralWithdrawMethodUSDT) {
		if !minSet {
			return common.NewMessage("Set the minimum withdrawal before enabling USDT withdrawals")
		}
		rawNets, hasNetsOpt, err := readOpt(adty_setting.ReferralKeyWithdrawUSDTNetworks)
		if err != nil {
			return err
		}
		trimmedNets := strings.TrimSpace(rawNets)
		if !hasNetsOpt || trimmedNets == "" || strings.EqualFold(trimmedNets, "null") {
			return common.NewMessage("Select at least one USDT network")
		}
		var parsedNets []string
		if err := common.UnmarshalJsonStr(trimmedNets, &parsedNets); err != nil {
			return common.NewMessage("Invalid parameters")
		}
		nets, valid := adty_setting.NormalizeReferralWithdrawUSDTNetworks(parsedNets)
		if !valid || len(nets) == 0 {
			return common.NewMessage("Select at least one USDT network")
		}
	}
	if slices.Contains(methods, adty_setting.ReferralWithdrawMethodAlipay) {
		rateSet := writeRate
		if !rateSet {
			rawRateOpt, ok, err := readOpt(adty_setting.ReferralKeyWithdrawCNYRate)
			if err != nil {
				return err
			}
			if ok {
				if parsedRate, parseErr := decimal.NewFromString(strings.TrimSpace(rawRateOpt)); parseErr == nil && parsedRate.IsPositive() {
					rateSet = true
				}
			}
		}
		if !minSet || !rateSet {
			return common.NewMessage("Set the minimum withdrawal and CNY exchange rate before enabling Alipay withdrawals")
		}
	}
	return nil
}

// refreshReferralGateOptions 把库里的默认比例和开关写回本进程，避免别的进程刚改过、这里还是旧值。
func refreshReferralGateOptions() error {
	values := map[string]string{}
	for _, key := range []string{"adty_referral_setting.default_rate", "adty_referral_setting.enabled"} {
		value, ok, err := model.ReadOptionFromDB(key)
		if err != nil {
			return err
		}
		if ok {
			values[key] = value
		}
	}
	return model.ApplyOptionValues(values)
}
