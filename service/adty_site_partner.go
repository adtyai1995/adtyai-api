package service

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Partner referral (R-49): signed click attribution cookie, public partner lead
// intake, Root lead/binding management, hourly partner settlement, close hooks,
// and anonymized owner views.

const (
	AdtyPartnerRefCookie             = "adty_partner_ref"
	adtyPartnerCookieTTLDays         = 30
	adtyPartnerCookieDomainPrefix    = "partner:"
	adtyNotifyTypePartnerLead        = "adty_partner_lead"
	AdtyPartnerLateBindWindowSeconds = 7 * 86400
	AdtyPartnerDefaultRatePercent    = 5.0
)

var (
	ErrAdtyPartnerCodeInvalid  = common.NewMessage("Invalid or inactive partner referral code")
	ErrAdtyPartnerLeadNotFound = common.NewMessage("Partner lead not found")
)

var adtyPartnerValidChannels = map[string]struct{}{
	"telegram": {},
	"wechat":   {},
	"email":    {},
	"other":    {},
}

// AdtyPartnerDefaultRateFloat returns the configured global partner referral
// default commission rate in percent (defaults to 5.0%).
func AdtyPartnerDefaultRateFloat() float64 {
	cfg := resellerSetting()
	if cfg != nil && cfg.PartnerReferralDefaultRate != nil {
		return *cfg.PartnerReferralDefaultRate
	}
	return AdtyPartnerDefaultRatePercent
}

func adtyPartnerDefaultRatePercent() decimal.Decimal {
	return decimal.NewFromFloat(AdtyPartnerDefaultRateFloat()).Round(6)
}

// AdtyPartnerFreezeDays returns the configured partner referral commission freeze
// duration in days, clamped to [0, 90].
func AdtyPartnerFreezeDays() int {
	cfg := resellerSetting()
	if cfg == nil {
		return 7
	}
	return max(0, min(cfg.PartnerReferralFreezeDays, 90))
}

// AdtyPartnerRateTierCode identifies which tier, if any, supplies a referral rate.
func AdtyPartnerRateTierCode(site *model.AdtySite) string {
	if site == nil || site.ReferrerRate != nil {
		return ""
	}
	basis := site.ReferrerInheritanceBasis.Data
	if basis == nil {
		return strings.TrimSpace(site.TierCode)
	}
	if basis.Source == model.AdtyPartnerRateSourceTier {
		return strings.TrimSpace(basis.TierCode)
	}
	return ""
}

// ResolveAdtyPartnerRatePercent uses a previously loaded tier to resolve the
// same inheritance policy for settlement and batch administrative reads.
func ResolveAdtyPartnerRatePercent(site *model.AdtySite, tier *model.AdtySiteTier) (decimal.Decimal, string, error) {
	if site != nil {
		if site.ReferrerRate != nil {
			return *site.ReferrerRate, model.AdtyPartnerRateSourceOverride, nil
		}
		if basis := site.ReferrerInheritanceBasis.Data; basis != nil {
			switch basis.Source {
			case model.AdtyPartnerRateSourceTier:
				if tier == nil || tier.Code != basis.TierCode {
					return decimal.Zero, "", ErrAdtySiteTierNotFound
				}
			case model.AdtyPartnerRateSourceGlobal:
				return adtyPartnerDefaultRatePercent(), model.AdtyPartnerRateSourceGlobal, nil
			default:
				return decimal.Zero, "", ErrAdtySiteTierInvalid
			}
		}
	}
	if tier != nil && tier.PartnerReferralRate != nil {
		return *tier.PartnerReferralRate, model.AdtyPartnerRateSourceTier, nil
	}
	return adtyPartnerDefaultRatePercent(), model.AdtyPartnerRateSourceGlobal, nil
}

// resolveAdtyPartnerRatePercentTx resolves the live inherited rate without
// taking a tier lock after settlement has locked site rows.
func resolveAdtyPartnerRatePercentTx(tx *gorm.DB, referredSite *model.AdtySite) (decimal.Decimal, string, error) {
	code := AdtyPartnerRateTierCode(referredSite)
	if tx == nil {
		tx = model.DB
	}
	if code == "" || tx == nil {
		return ResolveAdtyPartnerRatePercent(referredSite, nil)
	}
	hasTierTable, err := model.AdtyTableExists(tx, &model.AdtySiteTier{})
	if err != nil {
		return decimal.Zero, "", err
	}
	if !hasTierTable {
		return ResolveAdtyPartnerRatePercent(referredSite, nil)
	}
	var tier model.AdtySiteTier
	result := tx.Select("code", "partner_referral_rate").Where("code = ?", code).Limit(1).Find(&tier)
	if result.Error != nil {
		return decimal.Zero, "", result.Error
	}
	if result.RowsAffected == 0 {
		return ResolveAdtyPartnerRatePercent(referredSite, nil)
	}
	return ResolveAdtyPartnerRatePercent(referredSite, &tier)
}

func validateAdtyPartnerRate(rate decimal.Decimal) error {
	if rate.IsNegative() || rate.GreaterThan(decimal.NewFromInt(50)) || !rate.Equal(rate.Truncate(6)) {
		return common.NewMessage("Partner referral rate must be between 0% and 50%")
	}
	return nil
}

// BuildAdtyPartnerCookie creates an HMAC-SHA256 signed partner referral cookie
// payload with a distinct "partner:" domain prefix so user referral cookies and
// partner referral cookies cannot cross-talk.
func BuildAdtyPartnerCookie(code string, issuedAt time.Time) (string, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	secret := referralSecret()
	if code == "" || strings.ContainsAny(code, ".: \t\r\n") || secret == "" {
		return "", common.NewMessage("Unable to issue the partner referral cookie right now")
	}
	payload := fmt.Sprintf("%s%s.%d", adtyPartnerCookieDomainPrefix, code, issuedAt.Unix())
	sig := common.HmacSha256(payload, secret)
	return base64.StdEncoding.EncodeToString([]byte(payload + "." + sig)), nil
}

// ParseAdtyPartnerCookie verifies the HMAC signature, domain prefix, and 30-day
// TTL of a signed partner referral cookie and returns the normalized partner code.
func ParseAdtyPartnerCookie(raw string, now time.Time) (string, error) {
	secret := referralSecret()
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || secret == "" {
		return "", ErrAdtyPartnerCodeInvalid
	}
	parts := strings.Split(string(decoded), ".")
	if len(parts) != 3 {
		return "", ErrAdtyPartnerCodeInvalid
	}
	if !strings.HasPrefix(parts[0], adtyPartnerCookieDomainPrefix) {
		return "", ErrAdtyPartnerCodeInvalid
	}
	payload := parts[0] + "." + parts[1]
	if !hmac.Equal([]byte(common.HmacSha256(payload, secret)), []byte(parts[2])) {
		return "", ErrAdtyPartnerCodeInvalid
	}
	issued, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", ErrAdtyPartnerCodeInvalid
	}
	issuedAt := time.Unix(issued, 0)
	if issuedAt.After(now.Add(5*time.Minute)) || issuedAt.Add(time.Duration(adtyPartnerCookieTTLDays)*24*time.Hour).Before(now) {
		return "", ErrAdtyPartnerCodeInvalid
	}
	code := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(parts[0], adtyPartnerCookieDomainPrefix)))
	if code == "" || strings.ContainsAny(code, ".: \t\r\n") {
		return "", ErrAdtyPartnerCodeInvalid
	}
	return code, nil
}

// SetAdtyPartnerCookie sets the signed HttpOnly adty_partner_ref cookie (30d, SameSite=Lax).
func SetAdtyPartnerCookie(c *gin.Context, code string) error {
	value, err := BuildAdtyPartnerCookie(code, time.Now())
	if err != nil {
		return err
	}
	maxAge := adtyPartnerCookieTTLDays * 86400
	secure := adtyReferralCookieSecure(c)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(AdtyPartnerRefCookie, value, maxAge, "/", "", secure, true)
	return nil
}

// ClearAdtyPartnerCookie expires the adty_partner_ref cookie.
func ClearAdtyPartnerCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(AdtyPartnerRefCookie, "", -1, "/", "", adtyReferralCookieSecure(c), true)
}

// ReadAdtyPartnerCookieCode returns the verified partner code from the request cookie, or empty string.
func ReadAdtyPartnerCookieCode(c *gin.Context) string {
	if c == nil {
		return ""
	}
	raw, err := c.Cookie(AdtyPartnerRefCookie)
	if err != nil || strings.TrimSpace(raw) == "" {
		return ""
	}
	code, err := ParseAdtyPartnerCookie(raw, time.Now())
	if err != nil {
		return ""
	}
	return code
}

func validateActivePartnerCodeTx(tx *gorm.DB, rawCode string) (*model.AdtySite, error) {
	if tx == nil {
		tx = model.DB
	}
	normalized := strings.ToUpper(strings.TrimSpace(rawCode))
	if normalized == "" || len(normalized) > 24 {
		return nil, ErrAdtyPartnerCodeInvalid
	}
	var site model.AdtySite
	res := tx.Where("partner_code = ?", normalized).Limit(1).Find(&site)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		res = tx.Where("UPPER(partner_code) = ?", normalized).Limit(1).Find(&site)
		if res.Error != nil {
			return nil, res.Error
		}
	}
	if res.RowsAffected == 0 || site.Id == 0 || site.Status != model.AdtySiteStatusActive {
		return nil, ErrAdtyPartnerCodeInvalid
	}
	return &site, nil
}

// ValidateActivePartnerCode resolves a partner referral code only when the owning
// site is currently active. Entering closing immediately invalidates the link.
func ValidateActivePartnerCode(code string) (*model.AdtySite, error) {
	return validateActivePartnerCodeTx(model.DB, code)
}

type AdtyPartnerLeadInput struct {
	ContactName      string `json:"contact_name"`
	ContactChannel   string `json:"contact_channel"`
	ContactValue     string `json:"contact_value"`
	EstimatedVolume  string `json:"estimated_volume"`
	Note             string `json:"note"`
	ReferralCode     string `json:"referral_code"`
	OwnerUsername    string `json:"owner_username"`
	OwnerPassword    string `json:"owner_password"`
	OwnerEmail       string `json:"owner_email"`
	VerificationCode string `json:"verification_code"`
	OwnerDisplayName string `json:"owner_display_name"`
	DesiredSiteName  string `json:"desired_site_name"`
	DesiredSubdomain string `json:"desired_subdomain"`
	DeviceHash       string `json:"device_hash"`
	RequireEmailCode bool   `json:"-"`
}

// SubmitAdtyPartnerLead validates and stores a prospective subsite partner inquiry,
// hashes the applicant's owner password, verifies optional email OTP, resolves
// referral attribution, and asynchronously alerts Root admins.
func SubmitAdtyPartnerLead(input AdtyPartnerLeadInput, ip, cookieCode string) (*model.AdtyPartnerLead, string, error) {
	contactName := strings.TrimSpace(input.ContactName)
	if n := utf8.RuneCountInString(contactName); n < 1 || n > 100 {
		return nil, "", common.NewMessage("Contact name must be between 1 and 100 characters")
	}
	contactChannel := strings.ToLower(strings.TrimSpace(input.ContactChannel))
	if _, ok := adtyPartnerValidChannels[contactChannel]; !ok {
		return nil, "", common.NewMessage("Invalid contact channel")
	}
	contactValue := strings.TrimSpace(input.ContactValue)
	if n := utf8.RuneCountInString(contactValue); n < 1 || n > 200 {
		return nil, "", common.NewMessage("Contact value must be between 1 and 200 characters")
	}
	estimatedVolume := strings.TrimSpace(input.EstimatedVolume)
	if utf8.RuneCountInString(estimatedVolume) > 128 {
		return nil, "", common.NewMessage("Estimated volume must be at most 128 characters")
	}
	note := strings.TrimSpace(input.Note)
	if utf8.RuneCountInString(note) > 1000 {
		return nil, "", common.NewMessage("Note must be at most 1000 characters")
	}

	ownerUsername := strings.TrimSpace(input.OwnerUsername)
	if !validAdtyNewOwnerUsername(ownerUsername) {
		return nil, "", common.NewMessage("Owner username must be 3 to 20 characters and cannot contain @")
	}
	if err := common.ValidateNewAccountPassword(input.OwnerPassword); err != nil {
		return nil, "", err
	}
	ownerEmail, emailErr := ValidateAccountEmailForSite(nil, input.OwnerEmail)
	if emailErr != nil {
		return nil, "", emailErr
	}
	ownerDisplayName := adtyPlainText(input.OwnerDisplayName, false)
	if utf8.RuneCountInString(ownerDisplayName) > 20 {
		return nil, "", common.NewMessage("Owner display name must be at most 20 characters")
	}
	desiredSiteName := adtyPlainText(input.DesiredSiteName, false)
	if utf8.RuneCountInString(desiredSiteName) > adtyBrandNameMax {
		return nil, "", common.NewMessage("Desired site name must be at most 40 characters")
	}
	desiredSubdomain := ""
	if strings.TrimSpace(input.DesiredSubdomain) != "" {
		normSub, subErr := AdtyNormalizeSubdomain(input.DesiredSubdomain)
		if subErr != nil {
			return nil, "", subErr
		}
		desiredSubdomain = normSub
	}

	var referrerSite *model.AdtySite
	resolvedCode := ""
	// The click endpoint validates the invitation and signs its cookie. The
	// submitted code only confirms which invitation the applicant saw.
	linkCode := strings.ToUpper(strings.TrimSpace(cookieCode))
	expectedCode := strings.ToUpper(strings.TrimSpace(input.ReferralCode))
	if expectedCode != "" && expectedCode != linkCode {
		return nil, "", ErrAdtyPartnerCodeInvalid
	}
	if linkCode != "" {
		site, err := ValidateActivePartnerCode(linkCode)
		if err != nil && (expectedCode != "" || !errors.Is(err, ErrAdtyPartnerCodeInvalid)) {
			return nil, "", err
		}
		if site != nil {
			referrerSite = site
			resolvedCode = strings.TrimSpace(*site.PartnerCode)
		}
	}

	common.OptionMapRWMutex.RLock()
	emailVerifyRequired := common.EmailVerificationEnabled
	common.OptionMapRWMutex.RUnlock()
	if input.RequireEmailCode {
		emailVerifyRequired = true
	}
	if emailVerifyRequired {
		code := strings.TrimSpace(input.VerificationCode)
		if code == "" {
			return nil, "", common.NewMessage("Verification code is incorrect or has expired")
		}
		_, status := common.ConsumeVerificationCodeWithKeyStatus(
			model.SiteEmailCodeKey(ownerEmail, 0),
			code,
			common.PartnerApplyEmailPurpose,
		)
		if status != common.VerificationOK {
			return nil, "", common.NewMessage("Verification code is incorrect or has expired")
		}
	}

	emailConflictErr := common.NewMessage("Email is already registered")
	if emailVerifyRequired {
		emailConflictErr = common.NewMessage("Verification code is incorrect or has expired")
	}

	ownerPasswordHash, err := common.HashAccountPassword(input.OwnerPassword)
	if err != nil {
		return nil, "", err
	}

	referrerSiteID := 0
	if referrerSite != nil {
		referrerSiteID = referrerSite.Id
	}
	lead := &model.AdtyPartnerLead{
		ReferrerSiteId:    referrerSiteID,
		ReferralCode:      resolvedCode,
		ContactName:       contactName,
		ContactChannel:    contactChannel,
		ContactValue:      contactValue,
		EstimatedVolume:   estimatedVolume,
		Note:              note,
		OwnerUsername:     ownerUsername,
		OwnerPasswordHash: ownerPasswordHash,
		OwnerEmail:        ownerEmail,
		OwnerDisplayName:  ownerDisplayName,
		DesiredSiteName:   desiredSiteName,
		DesiredSubdomain:  desiredSubdomain,
		Status:            model.AdtyPartnerLeadStatusPending,
		IpHash:            HashReferralRiskValue(ip),
		DeviceHash:        HashReferralRiskValue(input.DeviceHash),
	}
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.EnsureUsernameAvailableWithTx(tx, ownerUsername, 0); err != nil {
			if errors.Is(err, model.ErrUsernameAlreadyTaken) {
				return common.NewMessage("Username is already taken")
			}
			return err
		}
		var pendingUserCount int64
		if err := tx.Model(&model.AdtyPartnerLead{}).
			Where("status = ? AND LOWER(owner_username) = ?", model.AdtyPartnerLeadStatusPending, strings.ToLower(ownerUsername)).
			Count(&pendingUserCount).Error; err != nil {
			return err
		}
		if pendingUserCount > 0 {
			return common.NewMessage("Username is already taken")
		}
		var existingEmail int64
		if err := tx.Unscoped().Model(&model.User{}).
			Where("LOWER(email) = ? AND site_id = 0", ownerEmail).
			Count(&existingEmail).Error; err != nil {
			return err
		}
		if existingEmail > 0 {
			return emailConflictErr
		}
		var pendingEmailCount int64
		if err := tx.Model(&model.AdtyPartnerLead{}).
			Where("status = ? AND LOWER(owner_email) = ?", model.AdtyPartnerLeadStatusPending, ownerEmail).
			Count(&pendingEmailCount).Error; err != nil {
			return err
		}
		if pendingEmailCount > 0 {
			return emailConflictErr
		}
		if desiredSubdomain != "" {
			var takenSite int64
			if err := tx.Model(&model.AdtySite{}).Where("subdomain = ?", desiredSubdomain).Count(&takenSite).Error; err != nil {
				return err
			}
			if takenSite > 0 {
				return ErrAdtySiteSubdomainUsed
			}
			var takenLead int64
			if err := tx.Model(&model.AdtyPartnerLead{}).
				Where("status = ? AND LOWER(desired_subdomain) = ?", model.AdtyPartnerLeadStatusPending, desiredSubdomain).
				Count(&takenLead).Error; err != nil {
				return err
			}
			if takenLead > 0 {
				return ErrAdtySiteSubdomainUsed
			}
		}
		if err := tx.Create(lead).Error; err != nil {
			return translatePartnerLeadUniqueViolation(err, emailConflictErr)
		}
		return nil
	}); err != nil {
		return nil, "", err
	}

	leadCopy := *lead
	leadCopy.OwnerPasswordHash = ""
	var refCopy *model.AdtySite
	if referrerSite != nil {
		cp := *referrerSite
		refCopy = &cp
	}
	GoAdtySafe("partner_lead_notify", func() {
		notifyRootNewPartnerLead(&leadCopy, refCopy)
		if adtyTelegramNetworkEnabled() {
			queueRootPartnerLeadTelegramNotices(&leadCopy, refCopy)
		}
	})

	lead.OwnerPasswordHash = ""
	return lead, strings.TrimSpace(resellerSetting().PartnerContactTelegram), nil
}

func translatePartnerLeadUniqueViolation(err error, emailConflictErr error) error {
	if !model.IsAdtyUniqueViolation(err) {
		return err
	}
	constraint := ""
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		constraint = strings.ToLower(pgErr.ConstraintName)
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(constraint, "ux_adty_partner_leads_pending_username") ||
		strings.Contains(lower, "ux_adty_partner_leads_pending_username") ||
		strings.Contains(lower, "owner_username"):
		return common.NewMessage("Username is already taken")
	case strings.Contains(constraint, "ux_adty_partner_leads_pending_email") ||
		strings.Contains(lower, "ux_adty_partner_leads_pending_email") ||
		strings.Contains(lower, "owner_email"):
		return emailConflictErr
	case strings.Contains(constraint, "ux_adty_partner_leads_pending_subdomain") ||
		strings.Contains(lower, "ux_adty_partner_leads_pending_subdomain") ||
		strings.Contains(lower, "desired_subdomain"):
		return ErrAdtySiteSubdomainUsed
	default:
		return common.NewMessage("Partner lead has already been processed")
	}
}

func canonicalPartnerRiskEmail(raw string) string {
	email := model.NormalizeEmail(raw)
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || domain == "" {
		return ""
	}
	if base, _, hasPlus := strings.Cut(local, "+"); hasPlus {
		local = base
	}
	if domain == "googlemail.com" {
		domain = "gmail.com"
	}
	if domain == "gmail.com" {
		local = strings.ReplaceAll(local, ".", "")
	}
	if local == "" {
		return ""
	}
	return local + "@" + domain
}

func normalizePartnerContact(raw string) string {
	s := strings.TrimSpace(raw)
	if prefix, rest, ok := strings.Cut(s, ":"); ok {
		switch strings.ToLower(strings.TrimSpace(prefix)) {
		case "telegram", "tg", "wechat", "wx", "email", "other", "qq", "phone":
			s = strings.TrimSpace(rest)
		}
	}
	s = strings.ToLower(s)
	for _, p := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if after, found := strings.CutPrefix(s, p); found {
			s = after
			break
		}
	}
	s = strings.TrimSuffix(s, "/")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) || r == '-' || r == '@' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func formatPartnerLeadSource(lead *model.AdtyPartnerLead, referrerSite *model.AdtySite) (zh, en string) {
	if referrerSite != nil && referrerSite.Id > 0 {
		code := strings.TrimSpace(lead.ReferralCode)
		if code == "" && referrerSite.PartnerCode != nil {
			code = strings.TrimSpace(*referrerSite.PartnerCode)
		}
		zh = fmt.Sprintf("站长推荐：分站 #%d (%s) [%s]", referrerSite.Id, referrerSite.Subdomain, code)
		en = fmt.Sprintf("Partner referral: Site #%d (%s) [%s]", referrerSite.Id, referrerSite.Subdomain, code)
		return zh, en
	}
	if lead.ReferrerSiteId > 0 {
		zh = fmt.Sprintf("站长推荐：分站 #%d [%s]", lead.ReferrerSiteId, strings.TrimSpace(lead.ReferralCode))
		en = fmt.Sprintf("Partner referral: Site #%d [%s]", lead.ReferrerSiteId, strings.TrimSpace(lead.ReferralCode))
		return zh, en
	}
	return "官网直客申请", "Direct main-site inquiry"
}

func notifyRootNewPartnerLead(lead *model.AdtyPartnerLead, referrerSite *model.AdtySite) {
	if lead == nil || lead.Id <= 0 {
		return
	}
	sourceZh, sourceEn := formatPartnerLeadSource(lead, referrerSite)
	safeName := redactAdtySecrets(lead.ContactName)
	safeValue := redactAdtySecrets(lead.ContactValue)
	safeVol := redactAdtySecrets(lead.EstimatedVolume)
	safeNote := redactAdtySecrets(lead.Note)

	eventID := fmt.Sprintf("partner_lead:%d", lead.Id)
	notifyAdminsWithEventID(eventID, adtyNotifyTypePartnerLead, func(_ int, role int, _ dto.UserSetting) bool {
		return role == common.RoleRootUser
	}, func(lang string) (string, string) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
			var b strings.Builder
			fmt.Fprintf(&b, "收到新的分站合作意向申请 #%d。\n", lead.Id)
			fmt.Fprintf(&b, "联系人：%s\n", safeName)
			fmt.Fprintf(&b, "联系方式：%s (%s)\n", lead.ContactChannel, safeValue)
			fmt.Fprintf(&b, "来源：%s", sourceZh)
			if safeVol != "" {
				fmt.Fprintf(&b, "\n预计规模：%s", safeVol)
			}
			if safeNote != "" {
				fmt.Fprintf(&b, "\n备注：%s", safeNote)
			}
			return fmt.Sprintf("新的分站合作意向 #%d", lead.Id), b.String()
		}
		var b strings.Builder
		fmt.Fprintf(&b, "A new reseller partner lead #%d has been submitted.\n", lead.Id)
		fmt.Fprintf(&b, "Contact: %s\n", safeName)
		fmt.Fprintf(&b, "Channel: %s (%s)\n", lead.ContactChannel, safeValue)
		fmt.Fprintf(&b, "Source: %s", sourceEn)
		if safeVol != "" {
			fmt.Fprintf(&b, "\nEstimated volume: %s", safeVol)
		}
		if safeNote != "" {
			fmt.Fprintf(&b, "\nNote: %s", safeNote)
		}
		return fmt.Sprintf("New reseller partner lead #%d", lead.Id), b.String()
	})
}

func queueRootPartnerLeadTelegramNotices(lead *model.AdtyPartnerLead, referrerSite *model.AdtySite) {
	if lead == nil || lead.Id <= 0 || model.DB == nil {
		return
	}
	var rootUsers []model.User
	if err := model.DB.Select("id").
		Where("site_id = 0 AND staff_site_id = 0 AND status = ? AND role >= ?", common.UserStatusEnabled, common.RoleRootUser).
		Order("id ASC").
		Find(&rootUsers).Error; err != nil {
		common.SysError(common.LogText("query root users for partner lead %d telegram notice failed: %s", lead.Id, err.Error()))
		return
	}
	if len(rootUsers) == 0 {
		return
	}
	sourceZh, sourceEn := formatPartnerLeadSource(lead, referrerSite)
	safeName := redactAdtySecrets(lead.ContactName)
	safeValue := redactAdtySecrets(lead.ContactValue)
	safeVol := redactAdtySecrets(lead.EstimatedVolume)
	safeNote := redactAdtySecrets(lead.Note)

	var zhBuf, enBuf strings.Builder
	fmt.Fprintf(&zhBuf, "[分站合作意向 #%d]\n联系人：%s\n联系方式：%s: %s\n来源：%s",
		lead.Id, safeName, lead.ContactChannel, safeValue, sourceZh)
	if safeVol != "" {
		fmt.Fprintf(&zhBuf, "\n预计规模：%s", safeVol)
	}
	if safeNote != "" {
		fmt.Fprintf(&zhBuf, "\n备注：%s", safeNote)
	}

	fmt.Fprintf(&enBuf, "[Reseller Partner Lead #%d]\nContact: %s\nChannel: %s: %s\nSource: %s",
		lead.Id, safeName, lead.ContactChannel, safeValue, sourceEn)
	if safeVol != "" {
		fmt.Fprintf(&enBuf, "\nEstimated volume: %s", safeVol)
	}
	if safeNote != "" {
		fmt.Fprintf(&enBuf, "\nNote: %s", safeNote)
	}

	bilingualMsg := zhBuf.String() + "\n\n" + enBuf.String()
	for _, rootUser := range rootUsers {
		eventKey := fmt.Sprintf("partner-lead:%d:u%d", lead.Id, rootUser.Id)
		if err := QueueAdtyTelegramNotice(rootUser.Id, model.AdtyTelegramPurposeAdmin, bilingualMsg, eventKey); err != nil {
			common.SysLog(common.LogText("queue partner lead telegram notice lead=%d user=%d failed: %s", lead.Id, rootUser.Id, err.Error()))
		}
	}
}

type AdtyPartnerLeadAdminItem struct {
	model.AdtyPartnerLead
	ReferrerSiteSubdomain string   `json:"referrer_site_subdomain,omitempty"`
	ReferrerSiteName      string   `json:"referrer_site_name,omitempty"`
	OpenedSiteSubdomain   string   `json:"opened_site_subdomain,omitempty"`
	ReviewedByUsername    string   `json:"reviewed_by_username,omitempty"`
	HasRegistrationInfo   bool     `json:"has_registration_info"`
	SameSourceRisk        bool     `json:"same_source_risk"`
	SameSourceReasons     []string `json:"same_source_reasons,omitempty"`
}

// ListAdtyPartnerLeads returns paginated partner leads enriched with site metadata
// and anti-arbitrage same-source signals for Root review.
func ListAdtyPartnerLeads(status string, page, pageSize int) ([]AdtyPartnerLeadAdminItem, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	status = strings.TrimSpace(status)
	query := model.DB.Model(&model.AdtyPartnerLead{})
	if status != "" && status != "all" {
		switch status {
		case model.AdtyPartnerLeadStatusPending, model.AdtyPartnerLeadStatusApproved, model.AdtyPartnerLeadStatusRejected:
			query = query.Where("status = ?", status)
		default:
			return nil, 0, common.NewMessage("Invalid parameters")
		}
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []AdtyPartnerLeadAdminItem{}, 0, nil
	}
	startIdx := (&common.PageInfo{Page: page, PageSize: pageSize}).GetStartIdx()
	if int64(startIdx) >= total {
		return []AdtyPartnerLeadAdminItem{}, total, nil
	}
	var rows []model.AdtyPartnerLead
	if err := query.Order("id DESC").Offset(startIdx).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	siteIDSet := map[int]struct{}{}
	reviewerIDs := make([]int, 0, len(rows))
	for _, r := range rows {
		if r.ReferrerSiteId > 0 {
			siteIDSet[r.ReferrerSiteId] = struct{}{}
		}
		if r.OpenedSiteId > 0 {
			siteIDSet[r.OpenedSiteId] = struct{}{}
		}
		if r.ReviewedBy > 0 {
			reviewerIDs = append(reviewerIDs, r.ReviewedBy)
		}
	}
	sitesByID := map[int]model.AdtySite{}
	if len(siteIDSet) > 0 {
		siteIDs := make([]int, 0, len(siteIDSet))
		for id := range siteIDSet {
			siteIDs = append(siteIDs, id)
		}
		var sites []model.AdtySite
		if err := model.DB.Select("id", "owner_user_id", "subdomain", "root_domain", "brand", "contact_info").Where("id IN ?", siteIDs).Find(&sites).Error; err != nil {
			return nil, 0, err
		}
		for _, s := range sites {
			sitesByID[s.Id] = s
		}
	}
	refOwnerIDSet := map[int]struct{}{}
	leadIPSet := map[string]struct{}{}
	leadDeviceSet := map[string]struct{}{}
	for _, r := range rows {
		if r.ReferrerSiteId <= 0 {
			continue
		}
		if ref, ok := sitesByID[r.ReferrerSiteId]; ok && ref.OwnerUserId > 0 {
			refOwnerIDSet[ref.OwnerUserId] = struct{}{}
			if ip := strings.TrimSpace(r.IpHash); ip != "" {
				leadIPSet[ip] = struct{}{}
			}
			if dev := strings.TrimSpace(r.DeviceHash); dev != "" {
				leadDeviceSet[dev] = struct{}{}
			}
		}
	}
	refOwnerEmails := map[int]string{}
	refOwnerIPs := map[int]map[string]struct{}{}
	refOwnerDevices := map[int]map[string]struct{}{}
	if len(refOwnerIDSet) > 0 {
		refOwnerIDs := make([]int, 0, len(refOwnerIDSet))
		for uid := range refOwnerIDSet {
			refOwnerIDs = append(refOwnerIDs, uid)
		}
		var owners []struct {
			Id    int
			Email string
		}
		if err := model.DB.Model(&model.User{}).Select("id, email").Where("id IN ?", refOwnerIDs).Scan(&owners).Error; err != nil {
			return nil, 0, err
		}
		for _, u := range owners {
			if em := canonicalPartnerRiskEmail(u.Email); em != "" {
				refOwnerEmails[u.Id] = em
			}
		}
		if len(leadIPSet) > 0 || len(leadDeviceSet) > 0 {
			if hasFPTable, fpTblErr := model.AdtyTableExists(model.DB, &model.AdtyUserFingerprint{}); fpTblErr != nil {
				return nil, 0, fpTblErr
			} else if hasFPTable {
				ipList := make([]string, 0, len(leadIPSet))
				for h := range leadIPSet {
					ipList = append(ipList, h)
				}
				devList := make([]string, 0, len(leadDeviceSet))
				for h := range leadDeviceSet {
					devList = append(devList, h)
				}
				since := time.Now().Unix() - int64(max(resellerSetting().FingerprintWindowDays, 1))*86400
				fpQuery := model.DB.Model(&model.AdtyUserFingerprint{}).
					Select("user_id, ip_hash, device_hash").
					Where("user_id IN ? AND (created_at = 0 OR created_at >= ?)", refOwnerIDs, since)
				switch {
				case len(ipList) > 0 && len(devList) > 0:
					fpQuery = fpQuery.Where("(ip_hash IN ? OR device_hash IN ?)", ipList, devList)
				case len(ipList) > 0:
					fpQuery = fpQuery.Where("ip_hash IN ?", ipList)
				default:
					fpQuery = fpQuery.Where("device_hash IN ?", devList)
				}
				var fps []struct {
					UserId     int
					IpHash     string
					DeviceHash string
				}
				if err := fpQuery.Scan(&fps).Error; err != nil {
					return nil, 0, err
				}
				for _, fp := range fps {
					if h := strings.TrimSpace(fp.IpHash); h != "" {
						if refOwnerIPs[fp.UserId] == nil {
							refOwnerIPs[fp.UserId] = map[string]struct{}{}
						}
						refOwnerIPs[fp.UserId][h] = struct{}{}
					}
					if h := strings.TrimSpace(fp.DeviceHash); h != "" {
						if refOwnerDevices[fp.UserId] == nil {
							refOwnerDevices[fp.UserId] = map[string]struct{}{}
						}
						refOwnerDevices[fp.UserId][h] = struct{}{}
					}
				}
			}
		}
	}

	reviewerNames := model.LookupUsernamesByIDs(model.DB, reviewerIDs)
	items := make([]AdtyPartnerLeadAdminItem, len(rows))
	for i, r := range rows {
		hasRegInfo := strings.TrimSpace(r.OwnerUsername) != "" && strings.TrimSpace(r.OwnerPasswordHash) != ""
		r.OwnerPasswordHash = ""
		item := AdtyPartnerLeadAdminItem{
			AdtyPartnerLead:     r,
			ReviewedByUsername:  reviewerNames[r.ReviewedBy],
			HasRegistrationInfo: hasRegInfo,
		}
		if ref, ok := sitesByID[r.ReferrerSiteId]; ok {
			item.ReferrerSiteSubdomain = ref.Subdomain
			item.ReferrerSiteName = AdtyBrandFor(&ref).Name
			if r.ReferrerSiteId > 0 {
				var reasons []string
				if ipHash := strings.TrimSpace(r.IpHash); ipHash != "" {
					if _, matched := refOwnerIPs[ref.OwnerUserId][ipHash]; matched {
						reasons = append(reasons, "same_ip")
					}
				}
				if devHash := strings.TrimSpace(r.DeviceHash); devHash != "" {
					if _, matched := refOwnerDevices[ref.OwnerUserId][devHash]; matched {
						reasons = append(reasons, "same_device")
					}
				}
				if refEmail := refOwnerEmails[ref.OwnerUserId]; refEmail != "" {
					leadEmail := canonicalPartnerRiskEmail(r.OwnerEmail)
					contactEmail := ""
					if strings.EqualFold(strings.TrimSpace(r.ContactChannel), "email") {
						contactEmail = canonicalPartnerRiskEmail(r.ContactValue)
					}
					if (leadEmail != "" && leadEmail == refEmail) || (contactEmail != "" && contactEmail == refEmail) {
						reasons = append(reasons, "same_email")
					}
				}
				leadContact := normalizePartnerContact(r.ContactValue)
				refContact := normalizePartnerContact(ref.ContactInfo)
				if utf8.RuneCountInString(leadContact) >= 4 && leadContact == refContact {
					reasons = append(reasons, "same_contact")
				}
				if len(reasons) > 0 {
					item.SameSourceRisk = true
					item.SameSourceReasons = reasons
				}
			}
		}
		if opened, ok := sitesByID[r.OpenedSiteId]; ok {
			item.OpenedSiteSubdomain = opened.Subdomain
		}
		items[i] = item
	}
	return items, total, nil
}

type AdtyPartnerLeadApproveInput struct {
	Subdomain        string           `json:"subdomain"`
	ClearSubdomain   bool             `json:"clear_subdomain"`
	RootDomain       string           `json:"root_domain"`
	TierCode         string           `json:"tier_code"`
	TierMode         string           `json:"tier_mode"`
	CostFactor       *decimal.Decimal `json:"cost_factor"`
	ReferrerRate     *decimal.Decimal `json:"referrer_rate"`
	SkipReferrer     bool             `json:"skip_referrer"`
	InitialMarginUSD *decimal.Decimal `json:"initial_margin_usd"`
	MarginReason     string           `json:"margin_reason"`
	ReviewNote       string           `json:"review_note"`
	IdempotencyKey   string           `json:"idempotency_key"`
}

// ApproveAdtyPartnerLeadWithAudit atomically provisions a new subsite and its
// dedicated standalone owner account from a pending self-serve partner lead,
// optionally credits initial margin, records review_note, wipes owner_password_hash,
// and emails the owner on non-replayed commits.
func ApproveAdtyPartnerLeadWithAudit(leadID int64, operatorID int, input AdtyPartnerLeadApproveInput, clientIP ...string) (*model.AdtySite, string, bool, error) {
	if leadID <= 0 || operatorID <= 0 {
		return nil, "", false, common.NewMessage("Invalid parameters")
	}
	if input.ClearSubdomain && strings.TrimSpace(input.Subdomain) != "" {
		return nil, "", false, common.NewMessage("Invalid parameters")
	}
	if input.InitialMarginUSD != nil {
		if input.InitialMarginUSD.IsNegative() {
			return nil, "", false, common.NewMessage("Initial margin cannot be negative")
		}
		if input.InitialMarginUSD.IsPositive() && !validAdtySiteWalletAmount(*input.InitialMarginUSD) {
			return nil, "", false, common.NewMessage("Invalid parameters")
		}
	}
	var lead model.AdtyPartnerLead
	if err := model.DB.Where("id = ?", leadID).First(&lead).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", false, ErrAdtyPartnerLeadNotFound
		}
		return nil, "", false, err
	}
	idemKey := strings.TrimSpace(input.IdempotencyKey)
	isApprovedReplayCandidate := lead.Status == model.AdtyPartnerLeadStatusApproved && idemKey != ""
	if lead.Status != model.AdtyPartnerLeadStatusPending && !isApprovedReplayCandidate {
		return nil, "", false, common.NewMessage("Partner lead has already been processed")
	}
	if strings.TrimSpace(lead.OwnerUsername) == "" {
		return nil, "", false, common.NewMessage("This lead has no owner account credentials; open the site manually instead")
	}
	if lead.Status == model.AdtyPartnerLeadStatusPending && strings.TrimSpace(lead.OwnerPasswordHash) == "" {
		return nil, "", false, common.NewMessage("This lead has no owner account credentials; open the site manually instead")
	}
	subdomain := ""
	if !input.ClearSubdomain {
		subdomain = strings.TrimSpace(input.Subdomain)
		if subdomain == "" {
			subdomain = strings.TrimSpace(lead.DesiredSubdomain)
		}
	}
	contactInfo := truncateText(strings.TrimSpace(lead.ContactChannel)+": "+strings.TrimSpace(lead.ContactValue), 500)
	preset := AdtySitePreset{
		CostFactor:             input.CostFactor,
		TierCode:               input.TierCode,
		TierMode:               input.TierMode,
		ContactInfo:            contactInfo,
		OperatorId:             operatorID,
		ExplicitRoot:           strings.ToLower(strings.TrimSpace(input.RootDomain)),
		IdempotencyKey:         idemKey,
		PartnerLeadID:          lead.Id,
		PartnerLeadReviewNote:  input.ReviewNote,
		ClearSubdomain:         input.ClearSubdomain,
		SkipReferrer:           input.SkipReferrer,
		InitialMarginUSD:       input.InitialMarginUSD,
		MarginReason:           input.MarginReason,
		ReferrerRate:           input.ReferrerRate,
		DesiredSiteName:        lead.DesiredSiteName,
		ApproveLeadCredentials: true,
		NewOwner: &AdtyNewOwnerInput{
			Username:     lead.OwnerUsername,
			PasswordHash: lead.OwnerPasswordHash,
			Email:        lead.OwnerEmail,
			DisplayName:  lead.OwnerDisplayName,
		},
	}
	site, eventID, replayed, err := OpenAdtySiteWithAudit(0, subdomain, model.AdtySiteOpenedByAdmin, preset, clientIP...)
	if err != nil {
		return nil, "", false, err
	}
	flushPartnerReviewMail(model.DB, lead.Id)
	return site, eventID, replayed, nil
}

// The review transaction records the obligation. A stable delivery key makes retry
// safe even if the process exits after enqueue and before clearing the pending flag.
var enqueuePartnerReviewMail = func(db *gorm.DB, req AdtySystemEmailRequest) error {
	_, err := enqueueAdtySystemEmailOnDB(db, req)
	return err
}

func retryPartnerReviewMail(ctx context.Context, _ int64) {
	db := model.DB.WithContext(ctx)
	var ids []int64
	if err := db.Model(&model.AdtyPartnerLead{}).Where("review_mail_pending = ?", true).Order("id").Limit(200).Pluck("id", &ids).Error; err != nil {
		common.SysError(common.LogText("load pending partner review mail: %s", err))
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		flushPartnerReviewMail(db, id)
	}
}

func flushPartnerReviewMail(db *gorm.DB, id int64) {
	if err := queuePartnerReviewMail(db, id); err != nil {
		common.SysError(common.LogText("queue partner review mail %d: %s", id, err))
	}
}

func queuePartnerReviewMail(db *gorm.DB, id int64) error {
	var lead model.AdtyPartnerLead
	res := db.Where("id = ? AND review_mail_pending = ?", id, true).Limit(1).Find(&lead)
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	var subject string
	var msg AdtyMailMessage
	switch lead.Status {
	case model.AdtyPartnerLeadStatusApproved:
		site := &model.AdtySite{}
		if err := db.First(site, lead.OpenedSiteId).Error; err != nil {
			return err
		}
		siteHost := AdtySiteDisplayHost(site)
		siteURL := AdtySitePublicBaseURL(site)
		apiURL := strings.TrimSpace(AdtySiteAPIBaseURL(site))
		if apiURL == "" {
			var apiDomain model.AdtySiteDomain
			if res := db.Select("hostname").
				Where("site_id = ? AND role = ? AND status <> ?", site.Id, model.AdtySiteDomainRoleBaseURL, model.AdtySiteDomainRemoved).
				Order("id ASC").Limit(1).Find(&apiDomain); res.Error == nil && res.RowsAffected > 0 && strings.TrimSpace(apiDomain.Hostname) != "" {
				apiURL = adtyScheme() + "://" + strings.TrimSpace(apiDomain.Hostname)
			}
		}
		apiLine := "API 域名 / API Domain: 请在站长后台查看或绑定自定义 API 域名 / View or configure an API domain in the owner console"
		if apiURL != "" {
			apiLine = fmt.Sprintf("API 域名 / API Domain: %s", apiURL)
		}
		brandName := AdtyBrandFor(nil).Name
		subject = fmt.Sprintf("%s：分站申请已审核通过 / Reseller Site Application Approved", brandName)
		msg = AdtyMailMessage{
			Title: "分站申请已审核通过 / Reseller Site Application Approved",
			Intro: fmt.Sprintf("恭喜！您的分站合作申请 #%d 已审核通过并开通。/ Congratulations! Your reseller site application #%d has been approved and provisioned.", lead.Id, lead.Id),
			Paragraphs: []string{
				fmt.Sprintf("站点访问域名 / Site Domain: %s (%s)", siteHost, siteURL),
				apiLine,
				fmt.Sprintf("登录用户名 / Owner Username: %s", lead.OwnerUsername),
				"请使用您提交申请时设置的密码登录管理控制台，并建议首次登录后立即开启两步验证（2FA）以保障账号安全。",
				"Please sign in to the management console using the password you set during application, and enable two-factor authentication (2FA) immediately after signing in.",
			},
			ActionLabel: "登录分站控制台 / Sign in to Site Console",
			ActionURL:   strings.TrimRight(siteURL, "/") + "/sign-in",
			Footnote:    "出于安全考虑，本邮件不包含您的密码。如非本人申请请联系平台管理员。/ For your security, this email does not contain your password. Contact the platform administrator if you did not submit this application.",
		}
	case model.AdtyPartnerLeadStatusRejected:
		brandName := AdtyBrandFor(nil).Name
		safeNote := redactAdtySecrets(lead.ReviewNote)
		paragraphs := []string{
			fmt.Sprintf("很遗憾，您的分站合作申请 #%d 未能通过审核。", lead.Id),
			fmt.Sprintf("Unfortunately, your reseller site application #%d was not approved.", lead.Id),
		}
		if safeNote != "" {
			paragraphs = append(paragraphs, fmt.Sprintf("审核说明 / Review Note: %s", safeNote))
		}
		subject = fmt.Sprintf("%s：分站申请未通过审核 / Reseller Site Application Rejected", brandName)
		msg = AdtyMailMessage{
			Title:      "分站申请未通过审核 / Reseller Site Application Rejected",
			Intro:      "感谢您关注并提交分站合作申请。/ Thank you for your interest and application.",
			Paragraphs: paragraphs,
			Footnote:   "如有疑问，请联系平台管理员或完善资料后重新提交申请。/ If you have questions, please contact the platform administrator or submit a new application.",
		}
	default:
		return fmt.Errorf("unexpected partner review status %q", lead.Status)
	}
	req := AdtySystemEmailRequest{
		EventKey:  fmt.Sprintf("partner-review:%d:%s", id, lead.Status),
		Category:  AdtySystemEmailCategoryOrderNotice,
		Recipient: lead.OwnerEmail,
		Subject:   subject,
		Content:   AdtyRenderMail(nil, msg),
	}
	if err := enqueuePartnerReviewMail(db, req); err != nil {
		return err
	}
	return db.Model(&lead).Update("review_mail_pending", false).Error
}

// RejectAdtyPartnerLead rejects a pending partner lead and records an admin audit entry.
func RejectAdtyPartnerLead(leadID int64, operatorID int, reviewNote string) (*model.AdtyPartnerLead, error) {
	lead, _, err := RejectAdtyPartnerLeadWithAudit(leadID, operatorID, reviewNote)
	return lead, err
}

func RejectAdtyPartnerLeadWithAudit(leadID int64, operatorID int, reviewNote string, clientIP ...string) (*model.AdtyPartnerLead, string, error) {
	if leadID <= 0 || operatorID <= 0 {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	note := truncateText(strings.TrimSpace(reviewNote), 1000)
	now := time.Now().Unix()
	var lead model.AdtyPartnerLead
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", leadID).First(&lead).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyPartnerLeadNotFound
			}
			return err
		}
		if lead.Status != model.AdtyPartnerLeadStatusPending {
			return common.NewMessage("Partner lead has already been processed")
		}
		oldStatus := lead.Status
		updates := map[string]any{
			"review_mail_pending": strings.TrimSpace(lead.OwnerEmail) != "",
			"status":              model.AdtyPartnerLeadStatusRejected,
			"reviewed_by":         operatorID,
			"reviewed_at":         now,
			"review_note":         note,
			"owner_password_hash": "",
		}
		if err := tx.Model(&model.AdtyPartnerLead{}).Where("id = ?", lead.Id).Updates(updates).Error; err != nil {
			return err
		}
		lead.Status = model.AdtyPartnerLeadStatusRejected
		lead.ReviewedBy = operatorID
		lead.ReviewedAt = now
		lead.ReviewNote = note
		lead.OwnerPasswordHash = ""
		var auditErr error
		auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(
			tx, operatorID, 0, "partner_lead", strconv.FormatInt(lead.Id, 10),
			"adty.partner_lead.reject", note, "", firstAdtyAuditIP(clientIP...),
			map[string]any{"status": oldStatus},
			map[string]any{"status": lead.Status, "review_note": note},
			model.AuditResultSuccess,
		)
		return auditErr
	})
	if err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	flushPartnerReviewMail(model.DB, lead.Id)
	lead.OwnerPasswordHash = ""
	return &lead, eventID, nil
}

type AdtySitePartnerManageInput struct {
	BindReferrerSiteId int              `json:"bind_referrer_site_id"`
	BindReferrerCode   string           `json:"bind_referrer_code"`
	RatePercent        *decimal.Decimal `json:"rate_percent"`
	ClearRate          bool             `json:"clear_rate"`
	Stop               bool             `json:"stop"`
	VoidPending        bool             `json:"void_pending"`
	Reason             string           `json:"reason"`
}

// ManageAdtySitePartnerReferral executes Root-only partner referral operations
// on an existing site: 7-day late bind, rate adjustment/reset, or stop referral.
func ManageAdtySitePartnerReferral(siteID, operatorID int, input AdtySitePartnerManageInput) (*model.AdtySite, error) {
	site, _, err := ManageAdtySitePartnerReferralWithAudit(siteID, operatorID, input)
	return site, err
}

func ManageAdtySitePartnerReferralWithAudit(siteID, operatorID int, input AdtySitePartnerManageInput) (*model.AdtySite, string, error) {
	if siteID <= 0 || operatorID <= 0 {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	bindCode := strings.ToUpper(strings.TrimSpace(input.BindReferrerCode))
	hasBind := input.BindReferrerSiteId > 0 || bindCode != ""
	hasRate := input.RatePercent != nil
	hasClearRate := input.ClearRate
	hasStop := input.Stop
	if !hasBind && !hasRate && !hasClearRate && !hasStop {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	if hasStop && (hasBind || hasRate || hasClearRate) {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	if hasRate && hasClearRate {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	if hasRate {
		if err := validateAdtyPartnerRate(*input.RatePercent); err != nil {
			return nil, "", err
		}
	}
	reason := truncateText(strings.TrimSpace(input.Reason), 1000)
	if hasStop && reason == "" {
		return nil, "", common.NewMessage("A reason is required to stop partner referral")
	}

	now := time.Now().Unix()
	var auditEvent *model.AuditLog
	errRetryPartnerStopLock := errors.New("retry partner stop lock")
	var retryRefID int
	hasRetryHint := false
	var err error
	for attempt := range 3 {
		_ = attempt
		auditEvent = nil
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			if hasBind {
				// P2-02: Serialize referral graph mutations in PostgreSQL to prevent concurrent
				// multi-site cycle formation (e.g. 4-site concurrent late-bind A->B, B->C, C->D, D->A).
				if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
					if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('adty_partner_bind_graph'))").Error; err != nil {
						return err
					}
				}
				targetRefID := input.BindReferrerSiteId
				if bindCode != "" {
					foundRef, refErr := validateActivePartnerCodeTx(tx, bindCode)
					if refErr != nil {
						return refErr
					}
					if targetRefID > 0 && targetRefID != foundRef.Id {
						return common.NewMessage("Referrer site ID and partner code do not match")
					}
					targetRefID = foundRef.Id
				}
				if targetRefID <= 0 {
					return ErrAdtyPartnerCodeInvalid
				}
				if targetRefID == siteID {
					return common.NewMessage("A site cannot refer itself")
				}
				lockIDs := []int{siteID, targetRefID}
				slices.Sort(lockIDs)
				var site, refSite *model.AdtySite
				for _, id := range lockIDs {
					var row model.AdtySite
					res := model.AdtyLockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&row)
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected == 0 {
						continue
					}
					cp := row
					if id == siteID {
						site = &cp
					}
					if id == targetRefID {
						refSite = &cp
					}
				}
				if site == nil {
					return ErrAdtySiteNotFound
				}
				if refSite == nil || refSite.Status != model.AdtySiteStatusActive {
					return common.NewMessage("Referrer site must be active")
				}
				if bindCode != "" && (refSite.PartnerCode == nil || !strings.EqualFold(strings.TrimSpace(*refSite.PartnerCode), bindCode)) {
					return ErrAdtyPartnerCodeInvalid
				}
				if site.Status != model.AdtySiteStatusActive {
					return common.NewMessage("Only active sites can be late-bound to a partner referrer")
				}
				if site.ReferrerSiteId > 0 || site.ReferrerLateBound {
					return common.NewMessage("Site already has a partner referrer or has already been late-bound")
				}
				if now-site.CreatedAt > AdtyPartnerLateBindWindowSeconds {
					return common.NewMessage("Late binding is only allowed within 7 days of site creation")
				}
				// S05-P2-02 / GAP-P1-07: Walk referrer ancestry inside the transaction to prevent referral cycles (e.g. A <-> B)
				// and reject chains exceeding the 64-hop bound instead of silently truncating.
				seenAncestors := map[int]bool{site.Id: true, refSite.Id: true}
				cursorRefID := refSite.ReferrerSiteId
				for hops := 0; cursorRefID > 0; hops++ {
					if hops >= 64 {
						return common.NewMessage("Partner referral ancestry depth exceeds limit")
					}
					if cursorRefID == site.Id {
						return common.NewMessage("Partner referral cycle is not allowed")
					}
					if seenAncestors[cursorRefID] {
						return common.NewMessage("Partner referral cycle is not allowed")
					}
					seenAncestors[cursorRefID] = true
					var parent struct {
						ReferrerSiteId int
					}
					if err := tx.Model(&model.AdtySite{}).Select("referrer_site_id").Where("id = ?", cursorRefID).Limit(1).Scan(&parent).Error; err != nil {
						return err
					}
					cursorRefID = parent.ReferrerSiteId
				}
				// GAP-P1-07: Keep referrer_rate NULL on late bind when no explicit rate is given
				// so the site dynamically inherits the live global default partner rate.
				var rateVal any = nil
				if input.RatePercent != nil {
					rateVal = *input.RatePercent
				}
				oldSnap := map[string]any{
					"referrer_site_id":    site.ReferrerSiteId,
					"referrer_rate":       site.ReferrerRate,
					"referrer_bound_at":   site.ReferrerBoundAt,
					"referrer_late_bound": site.ReferrerLateBound,
				}
				updates := map[string]any{
					"referrer_site_id":    refSite.Id,
					"referrer_rate":       rateVal,
					"referrer_bound_at":   now,
					"referrer_late_bound": true,
				}
				if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
					return err
				}
				var auditErr error
				auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "partner_bind", operatorID, oldSnap, updates, reason)
				return auditErr
			}

			var site model.AdtySite
			var referrerSite model.AdtySite
			if hasStop && input.VoidPending {
				targetRefID := retryRefID
				if !hasRetryHint {
					var peekRow model.AdtySite
					peekRes := tx.Select("id", "referrer_site_id").Where("id = ?", siteID).Limit(1).Find(&peekRow)
					if peekRes.Error != nil {
						return peekRes.Error
					}
					if peekRes.RowsAffected == 0 {
						return ErrAdtySiteNotFound
					}
					targetRefID = peekRow.ReferrerSiteId
				}
				if targetRefID > 0 && targetRefID != siteID {
					lockIDs := []int{siteID, targetRefID}
					slices.Sort(lockIDs)
					foundSite := false
					for _, lid := range lockIDs {
						var row model.AdtySite
						res := model.AdtyLockForUpdate(tx).Where("id = ?", lid).Limit(1).Find(&row)
						if res.Error != nil {
							return res.Error
						}
						if res.RowsAffected == 0 {
							continue
						}
						if lid == siteID {
							site = row
							foundSite = true
						}
						if lid == targetRefID {
							referrerSite = row
						}
					}
					if !foundSite {
						return ErrAdtySiteNotFound
					}
				} else if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return ErrAdtySiteNotFound
					}
					return err
				} else if site.Id == targetRefID {
					referrerSite = site
				}
				// Re-verify locked referrer_site_id against the pre-locked targetRefID so a concurrent
				// late-bind can never bypass canonical ascending-ID site locking.
				if site.ReferrerSiteId != targetRefID {
					retryRefID = site.ReferrerSiteId
					hasRetryHint = true
					return errRetryPartnerStopLock
				}
			} else if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteNotFound
				}
				return err
			}
			if site.ReferrerSiteId <= 0 {
				return common.NewMessage("Site has no partner referrer")
			}
			if hasStop {
				if site.ReferrerStoppedAt > 0 {
					return common.NewMessage("Partner referral is already stopped")
				}
				oldSnap := map[string]any{
					"referrer_site_id":     site.ReferrerSiteId,
					"referrer_stopped_at":  site.ReferrerStoppedAt,
					"referrer_stop_reason": site.ReferrerStopReason,
				}
				updates := map[string]any{
					"referrer_stopped_at":  now,
					"referrer_stop_reason": reason,
				}
				if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
					return err
				}
				var voidedPendingCount int64
				if input.VoidPending {
					if hasCommTable, tblErr := model.AdtyTableExists(tx, &model.ReferralCommission{}); tblErr != nil {
						return tblErr
					} else if hasCommTable {
						// Canonical lock order: AdtySite(ASC) -> AdtySiteEarningEvent(operation_key ASC) -> ReferralCommission(id ASC).
						// Both parent and referred AdtySite rows are already FOR UPDATE-locked above,
						// so pre-locking the affected earning events by hour_slot before ReferralCommission
						// matches external reversal and hourly partner posting.
						var pendingSlots []string
						if err := tx.Model(&model.ReferralCommission{}).
							Distinct("hour_slot").
							Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND status = ? AND hour_slot <> ''",
								model.ReferralProgramSitePartner, site.ReferrerSiteId, site.Id, model.ReferralCommissionStatusPending).
							Pluck("hour_slot", &pendingSlots).Error; err != nil {
							return err
						}
						if len(pendingSlots) > 0 {
							var prelockedEvents []model.AdtySiteEarningEvent
							if err := model.AdtyLockForUpdate(tx).
								Where("site_id = ? AND projected = ? AND hour_slot IN ? AND quota > 0", site.Id, true, pendingSlots).
								Order("operation_key ASC").
								Find(&prelockedEvents).Error; err != nil {
								return err
							}
						}
						var pendingRows []model.ReferralCommission
						if err := model.AdtyLockForUpdate(tx).
							Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND status = ?",
								model.ReferralProgramSitePartner, site.ReferrerSiteId, site.Id, model.ReferralCommissionStatusPending).
							Order("id ASC").
							Find(&pendingRows).Error; err != nil {
							return err
						}
						if len(pendingRows) > 0 {
							// P0-2: Voiding pending rows cancels only their unreleased portion;
							// preserve offset_applied_usd and clawed_usd without clawing back real
							// balances, and keep the released part reversible by its own refunds.
							for _, pending := range pendingRows {
								if err := checkPartnerCommissionVoidFundWriteTx(tx, pending, referrerSite, site); err != nil {
									return err
								}
								if _, err := voidPendingPartnerCommissionRowTx(tx, pending); err != nil {
									return err
								}
							}
							voidedPendingCount = int64(len(pendingRows))
						}
					}
				}
				auditNew := map[string]any{
					"referrer_stopped_at":  now,
					"referrer_stop_reason": reason,
					"void_pending":         input.VoidPending,
					"voided_pending_count": voidedPendingCount,
				}
				var auditErr error
				auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "partner_stop", operatorID, oldSnap, auditNew, reason)
				return auditErr
			}

			// Update rate
			if site.ReferrerStoppedAt > 0 {
				return common.NewMessage("Partner referral is already stopped")
			}
			if site.Status == model.AdtySiteStatusClosed || site.Status == model.AdtySiteStatusDeleting {
				return ErrAdtySiteStatus
			}
			oldSnap := map[string]any{
				"referrer_site_id":           site.ReferrerSiteId,
				"referrer_rate":              site.ReferrerRate,
				"referrer_inheritance_basis": site.ReferrerInheritanceBasis.Data,
			}
			var newRate any = nil
			if hasRate {
				newRate = *input.RatePercent
			}
			updates := map[string]any{
				"referrer_rate":              newRate,
				"referrer_inheritance_basis": nil,
			}
			if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
				return err
			}
			var auditErr error
			auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "partner_rate", operatorID, oldSnap, updates, reason)
			return auditErr
		})
		if !errors.Is(err, errRetryPartnerStopLock) {
			break
		}
	}
	if err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	InvalidateAdtySiteCache()
	if hasBind {
		boundSiteID := siteID
		GoAdtySafe("partner_late_bind_retro_scan", func() {
			retroScanAdtyPartnerLateBindRisk(boundSiteID)
		})
	}
	updated, err := GetAdtySite(siteID)
	return updated, eventID, err
}

// retroScanAdtyPartnerLateBindRisk performs a lightweight post-commit scan after a
// 7-day late partner bind to backfill partner_overlap flags on existing customers
// and partner_payout_overlap anomalies on existing non-canceled owner withdrawals.
func retroScanAdtyPartnerLateBindRisk(siteID int) {
	if siteID <= 0 || model.DB == nil {
		return
	}
	hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
	if err != nil || !hasSiteTable {
		return
	}
	var site model.AdtySite
	res := model.DB.Select("id", "owner_user_id", "referrer_site_id").Where("id = ?", siteID).Limit(1).Find(&site)
	if res.Error != nil || res.RowsAffected == 0 || site.ReferrerSiteId <= 0 {
		return
	}

	// 1. Retroactively scan existing active unflagged customers' fingerprints for partner_overlap.
	if hasCust, cErr := model.AdtyTableExists(model.DB, &model.AdtySiteCustomer{}); cErr == nil && hasCust {
		if hasFP, fpErr := model.AdtyTableExists(model.DB, &model.AdtyUserFingerprint{}); fpErr == nil && hasFP {
			const maxCustomers = 2000
			var customerIDs []int
			if err := model.DB.Model(&model.AdtySiteCustomer{}).
				Where("site_id = ? AND status = ? AND (risk_flag IS NULL OR risk_flag = '')", siteID, "active").
				Order("joined_at DESC, user_id DESC").
				Limit(maxCustomers).
				Pluck("user_id", &customerIDs).Error; err == nil && len(customerIDs) > 0 {
				since := time.Now().Unix() - int64(max(resellerSetting().FingerprintWindowDays, 1))*86400
				const chunkSize = 200
				for start := 0; start < len(customerIDs); start += chunkSize {
					end := min(start+chunkSize, len(customerIDs))
					batch := customerIDs[start:end]
					var fps []model.AdtyUserFingerprint
					if err := model.DB.Select("user_id", "ip_hash", "device_hash").
						Where("user_id IN ? AND (created_at = 0 OR created_at >= ?)", batch, since).
						Order("id DESC").
						Find(&fps).Error; err != nil {
						continue
					}
					byUser := make(map[int][]model.AdtyUserFingerprint, len(batch))
					for _, fp := range fps {
						if fp.IpHash == "" && fp.DeviceHash == "" {
							continue
						}
						byUser[fp.UserId] = append(byUser[fp.UserId], fp)
					}
					for uid, userFPs := range byUser {
						seenPair := make(map[string]struct{}, len(userFPs))
						for _, fp := range userFPs {
							key := fp.IpHash + "|" + fp.DeviceHash
							if _, dup := seenPair[key]; dup {
								continue
							}
							seenPair[key] = struct{}{}
							flag, reason := adtyCheckSiteCustomerRisk(siteID, uid, fp.IpHash, fp.DeviceHash)
							if flag != "" {
								_ = model.DB.Model(&model.AdtySiteCustomer{}).
									Where("user_id = ? AND site_id = ? AND (risk_flag IS NULL OR risk_flag = '')", uid, siteID).
									Updates(map[string]any{
										"risk_flag":   flag,
										"risk_reason": reason,
									}).Error
								break
							}
						}
					}
				}
			}
		}
	}

	// 2. Retroactively scan existing non-canceled owner withdrawals for partner_payout_overlap.
	if hasWD, wdErr := model.AdtyTableExists(model.DB, &model.AdtyWithdrawal{}); wdErr == nil && hasWD {
		const maxHistoricalWithdrawals = 200
		var rawRows []model.AdtyWithdrawal
		if err := model.DB.Where(
			"domain IN ('site_owner', 'site_owner_margin_refund') AND site_id = ? AND account_no <> '' AND status NOT IN ('canceled', 'cancelled', 'rejected')",
			siteID,
		).Order("id DESC").Limit(maxHistoricalWithdrawals).Find(&rawRows).Error; err == nil {
			seenAcct := make(map[string]struct{}, len(rawRows))
			for _, raw := range rawRows {
				normAcct := strings.ToLower(strings.TrimSpace(raw.AccountNo))
				if normAcct == "" {
					continue
				}
				if _, dup := seenAcct[normAcct]; dup {
					continue
				}
				seenAcct[normAcct] = struct{}{}
				wdView := raw.ToAdtySiteWithdrawal()
				if ovErr := detectAdtyPartnerPayoutOverlap(&wdView, site.ReferrerSiteId); ovErr != nil {
					common.SysLog(common.LogText("partner late-bind payout retro scan site %d withdrawal %d: %s", siteID, wdView.Id, ovErr.Error()))
				}
			}
		}
	}
}

// settleSitePartnerHourTx settles one hourly partner referral payout inside the
// caller's transaction. The caller MUST have already locked referrerSite and
// referredSite (in ascending site ID order) and referrerSite's earnings wallet.
//
// When batchHash is non-empty (atomic Step 1+2 settlement of a newly projected
// earning-event batch), a subsequent late-reviewed batch for the same hourSlot
// uses a distinct wallet ledger idempotency key and accumulates onto the existing
// AdtySitePartnerEarning row. When batchHash is empty (durable recovery pass for
// an already-projected hourSlot), an existing AdtySitePartnerEarning row acts as
// the idempotency guard and skips duplicate payout.
func settleSitePartnerHourTx(tx *gorm.DB, referrerSite, referredSite *model.AdtySite, hourSlot string, supplyNetUSD decimal.Decimal, batchHash string, now int64) (bool, error) {
	return settleSitePartnerHourTxWithCutoff(tx, referrerSite, referredSite, hourSlot, supplyNetUSD, batchHash, now, false)
}

// adtyBatchLoadPartnerRootCreatedAtTx loads the original root consumption
// created_at for negative refund earning events (Quota < 0 with RootOperationKey)
// so partner referral eligibility windows (ReferrerBoundAt / ReferrerStoppedAt /
// referrer ClosedAt) are evaluated against the original consumption timestamp
// rather than the delayed refund timestamp.
func adtyBatchLoadPartnerRootCreatedAtTx(tx *gorm.DB, events []model.AdtySiteEarningEvent) (map[string]int64, error) {
	rootKeys := make([]string, 0)
	seen := make(map[string]struct{})
	for i := range events {
		ev := &events[i]
		rk := strings.TrimSpace(ev.RootOperationKey)
		if ev.Quota >= 0 || rk == "" || rk == ev.OperationKey {
			continue
		}
		if _, ok := seen[rk]; ok {
			continue
		}
		seen[rk] = struct{}{}
		rootKeys = append(rootKeys, rk)
	}
	if len(rootKeys) == 0 {
		return nil, nil
	}
	result := make(map[string]int64, len(rootKeys))
	const chunkSize = 1000
	type rootRow struct {
		OperationKey string
		CreatedAt    int64
	}
	for start := 0; start < len(rootKeys); start += chunkSize {
		end := min(start+chunkSize, len(rootKeys))
		var rows []rootRow
		if err := tx.Model(&model.AdtySiteEarningEvent{}).
			Select("operation_key, created_at").
			Where("operation_key IN ?", rootKeys[start:end]).
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.OperationKey != "" && r.CreatedAt > 0 {
				result[r.OperationKey] = r.CreatedAt
			}
		}
	}
	return result, nil
}

func adtyPartnerCutoffTime(ev *model.AdtySiteEarningEvent, rootCreated map[string]int64) int64 {
	if ev == nil {
		return 0
	}
	if ev.Quota < 0 && len(rootCreated) > 0 {
		if rk := strings.TrimSpace(ev.RootOperationKey); rk != "" {
			if ts, ok := rootCreated[rk]; ok && ts > 0 {
				return ts
			}
		}
	}
	return ev.CreatedAt
}

// clawbackSitePartnerDeficitTx transfers a positive partner commission refund/void
// deficit (scale=8) against:
//  1. Unreleased pending site_partner rows for referrerSite (prioritizing same
//     referredSiteID first; when crossReferred is true, also falling back to other
//     referred sites of the same referrerSite), newest first (id DESC);
//  2. Available balance in referrerSite's earnings wallet;
//  3. Remaining carry-forward debt in adty_commission_offsets (scope='site_partner'),
//     plus post-close residual settlement when referrerSite is already closed.
//
// Callers MUST already hold AdtySite lock on referrerSite and pre-locked earnings
// (and margin when closed) wallet locks per canonical lock ordering.
func clawbackSitePartnerDeficitTx(
	tx *gorm.DB,
	referrerSite *model.AdtySite,
	referredSiteID int,
	excludeCommissionID int64,
	deficit decimal.Decimal,
	hourSlot string,
	batchHash string,
	idemKey string,
	walletReason string,
	now int64,
	crossReferred bool,
	preferredTargets ...map[int]decimal.Decimal,
) (walletDeducted decimal.Decimal, offsetCarried decimal.Decimal, err error) {
	deficit = deficit.Round(8)
	if tx == nil || referrerSite == nil || referrerSite.Id <= 0 || !deficit.IsPositive() {
		return decimal.Zero, decimal.Zero, nil
	}
	var preferred map[int]decimal.Decimal
	if len(preferredTargets) > 0 && len(preferredTargets[0]) > 0 {
		preferred = preferredTargets[0]
	}
	consumePendingScope := func(sameReferred bool) error {
		if !deficit.IsPositive() {
			return nil
		}
		pq := model.AdtyLockForUpdate(tx).
			Where("program_kind = ? AND site_id = ? AND status = ?",
				model.ReferralProgramSitePartner, referrerSite.Id, model.ReferralCommissionStatusPending)
		if sameReferred {
			pq = pq.Where("referred_site_id = ?", referredSiteID)
		} else {
			pq = pq.Where("referred_site_id <> ?", referredSiteID)
		}
		if excludeCommissionID > 0 {
			pq = pq.Where("id <> ?", excludeCommissionID)
		}
		var pendingRows []model.ReferralCommission
		// Lock in canonical id ASC order to prevent AB-BA deadlocks; prioritize in memory.
		if qErr := pq.Order("id ASC").Find(&pendingRows).Error; qErr != nil {
			return qErr
		}
		absorbRow := func(p *model.ReferralCommission, limit decimal.Decimal) error {
			if !deficit.IsPositive() || !limit.IsPositive() {
				return nil
			}
			unreleased := p.CommissionAmount.Sub(p.OffsetAppliedUSD).Sub(p.CreditedUSD).Sub(p.ClawedUSD).Round(8)
			if !unreleased.IsPositive() {
				return nil
			}
			take := decimal.Min(deficit, decimal.Min(limit, unreleased)).Round(8)
			if !take.IsPositive() {
				return nil
			}
			newClawed := p.ClawedUSD.Add(take).Round(8)
			pUpdates := map[string]any{
				"clawed_usd": newClawed,
			}
			if unreleased.Sub(take).Round(8).LessThanOrEqual(decimal.Zero) {
				pUpdates["status"] = "settled"
				pUpdates["available_at"] = now
				p.Status = "settled"
			}
			if uErr := tx.Model(&model.ReferralCommission{}).Where("id = ?", p.Id).Updates(pUpdates).Error; uErr != nil {
				return uErr
			}
			p.ClawedUSD = newClawed
			deficit = deficit.Sub(take).Round(8)
			return nil
		}
		// Phase 1: Target the original refunded commission row(s) first so linked
		// consumption refunds cancel their own unreleased balance before borrowing
		// from unrelated newer rows (prevents over-debit and freeze-window bypass).
		if sameReferred && len(preferred) > 0 {
			for i := range pendingRows {
				if !deficit.IsPositive() {
					break
				}
				want := preferred[pendingRows[i].Id]
				if !want.IsPositive() {
					continue
				}
				if aErr := absorbRow(&pendingRows[i], want); aErr != nil {
					return aErr
				}
			}
		}
		// Phase 2: Fall back to remaining unreleased rows in newest-first (id DESC) order.
		for i := len(pendingRows) - 1; i >= 0 && deficit.IsPositive(); i-- {
			if aErr := absorbRow(&pendingRows[i], deficit); aErr != nil {
				return aErr
			}
		}
		return nil
	}

	if hasCommTable, tblErr := model.AdtyTableExists(tx, &model.ReferralCommission{}); tblErr != nil {
		return decimal.Zero, decimal.Zero, tblErr
	} else if hasCommTable {
		if cErr := consumePendingScope(true); cErr != nil {
			return decimal.Zero, decimal.Zero, cErr
		}
		if crossReferred && deficit.IsPositive() {
			if cErr := consumePendingScope(false); cErr != nil {
				return decimal.Zero, decimal.Zero, cErr
			}
		}
	}

	if !deficit.IsPositive() {
		return decimal.Zero, decimal.Zero, nil
	}
	if err := ensureAdtySiteWalletsTx(tx, referrerSite.Id); err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	var earnWallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).
		Where("site_id = ? AND kind = ?", referrerSite.Id, model.AdtySiteWalletEarnings).
		First(&earnWallet).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	avail := earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD).Round(8)
	if avail.IsNegative() {
		avail = decimal.Zero
	}
	deduct := decimal.Min(avail, deficit).Round(8)
	if deduct.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, referrerSite.Id, model.AdtySiteWalletEarnings, deduct.Neg(), AdtySiteWalletChange{
			Type:           "site_referral_earning",
			RefType:        "site_partner",
			RefID:          fmt.Sprintf("%d:%s", referredSiteID, hourSlot),
			Reason:         walletReason,
			AccountID:      referrerSite.OwnerUserId,
			IdempotencyKey: idemKey,
			AllowOverdraft: false,
		}); err != nil {
			return decimal.Zero, decimal.Zero, err
		}
		walletDeducted = deduct
	}
	carry := deficit.Sub(deduct).Round(8)
	if carry.IsPositive() {
		ownerKey := fmt.Sprintf("partner:%d:%d", referrerSite.Id, referredSiteID)
		if _, _, err := applySiteOwnerCrossBucketOffsetTx(tx, referrerSite.Id, model.AdtyCommissionOffsetScopeSitePartner, ownerKey, carry.Neg()); err != nil {
			return walletDeducted, decimal.Zero, err
		}
		offsetCarried = carry
		if referrerSite.Status == model.AdtySiteStatusClosed {
			suffixHash := strings.TrimSpace(batchHash)
			if suffixHash == "" {
				suffixHash = adtyHourlyStringBatchHash([]string{
					"partner-neg",
					strconv.Itoa(referredSiteID),
					hourSlot,
					carry.StringFixed(8),
					strconv.FormatInt(now, 10),
				})
			}
			if err := settleAdtySiteCloseResidualNegativeTx(
				tx,
				referrerSite,
				fmt.Sprintf("post-close-p:%d:%s:%s", referredSiteID, hourSlot, suffixHash),
			); err != nil {
				return walletDeducted, offsetCarried, err
			}
		}
	}
	return walletDeducted, offsetCarried, nil
}

type adtyPartnerHourSnapshot struct {
	GrossUSD         decimal.Decimal
	RatePercent        decimal.Decimal
	PreferredTargets   map[int]decimal.Decimal
	DirectPendingClaws map[int]decimal.Decimal
}

func applyDirectPartnerPendingClawsTx(tx *gorm.DB, referrerSiteID, referredSiteID int, excludeCommissionID int64, targets map[int]decimal.Decimal, now int64) (decimal.Decimal, error) {
	if len(targets) == 0 {
		return decimal.Zero, nil
	}
	ids := make([]int, 0, len(targets))
	for id, amt := range targets {
		if id > 0 && int64(id) != excludeCommissionID && amt.IsPositive() {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return decimal.Zero, nil
	}
	slices.Sort(ids)
	var rows []model.ReferralCommission
	if err := model.AdtyLockForUpdate(tx).
		Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND status = ? AND id IN ?",
			model.ReferralProgramSitePartner, referrerSiteID, referredSiteID, model.ReferralCommissionStatusPending, ids).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	rowByID := make(map[int]*model.ReferralCommission, len(rows))
	for i := range rows {
		rowByID[rows[i].Id] = &rows[i]
	}
	totalClawed := decimal.Zero
	for _, id := range ids {
		want := targets[id].Round(8)
		p := rowByID[id]
		if p == nil {
			return decimal.Zero, model.ErrBillingOperationConflict
		}
		unreleased := p.CommissionAmount.Sub(p.OffsetAppliedUSD).Sub(p.CreditedUSD).Sub(p.ClawedUSD).Round(8)
		if unreleased.LessThan(want) {
			return decimal.Zero, model.ErrBillingOperationConflict
		}
		newClawed := p.ClawedUSD.Add(want).Round(8)
		pUpdates := map[string]any{
			"clawed_usd": newClawed,
		}
		if unreleased.Sub(want).Round(8).LessThanOrEqual(decimal.Zero) {
			pUpdates["status"] = "settled"
			pUpdates["available_at"] = now
		}
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", p.Id).Updates(pUpdates).Error; err != nil {
			return decimal.Zero, err
		}
		totalClawed = totalClawed.Add(want).Round(8)
	}
	return totalClawed, nil
}

func settleSitePartnerHourTxWithCutoff(tx *gorm.DB, referrerSite, referredSite *model.AdtySite, hourSlot string, supplyNetUSD decimal.Decimal, batchHash string, now int64, preStopCutoffVerified bool, exact ...adtyPartnerHourSnapshot) (bool, error) {
	hasExactGross := len(exact) > 0
	hourSlot = strings.TrimSpace(hourSlot)
	batchHash = strings.TrimSpace(batchHash)
	if tx == nil || referrerSite == nil || referredSite == nil ||
		referrerSite.Id <= 0 || referredSite.Id <= 0 || referrerSite.Id == referredSite.Id ||
		hourSlot == "" || supplyNetUSD.IsZero() && !hasExactGross {
		return false, nil
	}
	if referredSite.ReferrerSiteId != referrerSite.Id {
		return false, nil
	}
	if !preStopCutoffVerified && referredSite.ReferrerStoppedAt > 0 {
		return false, nil
	}
	if referrerSite.Status == model.AdtySiteStatusDeleting || (!preStopCutoffVerified && referrerSite.Status == model.AdtySiteStatusClosed) {
		return false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}

	var existingRaw model.ReferralCommission
	res := model.AdtyLockForUpdate(tx).
		Where("program_kind = ? AND hour_slot = ? AND site_id = ? AND referred_site_id = ?", model.ReferralProgramSitePartner, hourSlot, referrerSite.Id, referredSite.Id).
		Limit(1).Find(&existingRaw)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected > 0 && batchHash == "" {
		return false, nil
	}
	existing := existingRaw.ToAdtySitePartnerEarning()

	var ratePercent decimal.Decimal
	if hasExactGross {
		// The event captured the hour's rate before any deferred posting. Keep
		// that rate even when live inheritance changed while posting was held.
		ratePercent = exact[0].RatePercent
	} else {
		var rateErr error
		ratePercent, _, rateErr = resolveAdtyPartnerRatePercentTx(tx, referredSite)
		if rateErr != nil {
			return false, rateErr
		}
	}
	rawDeltaSupply := supplyNetUSD
	calcBase := rawDeltaSupply
	usedHistoricalRate := false
	priorHistoryLoaded := false
	priorHistRate := decimal.Zero
	priorNetCap := decimal.Zero
	priorHasRows := false
	loadPriorPartnerHistoryTx := func() (decimal.Decimal, decimal.Decimal, bool, error) {
		if priorHistoryLoaded {
			return priorHistRate, priorNetCap, priorHasRows, nil
		}
		var priorRows []model.ReferralCommission
		if err := tx.Select("id", "rate", "commission_amount", "offset_applied_usd", "credited_usd", "clawed_usd", "status").
			Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND status <> ?",
				model.ReferralProgramSitePartner, referrerSite.Id, referredSite.Id, model.ReferralCommissionStatusClawedBack).
			Order("id DESC").
			Find(&priorRows).Error; err != nil {
			return decimal.Zero, decimal.Zero, false, err
		}
		histRate := decimal.Zero
		netCap := decimal.Zero
		for _, pr := range priorRows {
			if pr.Status == model.ReferralCommissionStatusVoid {
				delivered := pr.CreditedUSD.Add(pr.OffsetAppliedUSD).Add(pr.ClawedUSD)
				if pr.CommissionAmount.LessThan(delivered) {
					netCap = netCap.Add(pr.CommissionAmount)
				} else {
					netCap = netCap.Add(delivered)
				}
				continue
			}
			if !histRate.IsPositive() && pr.Rate.IsPositive() && pr.CommissionAmount.IsPositive() {
				histRate = pr.Rate
			}
			netCap = netCap.Add(pr.CommissionAmount)
		}
		if netCap.IsNegative() {
			netCap = decimal.Zero
		}
		priorHistoryLoaded = true
		priorHistRate = histRate
		priorNetCap = netCap.Round(8)
		priorHasRows = len(priorRows) > 0
		return priorHistRate, priorNetCap, priorHasRows, nil
	}
	if !hasExactGross {
		if res.RowsAffected > 0 {
			// R7-P1-01 / R9-P0-01 / R10-P1-01: Preserve the rate locked on first settlement for this
			// hour slot (including an explicit 0% lock) so later rate increases never
			// retroactively pay historical 0% hours or distort same-hour refunds.
			if existing.RatePercent.IsPositive() {
				ratePercent = existing.RatePercent
			} else if !rawDeltaSupply.IsNegative() || !existing.SupplyNetUSD.Add(rawDeltaSupply).IsNegative() {
				// Slot was locked at 0% and either received more positive supply or a same-hour
				// refund still within this 0% slot's positive supply: stay locked at 0%, update
				// base_amount & settle_at watermark, and never pay or claw back prior hours.
				if err := tx.Model(&model.ReferralCommission{}).
					Where("id = ?", existing.Id).
					Updates(map[string]any{
						"base_amount": existing.SupplyNetUSD.Add(rawDeltaSupply).Round(8),
						"settle_at":   now,
					}).Error; err != nil {
					return false, err
				}
				return true, nil
			} else {
				// Same-hour refund pushed or deepened this 0%-locked slot below zero; claw back
				// ONLY the newly negative delta against prior positive partner hours (never
				// re-counting already-negative existing.SupplyNetUSD and never overwriting base_amount delta).
				newBase := existing.SupplyNetUSD.Add(rawDeltaSupply).Round(8)
				clawbackBase := rawDeltaSupply
				if existing.SupplyNetUSD.IsPositive() {
					clawbackBase = newBase
				}
				histRate, netCap, _, histErr := loadPriorPartnerHistoryTx()
				if histErr != nil {
					return false, histErr
				}
				if !histRate.IsPositive() || !netCap.IsPositive() {
					if err := tx.Model(&model.ReferralCommission{}).
						Where("id = ?", existing.Id).
						Updates(map[string]any{
							"base_amount": newBase,
							"settle_at":   now,
						}).Error; err != nil {
						return false, err
					}
					return true, nil
				}
				calcBase = clawbackBase
				ratePercent = histRate
				usedHistoricalRate = true
			}
		} else if !ratePercent.IsPositive() {
			if !rawDeltaSupply.IsNegative() {
				// R9-P0-01: Persist a locked rate=0 ReferralCommission row for positive supply
				// settled during a 0%-rate hour so a subsequent rate increase cannot trigger
				// reconcileAllDeferredPartnerHoursLocked to retroactively pay this historical hour.
				if referrerSite.Status == model.AdtySiteStatusPending {
					return false, nil
				}
				earning := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
					HourSlot:           hourSlot,
					ReferrerSiteId:     referrerSite.Id,
					ReferredSiteId:     referredSite.Id,
					SupplyNetUSD:       rawDeltaSupply.Round(8),
					RatePercent:        decimal.Zero,
					GrossCommissionUSD: decimal.Zero,
					OffsetAppliedUSD:   decimal.Zero,
					CreditedUSD:        decimal.Zero,
					Status:             "settled",
					AvailableAt:        now,
					SettledAt:          now,
				})
				if err := tx.Create(&earning).Error; err != nil {
					return false, err
				}
				return true, nil
			}
			// Negative supply refunds arriving after the partner rate was lowered to 0% must
			// still claw back against previously settled partner earnings using the latest
			// historical positive rate, capped at net settled partner commissions for the pair.
			histRate, netCap, _, histErr := loadPriorPartnerHistoryTx()
			if histErr != nil {
				return false, histErr
			}
			if !histRate.IsPositive() || !netCap.IsPositive() {
				// P1-04: Persist a locked rate=0 ReferralCommission row for zero-rate negative
				// refunds with zero prior net cap so later rate raises cannot trigger retroactive clawback.
				if referrerSite.Status == model.AdtySiteStatusPending {
					return false, nil
				}
				earning := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
					HourSlot:           hourSlot,
					ReferrerSiteId:     referrerSite.Id,
					ReferredSiteId:     referredSite.Id,
					SupplyNetUSD:       rawDeltaSupply.Round(8),
					RatePercent:        decimal.Zero,
					GrossCommissionUSD: decimal.Zero,
					OffsetAppliedUSD:   decimal.Zero,
					CreditedUSD:        decimal.Zero,
					Status:             "settled",
					AvailableAt:        now,
					SettledAt:          now,
				})
				if err := tx.Create(&earning).Error; err != nil {
					return false, err
				}
				return true, nil
			}
			ratePercent = histRate
			usedHistoricalRate = true
		}
	} else if res.RowsAffected > 0 {
		ratePercent = existing.RatePercent
	}
	grossUSD := calcBase.Mul(ratePercent).Div(decimal.NewFromInt(100)).Round(8)
	if hasExactGross {
		grossUSD = exact[0].GrossUSD.Round(8)
	} else if res.RowsAffected > 0 && !usedHistoricalRate && existing.RatePercent.Equal(ratePercent) {
		priorGross := existing.SupplyNetUSD.Mul(ratePercent).Div(decimal.NewFromInt(100)).Round(8)
		cumSupply := existing.SupplyNetUSD.Add(rawDeltaSupply)
		cumGross := cumSupply.Mul(ratePercent).Div(decimal.NewFromInt(100)).Round(8)
		if rawDeltaSupply.IsPositive() && existing.SupplyNetUSD.IsNegative() && existing.GrossCommissionUSD.GreaterThan(priorGross) {
			// Prior negative batch(es) in this slot were capped by netCap (leaving
			// existing.GrossCommissionUSD above SupplyNetUSD*rate); always settle the
			// positive delta above existing.GrossCommissionUSD so multi-batch same-hour
			// recovery matches single-batch settlement even while cumGross <= 0.
			grossUSD = cumGross.Sub(existing.GrossCommissionUSD).Round(8)
			if grossUSD.IsNegative() {
				grossUSD = decimal.Zero
			}
		} else {
			grossUSD = cumGross.Sub(priorGross)
		}
	}

	idemKey := fmt.Sprintf("site-partner:%d:%d:%s", referrerSite.Id, referredSite.Id, hourSlot)
	if batchHash != "" {
		idemKey = fmt.Sprintf("site-partner:%d:%d:%s:%s", referrerSite.Id, referredSite.Id, hourSlot, batchHash)
	}

	var directPendingClaws map[int]decimal.Decimal
	totalDirectPendingClaw := decimal.Zero
	if hasExactGross && len(exact[0].DirectPendingClaws) > 0 {
		directPendingClaws = exact[0].DirectPendingClaws
		for id, amt := range directPendingClaws {
			if id > 0 && int64(id) != existing.Id && amt.IsPositive() {
				totalDirectPendingClaw = totalDirectPendingClaw.Add(amt.Round(8)).Round(8)
			}
		}
	}

	// ModeF-R9-04 / R11-01: Defer negative partner hours cleanly under referrer
	// reviewing anomalies BEFORE netCap capping or any commission row mutation.
	if grossUSD.IsNegative() || totalDirectPendingClaw.IsPositive() {
		sourceTradeNo := fmt.Sprintf("%s:%d:%d", hourSlot, referrerSite.Id, referredSite.Id)
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    referrerSite.Id,
			AccountID: referrerSite.OwnerUserId,
			OrderRef:  sourceTradeNo,
		}); err != nil {
			if errors.Is(err, model.ErrAdtyFundWriteRestricted) {
				return false, nil
			}
			return false, err
		}
	}

	// P0-3: Handle already-void hour_slot rows without resurrecting on late positive spend
	// and absorbing same-hour late refunds against voidedResidual first.
	if res.RowsAffected > 0 && existing.Status == model.ReferralCommissionStatusVoid {
		newBase := existing.SupplyNetUSD.Add(rawDeltaSupply).Round(8)
		if grossUSD.IsZero() && !totalDirectPendingClaw.IsPositive() {
			if err := tx.Model(&model.ReferralCommission{}).
				Where("id = ?", existing.Id).
				Updates(map[string]any{
					"base_amount": newBase,
					"settle_at":   now,
				}).Error; err != nil {
				return false, err
			}
			return true, nil
		}
		if grossUSD.IsPositive() && !totalDirectPendingClaw.IsPositive() {
			// Never resurrect a voided hour slot, but advance base_amount and settle_at
			// so reconcileAllDeferredPartnerHoursLocked does not spin forever.
			existingDelivered := existing.CreditedUSD.Add(existing.OffsetAppliedUSD).Add(existing.ClawedUSD).Round(8)
			updates := map[string]any{
				"base_amount": newBase,
				"settle_at":   now,
			}
			if !existing.GrossCommissionUSD.LessThan(existingDelivered) {
				updates["commission_amount"] = existing.GrossCommissionUSD.Add(grossUSD).Round(8)
			}
			if err := tx.Model(&model.ReferralCommission{}).
				Where("id = ?", existing.Id).
				Updates(updates).Error; err != nil {
				return false, err
			}
			return true, nil
		}
		directClawed, dcErr := applyDirectPartnerPendingClawsTx(tx, referrerSite.Id, referredSite.Id, existing.Id, directPendingClaws, now)
		if dcErr != nil {
			return false, dcErr
		}
		// Same-hour late refund on a void row: absorb against unpaid voidedResidual first.
		voidedResidual := existing.GrossCommissionUSD.Sub(existing.OffsetAppliedUSD).Sub(existing.CreditedUSD).Sub(existing.ClawedUSD).Round(8)
		if voidedResidual.IsNegative() {
			voidedResidual = decimal.Zero
		}
		deficit := decimal.Zero
		if grossUSD.IsNegative() {
			deficit = grossUSD.Abs().Round(8)
		}
		selfAbsorb := decimal.Min(deficit, voidedResidual).Round(8)
		if hasExactGross {
			// Exact original-event accounting already excluded unissued voids.
			selfAbsorb = decimal.Zero
		}
		remainingDeficit := deficit.Sub(selfAbsorb).Round(8)
		if remainingDeficit.IsPositive() {
			_, netCap, _, histErr := loadPriorPartnerHistoryTx()
			if histErr != nil {
				return false, histErr
			}
			availCap := netCap.Sub(directClawed).Round(8)
			if !availCap.IsPositive() {
				remainingDeficit = decimal.Zero
			} else if remainingDeficit.GreaterThan(availCap) {
				remainingDeficit = availCap.Round(8)
			}
		}
		newComm := existing.GrossCommissionUSD.Sub(selfAbsorb).Sub(directClawed).Round(8)
		newOffset := existing.OffsetAppliedUSD
		newCredited := existing.CreditedUSD
		newClawed := existing.ClawedUSD
		updates := map[string]any{
			"base_amount": newBase,
			"settle_at":   now,
		}
		nonWalletDeficit := directClawed
		if remainingDeficit.IsPositive() {
			var preferredTargets map[int]decimal.Decimal
			if hasExactGross {
				preferredTargets = exact[0].PreferredTargets
			}
			walletDeducted, _, cbErr := clawbackSitePartnerDeficitTx(
				tx,
				referrerSite,
				referredSite.Id,
				existing.Id,
				remainingDeficit,
				hourSlot,
				batchHash,
				idemKey,
				fmt.Sprintf("Partner referral commission reversal (%s)", hourSlot),
				now,
				false,
				preferredTargets,
			)
			if cbErr != nil {
				return false, cbErr
			}
			// P1-06: Adjust credited_usd by exact wallet cashflow (-walletDeducted) so
			// TotalEarnedUSD never drifts when wallet balance is insufficient.
			newCredited = existing.CreditedUSD.Sub(walletDeducted).Round(8)
			nonWalletDeficit = nonWalletDeficit.Add(remainingDeficit.Sub(walletDeducted)).Round(8)
			newComm = newComm.Sub(remainingDeficit).Round(8)
		}
		if nonWalletDeficit.IsPositive() && newClawed.IsPositive() {
			reduceClawed := decimal.Min(nonWalletDeficit, newClawed).Round(8)
			newClawed = newClawed.Sub(reduceClawed).Round(8)
			nonWalletDeficit = nonWalletDeficit.Sub(reduceClawed).Round(8)
		}
		if nonWalletDeficit.IsPositive() {
			newOffset = newOffset.Sub(nonWalletDeficit).Round(8)
		}
		updates["commission_amount"] = newComm
		updates["offset_applied_usd"] = newOffset
		updates["credited_usd"] = newCredited
		updates["clawed_usd"] = newClawed
		updates["status"] = model.ReferralCommissionStatusVoid
		if err := tx.Model(&model.ReferralCommission{}).
			Where("id = ?", existing.Id).
			Updates(updates).Error; err != nil {
			return false, err
		}
		return true, nil
	}

	// P0-4 / ModeF-R11-01: Enforce cross-hour pair net cap across ALL negative refund paths
	// unconditionally (including exact-basis hours) as a conservation ceiling so no mix of
	// voids and refunds can ever over-debit the referrer's own earnings wallet.
	cappedNegativeToZero := false
	if grossUSD.IsNegative() {
		_, netCap, _, histErr := loadPriorPartnerHistoryTx()
		if histErr != nil {
			return false, histErr
		}
		availCap := netCap.Sub(totalDirectPendingClaw).Round(8)
		if !availCap.IsPositive() {
			grossUSD = decimal.Zero
			cappedNegativeToZero = true
		} else if grossUSD.Abs().GreaterThan(availCap) {
			grossUSD = availCap.Neg().Round(8)
		}
	}
	if grossUSD.IsZero() && !totalDirectPendingClaw.IsPositive() {
		if res.RowsAffected > 0 {
			if err := tx.Model(&model.ReferralCommission{}).
				Where("id = ?", existing.Id).
				Updates(map[string]any{
					"base_amount": existing.SupplyNetUSD.Add(rawDeltaSupply).Round(8),
					"settle_at":   now,
				}).Error; err != nil {
				return false, err
			}
			return true, nil
		}
		if (cappedNegativeToZero || hasExactGross) && referrerSite.Status != model.AdtySiteStatusPending {
			lockRate := ratePercent
			if usedHistoricalRate {
				lockRate = decimal.Zero
			}
			earning := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
				HourSlot:           hourSlot,
				ReferrerSiteId:     referrerSite.Id,
				ReferredSiteId:     referredSite.Id,
				SupplyNetUSD:       rawDeltaSupply.Round(8),
				RatePercent:        lockRate,
				GrossCommissionUSD: decimal.Zero,
				OffsetAppliedUSD:   decimal.Zero,
				CreditedUSD:        decimal.Zero,
				Status:             "settled",
				AvailableAt:        now,
				SettledAt:          now,
			})
			if err := tx.Create(&earning).Error; err != nil {
				return false, err
			}
			return true, nil
		}
		return false, nil
	}
	freezeDays := AdtyPartnerFreezeDays()
	// GAP-P0-03 / ModeF-R15-06: Block positive partner commission payouts (both frozen pending
	// and immediate credit) when the referrer site is held, pending, owner-deleted, or restricted
	// BEFORE applying any cross-hour direct pending claws.
	if grossUSD.IsPositive() {
		referrerHeld := referrerSite.HasAdtySettlementHold()
		hasReferrerReview := false
		if hasEarnTable, tblErr := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{}); tblErr != nil {
			return false, tblErr
		} else if hasEarnTable {
			var unresolved int64
			if err := tx.Model(&model.AdtySiteEarningEvent{}).
				Where("site_id = ? AND review_status = ?", referrerSite.Id, model.AdtyEarningNeedsReview).
				Count(&unresolved).Error; err != nil {
				return false, err
			}
			hasReferrerReview = unresolved > 0
			if !hasReferrerReview {
				referrerHeld = referrerSite.HasAdtySettlementHoldExceptReview()
			}
		}
		if referrerSite.Status == model.AdtySiteStatusPending || referrerHeld || hasReferrerReview {
			return false, nil
		}
		if referrerSite.OwnerUserId <= 0 {
			return false, nil
		}
		if hasUserTable, uTblErr := model.AdtyTableExists(tx, &model.User{}); uTblErr != nil {
			return false, uTblErr
		} else if hasUserTable {
			var owner model.User
			ownerRes := tx.Unscoped().Select("id", "deleted_at").Where("id = ?", referrerSite.OwnerUserId).Limit(1).Find(&owner)
			if ownerRes.Error != nil {
				return false, ownerRes.Error
			}
			if ownerRes.RowsAffected == 0 || owner.DeletedAt.Valid {
				return false, nil
			}
		}
		if freezeDays <= 0 {
			sourceTradeNo := fmt.Sprintf("%s:%d:%d", hourSlot, referrerSite.Id, referredSite.Id)
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    referrerSite.Id,
				AccountID: referrerSite.OwnerUserId,
				OrderRef:  sourceTradeNo,
			}); err != nil {
				if errors.Is(err, model.ErrAdtyFundWriteRestricted) {
					return false, nil
				}
				return false, err
			}
		}
	}

	directClawed, dcErr := applyDirectPartnerPendingClawsTx(tx, referrerSite.Id, referredSite.Id, existing.Id, directPendingClaws, now)
	if dcErr != nil {
		return false, dcErr
	}

	ownerKey := fmt.Sprintf("partner:%d:%d", referrerSite.Id, referredSite.Id)

	effective := decimal.Zero
	offsetApplied := decimal.Zero
	credited := decimal.Zero
	hadExternalClawback := false
	externalDeficit := decimal.Zero
	externalWalletDeducted := decimal.Zero
	if grossUSD.IsNegative() {
		deficit := grossUSD.Abs().Round(8)
		// 1. Absorb against the same hour slot's own unreleased pending amount first
		// (its commission_amount will be decremented by grossUSD on update below).
		if res.RowsAffected > 0 && existing.Status == model.ReferralCommissionStatusPending {
			selfUnreleased := existing.GrossCommissionUSD.Sub(existing.OffsetAppliedUSD).Sub(existing.CreditedUSD).Sub(existing.ClawedUSD).Round(8)
			if selfUnreleased.IsPositive() {
				selfAbsorb := decimal.Min(deficit, selfUnreleased).Round(8)
				deficit = deficit.Sub(selfAbsorb).Round(8)
			}
		}
		// 2. Claw back remaining deficit from other pending rows of the same pair,
		// then available earnings wallet, then adty_commission_offsets.
		if deficit.IsPositive() {
			hadExternalClawback = true
			externalDeficit = deficit
			excludeID := int64(0)
			if res.RowsAffected > 0 {
				excludeID = existing.Id
			}
			var preferredTargets map[int]decimal.Decimal
			if hasExactGross {
				preferredTargets = exact[0].PreferredTargets
			}
			walletDeducted, _, cbErr := clawbackSitePartnerDeficitTx(
				tx,
				referrerSite,
				referredSite.Id,
				excludeID,
				deficit,
				hourSlot,
				batchHash,
				idemKey,
				fmt.Sprintf("Partner referral commission reversal (%s)", hourSlot),
				now,
				false,
				preferredTargets,
			)
			if cbErr != nil {
				return false, cbErr
			}
			externalWalletDeducted = walletDeducted
			if walletDeducted.IsPositive() {
				credited = walletDeducted.Neg().Round(8)
			}
		}
	} else if grossUSD.IsPositive() {
		if freezeDays > 0 {
			// P0-2: Do NOT prematurely offset commission debts while the commission is frozen (pending);
			// cross-bucket debt offset happens atomically upon release in ReleaseAdtySitePartnerCommissions.
			effective = grossUSD
			offsetApplied = decimal.Zero
			credited = decimal.Zero
		} else {
			var err error
			effective, offsetApplied, err = applySiteOwnerCrossBucketOffsetTx(tx, referrerSite.Id, model.AdtyCommissionOffsetScopeSitePartner, ownerKey, grossUSD)
			if err != nil {
				return false, err
			}
			effective = effective.Round(8)
			offsetApplied = offsetApplied.Round(8)
			if effective.IsPositive() {
				if _, err := applyAdtySiteWalletChangeTx(tx, referrerSite.Id, model.AdtySiteWalletEarnings, effective, AdtySiteWalletChange{
					Type:           "site_referral_earning",
					RefType:        "site_partner",
					RefID:          fmt.Sprintf("%d:%s", referredSite.Id, hourSlot),
					Reason:         fmt.Sprintf("Partner referral commission (%s)", hourSlot),
					IdempotencyKey: idemKey,
					AllowOverdraft: true,
				}); err != nil {
					return false, err
				}
				credited = effective
			}
			if referrerSite.Status == model.AdtySiteStatusClosed && (offsetApplied.IsPositive() || credited.IsPositive()) {
				recSuffix := fmt.Sprintf("partner-immediate-%d-%s", referredSite.Id, hourSlot)
				if batchHash != "" {
					recSuffix += "-" + batchHash
				}
				if recErr := reconcileClosedSiteNegativeAnomalyTx(tx, referrerSite, recSuffix); recErr != nil {
					return false, recErr
				}
			}
		}
	}

	if res.RowsAffected > 0 {
		newComm := existing.GrossCommissionUSD.Add(grossUSD).Sub(directClawed).Round(8)
		newOffset := existing.OffsetAppliedUSD.Add(offsetApplied).Round(8)
		newCredited := existing.CreditedUSD.Add(credited).Round(8)
		newClawed := existing.ClawedUSD
		nonWalletDeficit := directClawed
		if grossUSD.IsNegative() && hadExternalClawback {
			nonWalletDeficit = nonWalletDeficit.Add(externalDeficit.Sub(externalWalletDeducted)).Round(8)
		}
		if nonWalletDeficit.IsPositive() {
			// Record every externally collected non-wallet deficit (other pending rows / carry-forward
			// offset) on this row's settled-side accounting so late same-hour positive catch-up is
			// never double-deducted, whether existing was pending or settled (or had ClawedUSD == 0).
			if existing.Status == model.ReferralCommissionStatusPending && newClawed.IsPositive() {
				movedClawed := decimal.Min(nonWalletDeficit, newClawed).Round(8)
				newClawed = newClawed.Sub(movedClawed).Round(8)
				nonWalletDeficit = nonWalletDeficit.Sub(movedClawed).Round(8)
			}
			if nonWalletDeficit.IsPositive() {
				newOffset = newOffset.Sub(nonWalletDeficit).Round(8)
			}
		}
		newPendingNet := newComm.Sub(newOffset).Sub(newCredited).Sub(newClawed).Round(8)
		updates := map[string]any{
			"base_amount":        existing.SupplyNetUSD.Add(rawDeltaSupply).Round(8),
			"commission_amount":  newComm,
			"offset_applied_usd": newOffset,
			"credited_usd":       newCredited,
			"clawed_usd":         newClawed,
			"settle_at":          now,
		}
		if !existing.RatePercent.IsPositive() && !usedHistoricalRate {
			updates["rate"] = ratePercent
		}
		if grossUSD.IsPositive() {
			if freezeDays > 0 && effective.IsPositive() {
				nextAvail := max(existing.AvailableAt, now+int64(freezeDays)*86400)
				updates["status"] = model.ReferralCommissionStatusPending
				updates["available_at"] = nextAvail
			} else if freezeDays == 0 {
				if existing.Status == model.ReferralCommissionStatusPending && !newPendingNet.IsPositive() {
					updates["status"] = "settled"
					updates["available_at"] = now
				}
			}
		} else if existing.Status == model.ReferralCommissionStatusPending && !newPendingNet.IsPositive() {
			// P1-05: Refund-exhausted pending rows transition to settled (never void) so only
			// explicit admin/stop void marks status='void' and late same-hour positive spend is preserved.
			updates["status"] = "settled"
			updates["available_at"] = now
		}
		if err := tx.Model(&model.ReferralCommission{}).
			Where("id = ?", existing.Id).
			Updates(updates).Error; err != nil {
			return false, err
		}
		return true, nil
	}

	storedRate := ratePercent
	if usedHistoricalRate {
		// R10-P1-01: Keep a 0%-rate hour locked at 0 even when historical rate was used
		// for a refund clawback, so later positive supply or reconciliation cannot mispay.
		storedRate = decimal.Zero
	}
	rowStatus := "settled"
	rowAvailableAt := now
	if grossUSD.IsPositive() && freezeDays > 0 && effective.IsPositive() {
		rowStatus = model.ReferralCommissionStatusPending
		rowAvailableAt = now + int64(freezeDays)*86400
	}
	newRowOffset := offsetApplied.Sub(directClawed).Round(8)
	if grossUSD.IsNegative() && hadExternalClawback {
		if nonWalletDeficit := externalDeficit.Sub(externalWalletDeducted).Round(8); nonWalletDeficit.IsPositive() {
			newRowOffset = newRowOffset.Sub(nonWalletDeficit).Round(8)
		}
	}
	earning := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot:           hourSlot,
		ReferrerSiteId:     referrerSite.Id,
		ReferredSiteId:     referredSite.Id,
		SupplyNetUSD:       rawDeltaSupply.Round(8),
		RatePercent:        storedRate,
		GrossCommissionUSD: grossUSD.Sub(directClawed).Round(8),
		OffsetAppliedUSD:   newRowOffset,
		CreditedUSD:        credited,
		Status:             rowStatus,
		AvailableAt:        rowAvailableAt,
		SettledAt:          now,
	})
	if err := tx.Create(&earning).Error; err != nil {
		return false, err
	}
	return true, nil
}

// ReleaseAdtySitePartnerCommissions releases frozen (status='pending') partner
// referral commissions whose available_at <= nowUnix into each referrer site's
// earnings wallet after applying any cross-bucket negative offsets.
func ReleaseAdtySitePartnerCommissions(nowUnix int64) (int, error) {
	return releaseAdtySitePartnerCommissionsForSite(nowUnix, 0)
}

func releaseAdtySitePartnerCommissionsForSite(nowUnix int64, onlySiteID int) (int, error) {
	if model.DB == nil {
		return 0, nil
	}
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil || !hasTable {
		return 0, err
	}
	var candidates []struct {
		Id     int
		SiteId int
	}
	query := model.DB.Model(&model.ReferralCommission{}).
		Select("id, site_id").
		Where("program_kind = ? AND status = ? AND available_at > 0 AND available_at <= ?",
			model.ReferralProgramSitePartner, model.ReferralCommissionStatusPending, nowUnix)
	if onlySiteID > 0 {
		query = query.Where("site_id = ?", onlySiteID)
	}
	if err := query.Order("available_at ASC, id ASC").Scan(&candidates).Error; err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	released := 0
	var firstErr error
	creditedSites := make(map[int]struct{})
	for _, cand := range candidates {
		if cand.Id <= 0 || cand.SiteId <= 0 {
			continue
		}
		rowReleased := false
		rowCredited := false
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			// Canonical lock order: AdtySite -> AdtySiteWallet(earnings) -> ReferralCommission -> AdtyCommissionOffset.
			var referrerSite model.AdtySite
			siteRes := model.AdtyLockForUpdate(tx).Where("id = ?", cand.SiteId).Limit(1).Find(&referrerSite)
			if siteRes.Error != nil || siteRes.RowsAffected == 0 {
				return siteRes.Error
			}
			referrerHeld := referrerSite.HasAdtySettlementHold()
			hasReferrerReview := false
			if hasEarnTable, tblErr := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{}); tblErr != nil {
				return tblErr
			} else if hasEarnTable {
				var unresolved int64
				if err := tx.Model(&model.AdtySiteEarningEvent{}).
					Where("site_id = ? AND review_status = ?", referrerSite.Id, model.AdtyEarningNeedsReview).
					Count(&unresolved).Error; err != nil {
					return err
				}
				hasReferrerReview = unresolved > 0
				if !hasReferrerReview {
					referrerHeld = referrerSite.HasAdtySettlementHoldExceptReview()
				}
			}
			if referrerSite.Status == model.AdtySiteStatusPending || referrerSite.Status == model.AdtySiteStatusDeleting || referrerHeld || hasReferrerReview {
				return nil
			}
			// P1-14: Verify the referrer site owner account still exists and is not soft-deleted/closed.
			if referrerSite.OwnerUserId <= 0 {
				return nil
			}
			if hasUserTable, uTblErr := model.AdtyTableExists(tx, &model.User{}); uTblErr != nil {
				return uTblErr
			} else if hasUserTable {
				var owner model.User
				ownerRes := tx.Unscoped().Select("id", "deleted_at").Where("id = ?", referrerSite.OwnerUserId).Limit(1).Find(&owner)
				if ownerRes.Error != nil {
					return ownerRes.Error
				}
				if ownerRes.RowsAffected == 0 || owner.DeletedAt.Valid {
					return nil
				}
			}
			if referrerSite.Status == model.AdtySiteStatusClosed {
				if err := preLockAdtySiteWalletsTx(tx, referrerSite.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
					return err
				}
			} else if err := preLockAdtySiteWalletsTx(tx, referrerSite.Id, model.AdtySiteWalletEarnings); err != nil {
				return err
			}
			var row model.ReferralCommission
			rowRes := model.AdtyLockForUpdate(tx).
				Where("id = ? AND program_kind = ?", cand.Id, model.ReferralProgramSitePartner).
				Limit(1).Find(&row)
			if rowRes.Error != nil || rowRes.RowsAffected == 0 {
				return rowRes.Error
			}
			if row.Status != model.ReferralCommissionStatusPending || row.AvailableAt <= 0 || row.AvailableAt > nowUnix {
				return nil
			}
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
				SiteID:    referrerSite.Id,
				AccountID: referrerSite.OwnerUserId,
				OrderRef:  row.SourceTradeNo,
			}); err != nil {
				if errors.Is(err, model.ErrAdtyFundWriteRestricted) {
					return nil
				}
				return err
			}
			pendingNet := row.CommissionAmount.Sub(row.OffsetAppliedUSD).Sub(row.CreditedUSD).Sub(row.ClawedUSD).Round(8)
			credited := decimal.Zero
			offsetApplied := decimal.Zero
			if pendingNet.IsPositive() {
				ownerKey := fmt.Sprintf("partner:%d:%d", referrerSite.Id, row.ReferredSiteId)
				var offErr error
				var effective decimal.Decimal
				effective, offsetApplied, offErr = applySiteOwnerCrossBucketOffsetTx(tx, referrerSite.Id, model.AdtyCommissionOffsetScopeSitePartner, ownerKey, pendingNet)
				if offErr != nil {
					return offErr
				}
				effective = effective.Round(8)
				offsetApplied = offsetApplied.Round(8)
				if effective.IsPositive() {
					// Allocate a strictly monotonic per-commission release idempotency key under
					// the row FOR UPDATE lock so an hour slot reopened after a wallet clawback
					// never collides with an earlier release ledger (silent skip or permanent error).
					baseKey := fmt.Sprintf("site-partner-release:%d", row.Id)
					var priorReleaseCount int64
					if err := tx.Model(&model.AdtySiteWalletLedger{}).
						Where("site_id = ? AND wallet_kind = ? AND (idempotency_key = ? OR idempotency_key LIKE ?)",
							referrerSite.Id, model.AdtySiteWalletEarnings, baseKey, baseKey+":%").
						Count(&priorReleaseCount).Error; err != nil {
						return err
					}
					idemKey := baseKey
					if priorReleaseCount > 0 {
						idemKey = fmt.Sprintf("%s:seq:%d", baseKey, priorReleaseCount+1)
					}
					if _, err := applyAdtySiteWalletChangeTx(tx, referrerSite.Id, model.AdtySiteWalletEarnings, effective, AdtySiteWalletChange{
						Type:           "site_referral_earning",
						RefType:        "site_partner",
						RefID:          fmt.Sprintf("%d:%s", row.ReferredSiteId, row.HourSlot),
						Reason:         fmt.Sprintf("Partner referral commission release (%s)", row.HourSlot),
						IdempotencyKey: idemKey,
						AllowOverdraft: true,
					}); err != nil {
						return err
					}
					credited = effective
				}
			}
			if err := tx.Model(&model.ReferralCommission{}).
				Where("id = ?", row.Id).
				Updates(map[string]any{
					"status":             "settled",
					"credited_usd":       row.CreditedUSD.Add(credited).Round(8),
					"offset_applied_usd": row.OffsetAppliedUSD.Add(offsetApplied).Round(8),
					"settle_at":          nowUnix,
				}).Error; err != nil {
				return err
			}
			// P1-10: When a closed referrer's maturing partner commission clears or reduces
			// residual close negative balance, automatically resolve or refresh close-negative anomaly.
			if referrerSite.Status == model.AdtySiteStatusClosed && (offsetApplied.IsPositive() || credited.IsPositive()) {
				remNeg, negErr := adtySiteOwnerPendingNegativeTx(tx, referrerSite.Id, true)
				if negErr != nil {
					return negErr
				}
				if !remNeg.IsPositive() {
					if resErr := resolveSiteCloseNegativeAnomalyTx(tx, referrerSite.Id); resErr != nil {
						return resErr
					}
				} else if settleErr := settleAdtySiteCloseResidualNegativeTx(
					tx,
					&referrerSite,
					fmt.Sprintf("partner-release-%d-%d", row.Id, nowUnix),
				); settleErr != nil {
					return settleErr
				}
			}
			rowReleased = true
			if credited.IsPositive() {
				rowCredited = true
			}
			return nil
		})
		if txErr != nil {
			if errors.Is(txErr, model.ErrAdtyFundWriteRestricted) {
				continue
			}
			common.SysError(common.LogText("release partner commission id=%d site=%d failed: %s", cand.Id, cand.SiteId, txErr.Error()))
			if firstErr == nil {
				firstErr = txErr
			}
			continue
		}
		if rowReleased {
			released++
		}
		if rowCredited {
			creditedSites[cand.SiteId] = struct{}{}
		}
	}
	// NEW-P2-06: After crediting released partner commissions to referrer earnings
	// wallets, resume pending gift fulfillments and site-invite commission coverage
	// for each credited referrer site (matching earnings settlement & margin credit hooks).
	if len(creditedSites) > 0 {
		siteIDs := make([]int, 0, len(creditedSites))
		for sid := range creditedSites {
			siteIDs = append(siteIDs, sid)
		}
		slices.Sort(siteIDs)
		resumeAt := time.Unix(nowUnix, 0)
		for _, sid := range siteIDs {
			if _, gErr := ResumePendingAdtyGiftFulfillments(sid); gErr != nil {
				common.SysError(common.LogText("resume pending gifts after partner release site=%d failed: %s", sid, gErr.Error()))
			}
			if cErr := ResumeAdtySiteInviteCoverage(sid, resumeAt); cErr != nil {
				common.SysError(common.LogText("resume site invite coverage after partner release site=%d failed: %s", sid, cErr.Error()))
			}
		}
	}
	return released, firstErr
}

func checkPartnerCommissionVoidFundWriteTx(tx *gorm.DB, row model.ReferralCommission, referrerSite, referredSite model.AdtySite) error {
	src := strings.TrimSpace(row.SourceTradeNo)
	if row.SiteId > 0 || referrerSite.OwnerUserId > 0 || src != "" {
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    row.SiteId,
			AccountID: referrerSite.OwnerUserId,
			OrderRef:  src,
		}); err != nil {
			return err
		}
	}
	if row.ReferredSiteId > 0 && row.ReferredSiteId != row.SiteId {
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    row.ReferredSiteId,
			AccountID: referredSite.OwnerUserId,
			OrderRef:  src,
		}); err != nil {
			return err
		}
	}
	return nil
}

// VoidAdtySitePartnerCommissionWithAudit voids a single pending frozen
// site_partner commission row (Root only, reason required) and writes an
// official audit entry.
func VoidAdtySitePartnerCommissionWithAudit(commissionID int64, operatorID int, reason string, clientIP ...string) (string, error) {
	reason = truncateText(strings.TrimSpace(reason), 1000)
	if commissionID <= 0 || operatorID <= 0 {
		return "", common.NewMessage("Invalid parameters")
	}
	if reason == "" {
		return "", common.NewMessage("A reason is required to void partner commission")
	}
	var auditEvent *model.AuditLog
	errRetryPartnerVoidLock := errors.New("retry partner void lock")
	var err error
	for attempt := range 3 {
		_ = attempt
		auditEvent = nil
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			var peek struct {
				SiteId         int
				ReferredSiteId int
				HourSlot       string
			}
			peekRes := tx.Model(&model.ReferralCommission{}).
				Select("site_id", "referred_site_id", "hour_slot").
				Where("id = ? AND program_kind = ?", commissionID, model.ReferralProgramSitePartner).
				Limit(1).Find(&peek)
			if peekRes.Error != nil {
				return peekRes.Error
			}
			if peekRes.RowsAffected == 0 {
				return common.NewMessage("Partner commission record not found")
			}
			// Canonical lock order: AdtySite(id ASC) -> AdtySiteEarningEvent(operation_key ASC) -> ReferralCommission(id ASC).
			siteIDs := make([]int, 0, 2)
			if peek.SiteId > 0 {
				siteIDs = append(siteIDs, peek.SiteId)
			}
			if peek.ReferredSiteId > 0 && peek.ReferredSiteId != peek.SiteId {
				siteIDs = append(siteIDs, peek.ReferredSiteId)
			}
			slices.Sort(siteIDs)
			lockedSites := make(map[int]model.AdtySite, len(siteIDs))
			for _, sid := range siteIDs {
				var s model.AdtySite
				if siteRes := model.AdtyLockForUpdate(tx).Where("id = ?", sid).Limit(1).Find(&s); siteRes.Error != nil {
					return siteRes.Error
				} else if siteRes.RowsAffected > 0 {
					lockedSites[sid] = s
				}
			}
			if peek.ReferredSiteId > 0 && peek.HourSlot != "" {
				var prelockedEvents []model.AdtySiteEarningEvent
				if evErr := model.AdtyLockForUpdate(tx).
					Where("site_id = ? AND projected = ? AND hour_slot = ? AND quota > 0", peek.ReferredSiteId, true, peek.HourSlot).
					Order("operation_key ASC").
					Find(&prelockedEvents).Error; evErr != nil {
					return evErr
				}
			}
			var row model.ReferralCommission
			rowRes := model.AdtyLockForUpdate(tx).
				Where("id = ? AND program_kind = ?", commissionID, model.ReferralProgramSitePartner).
				Limit(1).Find(&row)
			if rowRes.Error != nil {
				return rowRes.Error
			}
			if rowRes.RowsAffected == 0 {
				return common.NewMessage("Partner commission record not found")
			}
			if row.SiteId != peek.SiteId || row.ReferredSiteId != peek.ReferredSiteId || row.HourSlot != peek.HourSlot {
				return errRetryPartnerVoidLock
			}
			if row.Status != model.ReferralCommissionStatusPending {
				return common.NewMessage("Only pending frozen partner commission can be voided")
			}
			if err := checkPartnerCommissionVoidFundWriteTx(tx, row, lockedSites[row.SiteId], lockedSites[row.ReferredSiteId]); err != nil {
				return err
			}
			// P0-2: Voiding a pending row cancels only its unreleased portion; preserve
			// offset_applied_usd and clawed_usd without clawing back real balances, and
			// keep the released part reversible by the refunds of the sales that earned it.
			voidedPendingNet, err := voidPendingPartnerCommissionRowTx(tx, row)
			if err != nil {
				return err
			}
			auditNew := map[string]any{
				"status":                 model.ReferralCommissionStatusVoid,
				"voided_pending_net_usd": voidedPendingNet.String(),
				"reason":                 reason,
			}
			var auditErr error
			auditEvent, auditErr = appendAdtyOfficialAuditWithIPTx(
				tx, operatorID, row.SiteId, "partner_commission", strconv.Itoa(row.Id),
				"adty.site.partner_commission.void", reason, "", firstAdtyAuditIP(clientIP...),
				map[string]any{
					"status":             row.Status,
					"referrer_site_id":   row.SiteId,
					"referred_site_id":   row.ReferredSiteId,
					"hour_slot":          row.HourSlot,
					"commission_amount":  row.CommissionAmount.String(),
					"clawed_usd":         row.ClawedUSD.String(),
					"offset_applied_usd": row.OffsetAppliedUSD.String(),
					"credited_usd":       row.CreditedUSD.String(),
				},
				auditNew,
				model.AuditResultSuccess,
			)
			return auditErr
		})
		if !errors.Is(err, errRetryPartnerVoidLock) {
			break
		}
	}
	if errors.Is(err, errRetryPartnerVoidLock) {
		return "", common.NewMessage("Partner commission changed concurrently; please retry")
	}
	if err != nil {
		return "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return eventID, nil
}

type AdtyAdminSitePartnerEarningItem struct {
	model.AdtySitePartnerEarning
	ReferrerSiteSubdomain string          `json:"referrer_site_subdomain,omitempty"`
	ReferredSiteSubdomain string          `json:"referred_site_subdomain,omitempty"`
	PendingNetUSD         decimal.Decimal `json:"pending_net_usd"`
}

// ListAdtyAdminSitePartnerEarnings lists partner referral commission rows for
// siteID in Root site detail view, filtered by role ("referrer", "referred", or "all").
func ListAdtyAdminSitePartnerEarnings(siteID int, role string, page, pageSize int) ([]AdtyAdminSitePartnerEarningItem, int64, error) {
	if siteID <= 0 {
		return []AdtyAdminSitePartnerEarningItem{}, 0, common.NewMessage("Invalid parameters")
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		role = "referrer"
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil || !hasTable {
		return []AdtyAdminSitePartnerEarningItem{}, 0, err
	}
	query := model.DB.Model(&model.ReferralCommission{}).Where("program_kind = ?", model.ReferralProgramSitePartner)
	switch role {
	case "referrer":
		query = query.Where("site_id = ?", siteID)
	case "referred":
		query = query.Where("referred_site_id = ?", siteID)
	case "all":
		query = query.Where("site_id = ? OR referred_site_id = ?", siteID, siteID)
	default:
		return nil, 0, common.NewMessage("Invalid parameters")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []AdtyAdminSitePartnerEarningItem{}, 0, nil
	}
	startIdx := (&common.PageInfo{Page: page, PageSize: pageSize}).GetStartIdx()
	if int64(startIdx) >= total {
		return []AdtyAdminSitePartnerEarningItem{}, total, nil
	}
	var rawRows []model.ReferralCommission
	if err := query.Order("settle_at DESC, id DESC").Offset(startIdx).Limit(pageSize).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	siteIDSet := map[int]struct{}{}
	for _, raw := range rawRows {
		if raw.SiteId > 0 {
			siteIDSet[raw.SiteId] = struct{}{}
		}
		if raw.ReferredSiteId > 0 {
			siteIDSet[raw.ReferredSiteId] = struct{}{}
		}
	}
	subdomainsByID := map[int]string{}
	if len(siteIDSet) > 0 {
		ids := make([]int, 0, len(siteIDSet))
		for id := range siteIDSet {
			ids = append(ids, id)
		}
		var sites []struct {
			Id        int
			Subdomain string
		}
		if err := model.DB.Model(&model.AdtySite{}).Select("id, subdomain").Where("id IN ?", ids).Scan(&sites).Error; err != nil {
			return nil, 0, err
		}
		for _, s := range sites {
			subdomainsByID[s.Id] = s.Subdomain
		}
	}
	items := make([]AdtyAdminSitePartnerEarningItem, len(rawRows))
	for i, raw := range rawRows {
		r := raw.ToAdtySitePartnerEarning()
		pendingNet := decimal.Zero
		if r.Status == model.ReferralCommissionStatusPending {
			rem := r.GrossCommissionUSD.Sub(r.OffsetAppliedUSD).Sub(r.CreditedUSD).Sub(r.ClawedUSD).Round(8)
			if rem.IsPositive() {
				pendingNet = rem
			}
		}
		items[i] = AdtyAdminSitePartnerEarningItem{
			AdtySitePartnerEarning: r,
			ReferrerSiteSubdomain:  subdomainsByID[r.ReferrerSiteId],
			ReferredSiteSubdomain:  subdomainsByID[r.ReferredSiteId],
			PendingNetUSD:          pendingNet,
		}
	}
	return items, total, nil
}

// settleSitePartnerHourForSite settles one hourly partner referral payout for
// (referrerSiteID, referredSiteID, hourSlot). Locks adty_sites in ascending ID
// order to preserve canonical lock ordering.
func settleSitePartnerHourForSite(referrerSiteID, referredSiteID int, hourSlot string, supplyNetUSD decimal.Decimal, now int64) (bool, error) {
	return settleSitePartnerHourForSiteWithCutoff(referrerSiteID, referredSiteID, hourSlot, supplyNetUSD, now, false)
}

func settleSitePartnerHourForSiteWithCutoff(referrerSiteID, referredSiteID int, hourSlot string, supplyNetUSD decimal.Decimal, now int64, preStopCutoffVerified bool) (bool, error) {
	return settleSitePartnerHourForSiteWithBatchAndCutoff(referrerSiteID, referredSiteID, hourSlot, supplyNetUSD, "", now, preStopCutoffVerified)
}

func settleSitePartnerHourForSiteWithBatchAndCutoff(referrerSiteID, referredSiteID int, hourSlot string, supplyNetUSD decimal.Decimal, batchHash string, now int64, preStopCutoffVerified bool) (bool, error) {
	hourSlot = strings.TrimSpace(hourSlot)
	if referrerSiteID <= 0 || referredSiteID <= 0 || referrerSiteID == referredSiteID || hourSlot == "" || supplyNetUSD.IsZero() {
		return false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	settled := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		firstID, secondID := referrerSiteID, referredSiteID
		if firstID > secondID {
			firstID, secondID = secondID, firstID
		}
		var referrerSite, referredSite *model.AdtySite
		for _, id := range []int{firstID, secondID} {
			var row model.AdtySite
			res := model.AdtyLockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&row)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			cp := row
			if id == referrerSiteID {
				referrerSite = &cp
			}
			if id == referredSiteID {
				referredSite = &cp
			}
		}
		if referrerSite == nil || referredSite == nil {
			return nil
		}
		if referrerSite.Status == model.AdtySiteStatusClosed {
			if err := preLockAdtySiteWalletsTx(tx, referrerSiteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
		} else if err := preLockAdtySiteWalletsTx(tx, referrerSiteID, model.AdtySiteWalletEarnings); err != nil {
			return err
		}
		ok, err := settleSitePartnerHourTxWithCutoff(tx, referrerSite, referredSite, hourSlot, supplyNetUSD, batchHash, now, preStopCutoffVerified)
		if err != nil {
			return err
		}
		settled = ok
		return nil
	})
	return settled, err
}

// reconcileSitePartnerHourForSiteLockedTx recomputes total eligible projected
// supply inside the locked two-site transaction (eliminating dirty-read races)
// and settles only the unsettled delta with a strictly monotonic reconciliation key.
func reconcileSitePartnerHourForSiteLockedTx(referrerSiteID, referredSiteID int, hourSlot string, now int64) (bool, error) {
	hourSlot = strings.TrimSpace(hourSlot)
	if referrerSiteID <= 0 || referredSiteID <= 0 || referrerSiteID == referredSiteID || hourSlot == "" {
		return false, nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	settled := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		firstID, secondID := referrerSiteID, referredSiteID
		if firstID > secondID {
			firstID, secondID = secondID, firstID
		}
		var referrerSite, referredSite *model.AdtySite
		for _, id := range []int{firstID, secondID} {
			var row model.AdtySite
			res := model.AdtyLockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&row)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			cp := row
			if id == referrerSiteID {
				referrerSite = &cp
			}
			if id == referredSiteID {
				referredSite = &cp
			}
		}
		if referrerSite == nil || referredSite == nil {
			return nil
		}
		if referrerSite.Status == model.AdtySiteStatusDeleting || referredSite.ReferrerSiteId != referrerSite.Id {
			return nil
		}
		if referrerSite.Status == model.AdtySiteStatusClosed {
			if err := preLockAdtySiteWalletsTx(tx, referrerSiteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
		} else if err := preLockAdtySiteWalletsTx(tx, referrerSiteID, model.AdtySiteWalletEarnings); err != nil {
			return err
		}
		ok, err := settleAdtyPartnerEventsTx(tx, referrerSite, referredSite, hourSlot, nil, now)
		if err != nil {
			return err
		}
		settled = ok
		return nil
	})
	return settled, err
}

// StopAdtySitePartnerReferralsOnCloseTx stops partner referral payouts involving
// closedSiteID when it completes closure, without disrupting any referred child sites.
func StopAdtySitePartnerReferralsOnCloseTx(tx *gorm.DB, closedSiteID int, now int64) error {
	if tx == nil || closedSiteID <= 0 {
		return nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	if err := tx.Model(&model.AdtySite{}).
		Where("id = ? AND referrer_site_id > 0 AND referrer_stopped_at = 0", closedSiteID).
		Updates(map[string]any{
			"referrer_stopped_at":  now,
			"referrer_stop_reason": "referred_site_closed",
		}).Error; err != nil {
		return err
	}
	return tx.Model(&model.AdtySite{}).
		Where("referrer_site_id = ? AND referrer_stopped_at = 0", closedSiteID).
		Updates(map[string]any{
			"referrer_stopped_at":  now,
			"referrer_stop_reason": "referrer_site_closed",
		}).Error
}

type AdtyOwnerPartnerOverview struct {
	PartnerCode        string          `json:"partner_code"`
	ShareURL           string          `json:"share_url"`
	ShareURLConfigured bool            `json:"share_url_configured"`
	SiteStatus         string          `json:"site_status"`
	LinkActive         bool            `json:"link_active"`
	DefaultRatePercent float64         `json:"default_rate_percent"`
	FreezeDays         int             `json:"freeze_days"`
	ReferredCount      int64           `json:"referred_count"`
	PendingLeadCount   int64           `json:"pending_lead_count"`
	TotalEarnedUSD     decimal.Decimal `json:"total_earned_usd"`
	FrozenUSD          decimal.Decimal `json:"frozen_usd"`
	PendingHourUSD     decimal.Decimal `json:"pending_hour_usd"`
}

// GetAdtyOwnerPartnerOverview returns partner referral summary for a site owner
// without disclosing any sensitive information about referred subsites.
func GetAdtyOwnerPartnerOverview(site *model.AdtySite) (*AdtyOwnerPartnerOverview, error) {
	if site == nil || site.Id <= 0 {
		return nil, ErrAdtySiteNotFound
	}
	partnerCode := ""
	if site.PartnerCode != nil {
		partnerCode = strings.TrimSpace(*site.PartnerCode)
	}
	base := strings.TrimRight(strings.TrimSpace(system_setting.GetServerAddress()), "/")
	shareURLConfigured := base != ""
	shareURL := ""
	if partnerCode != "" && shareURLConfigured {
		shareURL = base + "/partner?ref=" + partnerCode
	}
	var referredCount int64
	if err := model.DB.Model(&model.AdtySite{}).Where("referrer_site_id = ?", site.Id).Count(&referredCount).Error; err != nil {
		return nil, err
	}
	var pendingLeadCount int64
	if hasLeadTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtyPartnerLead{}); tblErr != nil {
		return nil, tblErr
	} else if hasLeadTable {
		if err := model.DB.Model(&model.AdtyPartnerLead{}).
			Where("referrer_site_id = ? AND status = ?", site.Id, model.AdtyPartnerLeadStatusPending).
			Count(&pendingLeadCount).Error; err != nil {
			return nil, err
		}
	}
	totalEarnedUSD := decimal.Zero
	frozenUSD := decimal.Zero
	hasEarningTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil {
		return nil, err
	}
	if hasEarningTable {
		if err := model.DB.Model(&model.ReferralCommission{}).
			Select("COALESCE(SUM(credited_usd), 0)").
			Where("program_kind = ? AND site_id = ?", model.ReferralProgramSitePartner, site.Id).
			Scan(&totalEarnedUSD).Error; err != nil {
			return nil, err
		}
		var pendingRows []struct {
			CommissionAmount decimal.Decimal
			OffsetAppliedUSD decimal.Decimal
			CreditedUSD      decimal.Decimal
			ClawedUSD        decimal.Decimal
		}
		if err := model.DB.Model(&model.ReferralCommission{}).
			Select("commission_amount, offset_applied_usd, credited_usd, clawed_usd").
			Where("program_kind = ? AND site_id = ? AND status = ?", model.ReferralProgramSitePartner, site.Id, model.ReferralCommissionStatusPending).
			Scan(&pendingRows).Error; err != nil {
			return nil, err
		}
		for _, pr := range pendingRows {
			rem := pr.CommissionAmount.Sub(pr.OffsetAppliedUSD).Sub(pr.CreditedUSD).Sub(pr.ClawedUSD).Round(8)
			if rem.IsPositive() {
				frozenUSD = frozenUSD.Add(rem)
			}
		}
		frozenUSD = frozenUSD.Round(8)
	}
	pendingHourUSD, _, err := GetAdtySitePartnerPendingHourUSD(site.Id)
	if err != nil {
		return nil, err
	}
	return &AdtyOwnerPartnerOverview{
		PartnerCode:        partnerCode,
		ShareURL:           shareURL,
		ShareURLConfigured: shareURLConfigured,
		SiteStatus:         site.Status,
		LinkActive:         site.Status == model.AdtySiteStatusActive && partnerCode != "",
		DefaultRatePercent: AdtyPartnerDefaultRateFloat(),
		FreezeDays:         AdtyPartnerFreezeDays(),
		ReferredCount:      referredCount,
		PendingLeadCount:   pendingLeadCount,
		TotalEarnedUSD:     totalEarnedUSD,
		FrozenUSD:          frozenUSD,
		PendingHourUSD:     pendingHourUSD,
	}, nil
}

type AdtyOwnerPartnerSiteItem struct {
	Id             int             `json:"id"`
	MaskedName     string          `json:"masked_name"`
	Status         string          `json:"status"`
	RatePercent    decimal.Decimal `json:"rate_percent"`
	OpenedAt       int64           `json:"opened_at"`
	StoppedAt      int64           `json:"stopped_at"`
	PendingHourUSD decimal.Decimal `json:"pending_hour_usd"`
	FrozenUSD      decimal.Decimal `json:"frozen_usd"`
	TotalEarnedUSD decimal.Decimal `json:"total_earned_usd"`
}

// ListAdtyOwnerPartnerSites returns a strictly anonymized paginated list of
// sites referred by referrerSiteID (never leaking domains, customers, markup, or orders).
func ListAdtyOwnerPartnerSites(referrerSiteID int, page, pageSize int) ([]AdtyOwnerPartnerSiteItem, int64, error) {
	if referrerSiteID <= 0 {
		return []AdtyOwnerPartnerSiteItem{}, 0, nil
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	query := model.DB.Model(&model.AdtySite{}).Where("referrer_site_id = ?", referrerSiteID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []AdtyOwnerPartnerSiteItem{}, 0, nil
	}
	startIdx := (&common.PageInfo{Page: page, PageSize: pageSize}).GetStartIdx()
	if int64(startIdx) >= total {
		return []AdtyOwnerPartnerSiteItem{}, total, nil
	}
	var rows []struct {
		Id                       int
		Status                   string
		TierCode                 string
		ReferrerRate             *decimal.Decimal
		ReferrerInheritanceBasis model.AdtyJSONObject[model.AdtyPartnerInheritanceBasis]
		CreatedAt                int64
		ReferrerStoppedAt        int64
	}
	if err := query.Select("id", "status", "tier_code", "referrer_rate", "referrer_inheritance_basis", "created_at", "referrer_stopped_at").
		Order("id DESC").
		Offset(startIdx).
		Limit(pageSize).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	referredIDs := make([]int, len(rows))
	for i, r := range rows {
		referredIDs[i] = r.Id
	}
	earnedBySite := map[int]decimal.Decimal{}
	frozenBySite := map[int]decimal.Decimal{}
	hasEarningTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil {
		return nil, 0, err
	}
	if hasEarningTable && len(referredIDs) > 0 {
		var sums []struct {
			ReferredSiteId int
			Total          decimal.Decimal
		}
		if err := model.DB.Model(&model.ReferralCommission{}).
			Select("referred_site_id, COALESCE(SUM(credited_usd), 0) AS total").
			Where("program_kind = ? AND site_id = ? AND referred_site_id IN ?", model.ReferralProgramSitePartner, referrerSiteID, referredIDs).
			Group("referred_site_id").
			Scan(&sums).Error; err != nil {
			return nil, 0, err
		}
		for _, s := range sums {
			earnedBySite[s.ReferredSiteId] = s.Total
		}
		var pendingRows []struct {
			ReferredSiteId   int
			CommissionAmount decimal.Decimal
			OffsetAppliedUSD decimal.Decimal
			CreditedUSD      decimal.Decimal
			ClawedUSD        decimal.Decimal
		}
		if err := model.DB.Model(&model.ReferralCommission{}).
			Select("referred_site_id, commission_amount, offset_applied_usd, credited_usd, clawed_usd").
			Where("program_kind = ? AND site_id = ? AND referred_site_id IN ? AND status = ?",
				model.ReferralProgramSitePartner, referrerSiteID, referredIDs, model.ReferralCommissionStatusPending).
			Scan(&pendingRows).Error; err != nil {
			return nil, 0, err
		}
		for _, pr := range pendingRows {
			rem := pr.CommissionAmount.Sub(pr.OffsetAppliedUSD).Sub(pr.CreditedUSD).Sub(pr.ClawedUSD).Round(8)
			if rem.IsPositive() {
				frozenBySite[pr.ReferredSiteId] = frozenBySite[pr.ReferredSiteId].Add(rem).Round(8)
			}
		}
	}
	_, pendingBySite, err := GetAdtySitePartnerPendingHourUSD(referrerSiteID)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AdtyOwnerPartnerSiteItem, len(rows))
	for i, r := range rows {
		rate, _, rateErr := resolveAdtyPartnerRatePercentTx(model.DB, &model.AdtySite{
			Id:                       r.Id,
			TierCode:                 r.TierCode,
			ReferrerRate:             r.ReferrerRate,
			ReferrerInheritanceBasis: r.ReferrerInheritanceBasis,
		})
		if rateErr != nil {
			return nil, 0, rateErr
		}
		items[i] = AdtyOwnerPartnerSiteItem{
			Id:             r.Id,
			MaskedName:     fmt.Sprintf("Site #%d", r.Id),
			Status:         r.Status,
			RatePercent:    rate,
			OpenedAt:       r.CreatedAt,
			StoppedAt:      r.ReferrerStoppedAt,
			PendingHourUSD: pendingBySite[r.Id],
			FrozenUSD:      frozenBySite[r.Id],
			TotalEarnedUSD: earnedBySite[r.Id],
		}
	}
	return items, total, nil
}

type AdtyOwnerPartnerEarningItem struct {
	Id                 int64           `json:"id"`
	HourSlot           string          `json:"hour_slot"`
	ReferrerSiteId     int             `json:"referrer_site_id"`
	ReferredSiteId     int             `json:"referred_site_id"`
	MaskedName         string          `json:"masked_name"`
	RatePercent        decimal.Decimal `json:"rate_percent"`
	GrossCommissionUSD decimal.Decimal `json:"gross_commission_usd"`
	ClawedUSD          decimal.Decimal `json:"clawed_usd"`
	OffsetAppliedUSD   decimal.Decimal `json:"offset_applied_usd"`
	CreditedUSD        decimal.Decimal `json:"credited_usd"`
	Status             string          `json:"status"`
	AvailableAt        int64           `json:"available_at"`
	SettledAt          int64           `json:"settled_at"`
	CreatedAt          int64           `json:"created_at"`
}

// ListAdtyOwnerPartnerEarnings returns paginated anonymized hourly partner
// referral settlement rows for referrerSiteID.
func ListAdtyOwnerPartnerEarnings(referrerSiteID int, page, pageSize int) ([]AdtyOwnerPartnerEarningItem, int64, error) {
	if referrerSiteID <= 0 {
		return []AdtyOwnerPartnerEarningItem{}, 0, nil
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	hasEarningTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil {
		return nil, 0, err
	}
	if !hasEarningTable {
		return []AdtyOwnerPartnerEarningItem{}, 0, nil
	}
	query := model.DB.Model(&model.ReferralCommission{}).Where("program_kind = ? AND site_id = ?", model.ReferralProgramSitePartner, referrerSiteID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []AdtyOwnerPartnerEarningItem{}, 0, nil
	}
	startIdx := (&common.PageInfo{Page: page, PageSize: pageSize}).GetStartIdx()
	if int64(startIdx) >= total {
		return []AdtyOwnerPartnerEarningItem{}, total, nil
	}
	var rawRows []model.ReferralCommission
	if err := query.Order("settle_at DESC, id DESC").Offset(startIdx).Limit(pageSize).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	items := make([]AdtyOwnerPartnerEarningItem, len(rawRows))
	for i, raw := range rawRows {
		r := raw.ToAdtySitePartnerEarning()
		items[i] = AdtyOwnerPartnerEarningItem{
			Id: r.Id, HourSlot: r.HourSlot, ReferrerSiteId: r.ReferrerSiteId, ReferredSiteId: r.ReferredSiteId,
			MaskedName: fmt.Sprintf("Site #%d", r.ReferredSiteId), RatePercent: r.RatePercent,
			GrossCommissionUSD: r.GrossCommissionUSD, ClawedUSD: r.ClawedUSD,
			OffsetAppliedUSD: r.OffsetAppliedUSD, CreditedUSD: r.CreditedUSD,
			Status: r.Status, AvailableAt: r.AvailableAt, SettledAt: r.SettledAt, CreatedAt: r.CreatedAt,
		}
	}
	return items, total, nil
}

func validAdtyNewOwnerUsername(name string) bool {
	length := utf8.RuneCountInString(name)
	return utf8.ValidString(name) && length >= 3 && length <= 20 && model.ValidateUsernameNoControl(name) &&
		common.Validate.StructPartial(&model.User{Username: name}, "Username") == nil
}
