package service

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
)

var (
	ErrAccountEmailInvalid    = errors.New("Please enter a valid email address")
	ErrAccountEmailRestricted = errors.New("This email address is not allowed by the administrator's email policy.")
	ErrEmailBindingDelivery   = errors.New("Verification email could not be sent. Start email verification again.")
)

type EmailBindingData struct {
	FlowToken           string `json:"flow_token"`
	Email               string `json:"email"`
	CurrentEmail        string `json:"current_email,omitempty"`
	OldEmailRequired    bool   `json:"old_email_required"`
	ExpiresAt           int64  `json:"expires_at"`
	ResendAt            int64  `json:"resend_at"`
	NotificationWarning bool   `json:"notification_warning"`
}

// ValidateAccountEmailForSite validates an account email address against the
// target site's domain whitelist and alias restriction policy (or the main
// site's global policy when site is nil).
func ValidateAccountEmailForSite(site *model.AdtySite, email string) (string, error) {
	email = model.NormalizeEmail(email)
	if common.Validate.Var(email, "required,email,max=50") != nil {
		return "", ErrAccountEmailInvalid
	}
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return "", ErrAccountEmailInvalid
	}
	authCfg := AdtyEffectiveAuthSettingsForSite(site)
	if authCfg.EmailDomainRestrictionEnabled {
		allowed := slices.Contains(authCfg.EmailDomainWhitelist, parts[1])
		if !allowed {
			return "", ErrAccountEmailRestricted
		}
	}
	if authCfg.EmailAliasRestrictionEnabled && strings.ContainsAny(parts[0], "+.") {
		return "", ErrAccountEmailRestricted
	}
	return email, nil
}

func StartEmailBinding(identity AuthIdentity, authorization *model.AuthFlowAuthorization, email string, lang string, originHost ...string) (*EmailBindingData, error) {
	user, err := model.GetUserById(identity.UserID, false)
	if err != nil {
		return nil, err
	}
	targetSite := AdtySiteById(user.SiteId)
	email, err = ValidateAccountEmailForSite(targetSite, email)
	if err != nil {
		return nil, err
	}
	if err := EnsureAdtyRequestMailConfigured(targetSite); err != nil {
		return nil, err
	}
	context, err := common.Marshal(AccountBindingContext{Provider: "email", Email: email})
	if err != nil {
		return nil, err
	}
	if err := ValidateFlowAuthorization(identity, VerificationOperation{Scope: VerificationScopeAccountBind, Context: context}, authorization); err != nil {
		return nil, err
	}
	state := model.EmailBindingState{Authorization: authorization, SiteID: user.SiteId, CurrentEmail: model.NormalizeEmail(user.Email), Email: email, ResendAt: time.Now().Add(model.EmailBindingResendDelay).Unix()}
	requireOld := state.CurrentEmail != "" && authorization.Method != VerificationMethodTwoFA
	codes, err := generateEmailBindingCodes(requireOld)
	if err != nil {
		return nil, err
	}
	state.NewCodeHash, state.OldCodeHash = codes.NewHash, codes.OldHash
	token, flow, err := model.CreateEmailBinding(identity, state, originHost...)
	if err != nil {
		return nil, err
	}
	resolvedLang := strings.TrimSpace(lang)
	if resolvedLang == "" {
		resolvedLang = AccountMailLanguageForUser(user)
	} else {
		resolvedLang = i18n.OfficialLanguage(resolvedLang)
	}
	if err := sendEmailBindingCodes(state, codes, resolvedLang); err != nil {
		// A partially delivered pair must not leave a usable change request.
		_, _ = model.ConsumeAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeEmailBinding, UserId: identity.UserID, SessionId: identity.SessionID})
		if errors.Is(err, ErrAdtySiteMailNotConfigured) || errors.Is(err, ErrAdtyMainSiteMailNotConfigured) {
			return nil, err
		}
		return nil, ErrEmailBindingDelivery
	}
	data := emailBindingData(token, flow, &state)
	if state.CurrentEmail != "" && !requireOld {
		data.NotificationWarning = NotifyAccountSecurityChange(resolvedLang, state.CurrentEmail, identity.UserID, i18n.MsgSecurityEventEmailChangeRequested) != nil
	}
	return data, nil
}

func ResendAccountEmailBinding(identity AuthIdentity, token string, lang string, originHost ...string) (*EmailBindingData, error) {
	_, state, err := model.GetEmailBinding(identity, token, originHost...)
	if err != nil {
		return nil, err
	}
	context, err := common.Marshal(AccountBindingContext{Provider: "email", Email: state.Email})
	if err != nil {
		return nil, err
	}
	if err := ValidateFlowAuthorization(identity, VerificationOperation{Scope: VerificationScopeAccountBind, Context: context}, state.Authorization); err != nil {
		return nil, err
	}
	if state.ResendAt > time.Now().Unix() {
		return nil, model.ErrEmailBindingResendWait
	}
	if state.FailedAttempts >= model.EmailBindingMaxAttempts {
		return nil, model.ErrEmailBindingLocked
	}
	if err := EnsureAdtyRequestMailConfigured(AdtySiteById(state.SiteID)); err != nil {
		return nil, err
	}
	codes, err := generateEmailBindingCodes(state.OldCodeHash != "")
	if err != nil {
		return nil, err
	}
	flow, state, err := model.ResendEmailBinding(identity, token, codes.NewHash, codes.OldHash, originHost...)
	if err != nil {
		return nil, err
	}
	resolvedLang := strings.TrimSpace(lang)
	if resolvedLang == "" {
		resolvedLang = AccountMailLanguage(nil, identity.UserID)
	} else {
		resolvedLang = i18n.OfficialLanguage(resolvedLang)
	}
	if err := sendEmailBindingCodes(*state, codes, resolvedLang); err != nil {
		_, _ = model.ConsumeAuthFlow(token, model.AuthFlowMatch{Purpose: model.AuthFlowPurposeEmailBinding, UserId: identity.UserID, SessionId: identity.SessionID})
		if errors.Is(err, ErrAdtySiteMailNotConfigured) || errors.Is(err, ErrAdtyMainSiteMailNotConfigured) {
			return nil, err
		}
		return nil, ErrEmailBindingDelivery
	}
	return emailBindingData(token, flow, state), nil
}

func FinishEmailBinding(identity AuthIdentity, token, newCode, oldCode string, originHost ...string) (*model.EmailBindingState, error) {
	_, state, err := model.GetEmailBinding(identity, token, originHost...)
	if err != nil {
		return nil, err
	}
	context, err := common.Marshal(AccountBindingContext{Provider: "email", Email: state.Email})
	if err != nil {
		return nil, err
	}
	if err := ValidateFlowAuthorization(identity, VerificationOperation{Scope: VerificationScopeAccountBind, Context: context}, state.Authorization); err != nil {
		return nil, err
	}
	if _, err := ValidateAccountEmailForSite(AdtySiteById(state.SiteID), state.Email); err != nil {
		return nil, err
	}
	return model.CompleteEmailBinding(identity, token, state.Email, newCode, oldCode, originHost...)
}

type emailBindingCodes struct {
	New, Old         string
	NewHash, OldHash string
}

func generateEmailBindingCodes(requireOld bool) (emailBindingCodes, error) {
	var codes emailBindingCodes
	count := 1
	if requireOld {
		count = 2
	}
	for index := 0; index < count; {
		number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return codes, err
		}
		code := fmt.Sprintf("%06d", number.Int64())
		if code == codes.New {
			continue
		}
		hash, err := common.Password2Hash(code)
		if err != nil {
			return codes, err
		}
		if index == 0 {
			codes.New, codes.NewHash = code, hash
		} else {
			codes.Old, codes.OldHash = code, hash
		}
		index++
	}
	return codes, nil
}

func sendEmailBindingCodes(state model.EmailBindingState, codes emailBindingCodes, lang string) error {
	site := AdtySiteById(state.SiteID)
	if state.SiteID > 0 && !AdtySiteServesCustomers(site) {
		return ErrEmailBindingDelivery
	}
	brandName := AdtyBrandFor(site).Name
	ttlMinutes := int(model.EmailBindingTTL / time.Minute)
	var subject string
	var newMsg, oldMsg AdtyMailMessage
	if isChineseMailLanguage(lang) {
		subject = brandName + " 邮箱绑定确认"
		expiry := fmt.Sprintf("此验证码将在 %d 分钟后失效。", ttlMinutes)
		newMsg = AdtyMailMessage{
			Title:    "确认新邮箱地址",
			Intro:    "请输入下方验证码，确认将此邮箱地址绑定到您的账号。",
			Code:     codes.New,
			Footnote: expiry + "如果这不是您本人的操作，请勿向他人泄露此验证码。",
		}
		oldMsg = AdtyMailMessage{
			Title:    "确认更换邮箱地址",
			Intro:    "系统收到更换您账号绑定邮箱的请求，请输入下方验证码确认替换当前邮箱。",
			Code:     codes.Old,
			Footnote: expiry + "如果这不是您本人的操作，请勿向他人泄露此验证码并联系管理员。",
		}
	} else {
		subject = brandName + " email binding confirmation"
		expiry := fmt.Sprintf("This code expires in %d minutes. ", ttlMinutes)
		newMsg = AdtyMailMessage{
			Title:    "Confirm your new email address",
			Intro:    "Confirm linking this email address to your account.",
			Code:     codes.New,
			Footnote: expiry + "If you did not request this change, do not share this code.",
		}
		oldMsg = AdtyMailMessage{
			Title:    "Confirm your email address change",
			Intro:    "A change to your account email address was requested. Confirm replacing your current address.",
			Code:     codes.Old,
			Footnote: expiry + "If you did not request this change, do not share this code and contact your administrator.",
		}
	}
	if err := AdtySendSiteEmail(site, subject, state.Email, AdtyRenderMail(site, newMsg)); err != nil {
		return err
	}
	if codes.Old != "" {
		return AdtySendSiteEmail(site, subject, state.CurrentEmail, AdtyRenderMail(site, oldMsg))
	}
	return nil
}

func emailBindingData(token string, flow *model.AuthFlow, state *model.EmailBindingState) *EmailBindingData {
	return &EmailBindingData{
		FlowToken: token, Email: state.Email, CurrentEmail: common.MaskEmail(state.CurrentEmail),
		OldEmailRequired: state.OldCodeHash != "", ExpiresAt: flow.ExpiresAt.Unix(), ResendAt: state.ResendAt,
	}
}
