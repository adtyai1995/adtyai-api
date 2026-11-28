package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"strings"
)

// CompleteAdtyTopUpTx 在调用方的事务里给我们的订单入账（照上游 RechargeEpay 的写法）。
// R-41 #1：已过期订单（status=expired 或 pending 但已过 expire_at）不再允许非人工回调/查单自动入账，
// 仅保留人工对账审核入口（Source=manual）由管理员核验后手动补单。
// Source=manual 时跳过金额核对，按下单时的面额加赠入账（任务 3.5）。
func CompleteAdtyTopUpTx(tx *gorm.DB, tradeNo string, facts AdtyPaymentFacts) (alreadyDone bool, credited int, topUp *TopUp, ext *AdtyTopupOrder, err error) {
	// R4-006: Pre-read site_id unlocked and lock AdtySite BEFORE TopUp/AdtyTopupOrder/User
	// to preserve global canonical lock order:
	// AdtySite -> TopUp -> AdtyTopupOrder -> User -> earnings -> margin -> operating.
	var peekSite struct {
		SiteId int
	}
	if err = tx.Model(&AdtyTopupOrder{}).Select("site_id").Where("trade_no = ?", tradeNo).Limit(1).Scan(&peekSite).Error; err != nil {
		return false, 0, nil, nil, err
	}
	var lockedSite AdtySite
	lockedSiteID := 0
	if peekSite.SiteId > 0 {
		res := lockForUpdate(tx).Where("id = ?", peekSite.SiteId).Limit(1).Find(&lockedSite)
		if res.Error != nil {
			return false, 0, nil, nil, res.Error
		}
		if res.RowsAffected > 0 {
			lockedSiteID = lockedSite.Id
		}
	}
	topUp, ext, err = lockAdtyTopUpTx(tx, tradeNo)
	if err != nil {
		return false, 0, nil, nil, err
	}
	if !IsAdtyPaymentProvider(topUp.PaymentProvider) || topUp.PaymentProvider != facts.Provider || ext.Provider != facts.Provider {
		return false, 0, nil, nil, ErrPaymentMethodMismatch
	}
	priorStatus := topUp.Status
	switch topUp.Status {
	case common.TopUpStatusSuccess:
		if facts.ActorRole > 0 || facts.DenyAdminTarget {
			if ext.TeamId > 0 {
				hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
				if err != nil {
					return false, 0, nil, nil, err
				}
				if hasTeamTable {
					var team AdtyTeam
					if err := lockForUpdate(tx).Select("id").Where("id = ?", ext.TeamId).Limit(1).Find(&team).Error; err != nil {
						return false, 0, nil, nil, err
					}
				}
			}
			var targetUser User
			if err := lockForUpdate(tx).Select("id", "role").First(&targetUser, topUp.UserId).Error; err != nil {
				return false, 0, nil, nil, err
			}
			if facts.Source == AdtyPaymentSourceManual && facts.OperatorId > 0 && facts.OperatorId == targetUser.Id {
				return false, 0, nil, nil, ErrUserQuotaPermission
			}
			if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && facts.ActorRole <= targetUser.Role {
				return false, 0, nil, nil, ErrUserQuotaPermission
			}
			if facts.DenyAdminTarget && targetUser.Role >= common.RoleAdminUser {
				return false, 0, nil, nil, ErrAdminTargetSessionRequired
			}
		}
		if adtyPaymentVoucherDiffers(ext, facts) {
			return false, 0, topUp, ext, ErrAdtyDuplicatePayment
		}
		err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "replayed", facts.OperatorId)
		return true, 0, topUp, ext, err
	case common.TopUpStatusPending, common.TopUpStatusExpired, common.TopUpStatusFailed, TopUpStatusCanceled:
	case TopUpStatusReplaced:
		if !facts.AllowReplaced {
			return false, 0, nil, nil, ErrTopUpStatusInvalid
		}
	default:
		return false, 0, nil, nil, ErrTopUpStatusInvalid
	}
	now := common.GetTimestamp()
	if facts.Source != AdtyPaymentSourceManual {
		if topUp.Status == common.TopUpStatusExpired || AdtyTopupOrderIsExpired(ext, now) {
			return false, 0, nil, nil, ErrTopUpStatusInvalid
		}
		var reversals int64
		if err := tx.Model(&PaymentOrphanEvent{}).Where("provider = ? AND reference_id = ? AND status <> ? AND (event_id LIKE ? OR status IN ?)", ext.Provider, tradeNo, PaymentOrphanStatusDismissed, "reversal:%", []string{PaymentOrphanStatusNeverCredited, PaymentOrphanStatusRefunded}).Count(&reversals).Error; err != nil {
			return false, 0, nil, nil, err
		}
		if reversals > 0 {
			return false, 0, nil, nil, ErrPaymentOrphanNotCredit
		}
		if err := checkAdtyPaymentFacts(ext, facts); err != nil {
			return false, 0, nil, nil, err
		}
		if ext.Provider == PaymentProviderAdtyEpay {
			var channel AdtyEpayChannel
			if err := AdtyLockForUpdate(tx).First(&channel, ext.ChannelId).Error; err != nil {
				return false, 0, nil, nil, err
			}
			if channel.Status == AdtyEpayStatusRevoked {
				return false, 0, nil, nil, ErrAdtyEpayChannelRevoked
			}
		}
	}
	if ext.CreditQuota <= 0 || ext.CreditQuota > int64(common.MaxWalletQuota) {
		return false, 0, nil, nil, ErrInvalidTopUpQuota
	}
	credited = int(ext.CreditQuota)
	if ext.TeamId > 0 {
		if ext.BonusUSD.IsPositive() || !ext.BonusRate.IsZero() || int64(credited) != ext.FaceQuota() {
			return false, 0, nil, nil, errors.New("team top-up cannot include a gift")
		}
		if AdtyCreditTeamTopUpTx == nil {
			return false, 0, nil, nil, errors.New("team top-up credit is not configured")
		}
	}
	// Canonical lock order: AdtySite -> TopUp -> AdtyTopupOrder -> User.
	// AdtySite was already locked upfront when ext.SiteId > 0.
	if ext.IsOwnerSelfUse() {
		if !ext.ValidOwnerSelfUseCredit() || ext.SiteId <= 0 || ext.UserId != topUp.UserId || ext.SiteOwnerUserId != topUp.UserId {
			return false, 0, nil, nil, ErrInvalidTopUpQuota
		}
		site := lockedSite
		if lockedSiteID != ext.SiteId {
			if err := lockForUpdate(tx).First(&site, ext.SiteId).Error; err != nil {
				return false, 0, nil, nil, err
			}
		}
		if site.Status == AdtySiteStatusClosed || site.OwnerUserId != ext.SiteOwnerUserId {
			return false, 0, nil, nil, ErrAdtyOwnerTopupReview
		}
	}
	if ext.IsOwnerMargin() {
		if !ext.ValidOwnerMarginCredit() || ext.SiteId <= 0 || ext.UserId != topUp.UserId || ext.SiteOwnerUserId != topUp.UserId {
			return false, 0, nil, nil, ErrInvalidTopUpQuota
		}
		if AdtyCreditOwnerMarginTopUpTx == nil {
			return false, 0, nil, nil, errors.New("owner margin top-up credit is not configured")
		}
		site := lockedSite
		if lockedSiteID != ext.SiteId {
			if err := lockForUpdate(tx).First(&site, ext.SiteId).Error; err != nil {
				return false, 0, nil, nil, err
			}
		}
		if site.Status == AdtySiteStatusClosed || site.OwnerUserId != ext.SiteOwnerUserId {
			return false, 0, nil, nil, ErrAdtyOwnerTopupReview
		}
	}
	// Serialize personal-customer crediting on the user row before mutating TopUp.Status so concurrent
	// first-payment eligibility checks (e.g. site invite binding) never observe uncommitted status.
	var user User
	if ext.TeamId == 0 {
		if err := lockForUpdate(tx).First(&user, topUp.UserId).Error; err != nil {
			return false, 0, nil, nil, err
		}
	}
	if facts.ActorRole > 0 || facts.DenyAdminTarget {
		targetUser := user
		if ext.TeamId > 0 {
			if err := tx.Select("id", "role").First(&targetUser, topUp.UserId).Error; err != nil {
				return false, 0, nil, nil, err
			}
		}
		if facts.Source == AdtyPaymentSourceManual && facts.OperatorId > 0 && facts.OperatorId == targetUser.Id {
			return false, 0, nil, nil, ErrUserQuotaPermission
		}
		if facts.ActorRole > 0 && facts.ActorRole != common.RoleRootUser && facts.ActorRole <= targetUser.Role {
			return false, 0, nil, nil, ErrUserQuotaPermission
		}
		if facts.DenyAdminTarget && targetUser.Role >= common.RoleAdminUser {
			return false, 0, nil, nil, ErrAdminTargetSessionRequired
		}
	}
	if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]any{
		"status":        common.TopUpStatusSuccess,
		"complete_time": now,
	}).Error; err != nil {
		return false, 0, nil, nil, err
	}
	topUp.Status = common.TopUpStatusSuccess
	topUp.CompleteTime = now
	extUpdates := map[string]any{
		"paid_amount":   facts.PaidAmount,
		"paid_currency": facts.PaidCurrency,
		"paid_tx_hash":  strings.TrimSpace(facts.TxHash),
		"paid_source":   facts.Source,
	}
	backfillAddress := ""
	if strings.TrimSpace(ext.PayAddress) == "" && strings.TrimSpace(facts.PayAddress) != "" {
		backfillAddress = strings.TrimSpace(facts.PayAddress)
		extUpdates["pay_address"] = backfillAddress
	}
	backfillGatewayTradeID := ""
	if strings.TrimSpace(ext.GatewayTradeId) == "" && strings.TrimSpace(facts.GatewayTradeId) != "" {
		backfillGatewayTradeID = strings.TrimSpace(facts.GatewayTradeId)
		extUpdates["gateway_trade_id"] = backfillGatewayTradeID
	}
	if facts.Payload != "" {
		extUpdates["provider_payload"] = facts.Payload
	}
	if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Updates(extUpdates).Error; err != nil {
		return false, 0, nil, nil, err
	}
	ext.PaidAmount = facts.PaidAmount
	ext.PaidCurrency = facts.PaidCurrency
	ext.PaidTxHash = strings.TrimSpace(facts.TxHash)
	ext.PaidSource = facts.Source
	if backfillAddress != "" {
		ext.PayAddress = backfillAddress
	}
	if backfillGatewayTradeID != "" {
		ext.GatewayTradeId = backfillGatewayTradeID
	}
	// 不在事务里调 ValidateTopUpQuotaCapacity：它读全局 DB，看不到事务里的改动。
	if ext.TeamId > 0 {
		ext.TeamPaymentEffectiveAt = now
		if facts.PaidTimeVerified && facts.PaidAt > 0 && facts.PaidAt <= now {
			ext.TeamPaymentEffectiveAt = facts.PaidAt
		}
		if err := AdtyCreditTeamTopUpTx(tx, topUp, ext, ext.FaceQuota()); err != nil {
			return false, 0, nil, nil, err
		}
		err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "credited", facts.OperatorId)
		return false, credited, topUp, ext, err
	}
	if ext.IsOwnerMargin() {
		if err := AdtyCreditOwnerMarginTopUpTx(tx, topUp, ext); err != nil {
			return false, 0, nil, nil, err
		}
		err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "credited", facts.OperatorId)
		return false, credited, topUp, ext, err
	}
	before, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		return false, 0, nil, nil, err
	}
	faceQuota := ext.FaceQuota()
	bonusQuota := int64(credited) - faceQuota
	if bonusQuota < 0 {
		bonusQuota = 0
		faceQuota = int64(credited)
	}
	if AdtyPrepareTopUpGiftOnCreditTx != nil {
		granted, prepErr := AdtyPrepareTopUpGiftOnCreditTx(tx, ext, priorStatus, facts)
		if prepErr != nil {
			return false, 0, nil, nil, prepErr
		}
		if granted < 0 {
			granted = 0
		}
		if granted < bonusQuota {
			bonusQuota = granted
			credited = int(faceQuota + bonusQuota)
		}
	}
	if err := creditTopUpQuota(tx, topUp.UserId, credited, nil); err != nil {
		return false, 0, nil, nil, err
	}
	batchSiteID := ext.SiteId
	if batchSiteID > 0 && lockedSiteID == ext.SiteId && lockedSite.Status == AdtySiteStatusClosed {
		// R10-020: A late customer top-up settled after subsite close belongs to
		// the customer's migrated main-site wallet (site_id = 0), never the closed site.
		batchSiteID = 0
	}
	if err := CreateAdtyFundBatchesWithSiteTx(tx, topUp.UserId, AdtyFundBatchSiteID(batchSiteID), tradeNo, faceQuota, bonusQuota); err != nil {
		return false, 0, nil, nil, err
	}
	key := "topup:" + common.Sha1([]byte(tradeNo))
	if err := InsertAdtyLedgerTx(tx, &AdtyBalanceLedger{
		UserId: topUp.UserId, DeltaQuota: int64(credited), BalanceBefore: int64(before), BalanceAfter: int64(before) + int64(credited),
		Type: AdtyLedgerTypeTopUp, RefType: "topup", RefId: tradeNo, IdempotencyKey: &key,
	}); err != nil {
		return false, 0, nil, nil, err
	}
	if AdtyAfterTopUpCreditedTx != nil {
		if err := AdtyAfterTopUpCreditedTx(tx, topUp, ext); err != nil {
			return false, 0, nil, nil, err
		}
	}
	err = appendAdtyPaymentEventTx(tx, ext, facts.Source, "credited", facts.OperatorId)
	return false, credited, topUp, ext, err
}

// adtyPaymentVoucherDiffers is true when a completed order is notified again
// with a different payment voucher. An empty incoming hash is a replay of the
// same notice, not a second payment.
func adtyPaymentVoucherDiffers(ext *AdtyTopupOrder, facts AdtyPaymentFacts) bool {
	incoming := strings.TrimSpace(facts.TxHash)
	stored := strings.TrimSpace(ext.PaidTxHash)
	return incoming != "" && stored != "" && !strings.EqualFold(incoming, stored)
}

func recordDuplicatePaymentReview(tradeNo string, facts AdtyPaymentFacts, cause error) error {
	if DB == nil {
		return nil
	}
	if err := RecordPaymentOrphanEvent(&PaymentOrphanEvent{
		Provider:    facts.Provider,
		EventType:   "duplicate_payment",
		ReferenceID: tradeNo,
		SessionID:   strings.TrimSpace(facts.TxHash),
		Reason:      "a completed order received a different payment voucher",
		Error:       cause.Error(),
		Payload:     facts.Payload,
	}); err != nil {
		common.SysError(common.LogText("record duplicate payment review failed trade_no=%s: %s", tradeNo, err.Error()))
		return err
	}
	return nil
}

// checkAdtyPaymentFacts 核对回调或补查的金额：USDT 要求法币金额等于面额 × 分组充值倍率、
// 实付不少于应付、收款地址和 trade_id 与下单时一致；易支付要求人民币金额分毫不差且通道单号非空一致。
func checkAdtyPaymentFacts(ext *AdtyTopupOrder, facts AdtyPaymentFacts) error {
	switch ext.Provider {
	case PaymentProviderAdtyBEpusdt:
		ratio := ext.TopupGroupRatio
		if !ratio.IsPositive() {
			ratio = decimal.NewFromInt(1)
		}
		expectedFiat := ext.FaceUSD.Mul(ratio).Round(2)
		if !facts.FiatAmount.Equal(expectedFiat) {
			return fmt.Errorf("%w: fiat %s != %s", ErrPaymentAmountMismatch, facts.FiatAmount, expectedFiat)
		}
		if facts.PaidAmount.LessThan(ext.PayAmount) {
			return fmt.Errorf("%w: paid %s < %s", ErrPaymentAmountMismatch, facts.PaidAmount, ext.PayAmount)
		}
		payAddress := strings.TrimSpace(facts.PayAddress)
		if payAddress == "" {
			return fmt.Errorf("%w: missing address", ErrPaymentMethodMismatch)
		}
		if ext.PayAddress != "" && !strings.EqualFold(payAddress, strings.TrimSpace(ext.PayAddress)) {
			return fmt.Errorf("%w: address", ErrPaymentAmountMismatch)
		}
		gatewayTradeID := strings.TrimSpace(facts.GatewayTradeId)
		if gatewayTradeID == "" {
			return fmt.Errorf("%w: missing trade id", ErrPaymentMethodMismatch)
		}
		if ext.GatewayTradeId != "" && gatewayTradeID != strings.TrimSpace(ext.GatewayTradeId) {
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
		if strings.TrimSpace(ext.GatewayTradeId) != "" && strings.TrimSpace(ext.GatewayTradeId) != gatewayTradeID {
			return fmt.Errorf("%w: gateway trade id mismatch", ErrPaymentMethodMismatch)
		}
		if !facts.PaidAmount.Equal(ext.PayAmount) {
			return fmt.Errorf("%w: paid %s != %s", ErrPaymentAmountMismatch, facts.PaidAmount, ext.PayAmount)
		}
	default:
		return ErrPaymentMethodMismatch
	}
	return nil
}

// CompleteAdtyTopUp 包一层事务入账，提交后同步额度缓存、写充值日志。
func CompleteAdtyTopUp(tradeNo string, facts AdtyPaymentFacts, callerIp string) (alreadyDone bool, err error) {
	var credited int
	var topUp *TopUp
	var ext *AdtyTopupOrder
	err = DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		alreadyDone, credited, topUp, ext, txErr = CompleteAdtyTopUpTx(tx, tradeNo, facts)
		return txErr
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
	finishAdtyTopUpCredit(topUp, ext, credited, callerIp)
	return false, nil
}

// FinishAdtyTopUpCredit 是入账提交以后的收尾：同步缓存、写日志、通知钩子。补单在自己的事务里入账后也调它。
func FinishAdtyTopUpCredit(topUp *TopUp, ext *AdtyTopupOrder, credited int, callerIp string) {
	finishAdtyTopUpCredit(topUp, ext, credited, callerIp)
}

func finishAdtyTopUpCredit(topUp *TopUp, ext *AdtyTopupOrder, credited int, callerIp string) {
	syncCreditUserQuotaCache(topUp.UserId, credited, common.LogText("adty topup"))
	common.SysLog(common.LogText("adty top-up credited trade_no=%s user_id=%d quota=%d", topUp.TradeNo, topUp.UserId, credited))
	RecordTopupLog(topUp.UserId, adtyTopUpCreditedMessage(ext, credited), callerIp, topUp.PaymentMethod, topUp.PaymentProvider)
	if AdtyAfterTopUpCompleted != nil {
		AdtyAfterTopUpCompleted(topUp, ext)
	}
	if AdtyAfterTopUpCreditCommitted != nil {
		AdtyAfterTopUpCreditCommitted(topUp, ext, credited)
	}
}

// adtyTopUpCreditedMessage 是用户看到的入账说明，里面的数字必须等于实际到账：
// 站点保障金不够时加赠会缩水，差额记为待履约，而 ext.BonusUSD 仍是下单时冻结的
// 全额。直接报全额，说明就比用户余额多出一笔加赠（ISS-R4-0112）。
func adtyTopUpCreditedMessage(ext *AdtyTopupOrder, credited int) *common.Message {
	bonusQuota := int64(credited) - ext.FaceQuota()
	if bonusQuota < 0 {
		bonusQuota = 0
	}
	bonusUSD := ext.BonusUSD
	if int64(credited) < ext.CreditQuota {
		// 加赠被削减过：按真实到账倒算加赠，别再报冻结的全额。
		bonusUSD = decimal.NewFromInt(bonusQuota).Div(common.QuotaPerUnitDecimal())
	}
	return common.NewMessage("Top-up credited: {{face}} plus {{bonus}} bonus ({{quota}} credited in total), paid {{paid}} {{currency}}", map[string]any{
		"face":     "$" + ext.FaceUSD.StringFixed(2),
		"bonus":    "$" + bonusUSD.StringFixed(2),
		"paid":     ext.PaidAmount.String(),
		"currency": ext.PaidCurrency,
		"quota":    logger.FormatQuota(credited),
	})
}

// CancelAdtyTopUp 取消本人的 pending 订单。
func CancelAdtyTopUp(tradeNo string, userId int) (*AdtyTopupOrder, error) {
	return CancelAdtyTopUpAfterLock(tradeNo, userId, nil)
}

func transitionPendingAdtyTopUpWithConfirm(tradeNo string, userId int, targetStatus string, confirm func(*AdtyTopupOrder) error) (*AdtyTopupOrder, error) {
	var topUp TopUp
	if err := DB.Where("trade_no = ?", tradeNo).First(&topUp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTopUpNotFound
		}
		return nil, err
	}
	if topUp.UserId != userId {
		return nil, ErrTopUpNotFound
	}
	if topUp.Status != common.TopUpStatusPending {
		return nil, ErrAdtyTopUpNotCancel
	}
	var snapshot AdtyTopupOrder
	if err := DB.Where("trade_no = ?", tradeNo).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTopUpNotFound
		}
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if confirm != nil {
			if err := confirm(&snapshot); err != nil {
				return nil, err
			}
		}
		var ext *AdtyTopupOrder
		var retrySnapshot *AdtyTopupOrder
		err := DB.Transaction(func(tx *gorm.DB) error {
			lockedTop, locked, err := lockAdtyTopUpTx(tx, tradeNo)
			if err != nil {
				return err
			}
			if lockedTop.UserId != userId {
				return ErrTopUpNotFound
			}
			if lockedTop.Status != common.TopUpStatusPending {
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
			ext = locked
			if AdtyReleaseTopUpReserveTx != nil {
				if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
					return err
				}
			}
			return tx.Model(&TopUp{}).Where("id = ? AND status = ?", lockedTop.Id, common.TopUpStatusPending).Update("status", targetStatus).Error
		})
		if err != nil {
			return nil, err
		}
		if retrySnapshot != nil {
			snapshot = *retrySnapshot
			continue
		}
		return ext, nil
	}
	return nil, ErrAdtyTopUpNotCancel
}

// FailPendingAdtyTopUp atomically marks a pending ADTY top-up order as failed
// and releases any site gift guarantee held on it (R1-003 / G.4).
func FailPendingAdtyTopUp(tradeNo, expectedPaymentProvider string) error {
	if strings.TrimSpace(tradeNo) == "" {
		return errors.New("payment order number not provided")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		topUp, locked, err := lockAdtyTopUpTx(tx, tradeNo)
		if err != nil {
			if !errors.Is(err, ErrTopUpNotFound) || topUp == nil {
				return err
			}
		}
		if expectedPaymentProvider != "" && topUp.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}
		if AdtyReleaseTopUpReserveTx != nil && locked != nil {
			if err := AdtyReleaseTopUpReserveTx(tx, locked); err != nil {
				return err
			}
		}
		return tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", common.TopUpStatusFailed).Error
	})
}

// CancelAdtyTopUpAfterLock 先校验待支付订单并在锁外询问支付商，随后短事务行锁 CAS 落终态。
// confirm 返回错误时本地状态不变。订单已经不是 pending 时不会调用 confirm。
func CancelAdtyTopUpAfterLock(tradeNo string, userId int, confirm func(*AdtyTopupOrder) error) (*AdtyTopupOrder, error) {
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
		Id       int64
		TradeNo  string
		ExpireAt int64
	}
	q := DB.Table("adty_topup_orders AS a").Select("a.id, a.trade_no, a.expire_at").
		Joins("JOIN top_ups t ON t.trade_no = a.trade_no").
		Where("t.status = ? AND a.expire_at > 0 AND a.expire_at < ?", common.TopUpStatusPending, now)
	if cursorExpireAt > 0 || cursorID > 0 {
		q = q.Where("(a.expire_at > ? OR (a.expire_at = ? AND a.id > ?))", cursorExpireAt, cursorExpireAt, cursorID)
	}
	err := q.Order("a.expire_at ASC, a.id ASC").Limit(limit).Scan(&candidates).Error
	if err != nil || len(candidates) == 0 {
		return nil, 0, cursorExpireAt, cursorID, err
	}
	last := candidates[len(candidates)-1]
	out := make([]ExpiredAdtyTopUp, 0, len(candidates))
	var firstErr error
	for _, candidate := range candidates {
		var expired *ExpiredAdtyTopUp
		txErr := DB.Transaction(func(tx *gorm.DB) error {
			topUp, locked, err := lockAdtyTopUpTx(tx, candidate.TradeNo)
			if err != nil {
				return err
			}
			if topUp.Status != common.TopUpStatusPending || locked.ExpireAt <= 0 || locked.ExpireAt >= now {
				return nil
			}
			if AdtyBeforeExpireReleaseTx != nil {
				allow, err := AdtyBeforeExpireReleaseTx(tx, topUp, locked, now)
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
			if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", common.TopUpStatusExpired).Error; err != nil {
				return err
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
		if expired != nil {
			out = append(out, *expired)
		}
	}
	return out, len(candidates), last.ExpireAt, last.Id, firstErr
}
