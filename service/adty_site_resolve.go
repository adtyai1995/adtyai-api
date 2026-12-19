package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"golang.org/x/net/idna"
	"gorm.io/gorm"
)

// 站点表的进程内缓存（执行层决定 28）。变更时清缓存；多实例下按 SYNC_FREQUENCY 过期重读（第八节）。
// 请求放行前仍按 Host 核对已提交的域名归属与站点状态，不能用跨节点缓存延长授权。

type adtySiteSnapshot struct {
	byId         map[int]*model.AdtySite
	byHost       map[string]*model.AdtySite // <子域名>.<根域名>
	byCustom     map[string]*model.AdtySite // 已 active 的自定义域名
	apiOnly      map[string]bool            // 用途是 base_url 的自定义域名：只放行 relay
	defaultAPI   map[int]string
	loadedAt     time.Time
	verCheckedAt time.Time
	redisVersion string
	loadErr      error
}

const (
	adtySiteCacheVersionRedisKey      = "adty:site_cache:version"
	adtySiteCacheVersionCheckInterval = 2 * time.Second
)

type adtySiteSnapshotFlight struct {
	redisVersion string
	done         chan struct{}
	snapshot     *adtySiteSnapshot
}

var (
	adtySiteCacheMu     sync.RWMutex
	adtySiteCache       *adtySiteSnapshot
	adtySiteCacheGen    uint64
	adtySiteCacheFlight *adtySiteSnapshotFlight
)

// AdtySiteNames returns display names without exposing the sites' financial or private settings.
// A missing historical site keeps its ID and an empty name; site 0 is always the main site.
func AdtySiteNames(siteIDs []int) (map[int]string, error) {
	return adtySiteNamesTx(model.DB, siteIDs)
}

func adtySiteNamesTx(tx *gorm.DB, siteIDs []int) (map[int]string, error) {
	names := map[int]string{0: common.GetSystemName()}
	ids := make([]int, 0, len(siteIDs))
	seen := map[int]bool{}
	for _, id := range siteIDs {
		if id > 0 && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if len(ids) == 0 {
		return names, nil
	}
	var sites []model.AdtySite
	if err := tx.Select("id", "subdomain", "root_domain", "brand").Where("id IN ?", ids).Find(&sites).Error; err != nil {
		return nil, err
	}
	for i := range sites {
		names[sites[i].Id] = AdtyBrandFor(&sites[i]).Name
	}
	return names, nil
}

func currentAdtySiteCacheRedisVersion() string {
	if !common.RedisEnabled || common.RDB == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	val, err := common.RDB.Get(ctx, adtySiteCacheVersionRedisKey).Result()
	if err != nil {
		return ""
	}
	return val
}

func newAdtySiteCacheVersionToken() string {
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	return fmt.Sprintf("%d:%s", time.Now().UnixNano(), hex.EncodeToString(raw))
}

// Retire the flight under the same lock as the cache. Readers can immediately
// join a fresh load even if the retired one is still blocked in the database.
func invalidateAdtySiteCacheLocked() {
	adtySiteCache = nil
	adtySiteCacheGen++
	if f := adtySiteCacheFlight; f != nil {
		adtySiteCacheFlight = nil
		close(f.done)
	}
}

// InvalidateAdtySiteCache 在站点或自定义域名变更后调用，下次读取时重建并广播版本到其他实例。
func InvalidateAdtySiteCache() {
	adtySiteCacheMu.Lock()
	invalidateAdtySiteCacheLocked()
	adtySiteCacheMu.Unlock()
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = common.RDB.Set(ctx, adtySiteCacheVersionRedisKey, newAdtySiteCacheVersionToken(), 0).Err()
		cancel()
	}
}

func adtySiteCacheTTL() time.Duration {
	seconds := common.SyncFrequency
	if seconds <= 0 {
		seconds = 60
	}
	return time.Duration(seconds) * time.Second
}

// A materialized binding takes precedence over a derived hostname. Keep
// closed websites recognizable for redirects and 403s, never for live chat.
func adtyDomainRoutesSite(domain *model.AdtySiteDomain, site *model.AdtySite) bool {
	if site == nil || domain.SiteId != site.Id || domain.Status != model.AdtySiteDomainActive {
		return false
	}
	if domain.ManagedBy == "platform" && domain.Role == model.AdtySiteDomainRoleSite &&
		AdtyNormalizeHost(domain.Hostname) != AdtyNormalizeHost(AdtySiteDisplayHost(site)) {
		return false
	}
	switch domain.DesiredState {
	case "", "serve": // Pre-automation domains have no desired state.
		return true
	case "redirect_only":
		return domain.Role == model.AdtySiteDomainRoleSite && site.Status == model.AdtySiteStatusClosed
	default:
		return false
	}
}

func buildAdtySiteSnapshot(now time.Time, redisVer string) *adtySiteSnapshot {
	snapshot := &adtySiteSnapshot{
		byId: map[int]*model.AdtySite{}, byHost: map[string]*model.AdtySite{},
		byCustom: map[string]*model.AdtySite{}, apiOnly: map[string]bool{}, defaultAPI: map[int]string{},
		loadedAt: now, verCheckedAt: now, redisVersion: redisVer,
	}
	var sites []model.AdtySite
	if err := model.DB.Order("id ASC").Find(&sites).Error; err != nil {
		// 读不到站点表时不缓存，并保留错误供调用方返回 503 而非误判 404 导致分站掉登录。
		common.SysError(common.LogText("load adty sites failed: %s", err.Error()))
		snapshot.loadErr = err
		return snapshot
	}
	var closingSiteIDs []int
	for i := range sites {
		site := &sites[i]
		snapshot.byId[site.Id] = site
		if site.Status == model.AdtySiteStatusClosing {
			closingSiteIDs = append(closingSiteIDs, site.Id)
		}
	}
	if len(closingSiteIDs) > 0 {
		if hasOutbox, tblErr := model.AdtyTableExists(model.DB, &model.AdtyOutboxDelivery{}); tblErr == nil && hasOutbox {
			var revRows []struct {
				SiteId int
				Rev    int
			}
			if err := model.DB.Model(&model.AdtyOutboxDelivery{}).
				Select("site_id, MAX(revision) AS rev").
				Where("channel = ? AND site_id IN ?", model.AdtyOutboxChannelSiteCloseBatch, closingSiteIDs).
				Group("site_id").
				Scan(&revRows).Error; err == nil {
				for _, r := range revRows {
					if s := snapshot.byId[r.SiteId]; s != nil && r.Rev > 0 {
						s.CloseRevision = r.Rev
					}
				}
			}
		}
	}
	// A hostname is globally unique; even a pending or archived row reserves
	// it. Unbinding a custom domain must never transfer it to a legacy site.
	reserved := make(map[string]bool)
	hasPlatformAPI := make(map[int]bool)
	hasPlatformSite := make(map[int]bool)
	// S05-P1-07 / R6-P2-07: Coalesce all adty_site_domains queries into one table scan.
	var allDomains []model.AdtySiteDomain
	if err := model.DB.Select("id", "site_id", "hostname", "managed_by", "role", "status", "desired_state").
		Order("id ASC").
		Find(&allDomains).Error; err != nil {
		common.SysError(common.LogText("load adty site domains failed: %s", err.Error()))
		snapshot.loadErr = err
		return snapshot
	}
	for i := range allDomains {
		domain := &allDomains[i]
		host := AdtyNormalizeHost(domain.Hostname)
		reserved[host] = true
		site := snapshot.byId[domain.SiteId]
		platform := domain.ManagedBy == "platform"
		if platform {
			switch domain.Role {
			case model.AdtySiteDomainRoleSite:
				hasPlatformSite[domain.SiteId] = true
			case model.AdtySiteDomainRoleBaseURL:
				hasPlatformAPI[domain.SiteId] = true
				// Reserve the API name for domain conflict checks even when not routable.
				snapshot.apiOnly[host] = true
			}
		}
		if host == "" || !adtyDomainRoutesSite(domain, site) {
			continue
		}
		if !platform {
			snapshot.byCustom[host] = site
			if domain.Role == model.AdtySiteDomainRoleBaseURL {
				snapshot.apiOnly[host] = true
			}
			continue
		}
		snapshot.byHost[host] = site
		if domain.Role == model.AdtySiteDomainRoleBaseURL {
			snapshot.defaultAPI[site.Id] = host
		}
	}
	for i := range sites {
		site := &sites[i]
		host := AdtyNormalizeHost(AdtySiteDisplayHost(site))
		if !hasPlatformSite[site.Id] && !reserved[host] {
			snapshot.byHost[host] = site
		}
		reserved[host] = true
	}
	for i := range sites {
		site := &sites[i]
		if !hasPlatformAPI[site.Id] {
			host := adtyLegacyAPIHost(site, reserved)
			snapshot.byHost[host], snapshot.apiOnly[host], snapshot.defaultAPI[site.Id] = site, true, host
		}
	}
	return snapshot
}

// Each site's api-s<ID>[-N] family is disjoint. Pick the first unclaimed
// member identically for the routing snapshot, live requests and API links.
func adtyLegacyAPIHost(site *model.AdtySite, reserved map[string]bool) string {
	cfg := resellerSetting()
	root := AdtyNormalizeHost(site.RootDomain)
	label := fmt.Sprintf("api-s%d", site.Id)
	for n := 0; ; n++ {
		candidate := label
		if n != 0 {
			candidate += fmt.Sprintf("-%d", n)
		}
		host := candidate + "." + root
		if !reserved[host] && !AdtyIsMainHost(host) && host != cfg.CnameTarget && host != cfg.FallbackOrigin {
			return host
		}
	}
}

// Only the matching family can affect this site's suffix. Include tombstones
// and both roles, not just routable API bindings. Use the caller's connection.
func adtyLegacyAPIHostTx(tx *gorm.DB, site *model.AdtySite, hasDomains bool) (string, error) {
	prefix := fmt.Sprintf("api-s%d", site.Id)
	root := AdtyNormalizeHost(site.RootDomain)
	reserved := make(map[string]bool)
	if hasDomains {
		var names []string
		if err := tx.Model(&model.AdtySiteDomain{}).
			Where("hostname = ? OR hostname LIKE ?", prefix+"."+root, prefix+"-%."+root).
			Pluck("hostname", &names).Error; err != nil {
			return "", err
		}
		for _, name := range names {
			reserved[AdtyNormalizeHost(name)] = true
		}
	}
	var labels []string
	if err := tx.Model(&model.AdtySite{}).Where("root_domain = ? AND (subdomain = ? OR subdomain LIKE ?)", root, prefix, prefix+"-%").
		Pluck("subdomain", &labels).Error; err != nil {
		return "", err
	}
	for _, label := range labels {
		reserved[label+"."+root] = true
	}
	return adtyLegacyAPIHost(site, reserved), nil
}

func loadAdtySiteSnapshot() *adtySiteSnapshot {
	ttl := adtySiteCacheTTL()
	for {
		adtySiteCacheMu.RLock()
		cached := adtySiteCache
		if cached != nil && time.Since(cached.loadedAt) < ttl &&
			(!common.RedisEnabled || common.RDB == nil || time.Since(cached.verCheckedAt) < adtySiteCacheVersionCheckInterval) {
			adtySiteCacheMu.RUnlock()
			return cached
		}
		startGen := adtySiteCacheGen
		adtySiteCacheMu.RUnlock()

		redisVer := currentAdtySiteCacheRedisVersion()
		adtySiteCacheMu.Lock()
		if startGen != adtySiteCacheGen {
			adtySiteCacheMu.Unlock()
			continue
		}
		// Retire both the cache and the load as soon as a reader observes a
		// remote change, even if the original loader is still waiting on SQL.
		if redisVer != "" && ((adtySiteCache != nil && adtySiteCache.redisVersion != redisVer) ||
			(adtySiteCacheFlight != nil && adtySiteCacheFlight.redisVersion != redisVer)) {
			invalidateAdtySiteCacheLocked()
			startGen = adtySiteCacheGen
		}
		if adtySiteCache != nil && time.Since(adtySiteCache.loadedAt) < ttl {
			adtySiteCache.verCheckedAt = time.Now()
			cached = adtySiteCache
			adtySiteCacheMu.Unlock()
			return cached
		}
		if f := adtySiteCacheFlight; f != nil {
			adtySiteCacheMu.Unlock()
			<-f.done
			adtySiteCacheMu.RLock()
			current := startGen == adtySiteCacheGen
			adtySiteCacheMu.RUnlock()
			if current {
				return f.snapshot
			}
			continue
		}
		flight := &adtySiteSnapshotFlight{done: make(chan struct{}), redisVersion: redisVer}
		adtySiteCacheFlight = flight
		adtySiteCacheMu.Unlock()

		// No lock during DB or Redis I/O. A remote save can also race the SELECT.
		snapshot := buildAdtySiteSnapshot(time.Now(), redisVer)
		latest := currentAdtySiteCacheRedisVersion()
		adtySiteCacheMu.Lock()
		if startGen != adtySiteCacheGen {
			adtySiteCacheMu.Unlock()
			continue
		}
		if latest != "" && latest != redisVer {
			invalidateAdtySiteCacheLocked()
			adtySiteCacheMu.Unlock()
			continue
		}
		if snapshot.loadErr == nil {
			adtySiteCache = snapshot
		}
		flight.snapshot = snapshot
		adtySiteCacheFlight = nil
		close(flight.done)
		adtySiteCacheMu.Unlock()
		return snapshot
	}
}

// AdtyIsApiOnlyHost 识别本站默认 API 域名和已激活的 API 自定义域名。
// 这类主机既放行模型中转 API，也允许打开本站首页并完整登录、操作控制台。
func AdtyIsApiOnlyHost(host string) bool {
	host = AdtyNormalizeHost(host)
	if host == "" {
		return false
	}
	return loadAdtySiteSnapshot().apiOnly[host]
}

// AdtyIsApiOnlyHostTx checks whether host is a subsite default API domain or an
// active API custom domain strictly on tx without touching outer model.DB or
// adtySiteCacheMu (R14-P1-05).
func AdtyIsApiOnlyHostTx(tx *gorm.DB, host string) (bool, error) {
	host = AdtyNormalizeHost(host)
	if host == "" || tx == nil {
		return false, nil
	}
	hasDomains, err := model.AdtyTableExists(tx, &model.AdtySiteDomain{})
	if err != nil {
		return false, err
	}
	if hasDomains {
		var binding model.AdtySiteDomain
		result := tx.Select("managed_by", "role", "status", "desired_state").Where("LOWER(hostname) = ?", host).Limit(1).Find(&binding)
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected > 0 {
			return binding.Role == model.AdtySiteDomainRoleBaseURL && (binding.ManagedBy == "platform" ||
				(binding.Status == model.AdtySiteDomainActive && (binding.DesiredState == "" || binding.DesiredState == "serve"))), nil
		}
	}
	label, root, _ := strings.Cut(host, ".")
	id := adtyDefaultAPISiteID(label)
	if id == 0 {
		return false, nil
	}
	hasSites, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil || !hasSites {
		return false, err
	}
	var site model.AdtySite
	query := tx.Select("id", "root_domain").Where("id = ? AND root_domain = ?", id, root)
	if hasDomains {
		query = query.Where("NOT EXISTS (?)", adtyPlatformBindingTx(tx, model.AdtySiteDomainRoleBaseURL))
	}
	if err := query.Find(&site).Error; err != nil || site.Id == 0 {
		return false, err
	}
	alias, err := adtyLegacyAPIHostTx(tx, &site, hasDomains)
	return alias == host, err
}

func adtyPlatformBindingTx(db *gorm.DB, role string) *gorm.DB {
	return db.Model(&model.AdtySiteDomain{}).Select("1").
		Where("site_id = adty_sites.id AND managed_by = ? AND role = ?", "platform", role)
}

// AdtySiteById 从缓存取站点（只读，调用方不要改返回值）；没有返回 nil。
func AdtySiteById(siteId int) *model.AdtySite {
	if siteId <= 0 {
		return nil
	}
	return loadAdtySiteSnapshot().byId[siteId]
}

// AdtySiteForUser 是用户所属的站点；主站用户、查不到用户或站点时返回 nil（11.3 的邮件链接用它）。
func AdtySiteForUser(userId int) *model.AdtySite {
	if userId <= 0 {
		return nil
	}
	user, err := model.GetUserMetadataCache(userId)
	if err != nil {
		return nil
	}
	return AdtySiteById(user.SiteId)
}

// AdtySiteAPIBaseURLForUser anchors signed media/artifact URLs to the task owner's site API domain.
// When userId > 0, subsite users never fall back to the main site if their site is unavailable.
func AdtySiteAPIBaseURLForUser(userId int, fallback *model.AdtySite) string {
	if userId > 0 {
		owner, err := model.GetUserMetadataCache(userId)
		if err != nil || owner == nil {
			return ""
		}
		if owner.SiteId > 0 {
			site := AdtySiteById(owner.SiteId)
			if site == nil {
				return ""
			}
			return strings.TrimRight(AdtySiteAPIBaseURL(site), "/")
		}
		return strings.TrimRight(AdtySiteAPIBaseURL(nil), "/")
	}
	return strings.TrimRight(AdtySiteAPIBaseURL(fallback), "/")
}

// AdtySiteContextKey 是 gin 上下文里当前站点的键（11.2 的中间件写入）。
const AdtySiteContextKey = "adty_site"

// AdtyCanonicalURLHost converts a URL host (with optional port, IP literal,
// percent-escaped UTF-8 host bytes, or UTS#46 Unicode/fullwidth characters)
// into a lowercase ASCII host. Returns ("", false) when empty or invalid.
func AdtyCanonicalURLHost(host string) (string, bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" {
		return "", false
	}
	unescaped, err := url.PathUnescape(host)
	if err != nil {
		return "", false
	}
	host = strings.TrimSpace(unescaped)
	if host == "" {
		return "", false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return strings.ToLower(addr.String()), true
	}
	ascii, err := idna.Lookup.ToASCII(host)
	if err != nil {
		return "", false
	}
	ascii = strings.ToLower(strings.TrimSpace(ascii))
	ascii = strings.TrimSuffix(ascii, ".")
	if ascii == "" || strings.HasPrefix(ascii, ".") || strings.HasSuffix(ascii, ".") || strings.Contains(ascii, "..") {
		return "", false
	}
	return ascii, true
}

// AdtyNormalizeHost 去掉端口、末尾的点，按 IDNA/UTS#46 规整并转小写。
func AdtyNormalizeHost(host string) string {
	if canonical, ok := AdtyCanonicalURLHost(host); ok {
		return canonical
	}
	host = strings.TrimSpace(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimRight(strings.ToLower(host), ".")
}

func hostOfURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return AdtyNormalizeHost(parsed.Host)
}

// AdtyIsDefaultServerAddressValue reports whether raw represents an unconfigured
// or loopback default ServerAddress (empty, localhost, 127.0.0.1, or ::1).
func AdtyIsDefaultServerAddressValue(raw string) bool {
	host := hostOfURL(raw)
	return host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// AdtyIsDefaultServerAddress reports whether ServerAddress is still at its
// unconfigured or localhost default (used to allow initial /setup on a fresh
// deployment before ServerAddress is configured — R1-013).
func AdtyIsDefaultServerAddress() bool {
	return AdtyIsDefaultServerAddressValue(system_setting.GetServerAddress())
}

// AdtyResolveInitialServerAddress resolves an operator-configured HTTPS origin
// from SESSION_COOKIE_TRUSTED_URL to seed ServerAddress during initial /setup
// when ServerAddress has not been configured to a non-default domain yet. It
// prefers an exact host match for requestHost and otherwise falls back to the
// first trusted origin (e.g. when /setup runs over an SSH loopback tunnel).
// Arbitrary unconfigured Host headers are never trusted.
func AdtyResolveInitialServerAddress(requestHost string) string {
	if !AdtyIsDefaultServerAddress() || len(common.SessionCookieTrustedURLs) == 0 {
		return ""
	}
	normalizedReqHost := AdtyNormalizeHost(requestHost)
	if normalizedReqHost != "" && !AdtyIsMainAPIHost(normalizedReqHost) {
		for _, trustedOrigin := range common.SessionCookieTrustedURLs {
			if host := hostOfURL(trustedOrigin); host == normalizedReqHost && !AdtyIsMainAPIHost(host) {
				return strings.TrimRight(strings.TrimSpace(trustedOrigin), "/")
			}
		}
	}
	for _, trustedOrigin := range common.SessionCookieTrustedURLs {
		if host := hostOfURL(trustedOrigin); host != "" && !AdtyIsMainAPIHost(host) {
			return strings.TrimRight(strings.TrimSpace(trustedOrigin), "/")
		}
	}
	return ""
}

// ValidateMainSiteDomainSeparation enforces that the main site's website host
// (ServerAddress) and dedicated API host (adty_site_setting.api_base_url) are
// strictly distinct whenever APIBaseURL is configured, and rejects invalid URLs
// with missing schemes or non-empty path/query/fragment/userinfo (R1-100).
func ValidateMainSiteDomainSeparation(serverAddress, apiBaseURL string) error {
	return validateMainSiteDomainSeparation(serverAddress, apiBaseURL, resellerSetting())
}

func validateMainSiteDomainSeparation(serverAddress, apiBaseURL string, cfg *adty_setting.ResellerSetting) error {
	serverRaw := strings.TrimSpace(serverAddress)
	var siteHost string
	if serverRaw != "" {
		parsedServer, err := url.Parse(serverRaw)
		if err != nil || (parsedServer.Scheme != "http" && parsedServer.Scheme != "https") || AdtyNormalizeHost(parsedServer.Host) == "" {
			return common.NewMessage("Enter a full URL starting with http:// or https://")
		}
		siteHost = AdtyNormalizeHost(parsedServer.Host)
	}
	if err := ValidateAdtyEdgeMainSiteAddress(serverAddress, cfg); err != nil {
		return err
	}
	apiRaw := strings.TrimSpace(apiBaseURL)
	if apiRaw == "" {
		return nil
	}
	parsedAPI, err := url.Parse(apiRaw)
	if err != nil || (parsedAPI.Scheme != "http" && parsedAPI.Scheme != "https") || AdtyNormalizeHost(parsedAPI.Host) == "" {
		return common.NewMessage("Enter a full URL starting with http:// or https://")
	}
	if parsedAPI.User != nil || (parsedAPI.Path != "" && parsedAPI.Path != "/") || parsedAPI.RawQuery != "" || parsedAPI.Fragment != "" {
		return common.NewMessage("API base URL must contain only scheme and host without path, query, or fragment")
	}
	apiHost := AdtyNormalizeHost(parsedAPI.Host)
	if siteHost != "" && apiHost == siteHost {
		return common.NewMessage("API base URL must use a different domain from the website server address")
	}
	if cfg != nil && cfg.EdgeMainSiteEnabled {
		if edgeMainHost := AdtyNormalizeHost(cfg.EdgeMainSiteHost); edgeMainHost != "" && apiHost == edgeMainHost {
			return common.NewMessage("API base URL must use a different domain from the main site edge hostname")
		}
	}
	return nil
}

// AdtyIsMainSiteHost 识别主站网站/首页域名（ServerAddress）。
// 主站网站域名只提供网页与控制台，禁止调用 AI 模型中转 API。
// 当 ServerAddress 仍处于全新安装默认值（空或回环地址）时，同时认可部署环境变量
// SESSION_COOKIE_TRUSTED_URL 中显式配置的可信 HTTPS 主站域名，避免初始化完成后被 404 锁死。
func AdtyIsMainSiteHost(host string) bool {
	host = AdtyNormalizeHost(host)
	if host == "" {
		return false
	}
	server := system_setting.GetServerAddress()
	if host == hostOfURL(server) {
		return true
	}
	return AdtyIsDefaultServerAddressValue(server) && adtyTrustedSetupHost(host) && !AdtyIsMainAPIHost(host)
}

func adtyTrustedSetupHost(host string) bool {
	return slices.ContainsFunc(common.SessionCookieTrustedURLs, func(origin string) bool {
		return host == hostOfURL(origin)
	})
}

// AdtyIsMainAPIHost 识别主站专用 API 调用域名（adty_site_setting.api_base_url）。
// 主站 API 域名与主站网站域名分离时，既提供全部 AI 模型中转 API，也允许完整打开首页与控制台。
func AdtyIsMainAPIHost(host string) bool {
	host = AdtyNormalizeHost(host)
	if host == "" {
		return false
	}
	apiHost := hostOfURL(adty_setting.GetSiteSetting().APIBaseURL)
	return apiHost != "" && host == apiHost
}

// AdtyIsMainHost 说明这是不是主站自己的主机名：主站网站域名（ServerAddress）或主站 API 域名（api_base_url）。
func AdtyIsMainHost(host string) bool {
	return AdtyIsMainSiteHost(host) || AdtyIsMainAPIHost(host)
}

// AdtyHostAllowsRelay 判断该 Host 是否允许调用 AI 模型中转 API（主站与分站统一规则）：
//   - 网站/首页域名绝对禁止调用模型中转 API；
//   - 主站仅当配置了独立于 ServerAddress 的 api_base_url 时，由该 API 域名承接模型中转；
//   - 分站仅由本站默认 API 域名（api-s<id>.<root>）或已激活的 role=base_url 自定义 API 域名承接。
func AdtyHostAllowsRelay(host string) bool {
	host = AdtyNormalizeHost(host)
	if host == "" {
		return false
	}
	if AdtyIsMainHost(host) {
		return AdtyIsMainAPIHost(host) && !AdtyIsMainSiteHost(host)
	}
	if !resellerSetting().Enabled {
		return false
	}
	route, err := adtySiteRouteForHost(model.DB, host)
	return err == nil && route.API && AdtySiteServesCustomers(route.Site)
}

// AdtyAPIKeyHostStatus checks the key owner's site against the trusted request
// Host. It resolves the host itself so every token-authenticated route is covered,
// including routes mounted without the site-context middleware.
func AdtyAPIKeyHostStatus(siteID int, host string) int {
	if AdtyIsMainHost(host) {
		if siteID == 0 {
			return 0
		}
		return http.StatusForbidden
	}
	if !resellerSetting().Enabled {
		return http.StatusNotFound
	}
	site, err := AdtySiteForHostWithError(host)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	if site == nil {
		return http.StatusNotFound
	}
	if !AdtySiteServesCustomers(site) || site.Id != siteID {
		return http.StatusForbidden
	}
	return 0
}

// AdtyIsCustomDomainHost reports an active custom hostname, not a platform subdomain.
func AdtyIsCustomDomainHost(host string) bool {
	host = AdtyNormalizeHost(host)
	if host == "" {
		return false
	}
	_, ok := loadAdtySiteSnapshot().byCustom[host]
	return ok
}

// AdtySiteForHost returns the site currently assigned to the host, if any.
func AdtySiteForHost(host string) *model.AdtySite {
	site, _ := AdtySiteForHostWithError(host)
	return site
}

// AdtySiteForHostWithError distinguishes a failed lookup (503) from a host
// that no longer serves any site (404).
func AdtySiteForHostWithError(host string) (*model.AdtySite, error) {
	route, err := adtySiteRouteForHost(model.DB, AdtyNormalizeHost(host))
	return route.Site, err
}

// AdtySiteRoute carries the site's identity and role from the same lookup.
// A nil Site means the host is not routed.
type AdtySiteRoute struct {
	Site   *model.AdtySite
	API    bool
	Custom bool
}

// The snapshot supplies site metadata, not permission to serve a hostname.
// Resolve the binding, site status and public brand in one statement, even for
// closed sites: a committed removal also revokes their redirects immediately.
func adtySiteRouteForHost(db *gorm.DB, host string) (AdtySiteRoute, error) {
	if host == "" {
		return AdtySiteRoute{}, nil
	}
	snapshot := loadAdtySiteSnapshot()
	if snapshot.loadErr != nil {
		return AdtySiteRoute{}, snapshot.loadErr
	}
	label, root, _ := strings.Cut(host, ".")
	apiID := adtyDefaultAPISiteID(label)
	role := model.AdtySiteDomainRoleSite
	if apiID != 0 {
		role = model.AdtySiteDomainRoleBaseURL
	}
	// Hostnames and subdomain labels are unique. Never filter the owner
	// lookup by status: a tombstone must mask both legacy fallbacks.
	owner := db.Model(&model.AdtySiteDomain{}).Select("site_id").Where("hostname = ?", host)
	website := db.Model(&model.AdtySite{}).Select("id").Where("subdomain = ? AND root_domain = ?", label, root)
	var row struct {
		model.AdtySiteDomain `gorm:"embedded"`
		SiteStatus           string
		Subdomain            string
		RootDomain           string
		Brand                string
		LegalDocs            string
		CloseExecuteAt       int64
	}
	err := db.Table("adty_sites").
		Select(`adty_sites.id AS site_id, adty_sites.status AS site_status, adty_sites.subdomain,
			adty_sites.root_domain, adty_sites.brand, adty_sites.legal_docs, adty_sites.close_execute_at,
			d.id, d.hostname, d.managed_by, d.role, d.status, d.desired_state`).
		Joins("LEFT JOIN adty_site_domains d ON d.site_id = adty_sites.id AND d.hostname = ?", host).
		Where("adty_sites.id = COALESCE((?), (?), ?)", owner, website, apiID).
		Where("d.id IS NOT NULL OR NOT EXISTS (?)", adtyPlatformBindingTx(db, role)).
		Find(&row).Error
	if err != nil || row.SiteId == 0 {
		return AdtySiteRoute{}, err
	}
	var site model.AdtySite
	if cached := snapshot.byId[row.SiteId]; cached != nil {
		site = *cached
	} else if err := db.Where("id = ?", row.SiteId).Find(&site).Error; err != nil || site.Id == 0 {
		return AdtySiteRoute{}, err
	}
	site.Status, site.Subdomain, site.RootDomain = row.SiteStatus, row.Subdomain, row.RootDomain
	site.Brand, site.LegalDocs, site.CloseExecuteAt = row.Brand, row.LegalDocs, row.CloseExecuteAt
	if row.Id != 0 {
		if !adtyDomainRoutesSite(&row.AdtySiteDomain, &site) {
			return AdtySiteRoute{}, nil
		}
		return AdtySiteRoute{Site: &site, API: row.Role == model.AdtySiteDomainRoleBaseURL, Custom: row.ManagedBy != "platform"}, nil
	}
	if host == AdtyNormalizeHost(AdtySiteDisplayHost(&site)) {
		return AdtySiteRoute{Site: &site}, nil
	}
	if apiID != site.Id || root != AdtyNormalizeHost(site.RootDomain) {
		return AdtySiteRoute{}, nil
	}
	// The indexed lookups above already ruled out an explicit binding or
	// website at this exact host. Only suffixes need the other candidates.
	alias := adtyLegacyAPIHost(&site, nil)
	if alias != host {
		alias, err = adtyLegacyAPIHostTx(db, &site, true)
		if err != nil || alias != host {
			return AdtySiteRoute{}, err
		}
	}
	return AdtySiteRoute{Site: &site, API: true}, nil
}

const adtyVerifiedSiteKey = "adty_verified_site"

// AdtySiteRouteForRequest shares the verified binding with public settings.
func AdtySiteRouteForRequest(c *gin.Context) (AdtySiteRoute, error) {
	host := AdtyNormalizeHost(c.Request.Host)
	route, err := adtySiteRouteForHost(model.DB.WithContext(c.Request.Context()), host)
	if route.Site != nil {
		c.Set(adtyVerifiedSiteKey, route.Site)
	}
	return route, err
}

// AdtyLiveSiteForRequest also handles callers without the routing middleware.
// A site passed through the ordinary context key alone is not authoritative.
func AdtyLiveSiteForRequest(c *gin.Context, siteID int) (*model.AdtySite, error) {
	if siteID <= 0 {
		return nil, nil
	}
	verified, _ := c.Get(adtyVerifiedSiteKey)
	site, _ := verified.(*model.AdtySite)
	if site == nil {
		route, err := AdtySiteRouteForRequest(c)
		if err != nil {
			return nil, err
		}
		site = route.Site
	}
	if site == nil || site.Id != siteID || (!AdtySiteServesCustomers(site) && site.Status != model.AdtySiteStatusClosed) {
		return nil, nil
	}
	return site, nil
}

// AdtyRejectSessionAPIStatus 判断这个 Host 能不能调用登录、注册、验证码和找回密码。
// 主站、还在服务的平台子域名和还在服务的自定义域名返回 0（自定义域名承接完整客户端体验）。
// 已关闭、已停止服务的站返回 403，数据库瞬时异常返回 503，其余 Host 返回 404。
func AdtyRejectSessionAPIStatus(host string) int {
	host = AdtyNormalizeHost(host)
	if host == "" || AdtyIsMainHost(host) || !resellerSetting().Enabled {
		return 0
	}
	site, err := AdtySiteForHostWithError(host)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	if site == nil {
		return http.StatusNotFound
	}
	if !AdtySiteServesCustomers(site) {
		return http.StatusForbidden
	}
	return 0
}

// AdtyRequestSiteID is the current request's site. The main site is 0.
// It uses the trusted host mapping already placed in the request context.
func AdtyRequestSiteID(c *gin.Context) int {
	if site := AdtySiteForRequest(c); site != nil {
		return site.Id
	}
	return 0
}

// AdtyIsDedicatedMainAPIHost reports whether host is the dedicated main-site
// API relay domain (api_base_url) when distinct from the main web console host.
func AdtyIsDedicatedMainAPIHost(host string) bool {
	return AdtyIsMainAPIHost(host) && !AdtyIsMainSiteHost(host)
}

// AdtyPlatformAdminHostAllowed enforces the R4-P1-12 dual-domain admin isolation
// boundary: platform admin / root workspaces are accessible ONLY on the main web
// console host (never on subsites and never on a dedicated main API host).
func AdtyPlatformAdminHostAllowed(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if AdtyRequestSiteID(c) != 0 {
		return false
	}
	if c.Request != nil && AdtyIsDedicatedMainAPIHost(c.Request.Host) {
		return false
	}
	return true
}

// AdtySiteForRequest 是当前请求的站点（11.2 的中间件放进上下文）；主站返回 nil。
// 只认站点表，不读 Host 头之外的东西（防 Host header injection，执行层决定 28）。
func AdtySiteForRequest(c *gin.Context) *model.AdtySite {
	if c == nil {
		return nil
	}
	value, ok := c.Get(AdtySiteContextKey)
	if !ok {
		return nil
	}
	site, _ := value.(*model.AdtySite)
	return site
}

// AdtySiteServesCustomers 说明站点现在对客户开放：active、paused、closing 都照常识别（11.2）。
func AdtySiteServesCustomers(site *model.AdtySite) bool {
	if site == nil {
		return false
	}
	switch site.Status {
	case model.AdtySiteStatusActive, model.AdtySiteStatusClosing:
		return true
	}
	return false
}

// AdtySiteBaseURL 是站点的平台子域名地址，不用自定义域名；nil 返回 ServerAddress。
// 协议跟主站 ServerAddress 一样（生产是 https）。邮件链接和支付跳回都用它（11.2、11.3）。
func AdtySiteBaseURL(site *model.AdtySite) string {
	main := strings.TrimRight(system_setting.GetServerAddress(), "/")
	if site == nil {
		return main
	}
	scheme := "https"
	if parsed, err := url.Parse(main); err == nil && parsed.Scheme != "" {
		scheme = parsed.Scheme
	}
	return scheme + "://" + AdtySiteDisplayHost(site)
}

// AdtySitePublicBaseURL 是「用户看得见的返回地址」：站点在服务并且绑了已激活的自定义域名时，
// 优先用自定义域名（站长的品牌门面），否则退回平台子域名。
//
// 支付返回与账号邮件使用这个地址，SEO 的 canonical 继续使用稳定的平台子域名。
func AdtySitePublicBaseURL(site *model.AdtySite) string {
	main := strings.TrimRight(system_setting.GetServerAddress(), "/")
	if site == nil {
		return main
	}
	if host := adtyPreferredCustomHost(site.Id); host != "" {
		scheme := "https"
		if parsed, err := url.Parse(main); err == nil && parsed.Scheme != "" {
			scheme = parsed.Scheme
		}
		return scheme + "://" + host
	}
	return AdtySiteBaseURL(site)
}

// adtyPreferredCustomHost 挑一个站点对外露出的自定义域名：只取用途是站点域名（role=site）的那些，
// 按创建顺序取第一个。API 地址域名（role=base_url）虽然也支持打开首页和控制台，但邮件链接与支付跳回优先指向网站域名（role=site）。
// 没有已激活的站点域名时返回空，调用方退回平台子域名。
func adtyPreferredCustomHost(siteID int) string {
	if siteID <= 0 || model.DB == nil {
		return ""
	}
	var binding model.AdtySiteDomain
	err := model.DB.Select("hostname").
		Where("site_id = ? AND role = ? AND managed_by <> ? AND status = ?", siteID, model.AdtySiteDomainRoleSite, "platform", model.AdtySiteDomainActive).
		Where("desired_state IN ? AND automation_state IN ?", []string{"", "serve"}, []string{"", "ready", "retry"}).
		Order("id").Limit(1).Find(&binding).Error
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(binding.Hostname))
}

// AdtySiteAPIBaseURL 返回客户调用模型的专用地址。
// 主站只返回独立配置的 api_base_url（未配置时为空，不回退到禁止调用模型的 ServerAddress）；
// 分站优先返回已激活的自定义 API 域名，其次返回就绪的平台默认 API 域名。
func AdtySiteAPIBaseURL(site *model.AdtySite) string {
	address, _ := AdtySiteAPIBaseURLWithError(site)
	return address
}

// AdtySiteAPIBaseURLWithError distinguishes no advertised endpoint from a
// failed lookup. Never publish a stale default when a binding was revoked.
func AdtySiteAPIBaseURLWithError(site *model.AdtySite) (string, error) {
	if site == nil {
		return adtyMainAPIBaseURL(system_setting.GetServerAddress(), adty_setting.GetSiteSetting().APIBaseURL), nil
	}
	var bindings []struct {
		model.AdtySiteDomain `gorm:"embedded"`
		RootDomain           string
	}
	err := model.DB.Table("adty_sites s").
		Select(`s.root_domain, d.site_id, d.hostname, d.managed_by, d.role, d.status, d.desired_state, d.automation_state`).
		Joins("LEFT JOIN adty_site_domains d ON d.site_id = s.id AND d.role = ?", model.AdtySiteDomainRoleBaseURL).
		Where("s.id = ?", site.Id).Order("d.id").Find(&bindings).Error
	if err != nil || len(bindings) == 0 {
		return "", err
	}
	var host string
	var hasPlatform bool
	for i := range bindings {
		binding := &bindings[i].AdtySiteDomain
		if binding.ManagedBy == "platform" {
			hasPlatform = true
			if adtyDomainRoutesSite(binding, site) {
				host = AdtyNormalizeHost(binding.Hostname)
			}
			continue
		}
		if adtyDomainRoutesSite(binding, site) && (binding.AutomationState == "" || binding.AutomationState == "ready" || binding.AutomationState == "retry") {
			return adtyScheme() + "://" + AdtyNormalizeHost(binding.Hostname), nil
		}
	}
	if !hasPlatform {
		legacy := &model.AdtySite{Id: site.Id, RootDomain: bindings[0].RootDomain}
		host, err = adtyLegacyAPIHostTx(model.DB, legacy, true)
		if err != nil {
			return "", err
		}
	}
	if host == "" {
		return "", nil
	}
	return adtyScheme() + "://" + host, nil
}

func adtyMainAPIBaseURL(server, apiBase string) string {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" || hostOfURL(apiBase) == hostOfURL(server) {
		return ""
	}
	return apiBase
}

// adtyScheme 跟主站 ServerAddress 用同一个协议（生产是 https）。
func adtyScheme() string {
	if parsed, err := url.Parse(strings.TrimRight(system_setting.GetServerAddress(), "/")); err == nil && parsed.Scheme != "" {
		return parsed.Scheme
	}
	return "https"
}

// IsAdtyReferralEnabledForSite reports whether referral/invite commissions are currently enabled for siteID.
// Main site (siteID == 0): checks adty_setting.GetReferralSetting().Enabled.
// Subsite (siteID > 0): checks site is active (not closed) and adty_site_referral_rates has enabled=true
// with either a positive site rate or at least one active affiliate carrying a positive rate_override.
func IsAdtyReferralEnabledForSite(siteID int) bool {
	if siteID < 0 {
		return false
	}
	if siteID == 0 {
		return adty_setting.GetReferralSetting().Enabled
	}
	if model.DB == nil {
		return false
	}
	var site model.AdtySite
	if err := model.DB.Select("id", "status").Where("id = ?", siteID).Limit(1).Find(&site).Error; err != nil || site.Id == 0 {
		return false
	}
	if !AdtySiteServesCustomers(&site) {
		return false
	}
	rate, rateFound, rateErr := model.GetAdtySiteReferralRate(model.DB, siteID)
	if rateErr != nil || !rateFound || !rate.Enabled {
		return false
	}
	if rate.Rate.IsPositive() {
		return true
	}
	hasAffTable, err := model.AdtyTableExists(model.DB, &model.ReferralAffiliate{})
	if err != nil {
		common.SysError(common.LogText("check site referral affiliate table: %s", err.Error()))
		return false
	}
	if !hasAffTable {
		return false
	}
	var overrides []model.ReferralAffiliate
	if err := model.DB.Select("rate_override").
		Where("site_id = ? AND status <> ? AND rate_override IS NOT NULL", siteID, model.AdtySiteAffiliateStatusDisabled).
		Find(&overrides).Error; err != nil {
		return false
	}
	return slices.ContainsFunc(overrides, func(aff model.ReferralAffiliate) bool {
		return aff.RateOverride != nil && aff.RateOverride.IsPositive()
	})
}

// AdtyPublicReferralInfo is the public non-sensitive referral summary exposed in GET /api/status
// so white-label documentation automatically reflects live main-site and subsite commission rules.
type AdtyPublicReferralInfo struct {
	Enabled              bool                   `json:"enabled"`
	DefaultRatePercent   string                 `json:"default_rate_percent,omitempty"`
	FreezeDays           int                    `json:"freeze_days"`
	MinWithdrawUSD       string                 `json:"min_withdraw_usd,omitempty"`
	USDTNetworkFees      common.USDTNetworkFees `json:"usdt_network_fees"`
	WithdrawMethods      []string               `json:"withdraw_methods"`
	WithdrawUSDTNetworks []string               `json:"withdraw_usdt_networks"`
}

func formatAdtyPublicDecimal(d decimal.Decimal) string {
	s := d.String()
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	return s
}

// AdtyPublicReferralInfoForSite returns the public referral summary for siteID.
// Main site (siteID == 0) stores DefaultRate as percentage (10 = 10%);
// subsite (siteID > 0) stores AdtySiteReferralRate.Rate as fraction (0.10 = 10%).
func AdtyPublicReferralInfoForSite(siteID int) AdtyPublicReferralInfo {
	empty := AdtyPublicReferralInfo{
		Enabled:              false,
		WithdrawMethods:      []string{},
		WithdrawUSDTNetworks: []string{},
	}
	if siteID < 0 {
		return empty
	}
	if siteID == 0 {
		cfg := adty_setting.GetReferralSetting()
		if cfg == nil || !cfg.Enabled {
			return empty
		}
		info := AdtyPublicReferralInfo{
			Enabled:              true,
			FreezeDays:           adty_setting.EffectiveReferralFreezeDays(),
			WithdrawMethods:      []string{},
			WithdrawUSDTNetworks: []string{},
		}
		if cfg.DefaultRate != nil && cfg.DefaultRate.IsPositive() {
			info.DefaultRatePercent = formatAdtyPublicDecimal(cfg.DefaultRate.Decimal)
		}
		hasPositiveCNYRate := false
		if rawRate := strings.TrimSpace(cfg.WithdrawCNYRate); rawRate != "" {
			if parsed, err := decimal.NewFromString(rawRate); err == nil && parsed.IsPositive() {
				hasPositiveCNYRate = true
			}
		}
		methods, networks := cfg.UsableWithdrawConfig(hasPositiveCNYRate)
		if methods != nil {
			info.WithdrawMethods = methods
		}
		if networks != nil {
			info.WithdrawUSDTNetworks = networks
		}
		if cfg.MinWithdrawUSD != nil && cfg.MinWithdrawUSD.IsPositive() && len(info.WithdrawMethods) > 0 {
			info.MinWithdrawUSD = formatAdtyPublicDecimal(cfg.MinWithdrawUSD.Decimal)
		}
		if slices.Contains(info.WithdrawMethods, adty_setting.ReferralWithdrawMethodUSDT) {
			info.USDTNetworkFees = cfg.EffectiveUSDTNetworkFees()
		}
		return info
	}
	if model.DB == nil {
		return empty
	}
	var site model.AdtySite
	if err := model.DB.Where("id = ?", siteID).Limit(1).Find(&site).Error; err != nil || site.Id == 0 {
		return empty
	}
	if !AdtySiteServesCustomers(&site) {
		return empty
	}
	rate, rateFound, rateErr := model.GetAdtySiteReferralRate(model.DB, siteID)
	if rateErr != nil || !rateFound || !rate.Enabled {
		return empty
	}
	enabled := rate.Rate.IsPositive()
	if !enabled {
		hasAffTable, tblErr := model.AdtyTableExists(model.DB, &model.ReferralAffiliate{})
		if tblErr != nil {
			common.SysError(common.LogText("check public referral affiliate table: %s", tblErr.Error()))
		} else if hasAffTable {
			var overrides []model.ReferralAffiliate
			if err := model.DB.Select("rate_override").
				Where("site_id = ? AND status <> ? AND rate_override IS NOT NULL", siteID, model.AdtySiteAffiliateStatusDisabled).
				Find(&overrides).Error; err == nil {
				enabled = slices.ContainsFunc(overrides, func(aff model.ReferralAffiliate) bool {
					return aff.RateOverride != nil && aff.RateOverride.IsPositive()
				})
			}
		}
	}
	if !enabled {
		return empty
	}
	info := AdtyPublicReferralInfo{
		Enabled:              true,
		FreezeDays:           int(effectiveSiteInviteObservationDays(site.MarketingPolicy)),
		WithdrawMethods:      []string{},
		WithdrawUSDTNetworks: []string{},
	}
	if rate.Rate.IsPositive() {
		info.DefaultRatePercent = formatAdtyPublicDecimal(rate.Rate.Mul(decimal.NewFromInt(100)))
	}
	methods, networks := usableSiteInviteWithdrawConfig(site.MarketingPolicy)
	if methods != nil {
		info.WithdrawMethods = methods
	}
	if networks != nil {
		info.WithdrawUSDTNetworks = networks
	}
	if site.MarketingPolicy.MinUSD != nil && site.MarketingPolicy.MinUSD.IsPositive() && len(info.WithdrawMethods) > 0 {
		info.MinWithdrawUSD = formatAdtyPublicDecimal(*site.MarketingPolicy.MinUSD)
	}
	if slices.Contains(info.WithdrawMethods, adty_setting.ReferralWithdrawMethodUSDT) {
		info.USDTNetworkFees = site.MarketingPolicy.InviteNetworkFees()
	}
	return info
}

// AdtyOverrideStatus 在 /api/status 末尾调用（controller/misc.go）：当前请求是分站时，换成分站的站名、Logo、
// 地址，并清掉主站页脚与公告。
// Turnstile 继续用全局 site key，不在这里查 widget。
// 它只读请求上下文和进程内站点：不查库，也不拿 OptionMap 的锁。所以调用点在锁内锁外都对——
// 现在 GetStatus 在拼响应之前就放掉了配置读锁（ISS-R4-0123）。
func AdtyOverrideStatus(c *gin.Context, data map[string]any) {
	site := AdtySiteForRequest(c)
	if site == nil {
		return
	}
	brand := AdtyBrandFor(site)
	legal, legalErr := AdtySiteLegalForWithError(site)
	data["system_name"] = brand.Name
	data["logo"] = brand.LogoURL
	data["site_title"] = brand.Title
	data["favicon"] = brand.FaviconURL
	delete(data, "theme_color")
	if legalErr != nil {
		data["user_agreement_enabled"] = true
		data["privacy_policy_enabled"] = false
	} else {
		data["user_agreement_enabled"] = AdtyHasLegalText(legal.UserAgreement)
		data["privacy_policy_enabled"] = AdtyHasLegalText(legal.PrivacyPolicy)
	}
	data["server_address"] = AdtySiteAPIBaseURL(site)
	sitePayload := map[string]any{"id": site.Id, "status": site.Status, "subdomain": site.Subdomain}
	if site.Status == model.AdtySiteStatusClosing {
		if site.CloseExecuteAt > 0 {
			sitePayload["close_execute_at"] = site.CloseExecuteAt
		}
		rev := site.CloseRevision
		if rev <= 0 && site.CloseExecuteAt > 0 {
			rev = 1
		}
		if rev > 0 {
			sitePayload["close_revision"] = rev
		}
		if mainURL := AdtySitePublicBaseURL(nil); mainURL != "" {
			sitePayload["main_site_url"] = mainURL
		}
	}
	data["adty_site"] = sitePayload
	authCfg := AdtySiteAuthConfigFor(site)
	data["password_login_enabled"] = authCfg.PasswordLoginEnabled
	data["register_enabled"] = authCfg.RegisterEnabled
	data["password_register_enabled"] = authCfg.PasswordRegisterEnabled
	data["email_verification"] = authCfg.EmailVerificationEnabled
	data["faq_enabled"] = false
	for _, key := range []string{"footer_html", "wechat_qrcode", "docs_link"} {
		data[key] = ""
	}
	if brand.DocsURL != "" {
		data["docs_link"] = brand.DocsURL
	}
	for _, key := range []string{"chats", "api_info", "faq"} {
		data[key] = []any{}
	}
	if data["announcements"] == nil {
		data["announcements"] = []any{}
	}
}

// AdtySiteLoginAllowedForUser 在已加载 *model.User 的入口强制站点域名登录绑定：
// 即使分站总开关关闭，仍拒绝既有分站客户（site_id > 0）和分站员工（staff_site_id > 0）在主站登录，
// 同时对普通主站用户保持零额外 SQL 查询。
func AdtySiteLoginAllowedForUser(c *gin.Context, user *model.User) bool {
	if user == nil || user.Id <= 0 {
		return false
	}
	if !adtySessionHostAllowed(c) {
		return false
	}
	if !resellerSetting().Enabled {
		return user.SiteId == 0 && user.StaffSiteId == 0
	}
	return AdtySiteLoginAllowed(c, user.Id)
}

// AdtySiteLoginAllowed 按 A.15 / DEC-023 始终强制站点域名登录绑定：
// 主站用户只能在主站登录，分站客户与分站员工只能在所属分站登录，站长可在主站或本人服务中分站登录。
// 只在建会话的入口调用（密码、二次验证），API 令牌不受影响。
// 分站功能关闭时仍拒绝已有分站归属（site_id > 0 或 staff_site_id > 0）的账号在主站登录。
func AdtySiteLoginAllowed(c *gin.Context, userId int) bool {
	if !adtySessionHostAllowed(c) {
		return false
	}
	cfg := resellerSetting()
	var users []model.User
	if err := model.DB.Select("id", "site_id", "staff_site_id").Where("id = ?", userId).Limit(1).Find(&users).Error; err != nil || len(users) == 0 {
		return false
	}
	if !cfg.Enabled {
		return users[0].SiteId == 0 && users[0].StaffSiteId == 0
	}
	current := 0
	var reqSite *model.AdtySite
	if site := AdtySiteForRequest(c); site != nil {
		reqSite = site
		current = site.Id
	}
	if users[0].StaffSiteId > 0 {
		if current != users[0].StaffSiteId {
			return false
		}
		var staffSite model.AdtySite
		if err := model.DB.Select("id", "owner_user_id", "status").First(&staffSite, users[0].StaffSiteId).Error; err != nil || !AdtySiteServesCustomers(&staffSite) {
			return false
		}
		var owner model.User
		if err := model.DB.Select("id", "status", "staff_site_id").First(&owner, staffSite.OwnerUserId).Error; err != nil || owner.Status != common.UserStatusEnabled || owner.StaffSiteId != 0 {
			return false
		}
		var staffCount int64
		if err := model.DB.Model(&model.AdtySiteStaff{}).Where("user_id = ? AND site_id = ? AND owner_user_id = ? AND status = ?", userId, staffSite.Id, staffSite.OwnerUserId, "enabled").Count(&staffCount).Error; err != nil || staffCount == 0 {
			return false
		}
		return users[0].SiteId == current
	}
	if reqSite != nil && users[0].SiteId == 0 && reqSite.OwnerUserId == userId && AdtySiteServesCustomers(reqSite) {
		return true
	}
	// NEW-P1-07 / A.10.1 / A.16.6: Active/closing subsite owners are restricted
	// to their own subsite domain (site_login_only=true) and cannot log in on the
	// main site domain; archived (closed) owners log in on the main site.
	if current == 0 && users[0].SiteId == 0 {
		hasSiteTable, tblErr := model.AdtyTableExists(model.DB, &model.AdtySite{})
		if tblErr != nil {
			return false
		}
		if hasSiteTable {
			var openOwnedCount int64
			if err := model.DB.Model(&model.AdtySite{}).
				Where("owner_user_id = ? AND status IN ?", userId, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).
				Count(&openOwnedCount).Error; err != nil {
				return false
			}
			if openOwnedCount > 0 {
				return false
			}
		}
	}
	return users[0].SiteId == current
}

// adtySessionHostAllowed 拒绝在已关停分站的主机上建立会话。自定义域名和平台子域名一样，
// 站点还在服务时都可以登录和二次验证；站点关掉后两种主机都拒绝。
// 每次校验权威数据库状态，防止多实例旧缓存放行已关站登录，DB 异常 fail-closed。
func adtySessionHostAllowed(c *gin.Context) bool {
	if c == nil || c.Request == nil || !resellerSetting().Enabled {
		return true
	}
	host := AdtyNormalizeHost(c.Request.Host)
	if host == "" || AdtyIsMainHost(host) {
		return true
	}
	site, err := AdtySiteForHostWithError(host)
	if err != nil || site == nil {
		return false
	}
	return AdtySiteServesCustomers(site)
}

// AdtyRegisterSiteId 决定新注册用户归哪个站（11.2）：当前站点 active 或 paused 时归这个站；
// 主站返回 0。closing 的站已经通知客户要关了，不再接受注册（ok 为 false）。
func AdtyRegisterSiteId(c *gin.Context) (siteId int, ok bool) {
	site := AdtySiteForRequest(c)
	if site == nil {
		return 0, true
	}
	switch site.Status {
	case model.AdtySiteStatusActive:
		return site.Id, true
	}
	return 0, false
}

// AdtyMainLegalConsentRequired is true when the main site has published an
// agreement or privacy policy that registration must accept and record.
func AdtyMainLegalConsentRequired() bool {
	return AdtyMainLegalDocEnabled("user-agreement") || AdtyMainLegalDocEnabled("privacy-policy")
}

// AdtyRecordSiteCustomerTx 在事务内原子写入或恢复分站客户关系（与 users.site_id 及客户条款版本一致）。
// 对同一 (userId, siteId) 幂等，支持注册事务内直接调用或事后补偿恢复。
func AdtyRecordSiteCustomerTx(tx *gorm.DB, userId, siteId int, ipHash, deviceHash, termsVersion string) error {
	var riskFlag, riskReason string
	if ipHash != "" || deviceHash != "" {
		riskFlag, riskReason = adtyCheckSiteCustomerRisk(siteId, userId, ipHash, deviceHash)
	}
	return adtyRecordSiteCustomerWithRiskTx(tx, userId, siteId, termsVersion, riskFlag, riskReason)
}

func adtyRecordSiteCustomerWithRiskTx(tx *gorm.DB, userId, siteId int, termsVersion, riskFlag, riskReason string) error {
	if tx == nil {
		tx = model.DB
	}
	if tx == nil || userId <= 0 || siteId <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	now := time.Now().Unix()
	termsVersion = strings.TrimSpace(termsVersion)
	var existing []model.AdtySiteCustomer
	if err := model.AdtyLockForUpdate(tx).Where("user_id = ?", userId).Limit(1).Find(&existing).Error; err != nil {
		return err
	}
	if len(existing) > 0 {
		row := existing[0]
		if row.SiteId != siteId && row.Status != model.AdtySiteCustomerArchived {
			return common.NewMessage("Customer already belongs to another site")
		}
		updates := map[string]any{
			"site_id":     siteId,
			"status":      "active",
			"archived_at": 0,
		}
		if row.JoinedAt <= 0 {
			updates["joined_at"] = now
		}
		if termsVersion != "" && row.TermsVersion != termsVersion {
			updates["terms_version"] = termsVersion
			updates["terms_at"] = now
		}
		if riskFlag != "" && row.RiskFlag == "" {
			updates["risk_flag"] = riskFlag
			updates["risk_reason"] = riskReason
		}
		return tx.Model(&model.AdtySiteCustomer{}).Where("user_id = ?", row.UserId).Updates(updates).Error
	}
	customer := model.AdtySiteCustomer{
		UserId:       userId,
		SiteId:       siteId,
		Status:       "active",
		JoinedAt:     now,
		TermsVersion: termsVersion,
		RiskFlag:     riskFlag,
		RiskReason:   riskReason,
	}
	if termsVersion != "" {
		customer.TermsAt = now
	}
	return tx.Create(&customer).Error
}

// AdtyEnsureSiteCustomer 确保分站账号对应的 AdtySiteCustomer 关系持久落库；
// 若写入失败，留下可追踪的官方审计记录并返回错误，此时 AdtySiteTermsStatus 保持 fail-closed 拦截。
func AdtyEnsureSiteCustomer(userId, siteId int, ipHash, deviceHash, termsVersion string) error {
	if userId <= 0 || siteId <= 0 || model.DB == nil {
		return common.NewMessage("Invalid parameters")
	}
	var riskFlag, riskReason string
	if ipHash != "" || deviceHash != "" {
		riskFlag, riskReason = adtyCheckSiteCustomerRisk(siteId, userId, ipHash, deviceHash)
	}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		return adtyRecordSiteCustomerWithRiskTx(tx, userId, siteId, termsVersion, riskFlag, riskReason)
	})
	if err != nil {
		sID := siteId
		username := ""
		actorRole := common.RoleCommonUser
		if u, uErr := model.GetUserById(userId, false); uErr == nil && u != nil {
			username = u.Username
			if u.Role > 0 {
				actorRole = u.Role
			}
		}
		if auditErr := model.WriteDurableOfficialAuditLog(nil, model.OfficialAuditWrite{
			UserId:     userId,
			Username:   username,
			ActorRole:  actorRole,
			SiteID:     &sID,
			ObjectType: "site_customer",
			ObjectID:   fmt.Sprintf("%d:%d", siteId, userId),
			Action:     "adty.site.customer_relation_recovery_needed",
			Category:   model.AuditCategoryOperation,
			Content:    "site customer relation persistence failed; account remains terms-gated until recovered",
			After: map[string]any{
				"user_id":       userId,
				"site_id":       siteId,
				"terms_version": strings.TrimSpace(termsVersion),
				"error":         err.Error(),
			},
			Result:  model.AuditResultFailure,
			Success: false,
		}); auditErr != nil {
			common.SysLog(common.LogText("site customer relation recovery audit write failed: %s", auditErr.Error()))
		}
		return err
	}
	return nil
}

// AdtyRecordSiteCustomer 在分站注册后写客户行（和 users.site_id 同步）。
// 若写入失败，记错误日志与可追踪审计，且缺失客户关系在 AdtySiteTermsStatus 中保持拦截，绝不当作免签放行。
func AdtyRecordSiteCustomer(userId, siteId int, ipHash, deviceHash, termsVersion string) {
	if err := AdtyEnsureSiteCustomer(userId, siteId, ipHash, deviceHash, termsVersion); err != nil {
		common.SysError(common.LogText("record site customer failed user=%d site=%d: %s", userId, siteId, err.Error()))
	}
}
