package service

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 站长分站的开站、审核、调整和关站（任务 11.1）。

var (
	ErrAdtySiteDisabled      = common.NewMessage("Reseller sites are not available")
	ErrAdtySiteNotFound      = common.NewMessage("Site not found")
	ErrAdtySiteCustomer      = common.NewMessage("Customers of a reseller site cannot open a site")
	ErrAdtySiteAlreadyOwner  = common.NewMessage("You already have a site")
	ErrAdtySiteSubdomainBad  = common.NewMessage("The subdomain may only contain lowercase letters, digits and hyphens, and cannot start or end with a hyphen")
	ErrAdtySiteSubdomainUsed = common.NewMessage("This subdomain is not available")
	ErrAdtySiteAgreement     = common.NewMessage("Accept the current site agreement first")
	ErrAdtySiteInviteInvalid = common.NewMessage("The invite code is invalid or used up")
	ErrAdtySiteInviteOff     = common.NewMessage("Invite codes are not enabled")
	// ErrAdtySiteSelfServeRetired is the official closed-door message for the
	// retired self-serve / invite-code opening path (A.10-01 / SITE-002). Same
	// wording as the HTTP POST /api/adty/site/apply rejection entry.
	ErrAdtySiteSelfServeRetired = common.NewMessage("Unauthorized, insufficient privileges")
	ErrAdtySiteStatus           = common.NewMessage("The site cannot change to this status")
	ErrAdtySiteTransfer         = common.NewMessage("Closed-site customers can only be inherited by the main site")
	ErrAdtySitePauseRetired     = common.NewMessage("Independent site pause and resume is not supported")
)

// AdtyNewOwnerInput creates a dedicated standalone pure-admin owner account
// atomically when opening a new reseller site (R-32 #25).
type AdtyNewOwnerInput struct {
	Username     string
	Password     string
	PasswordHash string `json:"-"`
	Email        string
	DisplayName  string
}

// AdtySitePreset 是开站时预设的单站 d、等级和元数据（管理员直接开），空就用全局。
type AdtySitePreset struct {
	MaxMarkup              *decimal.Decimal // Deprecated: owners control retail pricing.
	CostFactor             *decimal.Decimal
	TierCode               string
	TierMode               string
	ContactInfo            string
	AgreementVer           string
	InviteCodeId           int
	OperatorId             int
	ExplicitRoot           string // 管理员开站可以指定根域名，空就用 root_domains 的第一个
	InitialStatus          string // 空则按开站方式决定
	IdempotencyKey         string
	NewOwner               *AdtyNewOwnerInput
	PartnerLeadID          int64
	PartnerLeadReviewNote  string
	ClearSubdomain         bool
	SkipReferrer           bool
	InitialMarginUSD       *decimal.Decimal
	MarginReason           string
	ReferrerSiteId         int
	ReferrerCode           string
	ReferrerRate           *decimal.Decimal
	DesiredSiteName        string
	ApproveLeadCredentials bool
}

func resellerSetting() *adty_setting.ResellerSetting { return adty_setting.GetResellerSetting() }

var adtyDefaultAPILabel = regexp.MustCompile(`^api-s[1-9][0-9]*(-[1-9][0-9]*)?$`)

// AdtyNormalizeSubdomain 去空白转小写后按 DNS 标签规则、保留名校验。
// xn-- 是 punycode，不能当站名。CNAME 目标和回源主机名在根域名下的那一段也自动保留。
func AdtyNormalizeSubdomain(raw string) (string, error) {
	label := strings.ToLower(strings.TrimSpace(raw))
	if !adty_setting.ResellerLabelPattern.MatchString(label) || strings.HasPrefix(label, "xn--") {
		return "", ErrAdtySiteSubdomainBad
	}
	cfg := resellerSetting()
	if adtyDefaultAPILabel.MatchString(label) || slices.Contains(cfg.ReservedSubdomains, label) || slices.Contains(adtyInfrastructureLabels(cfg), label) {
		return "", ErrAdtySiteSubdomainUsed
	}
	return label, nil
}

// adtyInfrastructureLabels 取出 cname_target、fallback_origin、境内目标和 ACME 别名后缀紧挨根域名的那一段标签。
func adtyInfrastructureLabels(cfg *adty_setting.ResellerSetting) []string {
	if cfg == nil {
		return nil
	}
	labels := make([]string, 0, 4)
	for _, host := range []string{cfg.CnameTarget, cfg.FallbackOrigin, cfg.DomainMainlandTarget, cfg.EdgeACMEAliasSuffix} {
		if label := adtyLabelUnderRoot(host, cfg.RootDomains); label != "" {
			labels = append(labels, label)
		}
	}
	return labels
}

func adtyLabelUnderRoot(host string, roots []string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return ""
	}
	for _, root := range roots {
		root = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(root)), ".")
		if root == "" || !strings.HasSuffix(host, "."+root) {
			continue
		}
		prefix := strings.TrimSuffix(host, "."+root)
		parts := strings.Split(prefix, ".")
		label := parts[len(parts)-1]
		if adty_setting.ResellerLabelPattern.MatchString(label) {
			return label
		}
	}
	return ""
}

// AdtySiteTermsStatus 说明登录后要不要重新勾选。站长无需签署开站协议；分站客户条款已退役。
func AdtySiteTermsStatus(userId int) (required bool, version string) {
	req, ver, err := AdtySiteTermsStatusWithError(userId)
	if err != nil {
		return true, ver
	}
	return req, ver
}

// AdtySiteTermsStatusWithError always returns required=false after R-32 (#9)
// cancelled subsite agreements and subsite customer terms.
func AdtySiteTermsStatusWithError(userId int) (required bool, version string, err error) {
	return false, "", nil
}

// validateSitePreset checks an optional per-site supply discount override.
func validateSitePreset(costFactor *decimal.Decimal) error {
	if costFactor != nil {
		if !costFactor.IsPositive() || costFactor.GreaterThanOrEqual(decimal.New(1, 4)) || !costFactor.Equal(costFactor.Truncate(6)) {
			return common.NewMessage("The cost factor must be greater than 0")
		}
	}
	return nil
}

func recordSiteCompatibilityAuditTx(tx *gorm.DB, siteId int, action string, operatorId int, oldValue, newValue any, reason string) error {
	reason = model.RedactAuditText(truncateText(reason, 1000))
	_, err := model.RecordAdtySiteAuditTx(tx, model.AdtySiteAudit{
		SiteId: siteId, Action: action, OperatorId: operatorId,
		OldValue: model.RedactAuditJSON(oldValue), NewValue: model.RedactAuditJSON(newValue), Reason: reason,
	})
	return err
}

func recordSiteAuditWithIntentTx(tx *gorm.DB, siteId int, action string, operatorId int, oldValue, newValue any, reason string, clientIP ...string) (*model.AuditLog, error) {
	reason = truncateText(reason, 1000)
	officialAction := action
	if !strings.Contains(action, ".") {
		officialAction = "adty.site." + action
	}
	// Persist ONE unified official AuditIntent carrying site_audit_action so both
	// global official audit logs and site-admin/staff audit views read from audit_logs.
	return appendAdtyOfficialAuditWithOpParamsAndIPTx(tx, operatorId, siteId, "site", strconv.Itoa(siteId), officialAction, reason, "", firstAdtyAuditIP(clientIP...),
		map[string]any{"site_audit_action": action}, oldValue, newValue, model.AuditResultSuccess)
}

func ValidateAdtyAdminSiteRequest(owner *AdtyNewOwnerInput, subdomain, tierMode, key string, cost, rate *decimal.Decimal) error {
	if !validAdtyNewOwnerUsername(strings.TrimSpace(owner.Username)) {
		return common.NewMessage("Owner username must be 3 to 20 characters and cannot contain @")
	}
	if err := common.ValidateNewAccountPassword(owner.Password); err != nil {
		return err
	}
	if email := model.NormalizeEmail(owner.Email); email != "" && (len(email) > 50 || common.Validate.Var(email, "email,max=50") != nil) {
		return common.NewMessage("Invalid email address")
	}
	if strings.TrimSpace(subdomain) != "" {
		if _, err := AdtyNormalizeSubdomain(subdomain); err != nil {
			return err
		}
	}
	if len(key) > 64 {
		return common.NewMessage("Idempotency-Key is too long (maximum 64 characters)")
	}
	switch strings.ToLower(strings.TrimSpace(tierMode)) {
	case "", AdtySiteTierModeAuto, AdtySiteTierModeManual:
	default:
		return ErrAdtySiteTierMode
	}
	if err := validateSitePreset(cost); err != nil {
		return err
	}
	if rate != nil {
		return validateAdtyPartnerRate(*rate)
	}
	return nil
}

func OpenAdtySiteWithAudit(userId int, subdomain, openedBy string, preset AdtySitePreset, clientIP ...string) (*model.AdtySite, string, bool, error) {
	if openedBy != model.AdtySiteOpenedByAdmin || preset.InviteCodeId > 0 {
		return nil, "", false, ErrAdtySiteSelfServeRetired
	}
	if userId != 0 || preset.NewOwner == nil {
		return nil, "", false, common.NewMessage("Designating an existing user as site owner is disabled; provide owner_username and owner_password to create a dedicated owner account.")
	}
	cfg := resellerSetting()
	if !cfg.Ready() {
		return nil, "", false, ErrAdtySiteDisabled
	}
	idemKey := strings.TrimSpace(preset.IdempotencyKey)
	if len(idemKey) > 64 {
		return nil, "", false, common.NewMessage("Idempotency-Key is too long (maximum 64 characters)")
	}
	tierCode := strings.TrimSpace(preset.TierCode)
	tierMode := strings.ToLower(strings.TrimSpace(preset.TierMode))
	if tierCode != "" {
		if tierMode == "" {
			tierMode = AdtySiteTierModeAuto
		}
		if tierMode != AdtySiteTierModeAuto && tierMode != AdtySiteTierModeManual {
			return nil, "", false, ErrAdtySiteTierMode
		}
	} else if tierMode != "" && tierMode != AdtySiteTierModeAuto && tierMode != AdtySiteTierModeManual {
		return nil, "", false, ErrAdtySiteTierMode
	}
	rawSubdomain := strings.ToLower(strings.TrimSpace(subdomain))
	if err := validateSitePreset(preset.CostFactor); err != nil {
		return nil, "", false, err
	}
	if preset.ReferrerRate != nil {
		if err := validateAdtyPartnerRate(*preset.ReferrerRate); err != nil {
			return nil, "", false, err
		}
	}
	if preset.ClearSubdomain && rawSubdomain != "" {
		return nil, "", false, common.NewMessage("Invalid parameters")
	}
	initialMarginStr := ""
	if preset.InitialMarginUSD != nil {
		if preset.InitialMarginUSD.IsNegative() {
			return nil, "", false, common.NewMessage("Initial margin cannot be negative")
		}
		if preset.InitialMarginUSD.IsPositive() {
			if !validAdtySiteWalletAmount(*preset.InitialMarginUSD) {
				return nil, "", false, common.NewMessage("Invalid parameters")
			}
			initialMarginStr = preset.InitialMarginUSD.String()
		}
	}
	marginReasonNorm := strings.TrimSpace(preset.MarginReason)
	if utf8.RuneCountInString(marginReasonNorm) > 200 {
		marginReasonNorm = string([]rune(marginReasonNorm)[:200])
	}
	reviewNoteNorm := truncateText(strings.TrimSpace(preset.PartnerLeadReviewNote), 1000)
	root := strings.ToLower(strings.TrimSpace(preset.ExplicitRoot))
	if root == "" {
		root = cfg.RootDomains[0]
		if cfg.DomainAutomationEnabled {
			root = cfg.AliyunDomain
		}
	} else if !slices.Contains(cfg.RootDomains, root) && !(cfg.DomainAutomationEnabled && root == cfg.AliyunDomain) {
		return nil, "", false, common.NewMessage("Invalid root domain {{domain}}", map[string]any{"domain": root})
	}
	if cfg.DomainAutomationEnabled && root != cfg.AliyunDomain {
		return nil, "", false, common.NewMessage("Site root is outside the managed DNS domain")
	}
	costStr := ""
	if preset.CostFactor != nil {
		costStr = preset.CostFactor.String()
	}
	refRateStr := ""
	if preset.ReferrerRate != nil {
		refRateStr = preset.ReferrerRate.String()
	}
	refCodeNorm := strings.ToUpper(strings.TrimSpace(preset.ReferrerCode))
	contact := truncateText(strings.TrimSpace(preset.ContactInfo), 500)
	desiredSiteName := adtyPlainText(preset.DesiredSiteName, false)
	if utf8.RuneCountInString(desiredSiteName) > adtyBrandNameMax {
		desiredSiteName = string([]rune(desiredSiteName)[:adtyBrandNameMax])
	}
	var newOwnerUsername, newOwnerPassHash, newOwnerEmail, newOwnerDisplayName string
	if preset.NewOwner != nil {
		newOwnerUsername = strings.TrimSpace(preset.NewOwner.Username)
		if !validAdtyNewOwnerUsername(newOwnerUsername) {
			return nil, "", false, common.NewMessage("Owner username must be 3 to 20 characters and cannot contain @")
		}
		if preHashed := strings.TrimSpace(preset.NewOwner.PasswordHash); preHashed != "" {
			newOwnerPassHash = preHashed
		} else if preset.NewOwner.Password != "" || preset.PartnerLeadID == 0 || idemKey == "" {
			if err := common.ValidateNewAccountPassword(preset.NewOwner.Password); err != nil {
				return nil, "", false, err
			}
			hashed, hashErr := common.HashAccountPassword(preset.NewOwner.Password)
			if hashErr != nil {
				return nil, "", false, hashErr
			}
			newOwnerPassHash = hashed
		}
		newOwnerEmail = model.NormalizeEmail(preset.NewOwner.Email)
		if newOwnerEmail != "" {
			if len(newOwnerEmail) > 50 || common.Validate.Var(newOwnerEmail, "email,max=50") != nil {
				return nil, "", false, common.NewMessage("Invalid email address")
			}
		}
		newOwnerDisplayName = truncateText(strings.TrimSpace(preset.NewOwner.DisplayName), 20)
		if newOwnerDisplayName == "" {
			newOwnerDisplayName = newOwnerUsername
		}
	}
	var openKeyDigest *string
	openFingerprint := ""
	if idemKey != "" {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", preset.OperatorId, idemKey))))
		openKeyDigest = &digest
		openFingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%d|%d|%s|%s|%s|%s|%s|%s|%t|%t",
			userId, newOwnerUsername, newOwnerEmail, newOwnerDisplayName, rawSubdomain, root, costStr, tierCode, tierMode, contact,
			preset.PartnerLeadID, preset.ReferrerSiteId, refCodeNorm, refRateStr, desiredSiteName,
			initialMarginStr, marginReasonNorm, reviewNoteNorm, preset.ClearSubdomain, preset.SkipReferrer))))
	}
	label := rawSubdomain
	if label == "" {
		allocated := false
		for range 20 {
			n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 48))
			if err != nil {
				return nil, "", false, err
			}
			candidate := "s" + n.Text(36)
			if _, err := AdtyNormalizeSubdomain(candidate); err != nil || IsAdtyChatHost(candidate+"."+root) {
				continue
			}
			var count int64
			if err := model.DB.Model(&model.AdtySite{}).Where("subdomain = ?", candidate).Count(&count).Error; err != nil {
				return nil, "", false, err
			}
			if count == 0 {
				label = candidate
				allocated = true
				break
			}
		}
		if !allocated {
			return nil, "", false, ErrAdtySiteSubdomainUsed
		}
	}
	var err error
	label, err = AdtyNormalizeSubdomain(label)
	if err != nil {
		return nil, "", false, err
	}
	// P1-06: Newly opened sites are always active; never honor caller-supplied InitialStatus.
	status := model.AdtySiteStatusActive
	now := time.Now().Unix()
	site := &model.AdtySite{
		OwnerUserId: 0, Subdomain: label, RootDomain: root, Status: status,
		CostFactor: preset.CostFactor, ContactInfo: contact,
		OpenedBy: openedBy, OpenKey: openKeyDigest, OpenFingerprint: openFingerprint,
		AgreementVer: strings.TrimSpace(preset.AgreementVer),
	}
	if desiredSiteName != "" {
		brandJSON, brandErr := common.Marshal(map[string]string{"name": desiredSiteName})
		if brandErr != nil {
			return nil, "", false, brandErr
		}
		site.Brand = string(brandJSON)
	}
	if site.AgreementVer != "" {
		site.AgreementAt = now
	}
	replayed := false
	var auditEvent *model.AuditLog
	var marginAudits []model.AuditLog
	errRetryRefLock := errors.New("retry referrer site lock")
	hintedRefID := 0
	hasRefHint := false
	for attempt := range 2 {
		replayed = false
		auditEvent = nil
		marginAudits = nil
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			marginAudits = nil
			// Level definitions precede referrer sites and users in the lock DAG.
			// Choose from this committed snapshot for the entire opening transaction.
			lockedTiers, tierErr := model.LockReadyAdtySiteTiersForShareTx(tx)
			if tierErr != nil {
				return tierErr
			}
			selectedTier := lowestEnabledAdtySiteTier(lockedTiers)
			if tierCode != "" {
				selectedTier = nil
				for i := range lockedTiers {
					if lockedTiers[i].Code == tierCode {
						selectedTier = &lockedTiers[i]
						break
					}
				}
				if selectedTier == nil {
					var invalid model.AdtySiteTier
					if err := tx.Where("code=? AND enabled=?", tierCode, true).First(&invalid).Error; err != nil {
						if errors.Is(err, gorm.ErrRecordNotFound) {
							tierErr = ErrAdtySiteTierNotFound
						} else {
							return err
						}
					} else {
						tierErr = ErrAdtySiteTierInvalid
					}
				}
			}
			// P1-02: Resolve and FOR UPDATE lock the target referrer site BEFORE locking
			// any User rows so canonical lock order (AdtySite -> User) is strictly preserved
			// and concurrent referrer close/hard-delete cannot race into a ghost referral link.
			candidateRefID := 0
			if hasRefHint {
				candidateRefID = hintedRefID
			} else if refCodeNorm != "" {
				var peekRef model.AdtySite
				peekRes := tx.Select("id").Where("partner_code = ?", refCodeNorm).Limit(1).Find(&peekRef)
				if peekRes.Error != nil {
					return peekRes.Error
				}
				if peekRes.RowsAffected == 0 {
					peekRes = tx.Select("id").Where("UPPER(partner_code) = ?", refCodeNorm).Limit(1).Find(&peekRef)
					if peekRes.Error != nil {
						return peekRes.Error
					}
				}
				if peekRes.RowsAffected > 0 {
					candidateRefID = peekRef.Id
				} else if preset.ReferrerSiteId > 0 {
					candidateRefID = preset.ReferrerSiteId
				}
			} else if preset.ReferrerSiteId > 0 {
				candidateRefID = preset.ReferrerSiteId
			} else if !preset.SkipReferrer && preset.PartnerLeadID > 0 {
				var leadPeek struct {
					ReferrerSiteId int
					ReferralCode   string
				}
				peekRes := tx.Model(&model.AdtyPartnerLead{}).
					Select("referrer_site_id, referral_code").
					Where("id = ?", preset.PartnerLeadID).
					Limit(1).Find(&leadPeek)
				if peekRes.Error != nil {
					return peekRes.Error
				}
				if peekRes.RowsAffected > 0 {
					if leadPeek.ReferrerSiteId > 0 {
						candidateRefID = leadPeek.ReferrerSiteId
					} else if leadCode := strings.ToUpper(strings.TrimSpace(leadPeek.ReferralCode)); leadCode != "" {
						var peekRef model.AdtySite
						refRes := tx.Select("id").Where("partner_code = ?", leadCode).Limit(1).Find(&peekRef)
						if refRes.Error != nil {
							return refRes.Error
						}
						if refRes.RowsAffected == 0 {
							refRes = tx.Select("id").Where("UPPER(partner_code) = ?", leadCode).Limit(1).Find(&peekRef)
							if refRes.Error != nil {
								return refRes.Error
							}
						}
						if refRes.RowsAffected > 0 {
							candidateRefID = peekRef.Id
						}
					}
				}
			}
			var lockedRefSite *model.AdtySite
			if candidateRefID > 0 {
				var refRow model.AdtySite
				refRes := model.AdtyLockForUpdate(tx).Where("id = ?", candidateRefID).Limit(1).Find(&refRow)
				if refRes.Error != nil {
					return refRes.Error
				}
				if refRes.RowsAffected > 0 {
					cp := refRow
					lockedRefSite = &cp
				}
			}

			// P1-06: Lock OperatorId before checking open_key and BEFORE creating ownerUser
			// so concurrent idempotent replays serialize without ever committing an orphan user.
			var lockedUsers []model.User
			if openKeyDigest != nil && preset.OperatorId > 0 {
				var op model.User
				if err := model.AdtyLockForUpdate(tx).Select("id").Where("id = ?", preset.OperatorId).Limit(1).Find(&op).Error; err != nil {
					return err
				}
			}
			if openKeyDigest != nil {
				var existing model.AdtySite
				lookup := tx.Where("open_key = ?", *openKeyDigest).Limit(1).Find(&existing)
				if lookup.Error != nil {
					return lookup.Error
				}
				if lookup.RowsAffected > 0 {
					if existing.OpenFingerprint != openFingerprint {
						return model.ErrAdtyIdempotencyConflict
					}
					site = &existing
					replayed = true
					return nil
				}
			}
			if tierErr != nil {
				return tierErr
			}
			if selectedTier == nil {
				return common.NewMessage("Configure at least one enabled site level with a supply discount before opening a site")
			}
			var partnerLead *model.AdtyPartnerLead
			if preset.PartnerLeadID > 0 {
				var lead model.AdtyPartnerLead
				if err := model.AdtyLockForUpdate(tx).Where("id = ?", preset.PartnerLeadID).First(&lead).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return ErrAdtyPartnerLeadNotFound
					}
					return err
				}
				if lead.Status != model.AdtyPartnerLeadStatusPending {
					return common.NewMessage("Partner lead has already been processed")
				}
				// P1-01: Prevent manual site creation from bypassing one-click approval for leads
				// that carry self-serve applicant credentials.
				if strings.TrimSpace(lead.OwnerUsername) != "" && !preset.ApproveLeadCredentials {
					return common.NewMessage("This partner lead has self-serve owner credentials; approve it via the one-click partner lead approval endpoint instead")
				}
				if newOwnerPassHash == "" {
					if storedHash := strings.TrimSpace(lead.OwnerPasswordHash); storedHash != "" {
						newOwnerPassHash = storedHash
					} else {
						return common.NewMessage("This lead has no owner account credentials; open the site manually instead")
					}
				}
				partnerLead = &lead
			}
			if newOwnerPassHash == "" {
				return common.NewMessage("Invalid parameters")
			}

			// Verify locked referrer site (retrying once if target changed between peek and lock).
			resolvedReferrerID := 0
			if refCodeNorm != "" {
				matchedLocked := lockedRefSite != nil && lockedRefSite.PartnerCode != nil &&
					strings.EqualFold(strings.TrimSpace(*lockedRefSite.PartnerCode), refCodeNorm)
				if !matchedLocked {
					foundRef, refErr := validateActivePartnerCodeTx(tx, refCodeNorm)
					if refErr != nil {
						return refErr
					}
					if preset.ReferrerSiteId > 0 && preset.ReferrerSiteId != foundRef.Id {
						return common.NewMessage("Referrer site ID and partner code do not match")
					}
					if attempt == 0 {
						hintedRefID = foundRef.Id
						hasRefHint = true
						return errRetryRefLock
					}
					return ErrAdtyPartnerCodeInvalid
				}
				if preset.ReferrerSiteId > 0 && preset.ReferrerSiteId != lockedRefSite.Id {
					return common.NewMessage("Referrer site ID and partner code do not match")
				}
				if lockedRefSite.Status != model.AdtySiteStatusActive {
					return ErrAdtyPartnerCodeInvalid
				}
				resolvedReferrerID = lockedRefSite.Id
			} else {
				resolvedReferrerID = preset.ReferrerSiteId
				leadRefCode := ""
				if !preset.SkipReferrer && resolvedReferrerID == 0 && partnerLead != nil {
					if partnerLead.ReferrerSiteId > 0 {
						resolvedReferrerID = partnerLead.ReferrerSiteId
					} else if lc := strings.ToUpper(strings.TrimSpace(partnerLead.ReferralCode)); lc != "" {
						leadRefCode = lc
					}
				}
				if leadRefCode != "" {
					matchedLocked := lockedRefSite != nil && lockedRefSite.PartnerCode != nil &&
						strings.EqualFold(strings.TrimSpace(*lockedRefSite.PartnerCode), leadRefCode)
					if !matchedLocked {
						foundRef, refErr := validateActivePartnerCodeTx(tx, leadRefCode)
						if refErr != nil {
							return refErr
						}
						if attempt == 0 {
							hintedRefID = foundRef.Id
							hasRefHint = true
							return errRetryRefLock
						}
						return ErrAdtyPartnerCodeInvalid
					}
					if lockedRefSite.Status != model.AdtySiteStatusActive {
						return common.NewMessage("Referrer site must be active")
					}
					resolvedReferrerID = lockedRefSite.Id
				} else if resolvedReferrerID > 0 {
					if lockedRefSite == nil || lockedRefSite.Id != resolvedReferrerID {
						if candidateRefID != resolvedReferrerID && attempt == 0 {
							hintedRefID = resolvedReferrerID
							hasRefHint = true
							return errRetryRefLock
						}
						return common.NewMessage("Referrer site not found")
					}
					if lockedRefSite.Status != model.AdtySiteStatusActive {
						return common.NewMessage("Referrer site must be active")
					}
				}
			}
			// Match model.User.Insert advisory lock order: normalized email lock before username lock.
			if newOwnerEmail != "" {
				if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
					if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", model.SiteEmailCodeKey(newOwnerEmail, 0)).Error; err != nil {
						return err
					}
				}
				var existingEmail int64
				if err := tx.Unscoped().Model(&model.User{}).Where("LOWER(email) = ? AND site_id = 0", newOwnerEmail).Count(&existingEmail).Error; err != nil {
					return err
				}
				if existingEmail > 0 {
					return common.NewMessage("Email is already registered")
				}
			}
			if err := model.EnsureUsernameAvailableWithTx(tx, newOwnerUsername, 0); err != nil {
				if errors.Is(err, model.ErrUsernameAlreadyTaken) {
					return common.NewMessage("Username is already taken")
				}
				return err
			}
			ownerUser := model.User{
				Username:    newOwnerUsername,
				Password:    newOwnerPassHash,
				DisplayName: newOwnerDisplayName,
				Email:       newOwnerEmail,
				Role:        common.RoleCommonUser,
				Status:      common.UserStatusEnabled,
				Group:       "",
				SiteId:      0,
				Quota:       0,
				AuthVersion: 1,
			}
			if err := tx.Create(&ownerUser).Error; err != nil {
				return translateSiteOwnerUniqueViolation(err)
			}
			userId = ownerUser.Id
			site.OwnerUserId = userId
			// New user id > OperatorId, so locking the new user preserves id ASC order.
			if err := model.AdtyLockForUpdate(tx).Select("id", "site_id", "staff_site_id", "status").Where("id = ?", userId).Order("id ASC").Find(&lockedUsers).Error; err != nil {
				return err
			}
			var targetUser *model.User
			for i := range lockedUsers {
				if lockedUsers[i].Id == userId {
					targetUser = &lockedUsers[i]
					break
				}
			}
			if targetUser == nil || targetUser.Status != common.UserStatusEnabled {
				return common.NewMessage("User not found")
			}
			if targetUser.StaffSiteId != 0 {
				return common.NewMessage("Site staff accounts cannot own a site")
			}
			if targetUser.SiteId > 0 {
				return ErrAdtySiteCustomer
			}
			hasTeamMemberTable, err := model.AdtyTableExists(tx, &model.AdtyTeamMember{})
			if err != nil {
				return err
			}
			if hasTeamMemberTable {
				var empCount int64
				if err := tx.Model(&model.AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ?", userId, true).Count(&empCount).Error; err != nil {
					return err
				}
				if empCount > 0 {
					return common.NewMessage("Independent team employee accounts cannot own a site")
				}
			}
			var owned int64
			if err := tx.Model(&model.AdtySite{}).Where("owner_user_id = ? AND status <> ?", userId, model.AdtySiteStatusClosed).Count(&owned).Error; err != nil {
				return err
			}
			if owned > 0 {
				return ErrAdtySiteAlreadyOwner
			}
			// R5-27: Mark affiliate as site owner only after idempotency replay and
			// owner eligibility checks pass, while still holding the lockedUsers lock
			// to preserve canonical User -> ReferralAffiliate lock order (R4-09).
			if status == model.AdtySiteStatusActive {
				if err := markAffiliateSiteOwnerTx(tx, userId, now); err != nil {
					return err
				}
			}
			effectiveTierMode := tierMode
			if effectiveTierMode == "" {
				effectiveTierMode = AdtySiteTierModeAuto
			}
			if tierCode != "" && effectiveTierMode == AdtySiteTierModeAuto {
				initMargin := decimal.Zero
				if preset.InitialMarginUSD != nil && preset.InitialMarginUSD.IsPositive() {
					initMargin = *preset.InitialMarginUSD
				}
				initialStats := AdtySiteTierStats{
					MarginBalanceUSD: initMargin,
					PrincipalUSD:     decimal.Zero,
				}
				if !initialStats.Meets(*selectedTier) {
					return common.NewMessage("Auto mode requires the site to meet the selected level's deposit and principal requirements; use manual mode to pin an unearned level")
				}
			}
			site.TierCode = selectedTier.Code
			site.TierMode = effectiveTierMode
			site.TierCostFactor = selectedTier.CostFactor
			site.TierUpdatedAt = now
			var taken int64
			if err := tx.Model(&model.AdtySite{}).Where("subdomain = ?", label).Count(&taken).Error; err != nil {
				return err
			}
			if taken > 0 {
				return ErrAdtySiteSubdomainUsed
			}
			partnerCode, err := model.AllocateAdtySitePartnerCodeTx(tx)
			if err != nil {
				return err
			}
			site.PartnerCode = &partnerCode

			if resolvedReferrerID > 0 {
				site.ReferrerSiteId = resolvedReferrerID
				if preset.ReferrerRate != nil {
					rate := *preset.ReferrerRate
					site.ReferrerRate = &rate
				} else {
					// GAP-P1-07: Keep referrer_rate NULL unless explicitly overridden so the
					// site dynamically inherits the live global default partner rate.
					site.ReferrerRate = nil
				}
				site.ReferrerBoundAt = now
			}
			if err := tx.Create(site).Error; err != nil {
				return translateSiteCreateUniqueViolation(err)
			}
			if partnerLead != nil {
				leadUpdates := map[string]any{
					"review_mail_pending": preset.ApproveLeadCredentials && strings.TrimSpace(partnerLead.OwnerEmail) != "",
					"status":              model.AdtyPartnerLeadStatusApproved,
					"opened_site_id":      site.Id,
					"reviewed_by":         preset.OperatorId,
					"reviewed_at":         now,
					"review_note":         reviewNoteNorm,
					"owner_password_hash": "",
				}
				if err := tx.Model(&model.AdtyPartnerLead{}).
					Where("id = ? AND status = ?", partnerLead.Id, model.AdtyPartnerLeadStatusPending).
					Updates(leadUpdates).Error; err != nil {
					return err
				}
			}
			if err := adtyAllocatePlatformDomainsTx(tx, site); err != nil {
				return err
			}
			if err := ensureAdtySiteWalletsTx(tx, site.Id); err != nil {
				return err
			}
			if selectedTier != nil {
				if err := tx.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
					Update("required_balance", selectedTier.DepositUSD).Error; err != nil {
					return err
				}
			}
			if preset.InitialMarginUSD != nil && preset.InitialMarginUSD.IsPositive() {
				effectiveMarginReason := marginReasonNorm
				if effectiveMarginReason == "" {
					if preset.PartnerLeadID > 0 {
						effectiveMarginReason = fmt.Sprintf("Initial margin on partner lead #%d approval", preset.PartnerLeadID)
					} else {
						effectiveMarginReason = "Initial margin on site creation"
					}
				}
				marginKey := fmt.Sprintf("site-open-%d", site.Id)
				if preset.PartnerLeadID > 0 {
					marginKey = fmt.Sprintf("lead-approve-%d", preset.PartnerLeadID)
				}
				_, marginAudit, _, marginErr := creditAdtySiteMarginByRootInternalTx(
					tx,
					site,
					preset.OperatorId,
					*preset.InitialMarginUSD,
					effectiveMarginReason,
					marginKey,
					func(ev model.AuditLog) {
						marginAudits = append(marginAudits, ev)
					},
					func(innerTx *gorm.DB) error {
						_, _, refreshErr := refreshAdtySiteAutoTierTx(innerTx, site, lockedTiers, now)
						return refreshErr
					},
					clientIP...,
				)
				if marginErr != nil {
					return marginErr
				}
				if marginAudit != nil {
					marginAudits = append(marginAudits, *marginAudit)
				}
			}
			var auditErr error
			auditNew := map[string]any{
				"opened_by": openedBy, "status": status, "subdomain": label, "root_domain": root,
				"cost_factor": site.CostFactor, "tier_code": site.TierCode, "tier_mode": site.TierMode,
				"invite_code_id": preset.InviteCodeId, "partner_lead_id": preset.PartnerLeadID,
				"referrer_site_id": site.ReferrerSiteId, "referrer_rate": site.ReferrerRate,
			}
			if preset.ClearSubdomain {
				auditNew["clear_subdomain"] = true
			}
			if preset.SkipReferrer {
				auditNew["skip_referrer"] = true
			}
			if initialMarginStr != "" {
				auditNew["initial_margin_usd"] = initialMarginStr
			}
			auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "open", preset.OperatorId, nil, auditNew, reviewNoteNorm, clientIP...)
			return auditErr
		})
		if !errors.Is(err, errRetryRefLock) {
			break
		}
	}
	if err != nil {
		return nil, "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if len(marginAudits) > 0 {
		DeliverAdtyCommittedAudits(marginAudits)
	}
	if !replayed {
		InvalidateAdtySiteCache()
		if site.OwnerUserId > 0 {
			InvalidateAdtySiteOwnerCache(site.OwnerUserId)
		}
	}
	return site, eventID, replayed, nil
}

func translateSiteOwnerUniqueViolation(err error) error {
	if !model.IsAdtyUniqueViolation(err) {
		return err
	}
	constraint := ""
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		constraint = strings.ToLower(pgErr.ConstraintName)
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(constraint, "email") || strings.Contains(lower, "ux_users_site_normalized_email") ||
		(strings.Contains(lower, "users.site_id") && strings.Contains(lower, "email")) {
		return common.NewMessage("Email is already registered")
	}
	return common.NewMessage("Username is already taken")
}

func translateSiteCreateUniqueViolation(err error) error {
	if !model.IsAdtyUniqueViolation(err) {
		return err
	}
	constraint := ""
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		constraint = strings.ToLower(pgErr.ConstraintName)
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(constraint, "open_key") || strings.Contains(lower, "open_key") {
		return model.ErrAdtyIdempotencyConflict
	}
	if strings.Contains(constraint, "partner_code") || strings.Contains(lower, "partner_code") {
		return common.NewMessage("Please try again later")
	}
	return ErrAdtySiteSubdomainUsed
}

// markAffiliateSiteOwnerTx 写 SiteOwnerSince（只在还是 0 时写，关站后重开不覆盖第一次的时间）。
// 还没有推广员行时补建，避免之后打开推广页建成 SiteOwnerSince 为 0 的行再拿邀请返佣。
func markAffiliateSiteOwnerTx(tx *gorm.DB, userId int, now int64) error {
	// Match existing owners too: a no-op conditional UPDATE can release their
	// lock under MySQL READ COMMITTED and allow referral restoration mid-open.
	result := tx.Model(&model.ReferralAffiliate{}).Where("site_id = 0 AND user_id = ?", userId).
		Update("site_owner_since", gorm.Expr("CASE WHEN site_owner_since = 0 THEN ? ELSE site_owner_since END", now))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var affiliates []model.ReferralAffiliate
	if err := model.AdtyLockForUpdate(tx).Where("site_id = 0 AND user_id = ?", userId).Limit(1).Find(&affiliates).Error; err != nil {
		return err
	}
	if len(affiliates) > 0 {
		return tx.Model(&model.ReferralAffiliate{}).Where("id = ? AND site_owner_since = 0", affiliates[0].Id).Update("site_owner_since", now).Error
	}
	code, err := newInviteCode()
	if err != nil {
		return err
	}
	affiliate := model.ReferralAffiliate{
		SiteId: 0, UserId: userId, InviteCode: code, Status: model.ReferralAffiliateStatusApproved, SourceType: "site",
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true, ApprovedAt: now, SiteOwnerSince: now,
	}
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "site_id"}, {Name: "user_id"}}, DoNothing: true}).Create(&affiliate).Error; err != nil {
		return err
	}
	// A referral-page request can create the row between our lookup and insert.
	// Lock the actual row before touching its account, preserving Affiliate→Account.
	if err := model.AdtyLockForUpdate(tx).Where("site_id = 0 AND user_id = ?", userId).First(&affiliate).Error; err != nil {
		return err
	}
	if err := tx.Model(&model.ReferralAffiliate{}).Where("id = ? AND site_owner_since = 0", affiliate.Id).Update("site_owner_since", now).Error; err != nil {
		return err
	}
	return model.CreateReferralCommissionAccountTx(tx, &model.ReferralCommissionAccount{
		AffiliateId: affiliate.Id, UserId: userId, SettlementCurrency: "USD",
	}, true)
}

func ReviewAdtySiteApplicationWithAudit(siteId, adminId int, approve bool, costFactor, _ *decimal.Decimal, note string) (*model.AdtySite, string, error) {
	if approve && !resellerSetting().Ready() {
		return nil, "", ErrAdtySiteDisabled
	}
	if approve {
		if err := validateSitePreset(costFactor); err != nil {
			return nil, "", err
		}
	}
	var site model.AdtySite
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.Status != model.AdtySiteStatusPending {
			return ErrAdtySiteStatus
		}
		updates := map[string]any{"review_note": truncateText(note, 1000)}
		action := "reject"
		if approve {
			if err := validateAdtyPlatformHostsTx(tx, &site); err != nil {
				return err
			}
			action = "approve"
			updates["status"] = model.AdtySiteStatusActive
			if costFactor != nil {
				updates["cost_factor"] = *costFactor
			}
			// Follow canonical User -> ReferralAffiliate lock order (R4-09).
			var owner model.User
			if err := model.AdtyLockForUpdate(tx).Select("id").Where("id = ?", site.OwnerUserId).First(&owner).Error; err != nil {
				return err
			}
			if err := markAffiliateSiteOwnerTx(tx, site.OwnerUserId, time.Now().Unix()); err != nil {
				return err
			}
		} else {
			// 驳回的申请直接关闭，子域名留着存档。站长可以换个子域名重新申请。
			updates["status"] = model.AdtySiteStatusClosed
			updates["closed_at"] = time.Now().Unix()
			updates["close_reason"] = "application rejected"
		}
		if err := tx.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, action, adminId, map[string]any{"status": site.Status}, updates, note)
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
	InvalidateAdtySiteCache()
	if site.OwnerUserId > 0 {
		InvalidateAdtySiteOwnerCache(site.OwnerUserId)
	}
	updated, err := GetAdtySite(siteId)
	return updated, eventID, err
}
