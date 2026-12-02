package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

const adtyEdgeAPISubdomainRegex = `^api-s[0-9]+(-[0-9]+)?\.`

var (
	adtyEdgeAPISubdomainRe            = regexp.MustCompile(adtyEdgeAPISubdomainRegex)
	adtyEdgeManifestHostnameRe        = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	adtyEdgeManifestPullWriteInterval = 60 * time.Second
)

func adtyIsValidEdgeManifestHostname(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return h != "" && len(h) <= 253 && adtyEdgeManifestHostnameRe.MatchString(h) && !adty_setting.IsReservedOrPlaceholderDomain(h)
}

// AdtyEdgeMatchesETag checks whether an If-None-Match header matches version.
func AdtyEdgeMatchesETag(header, version string) bool {
	header = strings.TrimSpace(header)
	if header == "" || version == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(part)
		tag = strings.TrimPrefix(tag, "W/")
		tag = strings.Trim(tag, `"`)
		if tag == version {
			return true
		}
	}
	return false
}

// AdtyEdgeManifestWildcardCert is one wildcard certificate delivered to edge nodes.
type AdtyEdgeManifestWildcardCert struct {
	RootDomain string `json:"root_domain"`
	CertName   string `json:"cert_name"`
	CertPEM    string `json:"cert_pem"`
	KeyPEM     string `json:"key_pem"`
	NotAfter   int64  `json:"not_after"`
}

// AdtyEdgeManifestCustomDomain describes how an edge node routes one custom website domain.
type AdtyEdgeManifestCustomDomain struct {
	Hostname   string `json:"hostname"`
	Mode       string `json:"mode"`                 // serve | redirect_only
	Action     string `json:"action"`               // terminate | passthrough_cf
	IsMainSite bool   `json:"is_main_site"`         // true only for main site host; false for reseller custom domains
	OriginSNI  string `json:"origin_sni,omitempty"` // optional upstream TLS SNI override (defaults to fallback_origin)
	CertPEM    string `json:"cert_pem,omitempty"`
	KeyPEM     string `json:"key_pem,omitempty"`
	NotAfter   int64  `json:"not_after,omitempty"`
}

// AdtyEdgeManifest is the canonical state consumed by mainland edge nodes.
type AdtyEdgeManifest struct {
	Version                        string                         `json:"version"`
	GeneratedAt                    int64                          `json:"generated_at"`
	EdgeMainlandEnabled            bool                           `json:"edge_mainland_enabled"`
	PlatformRootDomains            []string                       `json:"platform_root_domains"`
	PlatformSubdomainsEnforced     bool                           `json:"platform_subdomains_enforced"`
	PlatformSubdomains             []string                       `json:"platform_subdomains"`
	RedirectOnlyPlatformSubdomains []string                       `json:"redirect_only_platform_subdomains,omitempty"`
	MainSiteHost                   string                         `json:"main_site_host,omitempty"`
	RejectedHosts                  []string                       `json:"rejected_hosts,omitempty"`
	APISubdomainRegex              string                         `json:"api_subdomain_regex"`
	FallbackOrigin                 string                         `json:"fallback_origin"`
	CloudflareCnameTarget          string                         `json:"cloudflare_cname_target"`
	DomainMainlandTarget           string                         `json:"domain_mainland_target"`
	EdgeNodeIPs                    []string                       `json:"edge_node_ips"`
	WildcardCerts                  []AdtyEdgeManifestWildcardCert `json:"wildcard_certs"`
	WildcardDegradedRoots          []string                       `json:"wildcard_degraded_roots,omitempty"`
	CustomDomains                  []AdtyEdgeManifestCustomDomain `json:"custom_domains"`
}

// AdtyEdgeNodePullState records the most recent manifest fetch from one edge node IP.
type AdtyEdgeNodePullState struct {
	PulledAt int64  `json:"pulled_at"`
	Version  string `json:"version"`
}

// AdtyEdgeManifestPullState records the most recent successful manifest fetch by edge nodes.
type AdtyEdgeManifestPullState struct {
	PulledAt int64                            `json:"pulled_at"`
	ClientIP string                           `json:"client_ip"`
	Version  string                           `json:"version"`
	Nodes    map[string]AdtyEdgeNodePullState `json:"nodes,omitempty"`
}

var (
	adtyEdgeManifestPullMu         sync.Mutex
	adtyEdgeManifestPullThrottle   = map[string]AdtyEdgeNodePullState{}
	adtyEdgeBadCertMu              sync.RWMutex
	adtyEdgeBadCertKeyFingerprints = map[string]struct{}{}
)

const adtyEdgeMaxBadCertCacheEntries = 2048

func adtyEdgeBadCertCacheKey(cert *model.AdtyEdgeCert) string {
	if cert == nil {
		return ""
	}
	// Mix CryptoSecret digest so rotating/fixing CRYPTO_SECRET automatically re-tries decryption.
	secretSum := sha256.Sum256([]byte(common.CryptoSecret))
	keySum := sha256.Sum256([]byte(cert.KeyEncrypted))
	return fmt.Sprintf("%d:%s:%x:%x", cert.Id, cert.CertName, keySum[:12], secretSum[:6])
}

func adtyEdgeIsKnownBadCert(cert *model.AdtyEdgeCert) bool {
	key := adtyEdgeBadCertCacheKey(cert)
	if key == "" {
		return false
	}
	adtyEdgeBadCertMu.RLock()
	_, exists := adtyEdgeBadCertKeyFingerprints[key]
	adtyEdgeBadCertMu.RUnlock()
	return exists
}

func adtyEdgeMarkBadCert(cert *model.AdtyEdgeCert) {
	key := adtyEdgeBadCertCacheKey(cert)
	if key == "" {
		return
	}
	adtyEdgeBadCertMu.Lock()
	if len(adtyEdgeBadCertKeyFingerprints) >= adtyEdgeMaxBadCertCacheEntries {
		clear(adtyEdgeBadCertKeyFingerprints)
	}
	adtyEdgeBadCertKeyFingerprints[key] = struct{}{}
	adtyEdgeBadCertMu.Unlock()
}

// SaveAdtyEdgeState upserts one JSON-serialized operational state blob into options.
func SaveAdtyEdgeState(key string, payload any, now time.Time) error {
	if model.DB == nil {
		return nil
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	return model.WriteAdtyEdgeStateRow(model.DB, model.AdtyEdgeState{
		StateKey:  strings.TrimSpace(key),
		Value:     string(encoded),
		UpdatedAt: now.Unix(),
	})
}

// LoadAdtyEdgeState reads one JSON-serialized operational state blob from options.
func LoadAdtyEdgeState(key string, out any) (bool, error) {
	if model.DB == nil {
		return false, nil
	}
	row, found, err := model.ReadAdtyEdgeStateRow(model.DB, key)
	if err != nil || !found || row == nil || strings.TrimSpace(row.Value) == "" {
		return false, err
	}
	if err := common.Unmarshal([]byte(row.Value), out); err != nil {
		return false, err
	}
	return true, nil
}

// RecordAdtyEdgeManifestPull persists the last pull timestamp/IP/version and per-node pull map
// inside a row-locked transaction so concurrent multi-replica edge pulls never clobber each other.
// Repeated 304 polls from the same IP with an unchanged version within adtyEdgeManifestPullWriteInterval
// are throttled in-memory to avoid unnecessary DB write amplification on hot edge poll paths.
func RecordAdtyEdgeManifestPull(now time.Time, clientIP, version string) {
	ip := strings.TrimSpace(clientIP)
	ver := strings.TrimSpace(version)
	nowUnix := now.Unix()

	adtyEdgeManifestPullMu.Lock()
	if ip != "" && adtyEdgeManifestPullWriteInterval > 0 {
		if prevNode, exists := adtyEdgeManifestPullThrottle[ip]; exists && prevNode.Version == ver &&
			nowUnix-prevNode.PulledAt >= 0 && nowUnix-prevNode.PulledAt < int64(adtyEdgeManifestPullWriteInterval.Seconds()) {
			adtyEdgeManifestPullMu.Unlock()
			return
		}
	}
	adtyEdgeManifestPullMu.Unlock()

	if model.DB == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var wrote bool
	err := model.DB.WithContext(writeCtx).Transaction(func(tx *gorm.DB) error {
		row, found, err := model.LockAdtyEdgeStateRow(tx, model.AdtyEdgeStateKeyManifestPull)
		if err != nil {
			return err
		}
		var state AdtyEdgeManifestPullState
		if found && strings.TrimSpace(row.Value) != "" {
			if err := common.Unmarshal([]byte(row.Value), &state); err != nil {
				state = AdtyEdgeManifestPullState{}
			}
		}
		if state.Nodes == nil {
			state.Nodes = make(map[string]AdtyEdgeNodePullState)
		}
		if state.ClientIP != "" && state.PulledAt > 0 {
			if _, exists := state.Nodes[state.ClientIP]; !exists {
				state.Nodes[state.ClientIP] = AdtyEdgeNodePullState{
					PulledAt: state.PulledAt,
					Version:  state.Version,
				}
			}
		}
		if ip != "" && adtyEdgeManifestPullWriteInterval > 0 {
			if prevNode, exists := state.Nodes[ip]; exists && prevNode.Version == ver &&
				state.ClientIP == ip && state.Version == ver &&
				nowUnix-prevNode.PulledAt >= 0 && nowUnix-prevNode.PulledAt < int64(adtyEdgeManifestPullWriteInterval.Seconds()) {
				return nil
			}
		}
		state.PulledAt = nowUnix
		state.ClientIP = ip
		state.Version = ver
		if ip != "" {
			state.Nodes[ip] = AdtyEdgeNodePullState{
				PulledAt: nowUnix,
				Version:  ver,
			}
		}
		// Prune stale per-node entries older than 7 days and cap map size at 64.
		cutoff := now.Add(-7 * 24 * time.Hour).Unix()
		for nodeIP, info := range state.Nodes {
			if nodeIP != ip && info.PulledAt < cutoff {
				delete(state.Nodes, nodeIP)
			}
		}
		if len(state.Nodes) > 64 {
			type pair struct {
				ip       string
				pulledAt int64
			}
			items := make([]pair, 0, len(state.Nodes))
			for nodeIP, info := range state.Nodes {
				items = append(items, pair{ip: nodeIP, pulledAt: info.PulledAt})
			}
			slices.SortFunc(items, func(a, b pair) int {
				if a.pulledAt == b.pulledAt {
					return strings.Compare(a.ip, b.ip)
				}
				if a.pulledAt > b.pulledAt {
					return -1
				}
				return 1
			})
			trimmed := make(map[string]AdtyEdgeNodePullState, 64)
			for _, item := range items[:64] {
				trimmed[item.ip] = state.Nodes[item.ip]
			}
			state.Nodes = trimmed
		}
		encoded, err := common.Marshal(state)
		if err != nil {
			return err
		}
		if err := model.WriteAdtyEdgeStateRow(tx, model.AdtyEdgeState{
			StateKey:  model.AdtyEdgeStateKeyManifestPull,
			Value:     string(encoded),
			UpdatedAt: nowUnix,
		}); err != nil {
			return err
		}
		wrote = true
		return nil
	})
	if err != nil {
		common.SysError(common.LogText("record edge manifest pull failed: %s", err.Error()))
		return
	}
	if wrote && ip != "" {
		adtyEdgeManifestPullMu.Lock()
		if len(adtyEdgeManifestPullThrottle) >= 256 {
			clear(adtyEdgeManifestPullThrottle)
		}
		adtyEdgeManifestPullThrottle[ip] = AdtyEdgeNodePullState{PulledAt: nowUnix, Version: ver}
		adtyEdgeManifestPullMu.Unlock()
	}
}

// GetAdtyEdgeManifestPullState returns the latest recorded edge manifest pull, or nil if never pulled.
func GetAdtyEdgeManifestPullState() (*AdtyEdgeManifestPullState, error) {
	var state AdtyEdgeManifestPullState
	ok, err := LoadAdtyEdgeState(model.AdtyEdgeStateKeyManifestPull, &state)
	if err != nil || !ok {
		return nil, err
	}
	if state.Nodes == nil && state.ClientIP != "" && state.PulledAt > 0 {
		state.Nodes = map[string]AdtyEdgeNodePullState{
			state.ClientIP: {
				PulledAt: state.PulledAt,
				Version:  state.Version,
			},
		}
	}
	return &state, nil
}

type adtyEdgeManifestWildcardDigest struct {
	RootDomain string `json:"root_domain"`
	CertName   string `json:"cert_name"`
	CertPEM    string `json:"cert_pem"`
	KeyHash    string `json:"key_hash"`
	NotAfter   int64  `json:"not_after"`
}

type adtyEdgeManifestCustomDigest struct {
	Hostname   string `json:"hostname"`
	Mode       string `json:"mode"`
	Action     string `json:"action"`
	IsMainSite bool   `json:"is_main_site"`
	OriginSNI  string `json:"origin_sni,omitempty"`
	CertPEM    string `json:"cert_pem,omitempty"`
	KeyHash    string `json:"key_hash,omitempty"`
	NotAfter   int64  `json:"not_after,omitempty"`
}

type adtyEdgeManifestDigestPayload struct {
	EdgeMainlandEnabled            bool                             `json:"edge_mainland_enabled"`
	PlatformRootDomains            []string                         `json:"platform_root_domains"`
	PlatformSubdomainsEnforced     bool                             `json:"platform_subdomains_enforced"`
	PlatformSubdomains             []string                         `json:"platform_subdomains"`
	RedirectOnlyPlatformSubdomains []string                         `json:"redirect_only_platform_subdomains,omitempty"`
	MainSiteHost                   string                           `json:"main_site_host,omitempty"`
	RejectedHosts                  []string                         `json:"rejected_hosts,omitempty"`
	APISubdomainRegex              string                           `json:"api_subdomain_regex"`
	FallbackOrigin                 string                           `json:"fallback_origin"`
	CloudflareCnameTarget          string                           `json:"cloudflare_cname_target"`
	DomainMainlandTarget           string                           `json:"domain_mainland_target"`
	EdgeNodeIPs                    []string                         `json:"edge_node_ips"`
	WildcardCerts                  []adtyEdgeManifestWildcardDigest `json:"wildcard_certs"`
	WildcardDegradedRoots          []string                         `json:"wildcard_degraded_roots,omitempty"`
	CustomDomains                  []adtyEdgeManifestCustomDigest   `json:"custom_domains"`
}

func adtyHashEdgeEncryptedKey(keyEncrypted string) string {
	sum := sha256.Sum256([]byte(keyEncrypted))
	return hex.EncodeToString(sum[:])
}

func adtyComputeEdgeManifestVersion(payload *adtyEdgeManifestDigestPayload) (string, error) {
	canonical, err := common.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

// BuildAdtyEdgeManifest builds the deterministic manifest for edge nodes.
// The Version field is the SHA-256 digest of the canonical payload excluding generated_at.
func BuildAdtyEdgeManifest(ctx context.Context, now time.Time) (*AdtyEdgeManifest, error) {
	manifest, _, _, err := BuildAdtyEdgeManifestIfModified(ctx, now, "")
	return manifest, err
}

// BuildAdtyEdgeManifestIfModified computes the deterministic manifest Version from
// metadata and encrypted key digests first. When ifNoneMatch already matches that
// version, it returns (nil, version, true, nil) without decrypting any TLS private
// keys from the database.
func BuildAdtyEdgeManifestIfModified(ctx context.Context, now time.Time, ifNoneMatch string) (*AdtyEdgeManifest, string, bool, error) {
	cfg := resellerSetting()
	roots := adtyEdgeRootDomains(cfg)
	slices.Sort(roots)
	rootSet := make(map[string]bool, len(roots))
	for _, r := range roots {
		rootSet[r] = true
	}

	mainHost := adtyEdgeMainSiteHost(cfg)
	if !adtyIsValidEdgeManifestHostname(mainHost) {
		mainHost = ""
	}

	fallbackOrigin := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.FallbackOrigin)), ".")
	if adty_setting.IsReservedOrPlaceholderDomain(fallbackOrigin) {
		fallbackOrigin = ""
	}
	cloudflareCnameTarget := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.CnameTarget)), ".")
	if adty_setting.IsReservedOrPlaceholderDomain(cloudflareCnameTarget) {
		cloudflareCnameTarget = ""
	}
	domainMainlandTarget := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.DomainMainlandTarget)), ".")
	if adty_setting.IsReservedOrPlaceholderDomain(domainMainlandTarget) {
		domainMainlandTarget = ""
	}
	rawEdgeIPs := cfg.EffectiveEdgeNodeIPs()
	edgeNodeIPs := make([]string, 0, len(rawEdgeIPs))
	for _, ip := range rawEdgeIPs {
		if adty_setting.ValidPublicEdgeIPv4(ip) {
			edgeNodeIPs = append(edgeNodeIPs, ip)
		}
	}
	slices.Sort(edgeNodeIPs)

	manifest := &AdtyEdgeManifest{
		EdgeMainlandEnabled:        cfg.EdgeMainlandEnabled,
		PlatformRootDomains:        roots,
		PlatformSubdomainsEnforced: len(roots) > 0,
		PlatformSubdomains:         []string{},
		MainSiteHost:               mainHost,
		APISubdomainRegex:          adtyEdgeAPISubdomainRegex,
		FallbackOrigin:             fallbackOrigin,
		CloudflareCnameTarget:      cloudflareCnameTarget,
		DomainMainlandTarget:       domainMainlandTarget,
		EdgeNodeIPs:                edgeNodeIPs,
		WildcardCerts:              []AdtyEdgeManifestWildcardCert{},
		CustomDomains:              []AdtyEdgeManifestCustomDomain{},
	}

	env := adtyEdgeACMEEnvironment(cfg)
	nowUnix := now.Unix()

	// Collect non-api-sN API-only hosts (main site dedicated API host + custom API domains)
	// so edge Nginx explicitly rejects them at both stream preread and HTTP 80 layers.
	configuredMainHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.EdgeMainSiteHost)), ".")
	configuredOriginSNI := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.EdgeMainSiteOriginSNI)), ".")
	configuredAliyunDomain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.AliyunDomain)), ".")
	rejectedSet := make(map[string]bool)
	addRejected := func(host string) {
		h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if !adtyIsValidEdgeManifestHostname(h) || rejectedSet[h] {
			return
		}
		// R9-P1-05: Never allow RejectedHosts to blackhole the configured main site
		// edge host, its origin SNI, ServerAddress, or any platform edge probe host.
		if (mainHost != "" && h == mainHost) ||
			(configuredMainHost != "" && h == configuredMainHost) ||
			(configuredOriginSNI != "" && h == configuredOriginSNI) ||
			AdtyIsMainSiteHost(h) {
			return
		}
		if strings.HasPrefix(h, "adty-edge-probe.") {
			if _, rest, ok := strings.Cut(h, "."); ok && (rootSet[rest] || (configuredAliyunDomain != "" && rest == configuredAliyunDomain)) {
				return
			}
		}
		if adtyEdgeAPISubdomainRe.MatchString(h) {
			if _, rest, ok := strings.Cut(h, "."); ok && rootSet[rest] {
				return
			}
		}
		rejectedSet[h] = true
	}
	if mainAPIHost := hostOfURL(adty_setting.GetSiteSetting().APIBaseURL); mainAPIHost != "" {
		addRejected(mainAPIHost)
	}
	var apiDomainHosts []string
	// R9-P1-05: Only verified active custom base_url domains belong in RejectedHosts;
	// unverified pending or timed-out failed rows must never pollute global edge blackholes.
	if err := model.DB.WithContext(ctx).Table("adty_site_domains").
		Where("role = ? AND status = ?", model.AdtySiteDomainRoleBaseURL, model.AdtySiteDomainActive).
		Pluck("hostname", &apiDomainHosts).Error; err != nil {
		return nil, "", false, err
	}
	for _, h := range apiDomainHosts {
		addRejected(h)
	}
	if len(rejectedSet) > 0 {
		rejected := make([]string, 0, len(rejectedSet))
		for h := range rejectedSet {
			rejected = append(rejected, h)
		}
		slices.Sort(rejected)
		manifest.RejectedHosts = rejected
	}

	// Stage 1a: Load ready wildcard cert rows (requiring >24h remaining validity, GAP-P2-05).
	const minCertValiditySec int64 = 86400
	certMinNotAfter := nowUnix + minCertValiditySec
	var wildcardRows []model.AdtyEdgeCert
	if len(roots) > 0 {
		wildcardNames := make([]string, 0, len(roots))
		for _, root := range roots {
			wildcardNames = append(wildcardNames, "*."+root)
		}
		if err := model.DB.WithContext(ctx).
			Where("kind = ? AND cert_name IN ? AND status = ? AND environment = ? AND not_after > ? AND cert_pem <> ? AND key_encrypted <> ?",
				model.AdtyEdgeCertKindWildcard, wildcardNames, model.AdtyEdgeCertStatusReady, env, certMinNotAfter, "", "").
			Order("cert_name ASC").Find(&wildcardRows).Error; err != nil {
			return nil, "", false, err
		}
	}

	// Stage 1b: Load active custom site domains and their matching ready certs.
	type customDomainRow struct {
		Id            int    `gorm:"column:id"`
		Hostname      string `gorm:"column:hostname"`
		DesiredState  string `gorm:"column:desired_state"`
		EdgeACMEAlias string `gorm:"column:edge_acme_alias"`
		SiteStatus    string `gorm:"column:site_status"`
	}
	var domRows []customDomainRow
	if err := model.DB.WithContext(ctx).Table("adty_site_domains").
		Select("adty_site_domains.id, adty_site_domains.hostname, adty_site_domains.desired_state, adty_site_domains.edge_acme_alias, adty_sites.status AS site_status").
		Joins("JOIN adty_sites ON adty_sites.id = adty_site_domains.site_id").
		Where("adty_site_domains.managed_by <> ? AND adty_site_domains.role = ? AND adty_site_domains.status = ? AND adty_site_domains.desired_state IN ?",
			"platform", model.AdtySiteDomainRoleSite, model.AdtySiteDomainActive, []string{"", "serve", "redirect_only"}).
		Where("adty_sites.status IN ?", []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing, model.AdtySiteStatusClosed}).
		Order("adty_site_domains.hostname ASC").Scan(&domRows).Error; err != nil {
		return nil, "", false, err
	}

	hostnames := make([]string, 0, len(domRows))
	for _, r := range domRows {
		h := strings.ToLower(strings.TrimSpace(r.Hostname))
		if h == "" || (mainHost != "" && h == mainHost) {
			continue
		}
		if r.SiteStatus == model.AdtySiteStatusClosed && r.DesiredState != "redirect_only" {
			continue
		}
		hostnames = append(hostnames, h)
	}

	readyCerts := map[string]model.AdtyEdgeCert{}
	if len(hostnames) > 0 {
		var certs []model.AdtyEdgeCert
		if err := model.DB.WithContext(ctx).
			Where("kind = ? AND cert_name IN ? AND status = ? AND environment = ? AND not_after > ? AND cert_pem <> ? AND key_encrypted <> ?",
				model.AdtyEdgeCertKindCustom, hostnames, model.AdtyEdgeCertStatusReady, env, certMinNotAfter, "", "").
			Find(&certs).Error; err != nil {
			return nil, "", false, err
		}
		for _, cert := range certs {
			readyCerts[strings.ToLower(strings.TrimSpace(cert.CertName))] = cert
		}
	}

	type customCandidate struct {
		entry AdtyEdgeManifestCustomDomain
		cert  *model.AdtyEdgeCert
	}
	candidates := make([]customCandidate, 0, len(domRows)+1)
	seenCustom := make(map[string]bool, len(domRows)+1)
	for _, r := range domRows {
		h := strings.ToLower(strings.TrimSpace(r.Hostname))
		if h == "" || (mainHost != "" && h == mainHost) {
			continue
		}
		if r.SiteStatus == model.AdtySiteStatusClosed && r.DesiredState != "redirect_only" {
			continue
		}
		seenCustom[h] = true
		mode := "serve"
		if r.DesiredState == "redirect_only" || r.SiteStatus == model.AdtySiteStatusClosed {
			mode = "redirect_only"
		}
		cand := customCandidate{
			entry: AdtyEdgeManifestCustomDomain{
				Hostname:   h,
				Mode:       mode,
				Action:     "passthrough_cf",
				IsMainSite: false,
			},
		}
		domainAlias := strings.ToLower(strings.TrimSpace(r.EdgeACMEAlias))
		if cert, ok := readyCerts[h]; ok && domainAlias != "" &&
			adtyEdgeAliasFirstLabel(cert.AliasFQDN) == domainAlias &&
			(cert.DomainId == 0 || cert.DomainId == r.Id) {
			certCopy := cert
			cand.cert = &certCopy
		}
		candidates = append(candidates, cand)
	}

	if mainHost != "" && !seenCustom[mainHost] {
		cand := customCandidate{
			entry: AdtyEdgeManifestCustomDomain{
				Hostname:   mainHost,
				Mode:       "serve",
				Action:     "passthrough_cf",
				IsMainSite: true,
			},
		}
		originSNI := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.EdgeMainSiteOriginSNI)), ".")
		if originSNI != "" && originSNI != manifest.FallbackOrigin {
			cand.entry.OriginSNI = originSNI
		}
		var mainCert model.AdtyEdgeCert
		res := model.DB.WithContext(ctx).
			Where("kind = ? AND cert_name = ? AND status = ? AND environment = ? AND not_after > ? AND cert_pem <> ? AND key_encrypted <> ?",
				model.AdtyEdgeCertKindMain, mainHost, model.AdtyEdgeCertStatusReady, env, certMinNotAfter, "", "").
			Limit(1).Find(&mainCert)
		if res.Error != nil {
			return nil, "", false, res.Error
		}
		if res.RowsAffected > 0 {
			cand.cert = &mainCert
		}
		candidates = append(candidates, cand)
		slices.SortFunc(candidates, func(a, b customCandidate) int {
			return strings.Compare(a.entry.Hostname, b.entry.Hostname)
		})
	}

	// Stage 1c: Collect active platform website subdomains allowlist for edge wildcard narrowing.
	if len(roots) > 0 {
		type platformSubRow struct {
			Hostname     string `gorm:"column:hostname"`
			DesiredState string `gorm:"column:desired_state"`
			SiteStatus   string `gorm:"column:site_status"`
		}
		var subRows []platformSubRow
		if err := model.DB.WithContext(ctx).Table("adty_site_domains").
			Select("adty_site_domains.hostname, adty_site_domains.desired_state, adty_sites.status AS site_status").
			Joins("JOIN adty_sites ON adty_sites.id = adty_site_domains.site_id").
			Where("adty_site_domains.managed_by = ? AND adty_site_domains.role = ? AND adty_site_domains.status = ? AND adty_site_domains.desired_state IN ?",
				"platform", model.AdtySiteDomainRoleSite, model.AdtySiteDomainActive, []string{"", "serve", "redirect_only"}).
			Where("adty_sites.status IN ?", []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing, model.AdtySiteStatusClosed}).
			Order("adty_site_domains.hostname ASC").Scan(&subRows).Error; err != nil {
			return nil, "", false, err
		}
		// Track every site that already has a materialized platform site-domain row
		// (regardless of status/desired_state) so never-activated/removed closed
		// domains are never re-admitted by the legacy adty_sites fallback loop.
		var materializedIDs []int
		if err := model.DB.WithContext(ctx).Table("adty_site_domains").
			Distinct("site_id").
			Where("managed_by = ? AND role = ?", "platform", model.AdtySiteDomainRoleSite).
			Pluck("site_id", &materializedIDs).Error; err != nil {
			return nil, "", false, err
		}
		materializedSiteSet := make(map[int]bool, len(materializedIDs))
		for _, sid := range materializedIDs {
			materializedSiteSet[sid] = true
		}
		subSeen := make(map[string]bool, len(subRows))
		subs := make([]string, 0, len(subRows))
		redirectSeen := make(map[string]bool)
		redirectSubs := make([]string, 0)
		for _, r := range subRows {
			h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.Hostname)), ".")
			if !adtyIsValidEdgeManifestHostname(h) || seenCustom[h] || rejectedSet[h] || subSeen[h] {
				continue
			}
			firstLabel, rest, ok := strings.Cut(h, ".")
			if !ok || firstLabel == "" || !rootSet[rest] {
				continue
			}
			// GAP-P2-05 / R6-P2-07: Closed platform subdomains (and redirect_only platform subdomains)
			// must be emitted ONLY under redirect_only_platform_subdomains (mark subSeen to prevent dual emission).
			if r.SiteStatus == model.AdtySiteStatusClosed || r.DesiredState == "redirect_only" {
				subSeen[h] = true
				if !redirectSeen[h] {
					redirectSeen[h] = true
					redirectSubs = append(redirectSubs, h)
				}
				continue
			}
			subSeen[h] = true
			subs = append(subs, h)
		}
		// Also include active/closing/closed sites' default platform subdomains directly from adty_sites
		// ONLY for legacy/non-automated subsites that have no materialized platform site-domain row.
		type activeSiteSubRow struct {
			Id         int    `gorm:"column:id"`
			Subdomain  string `gorm:"column:subdomain"`
			RootDomain string `gorm:"column:root_domain"`
			Status     string `gorm:"column:status"`
		}
		var siteRows []activeSiteSubRow
		if err := model.DB.WithContext(ctx).Table("adty_sites").
			Select("id, subdomain, root_domain, status").
			Where("status IN ? AND subdomain <> ?", []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing, model.AdtySiteStatusClosed}, "").
			Find(&siteRows).Error; err != nil {
			return nil, "", false, err
		}
		primaryRoot := roots[0]
		for _, sr := range siteRows {
			if materializedSiteSet[sr.Id] {
				continue
			}
			label := strings.ToLower(strings.TrimSpace(sr.Subdomain))
			root := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(sr.RootDomain)), ".")
			if root == "" {
				root = primaryRoot
			}
			if label == "" || !rootSet[root] {
				continue
			}
			h := label + "." + root
			if !adtyIsValidEdgeManifestHostname(h) || seenCustom[h] || rejectedSet[h] || subSeen[h] {
				continue
			}
			if sr.Status == model.AdtySiteStatusClosed {
				if !redirectSeen[h] {
					redirectSeen[h] = true
					redirectSubs = append(redirectSubs, h)
				}
				continue
			}
			subSeen[h] = true
			subs = append(subs, h)
		}
		// Explicitly allow the origin-to-edge fallback probe subdomain under each platform root
		// so strict subdomain allowlist mode never blocks health probes and causes false ejection.
		for _, root := range roots {
			probeHost := "adty-edge-probe." + root
			if !adtyIsValidEdgeManifestHostname(probeHost) || seenCustom[probeHost] || rejectedSet[probeHost] || subSeen[probeHost] {
				continue
			}
			subSeen[probeHost] = true
			subs = append(subs, probeHost)
		}
		slices.Sort(subs)
		slices.Sort(redirectSubs)
		manifest.PlatformSubdomains = subs
		if len(redirectSubs) > 0 {
			manifest.RedirectOnlyPlatformSubdomains = redirectSubs
		}
	}

	// Filter out wildcard certs already known to have corrupted encrypted private keys so
	// Stage 1 and Stage 2 produce identical deterministic ETags without permanent 200 churn.
	usableWildcardRows := make([]model.AdtyEdgeCert, 0, len(wildcardRows))
	usableWildcardRoots := make(map[string]bool, len(wildcardRows))
	for _, cert := range wildcardRows {
		if adtyEdgeIsKnownBadCert(&cert) {
			continue
		}
		usableWildcardRows = append(usableWildcardRows, cert)
		usableWildcardRoots[strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cert.CertName)), "*.")] = true
	}
	// R3-P1-16: Explicitly report active root domains whose existing wildcard cert
	// was omitted due to <24h remaining validity (or bad key) so edge sync-edge.py
	// allows controlled wildcard-to-passthrough degradation instead of tripping mass-drop.
	if len(roots) > 0 {
		missingWildcardNames := make([]string, 0, len(roots))
		for _, root := range roots {
			if !usableWildcardRoots[root] {
				missingWildcardNames = append(missingWildcardNames, "*."+root)
			}
		}
		if len(missingWildcardNames) > 0 {
			var existingWildcards []model.AdtyEdgeCert
			if err := model.DB.WithContext(ctx).
				Select("cert_name").
				Where("kind = ? AND cert_name IN ? AND environment = ? AND cert_pem <> ? AND key_encrypted <> ?",
					model.AdtyEdgeCertKindWildcard, missingWildcardNames, env, "", "").
				Find(&existingWildcards).Error; err != nil {
				return nil, "", false, err
			}
			if len(existingWildcards) > 0 {
				degradedRoots := make([]string, 0, len(existingWildcards))
				for _, cert := range existingWildcards {
					root := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cert.CertName)), "*.")
					if root != "" && rootSet[root] && !usableWildcardRoots[root] {
						degradedRoots = append(degradedRoots, root)
					}
				}
				slices.Sort(degradedRoots)
				degradedRoots = slices.Compact(degradedRoots)
				if len(degradedRoots) > 0 {
					manifest.WildcardDegradedRoots = degradedRoots
				}
			}
		}
	}
	for i := range candidates {
		if candidates[i].cert != nil && adtyEdgeIsKnownBadCert(candidates[i].cert) {
			candidates[i].cert = nil
		}
	}

	// Build canonical digest payload without decrypting private keys.
	digestPayload := adtyEdgeManifestDigestPayload{
		EdgeMainlandEnabled:            manifest.EdgeMainlandEnabled,
		PlatformRootDomains:            manifest.PlatformRootDomains,
		PlatformSubdomainsEnforced:     manifest.PlatformSubdomainsEnforced,
		PlatformSubdomains:             manifest.PlatformSubdomains,
		RedirectOnlyPlatformSubdomains: manifest.RedirectOnlyPlatformSubdomains,
		MainSiteHost:                   manifest.MainSiteHost,
		RejectedHosts:                  manifest.RejectedHosts,
		APISubdomainRegex:              manifest.APISubdomainRegex,
		FallbackOrigin:                 manifest.FallbackOrigin,
		CloudflareCnameTarget:          manifest.CloudflareCnameTarget,
		DomainMainlandTarget:           manifest.DomainMainlandTarget,
		EdgeNodeIPs:                    manifest.EdgeNodeIPs,
		WildcardCerts:                  make([]adtyEdgeManifestWildcardDigest, 0, len(usableWildcardRows)),
		WildcardDegradedRoots:          manifest.WildcardDegradedRoots,
		CustomDomains:                  make([]adtyEdgeManifestCustomDigest, 0, len(candidates)),
	}
	for _, cert := range usableWildcardRows {
		digestPayload.WildcardCerts = append(digestPayload.WildcardCerts, adtyEdgeManifestWildcardDigest{
			RootDomain: strings.TrimPrefix(cert.CertName, "*."),
			CertName:   cert.CertName,
			CertPEM:    cert.CertPEM,
			KeyHash:    adtyHashEdgeEncryptedKey(cert.KeyEncrypted),
			NotAfter:   cert.NotAfter,
		})
	}
	for _, cand := range candidates {
		d := adtyEdgeManifestCustomDigest{
			Hostname:   cand.entry.Hostname,
			Mode:       cand.entry.Mode,
			Action:     cand.entry.Action,
			IsMainSite: cand.entry.IsMainSite,
			OriginSNI:  cand.entry.OriginSNI,
		}
		if cand.cert != nil {
			d.Action = "terminate"
			d.CertPEM = cand.cert.CertPEM
			d.KeyHash = adtyHashEdgeEncryptedKey(cand.cert.KeyEncrypted)
			d.NotAfter = cand.cert.NotAfter
		}
		digestPayload.CustomDomains = append(digestPayload.CustomDomains, d)
	}

	version, err := adtyComputeEdgeManifestVersion(&digestPayload)
	if err != nil {
		return nil, "", false, err
	}
	if ifNoneMatch != "" && AdtyEdgeMatchesETag(ifNoneMatch, version) {
		return nil, version, true, nil
	}

	// Stage 2: Decrypt TLS private keys only when returning a full 200 manifest body.
	digestDirty := false
	finalWildcardDigests := make([]adtyEdgeManifestWildcardDigest, 0, len(usableWildcardRows))
	for i, cert := range usableWildcardRows {
		keyPEM, decErr := model.OpenAdtyPurposeSecret(adtyEdgeCertKeyPurpose(cert.CertName), cert.KeyEncrypted)
		if decErr != nil || strings.TrimSpace(keyPEM) == "" {
			common.SysError(common.LogText("open edge wildcard cert key failed for %s", cert.CertName))
			adtyEdgeMarkBadCert(&cert)
			if degradedRoot := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cert.CertName)), "*."); degradedRoot != "" && rootSet[degradedRoot] {
				manifest.WildcardDegradedRoots = append(manifest.WildcardDegradedRoots, degradedRoot)
			}
			digestDirty = true
			continue
		}
		manifest.WildcardCerts = append(manifest.WildcardCerts, AdtyEdgeManifestWildcardCert{
			RootDomain: strings.TrimPrefix(cert.CertName, "*."),
			CertName:   cert.CertName,
			CertPEM:    cert.CertPEM,
			KeyPEM:     keyPEM,
			NotAfter:   cert.NotAfter,
		})
		finalWildcardDigests = append(finalWildcardDigests, digestPayload.WildcardCerts[i])
	}

	for i, cand := range candidates {
		entry := cand.entry
		if cand.cert != nil {
			keyPEM, decErr := model.OpenAdtyPurposeSecret(adtyEdgeCertKeyPurpose(cand.cert.CertName), cand.cert.KeyEncrypted)
			if decErr == nil && strings.TrimSpace(keyPEM) != "" {
				entry.Action = "terminate"
				entry.CertPEM = cand.cert.CertPEM
				entry.KeyPEM = keyPEM
				entry.NotAfter = cand.cert.NotAfter
			} else {
				common.SysError(common.LogText("open edge cert key failed for %s", cand.cert.CertName))
				adtyEdgeMarkBadCert(cand.cert)
				digestDirty = true
				digestPayload.CustomDomains[i].Action = "passthrough_cf"
				digestPayload.CustomDomains[i].CertPEM = ""
				digestPayload.CustomDomains[i].KeyHash = ""
				digestPayload.CustomDomains[i].NotAfter = 0
			}
		}
		manifest.CustomDomains = append(manifest.CustomDomains, entry)
	}

	if digestDirty {
		if len(manifest.WildcardDegradedRoots) > 0 {
			slices.Sort(manifest.WildcardDegradedRoots)
			manifest.WildcardDegradedRoots = slices.Compact(manifest.WildcardDegradedRoots)
		}
		digestPayload.WildcardCerts = finalWildcardDigests
		digestPayload.WildcardDegradedRoots = manifest.WildcardDegradedRoots
		version, err = adtyComputeEdgeManifestVersion(&digestPayload)
		if err != nil {
			return nil, "", false, err
		}
	}

	manifest.Version = version
	manifest.GeneratedAt = nowUnix
	return manifest, version, false, nil
}
