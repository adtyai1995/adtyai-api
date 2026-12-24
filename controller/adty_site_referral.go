package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// PostAdtySiteReferralClick validates a subsite invite code on the current
// subsite host and issues a server-signed HttpOnly cookie using the site's
// configured CookieTTLDays (R2-51).
func PostAdtySiteReferralClick(c *gin.Context) {
	siteID := service.AdtyRequestSiteID(c)
	if siteID <= 0 {
		common.ApiErrorT(c, "Site referral is not enabled")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	canonicalCode, err := service.ValidateAdtySiteInviteCode(siteID, body.Code)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ttlDays, err := service.SetAdtySiteInviteCookie(c, siteID, canonicalCode)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"code": canonicalCode, "ttl_days": ttlDays})
}

func GetAdtySiteInviteBatchPolicy(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	view, err := service.LoadAdtySiteInviteBatchPolicy()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func PutAdtySiteInviteBatchPolicy(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	var body struct {
		Threshold   string `json:"threshold"`
		WindowHours string `json:"window_hours"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("site_referral_batch_policy", 0)) == nil {
		return
	}
	if err := service.SaveAdtySiteInviteBatchPolicy(body.Threshold, body.WindowHours); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"saved": true})
}

func GetAdtySiteCommissionMargin(c *gin.Context) {
	siteID, ok := adtyCommissionMarginSite(c)
	if !ok {
		return
	}
	allowed, err := service.SiteCommissionMarginAllowed(siteID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"site_id": siteID, "allowed": allowed})
}

func PutAdtySiteCommissionMargin(c *gin.Context) {
	siteID, ok := adtyCommissionMarginSite(c)
	if !ok {
		return
	}
	var body struct {
		Allowed *bool `json:"allowed"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || body.Allowed == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteLifecycleOperation(siteID, "commission_margin")) == nil {
		return
	}
	if err := service.AuthorizeAdtySiteCommissionMargin(siteID, *body.Allowed); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "adty.site.commission_margin", map[string]any{"site_id": siteID, "allowed": *body.Allowed})
	common.ApiSuccess(c, gin.H{"site_id": siteID, "allowed": *body.Allowed})
}

func adtyCommissionMarginSite(c *gin.Context) (int, bool) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return 0, false
	}
	siteID, ok := adtyPathId(c)
	if !ok {
		return 0, false
	}
	var count int64
	if err := model.DB.Model(&model.AdtySite{}).Where("id = ?", siteID).Count(&count).Error; err != nil {
		common.ApiError(c, err)
		return 0, false
	}
	if count != 1 {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	return siteID, true
}

func GetAdtyOwnerSiteReferral(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	view, err := service.LoadAdtyOwnerSiteReferral(site.Id, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func PutAdtyOwnerSiteReferral(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	var body service.AdtySiteMarketingUpdate
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || body == (service.AdtySiteMarketingUpdate{}) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := body.ValidateRequest(); err != nil {
		common.ApiError(c, err)
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionReferralConfig, site.Id) {
		return
	}
	if err := service.SaveAdtyOwnerSiteMarketingWithAudit(site.Id, c.GetInt("id"), body, c.ClientIP(), c.Request.UserAgent()); err != nil {
		if errors.Is(err, service.ErrAdtyWithdrawPolicyChanged) {
			common.ApiErrorStatus(c, http.StatusConflict, err)
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"saved": true})
}

// adtySiteCommissionCustomerItem is the customer-facing commission DTO (R1-035).
// Owner-internal funding fields (earnings_hold_usd, margin_hold_usd, covered_usd,
// recovered_usd, pending_coverage_cap, pending_payout_claw_usd) are intentionally omitted.
type adtySiteCommissionCustomerItem struct {
	Id                   int64                                 `json:"id"`
	SiteId               int                                   `json:"site_id"`
	InviterId            int                                   `json:"inviter_id"`
	InviteeId            int                                   `json:"invitee_id"`
	TradeNo              string                                `json:"trade_no"`
	DisplayRef           string                                `json:"display_ref"`
	FaceUSD              decimal.Decimal                       `json:"face_usd"`
	Rate                 decimal.Decimal                       `json:"rate"`
	AmountUSD            decimal.Decimal                       `json:"amount_usd"`
	ClawedUSD            decimal.Decimal                       `json:"clawed_usd"`
	ConvertedUSD         decimal.Decimal                       `json:"converted_usd"`
	ConvertedClawedUSD   decimal.Decimal                       `json:"converted_clawed_usd"`
	WithdrawnUSD         decimal.Decimal                       `json:"withdrawn_usd"`
	FrozenUSD            decimal.Decimal                       `json:"frozen_usd"`
	PendingWithdrawalUSD decimal.Decimal                       `json:"pending_withdrawal_usd"`
	WithdrawableUSD      decimal.Decimal                       `json:"withdrawable_usd"`
	RecoveryUSD          decimal.Decimal                       `json:"recovery_usd"`
	Status               string                                `json:"status"`
	ObservationDays      int64                                 `json:"observation_days"`
	CoveredAt            int64                                 `json:"covered_at"`
	AvailableAt          int64                                 `json:"available_at"`
	CreatedAt            int64                                 `json:"created_at"`
	OfficialStates       []model.AdtySiteCommissionStateAmount `json:"official_states"`
	InviterUsername      string                                `json:"inviter_username"`
	InviteeUsername      string                                `json:"invitee_username"`
}

// formatCustomerSiteCommissionRef returns a customer-safe commission reference
// that strips internal site/invitee identifiers (s<siteID>:u<inviteeID>) from
// consumption batch keys while keeping normal payment order trade numbers readable.
func formatCustomerSiteCommissionRef(id int64, rawTradeNo string) string {
	raw := strings.TrimSpace(rawTradeNo)
	if raw == "" {
		return fmt.Sprintf("#%d", id)
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "sconsume:") || strings.HasPrefix(lower, "consume:") {
		parts := strings.Split(raw, ":")
		if len(parts) >= 2 {
			slot := strings.TrimSpace(parts[1])
			if len(slot) == 13 && slot[4] == '-' && slot[7] == '-' && (slot[10] == 'T' || slot[10] == 't') {
				return slot[:10] + " " + slot[11:13] + ":00"
			}
			if len(slot) == 10 {
				allDigits := true
				for i := 0; i < len(slot); i++ {
					if slot[i] < '0' || slot[i] > '9' {
						allDigits = false
						break
					}
				}
				if allDigits {
					return slot[:4] + "-" + slot[4:6] + "-" + slot[6:8] + " " + slot[8:10] + ":00"
				}
			}
		}
		return fmt.Sprintf("#%d", id)
	}
	// Mask any other internal compound token containing :s<id>:u<id> segments.
	parts := strings.Split(lower, ":")
	for i := 0; i+1 < len(parts); i++ {
		if len(parts[i]) > 1 && parts[i][0] == 's' && len(parts[i+1]) > 1 && parts[i+1][0] == 'u' {
			if _, errS := strconv.Atoi(parts[i][1:]); errS == nil {
				if _, errU := strconv.Atoi(parts[i+1][1:]); errU == nil {
					return fmt.Sprintf("#%d", id)
				}
			}
		}
	}
	return raw
}

func GetAdtySiteCommissions(c *gin.Context) {
	now := time.Now()
	rows, err := service.ListAdtySiteInviteCommissions(c.GetInt("id"), now)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	views, err := model.PresentSiteInviteCommissions(model.DB, rows)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ids := make([]int, 0, len(views)*2)
	for _, view := range views {
		ids = append(ids, view.InviterId, view.InviteeId)
	}
	names := loadAdtyUserDisplayMap(ids...)
	negBySite := make(map[int]decimal.Decimal)
	freeBySite := make(map[int]decimal.Decimal)
	rowFree := make([]decimal.Decimal, len(views))
	for i, view := range views {
		if _, seen := negBySite[view.SiteId]; !seen {
			neg, negErr := service.GetAdtySiteInvitePendingNegativeUSD(view.SiteId, view.InviterId)
			if negErr != nil {
				common.ApiError(c, negErr)
				return
			}
			negBySite[view.SiteId] = neg
		}
		free := service.SiteInviteCommissionWithdrawableAmount(&view.AdtySiteInviteCommission, now).Round(8)
		if free.IsNegative() {
			free = decimal.Zero
		}
		rowFree[i] = free
		freeBySite[view.SiteId] = freeBySite[view.SiteId].Add(free)
	}
	netBySite := make(map[int]decimal.Decimal, len(freeBySite))
	netBySiteStr := make(map[string]string, len(freeBySite))
	negBySiteStr := make(map[string]string, len(negBySite))
	totalNeg := decimal.Zero
	for siteID, neg := range negBySite {
		totalNeg = totalNeg.Add(neg)
		negBySiteStr[strconv.Itoa(siteID)] = neg.Round(8).String()
		net := freeBySite[siteID].Sub(neg).Round(8)
		if net.IsNegative() {
			net = decimal.Zero
		}
		netBySite[siteID] = net
		netBySiteStr[strconv.Itoa(siteID)] = net.String()
	}
	items := make([]adtySiteCommissionCustomerItem, len(views))
	for i, view := range views {
		pendingWithdrawal := view.FrozenUSD.Sub(view.PendingPayoutClawUSD)
		if pendingWithdrawal.IsNegative() {
			pendingWithdrawal = decimal.Zero
		}
		// Per-row withdrawable is capped by the site's net withdrawable total
		// (site-level pending_negative_usd deducted ONCE across the site, not per row).
		withdrawable := rowFree[i]
		if siteNet := netBySite[view.SiteId]; withdrawable.GreaterThan(siteNet) {
			withdrawable = siteNet
		}
		if withdrawable.IsNegative() {
			withdrawable = decimal.Zero
		}
		items[i] = adtySiteCommissionCustomerItem{
			Id:                   view.Id,
			SiteId:               view.SiteId,
			InviterId:            view.InviterId,
			InviteeId:            view.InviteeId,
			TradeNo:              view.TradeNo,
			DisplayRef:           formatCustomerSiteCommissionRef(view.Id, view.TradeNo),
			FaceUSD:              view.FaceUSD,
			Rate:                 view.Rate,
			AmountUSD:            view.AmountUSD,
			ClawedUSD:            view.ClawedUSD,
			ConvertedUSD:         view.ConvertedUSD,
			ConvertedClawedUSD:   view.ConvertedClawedUSD,
			WithdrawnUSD:         view.WithdrawnUSD,
			FrozenUSD:            view.FrozenUSD,
			PendingWithdrawalUSD: pendingWithdrawal,
			WithdrawableUSD:      withdrawable,
			RecoveryUSD:          view.RecoveryUSD,
			Status:               view.Status,
			ObservationDays:      view.ObservationDays,
			CoveredAt:            view.CoveredAt,
			AvailableAt:          view.AvailableAt,
			CreatedAt:            view.CreatedAt,
			OfficialStates:       view.OfficialStates,
			InviterUsername:      names[view.InviterId],
			InviteeUsername:      names[view.InviteeId],
		}
	}
	common.ApiSuccess(c, gin.H{
		"items":                    items,
		"pending_negative_usd":     totalNeg.Round(8).String(),
		"pending_negative_by_site": negBySiteStr,
		"net_withdrawable_by_site": netBySiteStr,
	})
}

func PostAdtySiteCommissionConvert(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		AmountUSD string `json:"amount_usd"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	amount, err := common.ParseBoundedDecimalString(body.AmountUSD, 12, 8)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.ConvertAdtySiteInviteCommission(c.GetInt("id"), id, amount, strings.TrimSpace(c.GetHeader("Idempotency-Key"))); err != nil {
		writeAdtyConflictOrError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"converted": true})
}

func GetAdtySiteInviteWithdrawRules(c *gin.Context) {
	source, _ := strconv.Atoi(c.Query("site_id"))
	view, err := service.LoadAdtyCustomerSiteInviteWithdrawRules(c.GetInt("id"), source)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func GetAdtySiteInviteWithdrawalQuote(c *gin.Context) {
	source, err := strconv.Atoi(c.DefaultQuery("site_id", "0"))
	amount, parseErr := common.ParseBoundedDecimalString(c.Query("amount_usd"), 12, 8)
	if err != nil || source < 0 || parseErr != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	quote, err := service.QuoteAdtySiteInviteWithdrawal(c.GetInt("id"), source, amount, c.Query("method"), c.Query("network"))
	if err != nil {
		if writeSiteInviteQuoteChanged(c, err) {
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, quote)
}

func writeSiteInviteQuoteChanged(c *gin.Context, err error) bool {
	var changed *service.SiteInviteQuoteChanged
	if !errors.As(err, &changed) {
		return false
	}
	common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(changed.Error()), gin.H{"code": "quote_changed", "data": changed.Quote})
	return true
}

func PostAdtySiteInviteWithdrawal(c *gin.Context) {
	var body struct {
		SiteID          int    `json:"site_id"`
		AmountUSD       string `json:"amount_usd"`
		Method          string `json:"method"`
		Network         string `json:"network"`
		AccountNo       string `json:"account_no"`
		AccountName     string `json:"account_name"`
		QRImageURL      string `json:"qr_image_url"`
		ExpectedQuoteID string `json:"expected_quote_id"`
		ExpectedCNYRate string `json:"expected_cny_rate"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	amount, err := common.ParseBoundedDecimalString(body.AmountUSD, 12, 8)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	expected := decimal.Zero
	if strings.TrimSpace(body.ExpectedCNYRate) != "" {
		expected, err = common.ParseBoundedDecimalString(body.ExpectedCNYRate, 6, 6)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	row, err := service.CreateAdtySiteInviteWithdrawal(service.AdtySiteInviteWithdrawalInput{
		UserID: c.GetInt("id"), SiteID: body.SiteID, Amount: amount, Method: body.Method,
		Network: body.Network, AccountNo: body.AccountNo, AccountName: body.AccountName,
		QRImageURL: body.QRImageURL, ExpectedCNYRate: expected, ExpectedQuoteID: body.ExpectedQuoteID, RequireQuote: true,
		IdempotencyKey: strings.TrimSpace(c.GetHeader("Idempotency-Key")),
	})
	if err != nil {
		if writeSiteInviteQuoteChanged(c, err) {
			return
		}
		var changed *service.RateChangedError
		if errors.As(err, &changed) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The exchange rate has changed. Confirm the new amount"), gin.H{"code": "rate_changed", "data": changed.Change})
			return
		}
		writeAdtyConflictOrError(c, err)
		return
	}
	names := loadAdtyUserDisplayMap(row.UserId)
	common.ApiSuccess(c, presentAdtySiteInviteWithdrawals([]model.AdtySiteInviteWithdrawal{*row}, names, true)[0])
}

func GetAdtySiteInviteWithdrawals(c *gin.Context) {
	userID := c.GetInt("id")
	rows, err := service.ListAdtySiteInviteWithdrawals(userID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	names := loadAdtyUserDisplayMap(userID)
	common.ApiSuccess(c, gin.H{"items": presentAdtySiteInviteWithdrawals(rows, names, true)})
}

func PostAdtySiteInviteWithdrawalCancel(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	if err := service.CancelAdtySiteInviteWithdrawal(c.GetInt("id"), id, time.Now().Unix()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"canceled": true})
}

func GetAdtyOwnerSiteInviteWithdrawals(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	rows, total, err := service.ListAdtyOwnerSiteInviteWithdrawals(site.Id, c.Query("status"), page)
	presentCommissionPage(c, page, rows, total, err, true)
}
func GetClosedSiteInviteWithdrawals(c *gin.Context) {
	page := common.GetPageQuery(c)
	rows, total, err := service.ListClosedSiteInviteWithdrawals(c.Query("status"), page)
	presentCommissionPage(c, page, rows, total, err, false)
}
func presentCommissionPage(c *gin.Context, page *common.PageInfo, rows []model.AdtySiteInviteWithdrawal, total int64, err error, redactOperators bool) {
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ids := make([]int, 0, len(rows)*5)
	for _, row := range rows {
		ids = append(ids, row.UserId)
		if !redactOperators {
			ids = append(ids, row.ReviewedBy, row.PaidBy, row.FailureBy, row.LegacyDecisionBy)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	writeAdtyPageSuccess(c, page, presentAdtySiteInviteWithdrawals(rows, names, redactOperators), total)
}

func PostAdtyOwnerSiteInviteWithdrawalReview(c *gin.Context) {
	if _, ok := adtyOwnerSiteOr403(c); !ok {
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionCommissionWithdrawReview, int(id)) {
		return
	}
	if err := service.ReviewAdtySiteInviteWithdrawalWithClientMeta(c.GetInt("id"), id, body.Approve, body.Reason, c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"reviewed": true})
}
func PostClosedSiteInviteWithdrawalReview(c *gin.Context) {
	processClosedSiteWithdrawalReview(c, "closed_site_withdrawal.review", service.ReviewClosedAdtySiteInviteWithdrawalWithAuditForActorMeta)
}

func processClosedSiteWithdrawalReview(c *gin.Context, proofAction string, process func(int, int, bool, int64, bool, string, string, string) (string, bool, error)) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if proofAction == "closed_site_withdrawal.failed" {
		if body.Approve {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		if strings.TrimSpace(body.Reason) == "" {
			common.ApiErrorT(c, "Enter the failed payout reference")
			return
		}
	}
	if middleware.RequireSecurityProof(c, service.AdtyReferralAdminWriteOperation(proofAction, id)) == nil {
		return
	}
	eventID, replayed, err := process(c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), id, body.Approve, body.Reason, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		writeReferralError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	common.ApiSuccess(c, gin.H{"reviewed": true})
}

func PostAdtyOwnerSiteInviteWithdrawalPaid(c *gin.Context) {
	if _, ok := adtyOwnerSiteOr403(c); !ok {
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		TxID  string `json:"tx_id"`
		Proof string `json:"proof"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if strings.TrimSpace(body.TxID) == "" && strings.TrimSpace(body.Proof) == "" {
		common.ApiErrorT(c, "Enter the payout reference")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionCommissionWithdrawPaid, int(id)) {
		return
	}
	if err := service.MarkAdtySiteInviteWithdrawalPaidWithClientMeta(c.GetInt("id"), id, body.TxID, body.Proof, c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"paid": true})
}
func PostClosedSiteInviteWithdrawalFailed(c *gin.Context) {
	processClosedSiteWithdrawalReview(c, "closed_site_withdrawal.failed", service.ConfirmClosedSiteInvitePayoutFailureWithAuditForActorMeta)
}
func PostClosedSiteInviteWithdrawalPaid(c *gin.Context) {
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		TxID  string `json:"tx_id"`
		Proof string `json:"proof"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if strings.TrimSpace(body.TxID) == "" && strings.TrimSpace(body.Proof) == "" {
		common.ApiErrorT(c, "Enter the payout reference")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyReferralAdminWriteOperation("closed_site_withdrawal.paid", id)) == nil {
		return
	}
	eventID, replayed, err := service.MarkClosedAdtySiteInviteWithdrawalPaidWithAuditForActorMeta(c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), id, body.TxID, body.Proof, c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		writeReferralError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	common.ApiSuccess(c, gin.H{"paid": true})
}

type adtySiteInviteWithdrawalItem struct {
	model.AdtySiteInviteWithdrawal
	CanCancel                bool   `json:"can_cancel"`
	CancelReason             string `json:"cancel_reason"`
	Username                 string `json:"username"`
	ReviewedByUsername       string `json:"reviewed_by_username,omitempty"`
	PaidByUsername           string `json:"paid_by_username,omitempty"`
	FailureByUsername        string `json:"failure_by_username,omitempty"`
	LegacyDecisionByUsername string `json:"legacy_decision_by_username,omitempty"`
}

func presentAdtySiteInviteWithdrawals(rows []model.AdtySiteInviteWithdrawal, names map[int]string, redactOperators bool) []adtySiteInviteWithdrawalItem {
	now := time.Now()
	out := make([]adtySiteInviteWithdrawalItem, len(rows))
	for i, row := range rows {
		row.QRImageURL = service.ResignReferralAssetURLForWithdrawal(row.QRImageURL, row.UserId, model.ReferralAssetPurposeWithdrawalQR, now)
		row.ProofNote = service.ResignReferralAssetURLForWithdrawal(row.ProofNote, 0, model.ReferralAssetPurposePaymentProof, now)
		if redactOperators {
			row.ReviewedBy = 0
			row.PaidBy = 0
			row.FailureBy = 0
			row.LegacyDecisionBy = 0
		}
		state := service.SiteInviteCancellation(&row, now.Unix())
		item := adtySiteInviteWithdrawalItem{AdtySiteInviteWithdrawal: row, CanCancel: state.CanCancel, CancelReason: state.CancelReason}
		if names != nil {
			item.Username = names[row.UserId]
			if !redactOperators {
				item.ReviewedByUsername = names[row.ReviewedBy]
				item.PaidByUsername = names[row.PaidBy]
				item.FailureByUsername = names[row.FailureBy]
				item.LegacyDecisionByUsername = names[row.LegacyDecisionBy]
			}
		}
		out[i] = item
	}
	return out
}

func PutAdtyOwnerSiteReferralEnabled(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || body.Enabled == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionReferralConfig, site.Id) {
		return
	}
	if err := service.SaveAdtyOwnerSiteMarketingWithAudit(site.Id, c.GetInt("id"), service.AdtySiteMarketingUpdate{Enabled: body.Enabled}, c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": *body.Enabled})
}

func PostAdtyOwnerSiteCoverageResume(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionReferralConfig, site.Id) {
		return
	}
	if err := service.ResumeAdtySiteInviteCoverageWithAudit(site.Id, c.GetInt("id"), time.Now(), c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"resumed": true})
}

func PostAdtyOwnerSiteCommissionRelease(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if c.Request.Body != nil {
		if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionCommissionRelease, int(id)) {
		return
	}
	if err := service.ReleaseSiteInviteRiskHeldCommission(site.Id, c.GetInt("id"), id, body.Reason, c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"released": true})
}

func PostAdtyOwnerSiteCommissionVoid(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if c.Request.Body != nil {
		if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionCommissionVoid, int(id)) {
		return
	}
	if err := service.VoidSiteInviteRiskHeldCommission(site.Id, c.GetInt("id"), id, body.Reason, c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"voided": true})
}

func GetAdtyOwnerSiteTeams(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	// Without status the list keeps its historical meaning: active teams only.
	status := c.Query("status")
	switch status {
	case "":
		status = model.AdtyTeamStatusActive
	case "all":
		status = ""
	}
	rows, total, err := service.ListAdtyTeamsForAdmin(service.AdtyTeamListFilter{SiteID: &site.Id, Status: status, Query: c.Query("q")}, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "total": total})
}

func PutAdtyOwnerSiteTeamDiscount(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Discount string `json:"discount"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.ValidateAdtyTeamDiscount(id, site.Id, body.Discount); err != nil {
		common.ApiError(c, err)
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionTeamDiscount, int(id)) {
		return
	}
	if err := service.SaveAdtyOwnerSiteTeamDiscount(site.Id, c.GetInt("id"), id, body.Discount); err != nil {
		common.ApiError(c, err)
		return
	}
	trimmedDiscount := strings.TrimSpace(body.Discount)
	if parsedDiscount, parseErr := decimal.NewFromString(trimmedDiscount); parseErr == nil {
		trimmedDiscount = parsedDiscount.String()
	}
	common.ApiSuccess(c, gin.H{"updated": true, "discount": trimmedDiscount})
}

func adtySiteReferralPageQuery(c *gin.Context) *common.PageInfo {
	return adtyPageQuery(c)
}

func GetAdtyOwnerSiteReferralOverview(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	overview, err := service.LoadAdtyOwnerSiteReferralOverview(site.Id, time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

func GetAdtyOwnerSiteReferralAffiliates(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	page := adtySiteReferralPageQuery(c)
	items, total, err := service.ListAdtyOwnerSiteReferralAffiliates(site.Id, c.Query("q"), page.GetStartIdx(), page.GetPageSize(), time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page.GetPage(),
		"page_size": page.GetPageSize(),
	})
}

func GetAdtyOwnerSiteReferralCommissions(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	inviterUserID := 0
	rawInviter := strings.TrimSpace(c.Query("inviter_user_id"))
	if rawInviter == "" {
		rawInviter = strings.TrimSpace(c.Query("inviter_id"))
	}
	if rawInviter != "" {
		uid, err := strconv.Atoi(rawInviter)
		if err != nil || uid <= 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		inviterUserID = uid
	}
	page := adtySiteReferralPageQuery(c)
	items, total, err := service.ListAdtyOwnerSiteReferralCommissions(site.Id, c.Query("status"), c.Query("q"), page.GetStartIdx(), page.GetPageSize(), time.Now(), inviterUserID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page.GetPage(),
		"page_size": page.GetPageSize(),
	})
}

type adtyOwnerSiteInviteItem struct {
	model.AdtySiteInvite
	InviterUsername string `json:"inviter_username"`
	InviteeUsername string `json:"invitee_username"`
}

func GetAdtyOwnerSiteInvites(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	rows, err := service.ListAdtySiteInvites(site.Id, c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ids := make([]int, 0, len(rows)*2)
	for _, row := range rows {
		ids = append(ids, row.InviterId, row.InviteeId)
	}
	names := loadAdtyUserDisplayMap(ids...)
	items := make([]adtyOwnerSiteInviteItem, len(rows))
	for i, row := range rows {
		items[i] = adtyOwnerSiteInviteItem{
			AdtySiteInvite:  row,
			InviterUsername: names[row.InviterId],
			InviteeUsername: names[row.InviteeId],
		}
	}
	common.ApiSuccess(c, gin.H{"items": items})
}

func PostAdtyOwnerSiteInvite(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	var body struct {
		InviterID int `json:"inviter_id"`
		InviteeID int `json:"invitee_id"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.InviterID <= 0 || body.InviteeID <= 0 || body.InviterID == body.InviteeID {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionReferralConfig, site.Id) {
		return
	}
	if err := service.BindAdtyOwnerSiteInviteFromIPWithAudit(site.Id, c.GetInt("id"), body.InviterID, body.InviteeID, "", c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"bound": true})
}

func PostAdtyOwnerSiteReferralAffiliateUpdate(c *gin.Context) {
	site, ok := adtyActiveOwnerSite(c)
	if !ok {
		return
	}
	userID, ok := parseAdtyPositiveIDParam(c, "user_id")
	if !ok {
		return
	}
	var body service.AdtySiteAffiliateUpdateInput
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := body.ValidateRequest(c.GetInt("id"), userID); err != nil {
		common.ApiError(c, err)
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionReferralConfig, site.Id) {
		return
	}
	if err := service.UpdateAdtyOwnerSiteReferralAffiliate(site.Id, c.GetInt("id"), userID, body, c.ClientIP(), c.Request.UserAgent()); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"updated": true})
}

func GetAdtyOwnerSiteReferralAuditLogs(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	page := adtySiteReferralPageQuery(c)
	items, total, err := service.ListAdtyOwnerSiteReferralAuditLogs(site.Id, page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page.GetPage(),
		"page_size": page.GetPageSize(),
	})
}

func GetAdtySiteCustomerReferralProfile(c *gin.Context) {
	profile, err := service.GetAdtySiteCustomerReferralProfile(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, profile)
}

func PostAdtySiteCustomerReferralBind(c *gin.Context) {
	var body struct {
		InviteCode string `json:"invite_code"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.BindAdtySiteInviteByCodeForUser(c.GetInt("id"), body.InviteCode, service.HashReferralRiskValue(c.ClientIP())); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"bound": true})
}
