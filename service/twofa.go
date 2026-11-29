package service

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

type TwoFASetup struct {
	Secret      string   `json:"secret"`
	QRCodeData  string   `json:"qr_code_data"`
	BackupCodes []string `json:"backup_codes"`
	FlowToken   string   `json:"flow_token"`
	ExpiresAt   int64    `json:"expires_at"`
}

func resolveTwoFAIssuer(user *model.User, identity AuthIdentity) string {
	siteID := 0
	if user != nil {
		if user.SiteId > 0 {
			siteID = user.SiteId
		} else if user.StaffSiteId > 0 {
			siteID = user.StaffSiteId
		}
	}
	if siteID <= 0 {
		if issuedSiteID, ok := identity.IssuedSite(); ok && issuedSiteID > 0 {
			siteID = issuedSiteID
		}
	}
	if siteID > 0 {
		site := AdtySiteById(siteID)
		if site == nil && model.DB != nil {
			var dbSite model.AdtySite
			if res := model.DB.Where("id = ?", siteID).Limit(1).Find(&dbSite); res.Error == nil && res.RowsAffected > 0 {
				site = &dbSite
			}
		}
		if site != nil {
			if name := strings.TrimSpace(AdtyBrandFor(site).Name); name != "" {
				return name
			}
		}
	}
	return common.Get2FAIssuer()
}

func buildTOTPQRCodeData(secret, username, issuer string) string {
	issuer = strings.TrimSpace(issuer)
	if issuer == "" {
		issuer = common.Get2FAIssuer()
	}
	accountName := fmt.Sprintf("%s (%s)", username, issuer)
	label := fmt.Sprintf("%s:%s", issuer, accountName)
	query := url.Values{}
	query.Set("secret", secret)
	query.Set("issuer", issuer)
	query.Set("digits", "6")
	query.Set("period", "30")
	u := url.URL{
		Scheme:   "otpauth",
		Host:     "totp",
		Path:     "/" + label,
		RawPath:  "/" + url.PathEscape(label),
		RawQuery: query.Encode(),
	}
	return u.String()
}

func StartTwoFASetup(identity AuthIdentity, authorization *model.AuthFlowAuthorization) (*TwoFASetup, error) {
	if err := ValidateFlowAuthorization(identity, VerificationOperation{Scope: VerificationScopeTwoFASetup}, authorization); err != nil {
		return nil, err
	}
	user, err := model.GetUserById(identity.UserID, false)
	if err != nil {
		return nil, err
	}
	issuer := resolveTwoFAIssuer(user, identity)
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: user.Username,
		Period:      30,
		Digits:      otp.DigitsSix,
		Algorithm:   otp.AlgorithmSHA1,
	})
	if err != nil {
		return nil, err
	}
	codes, err := common.GenerateBackupCodes()
	if err != nil {
		return nil, err
	}
	expiresAt := time.Now().Add(5 * time.Minute)
	flowToken, err := model.CreateTwoFAEnrollment(identity, authorization, key.Secret(), codes, expiresAt)
	if err != nil {
		return nil, err
	}
	return &TwoFASetup{Secret: key.Secret(), QRCodeData: buildTOTPQRCodeData(key.Secret(), user.Username, issuer), BackupCodes: codes, FlowToken: flowToken, ExpiresAt: expiresAt.Unix()}, nil
}

func FinishTwoFASetup(identity AuthIdentity, flowToken, code string) error {
	flow, err := model.GetAuthFlow(flowToken, model.AuthFlowMatch{
		Purpose: model.AuthFlowPurposeTwoFASetup, UserId: identity.UserID, SessionId: identity.SessionID,
	})
	if errors.Is(err, model.ErrAuthFlowInvalid) || errors.Is(err, model.ErrAuthFlowExpired) || errors.Is(err, model.ErrAuthFlowConsumed) {
		return model.ErrTwoFASetupInvalid
	}
	if err != nil {
		return err
	}
	var payload struct {
		Authorization *model.AuthFlowAuthorization `json:"authorization"`
	}
	if err := common.UnmarshalJsonStr(flow.Payload, &payload); err != nil {
		return err
	}
	if err := ValidateFlowAuthorization(identity, VerificationOperation{Scope: VerificationScopeTwoFASetup}, payload.Authorization); err != nil {
		if errors.Is(err, model.ErrAuthFlowInvalid) {
			return model.ErrTwoFASetupInvalid
		}
		return err
	}
	return model.EnableTwoFAEnrollment(identity, flowToken, code)
}
