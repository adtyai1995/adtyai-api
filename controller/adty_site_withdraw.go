package controller

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func writeAdtySiteWithdrawError(c *gin.Context, err error, forReview bool) {
	var changed *service.RateChangedError
	if errors.As(err, &changed) {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The exchange rate has changed. Confirm the new amount"), gin.H{"code": "rate_changed", "data": changed.Change})
		return
	}
	switch {
	case errors.Is(err, model.ErrAdtyIdempotencyConflict), errors.Is(err, service.ErrAdtySiteWalletIdempotencyConflict):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("This request was already used for another operation"))
	case errors.Is(err, service.ErrAdtySiteWalletInsufficient):
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Insufficient available funds"))
	case errors.Is(err, service.ErrAdtyWithdrawPolicyChanged):
		common.ApiErrorStatus(c, http.StatusConflict, err)
	case errors.Is(err, service.ErrAdtySiteWithdrawQuoteChanged):
		common.ApiErrorStatus(c, http.StatusConflict, err, gin.H{"code": "quote_changed"})
	case errors.Is(err, service.ErrAdtySiteWithdrawUnset):
		common.ApiErrorT(c, "Withdrawal rules are not set")
	case errors.Is(err, service.ErrAdtySiteWithdrawLocked):
		if forReview {
			common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Withdrawal status has changed. Refresh and try again."))
		} else {
			common.ApiErrorT(c, "Only pending withdrawals can be canceled")
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Withdrawal request not found"))
	case errors.Is(err, service.ErrAdtySiteWalletInvalidKind),
		errors.Is(err, service.ErrAdtySiteWalletInvalidOperation),
		errors.Is(err, service.ErrAdtySiteWalletIdempotencyKey):
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
	default:
		common.ApiError(c, err)
	}
}

func GetAdtySiteWithdrawRules(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	if raw, ok := c.GetQuery("amount_usd"); ok {
		amount, err := common.ParseBoundedDecimalString(raw, 12, 8)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		method := strings.ToLower(strings.TrimSpace(c.Query("method")))
		if method == "" {
			method = "usdt"
		}
		if method != "usdt" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Only USDT withdrawal is supported"))
			return
		}
		payout, err := service.QuoteSiteWithdrawalForOwner(site.Id, c.GetInt("id"), amount, method, c.Query("network"))
		if err != nil {
			writeAdtySiteWithdrawError(c, err, false)
			return
		}
		common.ApiSuccess(c, payout)
		return
	}
	GetAdtyAdminWithdrawRules(c)
}

func GetAdtyAdminWithdrawRules(c *gin.Context) {
	view, err := service.LoadAdtySiteWithdrawRules()
	if err != nil {
		writeAdtySiteWithdrawError(c, err, true)
		return
	}
	common.ApiSuccess(c, view)
}

func redactSiteWithdrawalForOwner(row *model.AdtySiteWithdrawal) {
	if row == nil {
		return
	}
	row.ReviewerId = 0
	if row.Status != model.AdtySiteWithdrawPaid && row.Status != model.AdtySiteWithdrawRejected {
		row.ProofNote = ""
	}
}

type adtyOwnerSiteWithdrawalItem struct {
	model.AdtySiteWithdrawal
	OwnerUsername string `json:"owner_username"`
}

func GetAdtySiteWithdrawals(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	page, offset, limit := adtyPage(c)
	rows, total, err := service.PageAdtySiteWithdrawals(site.Id, c.GetInt("id"), c.Query("status"), c.Query("number"), offset, limit)
	if err != nil {
		writeAdtySiteWithdrawError(c, err, true)
		return
	}
	ownerIDs := make([]int, 0, len(rows))
	// R5-041/R6-036: Redact Root reviewer_id and non-terminal internal recall/failure notes before returning to site owner.
	for i := range rows {
		redactSiteWithdrawalForOwner(&rows[i])
		ownerIDs = append(ownerIDs, rows[i].OwnerUserId)
	}
	names := loadAdtyUserDisplayMap(ownerIDs...)
	items := make([]adtyOwnerSiteWithdrawalItem, len(rows))
	for i, row := range rows {
		items[i] = adtyOwnerSiteWithdrawalItem{
			AdtySiteWithdrawal: row,
			OwnerUsername:      names[row.OwnerUserId],
		}
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

// PostAdtySiteWithdrawalQR retires owner Alipay withdrawal QR uploads (R-34 #4,
// returning 410 Gone for default/withdrawal_qr purpose) while retaining
// purpose=payment_proof for active site owners uploading customer
// invite-commission payout proof screenshots.
func PostAdtySiteWithdrawalQR(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	if site.OwnerUserId != c.GetInt("id") || site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
		common.ApiErrorStatus(c, http.StatusForbidden, service.ErrAdtySiteNotOwner)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 5<<20+64<<10)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.ContentType())), "multipart/form-data") {
		if _, err := c.MultipartForm(); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				common.ApiErrorT(c, "The image must be at most 5 MB")
				return
			}
			common.ApiErrorT(c, "Choose an image to upload")
			return
		}
	}
	purpose := strings.TrimSpace(c.PostForm("purpose"))
	if purpose == "" || purpose == model.ReferralAssetPurposeWithdrawalQR {
		common.ApiErrorStatus(c, http.StatusGone, common.NewMessage("Owner Alipay withdrawal QR upload has been disabled"))
		return
	}
	if purpose != model.ReferralAssetPurposePaymentProof {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	data, contentType, ok := readAdtyUploadedImage(c, "file", 5<<20, nil, "image/png", "image/jpeg", "image/webp")
	if !ok {
		return
	}
	link, err := service.SaveReferralAsset(data, contentType, c.GetInt("id"), purpose, "site_owner")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"url": link})
}

// Older clients bind their proof to expected_rate; newer clients bind the confirmed payout instead.
func adtyOwnerWithdrawalConfirmation(rawRate string, payout *common.BoundedDecimal) (decimal.Decimal, *decimal.Decimal, error) {
	var expectedPayout *decimal.Decimal
	if payout != nil {
		expectedPayout = &payout.Decimal
	}
	if rawRate != "" {
		rate, err := common.ParseBoundedDecimalString(rawRate, 12, 8)
		if err != nil || !rate.IsPositive() {
			return decimal.Zero, nil, common.NewMessage("Invalid parameters")
		}
		return rate, expectedPayout, nil
	}
	if expectedPayout == nil || !expectedPayout.IsPositive() {
		return decimal.Zero, nil, common.NewMessage("Invalid parameters")
	}
	return decimal.Zero, expectedPayout, nil
}

func validateOwnerWithdrawal(c *gin.Context, amount decimal.Decimal, key, network, account string, refund bool) bool {
	var err error
	switch {
	case !refund && !amount.IsPositive():
		err = common.NewMessage("Enter a withdrawal amount")
	case key == "" || len(key) > 128:
		err = common.NewMessage("Invalid idempotency key")
	case !service.IsAllowedAdtySiteWithdrawNetwork(network):
		err = common.NewMessage("Unsupported USDT network")
	// An unauthenticated payout request must still receive the proof challenge.
	case (refund || c.GetHeader("X-Security-Proof") != "") && !service.ValidateUSDTAddress(network, account):
		err = common.NewMessage("The address does not match the {{network}} network", map[string]any{"network": network})
	}
	if err != nil {
		writeAdtySiteWithdrawError(c, err, false)
		return false
	}
	return true
}

func PostAdtySiteWithdrawal(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	var body struct {
		SiteID         int                    `json:"site_id"`
		AmountUSD      string                 `json:"amount_usd"`
		Method         string                 `json:"method"`
		Network        string                 `json:"network"`
		AccountNo      string                 `json:"account_no"`
		AccountName    string                 `json:"account_name"`
		QRImageURL     string                 `json:"qr_image_url"`
		ExpectedRate   string                 `json:"expected_rate"`
		ExpectedPayout *common.BoundedDecimal `json:"expected_payout"`
		ExpectedFee    *common.BoundedDecimal `json:"expected_fee"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.SiteID != 0 && body.SiteID != site.Id {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	method := strings.ToLower(strings.TrimSpace(body.Method))
	if method == "" {
		method = "usdt"
	}
	if method != "usdt" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Only USDT withdrawal is supported"))
		return
	}
	amount, err := common.ParseBoundedDecimalString(body.AmountUSD, 12, 8)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	expected, expectedPayout, err := adtyOwnerWithdrawalConfirmation(body.ExpectedRate, body.ExpectedPayout)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	network := strings.ToUpper(strings.TrimSpace(body.Network))
	accountNo := strings.TrimSpace(body.AccountNo)
	idempotencyKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if !validateOwnerWithdrawal(c, amount, idempotencyKey, network, accountNo, false) {
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionWithdrawalCreate, site.Id, map[string]any{
		"amount_usd":      amount.String(),
		"method":          method,
		"network":         network,
		"account_no":      accountNo,
		"account_name":    "",
		"qr_image_url":    "",
		"expected_rate":   body.ExpectedRate,
		"expected_payout": expectedPayout,
		"expected_fee":    body.ExpectedFee,
		"idempotency_key": idempotencyKey,
	}) {
		return
	}
	var expectedFee *decimal.Decimal
	if body.ExpectedFee != nil {
		expectedFee = &body.ExpectedFee.Decimal
	}
	row, err := service.CreateAdtySiteWithdrawal(service.AdtySiteWithdrawInput{
		SiteID: site.Id, OwnerID: c.GetInt("id"), AmountUSD: amount, Method: method, Network: network,
		AccountNo: accountNo, AccountName: "", QRImageURL: "", ExpectedRate: expected, ExpectedPayout: expectedPayout, ExpectedFee: expectedFee,
		IdempotencyKey: idempotencyKey, ClientIP: c.ClientIP(),
	})
	if err != nil {
		writeAdtySiteWithdrawError(c, err, false)
		return
	}
	redactSiteWithdrawalForOwner(row)
	if row != nil && row.QRImageURL != "" {
		row.QRImageURL = service.ResignReferralAssetURLForWithdrawal(row.QRImageURL, row.OwnerUserId, model.ReferralAssetPurposeWithdrawalQR, time.Now())
	}
	common.ApiSuccess(c, row)
}

func PostAdtySiteWithdrawalCancel(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	if err := service.CancelAdtySiteWithdrawal(site.Id, c.GetInt("id"), id, c.ClientIP()); err != nil {
		writeAdtySiteWithdrawError(c, err, false)
		return
	}
	common.ApiSuccess(c, gin.H{"cancelled": true})
}

// GetAdtySiteMarginRefunds lists one-shot margin refund requests for an archived site.
func GetAdtySiteMarginRefunds(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	page := common.GetPageQuery(c)
	rows, total, err := service.PageAdtySiteMarginRefunds(site.Id, c.GetInt("id"), strings.TrimSpace(c.Query("status")), page.GetStartIdx(), page.GetPageSize())
	if err != nil {
		writeAdtySiteWithdrawError(c, err, false)
		return
	}
	for i := range rows {
		redactSiteWithdrawalForOwner(&rows[i])
	}
	common.ApiSuccess(c, gin.H{"total": total, "items": rows, "page": page.GetPage(), "page_size": page.GetPageSize()})
}

// PostAdtySiteMarginRefund submits a one-shot full USDT 4-chain margin refund for a closed site.
func PostAdtySiteMarginRefund(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	var body struct {
		SiteID         int                    `json:"site_id"`
		AmountUSD      string                 `json:"amount_usd"`
		Method         string                 `json:"method"`
		Network        string                 `json:"network"`
		AccountNo      string                 `json:"account_no"`
		ExpectedRate   string                 `json:"expected_rate"`
		ExpectedPayout *common.BoundedDecimal `json:"expected_payout"`
		ExpectedFee    *common.BoundedDecimal `json:"expected_fee"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.SiteID != 0 && body.SiteID != site.Id {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	method := strings.ToLower(strings.TrimSpace(body.Method))
	if method == "" {
		method = "usdt"
	}
	if method != "usdt" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Only USDT withdrawal is supported"))
		return
	}
	var amount decimal.Decimal
	if strings.TrimSpace(body.AmountUSD) != "" {
		parsed, err := common.ParseBoundedDecimalString(body.AmountUSD, 12, 8)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		amount = parsed
	}
	expected, expectedPayout, err := adtyOwnerWithdrawalConfirmation(body.ExpectedRate, body.ExpectedPayout)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	network := strings.ToUpper(strings.TrimSpace(body.Network))
	accountNo := strings.TrimSpace(body.AccountNo)
	idempotencyKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if site.Status != model.AdtySiteStatusClosed {
		writeAdtySiteWithdrawError(c, common.NewMessage("Margin refund is only available after the site is closed"), false)
		return
	}
	if !validateOwnerWithdrawal(c, amount, idempotencyKey, network, accountNo, true) {
		return
	}
	if !amount.IsPositive() {
		if err := service.CheckAdtyMarginRefundReplay(c.GetInt("id"), site.Id, idempotencyKey); err != nil {
			writeAdtySiteWithdrawError(c, err, false)
			return
		}
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionMarginRefundCreate, site.Id, map[string]any{
		"amount_usd":      amount.String(),
		"method":          method,
		"network":         network,
		"account_no":      accountNo,
		"account_name":    "",
		"qr_image_url":    "",
		"expected_rate":   body.ExpectedRate,
		"expected_payout": expectedPayout,
		"expected_fee":    body.ExpectedFee,
		"idempotency_key": idempotencyKey,
	}) {
		return
	}
	var expectedFee *decimal.Decimal
	if body.ExpectedFee != nil {
		expectedFee = &body.ExpectedFee.Decimal
	}
	row, err := service.CreateAdtySiteMarginRefund(service.AdtySiteWithdrawInput{
		SiteID: site.Id, OwnerID: c.GetInt("id"), AmountUSD: amount, Method: method, Network: network,
		AccountNo: accountNo, ExpectedRate: expected, ExpectedPayout: expectedPayout, ExpectedFee: expectedFee,
		IdempotencyKey: idempotencyKey, ClientIP: c.ClientIP(),
	})
	if err != nil {
		writeAdtySiteWithdrawError(c, err, false)
		return
	}
	redactSiteWithdrawalForOwner(row)
	common.ApiSuccess(c, row)
}

func PostAdtySiteMarginRefundCancel(c *gin.Context) {
	site, ok := adtyOwnerAccountingSite(c)
	if !ok {
		return
	}
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	if err := service.CancelAdtySiteMarginRefund(site.Id, c.GetInt("id"), id, c.ClientIP()); err != nil {
		writeAdtySiteWithdrawError(c, err, false)
		return
	}
	common.ApiSuccess(c, gin.H{"cancelled": true})
}

func PutAdtySiteWithdrawRules(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	var body struct {
		service.AdtySiteWithdrawRules
		LegacyRate *common.BoundedDecimal `json:"usdt_usd_rate"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.LegacyRate != nil && !body.LegacyRate.Equal(decimal.NewFromInt(1)) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("The site withdrawal rate is fixed at 1 USD = 1 USDT."))
		return
	}
	if _, err := body.AdtySiteWithdrawRules.Normalize(); err != nil {
		writeAdtySiteWithdrawError(c, err, true)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminWithdrawSettingsOperation()) == nil {
		return
	}
	eventID, err := service.SaveAdtySiteWithdrawRulesWithAudit(body.AdtySiteWithdrawRules, c.GetInt("id"), c.ClientIP())
	if err != nil {
		writeAdtySiteWithdrawError(c, err, true)
		return
	}
	recordAdtyPreparedAudit(c, eventID, false)
	common.ApiSuccess(c, gin.H{"saved": true})
}

type adtyAdminSiteWithdrawalItem struct {
	service.AdtySiteWithdrawalAdminRow
	OwnerUsername    string `json:"owner_username"`
	ReviewerUsername string `json:"reviewer_username,omitempty"`
}

// GetAdtyAdminSiteWithdrawals is Root's review list across all sites.
func GetAdtyAdminSiteWithdrawals(c *gin.Context) {
	page := common.GetPageQuery(c)
	rows, total, err := service.ListAdtySiteWithdrawalsForAdmin(strings.TrimSpace(c.Query("status")), page.GetStartIdx(), page.GetPageSize(), strings.TrimSpace(c.Query("domain")))
	if err != nil {
		writeAdtySiteWithdrawError(c, err, true)
		return
	}
	ids := make([]int, 0, len(rows)*2)
	for _, row := range rows {
		ids = append(ids, row.OwnerUserId, row.ReviewerId)
	}
	names := loadAdtyUserDisplayMap(ids...)
	items := make([]adtyAdminSiteWithdrawalItem, len(rows))
	for i, row := range rows {
		items[i] = adtyAdminSiteWithdrawalItem{
			AdtySiteWithdrawalAdminRow: row,
			OwnerUsername:              names[row.OwnerUserId],
			ReviewerUsername:           names[row.ReviewerId],
		}
	}
	common.ApiSuccess(c, gin.H{"total": total, "items": items, "page": page.GetPage(), "page_size": page.GetPageSize()})
}

func PostAdtySiteWithdrawalPaying(c *gin.Context) {
	reviewAdtySiteWithdrawal(c, "paying")
}

func PostAdtySiteWithdrawalRecall(c *gin.Context) {
	reviewAdtySiteWithdrawal(c, "recall")
}

func PostAdtySiteWithdrawalReject(c *gin.Context) {
	reviewAdtySiteWithdrawal(c, "reject")
}

func PostAdtySiteWithdrawalPaid(c *gin.Context) {
	reviewAdtySiteWithdrawal(c, "paid")
}

func reviewAdtySiteWithdrawal(c *gin.Context, action string) {
	if c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
		return
	}
	id, ok := adtyInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Attempt int    `json:"attempt_number"`
		Reason  string `json:"reason"`
		TxID    string `json:"tx_id"`
		Proof   string `json:"proof"`
	}
	// A malformed body must not fall through with zero values: reject can release
	// frozen earnings, so an unreadable request is refused instead of executed
	// with an empty reason. An empty body stays allowed because "paying" takes
	// no parameters.
	if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if body.Attempt < 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	switch action {
	case "paid":
		if strings.TrimSpace(body.TxID) == "" && strings.TrimSpace(body.Proof) == "" {
			common.ApiErrorT(c, "Enter the payout reference")
			return
		}
	case "recall":
		if reason == "" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Recall reason is required"))
			return
		}
	case "reject":
		if reason == "" {
			common.ApiErrorT(c, "Reject reason is required")
			return
		}
	}
	if middleware.RequireSecurityProof(c, service.AdtySiteWithdrawalReviewOperation(id, action, body.Attempt, body.Reason, body.TxID, body.Proof)) == nil {
		return
	}
	var eventID string
	var replayed bool
	var err error
	clientIP := c.ClientIP()
	switch action {
	case "paying":
		eventID, replayed, err = service.MarkAdtySiteWithdrawalPayingWithAuditIP(id, c.GetInt("id"), clientIP, body.Attempt)
	case "recall":
		if body.TxID != "" {
			eventID, err = service.ConfirmAdtySiteWithdrawalFailedWithAudit(id, c.GetInt("id"), body.Attempt, reason, body.TxID, clientIP)
		} else {
			eventID, replayed, err = service.RecallAdtySiteWithdrawalToPendingWithAuditIP(id, c.GetInt("id"), reason, clientIP, body.Attempt)
		}
	case "reject":
		eventID, err = service.RejectAdtySiteWithdrawalWithAudit(id, c.GetInt("id"), reason, clientIP)
	default:
		eventID, replayed, err = service.MarkAdtySiteWithdrawalPaidWithAuditIP(id, c.GetInt("id"), body.TxID, body.Proof, clientIP, body.Attempt)
	}
	if err != nil {
		writeAdtySiteWithdrawError(c, err, true)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	common.ApiSuccess(c, gin.H{"updated": true})
}
