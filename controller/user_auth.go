package controller

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type LoginRequest struct {
	Username          string `json:"username"`
	Password          string `json:"password"`
	PasswordEncrypted string `json:"password_encrypted"`
	EncryptionKeyID   string `json:"encryption_key_id"`
}

func GetPasswordEncryptionKey(c *gin.Context) {
	if !common.PasswordLoginEncryptionEnabled {
		common.ApiSuccess(c, gin.H{"enabled": false})
		return
	}
	keyID, publicKey := common.PasswordEncryptionPublicKey()
	if keyID == "" || publicKey == "" {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}
	common.ApiSuccess(c, gin.H{
		"enabled":    true,
		"kid":        keyID,
		"public_key": publicKey,
	})
}

func Login(c *gin.Context) {
	if !service.AdtyEffectiveAuthSettings(c).PasswordLoginEnabled {
		common.ApiErrorT(c, "Password login has been disabled by administrator")
		return
	}
	var loginRequest LoginRequest
	err := common.DecodeJson(c.Request.Body, &loginRequest)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	username := loginRequest.Username
	password := loginRequest.Password
	if common.PasswordLoginEncryptionEnabled {
		if loginRequest.PasswordEncrypted == "" || loginRequest.EncryptionKeyID == "" {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		password, err = common.DecryptPassword(loginRequest.PasswordEncrypted, loginRequest.EncryptionKeyID)
		if err != nil {
			common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
			return
		}
	}
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	siteID := service.AdtyRequestSiteID(c)
	candID, hasCand := model.LookupLoginCandidateUserID(username, siteID)
	if adtyLoginLockedForSite(username, siteID) || (hasCand && adtyLoginLockedUser(candID)) {
		common.ApiError(c, adtyLoginFailureResponse())
		return
	}
	// Take an in-flight attempt before the password is compared. Checking the
	// lock and counting the failure are separate steps, so without this a burst
	// of concurrent requests would all pass the check above and each get a guess.
	attempt, ok := adtyBeginLoginAttempt(username, siteID, candID)
	if !ok {
		common.ApiError(c, adtyLoginFailureResponse())
		return
	}
	defer attempt.Done()
	user := model.User{
		Username: username,
		Password: password,
		SiteId:   siteID,
	}
	err = user.ValidateAndFill()
	if err != nil {
		switch {
		case errors.Is(err, model.ErrDatabase):
			common.SysLog(common.LogText("Login database error for user %s: %v", username, err))
			common.ApiErrorT(c, "Database error, please contact the administrator")
		case errors.Is(err, model.ErrUserEmptyCredentials):
			common.ApiErrorT(c, "Invalid parameters")
		default:
			lockUnavailable := false
			if recErr := adtyRecordLoginFailureForSite(username, siteID); recErr != nil {
				common.SysError(common.LogText("login failure lock unavailable: %s", recErr.Error()))
				lockUnavailable = true
			}
			if hasCand {
				if recErr := adtyRecordLoginFailureUser(candID); recErr != nil {
					common.SysError(common.LogText("login failure lock unavailable: %s", recErr.Error()))
					lockUnavailable = true
				}
			}
			if lockUnavailable {
				common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later"))
				return
			}
			common.ApiError(c, adtyLoginFailureResponse())
		}
		return
	}
	if !service.AdtySiteLoginAllowedForUser(c, &user) {
		lockUnavailable := false
		if recErr := adtyRecordLoginFailureForSite(username, siteID); recErr != nil {
			common.SysError(common.LogText("login failure lock unavailable: %s", recErr.Error()))
			lockUnavailable = true
		}
		if hasCand {
			if recErr := adtyRecordLoginFailureUser(candID); recErr != nil {
				common.SysError(common.LogText("login failure lock unavailable: %s", recErr.Error()))
				lockUnavailable = true
			}
		}
		if lockUnavailable {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later"))
			return
		}
		common.ApiError(c, adtyLoginFailureResponse())
		return
	}
	adtyClearLoginFailuresForSite(username, siteID)
	model.ClearAccountLoginFailuresForLogin(user.Id, user.Username, user.Email, user.SiteId)
	if user.SiteId != siteID && user.Email != "" {
		adtyClearLoginFailuresForSite(user.Email, siteID)
	}

	setupLogin(&user, c)
}

// loginMethodFromContext 根据请求路径推导登录方式，用于登录审计日志。
func loginMethodFromContext(c *gin.Context) string {
	if method := c.GetString("login_method"); method != "" {
		return method
	}
	switch c.FullPath() {
	case "/api/user/login":
		return "password"
	case "/api/user/login/2fa":
		return "2fa"
	default:
		return "unknown"
	}
}

// recordLoginAudit 记录登录成功审计日志（对所有用户启用，仅记录成功，不记录失败）。
func recordLoginAudit(user *model.User, c *gin.Context) {
	method := loginMethodFromContext(c)
	ip := c.ClientIP()
	extra := model.AuditOther{
		LoginMethod: method,
		UserAgent:   c.Request.UserAgent(),
	}
	content := fmt.Sprintf("Logged in successfully via %s", method)
	params := map[string]any{
		"method": method,
	}
	if verifiedMethod := c.GetString("login_verification_method"); verifiedMethod != "" {
		params["verification_method"] = verifiedMethod
	}
	model.RecordLoginLog(user.Id, user.Role, user.Username, content, ip, "login", params, extra, c)
}

// setupLogin evaluates the shared login policy after primary authentication.
func setupLogin(user *model.User, c *gin.Context) {
	// 二开：在发二次验证之前检查，不让别站的账号拿到 2FA 挑战（任务 11.2）
	if user != nil && user.Id > 0 && !service.AdtySiteLoginAllowedForUser(c, user) {
		common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
		return
	}
	siteID := service.AdtyRequestSiteID(c)
	challenge, err := service.StartLoginVerificationOnSite(user, loginMethodFromContext(c), siteID)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	if challenge != nil {
		setAuthNoStore(c)
		common.ApiSuccess(c, challenge)
		return
	}
	setupLoginAtAuthVersion(user, user.AuthVersion, c)
}

func setupLoginAtAuthVersion(user *model.User, expectedAuthVersion int64, c *gin.Context) {
	if user == nil || user.Id <= 0 || user.Status != common.UserStatusEnabled {
		common.ApiErrorT(c, "User has been banned")
		return
	}
	// 二开：分站客户只能在自己的分站登录（任务 11.2）
	if !service.AdtySiteLoginAllowedForUser(c, user) {
		common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
		return
	}
	currentUser, err := model.GetSelfUserById(user.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	bundle, err := service.CreateLoginSessionForRequest(
		c,
		user.Id,
		expectedAuthVersion,
		loginMethodFromContext(c),
		c.ClientIP(),
		c.Request.UserAgent(),
	)
	if err != nil {
		writeAuthSessionError(c, err)
		return
	}
	writeLoginResponse(c, currentUser, bundle)
}

func writeLoginResponse(c *gin.Context, user *model.User, bundle *service.AuthBundle) {
	c.Set("login_method", bundle.Session.LoginMethod)
	model.UpdateUserLastLoginAt(user.Id)
	service.WriteRefreshCookie(c, bundle.RefreshToken)
	setAuthNoStore(c)
	recordLoginAudit(user, c)
	// 二开：登录指纹（任务 6.5）
	service.AdtyRecordLoginFingerprint(c, user.Id)
	c.JSON(http.StatusOK, gin.H{
		"message": "",
		"success": true,
		"data": gin.H{
			"access_token":      bundle.AccessToken,
			"token_type":        bundle.TokenType,
			"access_expires_at": bundle.AccessExpiresAt,
			"session":           bundle.Session,
			"user":              buildSelfUserData(user),
		},
	})
}

func Register(c *gin.Context) {
	reqSite := service.AdtySiteForRequest(c)
	authCfg := service.AdtyEffectiveAuthSettingsForSite(reqSite)
	if !authCfg.RegisterEnabled {
		common.ApiErrorT(c, "New user registration has been disabled by administrator")
		return
	}
	if !authCfg.PasswordRegisterEnabled {
		common.ApiErrorT(c, "Password registration has been disabled by administrator")
		return
	}
	var payload struct {
		model.User
		AgreementAccepted bool    `json:"agreement_accepted"`
		SiteInviteCode    *string `json:"site_invite_code"`
	}
	err := common.DecodeJson(c.Request.Body, &payload)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	user := payload.User
	if service.AdtyLegalConsentRequiredForRequest(c) && !payload.AgreementAccepted {
		common.ApiErrorT(c, "Accept the current terms first")
		return
	}
	user.Username = strings.TrimSpace(user.Username)
	user.Email = model.NormalizeEmail(user.Email)
	if user.Username == "" || !model.ValidateUsernameNoControl(user.Username) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := common.Validate.Struct(&user); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// 二开：在分站注册就归这个站（任务 11.2）；关站中的分站不再接受注册
	siteId, registrable := service.AdtyRegisterSiteId(c)
	if !registrable {
		common.ApiErrorT(c, "New user registration has been disabled by administrator")
		return
	}
	if authCfg.EmailVerificationEnabled {
		if user.Email == "" || user.VerificationCode == "" {
			common.ApiErrorT(c, "Email verification is enabled, please enter email address and verification code")
			return
		}
		validatedEmail, emailErr := service.ValidateAccountEmailForSite(reqSite, user.Email)
		if emailErr != nil {
			writeSecurityOperationError(c, emailErr)
			return
		}
		user.Email = validatedEmail
		// G.14.5: consume on a successful check. If a later register write
		// fails, the client must request a new code; do not restore this one.
		_, status := common.ConsumeVerificationCodeWithKeyStatus(model.SiteEmailCodeKey(user.Email, siteId), user.VerificationCode, common.EmailVerificationPurpose)
		if status != common.VerificationOK {
			common.ApiErrorT(c, "Verification code is incorrect or has expired")
			return
		}
		if err := model.EnsureEmailAvailable(user.Email, siteId, 0); err != nil {
			if errors.Is(err, model.ErrEmailAlreadyTaken) {
				// 二开：和验证码错误同一句话，不暴露邮箱已注册（任务 7.3）
				common.ApiErrorT(c, "Verification code is incorrect or has expired")
				return
			}
			common.ApiErrorT(c, "Database error, please contact the administrator")
			return
		}
	}
	emailForExistCheck := ""
	if authCfg.EmailVerificationEnabled {
		emailForExistCheck = user.Email
	}
	exist, err := model.CheckUserExistOrDeleted(user.Username, emailForExistCheck, siteId)
	if err != nil {
		common.ApiErrorT(c, "Database error, please contact the administrator")
		common.SysLog(common.LogText("CheckUserExistOrDeleted error: %v", err))
		return
	}
	if exist {
		common.ApiErrorT(c, "Username already exists or has been deleted")
		return
	}
	cleanUser := model.User{
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.Username,
		Role:        common.RoleCommonUser, // 明确设置角色为普通用户
		Group:       "",
		SiteId:      siteId,
	}
	if authCfg.EmailVerificationEnabled {
		cleanUser.Email = user.Email
	}
	// The consent check and SHA-256 audit record run inside the same transaction
	// against the FOR UPDATE locked AdtySite row so concurrent legal-doc publishes
	// or updates cannot bypass consent or log stale hashes.
	var consentAudit *model.AuditLog
	recordConsent := func(tx *gorm.DB, created *model.User, lockedSite *model.AdtySite) error {
		consentSite := lockedSite
		if consentSite == nil && created.SiteId > 0 {
			consentSite = reqSite
		}
		var auditErr error
		consentAudit, auditErr = service.AdtyValidateAndAppendLegalConsentTx(tx, c.ClientIP(), created.Id, consentSite, payload.AgreementAccepted, "register")
		return auditErr
	}
	if err := cleanUser.InsertWithSiteHook(0, recordConsent); err != nil {
		if errors.Is(err, model.ErrSiteRegistrationUnavailable) {
			common.ApiErrorT(c, "New user registration has been disabled by administrator")
			return
		}
		if errors.Is(err, model.ErrEmailAlreadyTaken) {
			common.ApiErrorT(c, "Verification code is incorrect or has expired") // 二开：任务 7.3
			return
		}
		if errors.Is(err, model.ErrUsernameAlreadyTaken) {
			common.ApiErrorT(c, "Username already exists or has been deleted")
			return
		}
		common.ApiError(c, err)
		return
	}

	// 获取插入后的用户ID
	var insertedUser model.User
	if cleanUser.Id > 0 {
		if err := model.DB.First(&insertedUser, cleanUser.Id).Error; err != nil {
			common.ApiErrorT(c, "User registration failed or user ID retrieval failed")
			return
		}
	} else if err := model.DB.Where("LOWER(username) = ?", model.NormalizeUsername(cleanUser.Username)).First(&insertedUser).Error; err != nil {
		common.ApiErrorT(c, "User registration failed or user ID retrieval failed")
		return
	}
	// 二开：注册即推广员、按推广 cookie 绑定、记指纹（任务 6.2、6.5）
	service.AdtyAfterRegister(c, &insertedUser)
	if insertedUser.SiteId > 0 {
		nowUnix := common.GetTimestamp()
		cookieRaw, cookieErr := c.Cookie(service.AdtySiteInviteCookie)
		hasCookie := cookieErr == nil && strings.TrimSpace(cookieRaw) != ""
		siteInviteCode := ""
		fromCookie := false
		var cookieCapturedAt int64
		if payload.SiteInviteCode != nil {
			// Explicit user input (including explicit empty string "" when the user clears the input) overrides cookie attribution.
			siteInviteCode = strings.TrimSpace(*payload.SiteInviteCode)
		} else if explicitQueryCode := strings.TrimSpace(c.Query("site_invite")); explicitQueryCode != "" {
			siteInviteCode = explicitQueryCode
		} else if hasCookie {
			if parsedCode, capturedAt, ok := service.ParseAdtySiteInviteCookie(insertedUser.SiteId, cookieRaw, nowUnix); ok {
				siteInviteCode = parsedCode
				cookieCapturedAt = capturedAt
				fromCookie = true
			}
		}
		if siteInviteCode != "" {
			if fromCookie && service.AdtySiteInviteCookieExpired(insertedUser.SiteId, cookieCapturedAt, nowUnix) {
				common.SysLog(common.LogText("site invite bind on register skipped user_id=%d site_id=%d: invite cookie expired", insertedUser.Id, insertedUser.SiteId))
			} else if bindErr := service.BindSiteInviteByCodeFromIP(insertedUser.SiteId, siteInviteCode, insertedUser.Id, service.HashReferralRiskValue(c.ClientIP())); bindErr != nil {
				common.SysLog(common.LogText("site invite bind on register skipped user_id=%d site_id=%d: %s", insertedUser.Id, insertedUser.SiteId, bindErr.Error()))
			}
		}
		if hasCookie {
			service.ClearAdtySiteInviteCookie(c)
		}
	}
	if payload.AgreementAccepted {
		model.RecordLog(insertedUser.Id, model.LogTypeSystem, common.NewMessage("Accepted the current user agreement and privacy policy"))
		service.DeliverAdtyCommittedAudit(consentAudit)
	}
	// 生成默认令牌（R2-46：仅在存在可用非 auto 分组时为该分组创建默认 Key，绝不创建空分组 Key）
	if constant.GenerateDefaultToken {
		usableGroups := service.GetUserUsableGroups(insertedUser.Group)
		defaultGroup := ""
		groupNames := make([]string, 0, len(usableGroups))
		for g := range usableGroups {
			trimmed := strings.TrimSpace(g)
			if trimmed == "" || trimmed == "auto" || !service.SiteGroupAllowed(insertedUser.SiteId, trimmed) {
				continue
			}
			groupNames = append(groupNames, trimmed)
		}
		slices.Sort(groupNames)
		if len(groupNames) > 0 {
			defaultGroup = groupNames[0]
		}
		if defaultGroup != "" {
			key, err := common.GenerateKey()
			if err != nil {
				common.ApiErrorT(c, "Failed to generate default token")
				common.SysLog(common.LogText("failed to generate token key: %s", err.Error()))
				return
			}
			token := model.Token{
				UserId:             insertedUser.Id, // 使用插入后的用户ID
				Name:               i18n.T(c, i18n.MsgUserDefaultTokenName, map[string]any{"Username": cleanUser.Username}),
				Key:                key,
				Group:              defaultGroup,
				CreatedTime:        common.GetTimestamp(),
				AccessedTime:       common.GetTimestamp(),
				ExpiredTime:        -1,     // 永不过期
				RemainQuota:        500000, // 示例额度
				UnlimitedQuota:     true,
				ModelLimitsEnabled: false,
			}
			token.AllowUserQuotaQuery = true
			if err := token.InsertWithLimit(operation_setting.GetMaxUserTokens()); err != nil && !errors.Is(err, model.ErrTokenLimit) {
				common.ApiErrorT(c, "Failed to create default token")
				return
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}
