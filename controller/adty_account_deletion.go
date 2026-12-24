package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func accountDeletionCodeKey(userID int, email string) string {
	return fmt.Sprintf("%d:%s", userID, model.NormalizeEmail(email))
}

// SendAccountDeletionCode emails a single-use code bound to this account.
// A send failure leaves no usable code and does not delete the account.
func SendAccountDeletionCode(c *gin.Context) {
	setAuthNoStore(c)
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if user.Role == common.RoleRootUser {
		common.ApiErrorT(c, "Cannot delete super administrator account")
		return
	}
	if user.Status != common.UserStatusEnabled {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("This account cannot request deletion"))
		return
	}
	if user.StaffSiteId > 0 {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site staff accounts cannot self-delete"))
		return
	}
	isSiteOwner, ownerErr := service.AdtyIsSiteOwnerStrict(user.Id)
	if ownerErr != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return
	}
	if isSiteOwner {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Site owner accounts cannot self-delete while owning a site"))
		return
	}
	email := model.NormalizeEmail(user.Email)
	if email == "" || !strings.Contains(email, "@") {
		common.ApiErrorT(c, "Add an email address before deleting this account")
		return
	}
	if err := common.VerificationStoreReady(); err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later"))
		return
	}
	site := service.AdtySiteForRequest(c)
	if err := service.EnsureAdtyRequestMailConfigured(site); err != nil {
		common.ApiError(c, service.AdtyCustomerMailError(err))
		return
	}
	code := common.GenerateVerificationCode(6)
	key := accountDeletionCodeKey(user.Id, email)
	if err := common.RegisterVerificationCodeWithKey(key, code, common.AccountDeletionPurpose); err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later"))
		return
	}
	brandName := service.AdtyBrandFor(site).Name
	var subject string
	var msg service.AdtyMailMessage
	if service.AccountMailLanguageForUserAndContext(user, c) == i18n.LangZhCN {
		subject = brandName + " 账号注销确认"
		msg = service.AdtyMailMessage{
			Title:    "确认注销账号",
			Intro:    "仅在您确认要永久注销账号时，再输入下方验证码。",
			Code:     code,
			Footnote: fmt.Sprintf("此验证码将在 %d 分钟后失效且仅可使用一次。如果您未申请注销账号，请忽略此邮件。", common.VerificationValidMinutes),
		}
	} else {
		subject = brandName + " account deletion confirmation"
		msg = service.AdtyMailMessage{
			Title:    "Confirm account deletion",
			Intro:    "Enter this code only if you want to delete your account.",
			Code:     code,
			Footnote: fmt.Sprintf("This code expires in %d minutes and can be used once. If you did not request account deletion, ignore this email.", common.VerificationValidMinutes),
		}
	}
	content := service.AdtyRenderMail(site, msg)
	if err := service.AdtySendSiteEmail(site, subject, email, content); err != nil {
		_, _ = common.ConsumeVerificationCodeWithKey(key, code, common.AccountDeletionPurpose)
		if errors.Is(err, service.ErrAdtySiteMailNotConfigured) || errors.Is(err, service.ErrAdtyMainSiteMailNotConfigured) {
			common.ApiError(c, service.AdtyCustomerMailError(err))
			return
		}
		common.ApiErrorT(c, "Failed to send email")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{}})
}

// GetAccountDeletionPrecheck returns deletion eligibility, remaining balance /
// commission waiver summary, active led team balance-lock info, and which
// verification channel is active (email_code vs password_2fa_fallback).
func GetAccountDeletionPrecheck(c *gin.Context) {
	setAuthNoStore(c)
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	account, err := model.GetUserById(identity.UserID, false)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	summary, err := model.GetUserDeletePrecheckSummary(account.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	mode, twoFA, err := resolveAccountDeletionVerificationMode(c, account)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return
	}
	hasTwoFA := twoFA != nil && twoFA.IsEnabled
	common.ApiSuccess(c, gin.H{
		"can_delete":                summary.CanDelete,
		"block_reason":              summary.BlockReason,
		"personal_balance_quota":    summary.PersonalBalanceQuota,
		"personal_balance_usd":      summary.PersonalBalanceUSD,
		"commissions_by_status":     summary.CommissionsByStatus,
		"pending_negative_usd":      summary.PendingNegativeUSD,
		"has_forfeitable_assets":    summary.HasForfeitableAssets,
		"waiver_required":           summary.WaiverRequired,
		"has_active_led_team":       summary.HasActiveLedTeam,
		"team_locked_balance_quota": summary.TeamLockedBalanceQuota,
		"team_locked_balance_usd":   summary.TeamLockedBalanceUSD,
		"verification_mode":         mode,
		"twofa_required":            mode == "password_2fa_fallback" && hasTwoFA,
	})
}

// resolveAccountDeletionVerificationMode returns "password_2fa_fallback" ONLY
// when the user has no bound email OR the current site's mail transport is
// explicitly unconfigured (never on transient mail delivery errors). Database
// errors while loading 2FA status fail closed rather than silently disabling 2FA.
func resolveAccountDeletionVerificationMode(c *gin.Context, account *model.User) (mode string, twoFA *model.TwoFA, err error) {
	if account == nil {
		return "email_code", nil, nil
	}
	email := model.NormalizeEmail(account.Email)
	site := service.AdtySiteForRequest(c)
	mailErr := service.EnsureAdtyRequestMailConfigured(site)
	noEmail := email == "" || !strings.Contains(email, "@")
	mailUnconfigured := errors.Is(mailErr, service.ErrAdtySiteMailNotConfigured) || errors.Is(mailErr, service.ErrAdtyMainSiteMailNotConfigured)
	if noEmail || mailUnconfigured {
		twoFA, err = model.GetTwoFAByUserId(account.Id)
		if err != nil {
			return "", nil, err
		}
		return "password_2fa_fallback", twoFA, nil
	}
	return "email_code", nil, nil
}

type accountDeletionRequestBody struct {
	Code                 string `json:"verification_code"`
	Password             string `json:"password"`
	TwoFACode            string `json:"twofa_code"`
	ConfirmForfeitAssets bool   `json:"confirm_forfeit_assets"`
	WaiveAssets          bool   `json:"waive_assets"`
}

func decodeOptionalJSONBody(c *gin.Context, dst any) bool {
	if c == nil || c.Request == nil || c.Request.Body == nil || c.Request.Body == http.NoBody {
		return true
	}
	const maxOptionalBody = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxOptionalBody+1))
	if err != nil || len(raw) > maxOptionalBody {
		common.ApiErrorT(c, "Invalid parameters")
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	if err := common.DecodeJson(bytes.NewReader(trimmed), dst); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return false
	}
	return true
}

func decodeAccountDeletionRequestBody(c *gin.Context) (accountDeletionRequestBody, bool) {
	var body accountDeletionRequestBody
	if !decodeOptionalJSONBody(c, &body) {
		return body, false
	}
	return body, true
}

func accountDeletionOperation(c *gin.Context, account *model.User, body accountDeletionRequestBody) (service.VerificationOperation, bool) {
	op := service.VerificationOperation{Scope: service.VerificationScopeAccountDelete}
	mode, twoFA, err := resolveAccountDeletionVerificationMode(c, account)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return op, false
	}
	if mode == "email_code" && strings.TrimSpace(body.Code) == "" {
		common.ApiErrorT(c, "Email confirmation code is invalid")
		return op, false
	}
	if mode == "password_2fa_fallback" {
		if account.HasPassword && strings.TrimSpace(body.Password) == "" {
			common.ApiErrorT(c, "Invalid password")
			return op, false
		}
		op.RequireTwoFA = twoFA != nil && twoFA.IsEnabled && strings.TrimSpace(body.TwoFACode) == ""
	}
	return op, true
}

func verifyAccountDeletionConfirmation(c *gin.Context, account *model.User, body accountDeletionRequestBody, authorization *model.AuthFlowAuthorization) bool {
	mode, twoFA, err := resolveAccountDeletionVerificationMode(c, account)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return false
	}
	if mode == "password_2fa_fallback" {
		// GAP-P1-12: Fallback to password (+ 2FA if enabled) ONLY when user has no
		// bound email or site mail is explicitly unconfigured.
		fullUser, err := model.GetUserById(account.Id, true)
		if err != nil {
			common.ApiErrorT(c, "Invalid password")
			return false
		}
		if fullUser.Password != "" {
			if strings.TrimSpace(body.Password) == "" {
				common.ApiErrorT(c, "Invalid password")
				return false
			}
			if common.LoginLockedUser(fullUser.Id) || common.LoginLocked(fullUser.Username) || (fullUser.Email != "" && common.LoginLockedForSite(fullUser.Email, fullUser.SiteId)) {
				writeSecurityOperationError(c, model.ErrPasswordVerificationLocked)
				return false
			}
			attempt, attemptOK := common.BeginLoginAttempt(fullUser.Username, fullUser.SiteId, fullUser.Id)
			if !attemptOK {
				writeSecurityOperationError(c, model.ErrPasswordVerificationLocked)
				return false
			}
			defer attempt.Done()
			if !common.ValidatePasswordAndHash(body.Password, fullUser.Password) {
				if recErr := common.RecordLoginFailureUser(fullUser.Id); recErr != nil {
					common.SysError(common.LogText("security verification login failure lock unavailable: %s", recErr.Error()))
					writeSecurityOperationError(c, model.ErrPasswordVerificationLocked)
					return false
				}
				common.ApiErrorT(c, "Invalid password")
				return false
			}
		}
		verifiedTwoFA := authorization != nil && authorization.UserID == account.Id &&
			authorization.Scope == service.VerificationScopeAccountDelete && authorization.Method == service.VerificationMethodTwoFA
		if twoFA != nil && twoFA.IsEnabled && !verifiedTwoFA {
			if err := service.VerifyTwoFactorCode(twoFA, strings.TrimSpace(body.TwoFACode)); err != nil {
				common.ApiErrorT(c, "Two-factor verification failed")
				return false
			}
		}
		if fullUser.Password != "" {
			model.ClearAccountLoginFailures(fullUser.Id, fullUser.Username, fullUser.Email, fullUser.SiteId)
		}
		return true
	}
	code := strings.TrimSpace(body.Code)
	email := model.NormalizeEmail(account.Email)
	if code == "" || email == "" {
		common.ApiErrorT(c, "Email confirmation code is invalid")
		return false
	}
	_, status := common.ConsumeVerificationCodeWithKeyStatus(accountDeletionCodeKey(account.Id, email), code, common.AccountDeletionPurpose)
	if status != common.VerificationOK {
		common.ApiErrorT(c, "Email confirmation code is invalid")
		return false
	}
	return true
}
