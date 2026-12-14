package service

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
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

	RegisterAdtyMaintenanceHookContext("epay-follow-up-query", runAdtyEpayFollowUpQueriesWithContext)
	RegisterAdtyMaintenanceHookContext("partner-review-mail", retryPartnerReviewMail)
	RegisterAdtyMaintenanceHookContext("withdrawal-overlap", retryAdtyWithdrawalOverlapChecks)
	RegisterAdtyMaintenanceHookContext("epay-probe", runAdtyEpayProbesWithContext)
	RegisterAdtyMaintenanceHookContext("hosted-payment-recovery", recoverAdtyHostedPaymentsWithContext)

	model.AdtyRecordUnpaidTx = recordAdtyEpayUnpaidTx
	// Gift fulfillment resumption for owner margin top-ups runs via initGiftFulfillmentHooks
	// (notifyPendingGiftFulfillmentAfterCredit); only invite coverage is triggered here.
	model.AdtyAfterTopUpCompleted = func(ext *model.PaymentOrder) {
		if ext != nil && ext.SiteId > 0 {
			if ext.IsOwnerMargin() {
				// Auto-tier refresh ran atomically inside creditAdtyOwnerMarginTopUpTx.
				// Perform post-commit cache invalidation & cost-factor notification here.
				if ext.OwnerMarginTierChanged {
					InvalidateAdtySiteCache()
					if ext.OwnerMarginCostFactorChanged {
						if updated, getErr := GetAdtySite(ext.SiteId); getErr == nil && updated != nil {
							adtyNotifySiteCostFactor(updated)
						}
					}
				}
				if err := ResumeAdtySiteInviteCoverage(ext.SiteId, time.Now()); err != nil {
					common.SysLog(common.LogText("site invite coverage: resume after online margin top-up site %d: %s", ext.SiteId, err.Error()))
				}
			} else {
				// Customer top-up increases principal and can trigger an auto-tier upgrade.
				if _, err := RefreshAdtySiteAutoTier(ext.SiteId, time.Now().Unix()); err != nil {
					common.SysLog(common.LogText("site auto tier refresh after top-up site %d: %s", ext.SiteId, err.Error()))
				}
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

	// Financial adjustment, groups, gifts, operating principal, owner margin
	model.AdtyFundFinancialAdjustmentTx = fundAdtyFinancialAdjustmentTx
	model.AdtyOnPostCommitTierRefresh = func(siteIDs []int) {
		now := time.Now().Unix()
		for _, siteID := range siteIDs {
			if siteID <= 0 {
				continue
			}
			if _, err := RefreshAdtySiteAutoTier(siteID, now); err != nil {
				common.SysLog(common.LogText("site tier: post-commit auto tier refresh failed for site %d: %s", siteID, err.Error()))
			}
		}
	}
	model.AdtyOnSiteGroupConfigChanged = InvalidateAdtySiteCache
	model.ValidateAdtyGroupOptionTx = ValidateAdtyGroupOptionTx
	model.AdtyReleaseTopUpReserveTx = ReleaseAdtySiteGiftTx
	initGiftFulfillmentHooks()

	model.AdtyAfterPrincipalSpentTx = adtyDebitOperatingPrincipalTx
	model.AdtyAfterPrincipalRefundedTx = adtyRefundOperatingPrincipalTx
	model.AdtyAfterPrincipalReducedTx = adtyReduceOperatingPrincipalTx
	model.AdtyAfterPrincipalDeltaTx = adtyRecordPrincipalConsumeEventsTx
	model.AdtyReserveSiteInviteFundingTx = reserveAdtySiteInviteFundingTx
	model.AdtyFinalizeSiteInviteFundingTx = finalizeAdtySiteInviteFundingTx
	model.AdtyCreditOwnerMarginTopUpTx = creditAdtyOwnerMarginTopUpTx

	// Site earnings & task billing
	model.AdtyOnTaskBillingLog = adtyRecordTaskBillingEarning
	model.AdtyOnConsumeLog = adtyOnConsumeLog

	// Team lifecycle & billing hooks
	model.AdtyTeamReserveHook = reserveAdtyTeamQuotaHook
	model.AdtyTeamSettleHook = settleAdtyTeamQuotaHook
	model.AdtyPreLockUserDeleteHook = preLockAdtyUserDeleteHook
	model.AdtyForfeitUserAssetsHook = forfeitUserAssetsServiceTx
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
		var siteComm model.ReferralCommission
		if err := model.DB.Select("affiliate_user_id").Where("program_kind = ? AND source_trade_no = ?", model.ReferralProgramSiteInvite, ext.TradeNo).Limit(1).Find(&siteComm).Error; err == nil && siteComm.AffiliateUserId > 0 {
			model.AdtySyncUserQuotaCache(siteComm.AffiliateUserId, "site invite commission clawback")
		}
		var refRows []model.ReferralCommission
		if err := model.DB.Select("affiliate_user_id").Where("program_kind IN ('', ?) AND source_type = ? AND source_trade_no = ?", model.ReferralProgramMain, model.ReferralSourceTopup, ext.TradeNo).Find(&refRows).Error; err == nil {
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
		if ext.SiteId > 0 {
			if _, err := RefreshAdtySiteAutoTier(ext.SiteId, time.Now().Unix()); err != nil {
				common.SysLog(common.LogText("refresh auto tier after top-up refund for site %d: %s", ext.SiteId, err.Error()))
			}
		}
	}
}

func initAdtyVerificationScopes() {
	// Telegram bot & translation credential writes require a browser session, never a PAT.
	accessTokenVerificationScopes[VerificationScopeAdtyNoticeConfigure] = ""

	// Per G.14 #6, all step-up verification scopes require a live browser session, never a PAT.
	accessTokenVerificationScopes[VerificationScopeAdtySiteOwnerManage] = ""
	// Staff customer security actions require a browser session, never a PAT.
	accessTokenVerificationScopes[VerificationScopeAdtyStaffCustomerManage] = ""

	accessTokenVerificationScopes[VerificationScopeAdtyGiftFulfillmentReview] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyTopUpManualComplete] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyPaymentOrphanCredit] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyPaymentOrphanResolve] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyTopUpQuery] = ""
	accessTokenVerificationScopes[VerificationScopeAdtySiteEarningReview] = ""
	accessTokenVerificationScopes[VerificationScopeTaskBillingResolve] = ""
	// High-risk financial approvals, referral admin payouts, and payment routing/channel writes require a browser session, never a PAT.
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteMargin] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteMarginDebit] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteDebtRepayment] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminPartnerLeadApprove] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteCreate] = ""
	accessTokenVerificationScopes[VerificationScopeAdtySiteWithdrawalReview] = ""
	accessTokenVerificationScopes[VerificationScopeAdtySitePartnerReferral] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyEpayChannelWrite] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyEpayChannelStatus] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyPaymentSceneUpdate] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyReferralAdminWrite] = ""
	// High-risk Root control-plane writes require a browser session, never a PAT.
	accessTokenVerificationScopes[VerificationScopeTaskPluginWrite] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminDataRetention] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminPricingPolicy] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminVoucherIssue] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteLifecycle] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteAdjust] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminSiteRemove] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminResellerSettings] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminWithdrawSettings] = ""
	accessTokenVerificationScopes[VerificationScopeAdtyAdminBonusMethodWrite] = ""
}

func initAdtyMasterTasks() {
	adtyMasterTasks = append(adtyMasterTasks,
		startAdtySiteDomainTask,
		startAdtyEdgeCertTask,
		startAdtyEdgeProbeTask,
		startAdtySystemEmailDeliveryTask,
		startAdtyHourlySettlementTask,
		StartAdtyModelProbes,
		startOfficialStatusTask,
		startAdtySiteCloseTask,
		startAdtySiteCloseMailRetryTask,
		startAdtySiteSettlementSheetTask,
		startAdtySiteTierEvaluationTask,
		startAdtySiteCostFactorTask,
		startAdtyTelegramDeliveryTask,
		startAdtyTicketNoticeSyncTask,
		startTicketTranslationWorker,
		StartAdtyPendingTicketAttachmentCleanupTask,
		StartAdtyTopUpMaintenance,
	)
}
