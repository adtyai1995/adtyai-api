package controller

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 推广返佣的用户侧接口（任务 6.1–6.4）。

// PostAdtyReferralClick 记点击并写签名 cookie（不用登录）。每次点击都覆盖，以最后一次为准。
func PostAdtyReferralClick(c *gin.Context) {
	if service.AdtyRequestSiteID(c) != 0 {
		writeReferralError(c, service.ErrReferralDisabled)
		return
	}
	var body struct {
		Code        string `json:"code"`
		LandingPath string `json:"landing_path"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	affiliate, err := service.Referral.RecordClick(body.Code, body.LandingPath, c.Request.Referer(), c.ClientIP(), c.Request.UserAgent())
	if err != nil {
		writeReferralError(c, err)
		return
	}
	if err := service.SetAdtyReferralCookie(c, affiliate.InviteCode); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"code": affiliate.InviteCode})
}

// GetAdtyReferralPublicSettings 是推广计划页要的公开数字。
func GetAdtyReferralPublicSettings(c *gin.Context) {
	if service.AdtyRequestSiteID(c) != 0 {
		common.ApiSuccess(c, gin.H{"enabled": false})
		return
	}
	cfg := adty_setting.GetReferralSetting()
	if err := service.LoadMainReferralWithdrawalOptions(model.DB, cfg); err != nil {
		common.ApiError(c, err)
		return
	}
	hasRate := false
	if _, _, err := service.CurrentWithdrawCNYRate(); err == nil {
		hasRate = true
	} else if !errors.Is(err, service.ErrReferralRateUnset) {
		common.ApiError(c, err)
		return
	}
	methods, networks := cfg.UsableWithdrawConfig(hasRate)
	common.ApiSuccess(c, gin.H{
		"enabled":                cfg.Enabled,
		"default_rate":           cfg.DefaultRate,
		"freeze_days":            adty_setting.EffectiveReferralFreezeDays(),
		"min_withdraw_usd":       cfg.MinWithdrawUSD,
		"usdt_network_fees":      cfg.EffectiveUSDTNetworkFees(),
		"cookie_ttl_days":        cfg.CookieTTLDays,
		"withdraw_methods":       methods,
		"withdraw_usdt_networks": networks,
	})
}

type referralProfile struct {
	Affiliate  *model.ReferralAffiliate         `json:"affiliate"`
	Account    *model.ReferralCommissionAccount `json:"account"`
	Rate       string                           `json:"rate"`
	FreezeDays int                              `json:"freeze_days"`
	service.ReferralHourEstimate
	PendingNegativeUSD   string                 `json:"pending_negative_usd"`
	WithdrawableAmount   string                 `json:"withdrawable_amount"`
	MinWithdrawUSD       *common.DecimalNumber  `json:"min_withdraw_usd"` // null：未设置
	USDTNetworkFees      common.USDTNetworkFees `json:"usdt_network_fees"`
	WithdrawMethods      []string               `json:"withdraw_methods"`
	WithdrawUSDTNetworks []string               `json:"withdraw_usdt_networks"`
	SiteOwner            bool                   `json:"site_owner"` // 开了分站，邀请返佣停止
	CancelWindowMins     int                    `json:"cancel_window_minutes"`
	CNYRate              string                 `json:"cny_rate"`
	CNYRateUpdatedAt     int64                  `json:"cny_rate_updated_at"`
	Enabled              bool                   `json:"enabled"`
	Funnel               map[string]any         `json:"funnel"`
}

func rejectAdminUserReferral(c *gin.Context) bool {
	if c.GetInt("role") >= common.RoleAdminUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Administrators cannot use user referral endpoints"))
		c.Abort()
		return true
	}
	return false
}

// RejectAdminUserReferral blocks Admin and Root accounts from consumer
// /api/user/referral/* endpoints so they cannot auto-create affiliate records
// or invoke user referral flows directly (R-32 #4).
func RejectAdminUserReferral(c *gin.Context) {
	if rejectAdminUserReferral(c) {
		return
	}
	c.Next()
}

// GetReferralProfile 返回推广资料：推广员（没有就兜底建一个）、账户、比例、规则、提现汇率（查库）。
func GetReferralProfile(c *gin.Context) {
	getReferralProfile(c, false)
}

func GetHistoricalReferralProfile(c *gin.Context) {
	getReferralProfile(c, true)
}

func getReferralProfile(c *gin.Context, historical bool) {
	if rejectAdminUserReferral(c) {
		return
	}
	userID := c.GetInt("id")
	var affiliate *model.ReferralAffiliate
	var err error
	if historical {
		_, hasMain, _, historyErr := service.TeamReferralHistory(model.DB, userID)
		if historyErr != nil {
			common.ApiError(c, historyErr)
			return
		}
		if !hasMain {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
			return
		}
		affiliate, err = service.ExistingMainReferralAffiliate(userID)
	} else {
		affiliate, err = service.Referral.EnsureAffiliate(userID)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	account, err := model.FindReferralCommissionAccount(model.DB, affiliate.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	cfg := adty_setting.GetReferralSetting()
	if err := service.LoadMainReferralWithdrawalOptions(model.DB, cfg); err != nil {
		common.ApiError(c, err)
		return
	}
	redactedAffiliate := redactReferralAffiliateForUser(affiliate)
	if historical {
		redactedAffiliate.InviteCode = ""
		redactedAffiliate.AcquisitionEnabled = false
	}
	profile := referralProfile{
		Affiliate: redactedAffiliate, Account: account,
		FreezeDays: adty_setting.EffectiveReferralFreezeDays(), MinWithdrawUSD: cfg.MinWithdrawUSD, USDTNetworkFees: cfg.EffectiveUSDTNetworkFees(),
		CancelWindowMins: cfg.CancelWindowMinutes, Enabled: cfg.Enabled, SiteOwner: affiliate.SiteOwnerSince > 0,
	}
	if rate, ok := service.AffiliateRate(affiliate); ok {
		profile.Rate = rate.String()
	}
	profile.ReferralHourEstimate, err = service.ReferralProfileEstimate(service.GetAdtyMainReferralPendingHourUSD(affiliate.Id))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pendingNegUSD, err := service.GetAdtyMainReferralPendingNegativeUSD(affiliate.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	withdrawable := decimal.Zero
	if account != nil {
		withdrawable = account.AvailableAmount.Sub(pendingNegUSD).Round(6)
		if withdrawable.IsNegative() {
			withdrawable = decimal.Zero
		}
	}
	profile.PendingNegativeUSD = pendingNegUSD.Round(6).String()
	profile.WithdrawableAmount = withdrawable.String()
	hasRate := false
	if rate, updatedAt, err := service.CurrentWithdrawCNYRate(); err == nil {
		profile.CNYRate, profile.CNYRateUpdatedAt = rate.String(), updatedAt
		hasRate = true
	} else if !errors.Is(err, service.ErrReferralRateUnset) {
		common.ApiError(c, err)
		return
	}
	profile.WithdrawMethods, profile.WithdrawUSDTNetworks = cfg.UsableWithdrawConfig(hasRate)
	if historical {
		common.ApiSuccess(c, profile)
		return
	}
	var signups, paying int64
	var earned decimal.Decimal
	clicks, err := model.GetReferralClickCount(affiliate.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DB.Model(&model.ReferralBinding{}).Where("affiliate_id = ?", affiliate.Id).Count(&signups).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DB.Model(&model.ReferralCommission{}).Where("program_kind IN ('', ?) AND affiliate_id = ? AND status NOT IN ?", model.ReferralProgramMain, affiliate.Id,
		[]string{model.ReferralCommissionStatusVoid, model.ReferralCommissionStatusClawedBack}).Distinct("invitee_user_id").Count(&paying).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DB.Model(&model.ReferralCommission{}).Where("program_kind IN ('', ?) AND affiliate_id = ? AND status NOT IN ?", model.ReferralProgramMain, affiliate.Id,
		[]string{model.ReferralCommissionStatusVoid, model.ReferralCommissionStatusClawedBack}).Select("COALESCE(SUM(commission_amount), 0)").Scan(&earned).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	profile.Funnel = map[string]any{"clicks": clicks, "signups": signups, "paying": paying, "earned": earned.StringFixed(2)}
	common.ApiSuccess(c, profile)
}

// GetReferralCommissions 分页列出本人的佣金。
func GetReferralCommissions(c *gin.Context) {
	if rejectAdminUserReferral(c) {
		return
	}
	affiliate, err := service.ExistingMainReferralAffiliate(c.GetInt("id"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		affiliate, err = service.Referral.EnsureAffiliate(c.GetInt("id"))
	}
	if err != nil {
		writeReferralError(c, err)
		return
	}
	pageInfo := common.GetPageQuery(c)
	var items []model.ReferralCommission
	var total int64
	query := model.DB.Model(&model.ReferralCommission{}).Where("program_kind IN ('', ?) AND affiliate_id = ?", model.ReferralProgramMain, affiliate.Id)
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := query.Order("id DESC").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&items).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

type referralWithdrawalUserItem struct {
	model.ReferralWithdrawal
	CanCancel      bool   `json:"can_cancel"`
	CancelDeadline int64  `json:"cancel_deadline,omitempty"`
	CancelReason   string `json:"cancel_reason,omitempty"`
}

// MarshalJSON flattens ReferralWithdrawal decimal number fields and user cancel metadata
// in a single pass without intermediate marshal/unmarshal map allocations (B2-P1-07).
func (item referralWithdrawalUserItem) MarshalJSON() ([]byte, error) {
	type baseAlias model.ReferralWithdrawal
	return common.Marshal(struct {
		baseAlias
		RequestedAmount common.RawMessage `json:"requested_amount"`
		Amount          common.RawMessage `json:"amount"`
		FeeAmount       common.RawMessage `json:"fee_amount"`
		NetAmount       common.RawMessage `json:"net_amount"`
		CanCancel       bool              `json:"can_cancel"`
		CancelDeadline  int64             `json:"cancel_deadline,omitempty"`
		CancelReason    string            `json:"cancel_reason,omitempty"`
	}{
		baseAlias:       baseAlias(item.ReferralWithdrawal),
		RequestedAmount: model.ReferralDecimalJSONNumber(item.RequestedAmount),
		Amount:          model.ReferralDecimalJSONNumber(item.Amount),
		FeeAmount:       model.ReferralDecimalJSONNumber(item.FeeAmount),
		NetAmount:       model.ReferralDecimalJSONNumber(item.NetAmount),
		CanCancel:       item.CanCancel,
		CancelDeadline:  item.CancelDeadline,
		CancelReason:    item.CancelReason,
	})
}

// GetReferralWithdrawals 分页列出本人的提现；收款码和凭证链接重新签名。
func GetReferralWithdrawals(c *gin.Context) {
	if rejectAdminUserReferral(c) {
		return
	}
	pageInfo := common.GetPageQuery(c)
	var rawRows []model.AdtyWithdrawal
	var total int64
	query := model.DB.Model(&model.AdtyWithdrawal{}).Where("domain = ? AND user_id = ?", model.AdtyWithdrawalDomainMainReferral, c.GetInt("id"))
	if err := query.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := query.Order("id DESC").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&rawRows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	rows := make([]model.ReferralWithdrawal, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToReferralWithdrawal())
	}
	resignWithdrawalAssets(rows)
	now := time.Now().Unix()
	window := int64(max(adty_setting.GetReferralSetting().CancelWindowMinutes, 0)) * 60
	items := make([]referralWithdrawalUserItem, len(rows))
	for i := range rows {
		redactReferralWithdrawalForUser(&rows[i])
		item := referralWithdrawalUserItem{ReferralWithdrawal: rows[i]}
		if rows[i].Status == model.ReferralWithdrawalStatusPending {
			deadline := rows[i].CancelDeadline
			if deadline <= 0 {
				deadline = rows[i].SubmittedAt + window
			}
			item.CancelDeadline = deadline
			if now <= deadline {
				item.CanCancel = true
			} else {
				item.CancelReason = "window_expired"
			}
		} else {
			item.CancelReason = "not_pending"
		}
		items[i] = item
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func redactReferralAffiliateForUser(affiliate *model.ReferralAffiliate) *model.ReferralAffiliate {
	if affiliate == nil {
		return nil
	}
	copyVal := *affiliate
	copyVal.RiskNote = ""
	copyVal.ApprovedBy = 0
	copyVal.DisabledBy = 0
	return &copyVal
}

func redactReferralWithdrawalForUser(w *model.ReferralWithdrawal) {
	if w == nil {
		return
	}
	w.AdminNote = ""
	w.ReviewedBy = 0
	w.PaidBy = 0
	w.RejectedBy = 0
	w.CanceledBy = 0
}

func resignWithdrawalAssets(items []model.ReferralWithdrawal) {
	now := time.Now()
	for i := range items {
		items[i].QRImageURL = service.ResignReferralAssetURLForWithdrawal(items[i].QRImageURL, items[i].UserId, model.ReferralAssetPurposeWithdrawalQR, now)
		items[i].PaymentProofURL = service.ResignReferralAssetURLForWithdrawal(items[i].PaymentProofURL, 0, model.ReferralAssetPurposePaymentProof, now)
	}
}

type referralWithdrawRequest struct {
	Amount          common.BoundedDecimal  `json:"amount"`
	AccountType     string                 `json:"account_type"`
	AccountNetwork  string                 `json:"account_network"`
	AccountNo       string                 `json:"account_no"`
	AccountName     string                 `json:"account_name"`
	QRImageURL      string                 `json:"qr_image_url"`
	ExpectedUSDTFee *common.BoundedDecimal `json:"expected_usdt_fee"`
	ExpectedUSDTNet *common.BoundedDecimal `json:"expected_usdt_net"`
	ExpectedCNYRate common.BoundedDecimal  `json:"expected_cny_rate"`
	IdempotencyKey  string                 `json:"idempotency_key"`
}

// CreateReferralWithdrawal 提交提现。人民币汇率变了时返回 rate_changed 和新的汇率、人民币金额。
func CreateReferralWithdrawal(c *gin.Context) {
	if rejectAdminUserReferral(c) {
		return
	}
	var req referralWithdrawRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	withdrawal, err := service.Referral.CreateWithdrawal(service.ReferralWithdrawalCreateInput{
		UserId: c.GetInt("id"), Amount: req.Amount.Decimal, AccountType: req.AccountType, AccountNetwork: req.AccountNetwork,
		AccountNo: req.AccountNo, AccountName: req.AccountName, QRImageURL: req.QRImageURL,
		ExpectedUSDTFee: req.ExpectedUSDTFee, ExpectedUSDTNet: req.ExpectedUSDTNet, ExpectedCNYRate: req.ExpectedCNYRate.Decimal, IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		var fee *service.ReferralUSDTFeeChanged
		if errors.As(err, &fee) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The network fee has changed. Confirm the new amount"), gin.H{"code": "fee_changed", "data": fee})
			return
		}
		var changed *service.RateChangedError
		if errors.As(err, &changed) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("The exchange rate has changed. Confirm the new amount"), gin.H{"code": "rate_changed", "data": changed.Change})
			return
		}
		writeReferralError(c, err)
		return
	}
	if withdrawal != nil {
		redacted := *withdrawal
		redactReferralWithdrawalForUser(&redacted)
		common.ApiSuccess(c, &redacted)
		return
	}
	common.ApiSuccess(c, withdrawal)
}

// CancelReferralWithdrawal 在撤回窗口内撤回提现。
func CancelReferralWithdrawal(c *gin.Context) {
	if rejectAdminUserReferral(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.Referral.CancelWithdrawal(id, c.GetInt("id"), time.Now().Unix()); err != nil {
		writeReferralError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

// UploadReferralAsset 上传收款码（用户）或打款凭证（后台），最大 5 MB，只收 PNG、JPEG、WebP。
func UploadReferralAsset(c *gin.Context) {
	purpose := model.ReferralAssetPurposeWithdrawalQR
	createdBy := "user"
	if strings.HasPrefix(c.FullPath(), "/api/user/admin/") {
		purpose, createdBy = model.ReferralAssetPurposePaymentProof, "admin"
	} else if rejectAdminUserReferral(c) {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 5<<20+64<<10)
	data, contentType, ok := readAdtyUploadedImage(c, "file", 5<<20, nil, "image/png", "image/jpeg", "image/webp")
	if !ok {
		return
	}
	link, err := service.SaveReferralAsset(data, contentType, c.GetInt("id"), purpose, createdBy)
	if err != nil {
		if errors.Is(err, service.ErrReferralAssetType) {
			common.ApiErrorT(c, "Only PNG, JPEG or WebP images are accepted")
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"url": link})
}

// GetReferralAsset 按签名链接返回图片（不用登录）。
func GetReferralAsset(c *gin.Context) {
	path, err := service.OpenReferralAsset(c.Param("path"), c.Query("expires"), c.Query("sig"), time.Now())
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Header("Content-Encoding", "identity")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.File(path)
}

func writeReferralError(c *gin.Context, err error) {
	var message *common.Message
	switch {
	case errors.Is(err, model.ErrAdminTargetSessionRequired):
		denyAdtyAdminAction(c)
	case errors.Is(err, model.ErrUserQuotaPermission):
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
	case errors.As(err, &message):
		common.ApiError(c, err)
	case errors.Is(err, service.ErrReferralDisabled):
		common.ApiErrorT(c, "The referral program is not open")
	case errors.Is(err, service.ErrReferralCodeInvalid):
		common.ApiErrorT(c, "This referral link is invalid")
	case errors.Is(err, service.ErrReferralInsufficient):
		common.ApiErrorT(c, "Not enough withdrawable commission")
	case errors.Is(err, service.ErrReferralWithdrawBlocked):
		common.ApiErrorT(c, "Withdrawals are paused for this account")
	case errors.Is(err, service.ErrReferralRateUnset):
		common.ApiErrorT(c, "CNY withdrawals are not available yet")
	case errors.Is(err, service.ErrReferralWithdrawUnavailable):
		common.ApiErrorT(c, "This withdrawal method is not available yet")
	case errors.Is(err, model.ErrAdtyIdempotencyConflict):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("This request was already used for another operation"))
	default:
		common.ApiError(c, err)
	}
}
