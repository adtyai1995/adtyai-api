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

	if os.Getenv("ADTY_TELEGRAM_ALLOW_NETWORK") == "1" {
		AdtyTelegramGetMe = adtyTelegramGetMeHTTP
		// 之前这里是空的：`AdtyTelegramSender` 全仓没有任何赋值，于是
		// RetryAdtyTelegram 里的发送分支永远进不去，队列只会一路 attempts+1
		// 直到 dead。开关和 getMe 用的是同一个，避免两个「是否允许联网」的口径。
		AdtyTelegramSender = adtyTelegramSendMessageHTTP
	}
}

func initAdtyPaymentAndMaintenanceHooks() {
	RegisterAdtyPaymentProvider(adtyBEpusdtProvider{})
	RegisterAdtyPaymentProvider(adtyEpayProvider{})

	RegisterAdtyMaintenanceHook("epay-follow-up-query", runAdtyEpayFollowUpQueries)
	RegisterAdtyMaintenanceHook("epay-probe", runAdtyEpayProbes)
	RegisterAdtyMaintenanceHook("hosted-payment-recovery", recoverAdtyHostedPayments)
	RegisterAdtyMaintenanceHook("expire_root_gifts", expireAdtyRootGifts)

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
	model.AdtyAfterTopUpCompleted = func(topUp *model.TopUp, ext *model.AdtyTopupOrder) {
		resetAdtyEpayUnpaid(topUp, ext)
		if ext != nil && ext.IsOwnerMargin() && ext.SiteId > 0 {
			if _, err := ResumePendingAdtyGiftFulfillments(ext.SiteId); err != nil {
				common.SysLog(common.LogText("gift fulfillment: resume after online margin top-up site %d: %s", ext.SiteId, err.Error()))
			}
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
	// Site domains & mail lifecycle
	AdtyLoadCustomDomains = adtyLoadActiveCustomDomains
	AdtyLoadApiOnlyDomains = adtyLoadApiOnlyCustomDomains
	// The close transaction queues the mail batch. The retry worker dispatches it.
	AdtyOnSiteMarkupIncrease = adtyNotifySiteMarkupIncrease
	AdtyOnSiteCostFactorChanged = adtyNotifySiteCostFactor
	AdtyOnSiteClosed = func(site *model.AdtySite) {
		adtyRemoveDomainsOfClosedSite(site)
		adtyRemoveSenderDomainOfClosedSite(site)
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
	AdtySiteClawBackTx = adtySiteClawBackTx
	// R-49: Defer per-request subsite earning projection to the hourly settlement engine so
	// live API requests never lock or write adty_site_wallets (earnings).
	model.AdtyApplySiteEarningTx = func(*gorm.DB, *model.AdtySiteEarningEvent) error { return nil }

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
	model.AdtyAfterTopUpCreditedTx = func(tx *gorm.DB, topUp *model.TopUp, ext *model.AdtyTopupOrder) error {
		if err := adtyReferralAfterCreditTx(tx, topUp, ext); err != nil {
			return err
		}
		if err := adtySiteBonusAfterCreditTx(tx, topUp, ext); err != nil {
			return err
		}
		// R4-006: Record site invite commission (locks earnings -> margin) BEFORE
		// crediting operating principal (locks operating) to preserve canonical wallet lock order.
		if err := adtyRecordSiteInviteCommissionTx(tx, ext); err != nil {
			return err
		}
		return adtyCreditOperatingPrincipalTx(tx, topUp, ext)
	}
	model.AdtyAfterTopUpRefundedTx = func(tx *gorm.DB, topUp *model.TopUp, ext *model.AdtyTopupOrder) error {
		if err := adtyReferralAfterRefundTx(tx, topUp, ext); err != nil {
			return err
		}
		// R6-018: Process site invite commission (locks AdtySiteInviteCommission ->
		// AdtySiteInviteWithdrawal -> earnings -> margin) BEFORE site gift guarantee
		// release (locks earnings -> margin) to preserve canonical lock order.
		if err := adtySiteInviteCommissionAfterRefundTx(tx, ext); err != nil {
			return err
		}
		return adtySiteBonusAfterRefundTx(tx, topUp, ext)
	}
	model.AdtyAfterTopUpRefundCommitted = func(_ *model.TopUp, ext *model.AdtyTopupOrder) {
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
		migrateAdtyLegacyAnnouncementsOnStart,
		startAdtySiteDomainTask,
		startAdtyEdgeCertTask,
		startAdtyEdgeProbeTask,
		startAdtySystemEmailDeliveryTask,
		startAdtyHourlySettlementTask,
		StartAdtyModelProbes,
		startAdtySiteCloseTask,
		startAdtySenderDomainTask,
		startAdtySiteCloseMailRetryTask,
		startAdtySiteMarkupTask,
		startAdtySiteSettlementSheetTask,
		startAdtySiteSettlementTask,
		startAdtySiteTierEvaluationTask,
		startAdtyTelegramDeliveryTask,
		startAdtyTicketNoticeSyncTask,
		startTicketTranslationWorker,
		StartAdtyPendingTicketAttachmentCleanupTask,
		StartAdtyTopUpMaintenance,
		startReferralSettlementTask,
	)
}
