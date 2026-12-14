package service

import (
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var adtySalesmartlyProject = regexp.MustCompile(`^project_[0-9]+_[0-9]+_[0-9]+$`)

// ValidateAdtyChatConfig also checks inactive IDs so switching providers cannot
// revive an invalid script path. Legacy sites with no provider need both Tawk IDs
// to display chat, but can still save either ID independently.
func ValidateAdtyChatConfig(provider, project, propertyID, widgetID string) error {
	switch provider {
	case "", "off", "tawk", "salesmartly":
	default:
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "chat_provider"})
	}
	if (provider == "salesmartly" || project != "") && (len(project) > 96 || !adtySalesmartlyProject.MatchString(project)) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "salesmartly_project"})
	}
	if err := ValidateAdtyTawkID(propertyID); err != nil {
		return err
	}
	if err := ValidateAdtyTawkID(widgetID); err != nil {
		return err
	}
	if provider == "tawk" && (strings.TrimSpace(propertyID) == "" || strings.TrimSpace(widgetID) == "") {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "Tawk.to"})
	}
	return nil
}

// The public route and its handler share one committed decision for this request.
func AdtyLiveMainSiteForRequest(c *gin.Context) (*adty_setting.SiteSetting, error) {
	const key = "adty.liveMainSite"
	if settings, ok := c.Get(key); ok {
		return settings.(*adty_setting.SiteSetting), nil
	}
	host := AdtyNormalizeHost(c.Request.Host)
	if host == "" {
		return nil, nil
	}
	fields, err := model.ReadPublicSiteChatOptions(c.Request.Context())
	if err != nil {
		return nil, err
	}
	// Use deployment defaults only for missing rows. An explicitly cleared
	// API URL must revoke the previous host even before the next reload.
	settings := adty_setting.GetSiteSetting()
	server, saved := fields["ServerAddress"]
	if !saved {
		server = system_setting.GetServerAddress()
	}
	if api, saved := fields["api_base_url"]; saved {
		settings.APIBaseURL = api
	}
	if !adtyLiveMainHost(host, server, settings.APIBaseURL) {
		return nil, nil
	}
	settings.APIBaseURL = adtyMainAPIBaseURL(server, settings.APIBaseURL)
	settings.SupportEmail = fields["support_email"]
	settings.SupportHours = fields["support_hours"]
	settings.TelegramURL = fields["telegram_url"]
	settings.ChatProvider = fields["chat_provider"]
	settings.SalesmartlyProject = fields["salesmartly_project"]
	settings.TawkPropertyID = fields["tawk_property_id"]
	settings.TawkWidgetID = fields["tawk_widget_id"]
	c.Set(key, settings)
	return settings, nil
}

func adtyLiveMainHost(host, server, api string) bool {
	if host == hostOfURL(server) || host == hostOfURL(api) {
		return true
	}
	if !AdtyIsDefaultServerAddressValue(server) {
		return false
	}
	if adtyTrustedSetupHost(host) {
		return true
	}
	// Match the middleware's first-install exception, never a retired API host.
	return AdtyIsDefaultServerAddress() && !AdtyIsMainAPIHost(host) && !resellerSetting().Enabled && !model.IsSetupComplete()
}

var adtyChatHostname = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func adtyConfiguredChatHost() string {
	host, ok := strings.CutPrefix(os.Getenv("ADTY_CHAT_ORIGIN"), "https://")
	if !ok || host == "" || len(host) > 253 {
		return ""
	}
	if adtyChatHostname.MatchString(host) {
		return strings.ToLower(host)
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is4() {
		return host
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		if addr, err := netip.ParseAddr(host[1 : len(host)-1]); err == nil && addr.Is6() && addr.Zone() == "" {
			return "[" + addr.String() + "]"
		}
	}
	return ""
}

var ErrAdtyChatUnavailable = common.NewMessage("Configure a separate HTTPS chat origin before enabling SaleSmartly.")

func adtyChatHostKey(host string) string {
	host = strings.Trim(AdtyNormalizeHost(host), "[]")
	if strings.Contains(host, ":") {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.String()
		}
	}
	return host
}

// Reserve the deployment host even when no site currently uses SaleSmartly.
// AdtyChatOrigin itself hides conflicts and cannot be used for this check.
func IsAdtyChatHost(host string) bool {
	chat := adtyConfiguredChatHost()
	return chat != "" && adtyChatHostKey(chat) == adtyChatHostKey(host)
}

// ValidateAdtyChatDomainSeparation rejects assigning a business URL to the chat host.
func ValidateAdtyChatDomainSeparation(raw string) error {
	if IsAdtyChatHost(hostOfURL(raw)) {
		return ErrAdtyChatUnavailable
	}
	return nil
}

// AdtyChatOrigin never publishes a conflicting origin, including when a node
// still has an old routing snapshot. The SQL lookups use normalized unique keys.
func AdtyChatOrigin(businessHost string) string {
	origin, _ := AdtyChatOriginWithError(businessHost)
	return origin
}

// A missing or conflicting origin is authoritative. A failed database lookup
// must not look like the removal of an active chat origin to polling clients.
func AdtyChatOriginWithError(businessHost string) (string, error) {
	host := adtyConfiguredChatHost()
	if err := validateAdtyChatOriginHostTx(model.DB, host, businessHost); err != nil {
		if err == ErrAdtyChatUnavailable {
			return "", nil
		}
		return "", err
	}
	return "https://" + host, nil
}

// ValidateAdtyChatOriginTx checks the same origin under the option or brand
// writer's transaction. Never acquire a second connection or consult the site cache.
func ValidateAdtyChatOriginTx(tx *gorm.DB, businessHost string) error {
	return validateAdtyChatOriginHostTx(tx, adtyConfiguredChatHost(), businessHost)
}

func validateAdtyChatOriginHostTx(tx *gorm.DB, host, businessHost string) error {
	if tx == nil || host == "" || adtyChatHostKey(host) == adtyChatHostKey(businessHost) || AdtyIsMainHost(host) {
		return ErrAdtyChatUnavailable
	}
	server, api, cfg, err := adtyRoutingOptionsTx(tx)
	if err != nil {
		return err
	}
	if adtyChatHostKey(hostOfURL(server)) == adtyChatHostKey(host) || adtyChatHostKey(hostOfURL(api)) == adtyChatHostKey(host) ||
		(cfg.EdgeMainSiteEnabled && AdtyNormalizeHost(cfg.EdgeMainSiteHost) == host) {
		return ErrAdtyChatUnavailable
	}
	reserved, err := AdtySubsiteHostReservedTx(tx, host)
	if err != nil {
		return err
	}
	if reserved {
		return ErrAdtyChatUnavailable
	}
	return nil
}

func adtyDefaultAPISiteID(label string) int {
	if !adtyDefaultAPILabel.MatchString(label) {
		return 0
	}
	raw, _, _ := strings.Cut(strings.TrimPrefix(label, "api-s"), "-")
	id, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return id
}

// Called after INSERT assigns the site ID, even without managed DNS.
func validateAdtyPlatformHostsTx(tx *gorm.DB, site *model.AdtySite) error {
	if err := model.LockResellerOptionsTx(tx); err != nil {
		return err
	}
	server, api, err := AdtyMainAddressesTx(tx)
	if err != nil {
		return err
	}
	for _, host := range []string{adtyConfiguredChatHost(), hostOfURL(server), hostOfURL(api)} {
		label, root, ok := strings.Cut(host, ".")
		if ok && root == AdtyNormalizeHost(site.RootDomain) &&
			(label == strings.ToLower(site.Subdomain) || (site.Id > 0 && adtyDefaultAPISiteID(label) == site.Id)) {
			return ErrAdtySiteSubdomainUsed
		}
	}
	return nil
}

func validateSiteChatOriginTx(tx *gorm.DB, site *model.AdtySite) error {
	return ValidateAdtyChatOriginTx(tx, AdtySiteDisplayHost(site))
}
