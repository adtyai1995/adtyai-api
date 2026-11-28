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

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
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
	ErrAdtySitePausedRepair     = common.NewMessage("Only leftover paused sites can be repaired this way")
)

// Outcomes for the Root-only leftover paused-site repair (DEC-019 / ISS-R2-0022).
// Pause is not an operating mode and is not reintroduced as a write path.
const (
	AdtyPausedRepairOutcomeActive = "active"
	AdtyPausedRepairOutcomeClose  = "close"
)

// AdtyNewOwnerInput creates a dedicated standalone pure-admin owner account
// atomically when opening a new reseller site (R-32 #25).
type AdtyNewOwnerInput struct {
	Username    string
	Password    string
	Email       string
	DisplayName string
}

// AdtySitePreset 是开站时预设的单站 d、等级和元数据（管理员直接开），空就用全局。
type AdtySitePreset struct {
	MaxMarkup      *decimal.Decimal // Deprecated: owners control retail pricing.
	CostFactor     *decimal.Decimal
	TierCode       string
	TierMode       string
	ContactInfo    string
	AgreementVer   string
	InviteCodeId   int
	OperatorId     int
	ExplicitRoot   string // 管理员开站可以指定根域名，空就用 root_domains 的第一个
	InitialStatus  string // 空则按开站方式决定
	IdempotencyKey string
	NewOwner       *AdtyNewOwnerInput
	PartnerLeadID  int64
	ReferrerSiteId int
	ReferrerCode   string
	ReferrerRate   *decimal.Decimal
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

// AcceptAdtySiteTerms rejects writes because subsite customer terms have been
// retired under R-32 (#9) / R5-26.
func AcceptAdtySiteTerms(userId int, version string) error {
	return ErrAdtySiteAgreement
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
	return tx.Create(&model.AdtySiteAudit{
		SiteId: siteId, Action: action, OperatorId: operatorId,
		OldValue: model.RedactAuditJSON(oldValue), NewValue: model.RedactAuditJSON(newValue), Reason: reason,
	}).Error
}

func recordSiteAuditWithIntentTx(tx *gorm.DB, siteId int, action string, operatorId int, oldValue, newValue any, reason string) (*model.AuditLog, error) {
	reason = truncateText(reason, 1000)
	if err := recordSiteCompatibilityAuditTx(tx, siteId, action, operatorId, oldValue, newValue, reason); err != nil {
		return nil, err
	}
	officialAction := action
	if !strings.Contains(action, ".") {
		officialAction = "adty.site." + action
	}
	// R6-037: Persist official audit atomically via AuditIntent inside tx instead of cross-pool LOG_DB write.
	return appendAdtyOfficialAuditTx(tx, operatorId, siteId, "site", strconv.Itoa(siteId), officialAction, reason, "", oldValue, newValue, model.AuditResultSuccess)
}

func OpenAdtySiteWithAudit(userId int, subdomain, openedBy string, preset AdtySitePreset) (*model.AdtySite, string, bool, error) {
	if openedBy != model.AdtySiteOpenedByAdmin || preset.InviteCodeId > 0 {
		return nil, "", false, ErrAdtySiteSelfServeRetired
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
	tierMode := strings.TrimSpace(preset.TierMode)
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
	var newOwnerUsername, newOwnerPassHash, newOwnerEmail, newOwnerDisplayName string
	if preset.NewOwner != nil {
		newOwnerUsername = strings.TrimSpace(preset.NewOwner.Username)
		if len(newOwnerUsername) < 3 || len(newOwnerUsername) > 20 || strings.Contains(newOwnerUsername, "@") || !model.ValidateUsernameNoControl(newOwnerUsername) {
			return nil, "", false, common.NewMessage("Owner username must be 3 to 20 characters and cannot contain @")
		}
		if err := common.Validate.StructPartial(&model.User{Username: newOwnerUsername}, "Username"); err != nil {
			return nil, "", false, common.NewMessage("Owner username must be 3 to 20 characters and cannot contain @")
		}
		if err := common.ValidateNewAccountPassword(preset.NewOwner.Password); err != nil {
			return nil, "", false, err
		}
		hashed, hashErr := common.HashAccountPassword(preset.NewOwner.Password)
		if hashErr != nil {
			return nil, "", false, hashErr
		}
		newOwnerPassHash = hashed
		newOwnerEmail = model.NormalizeEmail(preset.NewOwner.Email)
		if newOwnerEmail != "" {
			if err := common.Validate.Var(newOwnerEmail, "email"); err != nil {
				return nil, "", false, common.NewMessage("Invalid email address")
			}
		}
		newOwnerDisplayName = truncateText(strings.TrimSpace(preset.NewOwner.DisplayName), 40)
		if newOwnerDisplayName == "" {
			newOwnerDisplayName = newOwnerUsername
		}
	}
	var openKeyDigest *string
	openFingerprint := ""
	if idemKey != "" {
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", preset.OperatorId, idemKey))))
		openKeyDigest = &digest
		openFingerprint = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%d|%d|%s|%s",
			userId, newOwnerUsername, newOwnerEmail, newOwnerDisplayName, rawSubdomain, root, costStr, tierCode, tierMode, contact,
			preset.PartnerLeadID, preset.ReferrerSiteId, refCodeNorm, refRateStr))))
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
			if _, err := AdtyNormalizeSubdomain(candidate); err != nil {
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
	status := preset.InitialStatus
	if status == "" {
		status = model.AdtySiteStatusActive
	}
	now := time.Now().Unix()
	site := &model.AdtySite{
		OwnerUserId: userId, Subdomain: label, RootDomain: root, Status: status,
		CostFactor: preset.CostFactor, ContactInfo: contact,
		OpenedBy: openedBy, OpenKey: openKeyDigest, OpenFingerprint: openFingerprint,
		AgreementVer: strings.TrimSpace(preset.AgreementVer),
	}
	if site.AgreementVer != "" {
		site.AgreementAt = now
	}
	replayed := false
	var auditEvent *model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		// S05-P1-03: Preserve canonical User(id ASC) lock order.
		// When targeting an existing owner (preset.NewOwner == nil), pre-lock
		// both userId and preset.OperatorId together in ascending id order so we
		// never lock OperatorId first and then reverse-lock a smaller userId.
		// When creating a brand-new owner, locking OperatorId first is already
		// ascending because the newly inserted user receives a strictly larger id.
		var lockedUsers []model.User
		if preset.NewOwner == nil {
			lockIDs := adtySortedUniqueIDs(userId, preset.OperatorId)
			if len(lockIDs) > 0 {
				if err := model.AdtyLockForUpdate(tx).Select("id", "site_id", "staff_site_id", "status").Where("id IN ?", lockIDs).Order("id ASC").Find(&lockedUsers).Error; err != nil {
					return err
				}
			}
		} else if openKeyDigest != nil && preset.OperatorId > 0 {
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
		if preset.NewOwner != nil {
			if err := model.EnsureUsernameAvailableWithTx(tx, newOwnerUsername, 0); err != nil {
				if errors.Is(err, model.ErrUsernameAlreadyTaken) {
					return common.NewMessage("Username is already taken")
				}
				return err
			}
			if newOwnerEmail != "" {
				var existingEmail int64
				if err := tx.Unscoped().Model(&model.User{}).Where("LOWER(email) = ? AND site_id = 0", newOwnerEmail).Count(&existingEmail).Error; err != nil {
					return err
				}
				if existingEmail > 0 {
					return common.NewMessage("Email is already registered")
				}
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
				return err
			}
			userId = ownerUser.Id
			site.OwnerUserId = userId
			// New user id > OperatorId, so locking the new user preserves id ASC order.
			if err := model.AdtyLockForUpdate(tx).Select("id", "site_id", "staff_site_id", "status").Where("id = ?", userId).Order("id ASC").Find(&lockedUsers).Error; err != nil {
				return err
			}
		}
		if openKeyDigest != nil && preset.NewOwner != nil {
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
		var selectedTier *model.AdtySiteTier
		if tierCode != "" {
			selectedTier = &model.AdtySiteTier{}
			if err := tx.Where("code = ? AND enabled = ?", tierCode, true).First(selectedTier).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteTierNotFound
				}
				return err
			}
			if selectedTier.CostFactor == nil || !selectedTier.CostFactor.IsPositive() {
				return ErrAdtySiteTierInvalid
			}
		} else {
			var tierErr error
			selectedTier, tierErr = defaultAdtySiteTierTx(tx)
			if tierErr != nil {
				return tierErr
			}
			if selectedTier == nil {
				return common.NewMessage("Configure at least one enabled site level with a supply discount before opening a site")
			}
		}
		effectiveTierMode := tierMode
		if effectiveTierMode == "" {
			effectiveTierMode = AdtySiteTierModeAuto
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
			partnerLead = &lead
		}
		resolvedReferrerID := preset.ReferrerSiteId
		if refCodeNorm != "" {
			refSite, refErr := validateActivePartnerCodeTx(tx, refCodeNorm)
			if refErr != nil {
				return refErr
			}
			if resolvedReferrerID > 0 && resolvedReferrerID != refSite.Id {
				return common.NewMessage("Referrer site ID and partner code do not match")
			}
			resolvedReferrerID = refSite.Id
		} else if resolvedReferrerID == 0 && partnerLead != nil && partnerLead.ReferrerSiteId > 0 {
			resolvedReferrerID = partnerLead.ReferrerSiteId
		}
		if resolvedReferrerID > 0 && refCodeNorm == "" {
			var refSite model.AdtySite
			if err := tx.Select("id", "status").Where("id = ?", resolvedReferrerID).First(&refSite).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return common.NewMessage("Referrer site not found")
				}
				return err
			}
			if refSite.Status != model.AdtySiteStatusActive {
				return common.NewMessage("Referrer site must be active")
			}
		}
		if resolvedReferrerID > 0 {
			rate := adtyPartnerDefaultRatePercent()
			if preset.ReferrerRate != nil {
				rate = *preset.ReferrerRate
			}
			site.ReferrerSiteId = resolvedReferrerID
			site.ReferrerRate = &rate
			site.ReferrerBoundAt = now
		}
		if err := tx.Create(site).Error; err != nil {
			return err
		}
		if partnerLead != nil {
			if err := tx.Model(&model.AdtyPartnerLead{}).
				Where("id = ? AND status = ?", partnerLead.Id, model.AdtyPartnerLeadStatusPending).
				Updates(map[string]any{
					"status":         model.AdtyPartnerLeadStatusApproved,
					"opened_site_id": site.Id,
					"reviewed_by":    preset.OperatorId,
					"reviewed_at":    now,
				}).Error; err != nil {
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
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "open", preset.OperatorId, nil, map[string]any{
			"opened_by": openedBy, "status": status, "subdomain": label, "root_domain": root,
			"cost_factor": site.CostFactor, "tier_code": site.TierCode, "tier_mode": site.TierMode,
			"invite_code_id": preset.InviteCodeId, "partner_lead_id": preset.PartnerLeadID,
			"referrer_site_id": site.ReferrerSiteId, "referrer_rate": site.ReferrerRate,
		}, "")
		return auditErr
	})
	if err != nil {
		return nil, "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if !replayed {
		InvalidateAdtySiteCache()
	}
	return site, eventID, replayed, nil
}

// markAffiliateSiteOwnerTx 写 SiteOwnerSince（只在还是 0 时写，关站后重开不覆盖第一次的时间）。
// 还没有推广员行时补建，避免之后打开推广页建成 SiteOwnerSince 为 0 的行再拿邀请返佣。
func markAffiliateSiteOwnerTx(tx *gorm.DB, userId int, now int64) error {
	// Match existing owners too: a no-op conditional UPDATE can release their
	// lock under MySQL READ COMMITTED and allow referral restoration mid-open.
	result := tx.Model(&model.ReferralAffiliate{}).Where("user_id = ?", userId).
		Update("site_owner_since", gorm.Expr("CASE WHEN site_owner_since = 0 THEN ? ELSE site_owner_since END", now))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}
	var affiliates []model.ReferralAffiliate
	if err := model.AdtyLockForUpdate(tx).Where("user_id = ?", userId).Limit(1).Find(&affiliates).Error; err != nil {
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
		UserId: userId, InviteCode: code, Status: model.ReferralAffiliateStatusApproved, SourceType: "site",
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true, ApprovedAt: now, SiteOwnerSince: now,
	}
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}}, DoNothing: true}).Create(&affiliate).Error; err != nil {
		return err
	}
	// A referral-page request can create the row between our lookup and insert.
	// Lock the actual row before touching its account, preserving Affiliate→Account.
	if err := model.AdtyLockForUpdate(tx).Where("user_id = ?", userId).First(&affiliate).Error; err != nil {
		return err
	}
	if err := tx.Model(&model.ReferralAffiliate{}).Where("id = ? AND site_owner_since = 0", affiliate.Id).Update("site_owner_since", now).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.ReferralCommissionAccount{
		AffiliateId: affiliate.Id, UserId: userId, SettlementCurrency: "USD",
	}).Error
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
	updated, err := GetAdtySite(siteId)
	return updated, eventID, err
}
