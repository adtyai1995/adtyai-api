package service

import (
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
)

func adtyStripBrandControlChars(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

func adtyMatchesPlatformBaseSettings(h string) bool {
	if h == "" {
		return false
	}
	checkHost := func(rawURLOrHost string) bool {
		raw := strings.TrimSpace(rawURLOrHost)
		if raw == "" {
			return false
		}
		target := raw
		if strings.Contains(raw, "://") {
			if u, err := url.Parse(raw); err == nil {
				target = u.Hostname()
			}
		}
		target = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target)), ".")
		return target != "" && (h == target || strings.HasSuffix(h, "."+target))
	}
	if checkHost(system_setting.GetServerAddress()) || checkHost(adty_setting.GetSiteSetting().APIBaseURL) {
		return true
	}
	res := adty_setting.GetResellerSetting()
	if checkHost(res.EdgeMainSiteHost) || checkHost(res.FallbackOrigin) || checkHost(res.CnameTarget) || checkHost(res.DomainMainlandTarget) {
		return true
	}
	for _, root := range res.RootDomains {
		if checkHost(root) {
			return true
		}
	}
	for _, builtin := range []string{"adtyai.com", "adtyai-fz.top", "adtyaicf.top"} {
		if checkHost(builtin) {
			return true
		}
	}
	return false
}

// AdtyIsPlatformOrSiteDomainHost reports whether host belongs to the platform's
// own main/API/reseller infrastructure or any active site/custom domain using
// in-memory settings and the synchronized site snapshot (zero DB queries on
// anonymous read paths such as GET /api/home_page_content).
func AdtyIsPlatformOrSiteDomainHost(host string) bool {
	if strings.TrimSpace(host) == "" {
		return false
	}
	h, ok := AdtyCanonicalURLHost(host)
	if !ok {
		return true
	}
	if AdtyIsMainHost(h) || adtyMatchesPlatformBaseSettings(h) {
		return true
	}
	if model.DB == nil {
		return false
	}
	snap := loadAdtySiteSnapshot()
	return snap.apiOnly[h] || snap.byCustom[h] != nil || snap.byHost[h] != nil
}

// A writer may already hold the only connection. Check the persisted hosts on
// that handle, never through the public snapshot (which can reload on model.DB).
func validateAdtySiteLinkHostTx(tx *gorm.DB, host string, platformErr error) error {
	canonical, ok := AdtyCanonicalURLHost(host)
	if !ok {
		return platformErr
	}
	host = canonical
	if AdtyIsMainHost(host) || adtyMatchesPlatformBaseSettings(host) {
		return platformErr
	}
	if tx == nil || host == "" {
		return nil
	}
	// Historical bindings are reserved even when they no longer serve traffic.
	hasDomains, err := model.AdtyTableExists(tx, &model.AdtySiteDomain{})
	if err != nil {
		return err
	}
	var count int64
	if hasDomains {
		if err := tx.Model(&model.AdtySiteDomain{}).Where("LOWER(TRIM(hostname)) = ?", host).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return platformErr
		}
	}
	// Sites predating managed DNS need not have domain rows.
	label, root, ok := strings.Cut(host, ".")
	if !ok {
		return nil
	}
	hasSites, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil || !hasSites {
		return err
	}
	if err := tx.Model(&model.AdtySite{}).Where("LOWER(subdomain) = ? AND LOWER(root_domain) = ?", label, root).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return platformErr
	}
	if adtyDefaultAPILabel.MatchString(label) {
		apiOnly, err := AdtyIsApiOnlyHostTx(tx, host)
		if err != nil {
			return err
		}
		if apiOnly {
			return platformErr
		}
	}
	return nil
}

// 站点品牌配置与校验（由 adty_site_mail.go 归位）。

// AdtySiteBrand 是一个站点对外显示的品牌。主站返回平台的站名和地址。
type AdtySiteBrand struct {
	Name               string `json:"name"`
	LogoURL            string `json:"logo_url"`
	Title              string `json:"title"`
	FaviconURL         string `json:"favicon_url"`
	ThemeColor         string `json:"theme_color,omitempty"`
	Tagline            string `json:"tagline,omitempty"`
	Notice             string `json:"notice"`
	SupportContact     string `json:"support_contact"`
	ChatProvider       string `json:"chat_provider"`
	SalesmartlyProject string `json:"salesmartly_project"`
	TawkPropertyID     string `json:"tawk_property_id"`
	TawkWidgetID       string `json:"tawk_widget_id"`
	WalletNotice       string `json:"wallet_notice"`
	VoucherPurchaseURL string `json:"voucher_purchase_url"`
	DocsURL            string `json:"docs_url"`
	BaseURL            string `json:"base_url"`
}

// AdtySiteBrandInput 是站长提交的品牌字段（11.6 的 PUT /api/adty/site/self 用）。
type AdtySiteBrandInput struct {
	Name               string `json:"name"`
	LogoURL            string `json:"logo_url"`
	Title              string `json:"title"`
	FaviconURL         string `json:"favicon_url"`
	ThemeColor         string `json:"theme_color,omitempty"`
	Tagline            string `json:"tagline,omitempty"`
	Notice             string `json:"notice"`
	SupportContact     string `json:"support_contact"`
	ChatProvider       string `json:"chat_provider"`
	SalesmartlyProject string `json:"salesmartly_project"`
	TawkPropertyID     string `json:"tawk_property_id"`
	TawkWidgetID       string `json:"tawk_widget_id"`
	WalletNotice       string `json:"wallet_notice"`
	VoucherPurchaseURL string `json:"voucher_purchase_url"`
	DocsURL            string `json:"docs_url"`
}

// 品牌字段的字数上限（按字符数，不是字节）。
const (
	adtyBrandNameMax    = 40
	adtyBrandNoticeMax  = 500
	adtyBrandSupportMax = 200
	adtyTawkIDMax       = 64
	// AdtySiteAssetPrefix 是站长上传的 Logo 的地址前缀（文件在 /data/uploads/site-assets）。
	AdtySiteAssetPrefix = "/uploads/site-assets/"
)

var ErrAdtySiteBrandInvalid = common.NewMessage("Site name up to 40 characters, notice up to 500 and support contact up to 200; the logo must be an uploaded image")

var (
	adtyTawkIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ValidateAdtyTawkID validates a Tawk.to property or widget identifier.
// Empty values are allowed (disabling live chat); non-empty values must be
// plain safe token characters to prevent script URL injection.
func ValidateAdtyTawkID(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > adtyTawkIDMax || !adtyTawkIDRegex.MatchString(trimmed) {
		return common.NewMessage("Tawk.to ID must contain only letters, numbers, hyphens, or underscores")
	}
	return nil
}

// adtyPlainText 去掉控制字符和首尾空白；HTML 原样保留为文本，前端按纯文本渲染，进邮件时转义。
func adtyPlainText(value string, keepNewlines bool) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' && keepNewlines {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	return strings.TrimSpace(value)
}

// NormalizeAdtySiteBrand 校验并整理站长提交的品牌：只是模板字段，不接受 HTML 以外的格式，也不渲染 HTML。
func NormalizeAdtySiteBrand(input AdtySiteBrandInput) (AdtySiteBrandInput, error) {
	return normalizeAdtySiteBrandTx(model.DB, input)
}

func normalizeAdtySiteBrandTx(tx *gorm.DB, input AdtySiteBrandInput) (AdtySiteBrandInput, error) {
	out := AdtySiteBrandInput{
		Name:               adtyPlainText(input.Name, false),
		Tagline:            "",
		Notice:             adtyPlainText(input.Notice, true),
		SupportContact:     adtyPlainText(input.SupportContact, false),
		LogoURL:            strings.TrimSpace(input.LogoURL),
		Title:              adtyPlainText(input.Title, false),
		FaviconURL:         strings.TrimSpace(input.FaviconURL),
		ThemeColor:         "",
		ChatProvider:       input.ChatProvider,
		SalesmartlyProject: input.SalesmartlyProject,
		TawkPropertyID:     strings.TrimSpace(input.TawkPropertyID),
		TawkWidgetID:       strings.TrimSpace(input.TawkWidgetID),
		WalletNotice:       adtyPlainText(input.WalletNotice, true),
		VoucherPurchaseURL: strings.TrimSpace(input.VoucherPurchaseURL),
		DocsURL:            strings.TrimSpace(input.DocsURL),
	}
	if utf8.RuneCountInString(out.Title) > 80 {
		return out, common.NewMessage("Website title must be at most 80 characters")
	}
	if utf8.RuneCountInString(out.WalletNotice) > 2000 {
		return out, common.NewMessage("Wallet notice must be at most 2000 characters")
	}
	if out.VoucherPurchaseURL != "" {
		parsed, err := url.Parse(out.VoucherPurchaseURL)
		if err != nil || strings.ContainsAny(out.VoucherPurchaseURL, " \t\r\n") || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || len(out.VoucherPurchaseURL) > 500 {
			return out, common.NewMessage("Voucher purchase link must be a valid http:// or https:// URL")
		}
	}
	if out.DocsURL != "" {
		out.DocsURL = strings.TrimSpace(adtyStripBrandControlChars(out.DocsURL))
		parsed, err := url.Parse(out.DocsURL)
		canonicalHost, hostOK := "", false
		if err == nil && parsed != nil {
			canonicalHost, hostOK = AdtyCanonicalURLHost(parsed.Host)
		}
		if err != nil || strings.ContainsAny(out.DocsURL, " \t\r\n") || parsed.Scheme != "https" || !hostOK || len(out.DocsURL) > 500 {
			return out, common.NewMessage("Documentation link must be a valid https:// URL")
		}
		if err := validateAdtySiteLinkHostTx(tx, canonicalHost, common.NewMessage("Documentation link cannot point to a platform domain")); err != nil {
			return out, err
		}
	}
	if err := ValidateAdtyChatConfig(out.ChatProvider, out.SalesmartlyProject, out.TawkPropertyID, out.TawkWidgetID); err != nil {
		return out, err
	}
	if utf8.RuneCountInString(out.Name) > adtyBrandNameMax ||
		utf8.RuneCountInString(out.Notice) > adtyBrandNoticeMax || utf8.RuneCountInString(out.SupportContact) > adtyBrandSupportMax {
		return out, ErrAdtySiteBrandInvalid
	}
	if out.LogoURL != "" {
		name, ok := strings.CutPrefix(out.LogoURL, AdtySiteAssetPrefix)
		if !ok || !adtySiteAssetName.MatchString(name) {
			return out, ErrAdtySiteBrandInvalid
		}
	}
	if out.FaviconURL != "" {
		name, ok := strings.CutPrefix(out.FaviconURL, AdtySiteAssetPrefix)
		if !ok || !adtySiteAssetName.MatchString(name) {
			return out, common.NewMessage("Favicon must be an uploaded site image")
		}
	}
	return out, nil
}

func validateAdtySiteOwnedAsset(siteID int, urlPath string, invalidErr error) error {
	if urlPath == "" {
		return nil
	}
	name, ok := strings.CutPrefix(urlPath, AdtySiteAssetPrefix)
	if !ok || !adtySiteAssetName.MatchString(name) {
		return invalidErr
	}
	expectedPrefix := "site-" + strconv.Itoa(siteID) + "-"
	if !strings.HasPrefix(name, expectedPrefix) {
		return invalidErr
	}
	if _, _, err := OpenAdtySiteAsset(name); err != nil {
		return invalidErr
	}
	return nil
}

// ValidateAdtyHomePageContent enforces the shared <=200 KiB limit, Unicode
// whitespace/Cc/Cf stripping, dangerous-scheme rejection, https-only URL check,
// and platform-domain exclusion for both main-site and subsite custom home pages.
func ValidateAdtyHomePageContent(rawHome string) error {
	return validateAdtySiteHomePageContent(rawHome)
}

func validateAdtySiteHomePageContent(rawHome string) error {
	return validateAdtySiteHomePageContentTx(model.DB, rawHome)
}

func validateAdtySiteHomePageContentTx(tx *gorm.DB, rawHome string) error {
	rawHome = strings.TrimSpace(rawHome)
	if rawHome == "" {
		return nil
	}
	if len(rawHome) > 200*1024 {
		return common.NewMessage("Home page content is too long")
	}
	// Strip all Unicode whitespace, control, and format characters before
	// checking dangerous URI prefixes so inputs like "java\tscript:..." or
	// "\u200bjavascript:..." cannot bypass prefix validation.
	compact := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, rawHome)
	lower := strings.ToLower(compact)
	for _, blocked := range []string{"javascript:", "vbscript:", "data:", "file:", "blob:"} {
		if strings.HasPrefix(lower, blocked) {
			return common.NewMessage("Home page URL must start with https://")
		}
	}
	if strings.HasPrefix(compact, "//") {
		return common.NewMessage("Home page URL must start with https://")
	}
	var checkedHost string
	if !strings.HasPrefix(lower, "<") {
		if strings.HasPrefix(lower, "http:") {
			return common.NewMessage("Home page URL must start with https://")
		}
		if strings.HasPrefix(lower, "https:") {
			if !strings.HasPrefix(lower, "https://") {
				return common.NewMessage("Home page URL must start with https://")
			}
			parsed, err := url.Parse(compact)
			canonicalHost, hostOK := "", false
			if err == nil && parsed != nil {
				canonicalHost, hostOK = AdtyCanonicalURLHost(parsed.Host)
			}
			if err != nil || parsed.Scheme != "https" || !hostOK {
				return common.NewMessage("Home page URL must start with https://")
			}
			checkedHost = canonicalHost
			if err := validateAdtySiteLinkHostTx(tx, checkedHost, common.NewMessage("Home page URL cannot point to a platform domain")); err != nil {
				return err
			}
		}
	}
	if !strings.HasPrefix(rawHome, "<") && !strings.ContainsAny(rawHome, " \t\r\n") {
		cleanHome := strings.TrimSpace(adtyStripBrandControlChars(rawHome))
		if colon := strings.IndexByte(cleanHome, ':'); colon > 0 {
			scheme := cleanHome[:colon]
			validScheme := true
			for i := 0; i < len(scheme); i++ {
				ch := scheme[i]
				if i == 0 {
					if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
						validScheme = false
						break
					}
				} else if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.') {
					validScheme = false
					break
				}
			}
			if validScheme {
				parsed, err := url.Parse(cleanHome)
				canonicalHost, hostOK := "", false
				if err == nil && parsed != nil {
					canonicalHost, hostOK = AdtyCanonicalURLHost(parsed.Host)
				}
				if err != nil || parsed.Scheme != "https" || !hostOK {
					return common.NewMessage("Home page URL must start with https://")
				}
				if canonicalHost != checkedHost {
					return validateAdtySiteLinkHostTx(tx, canonicalHost, common.NewMessage("Home page URL cannot point to a platform domain"))
				}
			}
		}
	}
	return nil
}

var adtySiteChatFields = [...]string{"chat_provider", "salesmartly_project", "tawk_property_id", "tawk_widget_id"}

// Only a Tawk-only client editing a pre-provider site can omit baselines.
// Even then, check every ID it supplied, including the unedited half of the pair.
func checkAdtyChatSnapshot(current map[string]*string, fields, expected map[string]string) error {
	var editsChat, requireAll bool
	for _, key := range adtySiteChatFields {
		_, edited := fields[key]
		editsChat = editsChat || edited
		if key == "chat_provider" || key == "salesmartly_project" {
			_, supplied := expected[key]
			requireAll = requireAll || *current[key] != "" || edited || supplied
		}
	}
	if !editsChat {
		return nil
	}
	for _, key := range adtySiteChatFields {
		base, present := expected[key]
		if !present && !requireAll {
			continue
		}
		if !present || *current[key] != base {
			return common.NewMessage("Setting changed since editing began: {{key}}", map[string]any{"key": key})
		}
	}
	return nil
}

// Read only the fields needed by this support patch. Historical URLs and
// unrelated brand data stay in their original JSON types and are not resubmitted.
func readAdtySupportBrand(raw string, values map[string]*string) (map[string]common.RawMessage, error) {
	stored := map[string]common.RawMessage{}
	if strings.TrimSpace(raw) != "" {
		if err := common.UnmarshalJsonStr(raw, &stored); err != nil {
			return nil, err
		}
	}
	if stored == nil {
		return nil, ErrAdtySiteBrandInvalid
	}
	for key, dest := range values {
		if data, ok := stored[key]; ok {
			if err := common.Unmarshal(data, dest); err != nil {
				return nil, err
			}
		}
	}
	return stored, nil
}

// Emergency shutdown checks only the locked chat snapshot, even if a stored
// identifier no longer passes validation for activation.
func disableAdtySiteChatPreservingBrand(raw string, fields, expected map[string]string) (string, error) {
	current := make(map[string]*string, len(adtySiteChatFields))
	for _, key := range adtySiteChatFields {
		current[key] = new(string)
	}
	stored, err := readAdtySupportBrand(raw, current)
	if err != nil {
		return "", err
	}
	if err := checkAdtyChatSnapshot(current, fields, expected); err != nil {
		return "", err
	}
	stored["chat_provider"] = common.RawMessage(`"off"`)
	encoded, err := common.Marshal(stored)
	return string(encoded), err
}

// Both writers check the chat group and support contact under the site lock.
// Only owners may update uploaded assets and edit other fields by baseline.
func mergeAdtySiteBrand(tx *gorm.DB, site *model.AdtySite, fields, expected map[string]string, byOwner bool) (string, error) {
	var brand AdtySiteBrandInput
	values := map[string]*string{
		"name":                 &brand.Name,
		"title":                &brand.Title,
		"notice":               &brand.Notice,
		"support_contact":      &brand.SupportContact,
		"chat_provider":        &brand.ChatProvider,
		"salesmartly_project":  &brand.SalesmartlyProject,
		"tawk_property_id":     &brand.TawkPropertyID,
		"tawk_widget_id":       &brand.TawkWidgetID,
		"wallet_notice":        &brand.WalletNotice,
		"voucher_purchase_url": &brand.VoucherPurchaseURL,
		"docs_url":             &brand.DocsURL,
	}
	if byOwner {
		values["logo_url"] = &brand.LogoURL
		values["favicon_url"] = &brand.FaviconURL
	}
	// Read just the affected groups for a support-only edit. Mixed edits
	// continue to use full brand validation, including submitted URLs and assets.
	support := make(map[string]*string)
	for key := range fields {
		if key == "support_contact" {
			support[key] = values[key]
			continue
		}
		if !slices.Contains(adtySiteChatFields[:], key) {
			support = nil
			break
		}
		for _, field := range adtySiteChatFields {
			support[field] = values[field]
		}
	}
	var stored map[string]common.RawMessage
	if support != nil {
		var err error
		stored, err = readAdtySupportBrand(site.Brand, support)
		if err != nil {
			return "", err
		}
	} else if strings.TrimSpace(site.Brand) != "" {
		if err := common.UnmarshalJsonStr(site.Brand, &brand); err != nil {
			return "", err
		}
	}
	previousProvider, previousProject := brand.ChatProvider, brand.SalesmartlyProject
	if err := checkAdtyChatSnapshot(values, fields, expected); err != nil {
		return "", err
	}
	if provider, edited := fields["chat_provider"]; edited && provider == "" {
		return "", common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "chat_provider"})
	}
	for key, value := range fields {
		if key == "tagline" || key == "theme_color" {
			continue
		}
		dest, ok := values[key]
		if !ok {
			return "", ErrAdtySiteBrandInvalid
		}
		if (byOwner || key == "support_contact") && *dest != expected[key] && *dest != value {
			return "", common.NewMessage("Setting changed since editing began: {{key}}", map[string]any{"key": key})
		}
		*dest = value
	}
	// A versioned Tawk-only edit on a legacy site also ends compatibility
	// with blind ID writes, including for clients that omit the provider patch.
	if _, versioned := expected["chat_provider"]; versioned && brand.ChatProvider == "" {
		_, property := fields["tawk_property_id"]
		_, widget := fields["tawk_widget_id"]
		_, project := fields["salesmartly_project"]
		if property || widget || project {
			brand.ChatProvider = "off"
			if strings.TrimSpace(brand.TawkPropertyID) != "" && strings.TrimSpace(brand.TawkWidgetID) != "" {
				brand.ChatProvider = "tawk"
			}
		}
	}
	if stored != nil && brand.ChatProvider == "" {
		// Validate only the submitted IDs on a legacy single-field repair.
		brand.TawkPropertyID = fields["tawk_property_id"]
		brand.TawkWidgetID = fields["tawk_widget_id"]
	}
	brand, err := normalizeAdtySiteBrandTx(tx, brand)
	if err != nil {
		return "", err
	}
	if brand.ChatProvider == "salesmartly" && (previousProvider != brand.ChatProvider || previousProject != brand.SalesmartlyProject) {
		if err := validateSiteChatOriginTx(tx, site); err != nil {
			return "", err
		}
	}
	if stored != nil {
		// The pointers now refer to normalized values. Keep unedited IDs verbatim.
		for key, value := range support {
			_, edited := fields[key]
			inferred := key == "chat_provider" && brand.ChatProvider != previousProvider
			if !edited && !inferred {
				continue
			}
			stored[key], err = common.Marshal(*value)
			if err != nil {
				return "", err
			}
		}
		raw, err := common.Marshal(stored)
		return string(raw), err
	}
	// R2-045: enforce site ownership and file existence on asset changes.
	if _, changed := fields["logo_url"]; changed {
		if err := validateAdtySiteOwnedAsset(site.Id, brand.LogoURL, ErrAdtySiteBrandInvalid); err != nil {
			return "", err
		}
	}
	if _, changed := fields["favicon_url"]; changed {
		if err := validateAdtySiteOwnedAsset(site.Id, brand.FaviconURL, common.NewMessage("Favicon must be an uploaded site image")); err != nil {
			return "", err
		}
	}
	raw, err := common.Marshal(brand)
	return string(raw), err
}

type AdtyOwnerSitePatch struct {
	Brand           map[string]string        `json:"brand"`
	ExpectedBrand   map[string]string        `json:"expected_brand"`
	SeoIndex        *bool                    `json:"seo_index"`
	HomePageContent *string                  `json:"home_page_content"`
	LegalDocs       *model.AdtySiteLegalDocs `json:"legal_docs"`
}

// SaveAdtyBrandPatch keeps the standalone brand and home page entry point.
func SaveAdtyBrandPatch(siteID, ownerID int, fields, expected map[string]string, seo *bool, homePageContent ...*string) error {
	patch := AdtyOwnerSitePatch{Brand: fields, ExpectedBrand: expected, SeoIndex: seo}
	if len(homePageContent) > 0 {
		patch.HomePageContent = homePageContent[0]
	}
	return SaveAdtyOwnerSitePatch(siteID, ownerID, patch)
}

func SaveAdtyOwnerSitePatch(siteID, ownerID int, patch AdtyOwnerSitePatch) error {
	_, err := SaveAdtyOwnerSitePatchWithSnapshot(siteID, ownerID, patch)
	return err
}

// SaveAdtyOwnerSitePatchWithSnapshot returns the locked row with the normalized
// settings committed by this PUT, or nil if no setting was submitted.
func SaveAdtyOwnerSitePatchWithSnapshot(siteID, ownerID int, patch AdtyOwnerSitePatch) (*model.AdtySite, error) {
	if patch.LegalDocs != nil {
		if siteID <= 0 || ownerID <= 0 {
			return nil, ErrAdtySiteNotOwner
		}
		docs, err := sanitizeAdtySiteLegalDocs(*patch.LegalDocs)
		if err != nil {
			return nil, err
		}
		patch.LegalDocs = docs
	}
	updatesBrand := len(patch.Brand) > 0 || patch.SeoIndex != nil || patch.HomePageContent != nil
	var site model.AdtySite
	var brandAudit, legalAudit *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// The standalone brand entry treats a foreign site as a missing row;
		// legal edits distinguish a missing site from a different owner.
		query := model.AdtyLockForUpdate(tx).Where("id = ?", siteID)
		if patch.LegalDocs == nil {
			query = query.Where("owner_user_id = ?", ownerID)
		}
		if err := query.First(&site).Error; err != nil {
			if patch.LegalDocs != nil && errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if site.OwnerUserId != ownerID {
			return ErrAdtySiteNotOwner
		}
		if site.Status != model.AdtySiteStatusActive {
			if patch.LegalDocs != nil && site.Status != model.AdtySiteStatusClosing && site.Status != model.AdtySiteStatusClosed {
				return ErrAdtySiteNotOwner
			}
			return ErrAdtySiteClosing
		}
		var err error
		if updatesBrand {
			brandAudit, err = saveAdtyBrandPatchTx(tx, &site, patch)
			if err != nil {
				return err
			}
		}
		if patch.LegalDocs != nil {
			legalAudit, err = saveAdtySiteLegalTx(tx, &site, *patch.LegalDocs)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !updatesBrand && patch.LegalDocs == nil {
		return nil, nil
	}
	InvalidateAdtySiteCache()
	DeliverAdtyCommittedAudit(brandAudit)
	DeliverAdtyCommittedAudit(legalAudit)
	return &site, nil
}

func saveAdtyBrandPatchTx(tx *gorm.DB, site *model.AdtySite, patch AdtyOwnerSitePatch) (*model.AuditLog, error) {
	beforeSnap := map[string]any{
		"brand":             site.Brand,
		"seo_index":         site.SeoIndex,
		"home_page_content": site.HomePageContent,
	}
	updates := map[string]any{}
	if patch.SeoIndex != nil {
		updates["seo_index"] = *patch.SeoIndex
	}
	if patch.HomePageContent != nil {
		rawHome := strings.TrimSpace(*patch.HomePageContent)
		if err := validateAdtySiteHomePageContentTx(tx, rawHome); err != nil {
			return nil, err
		}
		updates["home_page_content"] = rawHome
	}
	if len(patch.Brand) > 0 {
		brand, err := mergeAdtySiteBrand(tx, site, patch.Brand, patch.ExpectedBrand, true)
		if err != nil {
			return nil, err
		}
		updates["brand"] = brand
	}
	if err := tx.Model(site).Updates(updates).Error; err != nil {
		return nil, err
	}
	return recordSiteAuditWithIntentTx(tx, site.Id, "brand_update", site.OwnerUserId, beforeSnap, updates, "")
}

// AdtyBrandFor 是站点的品牌；nil 返回主站品牌。没填站名的分站用子域名。
func AdtyBrandFor(site *model.AdtySite) AdtySiteBrand {
	if site == nil {
		return AdtySiteBrand{Name: common.GetSystemName(), BaseURL: AdtySiteBaseURL(nil)}
	}
	var brand AdtySiteBrandInput
	if strings.TrimSpace(site.Brand) != "" {
		_ = common.UnmarshalJsonStr(site.Brand, &brand)
	}
	name := strings.TrimSpace(brand.Name)
	if name == "" {
		name = site.Subdomain
	}
	return AdtySiteBrand{
		Name:               name,
		LogoURL:            strings.TrimSpace(brand.LogoURL),
		Notice:             brand.Notice,
		Title:              brand.Title,
		FaviconURL:         strings.TrimSpace(brand.FaviconURL),
		SupportContact:     brand.SupportContact,
		ChatProvider:       brand.ChatProvider,
		SalesmartlyProject: brand.SalesmartlyProject,
		TawkPropertyID:     brand.TawkPropertyID,
		TawkWidgetID:       brand.TawkWidgetID,
		WalletNotice:       brand.WalletNotice,
		VoucherPurchaseURL: strings.TrimSpace(brand.VoucherPurchaseURL),
		DocsURL:            strings.TrimSpace(brand.DocsURL),
		BaseURL:            AdtySiteBaseURL(site),
	}
}
