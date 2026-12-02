package service

import (
	"net/url"
	"regexp"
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
	h := AdtyNormalizeHost(host)
	if h == "" {
		return false
	}
	if AdtyIsMainHost(h) || adtyMatchesPlatformBaseSettings(h) {
		return true
	}
	if model.DB == nil {
		return false
	}
	return AdtyHostAllowsRelay(h) || AdtyIsApiOnlyHost(h) || AdtyIsCustomDomainHost(h) || AdtySiteForHost(h) != nil
}

func adtyIsPlatformDomainHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if AdtyIsPlatformOrSiteDomainHost(h) {
		return true
	}
	if model.DB != nil {
		if hasDomains, err := model.AdtyTableExists(model.DB, &model.AdtySiteDomain{}); err == nil && hasDomains {
			var cnt int64
			if err := model.DB.Model(&model.AdtySiteDomain{}).Where("LOWER(hostname) = ?", h).Count(&cnt).Error; err == nil && cnt > 0 {
				return true
			}
		}
	}
	return false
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
	out := AdtySiteBrandInput{
		Name:               adtyPlainText(input.Name, false),
		Tagline:            "",
		Notice:             adtyPlainText(input.Notice, true),
		SupportContact:     adtyPlainText(input.SupportContact, false),
		LogoURL:            strings.TrimSpace(input.LogoURL),
		Title:              adtyPlainText(input.Title, false),
		FaviconURL:         strings.TrimSpace(input.FaviconURL),
		ThemeColor:         "",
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
		if err != nil || strings.ContainsAny(out.DocsURL, " \t\r\n") || parsed.Scheme != "https" || parsed.Hostname() == "" || len(out.DocsURL) > 500 {
			return out, common.NewMessage("Documentation link must be a valid https:// URL")
		}
		if adtyIsPlatformDomainHost(parsed.Hostname()) {
			return out, common.NewMessage("Documentation link cannot point to a platform domain")
		}
	}
	if err := ValidateAdtyTawkID(out.TawkPropertyID); err != nil {
		return out, err
	}
	if err := ValidateAdtyTawkID(out.TawkWidgetID); err != nil {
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
	if !strings.HasPrefix(lower, "<") {
		if strings.HasPrefix(lower, "http:") {
			return common.NewMessage("Home page URL must start with https://")
		}
		if strings.HasPrefix(lower, "https:") {
			if !strings.HasPrefix(lower, "https://") {
				return common.NewMessage("Home page URL must start with https://")
			}
			parsed, err := url.Parse(compact)
			if err != nil || parsed.Scheme != "https" || strings.TrimSpace(parsed.Hostname()) == "" {
				return common.NewMessage("Home page URL must start with https://")
			}
			if adtyIsPlatformDomainHost(parsed.Hostname()) {
				return common.NewMessage("Home page URL cannot point to a platform domain")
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
				if err != nil || parsed.Scheme != "https" || strings.TrimSpace(parsed.Hostname()) == "" {
					return common.NewMessage("Home page URL must start with https://")
				}
				if adtyIsPlatformDomainHost(parsed.Hostname()) {
					return common.NewMessage("Home page URL cannot point to a platform domain")
				}
			}
		}
	}
	return nil
}

// SaveAdtyBrandPatch checks only edited fields while holding the site's row lock,
// records an audit event, and invalidates the site snapshot cache on commit.
func SaveAdtyBrandPatch(siteID, ownerID int, fields, expected map[string]string, seo *bool, homePageContent ...*string) error {
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND owner_user_id = ?", siteID, ownerID).First(&site).Error; err != nil {
			return err
		}
		if site.Status != model.AdtySiteStatusActive {
			return ErrAdtySiteClosing
		}
		beforeSnap := map[string]any{
			"brand":             site.Brand,
			"seo_index":         site.SeoIndex,
			"home_page_content": site.HomePageContent,
		}
		updates := map[string]any{}
		if seo != nil {
			updates["seo_index"] = *seo
		}
		if len(homePageContent) > 0 && homePageContent[0] != nil {
			rawHome := strings.TrimSpace(*homePageContent[0])
			if err := validateAdtySiteHomePageContent(rawHome); err != nil {
				return err
			}
			updates["home_page_content"] = rawHome
		}
		if len(fields) > 0 {
			var brand AdtySiteBrandInput
			if site.Brand != "" {
				if err := common.UnmarshalJsonStr(site.Brand, &brand); err != nil {
					return err
				}
			}
			values := map[string]*string{
				"name": &brand.Name, "title": &brand.Title, "notice": &brand.Notice,
				"support_contact": &brand.SupportContact, "logo_url": &brand.LogoURL, "favicon_url": &brand.FaviconURL,
				"tawk_property_id": &brand.TawkPropertyID, "tawk_widget_id": &brand.TawkWidgetID,
				"wallet_notice": &brand.WalletNotice, "voucher_purchase_url": &brand.VoucherPurchaseURL,
				"docs_url": &brand.DocsURL,
			}
			for key, value := range fields {
				if key == "tagline" || key == "theme_color" {
					continue
				}
				dest, ok := values[key]
				if !ok {
					return ErrAdtySiteBrandInvalid
				}
				base := expected[key]
				if *dest != base && *dest != value {
					return common.NewMessage("Setting changed since editing began: {{key}}", map[string]any{"key": key})
				}
				*dest = value
			}
			normalized, err := NormalizeAdtySiteBrand(brand)
			if err != nil {
				return err
			}
			// R2-045: Enforce site-<siteID>- ownership & file existence whenever
			// logo_url or favicon_url is modified.
			if _, changed := fields["logo_url"]; changed {
				if err := validateAdtySiteOwnedAsset(siteID, normalized.LogoURL, ErrAdtySiteBrandInvalid); err != nil {
					return err
				}
			}
			if _, changed := fields["favicon_url"]; changed {
				if err := validateAdtySiteOwnedAsset(siteID, normalized.FaviconURL, common.NewMessage("Favicon must be an uploaded site image")); err != nil {
					return err
				}
			}
			raw, err := common.Marshal(normalized)
			if err != nil {
				return err
			}
			updates["brand"] = string(raw)
		}
		if len(updates) == 0 {
			return nil
		}
		if err := tx.Model(&site).Updates(updates).Error; err != nil {
			return err
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "brand_update", ownerID, beforeSnap, updates, "")
		return auditErr
	})
	if err != nil {
		return err
	}
	InvalidateAdtySiteCache()
	if auditEvent != nil {
		deliverAdtyCommittedAudit(*auditEvent)
	}
	return nil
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
		Name: name, LogoURL: strings.TrimSpace(brand.LogoURL), Notice: brand.Notice,
		Title: brand.Title, FaviconURL: strings.TrimSpace(brand.FaviconURL),
		SupportContact: brand.SupportContact, TawkPropertyID: strings.TrimSpace(brand.TawkPropertyID),
		TawkWidgetID: strings.TrimSpace(brand.TawkWidgetID), WalletNotice: brand.WalletNotice,
		VoucherPurchaseURL: strings.TrimSpace(brand.VoucherPurchaseURL),
		DocsURL:            strings.TrimSpace(brand.DocsURL),
		BaseURL:            AdtySiteBaseURL(site),
	}
}
