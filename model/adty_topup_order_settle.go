package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// CompleteAdtyTopUpTx 在调用方的事务里给单表 payment_orders 订单入账。
// R-41 #1：已过期订单（status=expired 或 pending 但已过 expire_at）不再允许非人工回调/查单自动入账，
// 仅保留人工对账审核入口（Source=manual）由管理员核验后手动补单。
// Source=manual 时跳过金额核对，按下单时的面额加赠入账（任务 3.5）。
func CompleteAdtyTopUpTx(tx *gorm.DB, tradeNo string, facts AdtyPaymentFacts) (alreadyDone bool, credited int, order *PaymentOrder, err error) {
	// R4-006 / R6-P1-01: Pre-read site_id, business, provider, channel_id unlocked and lock
	// [AdtySiteTier FOR SHARE (for owner margin)] -> AdtySite -> AdtyEpayChannel BEFORE
	// PaymentOrder -> User to preserve canonical Lock Order #1/#2 without AB-BA deadlocks.
	var peekOrder struct {
		SiteId    int
		Business  string
		Provider  string
		ChannelId int
	}
	if err = tx.Model(&PaymentOrder{}).Select("site_id", "business", "provider", "channel_id").Where("trade_no = ?", tradeNo).Limit(1).Scan(&peekOrder).Error; err != nil {
		return false, 0, nil, err
	}
	if peekOrder.SiteId > 0 && peekOrder.Business == AdtyBusinessOwnerMarginTopup {
		if _, tierErr := LockReadyAdtySiteTiersForShareTx(tx); tierErr != nil {
			return false, 0, nil, tierErr
		}
	}
	var lockedSite AdtySite
	lockedSiteID := 0
	if peekOrder.SiteId > 0 {
		res := lockForUpdate(tx).Where("id = ?", peekOrder.SiteId).Limit(1).Find(&lockedSite)
		if res.Error != nil {
			return false, 0, nil, res.Error
		}
		if res.RowsAffected > 0 {
			lockedSiteID = lockedSite.Id
		}
	}
	lockedChannel, err := lockTopupChannelTx(tx, peekOrder.Provider, peekOrder.ChannelId)
	if err != nil {
		return false, 0, nil, err
	}
	order, err = lockPaymentOrderTx(tx, tradeNo)
	if err != nil {
		return false, 0, nil, err
	}
	if !IsAdtyPaymentProvider(order.Provider) || order.Provider != facts.Provider {
		return false, 0, nil, ErrPaymentMethodMismatch
	}
	priorStatus := order.Status
	switch order.Status {
	case common.TopUpStatusSuccess:
		if facts.ActorRole > 0 || facts.DenyAdminTarget {
			if order.TeamId > 0 {
				hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
				if err != nil {
					return false, 0, nil, err
				}
				if hasTeamTable {
					var team AdtyTeam
					if err := lockForUpdate(tx).Select("id").Where("id = ?", order.TeamId).Limit(1).Find(&team).Error; err != nil {
						return false, 0, nil, err
					}
				}
			}
			var targetUser User
			if err := lockForUpdate(tx).Select("id", "role").First(&targetUser, order.UserId).Error; err != nil {
				return false, 0, nil, err
			}
			if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && order.SiteId != 0 {
				return false, 0, nil, ErrUserQuotaPermission
			}
			if facts.Source == AdtyPaymentSourceManual && facts.OperatorId > 0 && facts.OperatorId == targetUser.Id {
				return false, 0, nil, ErrUserQuotaPermission
			}
			if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && facts.ActorRole <= targetUser.Role {
				return false, 0, nil, ErrUserQuotaPermission
			}
			if facts.DenyAdminTarget && targetUser.Role >= common.RoleAdminUser {
				return false, 0, nil, ErrAdminTargetSessionRequired
			}
		}
		if adtyPaymentReplayDiffers(order, facts) {
			return false, 0, order, ErrAdtyDuplicatePayment
		}
		// If a BEpusdt order was first credited via active query (PaidTxHash == "") and
		// now receives a matching verified callback with a non-empty TxHash, persist the
		// TxHash so any subsequent callback with a different TxHash is caught as duplicate.
		if facts.Source != AdtyPaymentSourceManual && strings.TrimSpace(order.PaidTxHash) == "" {
			if incomingHash := strings.TrimSpace(facts.TxHash); incomingHash != "" {
				if err := tx.Model(&PaymentOrder{}).Where("id = ?", order.Id).Update("paid_tx_hash", incomingHash).Error; err != nil {
					return false, 0, nil, err
				}
				order.PaidTxHash = incomingHash
			}
		}
		err = appendAdtyPaymentEventTx(tx, order, facts.Source, "replayed", facts.OperatorId)
		return true, 0, order, err
	case common.TopUpStatusPending, common.TopUpStatusExpired, common.TopUpStatusFailed, TopUpStatusCanceled:
	case TopUpStatusReplaced:
		if !facts.AllowReplaced {
			return false, 0, nil, ErrTopUpStatusInvalid
		}
	default:
		return false, 0, nil, ErrTopUpStatusInvalid
	}
	now := common.GetTimestamp()
	// R7-P1-05: Never credit an order (even via manual completion) while an undismissed
	// external reversal or terminal never_credited/refunded orphan event exists.
	if hasOrphan, tblErr := AdtyTableExists(tx, &PaymentOrphanEvent{}); tblErr != nil {
		return false, 0, nil, tblErr
	} else if hasOrphan {
		var reversals int64
		if err := tx.Model(&PaymentOrphanEvent{}).
			Where("provider = ? AND reference_id = ? AND status <> ? AND (event_id LIKE ? OR status IN ?)",
				order.Provider, tradeNo, PaymentOrphanStatusDismissed, "reversal:%",
				[]string{PaymentOrphanStatusNeverCredited, PaymentOrphanStatusRefunded}).
			Count(&reversals).Error; err != nil {
			return false, 0, nil, err
		}
		if reversals > 0 {
			if facts.Source == AdtyPaymentSourceManual {
				return false, 0, nil, ErrTopUpStatusInvalid
			}
			return false, 0, nil, ErrPaymentOrphanNotCredit
		}
	}
	if facts.Source != AdtyPaymentSourceManual {
		if order.Status == common.TopUpStatusExpired || PaymentOrderIsExpired(order, now) {
			return false, 0, nil, ErrTopUpStatusInvalid
		}
		if err := checkAdtyPaymentFacts(order, facts); err != nil {
			return false, 0, nil, err
		}
		if order.Provider == PaymentProviderAdtyEpay {
			if lockedChannel == nil || lockedChannel.Id != order.ChannelId {
				return false, 0, nil, gorm.ErrRecordNotFound
			}
			if lockedChannel.Status == AdtyEpayStatusRevoked {
				return false, 0, nil, ErrAdtyEpayChannelRevoked
			}
		}
	}
	if order.CreditQuota <= 0 || order.CreditQuota > int64(common.MaxWalletQuota) {
		return false, 0, nil, ErrInvalidTopUpQuota
	}
	credited = int(order.CreditQuota)
	if order.TeamId > 0 {
		if order.BonusUSD.IsPositive() || !order.BonusRate.IsZero() || int64(credited) != order.FaceQuota() {
			return false, 0, nil, errors.New("team top-up cannot include a gift")
		}
		if AdtyCreditTeamTopUpTx == nil {
			return false, 0, nil, errors.New("team top-up credit is not configured")
		}
	}
	// Canonical lock order: AdtySite -> PaymentOrder -> User.
	// AdtySite was already locked upfront when order.SiteId > 0.
	if order.IsOwnerMargin() {
		if !order.ValidOwnerMarginCredit() || order.SiteId <= 0 || order.SiteOwnerUserId != order.UserId {
			return false, 0, nil, ErrInvalidTopUpQuota
		}
		if AdtyCreditOwnerMarginTopUpTx == nil {
			return false, 0, nil, errors.New("owner margin top-up credit is not configured")
		}
		site := lockedSite
		if lockedSiteID != order.SiteId {
			if err := lockForUpdate(tx).First(&site, order.SiteId).Error; err != nil {
				return false, 0, nil, err
			}
		}
		if site.Status == AdtySiteStatusClosed || site.OwnerUserId != order.SiteOwnerUserId {
			return false, 0, nil, ErrAdtyOwnerTopupReview
		}
	}
	// Serialize personal-customer crediting on the user row before mutating Status so concurrent
	// first-payment eligibility checks (e.g. site invite binding) never observe uncommitted status.
	var user User
	if order.TeamId == 0 {
		if err := lockForUpdate(tx).First(&user, order.UserId).Error; err != nil {
			return false, 0, nil, err
		}
	}
	if facts.ActorRole > 0 || facts.DenyAdminTarget {
		targetUser := user
		if order.TeamId > 0 {
			if err := tx.Select("id", "role").First(&targetUser, order.UserId).Error; err != nil {
				return false, 0, nil, err
			}
		}
		if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && order.SiteId != 0 {
			return false, 0, nil, ErrUserQuotaPermission
		}
		if facts.Source == AdtyPaymentSourceManual && facts.OperatorId > 0 && facts.OperatorId == targetUser.Id {
			return false, 0, nil, ErrUserQuotaPermission
		}
		if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && facts.ActorRole <= targetUser.Role {
			return false, 0, nil, ErrUserQuotaPermission
		}
		if facts.DenyAdminTarget && targetUser.Role >= common.RoleAdminUser {
			return false, 0, nil, ErrAdminTargetSessionRequired
		}
	}
	paidAmount := facts.PaidAmount
	paidCurrency := facts.PaidCurrency
	if facts.Source == AdtyPaymentSourceManual && !paidAmount.IsPositive() {
		paidAmount = order.PayAmount
		if strings.TrimSpace(paidCurrency) == "" {
			paidCurrency = order.PayCurrency
		}
	}
	updates := map[string]any{
		"status":        common.TopUpStatusSuccess,
		"complete_time": now,
		"paid_amount":   paidAmount,
		"paid_currency": paidCurrency,
		"paid_tx_hash":  strings.TrimSpace(facts.TxHash),
		"paid_source":   facts.Source,
	}
	backfillAddress := ""
	if strings.TrimSpace(order.PayAddress) == "" && strings.TrimSpace(facts.PayAddress) != "" {
		backfillAddress = strings.TrimSpace(facts.PayAddress)
		updates["pay_address"] = backfillAddress
	}
	backfillGatewayTradeID := ""
	if strings.TrimSpace(order.GatewayTradeId) == "" && strings.TrimSpace(facts.GatewayTradeId) != "" {
		backfillGatewayTradeID = strings.TrimSpace(facts.GatewayTradeId)
		updates["gateway_trade_id"] = backfillGatewayTradeID
	}
	if err := tx.Model(&PaymentOrder{}).Where("id = ?", order.Id).Updates(updates).Error; err != nil {
		return false, 0, nil, err
	}
	if lockedChannel != nil && AdtyEpayOrderMatchesChannelIdentity(order, lockedChannel) && lockedChannel.UnpaidStreak != 0 {
		if err := tx.Model(lockedChannel).Update("unpaid_streak", 0).Error; err != nil {
			return false, 0, nil, err
		}
	}
	order.Status = common.TopUpStatusSuccess
	order.CompleteTime = now
	order.PaidAmount = paidAmount
	order.PaidCurrency = paidCurrency
	order.PaidTxHash = strings.TrimSpace(facts.TxHash)
	order.PaidSource = facts.Source
	if backfillAddress != "" {
		order.PayAddress = backfillAddress
	}
	if backfillGatewayTradeID != "" {
		order.GatewayTradeId = backfillGatewayTradeID
	}
	// 不在事务里调 ValidateTopUpQuotaCapacity：它读全局 DB，看不到事务里的改动。
	if order.TeamId > 0 {
		order.TeamPaymentEffectiveAt = now
		if facts.PaidTimeVerified && facts.PaidAt > 0 && facts.PaidAt <= now {
			order.TeamPaymentEffectiveAt = facts.PaidAt
		}
		if err := AdtyCreditTeamTopUpTx(tx, order, order.FaceQuota()); err != nil {
			return false, 0, nil, err
		}
		err = appendAdtyPaymentEventTx(tx, order, facts.Source, "credited", facts.OperatorId)
		return false, credited, order, err
	}
	if order.IsOwnerMargin() {
		if err := AdtyCreditOwnerMarginTopUpTx(tx, order); err != nil {
			return false, 0, nil, err
		}
		err = appendAdtyPaymentEventTx(tx, order, facts.Source, "credited", facts.OperatorId)
		return false, credited, order, err
	}
	before, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		return false, 0, nil, err
	}
	faceQuota := order.FaceQuota()
	bonusQuota := int64(credited) - faceQuota
	if bonusQuota < 0 {
		bonusQuota = 0
		faceQuota = int64(credited)
	}
	if AdtyPrepareTopUpGiftOnCreditTx != nil {
		granted, prepErr := AdtyPrepareTopUpGiftOnCreditTx(tx, order, priorStatus, facts)
		if prepErr != nil {
			return false, 0, nil, prepErr
		}
		if granted < 0 {
			granted = 0
		}
		if granted < bonusQuota {
			bonusQuota = granted
			credited = int(faceQuota + bonusQuota)
		}
	}
	if err := creditTopUpQuota(tx, order.UserId, credited, nil); err != nil {
		return false, 0, nil, err
	}
	batchSiteID := order.SiteId
	if batchSiteID > 0 && lockedSiteID == order.SiteId && lockedSite.Status == AdtySiteStatusClosed {
		// R10-020: A late customer top-up settled after subsite close belongs to
		// the customer's migrated main-site wallet (site_id = 0), never the closed site.
		batchSiteID = 0
	}
	if err := CreateAdtyFundBatchesWithSiteTx(tx, order.UserId, AdtyFundBatchSiteID(batchSiteID), tradeNo, faceQuota, bonusQuota); err != nil {
		return false, 0, nil, err
	}
	key := "topup:" + common.Sha1([]byte(tradeNo))
	if err := InsertAdtyLedgerTx(tx, &AdtyBalanceLedger{
		UserId: order.UserId, DeltaQuota: int64(credited), BalanceBefore: int64(before), BalanceAfter: int64(before) + int64(credited),
		Type: AdtyLedgerTypeTopUp, RefType: "topup", RefId: tradeNo, IdempotencyKey: &key,
	}); err != nil {
		return false, 0, nil, err
	}
	if AdtyAfterTopUpCreditedTx != nil {
		if err := AdtyAfterTopUpCreditedTx(tx, order); err != nil {
			return false, 0, nil, err
		}
	}
	err = appendAdtyPaymentEventTx(tx, order, facts.Source, "credited", facts.OperatorId)
	return false, credited, order, err
}

// adtyPaymentVoucherDiffers is true when a completed order is notified again
// with a different payment voucher. An empty incoming hash is a replay of the
// same notice, not a second payment.
func adtyPaymentVoucherDiffers(order *PaymentOrder, facts AdtyPaymentFacts) bool {
	incoming := strings.TrimSpace(facts.TxHash)
	stored := strings.TrimSpace(order.PaidTxHash)
	return incoming != "" && stored != "" && !strings.EqualFold(incoming, stored)
}

// adtyPaymentReplayDiffers verifies that a replay notification for an already
// completed order matches all stored payment facts (R8-P1-03). Manual completions
// keep voucher-only comparison; non-manual callbacks/queries verify gateway trade
// ID, paid amount, and (for BEpusdt) fiat amount, method, deposit address, and
// callback tx hash so altered or conflicting replays route to duplicate_payment review.
func adtyPaymentReplayDiffers(order *PaymentOrder, facts AdtyPaymentFacts) bool {
	if adtyPaymentVoucherDiffers(order, facts) {
		return true
	}
	if facts.Source == AdtyPaymentSourceManual {
		return false
	}
	if err := checkAdtyPaymentFacts(order, facts); err != nil {
		return true
	}
	if order.PaidAmount.IsPositive() && !facts.PaidAmount.Equal(order.PaidAmount) {
		return true
	}
	return false
}

// AdtyPaymentFactsMatchCreditedOrder requires a known voucher and exact booked
// payment facts before an operator can close a previously rejected callback.
func AdtyPaymentFactsMatchCreditedOrder(order *PaymentOrder, facts AdtyPaymentFacts) bool {
	if order == nil || order.Status != common.TopUpStatusSuccess || facts.Source == AdtyPaymentSourceManual ||
		facts.Provider != order.Provider || strings.TrimSpace(order.PaidTxHash) == "" || strings.TrimSpace(facts.TxHash) == "" ||
		!strings.EqualFold(strings.TrimSpace(facts.Method), strings.TrimSpace(order.Method)) ||
		!strings.EqualFold(strings.TrimSpace(facts.PaidCurrency), strings.TrimSpace(order.PaidCurrency)) {
		return false
	}
	return !adtyPaymentReplayDiffers(order, facts)
}

func recordDuplicatePaymentReview(tradeNo string, facts AdtyPaymentFacts, cause error) error {
	if DB == nil {
		return nil
	}
	sessionID := strings.TrimSpace(facts.TxHash)
	if sessionID == "" {
		sessionID = strings.TrimSpace(facts.GatewayTradeId)
	}
	if err := RecordPaymentOrphanEvent(&PaymentOrphanEvent{
		Provider:    facts.Provider,
		EventType:   "duplicate_payment",
		ReferenceID: tradeNo,
		SessionID:   sessionID,
		Reason:      "a completed order received a different payment voucher",
		Error:       cause.Error(),
		Payload:     facts.Payload,
	}); err != nil {
		common.SysError(common.LogText("record duplicate payment review failed trade_no=%s: %s", tradeNo, err.Error()))
		return err
	}
	return nil
}

// AdtyBEpusdtAddressMatches compares a BEpusdt deposit address against the
// order's frozen address using chain-appropriate case sensitivity:
// EVM chains are case-insensitive hex, while TRC20 (Base58Check) and unknown
// chains require exact case-sensitive comparison.
func AdtyBEpusdtAddressMatches(method, got, want string) bool {
	got = strings.TrimSpace(got)
	want = strings.TrimSpace(want)
	if got == "" || want == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "usdt.erc20", "usdt.bep20", "usdt.polygon", "usdt.xlayer":
		return strings.EqualFold(got, want)
	default:
		return got == want
	}
}

// checkAdtyPaymentFacts 核对回调或补查的金额：USDT 要求法币金额等于面额 × 分组充值倍率、
// 实付不少于应付、收款地址和 trade_id 与下单时一致；易支付要求人民币金额分毫不差且通道单号非空一致。
func checkAdtyPaymentFacts(order *PaymentOrder, facts AdtyPaymentFacts) error {
	switch order.Provider {
	case PaymentProviderAdtyBEpusdt:
		if method := strings.TrimSpace(facts.Method); method != "" && !strings.EqualFold(method, strings.TrimSpace(order.Method)) {
			return fmt.Errorf("%w: trade_type %s != %s", ErrPaymentMethodMismatch, method, order.Method)
		}
		ratio := order.TopupGroupRatio
		if !ratio.IsPositive() {
			ratio = decimal.NewFromInt(1)
		}
		expectedFiat := order.FaceUSD.Mul(ratio).Round(2)
		if !facts.FiatAmount.Equal(expectedFiat) {
			return fmt.Errorf("%w: fiat %s != %s", ErrPaymentAmountMismatch, facts.FiatAmount, expectedFiat)
		}
		if facts.PaidAmount.LessThan(order.PayAmount) {
			return fmt.Errorf("%w: paid %s < %s", ErrPaymentAmountMismatch, facts.PaidAmount, order.PayAmount)
		}
		if expectedFiat.IsPositive() && facts.PaidAmount.LessThan(expectedFiat) {
			return fmt.Errorf("%w: paid %s < expected fiat %s", ErrPaymentAmountMismatch, facts.PaidAmount, expectedFiat)
		}
		payAddress := strings.TrimSpace(facts.PayAddress)
		if payAddress == "" {
			return fmt.Errorf("%w: missing address", ErrPaymentMethodMismatch)
		}
		if order.PayAddress != "" && !AdtyBEpusdtAddressMatches(order.Method, payAddress, order.PayAddress) {
			return fmt.Errorf("%w: address", ErrPaymentAmountMismatch)
		}
		gatewayTradeID := strings.TrimSpace(facts.GatewayTradeId)
		if gatewayTradeID == "" {
			return fmt.Errorf("%w: missing trade id", ErrPaymentMethodMismatch)
		}
		if order.GatewayTradeId != "" && gatewayTradeID != strings.TrimSpace(order.GatewayTradeId) {
			return fmt.Errorf("%w: trade id", ErrPaymentAmountMismatch)
		}
		if facts.Source == AdtyPaymentSourceCallback && strings.TrimSpace(facts.TxHash) == "" {
			return fmt.Errorf("%w: missing tx hash", ErrPaymentMethodMismatch)
		}
	case PaymentProviderAdtyEpay:
		gatewayTradeID := strings.TrimSpace(facts.GatewayTradeId)
		if gatewayTradeID == "" {
			return fmt.Errorf("%w: missing gateway trade id", ErrPaymentMethodMismatch)
		}
		if strings.TrimSpace(order.GatewayTradeId) != "" && strings.TrimSpace(order.GatewayTradeId) != gatewayTradeID {
			return fmt.Errorf("%w: gateway trade id mismatch", ErrPaymentMethodMismatch)
		}
		if !facts.PaidAmount.Equal(order.PayAmount) {
			return fmt.Errorf("%w: paid %s != %s", ErrPaymentAmountMismatch, facts.PaidAmount, order.PayAmount)
		}
	default:
		return ErrPaymentMethodMismatch
	}
	return nil
}

// CompleteAdtyTopUp 包一层事务入账，提交后同步额度缓存、写充值日志。
func CompleteAdtyTopUp(tradeNo string, facts AdtyPaymentFacts, callerIp string) (alreadyDone bool, err error) {
	var credited int
	var order *PaymentOrder
	err = DB.Transaction(func(tx *gorm.DB) error {
		lockedOrphans, _, lockErr := LockOrderPaymentOrphansForCreditTx(tx, tradeNo, facts.Provider, nil)
		if lockErr != nil {
			return lockErr
		}
		var txErr error
		alreadyDone, credited, order, txErr = CompleteAdtyTopUpTx(tx, tradeNo, facts)
		if txErr != nil {
			return txErr
		}
		if alreadyDone || len(lockedOrphans) == 0 {
			return nil
		}
		orphanIDs := make([]int64, 0, len(lockedOrphans))
		for _, row := range lockedOrphans {
			if PaymentOrphanAutoClosesOnVerifiedCredit(row) {
				orphanIDs = append(orphanIDs, row.ID)
			}
		}
		if len(orphanIDs) == 0 {
			return nil
		}
		now := common.GetTimestamp()
		return tx.Model(&PaymentOrphanEvent{}).
			Where("id IN ? AND status = ?", orphanIDs, PaymentOrphanStatusPendingReview).
			Updates(map[string]any{
				"status":          PaymentOrphanStatusCredited,
				"resolution":      PaymentOrphanStatusCredited,
				"resolution_note": "payment credited by verified callback",
				"resolved_at":     now,
				"update_time":     now,
			}).Error
	})
	if errors.Is(err, ErrAdtyDuplicatePayment) {
		recordAdtyRejectedPayment(tradeNo, facts)
		if reviewErr := recordDuplicatePaymentReview(tradeNo, facts, err); reviewErr != nil {
			return false, reviewErr
		}
		return false, err
	}
	if err != nil {
		recordAdtyRejectedPayment(tradeNo, facts)
		return false, err
	}
	if alreadyDone {
		return true, nil
	}
	finishAdtyTopUpCredit(order, credited, callerIp)
	return false, nil
}

// FinishAdtyTopUpCredit 是入账提交以后的收尾：同步缓存、写日志、通知钩子。补单在自己的事务里入账后也调它。
func FinishAdtyTopUpCredit(order *PaymentOrder, credited int, callerIp string) {
	finishAdtyTopUpCredit(order, credited, callerIp)
}

func finishAdtyTopUpCredit(order *PaymentOrder, credited int, callerIp string) {
	syncCreditUserQuotaCache(order.UserId, credited, common.LogText("adty topup"))
	common.SysLog(common.LogText("adty top-up credited trade_no=%s user_id=%d quota=%d", order.TradeNo, order.UserId, credited))
	// The log's generated trace ID is not a payment reference. Capture the
	// credited customer's order here, before the log is written to LOG_DB.
	other := NewLogOther()
	other.MergeAdmin(map[string]any{
		"site_id":  order.SiteId,
		"business": order.Business,
	})
	if !order.IsOwnerBusiness() && order.TradeNo != "" && (!order.IsTeamTopup() || order.TeamId > 0) {
		other.SetPublic("topup_order", map[string]any{"trade_no": order.TradeNo, "team_id": order.TeamId})
	}
	recordTopupLog(order.UserId, adtyTopUpCreditedMessage(order, credited), callerIp, order.Method, order.Provider, other)
	if AdtyAfterTopUpCompleted != nil {
		AdtyAfterTopUpCompleted(order)
	}
	if AdtyAfterTopUpCreditCommitted != nil {
		AdtyAfterTopUpCreditCommitted(order, credited)
	}
}

// adtyTopUpCreditedMessage 是用户看到的入账说明，里面的数字必须等于实际到账。
// DEC-027 / NEW-P2-07: Epay CNY 实付金额与隐含汇率不得写入面向客户/站长的日志。
func adtyTopUpCreditedMessage(order *PaymentOrder, credited int) *common.Message {
	bonusQuota := int64(credited) - order.FaceQuota()
	if bonusQuota < 0 {
		bonusQuota = 0
	}
	bonusUSD := order.BonusUSD
	if int64(credited) < order.CreditQuota {
		bonusUSD = decimal.NewFromInt(bonusQuota).Div(common.QuotaPerUnitDecimal())
	}
	paidCurrency := strings.TrimSpace(order.PaidCurrency)
	if paidCurrency == "" {
		paidCurrency = strings.TrimSpace(order.PayCurrency)
	}
	if strings.EqualFold(paidCurrency, "CNY") || order.Provider == PaymentProviderAdtyEpay {
		return common.NewMessage("Top-up credited: {{face}} plus {{bonus}} bonus ({{quota}} credited in total)", map[string]any{
			"face":  "$" + order.FaceUSD.StringFixed(2),
			"bonus": "$" + bonusUSD.StringFixed(2),
			"quota": logger.FormatQuota(credited),
		})
	}
	return common.NewMessage("Top-up credited: {{face}} plus {{bonus}} bonus ({{quota}} credited in total), paid {{paid}} {{currency}}", map[string]any{
		"face":     "$" + order.FaceUSD.StringFixed(2),
		"bonus":    "$" + bonusUSD.StringFixed(2),
		"paid":     order.PaidAmount.String(),
		"currency": order.PaidCurrency,
		"quota":    logger.FormatQuota(credited),
	})
}

// Order transitions acquire the channel before the payment row, as credit does.
func lockTopupChannelTx(tx *gorm.DB, provider string, channelID int) (*AdtyEpayChannel, error) {
	if provider != PaymentProviderAdtyEpay || channelID <= 0 {
		return nil, nil
	}
	hasTable, err := AdtyTableExists(tx, &AdtyEpayChannel{})
	if err != nil || !hasTable {
		return nil, err
	}
	var channel AdtyEpayChannel
	res := AdtyLockForUpdate(tx).Where("id = ?", channelID).Limit(1).Find(&channel)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &channel, nil
}

// The hook updates channel health inside the transition and returns a post-commit notification.
var AdtyRecordUnpaidTx func(*gorm.DB, *PaymentOrder, *AdtyEpayChannel) (func(), error)

// CancelAdtyTopUp 取消本人的 pending 订单。
func CancelAdtyTopUp(tradeNo string, userId int) (*PaymentOrder, error) {
	return CancelAdtyTopUpAfterLock(tradeNo, userId, nil)
}

func transitionPendingAdtyTopUpWithConfirm(tradeNo string, userId int, targetStatus string, confirm func(*PaymentOrder) error) (*PaymentOrder, error) {
	var snapshot PaymentOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTopUpNotFound
		}
		return nil, err
	}
	if snapshot.UserId != userId {
		return nil, ErrTopUpNotFound
	}
	if snapshot.Status != common.TopUpStatusPending {
		return nil, ErrAdtyTopUpNotCancel
	}
	for attempt := 0; attempt < 2; attempt++ {
		if confirm != nil {
			if err := confirm(&snapshot); err != nil {
				return nil, err
			}
		}
		var order *PaymentOrder
		var retrySnapshot *PaymentOrder
		var notify func()
		err := DB.Transaction(func(tx *gorm.DB) error {
			channel, err := lockTopupChannelTx(tx, snapshot.Provider, snapshot.ChannelId)
			if err != nil {
				return err
			}
			locked, err := lockPaymentOrderTx(tx, tradeNo)
			if err != nil {
				return err
			}
			if locked.UserId != userId {
				return ErrTopUpNotFound
			}
			if locked.Status != common.TopUpStatusPending {
				return ErrAdtyTopUpNotCancel
			}
			// Re-verify gateway_trade_id under row lock so a concurrent order creation
			// that populated a remote BEpusdt trade ID after our unlocked snapshot cannot
			// skip remote cancellation.
			if confirm != nil && locked.GatewayTradeId != snapshot.GatewayTradeId {
				copied := *locked
				retrySnapshot = &copied
				return nil
			}
			order = locked
			if AdtyReleaseTopUpReserveTx != nil {
				if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
					return err
				}
			}
			if err := tx.Model(&PaymentOrder{}).Where("id = ? AND status = ?", locked.Id, common.TopUpStatusPending).Update("status", targetStatus).Error; err != nil {
				return err
			}
			order.Status = targetStatus
			if AdtyRecordUnpaidTx != nil && channel != nil && confirm != nil {
				notify, err = AdtyRecordUnpaidTx(tx, order, channel)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		if retrySnapshot != nil {
			snapshot = *retrySnapshot
			continue
		}
		if notify != nil {
			notify()
		}
		return order, nil
	}
	return nil, ErrAdtyTopUpNotCancel
}

// FailPendingAdtyTopUp atomically marks a pending payment order as failed
// and releases any site gift guarantee held on it (R1-003 / G.4).
func FailPendingAdtyTopUp(tradeNo, expectedPaymentProvider string) error {
	if strings.TrimSpace(tradeNo) == "" {
		return errors.New("payment order number not provided")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		locked, err := lockPaymentOrderTx(tx, tradeNo)
		if err != nil {
			return err
		}
		if expectedPaymentProvider != "" && locked.Provider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if locked.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}
		if AdtyReleaseTopUpReserveTx != nil {
			if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
				return err
			}
		}
		return tx.Model(&PaymentOrder{}).Where("id = ?", locked.Id).Update("status", common.TopUpStatusFailed).Error
	})
}

// CancelAdtyTopUpAfterLock 先校验待支付订单并在锁外询问支付商，随后短事务行锁 CAS 落终态。
func CancelAdtyTopUpAfterLock(tradeNo string, userId int, confirm func(*PaymentOrder) error) (*PaymentOrder, error) {
	return transitionPendingAdtyTopUpWithConfirm(tradeNo, userId, TopUpStatusCanceled, confirm)
}

// ExpiredAdtyTopUp 是被过期任务改成 expired 的订单（5.3 按通道计数要用）。
type ExpiredAdtyTopUp struct {
	TradeNo   string
	Provider  string
	ChannelId int
}

// ExpireAdtyTopUps 把到期的 pending 订单改成 expired，并在同一事务里释放赠金冻结。
func ExpireAdtyTopUps(now int64, limit int) ([]ExpiredAdtyTopUp, error) {
	expired, _, _, _, err := ExpireAdtyTopUpsAfter(now, 0, 0, limit)
	return expired, err
}

// ExpireAdtyTopUpsAfter scans expired pending orders using a (expire_at, id) keyset
// cursor so unconfirmable head-of-line orders never starve newer orders (R2-040).
func ExpireAdtyTopUpsAfter(now, cursorExpireAt, cursorID int64, limit int) ([]ExpiredAdtyTopUp, int, int64, int64, error) {
	if limit <= 0 {
		limit = 200
	}
	var candidates []struct {
		Provider  string
		ChannelId int
		Id        int64
		TradeNo   string
		ExpireAt  int64
	}
	q := DB.Model(&PaymentOrder{}).Select("id, trade_no, expire_at, provider, channel_id").
		Where("status = ? AND expire_at > 0 AND expire_at <= ?", common.TopUpStatusPending, now)
	if cursorExpireAt > 0 || cursorID > 0 {
		q = q.Where("(expire_at > ? OR (expire_at = ? AND id > ?))", cursorExpireAt, cursorExpireAt, cursorID)
	}
	err := q.Order("expire_at ASC, id ASC").Limit(limit).Scan(&candidates).Error
	if err != nil || len(candidates) == 0 {
		return nil, 0, cursorExpireAt, cursorID, err
	}
	last := candidates[len(candidates)-1]
	out := make([]ExpiredAdtyTopUp, 0, len(candidates))
	var firstErr error
	for _, candidate := range candidates {
		var expired *ExpiredAdtyTopUp
		var notify func()
		txErr := DB.Transaction(func(tx *gorm.DB) error {
			channel, err := lockTopupChannelTx(tx, candidate.Provider, candidate.ChannelId)
			if err != nil {
				return err
			}
			locked, err := lockPaymentOrderTx(tx, candidate.TradeNo)
			if err != nil {
				return err
			}
			if locked.Status != common.TopUpStatusPending || locked.ExpireAt <= 0 || locked.ExpireAt > now {
				return nil
			}
			if AdtyBeforeExpireReleaseTx != nil {
				allow, err := AdtyBeforeExpireReleaseTx(tx, locked, now)
				if err != nil {
					return err
				}
				if !allow {
					return nil
				}
			}
			if AdtyReleaseTopUpReserveTx != nil {
				if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
					return err
				}
			}
			if err := tx.Model(&PaymentOrder{}).Where("id = ?", locked.Id).Update("status", common.TopUpStatusExpired).Error; err != nil {
				return err
			}
			locked.Status = common.TopUpStatusExpired
			if AdtyRecordUnpaidTx != nil && channel != nil {
				notify, err = AdtyRecordUnpaidTx(tx, locked, channel)
				if err != nil {
					return err
				}
			}
			expired = &ExpiredAdtyTopUp{TradeNo: locked.TradeNo, Provider: locked.Provider, ChannelId: locked.ChannelId}
			return nil
		})
		if txErr != nil {
			common.SysError(common.LogText("expire adty topup failed trade_no=%s: %s", candidate.TradeNo, txErr.Error()))
			if firstErr == nil {
				firstErr = txErr
			}
			continue
		}
		if notify != nil {
			notify()
		}
		if expired != nil {
			out = append(out, *expired)
		}
	}
	return out, len(candidates), last.ExpireAt, last.Id, firstErr
}
