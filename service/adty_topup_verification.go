package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/authz"
)

// Verification scopes for admin top-up fund writes. These always require
// step-up; there is no amount threshold.
const (
	VerificationScopeAdtyTopUpRefund           = "adty.topup.refund"
	VerificationScopeAdtyTopUpManualComplete   = "adty.topup.manual_complete"
	VerificationScopeAdtyTopUpManualRefundStep = "adty.topup.manual_refund_step"
	VerificationScopeAdtyPaymentOrphanCredit   = "adty.payment_orphan.credit"
	VerificationScopeAdtyPaymentOrphanResolve  = "adty.payment_orphan.resolve"
	VerificationScopeAdtyTopUpQuery            = "adty.topup.query"
	VerificationScopeAdtySiteEarningReview     = "adty.site_earning.review"
	VerificationScopeAdtyRootGiftGrant         = "adty.root_gift.grant"
	VerificationScopeAdtyGiftFulfillmentReview = "adty.gift_fulfillment.review"
	VerificationScopeAdtyAdminSiteMargin       = "adty.admin.site_margin"
	VerificationScopeAdtySiteWithdrawalReview  = "adty.site_withdrawal.review"
	VerificationScopeAdtySitePartnerReferral   = "adty.site_partner_referral.update"
	VerificationScopeAdtyEpayChannelWrite      = "adty.epay.channel.write"
	VerificationScopeAdtyPaymentSceneUpdate    = "adty.payment_scene.update"
	VerificationScopeAdtyAdminVoucherIssue     = "adty.admin.voucher.issue"
	VerificationScopeAdtyAdminSiteLifecycle    = "adty.admin.site.lifecycle"
	VerificationScopeAdtyAdminResellerSettings = "adty.admin.reseller.settings"
	VerificationScopeAdtyAdminWithdrawSettings = "adty.admin.withdraw.settings"
	VerificationScopeAdtyAdminBonusMethodWrite = "adty.admin.bonus_method.write"
	VerificationScopeAdtyOwnerOrderRefund      = "site.order.refund"
	VerificationScopeAdtyOwnerOrderRefundStep  = "site.order.refund_step"
)

const (
	adtyTopUpTradeNoMaxLen = 255
	adtyTopUpTextMaxLen    = 1024
)

// AdtyTopUpRefundContext binds a refund proof to one order and the exact
// refund request (amount or quota, plus reason and optional reconcile_orphan_id).
// A proof issued for another trade_no, amount, quota, reason, or orphan is rejected.
type AdtyTopUpRefundContext struct {
	TradeNo           string `json:"trade_no"`
	Reason            string `json:"reason"`
	RefundQuota       *int64 `json:"refund_quota,omitempty"`
	RefundUSD         string `json:"refund_usd,omitempty"`
	ReconcileOrphanID int64  `json:"reconcile_orphan_id,omitempty"`
}

// AdtyTopUpManualCompleteContext binds a manual-credit proof to one order and
// the payment-voucher evidence plus note. The JSON "proof" field is voucher
// evidence, not the X-Security-Proof header.
type AdtyTopUpManualCompleteContext struct {
	TradeNo string `json:"trade_no"`
	Proof   string `json:"proof"`
	Note    string `json:"note"`
}

// AdtyTopUpManualRefundStepContext binds a step-up proof to one manual refund
// step. Payout proofs also bind the recorded currency, amount, voucher, time,
// and status.
type AdtyTopUpManualRefundStepContext struct {
	TradeNo        string `json:"trade_no"`
	RefundId       string `json:"refund_id"`
	Step           string `json:"step"`
	Note           string `json:"note,omitempty"`
	PayoutStatus   string `json:"payout_status,omitempty"`
	PayoutCurrency string `json:"payout_currency,omitempty"`
	PayoutAmount   string `json:"payout_amount,omitempty"`
	PayoutVoucher  string `json:"payout_voucher,omitempty"`
	PayoutAt       int64  `json:"payout_at,omitempty"`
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
	Stop               bool   `json:"stop,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

// AdtyEpayChannelWriteContext binds a step-up proof for high-risk epay channel mutations.
type AdtyEpayChannelWriteContext struct {
	ChannelID int    `json:"channel_id,omitempty"`
	Action    string `json:"action"`
}

// AdtyPaymentSceneUpdateContext binds a step-up proof for payment scene routing updates.
type AdtyPaymentSceneUpdateContext struct {
	ExpectedVersion int64 `json:"expected_version"`
}

// AdtyAdminVoucherIssueContext binds a step-up proof for Root voucher issuance.
type AdtyAdminVoucherIssueContext struct {
	Action string `json:"action"`
}

// AdtyAdminSiteLifecycleContext binds a step-up proof for Root site create/close/delete.
type AdtyAdminSiteLifecycleContext struct {
	SiteID int    `json:"site_id"`
	Action string `json:"action"`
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
	VerificationScopeAdtyRootGiftGrant:         authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyGiftFulfillmentReview: authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyAdminSiteMargin:       authz.AdtyFinanceManualCredit,
	VerificationScopeAdtySiteWithdrawalReview:  authz.AdtyFinanceManualCredit,
	VerificationScopeAdtySitePartnerReferral:   authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyEpayChannelWrite:      authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyPaymentSceneUpdate:    authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyTopUpRefund:           authz.AdtyFinanceRefund,
	VerificationScopeAdtyTopUpManualComplete:   authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyTopUpManualRefundStep: authz.AdtyFinanceRefund,
	VerificationScopeAdtyPaymentOrphanCredit:   authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyPaymentOrphanResolve:  authz.AdtyFinanceManualCredit,
	VerificationScopeAdtyTopUpQuery:            authz.AdtyFinanceManualCredit,
	VerificationScopeAdtySiteEarningReview:     authz.AdtyFinanceManualCredit,
}

func adtyIsRootControlPlaneVerificationScope(scope string) bool {
	switch scope {
	case VerificationScopeAdtyAdminVoucherIssue,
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
	if scope == VerificationScopeAdtyOwnerOrderRefund || scope == VerificationScopeAdtyOwnerOrderRefundStep || adtyIsRootControlPlaneVerificationScope(scope) {
		return true
	}
	_, ok := adtyTopUpVerificationPermissions[scope]
	return ok
}

func adtyTopUpVerificationForbidden(identity AuthIdentity, role int, scope string) bool {
	if adtyIsRootControlPlaneVerificationScope(scope) {
		return role != common.RoleRootUser
	}
	switch scope {
	case VerificationScopeAdtyRootGiftGrant,
		VerificationScopeAdtyGiftFulfillmentReview,
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyEpayChannelWrite,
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
func adtyBindTopUpOperation(scope string, fields map[string]json.RawMessage, raw json.RawMessage) (any, bool) {
	switch scope {
	case VerificationScopeAdtyRootGiftGrant:
		var context AdtyRootGiftContext
		if len(fields) != 5 || common.Unmarshal(raw, &context) != nil || context.UserID <= 0 || context.ExpiresAt <= 0 {
			return nil, false
		}
		if len(context.AmountUSD) > 64 {
			return nil, false
		}
		amount, err := common.ParseBoundedDecimalString(context.AmountUSD, 12, 8)
		if err != nil || !amount.IsPositive() {
			return nil, false
		}
		quota, err := common.WalletQuotaFromDecimalStrict(amount.Mul(common.QuotaPerUnitDecimal()))
		if err != nil || quota <= 0 {
			return nil, false
		}
		context.AmountUSD = amount.String()
		context.Reason = strings.TrimSpace(context.Reason)
		context.IdempotencyKey = strings.TrimSpace(context.IdempotencyKey)
		if context.Reason == "" || len(context.Reason) > 1024 || context.IdempotencyKey == "" || len(context.IdempotencyKey) > 255 {
			return nil, false
		}
		return context, true
	case VerificationScopeAdtyTopUpRefund, VerificationScopeAdtyOwnerOrderRefund:
		var context AdtyTopUpRefundContext
		if common.Unmarshal(raw, &context) != nil || fields["trade_no"] == nil {
			return nil, false
		}
		for key := range fields {
			switch key {
			case "trade_no", "reason", "refund_quota", "refund_usd":
			case "reconcile_orphan_id":
				if scope != VerificationScopeAdtyTopUpRefund {
					return nil, false
				}
			default:
				return nil, false
			}
		}
		if context.ReconcileOrphanID < 0 {
			return nil, false
		}
		if scope != VerificationScopeAdtyTopUpRefund && context.ReconcileOrphanID != 0 {
			return nil, false
		}
		context.TradeNo = strings.TrimSpace(context.TradeNo)
		context.Reason = strings.TrimSpace(context.Reason)
		if context.TradeNo == "" || len(context.TradeNo) > adtyTopUpTradeNoMaxLen || len(context.Reason) > adtyTopUpTextMaxLen {
			return nil, false
		}
		hasQuota := fields["refund_quota"] != nil
		hasUSD := fields["refund_usd"] != nil
		if hasQuota == hasUSD {
			return nil, false
		}
		if hasUSD {
			amount, err := common.ParseBoundedDecimalString(context.RefundUSD, 12, 8)
			if err != nil || !amount.IsPositive() {
				return nil, false
			}
			context.RefundUSD = amount.String()
			context.RefundQuota = nil
		} else if context.RefundQuota == nil {
			return nil, false
		} else {
			context.RefundUSD = ""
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
	case VerificationScopeAdtyTopUpManualRefundStep, VerificationScopeAdtyOwnerOrderRefundStep:
		var context AdtyTopUpManualRefundStepContext
		if common.Unmarshal(raw, &context) != nil || fields["trade_no"] == nil || fields["refund_id"] == nil || fields["step"] == nil {
			return nil, false
		}
		allowed := map[string]struct{}{
			"trade_no": {}, "refund_id": {}, "step": {}, "note": {},
			"payout_status": {}, "payout_currency": {}, "payout_amount": {},
			"payout_voucher": {}, "payout_at": {},
		}
		for key := range fields {
			if _, ok := allowed[key]; !ok {
				return nil, false
			}
		}
		context.TradeNo = strings.TrimSpace(context.TradeNo)
		context.RefundId = strings.TrimSpace(context.RefundId)
		context.Step = strings.TrimSpace(context.Step)
		context.Note = strings.TrimSpace(context.Note)
		context.PayoutStatus = strings.TrimSpace(context.PayoutStatus)
		context.PayoutCurrency = strings.TrimSpace(context.PayoutCurrency)
		context.PayoutVoucher = strings.TrimSpace(context.PayoutVoucher)
		if context.TradeNo == "" || len(context.TradeNo) > adtyTopUpTradeNoMaxLen ||
			context.RefundId == "" || len(context.RefundId) > 64 ||
			len(context.Note) > adtyTopUpTextMaxLen ||
			len(context.PayoutCurrency) > 16 || len(context.PayoutVoucher) > 255 {
			return nil, false
		}
		switch context.Step {
		case "approve", "reclaim", "bonus", "commission", "payout", "complete", "terminate":
		default:
			return nil, false
		}
		if context.PayoutAmount != "" {
			amount, err := common.ParseBoundedDecimalString(context.PayoutAmount, 12, 8)
			if err != nil {
				return nil, false
			}
			context.PayoutAmount = amount.String()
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
	case VerificationScopeAdtyAdminSiteMargin:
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
			case "site_id", "bind_referrer_site_id", "bind_referrer_code", "rate_percent", "stop", "reason":
			default:
				return nil, false
			}
		}
		context.BindReferrerCode = strings.TrimSpace(context.BindReferrerCode)
		context.RatePercent = strings.TrimSpace(context.RatePercent)
		context.Reason = strings.TrimSpace(context.Reason)
		if context.SiteID <= 0 || len(context.BindReferrerCode) > 64 || len(context.RatePercent) > 32 || len(context.Reason) > adtyTopUpTextMaxLen {
			return nil, false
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
		case "update", "delete", "replace", "revoke", "status":
			if context.ChannelID <= 0 {
				return nil, false
			}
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
	case VerificationScopeAdtyAdminVoucherIssue:
		var context AdtyAdminVoucherIssueContext
		if len(fields) != 1 || fields["action"] == nil || isJSONNullRaw(fields["action"]) || common.Unmarshal(raw, &context) != nil {
			return nil, false
		}
		context.Action = strings.ToLower(strings.TrimSpace(context.Action))
		if context.Action != "issue" {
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
		case "create":
			if context.SiteID != 0 {
				return nil, false
			}
		case "close", "delete":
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

// AdtyTopUpRefundOperation builds the step-up operation for an admin refund.
func AdtyTopUpRefundOperation(tradeNo, reason, refundUSD string, refundQuota *int64, reconcileOrphanID ...int64) VerificationOperation {
	var orphanID int64
	if len(reconcileOrphanID) > 0 && reconcileOrphanID[0] > 0 {
		orphanID = reconcileOrphanID[0]
	}
	payload, _ := common.Marshal(AdtyTopUpRefundContext{
		TradeNo: tradeNo, Reason: reason, RefundUSD: refundUSD, RefundQuota: refundQuota, ReconcileOrphanID: orphanID,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyTopUpRefund, Context: payload}
}

func AdtyOwnerOrderRefundOperation(tradeNo, reason, refundUSD string, refundQuota *int64) VerificationOperation {
	op := AdtyTopUpRefundOperation(tradeNo, reason, refundUSD, refundQuota)
	op.Scope = VerificationScopeAdtyOwnerOrderRefund
	return op
}

func AdtyOwnerOrderRefundStepOperation(tradeNo, refundID, step, note string, payout AdtyManualRefundStepPayout) VerificationOperation {
	op := AdtyTopUpManualRefundStepOperation(tradeNo, refundID, step, note, payout)
	op.Scope = VerificationScopeAdtyOwnerOrderRefundStep
	return op
}

// AdtyTopUpManualCompleteOperation builds the step-up operation for a manual
// top-up credit. proof is the payment-voucher evidence string.
func AdtyTopUpManualCompleteOperation(tradeNo, proof, note string) VerificationOperation {
	payload, _ := common.Marshal(AdtyTopUpManualCompleteContext{TradeNo: tradeNo, Proof: proof, Note: note})
	return VerificationOperation{Scope: VerificationScopeAdtyTopUpManualComplete, Context: payload}
}

// AdtyManualRefundStepPayout is the payout evidence bound into a step-up proof.
type AdtyManualRefundStepPayout struct {
	Status   string
	Currency string
	Amount   string
	Voucher  string
	PaidAt   int64
}

// AdtyTopUpManualRefundStepOperation builds the step-up operation for one
// manual refund state-machine step.
func AdtyTopUpManualRefundStepOperation(tradeNo, refundID, step, note string, payout AdtyManualRefundStepPayout) VerificationOperation {
	payload, _ := common.Marshal(AdtyTopUpManualRefundStepContext{
		TradeNo:        tradeNo,
		RefundId:       refundID,
		Step:           step,
		Note:           note,
		PayoutStatus:   payout.Status,
		PayoutCurrency: payout.Currency,
		PayoutAmount:   strings.TrimSpace(payout.Amount),
		PayoutVoucher:  payout.Voucher,
		PayoutAt:       payout.PaidAt,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyTopUpManualRefundStep, Context: payload}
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

func AdtySitePartnerReferralOperation(siteID, bindReferrerSiteID int, bindReferrerCode, ratePercent string, stop bool, reason string) VerificationOperation {
	payload, _ := common.Marshal(AdtySitePartnerReferralContext{
		SiteID:             siteID,
		BindReferrerSiteId: bindReferrerSiteID,
		BindReferrerCode:   strings.TrimSpace(bindReferrerCode),
		RatePercent:        strings.TrimSpace(ratePercent),
		Stop:               stop,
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

func AdtyPaymentSceneUpdateOperation(expectedVersion int64) VerificationOperation {
	payload, _ := common.Marshal(AdtyPaymentSceneUpdateContext{
		ExpectedVersion: expectedVersion,
	})
	return VerificationOperation{Scope: VerificationScopeAdtyPaymentSceneUpdate, Context: payload}
}

func AdtyAdminVoucherIssueOperation() VerificationOperation {
	payload, _ := common.Marshal(AdtyAdminVoucherIssueContext{
		Action: "issue",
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

type AdtyRootGiftContext struct {
	UserID         int    `json:"user_id"`
	AmountUSD      string `json:"amount_usd"`
	ExpiresAt      int64  `json:"expires_at"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}
