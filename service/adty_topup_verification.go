package service

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
)

// Verification scopes for admin top-up fund writes. These always require
// step-up; there is no amount threshold.
const (
	VerificationScopeAdtyTopUpManualComplete     = "adty.topup.manual_complete"
	VerificationScopeAdtyPaymentOrphanCredit     = "adty.payment_orphan.credit"
	VerificationScopeAdtyPaymentOrphanResolve    = "adty.payment_orphan.resolve"
	VerificationScopeAdtyTopUpQuery              = "adty.topup.query"
	VerificationScopeAdtySiteEarningReview       = "adty.site_earning.review"
	VerificationScopeTaskBillingResolve          = "adty.admin.task_billing_resolve"
	VerificationScopeAdtyGiftFulfillmentReview   = "adty.gift_fulfillment.review"
	VerificationScopeAdtyAdminSiteMargin         = "adty.admin.site_margin"
	VerificationScopeAdtyAdminSiteMarginDebit    = "adty.admin.site_margin_debit"
	VerificationScopeAdtyAdminSiteDebtRepayment  = "adty.admin.site_debt_repayment"
	VerificationScopeAdtyAdminPartnerLeadApprove = "adty.admin.partner_lead_approve"
	VerificationScopeAdtyAdminSiteCreate         = "adty.admin.site_create"
	VerificationScopeAdtySiteWithdrawalReview    = "adty.site_withdrawal.review"
	VerificationScopeAdtySitePartnerReferral     = "adty.site_partner_referral.update"
	VerificationScopeAdtyEpayChannelWrite        = "adty.epay.channel.write"
	VerificationScopeAdtyEpayChannelStatus       = "adty.epay.channel.status"
	VerificationScopeAdtyPaymentSceneUpdate      = "adty.payment_scene.update"
	VerificationScopeAdtyReferralAdminWrite      = "adty.referral.admin.write"
	VerificationScopeAdtyAdminDataRetention      = "adty.admin.data_retention"
	VerificationScopeAdtyAdminPricingPolicy      = "adty.admin.pricing_policy"
	VerificationScopeAdtyAdminVoucherIssue       = "adty.admin.voucher.issue"
	VerificationScopeAdtyAdminSiteLifecycle      = "adty.admin.site.lifecycle"
	VerificationScopeAdtyAdminSiteAdjust         = "adty.admin.site.adjust"
	VerificationScopeAdtyAdminSiteRemove         = "adty.admin.site.remove"
	VerificationScopeAdtyAdminResellerSettings   = "adty.admin.reseller.settings"
	VerificationScopeAdtyAdminWithdrawSettings   = "adty.admin.withdraw.settings"
	VerificationScopeAdtyAdminBonusMethodWrite   = "adty.admin.bonus_method.write"
)

const (
	adtyTopUpTradeNoMaxLen = 255
	adtyTopUpTextMaxLen    = 1024
)

// AdtyTopUpManualCompleteContext binds a manual-credit proof to one order and
// the payment-voucher evidence plus note. The JSON "proof" field is voucher
// evidence, not the X-Security-Proof header.
type AdtyTopUpManualCompleteContext struct {
	TradeNo string `json:"trade_no"`
	Proof   string `json:"proof"`
	Note    string `json:"note"`
}

// AdtyPaymentOrphanCreditContext binds a credit proof to one orphan and note.
type AdtyPaymentOrphanCreditContext struct {
	ID   int64  `json:"id"`
	Note string `json:"note,omitempty"`
}

// AdtyPaymentOrphanResolveContext binds a resolve proof to one orphan review.
type AdtyPaymentOrphanResolveContext struct {
	ID               int64  `json:"id"`
	Status           string `json:"status"`
	TradeNo          string `json:"trade_no,omitempty"`
	ExternalAmount   string `json:"external_amount,omitempty"`
	ExternalCurrency string `json:"external_currency,omitempty"`
	Proof            string `json:"proof,omitempty"`
	Note             string `json:"note,omitempty"`
	DismissalReason  string `json:"dismissal_reason,omitempty"`
}

// AdtyTopUpQueryContext binds a provider-query proof to one trade_no. The
// query may credit a verified payment, so it is always step-up gated.
type AdtyTopUpQueryContext struct {
	TradeNo string `json:"trade_no"`
}

// AdtySiteEarningReviewContext binds a review proof to one earning-root
// decision and the recorded reason.
type AdtySiteEarningReviewContext struct {
	OperationKey   string `json:"operation_key"`
	OriginalCharge string `json:"original_charge"`
	Reason         string `json:"reason"`
}

// AdtyGiftFulfillmentReviewContext binds a review proof to one pending_review
// gift fulfillment record, the action ("approve" or "reject"), and optional note.
type AdtyGiftFulfillmentReviewContext struct {
	ID     int64  `json:"id"`
	Action string `json:"action"`
	Note   string `json:"note,omitempty"`
}

type AdtyAdminSiteMarginContext struct {
	SiteID         int    `json:"site_id"`
	AmountUSD      string `json:"amount_usd"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

// AdtyAdminPartnerLeadApproveContext binds a step-up proof for Root one-click
// partner lead approval, locking all site-creation and initial-margin inputs.
type AdtyAdminPartnerLeadApproveContext struct {
	LeadID           int64  `json:"lead_id"`
	Subdomain        string `json:"subdomain,omitempty"`
	ClearSubdomain   bool   `json:"clear_subdomain,omitempty"`
	RootDomain       string `json:"root_domain,omitempty"`
	TierCode         string `json:"tier_code,omitempty"`
	TierMode         string `json:"tier_mode,omitempty"`
	CostFactor       string `json:"cost_factor,omitempty"`
	ReferrerRate     string `json:"referrer_rate,omitempty"`
	SkipReferrer     bool   `json:"skip_referrer,omitempty"`
	InitialMarginUSD string `json:"initial_margin_usd,omitempty"`
	MarginReason     string `json:"margin_reason,omitempty"`
	ReviewNote       string `json:"review_note,omitempty"`
	IdempotencyKey   string `json:"idempotency_key,omitempty"`
}

// AdtyAdminSiteCreateContext binds a step-up proof for Root manual site creation
// (POST /api/adty/admin/sites), locking all business, pricing, tier, and partner fields.
type AdtyAdminSiteCreateContext struct {
	OwnerUsername    string `json:"owner_username"`
	OwnerEmail       string `json:"owner_email,omitempty"`
	OwnerDisplayName string `json:"owner_display_name,omitempty"`
	Subdomain        string `json:"subdomain,omitempty"`
	RootDomain       string `json:"root_domain,omitempty"`
	CostFactor       string `json:"cost_factor,omitempty"`
	TierCode         string `json:"tier_code,omitempty"`
	TierMode         string `json:"tier_mode,omitempty"`
	ContactInfo      string `json:"contact_info,omitempty"`
	PartnerLeadID    int64  `json:"partner_lead_id,omitempty"`
	ReferrerSiteID   int    `json:"referrer_site_id,omitempty"`
	ReferrerCode     string `json:"referrer_code,omitempty"`
	ReferrerRate     string `json:"referrer_rate,omitempty"`
	IdempotencyKey   string `json:"idempotency_key,omitempty"`
}

type AdtySiteWithdrawalReviewContext struct {
	ID      int64  `json:"id"`
	Action  string `json:"action"`
	Attempt int    `json:"attempt_number,omitempty"`
	Reason  string `json:"reason,omitempty"`
	TxID    string `json:"tx_id,omitempty"`
	Proof   string `json:"proof,omitempty"`
}

type AdtySitePartnerReferralContext struct {
	SiteID             int    `json:"site_id"`
	BindReferrerSiteId int    `json:"bind_referrer_site_id,omitempty"`
	BindReferrerCode   string `json:"bind_referrer_code,omitempty"`
	RatePercent        string `json:"rate_percent,omitempty"`
	ClearRate          bool   `json:"clear_rate,omitempty"`
	Stop               bool   `json:"stop,omitempty"`
	VoidPending        bool   `json:"void_pending,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

// AdtyEpayChannelWriteContext binds a step-up proof for high-risk Root epay channel mutations.
type AdtyEpayChannelWriteContext struct {
	ChannelID int    `json:"channel_id,omitempty"`
	Action    string `json:"action"`
}

// AdtyEpayChannelStatusContext binds a step-up proof for epay channel status toggles
// (authorized for Root and admins holding adty_payment:operate).
type AdtyEpayChannelStatusContext struct {
	ChannelID int    `json:"channel_id"`
	Status    string `json:"status"`
}

// AdtyPaymentSceneUpdateContext binds a step-up proof for payment scene routing updates.
type AdtyPaymentSceneUpdateContext struct {
	ExpectedVersion int64 `json:"expected_version"`
}

// AdtyReferralAdminWriteContext binds a step-up proof for main-site referral admin
// and closed-site legacy commission withdrawal mutations.
type AdtyReferralAdminWriteContext struct {
	Action   string `json:"action"`
	TargetID int64  `json:"target_id,omitempty"`
}

// AdtyAdminDataRetentionContext binds a step-up proof for Root data-retention policy updates.
type AdtyAdminDataRetentionContext struct {
	Action string `json:"action"`
}

// AdtyAdminPricingPolicyContext binds a step-up proof for Root model pricing, ratio reset,
// request policy, and team agreement-price updates.
type AdtyAdminPricingPolicyContext struct {
	Action             string `json:"action"`
	TargetID           int64  `json:"target_id,omitempty"`
	ModelIDs           []int  `json:"model_ids,omitempty"`
	RemoveFromChannels *bool  `json:"remove_from_channels,omitempty"`
}

type AdtyAdminSiteRemoveContext struct {
	Action   string `json:"action"`
	TargetID int64  `json:"target_id"`
	Reason   string `json:"reason"`
}

func AdtyAdminSiteRemoveOperation(action string, targetID int64, reason string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminSiteRemoveContext{Action: action, TargetID: targetID, Reason: strings.TrimSpace(reason)})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteRemove, Context: payload}
}

// AdtyAdminVoucherIssueContext binds a step-up proof for Root voucher issuance,
// issuance limit updates, and voucher freeze/cancel operations.
type AdtyAdminVoucherIssueContext struct {
	Action            string `json:"action"`
	VoucherID         int64  `json:"voucher_id,omitempty"`
	Purpose           string `json:"purpose,omitempty"`
	SiteID            int    `json:"site_id,omitempty"`
	DesignatedOwnerID int    `json:"designated_owner_id,omitempty"`
	AmountUSD         string `json:"amount_usd,omitempty"`
	Count             int    `json:"count,omitempty"`
	LimitUSD          string `json:"limit_usd,omitempty"`
}

// AdtyAdminSiteLifecycleContext binds a step-up proof for Root site create/close/delete,
// application review, tier & tier-principal updates, and commission-margin toggles.
type AdtyAdminSiteLifecycleContext struct {
	SiteID   int    `json:"site_id"`
	Action   string `json:"action"`
	HoldCode string `json:"hold_code,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// AdtyAdminResellerSettingsContext binds a step-up proof for Root reseller settings updates.
type AdtyAdminResellerSettingsContext struct {
	Action string `json:"action"`
}

// AdtyAdminWithdrawSettingsContext binds a step-up proof for Root withdrawal rules updates.
type AdtyAdminWithdrawSettingsContext struct {
	Action string `json:"action"`
}

// AdtyAdminBonusMethodWriteContext binds a step-up proof for Root bonus-method rate and margin-fill writes.
type AdtyAdminBonusMethodWriteContext struct {
	SiteID int    `json:"site_id"`
	Action string `json:"action"`
}

var adtyTopUpVerificationPermissions = map[string]authz.Permission{
	VerificationScopeAdtyGiftFulfillmentReview: authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyAdminSiteMargin:       authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyAdminSiteMarginDebit:  authz.AdtyFinanceManualCredit,
	VerificationScopeAdtySiteWithdrawalReview:  authz.AdtyFinanceManualCredit,
	VerificationScopeAdtySitePartnerReferral:   authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyPaymentSceneUpdate:    authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyEpayChannelStatus:     authz.AdtyPaymentOperate,
	VerificationScopeAdtyTopUpManualComplete:   authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyPaymentOrphanCredit:   authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyPaymentOrphanResolve:  authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyTopUpQuery:            authz.AdtyFinanceManualCredit,
	VerificationScopeAdtySiteEarningReview:     authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyAdminSiteAdjust:       authz.AdtySiteAdjust,
	VerificationScopeAdtyAdminSiteRemove:       authz.AdtySiteDelete,
}

func adtyIsRootControlPlaneVerificationScope(scope string) bool {
	switch scope {
	case VerificationScopeAdtyEpayChannelWrite,
		VerificationScopeAdtyAdminSiteDebtRepayment,
		VerificationScopeAdtySiteEarningReview,
		VerificationScopeTaskBillingResolve,
		VerificationScopeAdtyAdminDataRetention,
		VerificationScopeAdtyAdminPricingPolicy,
		VerificationScopeAdtyAdminPartnerLeadApprove,
		VerificationScopeAdtyAdminSiteCreate,
		VerificationScopeAdtyAdminVoucherIssue,
		VerificationScopeAdtyAdminSiteLifecycle,
		VerificationScopeAdtyAdminResellerSettings,
		VerificationScopeAdtyAdminWithdrawSettings,
		VerificationScopeAdtyAdminBonusMethodWrite:
		return true
	default:
		return false
	}
}

func adtyIsTopUpVerificationScope(scope string) bool {
	if scope == VerificationScopeAdtyReferralAdminWrite ||
		adtyIsRootControlPlaneVerificationScope(scope) {
		return true
	}
	_, ok := adtyTopUpVerificationPermissions[scope]
	return ok
}

func adtyTopUpVerificationForbidden(identity AuthIdentity, role int, scope string) bool {
	if adtyIsRootControlPlaneVerificationScope(scope) {
		return role != common.RoleRootUser
	}
	if scope == VerificationScopeAdtyReferralAdminWrite {
		if role == common.RoleRootUser {
			return false
		}
		if role < common.RoleAdminUser {
			return true
		}
		return !AdtyAdminRoleCan(identity.UserID, role, authz.AdtyReferralReview) &&
			!AdtyAdminRoleCan(identity.UserID, role, authz.AdtyReferralPayout) &&
			!AdtyAdminRoleCan(identity.UserID, role, authz.AdtyReferralAdjust) &&
			!AdtyAdminRoleCan(identity.UserID, role, authz.AdtyReferralSettings)
	}
	switch scope {
	case VerificationScopeAdtyGiftFulfillmentReview,
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtyAdminSiteMarginDebit,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyPaymentSceneUpdate:
		return role != common.RoleRootUser
	}
	permission, ok := adtyTopUpVerificationPermissions[scope]
	if !ok {
		return false
	}
	return role < common.RoleAdminUser || !AdtyAdminRoleCan(identity.UserID, role, permission)
}

// adtyBindTopUpOperation validates and normalizes a finance write context
// for BindVerificationOperation.
func adtyBindTopUpOperation(scope string, fields map[string]common.RawMessage, raw common.RawMessage) (any, bool) {
	switch scope {
	case VerificationScopeAdtyAdminSiteDebtRepayment:
		var context struct {
			SiteID int `json:"site_id"`
			AdtyClosedSiteDebtRepaymentRequest
		}
		if common.Unmarshal(raw, &context) != nil || context.SiteID <= 0 || len(fields) != 5 || fields["site_id"] == nil || fields["proof"] == nil || fields["reason"] == nil || fields["idempotency_key"] == nil || fields["allocations"] == nil {
			return nil, false
		}
		request, err := NormalizeAdtyDebtRepaymentRequest(context.AdtyClosedSiteDebtRepaymentRequest)
		if err != nil {
			return nil, false
		}
		context.AdtyClosedSiteDebtRepaymentRequest = request
		return context, true
	case VerificationScopeAdtyAdminSiteRemove:
		var context AdtyAdminSiteRemoveContext
		if len(fields) != 3 || common.Unmarshal(raw, &context) != nil || context.TargetID <= 0 {
			return nil, false
		}
		for _, key := range []string{"action", "target_id", "reason"} {
			if fields[key] == nil || isJSONNullRaw(fields[key]) {
				return nil, false
			}
		}
		context.Reason = strings.TrimSpace(context.Reason)
		if (context.Action != "domain_disable" && context.Action != "notice_clear") || utf8.RuneCountInString(context.Reason) > 1024 {
			return nil, false
		}
		if context.Action == "domain_disable" && context.Reason != "" {
			return nil, false
		}
		return context, true
	case VerificationScopeTaskBillingResolve:
		var context model.TaskBillingResolutionRequest
		if len(fields) != 8 || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for _, field := range []string{"task_id", "operation_key", "decision", "final_quota", "reason", "evidence", "expected_fingerprint", "idempotency_key"} {
			if fields[field] == nil || isJSONNullRaw(fields[field]) {
				return nil, false
			}
		}
		context.Reason, context.Evidence, context.IdempotencyKey = strings.TrimSpace(context.Reason), strings.TrimSpace(context.Evidence), strings.TrimSpace(context.IdempotencyKey)
		if !validTaskBillingResolutionRequest(context) {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyTopUpManualComplete:
		var context AdtyTopUpManualCompleteContext
		if len(fields) != 3 || fields["trade_no"] == nil || fields["proof"] == nil || fields["note"] == nil || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.TradeNo = strings.TrimSpace(context.TradeNo)
		context.Proof = strings.TrimSpace(context.Proof)
		context.Note = strings.TrimSpace(context.Note)
		if context.TradeNo == "" || len(context.TradeNo) > adtyTopUpTradeNoMaxLen ||
			context.Proof == "" || len(context.Proof) > adtyTopUpTextMaxLen ||
			context.Note == "" || len(context.Note) > adtyTopUpTextMaxLen {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyPaymentOrphanCredit:
		var context AdtyPaymentOrphanCreditContext
		if common.Unmarshal(raw, &context) != nil || fields["id"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "id", "note":
			default:
				return nil, false
			}
		}
		context.Note = strings.TrimSpace(context.Note)
		if context.ID <= 0 || len(context.Note) > adtyTopUpTextMaxLen {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyPaymentOrphanResolve:
		var context AdtyPaymentOrphanResolveContext
		if common.Unmarshal(raw, &context) != nil || fields["id"] == nil || fields["status"] == nil {
			return nil, false
		}
		allowed := map[string]struct{}{
			"id": {}, "status": {}, "trade_no": {}, "external_amount": {},
			"external_currency": {}, "proof": {}, "note": {}, "dismissal_reason": {},
		}
		for key := range fields {
			if _, ok := allowed[key]; !ok {
				return nil, false
			}
		}
		context.Status = strings.TrimSpace(context.Status)
		context.TradeNo = strings.TrimSpace(context.TradeNo)
		context.ExternalAmount = strings.TrimSpace(context.ExternalAmount)
		context.ExternalCurrency = strings.ToUpper(strings.TrimSpace(context.ExternalCurrency))
		context.Proof = strings.TrimSpace(context.Proof)
		context.Note = strings.TrimSpace(context.Note)
		context.DismissalReason = strings.TrimSpace(context.DismissalReason)
		if context.ID <= 0 || context.Status == "" ||
			len(context.TradeNo) > adtyTopUpTradeNoMaxLen ||
			len(context.Proof) > 512 || len(context.Note) > 2000 ||
			len(context.DismissalReason) > adtyTopUpTextMaxLen ||
			len(context.ExternalCurrency) > 16 {
			return nil, false
		}
		if context.ExternalAmount != "" {
			amount, err := common.ParseBoundedDecimalString(context.ExternalAmount, 12, 8)
			if err != nil {
				return nil, false
			}
			context.ExternalAmount = amount.String()
		}
		return context, true
	case VerificationScopeAdtyTopUpQuery:
		var context AdtyTopUpQueryContext
		if len(fields) != 1 || fields["trade_no"] == nil || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.TradeNo = strings.TrimSpace(context.TradeNo)
		if context.TradeNo == "" || len(context.TradeNo) > adtyTopUpTradeNoMaxLen {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtySiteEarningReview:
		var context AdtySiteEarningReviewContext
		if len(fields) != 3 || fields["operation_key"] == nil || fields["original_charge"] == nil || fields["reason"] == nil || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.OperationKey = strings.TrimSpace(context.OperationKey)
		context.OriginalCharge = strings.TrimSpace(context.OriginalCharge)
		context.Reason = strings.TrimSpace(context.Reason)
		if context.OperationKey == "" || len(context.OperationKey) > adtyTopUpTradeNoMaxLen ||
			len(context.Reason) == 0 || len(context.Reason) > adtyTopUpTextMaxLen {
			return nil, false
		}
		switch context.OriginalCharge {
		case "released", "skipped":
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyGiftFulfillmentReview:
		var context AdtyGiftFulfillmentReviewContext
		if common.Unmarshal(raw, &context) != nil || fields["id"] == nil || fields["action"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "id", "action", "note":
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		context.Note = strings.TrimSpace(context.Note)
		if context.ID <= 0 || len(context.Note) > adtyTopUpTextMaxLen {
			return nil, false
		}
		switch context.Action {
		case "approve", "reject":
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminSiteMargin, VerificationScopeAdtyAdminSiteMarginDebit:
		var context AdtyAdminSiteMarginContext
		if common.Unmarshal(raw, &context) != nil || fields["site_id"] == nil || fields["amount_usd"] == nil || fields["reason"] == nil || fields["idempotency_key"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "site_id", "amount_usd", "reason", "idempotency_key":
			default:
				return nil, false
			}
		}
		amount, err := common.ParseBoundedDecimalString(context.AmountUSD, 12, 8)
		if err != nil || !amount.IsPositive() {
			return nil, false
		}
		context.AmountUSD = amount.String()
		context.Reason = strings.TrimSpace(context.Reason)
		context.IdempotencyKey = strings.TrimSpace(context.IdempotencyKey)
		if context.SiteID <= 0 || context.Reason == "" || len(context.Reason) > adtyTopUpTextMaxLen || context.IdempotencyKey == "" || len(context.IdempotencyKey) > 255 {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtySiteWithdrawalReview:
		var context AdtySiteWithdrawalReviewContext
		if common.Unmarshal(raw, &context) != nil || fields["id"] == nil || fields["action"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "id", "action", "attempt_number", "reason", "tx_id", "proof":
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		context.Reason = strings.TrimSpace(context.Reason)
		context.TxID = strings.TrimSpace(context.TxID)
		context.Proof = strings.TrimSpace(context.Proof)
		if context.ID <= 0 || len(context.Reason) > adtyTopUpTextMaxLen || len(context.TxID) > 255 || len(context.Proof) > 1024 {
			return nil, false
		}
		switch context.Action {
		case "paying", "recall", "reject", "paid":
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtySitePartnerReferral:
		var context AdtySitePartnerReferralContext
		if common.Unmarshal(raw, &context) != nil || fields["site_id"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "site_id", "bind_referrer_site_id", "bind_referrer_code", "rate_percent", "clear_rate", "stop", "void_pending", "reason":
			default:
				return nil, false
			}
		}
		context.BindReferrerCode = strings.ToUpper(strings.TrimSpace(context.BindReferrerCode))
		context.RatePercent = strings.TrimSpace(context.RatePercent)
		context.Reason = strings.TrimSpace(context.Reason)
		if context.SiteID <= 0 || len(context.BindReferrerCode) > 64 || len(context.RatePercent) > 32 || utf8.RuneCountInString(context.Reason) > adtyTopUpTextMaxLen {
			return nil, false
		}
		if context.RatePercent != "" {
			d, err := common.ParseBoundedDecimalString(context.RatePercent, 6, 6)
			if err != nil || d.IsNegative() {
				return nil, false
			}
			context.RatePercent = d.String()
		}
		return context, true
	case VerificationScopeAdtyEpayChannelWrite:
		var context AdtyEpayChannelWriteContext
		if common.Unmarshal(raw, &context) != nil || fields["action"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "channel_id", "action":
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		switch context.Action {
		case "create":
			if context.ChannelID != 0 {
				return nil, false
			}
		case "update", "delete", "replace", "revoke":
			if context.ChannelID <= 0 {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyEpayChannelStatus:
		var context AdtyEpayChannelStatusContext
		if len(fields) != 2 || fields["channel_id"] == nil || fields["status"] == nil || isJSONNullRaw(fields["channel_id"]) || isJSONNullRaw(fields["status"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.Status = strings.ToLower(strings.TrimSpace(context.Status))
		if context.ChannelID <= 0 {
			return nil, false
		}
		switch context.Status {
		case "enabled", "disabled", "maintenance":
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyPaymentSceneUpdate:
		var context AdtyPaymentSceneUpdateContext
		if len(fields) != 1 || fields["expected_version"] == nil || common.Unmarshal(raw, &context) != nil || context.ExpectedVersion < 0 {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyReferralAdminWrite:
		var context AdtyReferralAdminWriteContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "action", "target_id":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		switch context.Action {
		case "settings.update", "settlements.run":
			if context.TargetID != 0 {
				return nil, false
			}
		case "closed_site_withdrawal.review",
			"closed_site_withdrawal.failed",
			"closed_site_withdrawal.paid",
			"withdrawal.review",
			"withdrawal.pay",
			"affiliate.update",
			"commission.release",
			"commission.void":
			if context.TargetID <= 0 {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminDataRetention:
		var context AdtyAdminDataRetentionContext
		if len(fields) != 1 || fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		if context.Action != "update" {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminPricingPolicy:
		var context AdtyAdminPricingPolicyContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "action", "target_id", "model_ids", "remove_from_channels":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		if context.Action != "model_pricing_delete" && (fields["model_ids"] != nil || fields["remove_from_channels"] != nil) {
			return nil, false
		}
		switch context.Action {
		case "model_pricing_delete":
			if context.TargetID != 0 || len(context.ModelIDs) == 0 || len(context.ModelIDs) > 1000 || context.RemoveFromChannels == nil {
				return nil, false
			}
			for _, id := range context.ModelIDs {
				if id <= 0 {
					return nil, false
				}
			}
			slices.Sort(context.ModelIDs)
			context.ModelIDs = slices.Compact(context.ModelIDs)
		case "model_pricing", "reset_model_ratio", "request_policy",
			"group_create", "group_update", "group_delete", "group_migrate",
			"team_create", "team_registration_create", "site_referral_batch_policy":
			if context.TargetID != 0 {
				return nil, false
			}
		case "team_agreement_price", "team_registration_revoke", "anomaly_disposition_review", "partner_lead_reject", "partner_commission_void":
			if context.TargetID <= 0 {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminPartnerLeadApprove:
		var context AdtyAdminPartnerLeadApproveContext
		if fields["lead_id"] == nil || isJSONNullRaw(fields["lead_id"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "lead_id", "subdomain", "clear_subdomain", "root_domain", "tier_code", "tier_mode",
				"cost_factor", "referrer_rate", "skip_referrer", "initial_margin_usd", "margin_reason", "review_note", "idempotency_key":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Subdomain = strings.ToLower(strings.TrimSpace(context.Subdomain))
		context.RootDomain = strings.ToLower(strings.TrimSpace(context.RootDomain))
		context.TierCode = strings.TrimSpace(context.TierCode)
		context.TierMode = strings.ToLower(strings.TrimSpace(context.TierMode))
		context.CostFactor = strings.TrimSpace(context.CostFactor)
		context.ReferrerRate = strings.TrimSpace(context.ReferrerRate)
		context.InitialMarginUSD = strings.TrimSpace(context.InitialMarginUSD)
		context.MarginReason = strings.TrimSpace(context.MarginReason)
		context.ReviewNote = strings.TrimSpace(context.ReviewNote)
		context.IdempotencyKey = strings.TrimSpace(context.IdempotencyKey)
		if context.LeadID <= 0 || len(context.Subdomain) > 64 || len(context.RootDomain) > 128 ||
			len(context.TierCode) > 32 || len(context.TierMode) > 16 ||
			utf8.RuneCountInString(context.MarginReason) > 200 || utf8.RuneCountInString(context.ReviewNote) > 1000 ||
			len(context.IdempotencyKey) > 64 {
			return nil, false
		}
		if context.ClearSubdomain && context.Subdomain != "" {
			return nil, false
		}
		if context.TierMode != "" && context.TierMode != "auto" && context.TierMode != "manual" {
			return nil, false
		}
		if context.CostFactor != "" {
			d, err := common.ParseBoundedDecimalString(context.CostFactor, 6, 6)
			if err != nil || !d.IsPositive() {
				return nil, false
			}
			context.CostFactor = d.String()
		}
		if context.ReferrerRate != "" {
			d, err := common.ParseBoundedDecimalString(context.ReferrerRate, 6, 6)
			if err != nil || d.IsNegative() {
				return nil, false
			}
			context.ReferrerRate = d.String()
		}
		if context.InitialMarginUSD != "" {
			d, err := common.ParseBoundedDecimalString(context.InitialMarginUSD, 12, 8)
			if err != nil || d.IsNegative() {
				return nil, false
			}
			if d.IsZero() {
				context.InitialMarginUSD = ""
			} else {
				context.InitialMarginUSD = d.String()
			}
		}
		return context, true
	case VerificationScopeAdtyAdminSiteCreate:
		var context AdtyAdminSiteCreateContext
		if fields["owner_username"] == nil || isJSONNullRaw(fields["owner_username"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "owner_username", "owner_email", "owner_display_name", "subdomain", "root_domain",
				"cost_factor", "tier_code", "tier_mode", "contact_info",
				"partner_lead_id", "referrer_site_id", "referrer_code", "referrer_rate", "idempotency_key":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.OwnerUsername = strings.TrimSpace(context.OwnerUsername)
		context.OwnerEmail = strings.ToLower(strings.TrimSpace(context.OwnerEmail))
		context.OwnerDisplayName = strings.TrimSpace(context.OwnerDisplayName)
		context.Subdomain = strings.ToLower(strings.TrimSpace(context.Subdomain))
		context.RootDomain = strings.ToLower(strings.TrimSpace(context.RootDomain))
		context.CostFactor = strings.TrimSpace(context.CostFactor)
		context.TierCode = strings.TrimSpace(context.TierCode)
		context.TierMode = strings.ToLower(strings.TrimSpace(context.TierMode))
		context.ContactInfo = strings.TrimSpace(context.ContactInfo)
		context.ReferrerCode = strings.ToUpper(strings.TrimSpace(context.ReferrerCode))
		context.ReferrerRate = strings.TrimSpace(context.ReferrerRate)
		context.IdempotencyKey = strings.TrimSpace(context.IdempotencyKey)
		if context.OwnerUsername == "" || len(context.OwnerUsername) > 64 || len(context.OwnerEmail) > 128 ||
			utf8.RuneCountInString(context.OwnerDisplayName) > 64 || len(context.Subdomain) > 64 ||
			len(context.RootDomain) > 128 || len(context.TierCode) > 32 || len(context.TierMode) > 16 ||
			utf8.RuneCountInString(context.ContactInfo) > 256 || context.PartnerLeadID < 0 ||
			context.ReferrerSiteID < 0 || len(context.ReferrerCode) > 64 || len(context.IdempotencyKey) > 64 {
			return nil, false
		}
		if context.TierMode != "" && context.TierMode != "auto" && context.TierMode != "manual" {
			return nil, false
		}
		if context.CostFactor != "" {
			d, err := common.ParseBoundedDecimalString(context.CostFactor, 6, 6)
			if err != nil || !d.IsPositive() {
				return nil, false
			}
			context.CostFactor = d.String()
		}
		if context.ReferrerRate != "" {
			d, err := common.ParseBoundedDecimalString(context.ReferrerRate, 6, 6)
			if err != nil || d.IsNegative() {
				return nil, false
			}
			context.ReferrerRate = d.String()
		}
		return context, true
	case VerificationScopeAdtyAdminVoucherIssue:
		var context AdtyAdminVoucherIssueContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "action", "voucher_id", "purpose", "site_id", "designated_owner_id", "amount_usd", "count", "limit_usd":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		context.Purpose = strings.ToLower(strings.TrimSpace(context.Purpose))
		context.AmountUSD = strings.TrimSpace(context.AmountUSD)
		context.LimitUSD = strings.TrimSpace(context.LimitUSD)
		switch context.Action {
		case "issue":
			if context.VoucherID != 0 || context.LimitUSD != "" || context.SiteID < 0 || context.DesignatedOwnerID < 0 || context.Count <= 0 || context.Count > 1000 {
				return nil, false
			}
			if context.Purpose != "main_user" && context.Purpose != "site_margin" {
				return nil, false
			}
			amount, err := common.ParseBoundedDecimalString(context.AmountUSD, 12, 2)
			if err != nil || !amount.IsPositive() {
				return nil, false
			}
			context.AmountUSD = amount.String()
		case "limit":
			if context.VoucherID != 0 || context.Purpose != "" || context.SiteID != 0 || context.DesignatedOwnerID != 0 || context.AmountUSD != "" || context.Count != 0 {
				return nil, false
			}
			limit, err := common.ParseBoundedDecimalString(context.LimitUSD, 12, 8)
			if err != nil || limit.IsNegative() {
				return nil, false
			}
			context.LimitUSD = limit.String()
		case "freeze", "cancel":
			if context.VoucherID <= 0 || context.Purpose != "" || context.SiteID != 0 || context.DesignatedOwnerID != 0 || context.AmountUSD != "" || context.Count != 0 || context.LimitUSD != "" {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminSiteLifecycle:
		var context AdtyAdminSiteLifecycleContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "site_id", "action", "hold_code", "reason":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		context.HoldCode, context.Reason = strings.TrimSpace(context.HoldCode), strings.TrimSpace(context.Reason)
		if context.Action != "settlement_resume" && (context.HoldCode != "" || context.Reason != "") {
			return nil, false
		}
		if context.Action == "settlement_resume" && context.HoldCode != "" {
			switch context.HoldCode {
			case model.AdtyHoldOperatingShortfall, model.AdtyHoldEarningReview, model.AdtyHoldUsageMismatch:
			case model.AdtyHoldLegacyManual:
				if context.Reason == "" {
					return nil, false
				}
			default:
				return nil, false
			}
			if len(context.Reason) > 2000 {
				return nil, false
			}
		}
		if context.Action == "settlement_resume" && context.HoldCode == "" && context.Reason != "" {
			return nil, false
		}
		switch context.Action {
		case "tiers_update", "hourly_settlement_run":
			if context.SiteID != 0 {
				return nil, false
			}
		case "close", "delete", "review", "tier", "tier_principal", "commission_margin", "close_mail_resolve", "settlement_resume":
			if context.SiteID <= 0 {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminSiteAdjust:
		var context AdtyAdminSiteLifecycleContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "site_id", "action":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		switch context.Action {
		case "adjust":
			if context.SiteID <= 0 {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminResellerSettings:
		var context AdtyAdminResellerSettingsContext
		if len(fields) != 1 || fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		if context.Action != "update" {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminWithdrawSettings:
		var context AdtyAdminWithdrawSettingsContext
		if len(fields) != 1 || fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		if context.Action != "update" {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyAdminBonusMethodWrite:
		var context AdtyAdminBonusMethodWriteContext
		if fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		for key, rawVal := range fields {
			switch key {
			case "site_id", "action":
				if isJSONNullRaw(rawVal) {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		switch context.Action {
		case "main_rates":
			if context.SiteID != 0 {
				return nil, false
			}
		case "margin_fill":
			if context.SiteID <= 0 {
				return nil, false
			}
		default:
			return nil, false
		}
		return context, true
	default:
		return nil, false
	}
}

// AdtyTopUpManualCompleteOperation builds the step-up operation for a manual
// top-up credit. proof is the payment-voucher evidence string.
func AdtyTopUpManualCompleteOperation(tradeNo, proof, note string) VerificationOperation {
	payload, _ := common.Marshal(AdtyTopUpManualCompleteContext{TradeNo: tradeNo, Proof: proof, Note: note})
	return VerificationOperation{Scope: VerificationScopeAdtyTopUpManualComplete, Context: payload}
}

// AdtyPaymentOrphanCreditOperation builds the step-up operation for crediting
// a payment orphan.
func AdtyPaymentOrphanCreditOperation(id int64, note string) VerificationOperation {
	payload, _ := common.Marshal(AdtyPaymentOrphanCreditContext{ID: id, Note: note})
	return VerificationOperation{Scope: VerificationScopeAdtyPaymentOrphanCredit, Context: payload}
}

// AdtyPaymentOrphanResolveOperation builds the step-up operation for one
// payment-orphan review request.
func AdtyPaymentOrphanResolveOperation(id int64, status, tradeNo, externalAmount, externalCurrency, proof, note, dismissalReason string) VerificationOperation {
	payload, _ := common.Marshal(AdtyPaymentOrphanResolveContext{
		ID: id, Status: status, TradeNo: tradeNo, ExternalAmount: externalAmount,
		ExternalCurrency: externalCurrency, Proof: proof, Note: note, DismissalReason: dismissalReason,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyPaymentOrphanResolve, Context: payload}
}

// AdtyTopUpQueryOperation builds the step-up operation for a provider query
// that may credit a verified payment.
func AdtyTopUpQueryOperation(tradeNo string) VerificationOperation {
	payload, _ := common.Marshal(AdtyTopUpQueryContext{TradeNo: tradeNo})
	return VerificationOperation{Scope: VerificationScopeAdtyTopUpQuery, Context: payload}
}

func AdtySiteEarningReviewOperation(operationKey, originalCharge, reason string) VerificationOperation {
	payload, _ := common.Marshal(AdtySiteEarningReviewContext{
		OperationKey:   strings.TrimSpace(operationKey),
		OriginalCharge: strings.TrimSpace(originalCharge),
		Reason:         strings.TrimSpace(reason),
	})
	return VerificationOperation{Scope: VerificationScopeAdtySiteEarningReview, Context: payload}
}

func TaskBillingResolveOperation(request model.TaskBillingResolutionRequest) VerificationOperation {
	payload, _ := common.Marshal(request)
	return VerificationOperation{Scope: VerificationScopeTaskBillingResolve, Context: payload}
}

// AdtyGiftFulfillmentReviewOperation builds the step-up operation for reviewing
// a pending_review gift fulfillment record.
func AdtyGiftFulfillmentReviewOperation(id int64, action, note string) VerificationOperation {
	payload, _ := common.Marshal(AdtyGiftFulfillmentReviewContext{
		ID:     id,
		Action: strings.ToLower(strings.TrimSpace(action)),
		Note:   strings.TrimSpace(note),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyGiftFulfillmentReview, Context: payload}
}

func AdtyAdminSiteMarginOperation(siteID int, amountUSD, reason, idempotencyKey string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminSiteMarginContext{
		SiteID:         siteID,
		AmountUSD:      strings.TrimSpace(amountUSD),
		Reason:         strings.TrimSpace(reason),
		IdempotencyKey: strings.TrimSpace(idempotencyKey),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteMargin, Context: payload}
}

func AdtyAdminSiteDebtRepaymentOperation(siteID int, request AdtyClosedSiteDebtRepaymentRequest) VerificationOperation {
	payload, _ := common.Marshal(struct {
		SiteID int `json:"site_id"`
		AdtyClosedSiteDebtRepaymentRequest
	}{SiteID: siteID, AdtyClosedSiteDebtRepaymentRequest: request})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteDebtRepayment, Context: payload}
}

func AdtyAdminSiteMarginDebitOperation(siteID int, amountUSD, reason, idempotencyKey string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminSiteMarginContext{
		SiteID:         siteID,
		AmountUSD:      strings.TrimSpace(amountUSD),
		Reason:         strings.TrimSpace(reason),
		IdempotencyKey: strings.TrimSpace(idempotencyKey),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteMarginDebit, Context: payload}
}

func AdtyAdminPartnerLeadApproveOperation(ctx AdtyAdminPartnerLeadApproveContext) VerificationOperation {
	norm := AdtyAdminPartnerLeadApproveContext{
		LeadID:           ctx.LeadID,
		Subdomain:        strings.ToLower(strings.TrimSpace(ctx.Subdomain)),
		ClearSubdomain:   ctx.ClearSubdomain,
		RootDomain:       strings.ToLower(strings.TrimSpace(ctx.RootDomain)),
		TierCode:         strings.TrimSpace(ctx.TierCode),
		TierMode:         strings.ToLower(strings.TrimSpace(ctx.TierMode)),
		CostFactor:       strings.TrimSpace(ctx.CostFactor),
		ReferrerRate:     strings.TrimSpace(ctx.ReferrerRate),
		SkipReferrer:     ctx.SkipReferrer,
		InitialMarginUSD: strings.TrimSpace(ctx.InitialMarginUSD),
		MarginReason:     strings.TrimSpace(ctx.MarginReason),
		ReviewNote:       strings.TrimSpace(ctx.ReviewNote),
		IdempotencyKey:   strings.TrimSpace(ctx.IdempotencyKey),
	}
	if norm.CostFactor != "" {
		if d, err := common.ParseBoundedDecimalString(norm.CostFactor, 6, 6); err == nil {
			norm.CostFactor = d.String()
		}
	}
	if norm.ReferrerRate != "" {
		if d, err := common.ParseBoundedDecimalString(norm.ReferrerRate, 6, 6); err == nil {
			norm.ReferrerRate = d.String()
		}
	}
	if norm.InitialMarginUSD != "" {
		if d, err := common.ParseBoundedDecimalString(norm.InitialMarginUSD, 12, 8); err == nil {
			if d.IsZero() {
				norm.InitialMarginUSD = ""
			} else {
				norm.InitialMarginUSD = d.String()
			}
		}
	}
	payload, _ := common.Marshal(norm)
	return VerificationOperation{Scope: VerificationScopeAdtyAdminPartnerLeadApprove, Context: payload}
}

func AdtyAdminSiteCreateOperation(ctx AdtyAdminSiteCreateContext) VerificationOperation {
	norm := AdtyAdminSiteCreateContext{
		OwnerUsername:    strings.TrimSpace(ctx.OwnerUsername),
		OwnerEmail:       strings.ToLower(strings.TrimSpace(ctx.OwnerEmail)),
		OwnerDisplayName: strings.TrimSpace(ctx.OwnerDisplayName),
		Subdomain:        strings.ToLower(strings.TrimSpace(ctx.Subdomain)),
		RootDomain:       strings.ToLower(strings.TrimSpace(ctx.RootDomain)),
		CostFactor:       strings.TrimSpace(ctx.CostFactor),
		TierCode:         strings.TrimSpace(ctx.TierCode),
		TierMode:         strings.ToLower(strings.TrimSpace(ctx.TierMode)),
		ContactInfo:      strings.TrimSpace(ctx.ContactInfo),
		PartnerLeadID:    ctx.PartnerLeadID,
		ReferrerSiteID:   ctx.ReferrerSiteID,
		ReferrerCode:     strings.ToUpper(strings.TrimSpace(ctx.ReferrerCode)),
		ReferrerRate:     strings.TrimSpace(ctx.ReferrerRate),
		IdempotencyKey:   strings.TrimSpace(ctx.IdempotencyKey),
	}
	if norm.CostFactor != "" {
		if d, err := common.ParseBoundedDecimalString(norm.CostFactor, 6, 6); err == nil {
			norm.CostFactor = d.String()
		}
	}
	if norm.ReferrerRate != "" {
		if d, err := common.ParseBoundedDecimalString(norm.ReferrerRate, 6, 6); err == nil {
			norm.ReferrerRate = d.String()
		}
	}
	payload, _ := common.Marshal(norm)
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteCreate, Context: payload}
}

func AdtySiteWithdrawalReviewOperation(id int64, action string, attempt int, reason, txID, proof string) VerificationOperation {
	payload, _ := common.Marshal(AdtySiteWithdrawalReviewContext{
		ID:      id,
		Action:  strings.ToLower(strings.TrimSpace(action)),
		Attempt: attempt,
		Reason:  strings.TrimSpace(reason),
		TxID:    strings.TrimSpace(txID),
		Proof:   strings.TrimSpace(proof),
	})
	return VerificationOperation{Scope: VerificationScopeAdtySiteWithdrawalReview, Context: payload}
}

func AdtySitePartnerReferralOperation(siteID, bindReferrerSiteID int, bindReferrerCode, ratePercent string, clearRate, stop, voidPending bool, reason string) VerificationOperation {
	normRate := strings.TrimSpace(ratePercent)
	if normRate != "" {
		if d, err := common.ParseBoundedDecimalString(normRate, 6, 6); err == nil {
			normRate = d.String()
		}
	}
	payload, _ := common.Marshal(AdtySitePartnerReferralContext{
		SiteID:             siteID,
		BindReferrerSiteId: bindReferrerSiteID,
		BindReferrerCode:   strings.ToUpper(strings.TrimSpace(bindReferrerCode)),
		RatePercent:        normRate,
		ClearRate:          clearRate,
		Stop:               stop,
		VoidPending:        voidPending,
		Reason:             strings.TrimSpace(reason),
	})
	return VerificationOperation{Scope: VerificationScopeAdtySitePartnerReferral, Context: payload}
}

func AdtyEpayChannelWriteOperation(channelID int, action string) VerificationOperation {
	payload, _ := common.Marshal(AdtyEpayChannelWriteContext{
		ChannelID: channelID,
		Action:    strings.ToLower(strings.TrimSpace(action)),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyEpayChannelWrite, Context: payload}
}

func AdtyEpayChannelStatusOperation(channelID int, status string) VerificationOperation {
	payload, _ := common.Marshal(AdtyEpayChannelStatusContext{
		ChannelID: channelID,
		Status:    strings.ToLower(strings.TrimSpace(status)),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyEpayChannelStatus, Context: payload}
}

func AdtyPaymentSceneUpdateOperation(expectedVersion int64) VerificationOperation {
	payload, _ := common.Marshal(AdtyPaymentSceneUpdateContext{
		ExpectedVersion: expectedVersion,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyPaymentSceneUpdate, Context: payload}
}

func AdtyReferralAdminWriteOperation(action string, targetID int64) VerificationOperation {
	payload, _ := common.Marshal(AdtyReferralAdminWriteContext{
		Action:   strings.ToLower(strings.TrimSpace(action)),
		TargetID: targetID,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyReferralAdminWrite, Context: payload}
}

func AdtyAdminDataRetentionOperation() VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminDataRetentionContext{
		Action: "update",
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminDataRetention, Context: payload}
}

func AdtyAdminPricingPolicyOperation(action string, targetID int64) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminPricingPolicyContext{
		Action:   strings.ToLower(strings.TrimSpace(action)),
		TargetID: targetID,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminPricingPolicy, Context: payload}
}

func AdtyModelPricingDeleteOperation(modelIDs []int, removeFromChannels bool) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminPricingPolicyContext{
		Action: "model_pricing_delete", ModelIDs: modelIDs, RemoveFromChannels: &removeFromChannels,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminPricingPolicy, Context: payload}
}

func AdtyAdminVoucherIssueOperation(purpose, amountUSD string, count, siteID, designatedOwnerID int) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminVoucherIssueContext{
		Action:            "issue",
		Purpose:           strings.ToLower(strings.TrimSpace(purpose)),
		SiteID:            siteID,
		DesignatedOwnerID: designatedOwnerID,
		AmountUSD:         strings.TrimSpace(amountUSD),
		Count:             count,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminVoucherIssue, Context: payload}
}

func AdtyAdminVoucherLimitOperation(limitUSD string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminVoucherIssueContext{
		Action:   "limit",
		LimitUSD: strings.TrimSpace(limitUSD),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminVoucherIssue, Context: payload}
}

func AdtyAdminVoucherActionOperation(action string, voucherID int64) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminVoucherIssueContext{
		Action:    strings.ToLower(strings.TrimSpace(action)),
		VoucherID: voucherID,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminVoucherIssue, Context: payload}
}

func AdtyAdminSiteLifecycleOperation(siteID int, action string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminSiteLifecycleContext{
		SiteID: siteID,
		Action: strings.ToLower(strings.TrimSpace(action)),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteLifecycle, Context: payload}
}

func AdtyAdminSettlementHoldOperation(siteID int, release AdtySettlementHoldRelease) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminSiteLifecycleContext{SiteID: siteID, Action: "settlement_resume", HoldCode: strings.TrimSpace(release.HoldCode), Reason: strings.TrimSpace(release.Reason)})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteLifecycle, Context: payload}
}

func AdtyAdminSiteAdjustOperation(siteID int, action string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminSiteLifecycleContext{
		SiteID: siteID,
		Action: strings.ToLower(strings.TrimSpace(action)),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminSiteAdjust, Context: payload}
}

func AdtyAdminResellerSettingsOperation() VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminResellerSettingsContext{
		Action: "update",
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminResellerSettings, Context: payload}
}

func AdtyAdminWithdrawSettingsOperation() VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminWithdrawSettingsContext{
		Action: "update",
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminWithdrawSettings, Context: payload}
}

func AdtyAdminBonusMethodWriteOperation(siteID int, action string) VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminBonusMethodWriteContext{
		SiteID: siteID,
		Action: strings.ToLower(strings.TrimSpace(action)),
	})
	return VerificationOperation{Scope: VerificationScopeAdtyAdminBonusMethodWrite, Context: payload}
}
