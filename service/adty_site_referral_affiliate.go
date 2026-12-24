package service

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AdtySiteCustomerReferralInvitee struct {
	InviteeId       int    `json:"invitee_id"`
	InviteeUsername string `json:"invitee_username"`
	Rate            string `json:"rate"`
	RatePercent     string `json:"rate_percent"`
	CreatedAt       int64  `json:"created_at"`
}

type AdtySiteCustomerReferralProfile struct {
	SiteId            int    `json:"site_id"`
	SiteName          string `json:"site_name"`
	SiteStatus        string `json:"site_status"`
	Enabled           bool   `json:"enabled"`
	FundingPaused     bool   `json:"funding_paused"`
	AffiliateDisabled bool   `json:"affiliate_disabled,omitempty"`
	RateConfigured    bool   `json:"rate_configured"`
	Rate              string `json:"rate,omitempty"`
	RatePercent       string `json:"rate_percent,omitempty"`
	ObservationDays   *int64 `json:"observation_days,omitempty"`
	ReferralHourEstimate
	PendingNegativeUSD string                            `json:"pending_negative_usd"`
	InviteCode         string                            `json:"invite_code"`
	InviteURL          string                            `json:"invite_url"`
	InvitedCount       int64                             `json:"invited_count"`
	Invites            []AdtySiteCustomerReferralInvitee `json:"invites"`
	HasInviter         bool                              `json:"has_inviter"`
	InviterUsername    string                            `json:"inviter_username,omitempty"`
	CanBind            bool                              `json:"can_bind"`
}

func generateAdtySiteCustomerInviteCode() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, len(buf))
	for i, b := range buf {
		out[i] = adtySiteCustomerInviteAlphabet[int(b)%len(adtySiteCustomerInviteAlphabet)]
	}
	return string(out), nil
}

func ensureAdtySiteCustomerInviteCode(userID, siteID int) (string, error) {
	for range 8 {
		var code string
		retry := false
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			if err := lockPersonalReferralUsers(tx, userID); err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.AdtySiteCustomer{
				UserId:   userID,
				SiteId:   siteID,
				Status:   model.AdtySiteCustomerActive,
				JoinedAt: common.GetTimestamp(),
			}).Error; err != nil {
				return err
			}
			var cust model.AdtySiteCustomer
			if err := model.AdtyLockForUpdate(tx).Where("user_id = ?", userID).First(&cust).Error; err != nil {
				return err
			}
			if cust.InviteCode != nil && strings.TrimSpace(*cust.InviteCode) != "" {
				code = strings.TrimSpace(*cust.InviteCode)
				return nil
			}
			candidate, err := generateAdtySiteCustomerInviteCode()
			if err != nil {
				return err
			}
			var dup int64
			if err := tx.Model(&model.AdtySiteCustomer{}).Where("invite_code = ?", candidate).Count(&dup).Error; err != nil {
				return err
			}
			if dup > 0 {
				retry = true
				return nil
			}
			if err := tx.Model(&model.AdtySiteCustomer{}).Where("user_id = ?", userID).Update("invite_code", candidate).Error; err != nil {
				return err
			}
			code = candidate
			return nil
		})
		if err != nil {
			if isAdtyUniqueConflictError(err) {
				continue
			}
			return "", err
		}
		if !retry && code != "" {
			return code, nil
		}
	}
	return "", common.NewMessage("Failed to generate invite code")
}

func isAdtyUniqueConflictError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "23505") ||
		strings.Contains(msg, "1062") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "unique constraint")
}

// GetAdtySiteCustomerReferralProfile returns the subsite customer's level-1 invite
// code, registration link, site referral policy, invited users, and bind eligibility.
func GetAdtySiteCustomerReferralProfile(userID int) (*AdtySiteCustomerReferralProfile, error) {
	if userID <= 0 {
		return nil, common.NewMessage("No permission to perform this action")
	}
	var user model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "role", "status").First(&user, userID).Error; err != nil {
		return nil, err
	}
	if user.SiteId <= 0 || user.StaffSiteId > 0 || user.Role >= common.RoleAdminUser || user.Status != common.UserStatusEnabled {
		return nil, common.NewMessage("This invitation feature is only available to eligible accounts on this site")
	}
	var site model.AdtySite
	if err := model.DB.First(&site, user.SiteId).Error; err != nil {
		return nil, err
	}
	if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
		return nil, common.NewMessage("Site is not open for registration")
	}
	code, err := ensureAdtySiteCustomerInviteCode(user.Id, site.Id)
	if err != nil {
		return nil, err
	}
	rateRow, rateConfigured, rateErr := model.GetAdtySiteReferralRate(model.DB, site.Id)
	if rateErr != nil {
		return nil, rateErr
	}
	var invitedCount int64
	if err := model.DB.Model(&model.ReferralBinding{}).Where("site_id = ? AND inviter_user_id = ?", site.Id, user.Id).Count(&invitedCount).Error; err != nil {
		return nil, err
	}
	var rawInviteRows []model.ReferralBinding
	if err := model.DB.Where("site_id = ? AND inviter_user_id = ?", site.Id, user.Id).Order("id desc").Limit(50).Find(&rawInviteRows).Error; err != nil {
		return nil, err
	}
	inviteRows := make([]model.AdtySiteInvite, 0, len(rawInviteRows))
	for _, r := range rawInviteRows {
		inviteRows = append(inviteRows, r.ToAdtySiteInvite())
	}
	inviteeIDs := make([]int, 0, len(inviteRows))
	for _, row := range inviteRows {
		inviteeIDs = append(inviteeIDs, row.InviteeId)
	}
	userNames := map[int]string{}
	if len(inviteeIDs) > 0 {
		var users []model.User
		if err := model.DB.Select("id", "username").Where("id IN ?", inviteeIDs).Find(&users).Error; err != nil {
			return nil, err
		}
		for _, u := range users {
			userNames[u.Id] = u.Username
		}
	}
	invites := make([]AdtySiteCustomerReferralInvitee, 0, len(inviteRows))
	for _, row := range inviteRows {
		invites = append(invites, AdtySiteCustomerReferralInvitee{
			InviteeId:       row.InviteeId,
			InviteeUsername: userNames[row.InviteeId],
			Rate:            row.Rate.String(),
			RatePercent:     row.Rate.Mul(decimal.NewFromInt(100)).String(),
			CreatedAt:       row.CreatedAt,
		})
	}
	var boundRaw model.ReferralBinding
	boundLookup := model.DB.Where("site_id > 0 AND invitee_user_id = ?", user.Id).Limit(1).Find(&boundRaw)
	if boundLookup.Error != nil {
		return nil, boundLookup.Error
	}
	bound := boundRaw.ToAdtySiteInvite()
	hasInviter := boundLookup.RowsAffected > 0
	inviterUsername := ""
	if hasInviter {
		var inviter model.User
		if err := model.DB.Select("id", "username").First(&inviter, bound.InviterId).Error; err == nil {
			inviterUsername = inviter.Username
		}
	}
	var paid int64
	if err := model.DB.Model(&model.PaymentOrder{}).Where("user_id = ? AND status IN ?", user.Id, []string{common.TopUpStatusSuccess, model.TopUpStatusRefunded}).Count(&paid).Error; err != nil {
		return nil, err
	}
	siteName := strings.TrimSpace(AdtyBrandFor(&site).Name)
	if siteName == "" {
		siteName = site.Subdomain
	}
	baseURL := strings.TrimRight(AdtySitePublicBaseURL(&site), "/")
	inviteURL := "/register?site_invite=" + url.QueryEscape(code)
	if baseURL != "" {
		inviteURL = baseURL + inviteURL
	}
	effectiveRate := rateRow.Rate
	affiliateDisabled := false
	aff, found, affErr := loadSiteReferralAffiliateTx(model.DB, site.Id, user.Id)
	if affErr != nil {
		return nil, affErr
	}
	if found {
		if aff.Status == model.AdtySiteAffiliateStatusDisabled {
			affiliateDisabled = true
		}
		if aff.RateOverride != nil {
			effectiveRate = *aff.RateOverride
		}
	}
	estimate, err := ReferralProfileEstimate(GetAdtySiteInvitePendingHourUSD(site.Id, user.Id))
	if err != nil {
		return nil, err
	}
	pendingNegUSD, negErr := GetAdtySiteInvitePendingNegativeUSD(site.Id, user.Id)
	if negErr != nil {
		return nil, negErr
	}
	enabled := rateConfigured && rateRow.Enabled && effectiveRate.IsPositive() && !affiliateDisabled
	siteOpen := site.Status != model.AdtySiteStatusClosed && site.Status != model.AdtySiteStatusClosing && site.Status != model.AdtySiteStatusDeleting
	obsDays := effectiveSiteInviteObservationDays(site.MarketingPolicy)
	profile := &AdtySiteCustomerReferralProfile{
		SiteId:               site.Id,
		SiteName:             siteName,
		SiteStatus:           site.Status,
		Enabled:              enabled,
		FundingPaused:        enabled && siteInviteFundingPauseReason(&site) != "",
		AffiliateDisabled:    affiliateDisabled,
		RateConfigured:       rateConfigured,
		ObservationDays:      &obsDays,
		ReferralHourEstimate: estimate,
		PendingNegativeUSD:   pendingNegUSD.Round(8).String(),
		InviteCode:           code,
		InviteURL:            inviteURL,
		InvitedCount:         invitedCount,
		Invites:              invites,
		HasInviter:           hasInviter,
		InviterUsername:      inviterUsername,
		CanBind:              !hasInviter && paid == 0 && IsAdtyReferralEnabledForSite(site.Id) && siteOpen,
	}
	if rateConfigured {
		profile.Rate = effectiveRate.String()
		profile.RatePercent = effectiveRate.Mul(decimal.NewFromInt(100)).String()
	}
	return profile, nil
}

// AdtySiteInviteCookie is the server-signed HttpOnly cookie capturing a subsite invite click.
const AdtySiteInviteCookie = "adty_site_invite"

func adtySiteInviteCookieTTLDays(siteID int) int64 {
	ttlDays := int64(30)
	if siteID > 0 && model.DB != nil {
		var site model.AdtySite
		if err := model.DB.Select("id", "invite_cookie_ttl_days").First(&site, siteID).Error; err == nil {
			if site.MarketingPolicy.CookieTTLDays != nil && *site.MarketingPolicy.CookieTTLDays > 0 {
				ttlDays = *site.MarketingPolicy.CookieTTLDays
			}
		}
	}
	return ttlDays
}

// BuildAdtySiteInviteCookie builds a server-signed subsite invite cookie:
// base64("v1.<siteID>.<CODE>.<issuedUnix>.<hmac>").
func BuildAdtySiteInviteCookie(siteID int, code string, issuedAt time.Time) (string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	secret := referralSecret()
	if siteID <= 0 || code == "" || len(code) > 24 || secret == "" {
		return "", common.NewMessage("Unable to issue the invite session right now")
	}
	payload := fmt.Sprintf("v1.%d.%s.%d", siteID, code, issuedAt.Unix())
	return base64.StdEncoding.EncodeToString([]byte(payload + "." + common.HmacSha256(payload, secret))), nil
}

// ParseAdtySiteInviteCookie verifies the server-signed adty_site_invite cookie
// for siteID, rejecting unsigned, tampered, cross-site, missing-timestamp, or
// future-dated values (R2-51).
func ParseAdtySiteInviteCookie(siteID int, raw string, nowUnix int64) (code string, capturedAt int64, ok bool) {
	raw = strings.TrimSpace(raw)
	secret := referralSecret()
	if siteID <= 0 || raw == "" || secret == "" {
		return "", 0, false
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return "", 0, false
	}
	parts := strings.Split(string(decoded), ".")
	if len(parts) != 5 || parts[0] != "v1" {
		return "", 0, false
	}
	payload := strings.Join(parts[:4], ".")
	if !hmac.Equal([]byte(common.HmacSha256(payload, secret)), []byte(parts[4])) {
		return "", 0, false
	}
	parsedSiteID, err := strconv.Atoi(parts[1])
	if err != nil || parsedSiteID != siteID {
		return "", 0, false
	}
	code = strings.ToUpper(strings.TrimSpace(parts[2]))
	if code == "" || len(code) > 24 {
		return "", 0, false
	}
	ts, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || ts <= 0 {
		return "", 0, false
	}
	if nowUnix > 0 && ts > nowUnix+300 {
		return "", 0, false
	}
	return code, ts, true
}

// AdtySiteInviteCookieExpired reports whether a signed subsite invite cookie
// captured at capturedAt has exceeded the site's configured CookieTTLDays.
func AdtySiteInviteCookieExpired(siteID int, capturedAt, nowUnix int64) bool {
	if siteID <= 0 || capturedAt <= 0 {
		return true
	}
	if nowUnix > 0 && capturedAt > nowUnix+300 {
		return true
	}
	ttlDays := adtySiteInviteCookieTTLDays(siteID)
	return nowUnix-capturedAt > ttlDays*86400
}

// ValidateAdtySiteInviteCode verifies that code belongs to an active referrer on
// an open subsite with referral enabled and positive effective rate.
func ValidateAdtySiteInviteCode(siteID int, code string) (string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	if siteID <= 0 || code == "" || len(code) > 24 {
		return "", common.NewMessage("Invalid invite code")
	}
	var site model.AdtySite
	if err := model.DB.Select("id", "status").First(&site, siteID).Error; err != nil {
		return "", common.NewMessage("Invalid invite code")
	}
	if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusClosing || site.Status == model.AdtySiteStatusDeleting {
		return "", common.NewMessage("Site referral is not enabled")
	}
	rate, rateFound, rateErr := model.GetAdtySiteReferralRate(model.DB, siteID)
	if rateErr != nil || !rateFound || !rate.Enabled {
		return "", common.NewMessage("Site referral is not enabled")
	}
	var cust model.AdtySiteCustomer
	lookup := model.AdtyLiveSiteCustomer(model.DB).Where("site_id = ? AND invite_code = ?", siteID, code).Limit(1).Find(&cust)
	if lookup.Error != nil {
		return "", lookup.Error
	}
	if lookup.RowsAffected == 0 || cust.UserId <= 0 {
		return "", common.NewMessage("Invalid invite code")
	}
	if err := rejectTeamReferralTx(model.DB, cust.UserId); err != nil {
		return "", err
	}
	activeReferrer, userErr := isActiveSiteReferrerUserTx(model.DB, siteID, cust.UserId)
	if userErr != nil {
		return "", userErr
	}
	if !activeReferrer {
		return "", common.NewMessage("Site referral is not enabled")
	}
	effectiveRate := rate.Rate
	aff, found, affErr := loadSiteReferralAffiliateTx(model.DB, siteID, cust.UserId)
	if affErr != nil {
		return "", affErr
	}
	if found {
		if aff.Status == model.AdtySiteAffiliateStatusDisabled {
			return "", common.NewMessage("Site referral is not enabled")
		}
		if aff.RateOverride != nil {
			effectiveRate = *aff.RateOverride
		}
	}
	if !effectiveRate.IsPositive() {
		return "", common.NewMessage("Site referral is not enabled")
	}
	return code, nil
}

// SetAdtySiteInviteCookie writes a server-signed HttpOnly subsite invite cookie
// whose Max-Age matches the site's configured CookieTTLDays.
func SetAdtySiteInviteCookie(c *gin.Context, siteID int, code string) (int64, error) {
	value, err := BuildAdtySiteInviteCookie(siteID, code, time.Now())
	if err != nil {
		return 0, err
	}
	ttlDays := adtySiteInviteCookieTTLDays(siteID)
	maxAge := int(ttlDays * 86400)
	secure := adtyReferralCookieSecure(c)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(AdtySiteInviteCookie, value, maxAge, "/", "", secure, true)
	return ttlDays, nil
}

// ClearAdtySiteInviteCookie clears the server-signed subsite invite cookie.
func ClearAdtySiteInviteCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(AdtySiteInviteCookie, "", -1, "/", "", adtyReferralCookieSecure(c), true)
}

// BindSiteInviteByCodeFromIP resolves a subsite customer invite code within siteID
// and delegates binding to BindSiteInviteFromIP (same site, enabled referral, before first paid order).
func BindSiteInviteByCodeFromIP(siteID int, code string, inviteeID int, ipHash string) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	if siteID <= 0 || inviteeID <= 0 || code == "" || len(code) > 24 {
		return common.NewMessage("Invalid invite code")
	}
	rate, rateFound, rateErr := model.GetAdtySiteReferralRate(model.DB, siteID)
	if rateErr != nil || !rateFound || !rate.Enabled {
		return common.NewMessage("Site referral is not enabled")
	}
	var cust model.AdtySiteCustomer
	lookup := model.AdtyLiveSiteCustomer(model.DB).Where("site_id = ? AND invite_code = ?", siteID, code).Limit(1).Find(&cust)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected == 0 || cust.UserId <= 0 {
		return common.NewMessage("Invalid invite code")
	}
	effectiveRate := rate.Rate
	aff, found, affErr := loadSiteReferralAffiliateTx(model.DB, siteID, cust.UserId)
	if affErr != nil {
		return affErr
	}
	if found {
		if aff.Status == model.AdtySiteAffiliateStatusDisabled {
			return common.NewMessage("Site referral is not enabled")
		}
		if aff.RateOverride != nil {
			effectiveRate = *aff.RateOverride
		}
	}
	if !effectiveRate.IsPositive() {
		return common.NewMessage("Site referral is not enabled")
	}
	if cust.UserId == inviteeID {
		return common.NewMessage("You cannot invite yourself")
	}
	var inviter model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "status").First(&inviter, cust.UserId).Error; err != nil {
		return common.NewMessage("Invalid invite code")
	}
	if inviter.SiteId != siteID || inviter.StaffSiteId > 0 || inviter.Status != common.UserStatusEnabled {
		return common.NewMessage("Invalid invite code")
	}
	var invitee model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "status").First(&invitee, inviteeID).Error; err != nil {
		return err
	}
	if invitee.SiteId != siteID || invitee.StaffSiteId > 0 || invitee.Status != common.UserStatusEnabled {
		return common.NewMessage("This invitation feature is only available to eligible accounts on this site")
	}
	return BindSiteInviteFromIP(siteID, cust.UserId, inviteeID, ipHash)
}

// BindAdtySiteInviteByCodeForUser lets a logged-in subsite customer bind an inviter
// code manually before their first paid order.
func BindAdtySiteInviteByCodeForUser(userID int, code, ipHash string) error {
	if userID <= 0 {
		return common.NewMessage("No permission to perform this action")
	}
	var user model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id", "role", "status").First(&user, userID).Error; err != nil {
		return err
	}
	if user.SiteId <= 0 || user.StaffSiteId > 0 || user.Role >= common.RoleAdminUser || user.Status != common.UserStatusEnabled {
		return common.NewMessage("This invitation feature is only available to eligible accounts on this site")
	}
	return BindSiteInviteByCodeFromIP(user.SiteId, code, user.Id, ipHash)
}

func loadSiteReferralAffiliateTx(tx *gorm.DB, siteID, userID int) (model.AdtySiteReferralAffiliate, bool, error) {
	if tx == nil || siteID <= 0 || userID <= 0 {
		return model.AdtySiteReferralAffiliate{}, false, nil
	}
	hasAffTable, err := model.AdtyTableExists(tx, &model.ReferralAffiliate{})
	if err != nil {
		return model.AdtySiteReferralAffiliate{}, false, err
	}
	if !hasAffTable {
		return model.AdtySiteReferralAffiliate{}, false, nil
	}
	var raw model.ReferralAffiliate
	res := tx.Where("site_id = ? AND user_id = ?", siteID, userID).Limit(1).Find(&raw)
	if res.Error != nil {
		return model.AdtySiteReferralAffiliate{}, false, res.Error
	}
	if res.RowsAffected == 0 {
		return model.AdtySiteReferralAffiliate{}, false, nil
	}
	return raw.ToAdtySiteReferralAffiliate(), true, nil
}

func isSiteReferralAffiliateWithdrawalBlockedTx(tx *gorm.DB, siteID, userID int) (bool, error) {
	aff, found, _, err := lockSiteReferralAffiliateForRiskCheckTx(tx, siteID, userID)
	if err != nil || !found {
		return false, err
	}
	return aff.Status == model.AdtySiteAffiliateStatusDisabled || !aff.WithdrawalEnabled, nil
}

func recordSiteReferralAuditTx(tx *gorm.DB, siteID int, action string, targetUserID, operatorID int, reason, ip, ua string, oldValue, newValue any) error {
	if tx == nil || siteID <= 0 {
		return nil
	}
	oldJSON := ""
	if oldValue != nil {
		oldJSON = common.GetJsonString(oldValue)
	}
	newJSON := ""
	if newValue != nil {
		newJSON = common.GetJsonString(newValue)
	}
	_, err := model.RecordAdtySiteReferralAuditTx(tx, model.AdtySiteReferralAuditLog{
		SiteId:       siteID,
		Action:       strings.TrimSpace(action),
		TargetUserId: targetUserID,
		OperatorId:   operatorID,
		Reason:       truncateText(reason, 1000),
		Ip:           truncateText(ip, 64),
		UserAgent:    truncateText(ua, 512),
		OldValue:     oldJSON,
		NewValue:     newJSON,
	})
	return err
}

func upsertSiteReferralAffiliateRiskTx(tx *gorm.DB, siteID, userID int, freezeSettlement bool, riskReason, riskNote string) error {
	if tx == nil || siteID <= 0 || userID <= 0 {
		return nil
	}
	hasAffTable, err := model.AdtyTableExists(tx, &model.ReferralAffiliate{})
	if err != nil {
		return err
	}
	if !hasAffTable {
		return nil
	}
	seed := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{
		SiteId:            siteID,
		UserId:            userID,
		Status:            model.AdtySiteAffiliateStatusApproved,
		SettlementEnabled: true,
		WithdrawalEnabled: true,
	})
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "site_id"}, {Name: "user_id"}},
		DoNothing: true,
	}).Create(&seed).Error; err != nil {
		return err
	}
	var row model.ReferralAffiliate
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND user_id = ?", siteID, userID).First(&row).Error; err != nil {
		return err
	}
	updates := map[string]any{}
	if freezeSettlement {
		updates["settlement_enabled"] = false
	}
	if riskReason != "" {
		updates["risk_reason"] = riskReason
	}
	if riskNote != "" {
		updates["risk_note"] = riskNote
	}
	if len(updates) == 0 {
		return nil
	}
	return tx.Model(&model.ReferralAffiliate{}).Where("id = ?", row.Id).Updates(updates).Error
}

// AdtySiteAffiliateUpdateInput carries one owner adjustment to a single subsite affiliate.
type AdtySiteAffiliateUpdateInput struct {
	Action string                `json:"action"` // rate | disable | restore | freeze_settlement | restore_settlement | freeze_withdrawal | restore_withdrawal
	Rate   *common.DecimalNumber `json:"rate"`   // percentage 0..30; nil restores site default
	Reason string                `json:"reason"`
}

func (input AdtySiteAffiliateUpdateInput) ValidateRequest(ownerID, targetID int) error {
	if targetID <= 0 || ownerID == targetID {
		return common.NewMessage("Invalid parameters")
	}
	switch input.Action {
	case "rate":
		if input.Rate != nil {
			if input.Rate.IsNegative() {
				return common.NewMessage("Commission rate must be between 0% and 30%")
			}
			if input.Rate.GreaterThan(decimal.NewFromInt(30)) {
				return ErrAdtySiteReferralRateLimit
			}
		}
	case "disable", "restore", "freeze_settlement", "restore_settlement", "freeze_withdrawal", "restore_withdrawal":
	default:
		return common.NewMessage("Invalid parameters")
	}
	return nil
}

// UpdateAdtyOwnerSiteReferralAffiliate adjusts one affiliate on the owner's site
// (rate override <= 30%, disable/restore, freeze/restore settlement, freeze/restore withdrawal)
// and records the change in adty_site_referral_audit_logs.
func UpdateAdtyOwnerSiteReferralAffiliate(siteID, ownerID, targetUserID int, input AdtySiteAffiliateUpdateInput, ip, ua string) error {
	if siteID <= 0 || ownerID <= 0 || targetUserID <= 0 || targetUserID == ownerID {
		return common.NewMessage("Invalid parameters")
	}
	var lockedSite model.AdtySite
	var targetUser model.User
	var notifyTitleZh, notifyTitleEn, notifyBodyZh, notifyBodyEn string
	var shouldNotify bool
	var marginChanged bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		marginChanged = false
		sitePtr, err := verifyOwnerSiteWritableTx(tx, siteID, ownerID)
		if err != nil {
			return err
		}
		lockedSite = *sitePtr
		var target model.User
		if err := tx.Select("id", "site_id", "staff_site_id", "email", "setting").First(&target, targetUserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("User not found")
			}
			return err
		}
		targetUser = target
		belongs := target.SiteId == siteID && target.StaffSiteId == 0
		if !belongs {
			var invCount int64
			if err := tx.Model(&model.ReferralBinding{}).Where("site_id = ? AND inviter_user_id = ?", siteID, targetUserID).Count(&invCount).Error; err != nil {
				return err
			}
			var commCount int64
			if err := tx.Model(&model.ReferralCommission{}).Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?", model.ReferralProgramSiteInvite, siteID, targetUserID).Count(&commCount).Error; err != nil {
				return err
			}
			belongs = invCount > 0 || commCount > 0
		}
		if !belongs {
			return common.NewMessage("No permission to perform this action")
		}
		seed := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{
			SiteId:            siteID,
			UserId:            targetUserID,
			Status:            model.AdtySiteAffiliateStatusApproved,
			SettlementEnabled: true,
			WithdrawalEnabled: true,
		})
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "site_id"}, {Name: "user_id"}},
			DoNothing: true,
		}).Create(&seed).Error; err != nil {
			return err
		}
		var affRaw model.ReferralAffiliate
		if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND user_id = ?", siteID, targetUserID).First(&affRaw).Error; err != nil {
			return err
		}
		aff := affRaw.ToAdtySiteReferralAffiliate()
		var oldRatePct *common.DecimalNumber
		if aff.RateOverride != nil {
			oldRatePct = common.NewDecimalNumberPtr(aff.RateOverride.Mul(decimal.NewFromInt(100)).Round(4))
		}
		oldSnap := map[string]any{
			"rate_override":      oldRatePct,
			"status":             aff.Status,
			"settlement_enabled": aff.SettlementEnabled,
			"withdrawal_enabled": aff.WithdrawalEnabled,
		}
		updates := map[string]any{}
		switch input.Action {
		case "rate":
			if input.Rate == nil {
				updates["rate_override"] = nil
			} else {
				if input.Rate.IsNegative() {
					return common.NewMessage("Commission rate must be between 0% and 30%")
				}
				if input.Rate.GreaterThan(decimal.NewFromInt(30)) {
					return ErrAdtySiteReferralRateLimit
				}
				dec := input.Rate.Div(decimal.NewFromInt(100)).Round(6)
				if dec.GreaterThan(adtySiteMaxReferralRate) {
					return ErrAdtySiteReferralRateLimit
				}
				updates["rate_override"] = dec
			}
		case "disable":
			updates["status"] = model.AdtySiteAffiliateStatusDisabled
			updates["disabled_by"] = ownerID
			updates["disabled_at"] = time.Now().Unix()
		case "restore":
			updates["status"] = model.AdtySiteAffiliateStatusApproved
			updates["disabled_by"] = 0
			updates["disabled_at"] = 0
		case "freeze_settlement":
			updates["settlement_enabled"] = false
			if note := strings.TrimSpace(input.Reason); note != "" {
				updates["risk_note"] = note
			}
		case "restore_settlement":
			updates["settlement_enabled"] = true
			updates["risk_reason"] = ""
			updates["risk_note"] = ""
		case "freeze_withdrawal":
			updates["withdrawal_enabled"] = false
		case "restore_withdrawal":
			updates["withdrawal_enabled"] = true
		default:
			return common.NewMessage("Invalid parameters")
		}
		if err := tx.Model(&model.ReferralAffiliate{}).Where("id = ?", aff.Id).Updates(updates).Error; err != nil {
			return err
		}
		// R10-P1-03: Release only already-matured covered commissions held while this
		// affiliate's settlement was frozen; unexpired freeze-period rows remain covered
		// with their original observation_days and available_at until hourly release.
		// (Canonical lock order: AdtySite -> ReferralAffiliate -> ReferralCommission(id ASC) -> AdtySiteWallet -> AdtyCommissionOffset).
		if input.Action == "restore_settlement" {
			var coveredRows []model.ReferralCommission
			if err := model.AdtyLockForUpdate(tx).
				Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND status = ?",
					model.ReferralProgramSiteInvite, siteID, targetUserID, model.AdtySiteCommissionCovered).
				Order("id ASC").
				Find(&coveredRows).Error; err != nil {
				return err
			}
			now := time.Now()
			nowUnix := now.Unix()
			// Each invitee's unsettled closed-hour refunds hold back only that invitee's rows.
			releasable := make([]bool, len(coveredRows))
			hasDue := false
			for i := range coveredRows {
				row := coveredRows[i]
				if !(row.ObservationDays > 0 || row.CoveredAt > 0 && row.AvailableAt > row.CoveredAt) {
					releasable[i] = row.AvailableAt <= nowUnix
				} else {
					cutoff, err := referralReleaseCutoffTx(tx, siteID, row.InviteeUserId, now)
					if err != nil {
						return err
					}
					releasable[i] = row.AvailableAt > 0 && row.AvailableAt <= cutoff
				}
				hasDue = hasDue || releasable[i]
			}
			if hasDue {
				hasOffsetTable, tblErr := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
				if tblErr != nil {
					return tblErr
				}
				hasWalletTable, wErr := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
				if wErr != nil {
					return wErr
				}
				if hasOffsetTable && hasWalletTable {
					if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
						return err
					}
				}
				idemTag := fmt.Sprintf("restore-%d", nowUnix)
				for i := range coveredRows {
					if !releasable[i] {
						continue
					}
					_, _, mc, relErr := releaseMaturedSiteInviteCoveredRowTx(tx, siteID, &coveredRows[i], nowUnix, idemTag)
					if relErr != nil {
						return relErr
					}
					if mc {
						marginChanged = true
					}
				}
			}
		}
		// R2-P2-15: Notify the affected promoter via in-app notice (and site email after commit)
		// when their affiliate status is disabled or their effective commission rate is lowered.
		var siteRateRow model.AdtySiteReferralRate
		siteRateFound := false
		if rRow, ok, rErr := model.GetAdtySiteReferralRate(tx, siteID); rErr == nil {
			siteRateRow, siteRateFound = rRow, ok
		}
		oldEffective := decimal.Zero
		if aff.RateOverride != nil {
			oldEffective = *aff.RateOverride
		} else if siteRateFound {
			oldEffective = siteRateRow.Rate
		}
		if input.Action == "disable" && aff.Status != model.AdtySiteAffiliateStatusDisabled {
			shouldNotify = true
			notifyTitleZh = "推广员资格已停用"
			notifyTitleEn = "Referral affiliate status disabled"
			notifyBodyZh = "您在本站的推广员资格已被站长停用，停用后不再计提新的邀请佣金，已结算的可用佣金不受影响。"
			notifyBodyEn = "Your referral affiliate status on this site has been disabled by the site owner. New consumption will no longer accrue referral commissions; already-settled commissions remain unaffected."
		} else if input.Action == "rate" {
			newEffective := decimal.Zero
			if dec, ok := updates["rate_override"].(decimal.Decimal); ok {
				newEffective = dec
			} else if siteRateFound {
				newEffective = siteRateRow.Rate
			}
			if newEffective.LessThan(oldEffective) {
				shouldNotify = true
				oldPct := oldEffective.Mul(decimal.NewFromInt(100)).Round(4).String()
				newPct := newEffective.Mul(decimal.NewFromInt(100)).Round(4).String()
				notifyTitleZh = "个人推广返佣比例已调整"
				notifyTitleEn = "Your referral commission rate was updated"
				notifyBodyZh = fmt.Sprintf("您在本站的推广返佣比例已由 %s%% 调整为 %s%%，仅影响调整后的新结算周期。", oldPct, newPct)
				notifyBodyEn = fmt.Sprintf("Your referral commission rate on this site has been lowered from %s%% to %s%% for new settlement periods.", oldPct, newPct)
			}
		}
		if shouldNotify {
			if hasNoticeTable, nErr := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{}); nErr == nil && hasNoticeTable {
				now := time.Now().Unix()
				notice := model.AdtyNotificationPublication{
					IssuerSiteId:   siteID,
					PublisherId:    ownerID,
					PublisherName:  "site_owner",
					Title:          notifyTitleZh + " / " + notifyTitleEn,
					Content:        notifyBodyZh + "\n\n" + notifyBodyEn,
					Kind:           "system",
					Audience:       "user",
					TargetSiteId:   siteID,
					TargetSiteName: "user:" + strconv.Itoa(targetUserID),
					Business:       "site_referral_affiliate_change",
					Status:         "published",
					Revision:       1,
					PublishedAt:    now,
					UpdatedAt:      now,
					UpdatedBy:      ownerID,
					ReadKey:        adtyNotificationVersion("site-ref-aff:" + strconv.Itoa(siteID) + ":" + strconv.Itoa(targetUserID) + ":" + common.GetUUID()),
				}
				if err := tx.Create(&notice).Error; err != nil {
					return err
				}
			}
		}
		return recordSiteReferralAuditTx(tx, siteID, input.Action, targetUserID, ownerID, input.Reason, ip, ua, oldSnap, input)
	})
	if err != nil {
		return err
	}
	if marginChanged {
		refreshAdtySiteAutoTierAfterMarginChange(siteID, "site invite restore settlement offset")
	}
	if shouldNotify && strings.TrimSpace(targetUser.Email) != "" && AdtySendSiteEmailAsync != nil && EnsureAdtySiteMailConfigured(&lockedSite) == nil {
		brandName := AdtyBrandFor(&lockedSite).Name
		var subject string
		var msg AdtyMailMessage
		if AccountMailLanguageForUser(&targetUser) == i18n.LangZhCN {
			subject = brandName + "：" + notifyTitleZh
			msg = AdtyMailMessage{Title: notifyTitleZh, Intro: notifyBodyZh}
		} else {
			subject = brandName + ": " + notifyTitleEn
			msg = AdtyMailMessage{Title: notifyTitleEn, Intro: notifyBodyEn}
		}
		AdtySendSiteEmailAsync(&lockedSite, subject, strings.TrimSpace(targetUser.Email), AdtyRenderMail(&lockedSite, msg))
	}
	return nil
}

// AdtySiteReferralAuditLogItem is one subsite referral activity row matching main-site AuditLogPanel.
type AdtySiteReferralAuditLogItem struct {
	Id               int64  `json:"id"`
	SiteId           int    `json:"site_id"`
	Action           string `json:"action"`
	OperatorId       int    `json:"operator_id"`
	OperatorUsername string `json:"operator_username"`
	TargetUserId     int    `json:"target_user_id"`
	TargetUsername   string `json:"target_username"`
	Reason           string `json:"reason"`
	OldValue         string `json:"old_value"`
	NewValue         string `json:"new_value"`
	Ip               string `json:"ip"`
	CreatedAt        int64  `json:"created_at"`
}

// ListAdtyOwnerSiteReferralAuditLogs lists subsite referral activity newest first.
func ListAdtyOwnerSiteReferralAuditLogs(siteID, offset, limit int) ([]AdtySiteReferralAuditLogItem, int64, error) {
	if siteID <= 0 {
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, total, err := model.ListAdtySiteReferralAudits(model.DB, siteID, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	if total == 0 || len(rows) == 0 {
		return []AdtySiteReferralAuditLogItem{}, total, nil
	}
	ids := make([]int, 0, len(rows)*2)
	for _, r := range rows {
		ids = append(ids, r.OperatorId, r.TargetUserId)
	}
	users, err := loadSiteReferralUserSummaries(ids)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AdtySiteReferralAuditLogItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, AdtySiteReferralAuditLogItem{
			Id:               r.Id,
			SiteId:           r.SiteId,
			Action:           r.Action,
			OperatorId:       r.OperatorId,
			OperatorUsername: users[r.OperatorId].Username,
			TargetUserId:     r.TargetUserId,
			TargetUsername:   users[r.TargetUserId].Username,
			Reason:           r.Reason,
			OldValue:         r.OldValue,
			NewValue:         r.NewValue,
			Ip:               r.Ip,
			CreatedAt:        r.CreatedAt,
		})
	}
	return items, total, nil
}
