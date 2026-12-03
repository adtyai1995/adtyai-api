package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// Partner referral (R-49) public, site-owner, and Root admin HTTP handlers.

func parseOptionalFlexibleDecimalBounds(raw common.RawMessage, maxIntDigits, maxFracDigits int) (*decimal.Decimal, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var str string
		if err := common.Unmarshal(raw, &str); err != nil {
			return nil, err
		}
		str = strings.TrimSpace(str)
		if str == "" {
			return nil, nil
		}
		val, err := common.ParseBoundedDecimalString(str, maxIntDigits, maxFracDigits)
		if err != nil {
			return nil, err
		}
		return &val, nil
	}
	val, err := common.ParseBoundedDecimalString(trimmed, maxIntDigits, maxFracDigits)
	if err != nil {
		return nil, err
	}
	return &val, nil
}

func parseOptionalFlexibleDecimal(raw common.RawMessage) (*decimal.Decimal, error) {
	return parseOptionalFlexibleDecimalBounds(raw, 6, 6)
}

type adtyPartnerPublicTier struct {
	Code                string           `json:"code"`
	Name                string           `json:"name"`
	MinPrincipalUSD     decimal.Decimal  `json:"min_principal_usd"`
	DepositUSD          decimal.Decimal  `json:"deposit_usd"`
	CostFactor          *decimal.Decimal `json:"cost_factor"`
	PartnerReferralRate decimal.Decimal  `json:"partner_referral_rate"`
	SortOrder           int              `json:"sort_order"`
}

// GetAdtyPartnerPublic exposes main-site-only public config for the /partner landing page.
func GetAdtyPartnerPublic(c *gin.Context) {
	if service.AdtySiteForRequest(c) != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Not found"))
		return
	}
	cfg := adty_setting.GetResellerSetting()
	common.OptionMapRWMutex.RLock()
	turnstileCheck := common.TurnstileCheckEnabled
	turnstileSiteKey := common.TurnstileSiteKey
	emailVerificationEnabled := common.EmailVerificationEnabled
	common.OptionMapRWMutex.RUnlock()

	linkedCode := ""
	if code := service.ReadAdtyPartnerCookieCode(c); code != "" {
		if site, err := service.ValidateActivePartnerCode(code); err == nil && site != nil {
			linkedCode = code
		}
	}
	rootDomain := ""
	if cfg.DomainAutomationEnabled && strings.TrimSpace(cfg.AliyunDomain) != "" {
		rootDomain = strings.ToLower(strings.TrimSpace(cfg.AliyunDomain))
	} else if len(cfg.RootDomains) > 0 {
		rootDomain = strings.ToLower(strings.TrimSpace(cfg.RootDomains[0]))
	}
	defaultRateFloat := service.AdtyPartnerDefaultRateFloat()
	defaultRateDec := decimal.NewFromFloat(defaultRateFloat).Round(6)
	publicTiers := make([]adtyPartnerPublicTier, 0)
	if model.DB != nil {
		if hasTierTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtySiteTier{}); tblErr == nil && hasTierTable {
			if tiers, tierErr := service.ListAdtySiteTiers(); tierErr == nil {
				for _, t := range tiers {
					if !t.Enabled || t.CostFactor == nil || !t.CostFactor.IsPositive() {
						continue
					}
					rate := defaultRateDec
					if t.PartnerReferralRate != nil {
						rate = *t.PartnerReferralRate
					}
					publicTiers = append(publicTiers, adtyPartnerPublicTier{
						Code:                t.Code,
						Name:                t.Name,
						MinPrincipalUSD:     t.MinPrincipalUSD,
						DepositUSD:          t.DepositUSD,
						CostFactor:          t.CostFactor,
						PartnerReferralRate: rate,
						SortOrder:           t.SortOrder,
					})
				}
			}
		}
	}
	c.Header("Cache-Control", "private, no-store")
	common.ApiSuccess(c, gin.H{
		"enabled":                    cfg.Ready(),
		"default_rate_percent":       defaultRateFloat,
		"freeze_days":                service.AdtyPartnerFreezeDays(),
		"root_domain":                rootDomain,
		"email_verification_enabled": emailVerificationEnabled,
		"turnstile_check":            turnstileCheck,
		"turnstile_site_key":         turnstileSiteKey,
		"has_ref_cookie":             linkedCode != "",
		"referral_code":              linkedCode,
		"tiers":                      publicTiers,
	})
}

// PostAdtyPartnerSendEmailVerification sends a 6-digit email verification code
// on the main site for prospective reseller site applicants while preventing
// account enumeration.
func PostAdtyPartnerSendEmailVerification(c *gin.Context) {
	if service.AdtySiteForRequest(c) != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Not found"))
		return
	}
	common.OptionMapRWMutex.RLock()
	emailVerifyEnabled := common.EmailVerificationEnabled
	common.OptionMapRWMutex.RUnlock()
	if !emailVerifyEnabled {
		common.ApiErrorT(c, "Email verification is not enabled on this site")
		return
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	rawEmail := body.Email
	if strings.TrimSpace(rawEmail) == "" {
		rawEmail = c.Query("email")
	}
	email, emailErr := service.ValidateAccountEmailForSite(nil, rawEmail)
	if emailErr != nil {
		writeSecurityOperationError(c, emailErr)
		return
	}
	if err := common.VerificationStoreReady(); err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later"))
		return
	}
	if err := service.EnsureAdtyRequestMailConfigured(nil); err != nil {
		common.ApiError(c, service.AdtyCustomerMailError(err))
		return
	}
	// Anti-enumeration: send a registered-account reminder and return the exact
	// same success response if the email is already registered or has a pending lead.
	var existingUserEmail int64
	if err := model.DB.Unscoped().Model(&model.User{}).Where("LOWER(email) = ? AND site_id = 0", email).Count(&existingUserEmail).Error; err == nil && existingUserEmail > 0 {
		service.AdtySendRegisteredReminder(c, email)
		common.ApiSuccess(c, gin.H{"ok": true})
		return
	}
	if hasLeadTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtyPartnerLead{}); tblErr == nil && hasLeadTable {
		var pendingLeadEmail int64
		if err := model.DB.Model(&model.AdtyPartnerLead{}).
			Where("status = ? AND LOWER(owner_email) = ?", model.AdtyPartnerLeadStatusPending, email).
			Count(&pendingLeadEmail).Error; err == nil && pendingLeadEmail > 0 {
			service.AdtySendRegisteredReminder(c, email)
			common.ApiSuccess(c, gin.H{"ok": true})
			return
		}
	}
	code := common.GenerateVerificationCode(6)
	if err := common.RegisterVerificationCodeWithKey(model.SiteEmailCodeKey(email, 0), code, common.PartnerApplyEmailPurpose); err != nil {
		// Return the same success response to avoid distinguishing new vs registered addresses.
		common.ApiSuccess(c, gin.H{"ok": true})
		return
	}
	brandName := service.AdtyBrandFor(nil).Name
	var subject string
	var msg service.AdtyMailMessage
	if service.AccountMailLanguageForContext(c) == i18n.LangZhCN {
		subject = brandName + " 分站申请邮箱验证码"
		msg = service.AdtyMailMessage{
			Title:    "验证您的邮箱地址",
			Intro:    "请输入下方验证码以验证您的邮箱地址并提交分站合作申请。",
			Code:     code,
			Footnote: fmt.Sprintf("此验证码将在 %d 分钟后失效。如果这不是您本人的操作，请忽略此邮件。", common.VerificationValidMinutes),
		}
	} else {
		subject = brandName + " partner application email verification"
		msg = service.AdtyMailMessage{
			Title:    "Verify your email address",
			Intro:    "Enter this code to verify your email address and submit your reseller site application.",
			Code:     code,
			Footnote: fmt.Sprintf("This code expires in %d minutes. If you did not request it, ignore this email.", common.VerificationValidMinutes),
		}
	}
	content := service.AdtyRenderMail(nil, msg)
	service.AdtySendSiteEmailAsync(nil, subject, email, content)
	common.ApiSuccess(c, gin.H{"ok": true})
}

// PostAdtyPartnerClick validates an active partner code on the main site and sets
// the signed HttpOnly adty_partner_ref cookie.
func PostAdtyPartnerClick(c *gin.Context) {
	if service.AdtySiteForRequest(c) != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Not found"))
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	site, err := service.ValidateActivePartnerCode(body.Code)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	code := strings.ToUpper(strings.TrimSpace(body.Code))
	if site.PartnerCode != nil && strings.TrimSpace(*site.PartnerCode) != "" {
		code = strings.TrimSpace(*site.PartnerCode)
	}
	if err := service.SetAdtyPartnerCookie(c, code); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"ok": true})
}

// PostAdtyPartnerApply submits a main-site partner inquiry lead and clears the
// signed referral cookie upon success.
func PostAdtyPartnerApply(c *gin.Context) {
	if service.AdtySiteForRequest(c) != nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Not found"))
		return
	}
	var body service.AdtyPartnerLeadInput
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if did, err := c.Cookie(service.AdtyDeviceCookie); err == nil && strings.TrimSpace(did) != "" {
		body.DeviceHash = strings.TrimSpace(did)
	} else if fp := strings.TrimSpace(c.GetHeader("X-Device-Fingerprint")); fp != "" {
		body.DeviceHash = fp
	} else {
		body.DeviceHash = strings.TrimSpace(body.DeviceHash)
	}
	cookieCode := service.ReadAdtyPartnerCookieCode(c)
	lead, contactTelegram, err := service.SubmitAdtyPartnerLead(body, c.ClientIP(), cookieCode)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	service.ClearAdtyPartnerCookie(c)
	common.ApiSuccess(c, gin.H{
		"id":               lead.Id,
		"contact_telegram": contactTelegram,
	})
}

// GetAdtyOwnerPartnerOverview returns partner referral summary for the current site owner.
func GetAdtyOwnerPartnerOverview(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	overview, err := service.GetAdtyOwnerPartnerOverview(site)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, overview)
}

// GetAdtyOwnerPartnerSites returns anonymized referred subsites for the current site owner.
func GetAdtyOwnerPartnerSites(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	pageInfo := common.GetPageQuery(c)
	items, total, err := service.ListAdtyOwnerPartnerSites(site.Id, pageInfo.GetPage(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// GetAdtyOwnerPartnerEarnings returns anonymized hourly partner referral earnings for the current site owner.
func GetAdtyOwnerPartnerEarnings(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	pageInfo := common.GetPageQuery(c)
	items, total, err := service.ListAdtyOwnerPartnerEarnings(site.Id, pageInfo.GetPage(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// GetAdtyAdminPartnerLeads lists partner leads for Root review.
func GetAdtyAdminPartnerLeads(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	pageInfo := common.GetPageQuery(c)
	items, total, err := service.ListAdtyPartnerLeads(strings.TrimSpace(c.Query("status")), pageInfo.GetPage(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// PostAdtyAdminPartnerLeadApprove approves a pending self-serve partner lead
// and atomically opens the subsite and its dedicated owner account (Root only).
func PostAdtyAdminPartnerLeadApprove(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	leadID, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Subdomain        string            `json:"subdomain"`
		ClearSubdomain   bool              `json:"clear_subdomain"`
		RootDomain       string            `json:"root_domain"`
		TierCode         string            `json:"tier_code"`
		TierMode         string            `json:"tier_mode"`
		CostFactor       common.RawMessage `json:"cost_factor"`
		ReferrerRate     common.RawMessage `json:"referrer_rate"`
		SkipReferrer     bool              `json:"skip_referrer"`
		InitialMarginUSD common.RawMessage `json:"initial_margin_usd"`
		MarginReason     string            `json:"margin_reason"`
		ReviewNote       string            `json:"review_note"`
		Note             string            `json:"note"`
		IdempotencyKey   string            `json:"idempotency_key"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.ClearSubdomain && strings.TrimSpace(body.Subdomain) != "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	costFactor, err := parseOptionalFlexibleDecimal(body.CostFactor)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	referrerRate, err := parseOptionalFlexibleDecimal(body.ReferrerRate)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	initialMarginUSD, err := parseOptionalFlexibleDecimalBounds(body.InitialMarginUSD, 12, 8)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	reviewNote := body.ReviewNote
	if strings.TrimSpace(reviewNote) == "" {
		reviewNote = body.Note
	}
	idemKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if idemKey == "" {
		idemKey = strings.TrimSpace(body.IdempotencyKey)
	}
	costFactorStr := ""
	if costFactor != nil {
		costFactorStr = costFactor.String()
	}
	referrerRateStr := ""
	if referrerRate != nil {
		referrerRateStr = referrerRate.String()
	}
	initialMarginStr := ""
	if initialMarginUSD != nil && initialMarginUSD.IsPositive() {
		initialMarginStr = initialMarginUSD.String()
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPartnerLeadApproveOperation(service.AdtyAdminPartnerLeadApproveContext{
		LeadID:           leadID,
		Subdomain:        body.Subdomain,
		ClearSubdomain:   body.ClearSubdomain,
		RootDomain:       body.RootDomain,
		TierCode:         body.TierCode,
		TierMode:         body.TierMode,
		CostFactor:       costFactorStr,
		ReferrerRate:     referrerRateStr,
		SkipReferrer:     body.SkipReferrer,
		InitialMarginUSD: initialMarginStr,
		MarginReason:     body.MarginReason,
		ReviewNote:       reviewNote,
		IdempotencyKey:   idemKey,
	})) == nil {
		return
	}
	site, eventID, replayed, err := service.ApproveAdtyPartnerLeadWithAudit(leadID, c.GetInt("id"), service.AdtyPartnerLeadApproveInput{
		Subdomain:        body.Subdomain,
		ClearSubdomain:   body.ClearSubdomain,
		RootDomain:       body.RootDomain,
		TierCode:         body.TierCode,
		TierMode:         body.TierMode,
		CostFactor:       costFactor,
		ReferrerRate:     referrerRate,
		SkipReferrer:     body.SkipReferrer,
		InitialMarginUSD: initialMarginUSD,
		MarginReason:     body.MarginReason,
		ReviewNote:       reviewNote,
		IdempotencyKey:   idemKey,
	}, c.ClientIP())
	if err != nil {
		if errors.Is(err, service.ErrAdtySiteTierNotFound) {
			common.ApiErrorT(c, "This level does not exist or is disabled")
			return
		}
		if errors.Is(err, service.ErrAdtySiteTierInvalid) || errors.Is(err, service.ErrAdtySiteTierMode) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		writeAdtyConflictOrError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	views, err := buildSiteAdminViews([]model.AdtySite{*site})
	if err != nil || len(views) == 0 {
		common.ApiSuccess(c, site)
		return
	}
	common.ApiSuccess(c, views[0])
}

// GetAdtyAdminSitePartnerEarnings lists partner referral commission rows for a
// site in Root site detail view (role=referrer|referred|all).
func GetAdtyAdminSitePartnerEarnings(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	pageInfo := common.GetPageQuery(c)
	items, total, err := service.ListAdtyAdminSitePartnerEarnings(id, c.DefaultQuery("role", "referrer"), pageInfo.GetPage(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// PostAdtyAdminPartnerCommissionVoid voids one pending frozen site_partner
// commission row (Root only, step-up verified).
func PostAdtyAdminPartnerCommissionVoid(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	commissionID, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if strings.TrimSpace(body.Reason) == "" {
		common.ApiErrorT(c, "A reason is required to void partner commission")
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("partner_commission_void", commissionID)) == nil {
		return
	}
	eventID, err := service.VoidAdtySitePartnerCommissionWithAudit(commissionID, c.GetInt("id"), body.Reason, c.ClientIP())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, gin.H{"id": commissionID, "status": model.ReferralCommissionStatusVoid})
}

// PostAdtyAdminPartnerLeadReject rejects a pending partner lead (Root only).
func PostAdtyAdminPartnerLeadReject(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	leadID, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		ReviewNote string `json:"review_note"`
		Note       string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	reviewNote := body.ReviewNote
	if strings.TrimSpace(reviewNote) == "" {
		reviewNote = body.Note
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminPricingPolicyOperation("partner_lead_reject", leadID)) == nil {
		return
	}
	lead, eventID, err := service.RejectAdtyPartnerLeadWithAudit(leadID, c.GetInt("id"), reviewNote, c.ClientIP())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, lead)
}

// PutAdtyAdminSitePartnerReferral manages late-bind, rate adjustment, or stop
// of a site's partner referral relation (Root only).
func PutAdtyAdminSitePartnerReferral(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		BindReferrerSiteId int               `json:"bind_referrer_site_id"`
		BindReferrerCode   string            `json:"bind_referrer_code"`
		RatePercent        common.RawMessage `json:"rate_percent"`
		ClearRate          bool              `json:"clear_rate"`
		Stop               bool              `json:"stop"`
		VoidPending        bool              `json:"void_pending"`
		Reason             string            `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	ratePercent, err := parseOptionalFlexibleDecimal(body.RatePercent)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	rateStr := ""
	if ratePercent != nil {
		rateStr = ratePercent.String()
	}
	if middleware.RequireSecurityProof(c, service.AdtySitePartnerReferralOperation(
		id,
		body.BindReferrerSiteId,
		body.BindReferrerCode,
		rateStr,
		body.ClearRate,
		body.Stop,
		body.VoidPending,
		body.Reason,
	)) == nil {
		return
	}
	site, eventID, err := service.ManageAdtySitePartnerReferralWithAudit(id, c.GetInt("id"), service.AdtySitePartnerManageInput{
		BindReferrerSiteId: body.BindReferrerSiteId,
		BindReferrerCode:   body.BindReferrerCode,
		RatePercent:        ratePercent,
		ClearRate:          body.ClearRate,
		Stop:               body.Stop,
		VoidPending:        body.VoidPending,
		Reason:             body.Reason,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	views, err := buildSiteAdminViews([]model.AdtySite{*site})
	if err != nil || len(views) == 0 {
		common.ApiSuccess(c, site)
		return
	}
	common.ApiSuccess(c, views[0])
}

// PostAdtyAdminHourlySettlementRun triggers an immediate hourly settlement run (Root only).
func PostAdtyAdminHourlySettlementRun(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteLifecycleOperation(0, "hourly_settlement_run")) == nil {
		return
	}
	summary, err := service.RunAdtyHourlySettlement(time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "adty.hourly_settlement.run", map[string]any{"triggered_by": c.GetInt("id")})
	common.ApiSuccess(c, summary)
}
