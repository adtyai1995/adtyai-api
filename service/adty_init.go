package service

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

var adtyHooksOnce sync.Once

func init() {
	InitAdtyHooks()
}

// InitAdtyHooks registers all ADTY and referral hooks, providers, scopes, and
// master background tasks in one explicit, deterministic order. Safe to call
// repeatedly.
func InitAdtyHooks() {
	adtyHooksOnce.Do(func() {
		initAdtyRuntimeState()
		initAdtyPaymentAndMaintenanceHooks()
		initAdtySystemTaskHandlers()
		initAdtyDomainHooks()
		initAdtyVerificationScopes()
		initAdtyMasterTasks()
	})
}

func initAdtyRuntimeState() {
	adtyBgMu.Lock()
	if adtyBgCtx == nil {
		adtyBgCtx, adtyBgCancel = context.WithCancel(context.Background())
	}
	adtyBgMu.Unlock()

	adtyImmediateEarningSeq.Store(uint64(time.Now().UnixNano()))
}

// InitAdtyRuntimeEnv applies runtime environment toggles that may be loaded
// from .env after package init() (such as ADTY_TELEGRAM_ALLOW_NETWORK).
// main.go invokes this explicitly after godotenv.Load(".env").
func InitAdtyRuntimeEnv() {
	if os.Getenv("ADTY_TELEGRAM_ALLOW_NETWORK") == "1" {
		AdtyTelegramGetMe = adtyTelegramGetMeHTTP
		AdtyTelegramSender = adtyTelegramSendMessageHTTP
	}
}

func initAdtyPaymentAndMaintenanceHooks() {
	RegisterAdtyPaymentProvider(adtyBEpusdtProvider{})
	RegisterAdtyPaymentProvider(adtyEpayProvider{})

	RegisterAdtyMaintenanceHook("epay-follow-up-query", runAdtyEpayFollowUpQueries)
	RegisterAdtyMaintenanceHook("epay-probe", runAdtyEpayProbes)
	RegisterAdtyMaintenanceHook("hosted-payment-recovery", recoverAdtyHostedPayments)

	model.AdtyOrderExpiredHook = AdtyTopupOrderExpired
	AdtyExpiredHook = func(expired []model.ExpiredAdtyTopUp) {
		tradeNos := make([]string, 0, len(expired))
		for _, item := range expired {
			if item.Provider == model.PaymentProviderAdtyEpay {
				tradeNos = append(tradeNos, item.TradeNo)
			}
		}
		countAdtyEpayUnpaid(tradeNos)
	}
	// Do NOT increment unpaid_streak on user-initiated cancellations (AdtyCanceledHook)
	// so a single user cannot push healthy channels into maintenance via repeated cancel DoS.
	// Gift fulfillment resumption for owner margin top-ups runs via initGiftFulfillmentHooks
	// (notifyPendingGiftFulfillmentAfterCredit); only invite coverage is triggered here.
	model.AdtyAfterTopUpCompleted = func(ext *model.PaymentOrder) {
		resetAdtyEpayUnpaid(ext)
		if ext != nil && ext.IsOwnerMargin() && ext.SiteId > 0 {
			if err := ResumeAdtySiteInviteCoverage(ext.SiteId, time.Now()); err != nil {
				common.SysLog(common.LogText("site invite coverage: resume after online margin top-up site %d: %s", ext.SiteId, err.Error()))
			}
		}
	}
}

func initAdtySystemTaskHandlers() {
	RegisterSystemTaskHandler(adtyChannelWatcherRetryHandler{})
	RegisterSystemTaskHandler(dataRetentionHandler{})
}

func initAdtyDomainHooks() {
	// Register centralized row-lock helper for adty_setting (replaces scattered model init()).
	adty_setting.RegisterBonusLockForUpdate(model.AdtyLockForUpdate)

	// Site domains & mail lifecycle
	AdtyLoadCustomDomains = adtyLoadActiveCustomDomains
	AdtyLoadApiOnlyDomains = adtyLoadApiOnlyCustomDomains
	// The close transaction queues the mail batch. The retry worker dispatches it.
	AdtyOnSiteMarkupIncrease = adtyNotifySiteMarkupIncrease
	AdtyOnSiteCostFactorChanged = adtyNotifySiteCostFactor
	AdtyOnSiteClosed = func(site *model.AdtySite) {
		adtyRemoveDomainsOfClosedSite(site)
	}

	// Financial adjustment, groups, gifts, operating principal, owner margin
	model.AdtyFundFinancialAdjustmentTx = fundAdtyFinancialAdjustmentTx
	model.AdtyOnSiteGroupConfigChanged = InvalidateAdtySiteCache
	model.ValidateAdtyGroupOptionTx = ValidateAdtyGroupOptionTx
	model.AdtyReleaseTopUpReserveTx = ReleaseAdtySiteGiftTx
	initGiftFulfillmentHooks()

	model.AdtyAfterPrincipalSpentTx = adtyDebitOperatingPrincipalTx
	model.AdtyAfterPrincipalRefundedTx = adtyRefundOperatingPrincipalTx
	model.AdtyAfterPrincipalReducedTx = adtyReduceOperatingPrincipalTx
	model.AdtyAfterPrincipalDeltaTx = adtyRecordPrincipalConsumeEventsTx
	model.AdtyCreditOwnerMarginTopUpTx = creditAdtyOwnerMarginTopUpTx

	// Site earnings, markup, risk, settlement, task billing
	AdtyRecordConsumeEarning = adtyRecordConsumeEarning
	model.AdtyOnTaskBillingLog = adtyRecordTaskBillingEarning
	model.AdtyOnConsumeLog = adtyOnConsumeLog
	AdtyCheckSiteCustomerRisk = adtyCheckSiteCustomerRisk

	// Team lifecycle & billing hooks
	model.AdtyTeamReserveHook = reserveAdtyTeamQuotaHook
	model.AdtyTeamSettleHook = settleAdtyTeamQuotaHook
	model.AdtyPreLockUserDeleteHook = preLockAdtyTeamForUserDelete
	model.AdtyBeforeUserDeleteHook = closeAdtyTeamForDeletedLeader
	model.AdtyAfterUserDeleteHook = applyAdtyUserDeleteServicePostEffects
	model.AdtyCreditTeamTopUpTx = creditAdtyTeamTopUpTx

	// Top-up referral & site bonus transaction hooks
	model.AdtyBeforeTopUpCreateTx = prepareAdtyReferralSnapshotTx
	// 入账和退款的事务钩子只有一个，P6 和分站（11.5 的加赠扣减）一起挂上。
	model.AdtyAfterTopUpCreditedTx = func(tx *gorm.DB, ext *model.PaymentOrder) error {
		if err := adtyReferralAfterCreditTx(tx, ext); err != nil {
			return err
		}
		if err := adtySiteBonusAfterCreditTx(tx, ext); err != nil {
			return err
		}
		return adtyCreditOperatingPrincipalTx(tx, ext)
	}
	model.AdtyAfterTopUpRefundedTx = func(tx *gorm.DB, ext *model.PaymentOrder) error {
		if err := adtyReferralAfterRefundTx(tx, ext); err != nil {
			return err
		}
		// R6-018: Process site invite commission (locks AdtySiteInviteCommission ->
		// AdtySiteInviteWithdrawal -> earnings -> margin) BEFORE site gift guarantee
		// release (locks earnings -> margin) to preserve canonical lock order.
		if err := adtySiteInviteCommissionAfterRefundTx(tx, ext); err != nil {
			return err
		}
		return adtySiteBonusAfterRefundTx(tx, ext)
	}
	model.AdtyAfterTopUpRefundCommitted = func(ext *model.PaymentOrder) {
		if ext == nil || strings.TrimSpace(ext.TradeNo) == "" || model.DB == nil {
			return
		}
		var row model.AdtySiteInviteCommission
		if err := model.DB.Select("inviter_id").Where("trade_no = ?", ext.TradeNo).Limit(1).Find(&row).Error; err == nil && row.InviterId > 0 {
			model.AdtySyncUserQuotaCache(row.InviterId, "site invite commission clawback")
		}
		var refRows []model.ReferralCommission
		if err := model.DB.Select("affiliate_user_id").Where("source_type = ? AND source_trade_no = ?", model.ReferralSourceTopup, ext.TradeNo).Find(&refRows).Error; err == nil {
			seen := map[int]struct{}{}
			for _, refRow := range refRows {
				if refRow.AffiliateUserId > 0 {
					if _, dup := seen[refRow.AffiliateUserId]; !dup {
						seen[refRow.AffiliateUserId] = struct{}{}
						model.AdtySyncUserQuotaCache(refRow.AffiliateUserId, "referral commission balance clawback")
					}
				}
			}
		}
	}
}

func initAdtyVerificationScopes() {
	accessTokenVerificationScopes[VerificationScopeAdtyNoticeConfigure] = "option:write"

	// R1-016 / R2-004: Site owner step-up proofs require dedicated site_owner_*:write scopes,
	// resolved per action/target during verification and consumption.
	accessTokenVerificationScopes[VerificationScopeAdtySiteOwnerManage] = AccessTokenResourceSiteOwnerSetting + ":write"
	// Staff customer security actions require a browser session, never a PAT.
	accessTokenVerificationScopes[VerificationScopeAdtyStaffCustomerManage] = ""

	accessTokenVerificationScopes[VerificationScopeAdtyOwnerOrderRefund] = AccessTokenResourceSiteOwnerOrder + ":write"
	accessTokenVerificationScopes[VerificationScopeAdtyOwnerOrderRefundStep] = AccessTokenResourceSiteOwnerOrder + ":write"
	accessTokenVerificationScopes[VerificationScopeAdtyRootGiftGrant] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
	accessTokenVerificationScopes[VerificationScopeAdtyGiftFulfillmentReview] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
	accessTokenVerificationScopes[VerificationScopeAdtyTopUpRefund] = AccessTokenScopeOf(authz.AdtyFinanceRefund)
	accessTokenVerificationScopes[VerificationScopeAdtyTopUpManualComplete] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
	accessTokenVerificationScopes[VerificationScopeAdtyTopUpManualRefundStep] = AccessTokenScopeOf(authz.AdtyFinanceRefund)
	accessTokenVerificationScopes[VerificationScopeAdtyPaymentOrphanCredit] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
	accessTokenVerificationScopes[VerificationScopeAdtyPaymentOrphanResolve] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
	accessTokenVerificationScopes[VerificationScopeAdtyTopUpQuery] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
	accessTokenVerificationScopes[VerificationScopeAdtySiteEarningReview] = AccessTokenScopeOf(authz.AdtyFinanceManualCredit)
}

func initAdtyMasterTasks() {
	adtyMasterTasks = append(adtyMasterTasks,
		startAdtySiteDomainTask,
		startAdtyEdgeCertTask,
		startAdtyEdgeProbeTask,
		startAdtySystemEmailDeliveryTask,
		startAdtyHourlySettlementTask,
		StartAdtyModelProbes,
		startAdtySiteCloseTask,
		startAdtySiteCloseMailRetryTask,
		startAdtySiteSettlementSheetTask,
		startAdtySiteTierEvaluationTask,
		startAdtyTelegramDeliveryTask,
		startAdtyTicketNoticeSyncTask,
		startTicketTranslationWorker,
		StartAdtyPendingTicketAttachmentCleanupTask,
		StartAdtyTopUpMaintenance,
	)
}
