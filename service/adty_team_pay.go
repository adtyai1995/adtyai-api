package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	maxActivePendingAdtyTeamTopUps  = model.MaxActivePendingAdtyTopUps
	reusableTeamPendingMinRemaining = AdtyReusablePendingMinRemaining
)

// ErrAdtyPaymentGatewayUnavailable wraps upstream payment gateway failures so
// controllers can log the raw cause and return a sanitized user-facing error.
var ErrAdtyPaymentGatewayUnavailable = errors.New("payment gateway unavailable")

var adtyTeamCheckoutLocks = newAdtyKeyedLocker[int64]()

func lockAdtyTeamCheckout(teamID int64) func() {
	return adtyTeamCheckoutLocks.Lock(teamID)
}

func AdtyEpayExpiry(created int64) int64 {
	minutes := adty_setting.GetTopupSetting().EpayOrderMinutes
	if minutes <= 0 {
		minutes = 10
	}
	return created + int64(minutes)*60
}

func adtyTeamQuote(team *model.AdtyTeam, userGroup string, face int64, method string) (*AdtyQuote, error) {
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		return nil, common.NewMessage("Top-up is unavailable while quota is displayed as tokens")
	}
	method = strings.TrimSpace(method)
	if !IsAdtyUSDTMethod(method) && !IsAdtyEpayMethod(method) {
		return nil, common.NewMessage("Unsupported payment method")
	}
	minTopUp := operation_setting.GetMinTopUp()
	if face < int64(minTopUp) || face <= 0 {
		return nil, common.NewMessage("Top-up amount cannot be less than {{amount}}", map[string]any{"amount": minTopUp})
	}
	faceUSD := decimal.NewFromInt(face)
	creditQuota := faceUSD.Mul(common.QuotaPerUnitDecimal()).Floor()
	if _, err := common.WalletQuotaFromDecimalStrict(creditQuota); err != nil || !creditQuota.IsPositive() {
		return nil, common.NewMessage("Top-up quota exceeds the range the system can represent")
	}
	if team != nil {
		shared := max(team.SharedQuota, int64(0))
		if creditQuota.IntPart() > int64(common.MaxWalletQuota)-shared {
			return nil, model.ErrTopUpQuotaLimitExceeded
		}
	}
	quote := &AdtyQuote{
		FaceUSD:         faceUSD,
		BonusRate:       decimal.Zero,
		BonusUSD:        decimal.Zero,
		CreditQuota:     creditQuota.IntPart(),
		TopupGroupRatio: decimal.NewFromInt(1),
	}
	return adtyApplyPaymentPricing(quote, method)
}

// AdtyQuoteForTeamPayment quotes a team top-up for an active team leader.
// Team orders keep Business=team_topup and receive zero recharge bonus;
// scene authorization routes subsite teams (team.SiteId > 0) through wallet_topup
// and main-site teams (team.SiteId == 0) through team_topup.
func AdtyQuoteForTeamPayment(leaderID, requestSiteID int, teamID int64, userGroup string, face int64, method string) (*AdtyQuote, error) {
	if leaderID <= 0 || teamID <= 0 {
		return nil, ErrAdtyTeamForbidden
	}
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamID).Error; err != nil {
		return nil, ErrAdtyTeamForbidden
	}
	if team.Status != model.AdtyTeamStatusActive || team.LeaderUserId != leaderID {
		return nil, ErrAdtyTeamForbidden
	}
	var leader model.User
	if err := model.DB.First(&leader, leaderID).Error; err != nil {
		return nil, ErrAdtyTeamForbidden
	}
	if leader.Status != common.UserStatusEnabled || leader.StaffSiteId != 0 || leader.SiteId != team.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	if requestSiteID > 0 && requestSiteID != team.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	group := userGroup
	if strings.TrimSpace(group) == "" {
		group = leader.Group
	}
	quote, err := adtyTeamQuote(&team, group, face, method)
	if err != nil {
		return nil, err
	}
	quote.TeamID = teamID
	quote.Business = model.AdtyBusinessTeamTopup
	quote.SiteID = team.SiteId
	return quote, nil
}

// AdtyTeamTopupStartOptions carries all parameters for starting a team checkout.
type AdtyTeamTopupStartOptions struct {
	LeaderID      int
	TeamID        int64
	RequestSiteID int
	AmountUSD     decimal.Decimal
	Method        string
	ChannelID     int
	Key           string
	ClientIP      string
	PaymentScene  string
	Device        string
}

// StartAdtyTeamTopupPaymentWithOptions opens an Epay or BEpusdt checkout for a team,
// verifying request site scope, enforcing the per-team active pending order cap,
// reusing matching ready pending orders, and forwarding device preference.
func StartAdtyTeamTopupPaymentWithOptions(opts AdtyTeamTopupStartOptions) (*model.PaymentOrder, error) {
	leaderID := opts.LeaderID
	teamID := opts.TeamID
	amountUSD := opts.AmountUSD
	method := strings.TrimSpace(opts.Method)
	channelID := opts.ChannelID
	key := strings.TrimSpace(opts.Key)
	clientIP := opts.ClientIP
	sceneKey := strings.TrimSpace(opts.PaymentScene)
	device := AdtyNormalizeCheckoutDevice(opts.Device)

	if leaderID <= 0 || teamID <= 0 || channelID < 0 || key == "" || !amountUSD.IsPositive() {
		return nil, ErrAdtyTeamInvalid
	}
	// R5-05: Reject extreme exponents before IntPart()/rescale allocates giant big.Int.
	if exp := amountUSD.Exponent(); exp < -4 || exp > 9 {
		return nil, ErrAdtyTeamInvalid
	}
	if !amountUSD.Equal(decimal.NewFromInt(amountUSD.IntPart())) {
		return nil, ErrAdtyTeamInvalid
	}
	if len(key) > adtyTeamTopupKeyMaxLen {
		return nil, ErrAdtyTeamIdempotencyKey
	}
	unlock := lockAdtyTeamTopupKey(teamID, key)
	defer unlock()
	if IsAdtyUSDTMethod(method) {
		if channelID > 0 {
			return nil, ErrAdtyTeamInvalid
		}
		return startAdtyTeamBEpusdtTopup(leaderID, teamID, opts.RequestSiteID, amountUSD, method, key, sceneKey)
	}
	if !IsAdtyEpayMethod(method) {
		return nil, ErrAdtyTeamInvalid
	}
	tradeNo := adtyTeamTopupTradeNo("TTEP", teamID, key)
	existing, conflict, err := adtyClaimTeamTopupReplay(tradeNo, adtyTeamTopupLegacyTradeNo("TTEP", key), teamID, func(o *model.PaymentOrder) bool {
		return o.TeamId == teamID && o.UserId == leaderID && o.FaceUSD.Equal(amountUSD) && (sceneKey == "" || o.PaymentScene == sceneKey || (o.PaymentScene == "" && sceneKey == model.AdtyBusinessWalletTopup)) &&
			o.Provider == model.PaymentProviderAdtyEpay && o.Method == method &&
			(channelID <= 0 || o.ChannelId == channelID)
	})
	if err != nil {
		return nil, err
	}
	if conflict {
		return nil, ErrAdtyTeamInvalid
	}
	if existing != nil {
		if opts.RequestSiteID > 0 && opts.RequestSiteID != existing.SiteId {
			return nil, ErrAdtyTeamForbidden
		}
		return ResumeAdtyTeamTopupPayment(leaderID, teamID, existing.TradeNo, clientIP, device)
	}
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if team.Status != model.AdtyTeamStatusActive || team.LeaderUserId != leaderID {
		return nil, ErrAdtyTeamForbidden
	}
	if opts.RequestSiteID > 0 && opts.RequestSiteID != team.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	var leader model.User
	if err := model.DB.First(&leader, leaderID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if leader.Status != common.UserStatusEnabled || leader.StaffSiteId != 0 || leader.SiteId != team.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	quote, err := adtyTeamQuote(&team, leader.Group, amountUSD.IntPart(), method)
	if err != nil {
		return nil, err
	}
	quote.TeamID, quote.Business, quote.SiteID = teamID, model.AdtyBusinessTeamTopup, team.SiteId
	scene, err := AuthorizeAdtyPaymentScene(leaderID, sceneKey, model.PaymentProviderAdtyEpay, method, quote)
	if err != nil {
		return nil, err
	}
	allowed, ok := AdtyEpayChannelAllowed(scene, channelID)
	if !ok {
		return nil, ErrAdtyEpayChosenChannelUnavailable
	}

	unlockCheckout := lockAdtyTeamCheckout(teamID)
	defer unlockCheckout()

	now := time.Now().Unix()
	pendingList, err := model.ListTeamActivePendingAdtyTopUps(teamID, now)
	if err != nil {
		return nil, err
	}
	if reusable := findReusableTeamPendingOrder(pendingList, leaderID, teamID, model.PaymentProviderAdtyEpay, method, scene.Key, quote, channelID, allowed, now); reusable != nil {
		unlockCheckout()
		return ResumeAdtyTeamTopupPayment(leaderID, teamID, reusable.TradeNo, clientIP, device)
	}
	if len(pendingList) >= maxActivePendingAdtyTeamTopUps {
		return nil, model.ErrAdtyTooManyPendingOrders
	}

	maxAttempts := 1
	if channelID == 0 {
		maxAttempts = AdtyEpayMaxPickAttempts
	}
	exclude := map[int]bool{}
	var createErr error
	created := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		channel, channelMethod, pickErr := PickAdtyEpayChannel(method, quote.PayAmount, device, exclude, time.Now().Unix(), allowed)
		if pickErr != nil {
			if attempt > 0 && errors.Is(createErr, model.ErrAdtyEpayDailyLimit) {
				return nil, ErrAdtyEpayChosenChannelUnavailable
			}
			if channelID > 0 {
				return nil, ErrAdtyEpayChosenChannelUnavailable
			}
			if errors.Is(pickErr, ErrAdtyEpayNoChannel) {
				return nil, common.NewMessage("This payment method is not available")
			}
			if errors.Is(pickErr, model.ErrAdtyEpayDailyLimit) {
				return nil, ErrAdtyEpayChosenChannelUnavailable
			}
			return nil, pickErr
		}
		exclude[channel.Id] = true
		createTime := time.Now().Unix()
		ext := &model.PaymentOrder{
			Business: model.AdtyBusinessTeamTopup, TradeNo: tradeNo, UserId: leaderID, TeamId: teamID, SiteId: team.SiteId,
			Status: common.TopUpStatusPending, CreatedAt: createTime,
			ExpireAt: AdtyEpayExpiry(createTime), CheckoutStage: "local", Provider: model.PaymentProviderAdtyEpay, Method: method,
			FaceUSD: quote.FaceUSD, BonusRate: decimal.Zero, BonusUSD: decimal.Zero,
			CreditQuota: quote.CreditQuota, PayAmount: quote.PayAmount,
			PayCurrency: quote.PayCurrency, PriceSnapshot: quote.PriceCNYPerUSD, TopupGroupRatio: quote.TopupGroupRatio,
			ChannelId: channel.Id, MethodLabel: channelMethod.DisplayName,
			MaxActivePending: maxActivePendingAdtyTeamTopUps, EnforceQuoteSnapshot: true,
		}
		createErr = CreateAdtyPaymentOrder(ext, sceneKey, channel)
		if errors.Is(createErr, model.ErrAdtyEpayDailyLimit) {
			if channelID > 0 {
				return nil, ErrAdtyEpayChosenChannelUnavailable
			}
			continue
		}
		if createErr != nil {
			if errors.Is(createErr, model.ErrAdtyIdempotencyConflict) {
				return nil, ErrAdtyTeamInvalid
			}
			return nil, createErr
		}
		created = true
		break
	}
	unlockCheckout()
	if !created {
		return nil, ErrAdtyEpayChosenChannelUnavailable
	}
	return ResumeAdtyTeamTopupPayment(leaderID, teamID, tradeNo, clientIP, device)
}

func startAdtyTeamBEpusdtTopup(leaderID int, teamID int64, requestSiteID int, amountUSD decimal.Decimal, method, key, sceneKey string) (*model.PaymentOrder, error) {
	tradeNo := adtyTeamTopupTradeNo("TTU", teamID, key)
	existing, conflict, err := adtyClaimTeamTopupReplay(tradeNo, adtyTeamTopupLegacyTradeNo("TTU", key), teamID, func(o *model.PaymentOrder) bool {
		return o.TeamId == teamID && o.UserId == leaderID && o.FaceUSD.Equal(amountUSD) && (sceneKey == "" || o.PaymentScene == sceneKey || (o.PaymentScene == "" && sceneKey == model.AdtyBusinessWalletTopup)) &&
			o.Provider == model.PaymentProviderAdtyBEpusdt && o.Method == method
	})
	if err != nil {
		return nil, err
	}
	if conflict {
		return nil, ErrAdtyTeamInvalid
	}
	if existing != nil {
		if requestSiteID > 0 && requestSiteID != existing.SiteId {
			return nil, ErrAdtyTeamForbidden
		}
		return ResumeAdtyTeamTopupPayment(leaderID, teamID, existing.TradeNo, "")
	}
	if !setting.BEpusdtConfigured() || !setting.BEpusdtChainEnabled(method) {
		return nil, common.NewMessage("This payment method is not available")
	}
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if team.Status != model.AdtyTeamStatusActive || team.LeaderUserId != leaderID {
		return nil, ErrAdtyTeamForbidden
	}
	if requestSiteID > 0 && requestSiteID != team.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	var leader model.User
	if err := model.DB.First(&leader, leaderID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if leader.Status != common.UserStatusEnabled || leader.StaffSiteId != 0 || leader.SiteId != team.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	quote, err := adtyTeamQuote(&team, leader.Group, amountUSD.IntPart(), method)
	if err != nil {
		return nil, err
	}
	quote.TeamID, quote.Business, quote.SiteID = teamID, model.AdtyBusinessTeamTopup, team.SiteId
	scene, err := AuthorizeAdtyPaymentScene(leaderID, sceneKey, model.PaymentProviderAdtyBEpusdt, method, quote)
	if err != nil {
		return nil, err
	}

	unlockCheckout := lockAdtyTeamCheckout(teamID)
	defer unlockCheckout()

	now := time.Now().Unix()
	pendingList, err := model.ListTeamActivePendingAdtyTopUps(teamID, now)
	if err != nil {
		return nil, err
	}
	if reusable := findReusableTeamPendingOrder(pendingList, leaderID, teamID, model.PaymentProviderAdtyBEpusdt, method, scene.Key, quote, 0, nil, now); reusable != nil {
		unlockCheckout()
		return ResumeAdtyTeamTopupPayment(leaderID, teamID, reusable.TradeNo, "")
	}
	if len(pendingList) >= maxActivePendingAdtyTeamTopUps {
		return nil, model.ErrAdtyTooManyPendingOrders
	}

	createTime := time.Now().Unix()
	ext := &model.PaymentOrder{
		Business: model.AdtyBusinessTeamTopup, TradeNo: tradeNo, UserId: leaderID, TeamId: teamID, SiteId: team.SiteId,
		Status: common.TopUpStatusPending, CreatedAt: createTime,
		ExpireAt: createTime + AdtyUSDTOrderTimeoutSeconds(), CheckoutStage: "local",
		CheckoutGateway: strings.TrimRight(strings.TrimSpace(setting.GetBEpusdtSetting().BaseURL), "/"),
		Provider:        model.PaymentProviderAdtyBEpusdt, Method: method,
		FaceUSD: quote.FaceUSD, BonusRate: decimal.Zero, BonusUSD: decimal.Zero,
		CreditQuota: quote.CreditQuota, PayAmount: quote.PayAmount,
		PayCurrency: quote.PayCurrency, PriceSnapshot: quote.PriceCNYPerUSD, TopupGroupRatio: quote.TopupGroupRatio,
		MaxActivePending: maxActivePendingAdtyTeamTopUps, EnforceQuoteSnapshot: true,
	}
	if err := CreateAdtyPaymentOrder(ext, sceneKey); err != nil {
		if errors.Is(err, model.ErrAdtyIdempotencyConflict) {
			return nil, ErrAdtyTeamInvalid
		}
		return nil, err
	}
	unlockCheckout()
	return ResumeAdtyTeamTopupPayment(leaderID, teamID, tradeNo, "")
}

func findReusableTeamPendingOrder(pendingList []model.PaymentOrder, leaderID int, teamID int64, provider, method, sceneKey string, quote *AdtyQuote, requestedChannel int, allowedChannels []int, now int64) *model.PaymentOrder {
	if quote == nil {
		return nil
	}
	spec := AdtyPendingReuseSpec{
		UserID:           leaderID,
		TeamID:           teamID,
		SiteID:           quote.SiteID,
		PaymentScene:     sceneKey,
		Provider:         provider,
		Method:           method,
		Quote:            quote,
		RequestedChannel: requestedChannel,
		AllowedChannels:  allowedChannels,
		Now:              now,
	}
	for i := range pendingList {
		ext := &pendingList[i]
		if AdtyPendingOrderMatchesReuse(ext, spec, nil) {
			return ext
		}
	}
	return nil
}

func validateReadyTeamTopupCheckout(ext *model.PaymentOrder) error {
	if ext == nil || ext.Provider != model.PaymentProviderAdtyBEpusdt {
		return nil
	}
	if !setting.BEpusdtConfigured() || !setting.BEpusdtChainEnabled(ext.Method) || !AdtyBEpusdtGatewayMatchesCurrent(ext) {
		return model.ErrPaymentMethodMismatch
	}
	return nil
}

func adtyTeamTopupTerminalStatusError(status string) error {
	switch status {
	case common.TopUpStatusExpired:
		return common.NewMessage("Order expired")
	case model.TopUpStatusCanceled:
		return common.NewMessage("Order has been canceled")
	case common.TopUpStatusFailed:
		return common.NewMessage("Order checkout failed. Please create a new order")
	case model.TopUpStatusRefunded:
		return common.NewMessage("Order is closed and no longer payable")
	case common.TopUpStatusSuccess:
		return common.NewMessage("Order has already been paid")
	default:
		return common.NewMessage("Order is no longer payable")
	}
}

// AdtyTopupOrderExpired reports whether an ADTY top-up order has passed its
// payment deadline as of now, falling back to provider timeout from CreatedAt
// for legacy rows whose ExpireAt was stored as 0.
func AdtyTopupOrderExpired(ext *model.PaymentOrder, now int64) bool {
	return model.PaymentOrderIsExpired(ext, now)
}

func refreshTeamEpaySubmitURLIfNeeded(ext *model.PaymentOrder, clientIP, device string) error {
	if ext == nil {
		return nil
	}
	return RefreshAdtyOrderRSASubmitURL(ext, nil, AdtyOrderCheckoutName(ext), clientIP, device, AdtyPayResultURL(ext.TradeNo))
}

// Resume the original merchant order. The committed submitting marker survives
// loss of the gateway response. The order lock serializes gateway calls with
// other workers, cancellation, and final credit.
func ResumeAdtyTeamTopupPayment(leaderID int, teamID int64, tradeNo, clientIP string, device ...string) (*model.PaymentOrder, error) {
	dev := "pc"
	if len(device) > 0 {
		dev = AdtyNormalizeCheckoutDevice(device[0])
	}
	view, err := model.GetUserPaymentOrder(tradeNo, leaderID)
	if err != nil {
		return nil, err
	}
	ext := view.Ext
	if teamID <= 0 || ext.TeamId != teamID || ext.UserId != leaderID {
		return nil, ErrAdtyTeamForbidden
	}
	if view.Status != common.TopUpStatusPending {
		return nil, adtyTeamTopupTerminalStatusError(view.Status)
	}
	if view.Confirming || ext.IsConfirmingTransfer() {
		return nil, ErrAdtyPaymentDetected
	}
	if AdtyTopupOrderExpired(ext, time.Now().Unix()) {
		return nil, common.NewMessage("Order expired")
	}
	var precheckTeam model.AdtyTeam
	if err := model.DB.First(&precheckTeam, teamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if precheckTeam.LeaderUserId != leaderID || precheckTeam.Status != model.AdtyTeamStatusActive || ext.SiteId != precheckTeam.SiteId {
		return nil, ErrAdtyTeamForbidden
	}
	if AdtyOrderCheckoutReady(ext) {
		if err := validateReadyTeamTopupCheckout(ext); err != nil {
			return nil, err
		}
		if err := refreshTeamEpaySubmitURLIfNeeded(ext, clientIP, dev); err != nil {
			return nil, err
		}
		ext.PopulateSubmitForm()
		return ext, nil
	}
	if !IsAdtyUSDTMethod(ext.Method) && (!IsAdtyEpayMethod(ext.Method) || ext.ChannelId <= 0) {
		return nil, ErrAdtyTeamInvalid
	}
	unlockResume := lockAdtyTeamTopupKey(teamID, "resume:"+tradeNo)
	defer unlockResume()
	checkoutTimeout := 15 * time.Second
	if ext.Provider == model.PaymentProviderAdtyEpay {
		perChannel, total, timeoutErr := AdtyEpayCheckoutTimeouts()
		if timeoutErr != nil {
			return nil, timeoutErr
		}
		checkoutTimeout = min(perChannel, total)
	}
	ctx, cancel := context.WithTimeout(adtyBackgroundContext(), checkoutTimeout)
	defer cancel()
	var (
		alreadyDone bool
		isReplay    bool
		extSnapshot model.PaymentOrder
		epayChannel *model.AdtyEpayChannel
	)
	// Tx 1: Validate state, atomically claim checkout_stage=submitting, and
	// capture immutable checkout inputs before calling external gateways
	// (never hold FOR UPDATE row locks across HTTP I/O).
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).Where("trade_no = ? AND user_id = ?", tradeNo, leaderID).First(ext).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTopUpNotFound
			}
			return err
		}
		if ext.Status != common.TopUpStatusPending {
			return adtyTeamTopupTerminalStatusError(ext.Status)
		}
		if ext.IsConfirmingTransfer() {
			return ErrAdtyPaymentDetected
		}
		if ext.Provider == model.PaymentProviderAdtyEpay && ext.ExpireAt == 0 {
			ext.ExpireAt = AdtyEpayExpiry(ext.CreatedAt)
			if err := tx.Model(ext).UpdateColumn("expire_at", ext.ExpireAt).Error; err != nil {
				return err
			}
		}
		if AdtyTopupOrderExpired(ext, time.Now().Unix()) {
			return common.NewMessage("Order expired")
		}
		var team model.AdtyTeam
		if err := tx.First(&team, teamID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyTeamForbidden
			}
			return err
		}
		if team.LeaderUserId != leaderID || team.Status != model.AdtyTeamStatusActive || ext.SiteId != team.SiteId {
			return ErrAdtyTeamForbidden
		}
		if AdtyOrderCheckoutReady(ext) {
			alreadyDone = true
			return nil
		}
		if ext.Provider == model.PaymentProviderAdtyBEpusdt {
			if err := validateReadyTeamTopupCheckout(ext); err != nil {
				return err
			}
		}
		if ext.Provider == model.PaymentProviderAdtyEpay && IsAdtyEpayMethod(ext.Method) {
			ch := &model.AdtyEpayChannel{}
			if err := tx.First(ch, ext.ChannelId).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyEpayChosenChannelUnavailable
				}
				return err
			}
			if ch.Status != model.AdtyEpayStatusEnabled || !ch.HasCredentials() || !AdtyEpayMethodAllowsAmount(ch.MethodFor(ext.Method), ext.PayAmount) || !model.AdtyEpayOrderMatchesChannelIdentity(ext, ch) {
				return ErrAdtyEpayChosenChannelUnavailable
			}
			epayChannel = ch
		}
		if ext.CheckoutStage == "local" {
			if err := tx.Model(ext).UpdateColumn("checkout_stage", "submitting").Error; err != nil {
				return err
			}
			ext.CheckoutStage = "submitting"
			isReplay = false
		} else {
			isReplay = true
		}
		extSnapshot = *ext
		return nil
	})
	if err != nil {
		return nil, err
	}
	if alreadyDone {
		latest, err := model.GetPaymentOrderByTradeNo(tradeNo)
		if err != nil || latest == nil {
			return latest, err
		}
		if latest.IsConfirmingTransfer() {
			return nil, ErrAdtyPaymentDetected
		}
		if err := validateReadyTeamTopupCheckout(latest); err != nil {
			return nil, err
		}
		if err := refreshTeamEpaySubmitURLIfNeeded(latest, clientIP, dev); err != nil {
			return nil, err
		}
		redacted := latest.View().Ext
		redacted.PopulateSubmitForm()
		return redacted, nil
	}
	fields, recoverErr := recoverTeamCheckout(ctx, &extSnapshot, epayChannel, clientIP, dev, isReplay)
	if errors.Is(recoverErr, ErrAdtyPaymentDetected) {
		recoveryOrder := ApplyBEpusdtCheckoutFields(&extSnapshot, fields)
		if len(fields) > 0 {
			if _, updErr := model.UpdatePendingAdtyTopupOrderCheckout(tradeNo, fields); updErr != nil {
				common.SysError(common.LogText("team topup persist detected payment identity failed trade_no=%s: %s", tradeNo, updErr.Error()))
			} else if reloaded, loadErr := model.GetPaymentOrderByTradeNo(tradeNo); loadErr == nil && reloaded != nil {
				recoveryOrder = ApplyBEpusdtCheckoutFields(reloaded, fields)
			}
		}
		if err := RecoverAdtyHostedPayment(ctx, recoveryOrder); err != nil {
			return nil, err
		}
		latest, loadErr := model.GetPaymentOrderByTradeNo(tradeNo)
		if loadErr != nil || latest == nil {
			return latest, loadErr
		}
		if latest.IsConfirmingTransfer() {
			return nil, ErrAdtyPaymentDetected
		}
		return latest.View().Ext, nil
	}
	if recoverErr != nil {
		if errors.Is(recoverErr, ErrAdtyBEpusdtOrderTerminal) || (!isReplay && !AdtyCheckoutIsUncertainError(recoverErr)) {
			if failErr := model.FailPendingAdtyTopUp(tradeNo, extSnapshot.Provider); failErr != nil {
				common.SysError(common.LogText("team topup fail pending order %s failed: %s", tradeNo, failErr.Error()))
			}
		}
		return nil, recoverErr
	}
	// Tx 2: Re-lock and persist checkout fields only if still pending, unexpired,
	// unready, and the team remains active under the same leader and site.
	var (
		discarded          bool
		expired            bool
		alreadyReady       bool
		teamForbidden      bool
		channelUnavailable bool
		terminalStatus     string
		curGatewayTradeID  string
	)
	preserveGatewayIdentityTx := func(tx *gorm.DB, cur *model.PaymentOrder) error {
		if extSnapshot.Provider != model.PaymentProviderAdtyEpay || cur == nil || len(fields) == 0 {
			return nil
		}
		idFields := map[string]any{}
		if gwID, _ := fields["gateway_trade_id"].(string); strings.TrimSpace(gwID) != "" && strings.TrimSpace(cur.GatewayTradeId) == "" {
			idFields["gateway_trade_id"] = strings.TrimSpace(gwID)
		}
		if gwBase, _ := fields["checkout_gateway"].(string); strings.TrimSpace(gwBase) != "" && strings.TrimSpace(cur.CheckoutGateway) == "" {
			idFields["checkout_gateway"] = strings.TrimSpace(gwBase)
		}
		if len(idFields) == 0 {
			return nil
		}
		return tx.Model(cur).Updates(idFields).Error
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		var cur model.PaymentOrder
		if err := model.AdtyLockForUpdate(tx).Where("trade_no = ? AND user_id = ?", tradeNo, leaderID).First(&cur).Error; err != nil {
			return err
		}
		curGatewayTradeID = cur.GatewayTradeId
		if cur.Status != common.TopUpStatusPending {
			discarded = true
			terminalStatus = cur.Status
			return nil
		}
		if AdtyTopupOrderExpired(&cur, time.Now().Unix()) {
			discarded = true
			expired = true
			alreadyReady = AdtyOrderCheckoutReady(&cur)
			if !alreadyReady {
				_ = preserveGatewayIdentityTx(tx, &cur)
			}
			return nil
		}
		var team model.AdtyTeam
		if err := tx.First(&team, teamID).Error; err != nil {
			discarded = true
			teamForbidden = true
			alreadyReady = AdtyOrderCheckoutReady(&cur)
			if !alreadyReady {
				_ = preserveGatewayIdentityTx(tx, &cur)
			}
			return nil
		}
		if team.LeaderUserId != leaderID || team.Status != model.AdtyTeamStatusActive || cur.SiteId != team.SiteId {
			discarded = true
			teamForbidden = true
			alreadyReady = AdtyOrderCheckoutReady(&cur)
			if !alreadyReady {
				_ = preserveGatewayIdentityTx(tx, &cur)
			}
			return nil
		}
		if AdtyOrderCheckoutReady(&cur) {
			discarded = true
			alreadyReady = true
			return nil
		}
		if extSnapshot.Provider == model.PaymentProviderAdtyEpay && IsAdtyEpayMethod(extSnapshot.Method) {
			var latestCh model.AdtyEpayChannel
			if err := tx.First(&latestCh, cur.ChannelId).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					discarded = true
					channelUnavailable = true
					return preserveGatewayIdentityTx(tx, &cur)
				}
				return err
			}
			if latestCh.Status != model.AdtyEpayStatusEnabled || !latestCh.HasCredentials() || !model.AdtyEpayOrderMatchesChannelIdentity(&cur, &latestCh) {
				discarded = true
				channelUnavailable = true
				return preserveGatewayIdentityTx(tx, &cur)
			}
		}
		fields["checkout_stage"] = "ready"
		return tx.Model(&cur).Updates(fields).Error
	})
	if err != nil || discarded {
		cancelledRemote := false
		if extSnapshot.Provider == model.PaymentProviderAdtyBEpusdt {
			if gwID, _ := fields["gateway_trade_id"].(string); gwID != "" && gwID != curGatewayTradeID {
				cancelCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				cancelErr := CancelBEpusdtOrderContext(cancelCtx, gwID)
				cancelCleanup()
				if errors.Is(cancelErr, ErrAdtyPaymentDetected) {
					recoveryOrder := ApplyBEpusdtCheckoutFields(&extSnapshot, fields)
					if err != nil && len(fields) > 0 {
						if _, updErr := model.UpdatePendingAdtyTopupOrderCheckout(tradeNo, fields); updErr != nil {
							common.SysError(common.LogText("team topup retry persist detected payment identity failed trade_no=%s: %s", tradeNo, updErr.Error()))
						}
					}
					if reloaded, loadErr := model.GetPaymentOrderByTradeNo(tradeNo); loadErr == nil && reloaded != nil {
						recoveryOrder = ApplyBEpusdtCheckoutFields(reloaded, fields)
					}
					recCtx, recCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
					recErr := RecoverAdtyHostedPayment(recCtx, recoveryOrder)
					recCancel()
					if recErr != nil {
						common.SysError(common.LogText("team topup immediate recovery after cancel payment_detected failed trade_no=%s: %s", tradeNo, recErr.Error()))
					}
					if latest, loadErr := model.GetPaymentOrderByTradeNo(tradeNo); loadErr == nil && latest != nil {
						if latest.Status == common.TopUpStatusSuccess {
							return latest.View().Ext, nil
						}
						if latest.IsConfirmingTransfer() {
							return nil, ErrAdtyPaymentDetected
						}
					}
					return nil, ErrAdtyPaymentDetected
				}
				if cancelErr != nil {
					common.SysError(common.LogText("failed to cancel discarded team BEpusdt order %s: %s", gwID, cancelErr.Error()))
					if err == nil && !alreadyReady && terminalStatus == "" {
						idFields := map[string]any{"gateway_trade_id": gwID}
						if addr, _ := fields["pay_address"].(string); strings.TrimSpace(addr) != "" {
							idFields["pay_address"] = strings.TrimSpace(addr)
						}
						if amt, ok := fields["pay_amount"]; ok {
							idFields["pay_amount"] = amt
						}
						if gwBase, _ := fields["checkout_gateway"].(string); strings.TrimSpace(gwBase) != "" {
							idFields["checkout_gateway"] = strings.TrimSpace(gwBase)
						}
						_, _ = model.UpdatePendingAdtyTopupOrderCheckout(tradeNo, idFields)
					}
					if !alreadyReady {
						latest, loadErr := model.GetPaymentOrderByTradeNo(tradeNo)
						if loadErr != nil || latest == nil || latest.Status != common.TopUpStatusSuccess {
							writeReason := err
							if writeReason == nil {
								writeReason = errors.New("team order state changed before checkout writeback")
							}
							recordTeamBEpusdtWritebackUncertainOrphan(&extSnapshot, fields, writeReason, cancelErr)
						}
					}
				} else {
					cancelledRemote = true
				}
			}
		}
		if err != nil {
			if !isReplay && extSnapshot.Provider == model.PaymentProviderAdtyBEpusdt && cancelledRemote {
				if failErr := model.FailPendingAdtyTopUp(tradeNo, extSnapshot.Provider); failErr != nil {
					common.SysError(common.LogText("team topup fail pending order %s after writeback error failed: %s", tradeNo, failErr.Error()))
				}
			}
			return nil, err
		}
		if channelUnavailable {
			return nil, ErrAdtyEpayChosenChannelUnavailable
		}
		if teamForbidden {
			if !isReplay && !alreadyReady && extSnapshot.Provider == model.PaymentProviderAdtyBEpusdt && cancelledRemote {
				_ = model.FailPendingAdtyTopUp(tradeNo, extSnapshot.Provider)
			}
			return nil, ErrAdtyTeamForbidden
		}
		if terminalStatus != "" {
			return nil, adtyTeamTopupTerminalStatusError(terminalStatus)
		}
		if expired {
			return nil, common.NewMessage("Order expired")
		}
		if alreadyReady {
			latest, loadErr := model.GetPaymentOrderByTradeNo(tradeNo)
			if loadErr != nil || latest == nil {
				return latest, loadErr
			}
			if latest.IsConfirmingTransfer() {
				return nil, ErrAdtyPaymentDetected
			}
			if valErr := validateReadyTeamTopupCheckout(latest); valErr != nil {
				return nil, valErr
			}
			if refErr := refreshTeamEpaySubmitURLIfNeeded(latest, clientIP, dev); refErr != nil {
				return nil, refErr
			}
			redacted := latest.View().Ext
			redacted.PopulateSubmitForm()
			return redacted, nil
		}
	}
	latest, loadErr := model.GetPaymentOrderByTradeNo(tradeNo)
	if loadErr != nil || latest == nil {
		return latest, loadErr
	}
	if latest.IsConfirmingTransfer() {
		return nil, ErrAdtyPaymentDetected
	}
	redacted := latest.View().Ext
	redacted.PopulateSubmitForm()
	return redacted, nil
}

func recoverTeamCheckout(ctx context.Context, ext *model.PaymentOrder, channel *model.AdtyEpayChannel, clientIP, device string, replay bool) (map[string]any, error) {
	trade := ext.TradeNo
	device = AdtyNormalizeCheckoutDevice(device)
	if ext.Provider == model.PaymentProviderAdtyBEpusdt && IsAdtyUSDTMethod(ext.Method) {
		if err := validateReadyTeamTopupCheckout(ext); err != nil {
			return nil, err
		}
		out, err := DefaultAdtyCheckoutOrchestrator.ExecuteBEpusdt(ctx, AdtyBEpusdtCheckoutInput{
			TradeNo:     trade,
			Method:      ext.Method,
			AmountUSD:   ext.PayAmount,
			Name:        AdtyOrderCheckoutName(ext),
			RedirectURL: AdtyPayResultURL(trade),
			ExpireAt:    ext.ExpireAt,
			CreatedAt:   ext.CreatedAt,
			Replay:      replay,
			VerifyOrder: true,
		})
		if err != nil {
			if errors.Is(err, ErrAdtyPaymentDetected) && out != nil {
				return out.Fields, err
			}
			return nil, err
		}
		return out.Fields, nil
	}
	if ext.Provider != model.PaymentProviderAdtyEpay || !IsAdtyEpayMethod(ext.Method) {
		return nil, ErrAdtyTeamInvalid
	}
	if channel == nil {
		return nil, ErrAdtyEpayChosenChannelUnavailable
	}
	method := channel.MethodFor(ext.Method)
	if channel.Status != model.AdtyEpayStatusEnabled || !channel.HasCredentials() || !AdtyEpayMethodAllowsAmount(method, ext.PayAmount) || !model.AdtyEpayOrderMatchesChannelIdentity(ext, channel) {
		return nil, ErrAdtyEpayChosenChannelUnavailable
	}
	if replay && channel.OrderMode != model.AdtyEpayOrderModeSubmit {
		if adtyEpayChannelQueryError(channel) != nil {
			return nil, ErrAdtyEpayChosenChannelUnavailable
		}
		result, err := adtyEpayQuery(ctx, channel, trade)
		if err != nil && !errors.Is(err, errEpayOrderAbsent) {
			return nil, ErrAdtyEpayChosenChannelUnavailable
		}
		if err == nil {
			expectedType := method.TypeCode
			if expectedType == "" {
				expectedType = method.Method
			}
			merchantID := strings.TrimSpace(result.MerchantId)
			if result.OutTradeNo != trade || (merchantID != "" && merchantID != strings.TrimSpace(channel.MerchantId)) {
				return nil, model.ErrPaymentMethodMismatch
			}
			if result.Refunded || strings.TrimSpace(result.RawStatus) == "2" {
				refundedErr := &epayOrderRefundedError{GatewayTradeNo: strings.TrimSpace(result.GatewayTradeNo)}
				_ = recordAdtyEpayRefundedOrphan(ext, refundedErr)
				return nil, refundedErr
			}
			if !result.Paid && strings.TrimSpace(result.RawStatus) != "0" {
				statusErr := epayNonUnpaidStatusError(result.RawStatus, result.GatewayTradeNo)
				_ = recordAdtyEpayNonUnpaidStatusOrphan(ext, statusErr)
				return nil, statusErr
			}
			if result.TypeCode != expectedType || !result.MoneyCNY.Equal(ext.PayAmount) {
				return nil, model.ErrPaymentMethodMismatch
			}
			if result.Paid {
				return nil, ErrAdtyPaymentDetected
			}
			// A pending mapi order may reject a duplicate create. Epay's signed
			// checkout uses the original merchant, method, amount and order ID.
			// R9-P2-01: Do not freeze the previous mapi gateway trade_no when
			// downgrading to submit mode; non-idempotent gateways issue a fresh
			// trade_no on submit, and the first valid paid callback will lock it.
			channelCopy := *channel
			channelCopy.OrderMode = model.AdtyEpayOrderModeSubmit
			channel = &channelCopy
		}
	}
	_, fields, err := DefaultAdtyCheckoutOrchestrator.ExecuteEpay(ctx, channel, method, AdtyEpayCheckoutInput{
		TradeNo:   trade,
		Name:      AdtyOrderCheckoutName(ext),
		ClientIP:  clientIP,
		Device:    device,
		MoneyCNY:  ext.PayAmount,
		ReturnURL: AdtyPayResultURL(trade),
	})
	if err != nil {
		return nil, err
	}
	return fields, nil
}

func recordTeamBEpusdtWritebackUncertainOrphan(ext *model.PaymentOrder, fields map[string]any, writeErr, cancelErr error) {
	if ext == nil || len(fields) == 0 {
		return
	}
	gwID, _ := fields["gateway_trade_id"].(string)
	gwID = strings.TrimSpace(gwID)
	if gwID == "" {
		return
	}
	payAddr, _ := fields["pay_address"].(string)
	gwBase, _ := fields["checkout_gateway"].(string)
	payAmtStr := ""
	switch v := fields["pay_amount"].(type) {
	case decimal.Decimal:
		payAmtStr = v.String()
	case string:
		payAmtStr = strings.TrimSpace(v)
	}
	payloadMap := map[string]any{
		"trade_no":         ext.TradeNo,
		"gateway_trade_id": gwID,
		"pay_address":      strings.TrimSpace(payAddr),
		"pay_amount":       payAmtStr,
		"checkout_gateway": strings.TrimSpace(gwBase),
	}
	if writeErr != nil {
		payloadMap["writeback_error"] = writeErr.Error()
	}
	if cancelErr != nil {
		payloadMap["cancel_error"] = cancelErr.Error()
	}
	payloadBytes, _ := common.Marshal(payloadMap)
	errText := "checkout writeback failed without confirmed remote cancel"
	if cancelErr != nil {
		errText = errText + ": " + cancelErr.Error()
	} else if writeErr != nil {
		errText = errText + ": " + writeErr.Error()
	}
	if recErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    model.PaymentProviderAdtyBEpusdt,
		EventID:     "bepusdt-writeback-uncertain:" + ext.TradeNo,
		EventType:   "channel_deleted_unknown",
		ReferenceID: ext.TradeNo,
		SessionID:   gwID,
		Reason:      "BEpusdt checkout writeback failed and remote cancel could not be confirmed",
		Error:       errText,
		Payload:     string(payloadBytes),
	}); recErr != nil {
		common.SysError(common.LogText("team bepusdt record writeback uncertain orphan failed trade_no=%s: %s", ext.TradeNo, recErr.Error()))
	}
}
