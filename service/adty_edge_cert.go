package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"golang.org/x/crypto/acme"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	adtyLetsEncryptStagingURL      = "https://acme-staging-v02.api.letsencrypt.org/directory"
	adtyEdgeCertLeaseTTL           = 5 * time.Minute
	adtyEdgeCertWaitingRetry       = 2 * time.Minute
	adtyEdgeCertBatchLimit         = 10
	adtyEdgeCertCleanupGrace       = 7 * 24 * time.Hour
	adtyEdgeStateKeyStaleCertSince = "stale_cert_since"
	adtyEdgeCertCheckCooldown      = 30 * time.Second
	adtyEdgeRateLimitErrorMarker   = "Certificate issuance is temporarily rate-limited by the CA. Please try again later."
)

var (
	errAdtyEdgeWaitingDNS = errors.New("edge acme cname not configured")

	adtyEdgeACMEDirectoryURL = func(staging bool) string {
		if staging {
			return adtyLetsEncryptStagingURL
		}
		return acme.LetsEncryptURL
	}
	adtyEdgeACMEHTTPClient *http.Client
	adtyEdgeDNSResolver    = &net.Resolver{PreferGo: true}
	adtyEdgeLookupCNAME    = func(ctx context.Context, name string) (string, error) {
		return adtyEdgeDNSResolver.LookupCNAME(ctx, name)
	}
	adtyEdgeLookupTXT = func(ctx context.Context, name string) ([]string, error) {
		return adtyEdgeDNSResolver.LookupTXT(ctx, name)
	}
	adtyEdgeSleep               func(time.Duration)
	adtyEdgeTXTPropagateWait    = 3 * time.Second
	adtyEdgeTXTPropagatePolls   = 10
	adtyEdgeRenewBefore         = 30 * 24 * time.Hour
	adtyEdgePreserveReadyMargin = 24 * time.Hour
)

func adtyEdgeACMEEnvironment(cfg *adty_setting.ResellerSetting) string {
	if cfg != nil && cfg.EdgeACMEStaging {
		return model.AdtyEdgeACMEEnvStaging
	}
	return model.AdtyEdgeACMEEnvProduction
}

func adtyEdgeRootDomains(cfg *adty_setting.ResellerSetting) []string {
	if cfg == nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(cfg.RootDomains)+1)
	add := func(raw string) {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
		if host == "" || seen[host] || adty_setting.IsReservedOrPlaceholderDomain(host) {
			return
		}
		seen[host] = true
		out = append(out, host)
	}
	add(cfg.AliyunDomain)
	for _, root := range cfg.RootDomains {
		add(root)
	}
	return out
}

func adtyEdgeWildcardAlias(root string, primary bool, suffix string) string {
	suffix = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(suffix)), ".")
	if primary {
		return "wild." + suffix
	}
	sum := sha256.Sum256([]byte(root))
	return "wild-" + hex.EncodeToString(sum[:4]) + "." + suffix
}

// ValidateAdtyEdgeMainSiteAddress binds the public Host forwarded by Edge to
// the website address. An origin TLS SNI override does not change that Host.
func ValidateAdtyEdgeMainSiteAddress(serverAddress string, cfg *adty_setting.ResellerSetting) error {
	if cfg == nil || !cfg.EdgeMainSiteEnabled {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.EdgeMainSiteHost)), ".")
	if adtyEdgeAPISubdomainRe.MatchString(host) {
		_, root, _ := strings.Cut(host, ".")
		if slices.Contains(adtyEdgeRootDomains(cfg), root) {
			return common.NewMessage("Main site edge hostname cannot be an API domain")
		}
	}
	if !adtyIsValidEdgeManifestHostname(host) || host != hostOfURL(serverAddress) {
		return common.NewMessage("Configure a valid main site hostname before enabling main site edge acceleration")
	}
	return nil
}

// ValidateAdtyEdgeMainSiteTx uses the same transaction as the reseller patch,
// including main addresses another instance may already have changed.
func ValidateAdtyEdgeMainSiteTx(tx *gorm.DB, cfg *adty_setting.ResellerSetting) error {
	server, api, err := AdtyMainAddressesTx(tx)
	if err != nil {
		return err
	}
	host := AdtyNormalizeHost(cfg.EdgeMainSiteHost)
	if host == hostOfURL(api) {
		return common.NewMessage("Main site edge hostname cannot be an API domain")
	}
	if err := validateMainSiteDomainSeparation(server, api, cfg); err != nil {
		return err
	}
	reserved, err := AdtySubsiteHostReservedTx(tx, host)
	if err != nil {
		return err
	}
	if reserved {
		return ErrAdtyCustomDomainTaken
	}
	return nil
}

// A legacy conflict withdraws just that hostname, never the whole manifest.
// Keep both the local and committed main names out of tenant routing while
// this instance reloads its settings. SQL errors must still abort the build.
func adtyEdgeWebsiteHosts(ctx context.Context, cfg *adty_setting.ResellerSetting) (main string, reserved map[string]bool, err error) {
	localServer := hostOfURL(system_setting.GetServerAddress())
	localAPI := hostOfURL(adty_setting.GetSiteSetting().APIBaseURL)
	reserved = map[string]bool{localServer: true, localAPI: true}
	if cfg == nil || !cfg.EdgeMainSiteEnabled {
		return "", reserved, nil
	}
	host := AdtyNormalizeHost(cfg.EdgeMainSiteHost)
	reserved[host] = true
	db := model.DB.WithContext(ctx)
	server, api, saved, err := adtyRoutingOptionsTx(db)
	if err != nil {
		return "", nil, err
	}
	reserved[hostOfURL(server)] = true
	reserved[hostOfURL(api)] = true
	if !saved.EdgeMainSiteEnabled || AdtyNormalizeHost(saved.EdgeMainSiteHost) != host {
		return "", reserved, nil
	}
	if host != localServer || host == localAPI || IsAdtyChatHost(host) || validateMainSiteDomainSeparation(server, api, cfg) != nil {
		return "", reserved, nil
	}
	taken, err := AdtySubsiteHostReservedTx(db, host)
	if err != nil || taken {
		return "", reserved, err
	}
	return host, reserved, nil
}

func adtyEdgeMainSiteAlias(suffix string) string {
	suffix = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(suffix)), ".")
	if suffix == "" {
		return ""
	}
	return "main." + suffix
}

func adtyEdgeChallengeHost(certName string) string {
	base := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(certName)), "."), "*.")
	return "_acme-challenge." + base
}

func adtyEdgeCertKeyPurpose(certName string) string {
	return "edge_cert_key:" + strings.ToLower(strings.TrimSpace(certName))
}

func adtyEdgeACMEAccountPurpose(env string) string {
	return "edge_acme_account:" + strings.ToLower(strings.TrimSpace(env))
}

func adtyEdgeCheckCNAME(ctx context.Context, challengeHost, expectedAlias string) (bool, string, error) {
	expected := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(expectedAlias)), ".")
	challenge := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(challengeHost)), ".")
	target, err := adtyEdgeLookupCNAME(ctx, challenge)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return false, "", nil
		}
		return false, "", err
	}
	actual := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target)), ".")
	if actual == "" || actual == challenge {
		return false, "", nil
	}
	return actual == expected, actual, nil
}

func adtyEdgeSleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if adtyEdgeSleep != nil {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		adtyEdgeSleep(d)
		if ctx != nil {
			return ctx.Err()
		}
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(d)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func adtyWaitEdgeTXTPropagation(ctx context.Context, fqdn, expected string) {
	fqdn = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(fqdn)), ".")
	for attempt := 0; attempt < adtyEdgeTXTPropagatePolls; attempt++ {
		if ctx.Err() != nil {
			return
		}
		values, err := adtyEdgeLookupTXT(ctx, fqdn)
		if err == nil && slices.Contains(values, expected) {
			return
		}
		if attempt+1 < adtyEdgeTXTPropagatePolls && adtyEdgeTXTPropagateWait > 0 {
			if err := adtyEdgeSleepCtx(ctx, adtyEdgeTXTPropagateWait); err != nil {
				return
			}
		}
	}
}

func adtyEdgeFailureBackoff(attempts int, err error) time.Duration {
	if d, ok := acme.RateLimit(err); ok && d > 0 {
		return min(max(d, time.Minute), 6*time.Hour)
	}
	steps := []time.Duration{
		5 * time.Minute,
		15 * time.Minute,
		30 * time.Minute,
		time.Hour,
		2 * time.Hour,
		4 * time.Hour,
		6 * time.Hour,
	}
	idx := min(max(attempts, 0), len(steps)-1)
	return steps[idx]
}

func adtyTruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

func adtyEdgeCertUserError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errAdtyEdgeWaitingDNS) {
		return adtyTruncateRunes(strings.TrimPrefix(err.Error(), errAdtyEdgeWaitingDNS.Error()+": "), 220)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Certificate check timed out. Please try again later."
	}
	var msg *common.Message
	if errors.As(err, &msg) {
		return adtyTruncateRunes(msg.Error(), 220)
	}
	var cfErr *AdtyCloudflareError
	if errors.As(err, &cfErr) {
		return adtyTruncateRunes(adtyCloudflareUserError(err).Error(), 220)
	}
	if d, ok := acme.RateLimit(err); ok && d > 0 {
		return adtyEdgeRateLimitErrorMarker
	}
	var acmeErr *acme.Error
	if errors.As(err, &acmeErr) {
		if acmeErr.StatusCode == http.StatusTooManyRequests {
			return adtyEdgeRateLimitErrorMarker
		}
		detail := strings.TrimSpace(acmeErr.Detail)
		// Strip any embedded URL credentials or newlines before exposing ACME error details.
		detail = strings.ReplaceAll(strings.ReplaceAll(detail, "\r", " "), "\n", " ")
		if strings.Contains(detail, "@") && (strings.Contains(detail, "://") || strings.Contains(strings.ToLower(detail), "password") || strings.Contains(strings.ToLower(detail), "token")) {
			detail = ""
		}
		detail = adtyTruncateRunes(detail, 180)
		if detail != "" {
			return fmt.Sprintf("ACME error (%d): %s", acmeErr.StatusCode, detail)
		}
		return fmt.Sprintf("ACME error (%d)", acmeErr.StatusCode)
	}
	// Never expose raw internal/SQL/proxy error text to tenant-facing edge_cert_error columns.
	common.SysError(common.LogText("edge cert internal error: %s", err.Error()))
	return "Certificate issuance failed. Check DNS records and try again later."
}

func adtyEnsureEdgeCertRows(ctx context.Context, cfg *adty_setting.ResellerSetting, env string, now time.Time) ([]string, error) {
	suffix := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.EdgeACMEAliasSuffix)), ".")
	if suffix == "" {
		return nil, nil
	}

	activeCertSet := make(map[string]bool)
	activeCertNames := make([]string, 0)
	recordActive := func(name string) {
		n := strings.ToLower(strings.TrimSpace(name))
		if n == "" || activeCertSet[n] {
			return
		}
		activeCertSet[n] = true
		activeCertNames = append(activeCertNames, n)
	}

	roots := adtyEdgeRootDomains(cfg)
	for i, root := range roots {
		certName := "*." + root
		aliasFQDN := adtyEdgeWildcardAlias(root, i == 0, suffix)
		if err := adtyUpsertEdgeCertRow(ctx, certName, model.AdtyEdgeCertKindWildcard, 0, aliasFQDN, env); err != nil {
			return nil, err
		}
		recordActive(certName)
	}

	mainHost, reservedHosts, err := adtyEdgeWebsiteHosts(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if mainHost != "" {
		if err := adtyUpsertEdgeCertRow(ctx, mainHost, model.AdtyEdgeCertKindMain, 0, adtyEdgeMainSiteAlias(suffix), env); err != nil {
			return nil, err
		}
		recordActive(mainHost)
	}

	var domains []model.AdtySiteDomain
	if err := model.DB.WithContext(ctx).
		Joins("JOIN adty_sites ON adty_sites.id = adty_site_domains.site_id").
		Where("adty_site_domains.managed_by <> ? AND adty_site_domains.role = ? AND adty_site_domains.status IN ? AND adty_site_domains.desired_state IN ? AND adty_sites.status <> ?",
			"platform", model.AdtySiteDomainRoleSite, []string{model.AdtySiteDomainPending, model.AdtySiteDomainActive}, []string{"", "serve", "redirect_only"}, model.AdtySiteStatusDeleting).
		Order("adty_site_domains.id ASC").Find(&domains).Error; err != nil {
		return nil, err
	}

	activeDomainIDs := make(map[int]bool, len(domains))
	for i := range domains {
		dom := &domains[i]
		activeDomainIDs[dom.Id] = true
		host := strings.ToLower(strings.TrimSpace(dom.Hostname))
		if host == "" || reservedHosts[host] {
			continue
		}
		alias := strings.TrimSpace(dom.EdgeACMEAlias)
		if alias == "" {
			generated, err := adtyGenerateEdgeACMEAlias(dom.Id)
			if err != nil {
				return nil, err
			}
			res := model.DB.WithContext(ctx).Model(&model.AdtySiteDomain{}).
				Where("id = ? AND edge_acme_alias = ?", dom.Id, "").
				Update("edge_acme_alias", generated)
			if res.Error != nil {
				return nil, res.Error
			}
			if res.RowsAffected > 0 {
				alias = generated
			} else {
				var fresh model.AdtySiteDomain
				if err := model.DB.WithContext(ctx).Select("edge_acme_alias").First(&fresh, dom.Id).Error; err == nil {
					alias = strings.TrimSpace(fresh.EdgeACMEAlias)
				}
			}
		}
		if alias == "" {
			continue
		}
		aliasFQDN := strings.ToLower(alias) + "." + suffix
		if err := adtyUpsertEdgeCertRow(ctx, host, model.AdtyEdgeCertKindCustom, dom.Id, aliasFQDN, env); err != nil {
			return nil, err
		}
		recordActive(host)
	}

	// Clean up stale wildcard/main cert rows only after a true 7-day grace window
	// measured from when each cert first became inactive (persisted in adty_edge_states),
	// so temporarily toggling settings never deletes an existing valid cert immediately.
	nowUnix := now.Unix()
	cutoff := now.Add(-adtyEdgeCertCleanupGrace).Unix()
	graceSecs := int64(adtyEdgeCertCleanupGrace.Seconds())
	// S04-P2-05: Protect stale_cert_since read-modify-write under a transaction row lock
	// so concurrent scheduled/manual runs cannot overwrite each other.
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		staleSince := make(map[string]int64)
		stateDirty := false
		st, found, err := model.LockAdtyEdgeStateRow(tx, adtyEdgeStateKeyStaleCertSince)
		if err != nil {
			return err
		}
		if found && strings.TrimSpace(st.Value) != "" {
			_ = common.Unmarshal([]byte(st.Value), &staleSince)
		}
		for k := range staleSince {
			if activeCertSet[k] {
				delete(staleSince, k)
				stateDirty = true
			}
		}

		var managedCerts []model.AdtyEdgeCert
		if err := tx.Where("kind IN ?", []string{model.AdtyEdgeCertKindWildcard, model.AdtyEdgeCertKindMain}).
			Find(&managedCerts).Error; err != nil {
			return err
		}
		inactiveManaged := make(map[string]bool)
		for _, cert := range managedCerts {
			key := strings.ToLower(strings.TrimSpace(cert.CertName))
			if activeCertSet[key] || inactiveManaged[key] {
				continue
			}
			inactiveManaged[key] = true
			since := staleSince[key]
			if since <= 0 {
				staleSince[key] = nowUnix
				stateDirty = true
				continue
			}
			if nowUnix-since < graceSecs {
				continue
			}
			if err := tx.Where("cert_name = ? AND kind IN ?", cert.CertName, []string{model.AdtyEdgeCertKindWildcard, model.AdtyEdgeCertKindMain}).Delete(&model.AdtyEdgeCert{}).Error; err != nil {
				return err
			}
			delete(staleSince, key)
			stateDirty = true
		}
		for k := range staleSince {
			if !inactiveManaged[k] {
				delete(staleSince, k)
				stateDirty = true
			}
		}
		if stateDirty {
			if err := model.WriteAdtyEdgeStateRow(tx, model.AdtyEdgeState{
				StateKey:  adtyEdgeStateKeyStaleCertSince,
				Value:     common.GetJsonString(staleSince),
				UpdatedAt: nowUnix,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var customCerts []model.AdtyEdgeCert
	if err := model.DB.WithContext(ctx).
		Where("kind = ? AND updated_at > 0 AND updated_at <= ?", model.AdtyEdgeCertKindCustom, cutoff).
		Find(&customCerts).Error; err != nil {
		return nil, err
	}
	for _, cert := range customCerts {
		if cert.DomainId > 0 && activeDomainIDs[cert.DomainId] {
			continue
		}
		var dom model.AdtySiteDomain
		res := model.DB.WithContext(ctx).Select("id", "status", "updated_at").Where("id = ?", cert.DomainId).Limit(1).Find(&dom)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 || ((dom.Status == model.AdtySiteDomainRemoved || dom.Status == model.AdtySiteDomainFailed) && dom.UpdatedAt <= cutoff) {
			if err := model.DB.WithContext(ctx).Delete(&model.AdtyEdgeCert{}, cert.Id).Error; err != nil {
				return nil, err
			}
		}
	}
	return activeCertNames, nil
}

func adtyUpsertEdgeCertRow(ctx context.Context, certName, kind string, domainID int, aliasFQDN, env string) error {
	var existing model.AdtyEdgeCert
	res := model.DB.WithContext(ctx).Where("cert_name = ? AND environment = ?", certName, env).Limit(1).Find(&existing)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		row := model.AdtyEdgeCert{
			CertName:    certName,
			Kind:        kind,
			DomainId:    domainID,
			AliasFQDN:   aliasFQDN,
			Environment: env,
			Status:      model.AdtyEdgeCertStatusWaitingDNS,
			NextRunAt:   0,
		}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "cert_name"}, {Name: "environment"}},
			DoNothing: true,
		}).Create(&row).Error; err != nil {
			return err
		}
		if domainID > 0 && env == adtyEdgeACMEEnvironment(resellerSetting()) {
			q := model.DB.WithContext(ctx).Model(&model.AdtySiteDomain{}).
				Where("id = ? AND status <> ? AND edge_cert_status = ?", domainID, model.AdtySiteDomainRemoved, "")
			if kind == model.AdtyEdgeCertKindCustom {
				aliasLabel := adtyEdgeAliasFirstLabel(aliasFQDN)
				if aliasLabel == "" {
					return nil
				}
				q = q.Where("LOWER(TRIM(edge_acme_alias)) = ?", aliasLabel)
			}
			_ = q.Update("edge_cert_status", model.AdtyEdgeCertStatusWaitingDNS).Error
		}
		return nil
	}
	updates := map[string]any{}
	needsReissue := false
	if existing.AliasFQDN != aliasFQDN {
		updates["alias_fqdn"] = aliasFQDN
		updates["next_run_at"] = 0
		if kind == model.AdtyEdgeCertKindCustom && adtyEdgeAliasFirstLabel(existing.AliasFQDN) != adtyEdgeAliasFirstLabel(aliasFQDN) {
			needsReissue = true
		} else if existing.Status != model.AdtyEdgeCertStatusReady || strings.TrimSpace(existing.CertPEM) == "" || strings.TrimSpace(existing.KeyEncrypted) == "" {
			updates["status"] = model.AdtyEdgeCertStatusWaitingDNS
			updates["last_error"] = ""
			updates["attempts"] = 0
			existing.Status = model.AdtyEdgeCertStatusWaitingDNS
			existing.LastError = ""
		}
	}
	if existing.Kind != kind {
		updates["kind"] = kind
	}
	if existing.DomainId != domainID {
		updates["domain_id"] = domainID
		needsReissue = true
	}
	nowUnix := time.Now().Unix()
	if existing.LeaseToken != "" && existing.LeaseUntil > nowUnix {
		// Respect an active issuance lease so concurrent background sync cannot clear
		// an in-flight lease or roll back adty_site_domains.edge_cert_status with stale data.
		return nil
	}
	if needsReissue {
		updates["status"] = model.AdtyEdgeCertStatusWaitingDNS
		updates["cert_pem"] = ""
		updates["key_encrypted"] = ""
		updates["not_before"] = 0
		updates["not_after"] = 0
		updates["last_issued_at"] = 0
		updates["lease_token"] = ""
		updates["lease_until"] = 0
		updates["last_error"] = ""
		updates["attempts"] = 0
		updates["next_run_at"] = 0
		existing.Status = model.AdtyEdgeCertStatusWaitingDNS
		existing.LastError = ""
		existing.NotAfter = 0
	}
	updatedRow := false
	if len(updates) > 0 {
		updRes := model.DB.WithContext(ctx).Model(&model.AdtyEdgeCert{}).
			Where("id = ? AND (lease_token = '' OR lease_until <= ?)", existing.Id, nowUnix).
			Updates(updates)
		if updRes.Error != nil {
			return updRes.Error
		}
		if updRes.RowsAffected == 0 {
			return nil
		}
		updatedRow = true
	}
	if domainID > 0 {
		if updatedRow || existing.Status == model.AdtyEdgeCertStatusReady {
			adtySyncDomainEdgeCertColumns(ctx, &model.AdtyEdgeCert{
				Environment: env,
				Kind:        kind,
				DomainId:    domainID,
				AliasFQDN:   aliasFQDN,
			}, existing.Status, existing.LastError, existing.NotAfter)
		}
	}
	return nil
}

// adtyInvalidateCustomEdgeCertTx removes any custom edge certificate row matching
// domainID or hostname inside the caller's transaction so stale cert/key material
// and in-flight renewal leases cannot survive domain removal or rebind.
func adtyInvalidateCustomEdgeCertTx(tx *gorm.DB, domainID int, hostname string) error {
	if tx == nil {
		return nil
	}
	hasCertTable, err := model.AdtyTableExists(tx, &model.AdtyEdgeCert{})
	if err != nil {
		return err
	}
	if !hasCertTable {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(hostname))
	switch {
	case domainID > 0 && host != "":
		return tx.Where("kind = ? AND (domain_id = ? OR cert_name = ?)", model.AdtyEdgeCertKindCustom, domainID, host).
			Delete(&model.AdtyEdgeCert{}).Error
	case domainID > 0:
		return tx.Where("kind = ? AND domain_id = ?", model.AdtyEdgeCertKindCustom, domainID).
			Delete(&model.AdtyEdgeCert{}).Error
	case host != "":
		return tx.Where("kind = ? AND cert_name = ?", model.AdtyEdgeCertKindCustom, host).
			Delete(&model.AdtyEdgeCert{}).Error
	default:
		return nil
	}
}

func adtyEdgeAliasFirstLabel(fqdn string) string {
	clean := strings.ToLower(strings.TrimSpace(fqdn))
	if idx := strings.IndexByte(clean, '.'); idx >= 0 {
		return clean[:idx]
	}
	return clean
}

func adtySyncDomainEdgeCertColumns(ctx context.Context, cert *model.AdtyEdgeCert, status, lastError string, notAfter int64) {
	if cert == nil || cert.DomainId <= 0 || cert.Environment != adtyEdgeACMEEnvironment(resellerSetting()) {
		return
	}
	q := model.DB.WithContext(ctx).Model(&model.AdtySiteDomain{}).
		Where("id = ? AND status <> ?", cert.DomainId, model.AdtySiteDomainRemoved)
	if cert.Kind == model.AdtyEdgeCertKindCustom {
		aliasLabel := adtyEdgeAliasFirstLabel(cert.AliasFQDN)
		if aliasLabel == "" {
			return
		}
		q = q.Where("LOWER(TRIM(edge_acme_alias)) = ?", aliasLabel)
	}
	_ = q.Updates(map[string]any{
		"edge_cert_status":    status,
		"edge_cert_error":     lastError,
		"edge_cert_not_after": notAfter,
	}).Error
}

// ProjectAdtyDomainEdgeCertificates replaces the legacy environmentless cache
// with a batch lookup of the currently selected certificate environment.
// A different binding or missing target record is never ready.
func ProjectAdtyDomainEdgeCertificates(ctx context.Context, domains []model.AdtySiteDomain) error {
	cfg := resellerSetting()
	names := make([]string, 0, len(domains))
	nameFor := func(domain model.AdtySiteDomain) string {
		if adtyNormalizeDomainRole(domain.Role) != model.AdtySiteDomainRoleSite {
			return ""
		}
		name := strings.ToLower(strings.TrimSpace(domain.Hostname))
		if domain.ManagedBy == "platform" {
			root := strings.ToLower(strings.TrimSpace(domain.DNSRoot))
			if root == "" {
				_, root, _ = strings.Cut(name, ".")
			}
			if root == "" {
				return ""
			}
			return "*." + root
		}
		return name
	}
	for _, domain := range domains {
		if name := nameFor(domain); name != "" {
			names = append(names, name)
		}
	}
	byName := make(map[string]model.AdtyEdgeCert, len(names))
	if cfg.EdgeMainlandEnabled && len(names) > 0 {
		var certs []model.AdtyEdgeCert
		if err := model.DB.WithContext(ctx).Where("cert_name IN ? AND environment = ?", names, adtyEdgeACMEEnvironment(cfg)).Find(&certs).Error; err != nil {
			return err
		}
		for _, cert := range certs {
			byName[cert.CertName] = cert
		}
	}
	for i := range domains {
		domain := &domains[i]
		domain.EdgeCertStatus, domain.EdgeCertError, domain.EdgeCertNotAfter = "", "", 0
		name := nameFor(*domain)
		if !cfg.EdgeMainlandEnabled || name == "" {
			continue
		}
		domain.EdgeCertStatus = model.AdtyEdgeCertStatusWaitingDNS
		cert, exists := byName[name]
		if !exists {
			continue
		}
		if domain.ManagedBy == "platform" {
			if cert.Kind != model.AdtyEdgeCertKindWildcard {
				continue
			}
		} else if cert.Kind != model.AdtyEdgeCertKindCustom || cert.DomainId != domain.Id ||
			adtyEdgeAliasFirstLabel(cert.AliasFQDN) != strings.ToLower(strings.TrimSpace(domain.EdgeACMEAlias)) {
			continue
		}
		domain.EdgeCertStatus, domain.EdgeCertError, domain.EdgeCertNotAfter = cert.Status, cert.LastError, cert.NotAfter
	}
	return nil
}

// RunAdtyEdgeCertOnce reconciles wildcard and custom website edge certificates.
// It uses per-row leases so network I/O never runs inside a DB transaction.
func RunAdtyEdgeCertOnce(ctx context.Context, now time.Time) error {
	cfg := resellerSetting()
	if !cfg.EdgeMainlandEnabled || !cfg.CloudflareConfigured() || strings.TrimSpace(cfg.EdgeACMEAliasSuffix) == "" {
		return nil
	}
	env := adtyEdgeACMEEnvironment(cfg)
	activeCertNames, err := adtyEnsureEdgeCertRows(ctx, cfg, env, now)
	if err != nil {
		return err
	}
	if len(activeCertNames) == 0 {
		return nil
	}
	// R3-P2-10: Always emit active-cert expiry alerts via an independent bounded context
	// even when a slow ACME renewal hits the tick timeout and cancels ctx early.
	defer func() {
		alertCtx, alertCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer alertCancel()
		adtyEmitEdgeCertExpiryAlerts(alertCtx, env, activeCertNames, now)
	}()

	renewCutoff := now.Add(adtyEdgeRenewBefore).Unix()
	nowUnix := now.Unix()
	var candidates []model.AdtyEdgeCert
	if err := model.DB.WithContext(ctx).
		Where("cert_name IN ?", activeCertNames).
		Where("environment = ?", env).
		Where("next_run_at <= ? AND lease_until <= ?", nowUnix, nowUnix).
		Where("status <> ? OR cert_pem = ? OR key_encrypted = ? OR not_after <= ?",
			model.AdtyEdgeCertStatusReady, "", "", renewCutoff).
		Order("next_run_at ASC, id ASC").Limit(adtyEdgeCertBatchLimit).Find(&candidates).Error; err != nil {
		return err
	}

	activeWildcardCerts := make(map[string]bool)
	for _, root := range adtyEdgeRootDomains(cfg) {
		if r := strings.ToLower(strings.TrimSpace(root)); r != "" {
			activeWildcardCerts["*."+r] = true
		}
	}
	var failures []error
	started := time.Now()
	for i := range candidates {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		row := &candidates[i]
		// Skip wildcard certs whose root domain is no longer configured.
		if row.Kind == model.AdtyEdgeCertKindWildcard {
			if !activeWildcardCerts[strings.ToLower(strings.TrimSpace(row.CertName))] {
				continue
			}
		}
		// Skip main site certs if main site acceleration is disabled or switched to another hostname.
		if row.Kind == model.AdtyEdgeCertKindMain {
			mainHost, _, err := adtyEdgeWebsiteHosts(ctx, cfg)
			if err != nil {
				return err
			}
			if mainHost == "" || !strings.EqualFold(row.CertName, mainHost) {
				continue
			}
		}
		// Skip custom certs whose domain is no longer active/serve/redirect_only or whose alias rotated.
		if row.Kind == model.AdtyEdgeCertKindCustom {
			aliasLabel := adtyEdgeAliasFirstLabel(row.AliasFQDN)
			if aliasLabel == "" {
				continue
			}
			var activeCount int64
			if err := model.DB.WithContext(ctx).Model(&model.AdtySiteDomain{}).
				Joins("JOIN adty_sites ON adty_sites.id = adty_site_domains.site_id").
				Where("adty_site_domains.id = ? AND adty_site_domains.status IN ? AND adty_site_domains.desired_state IN ? AND LOWER(TRIM(adty_site_domains.edge_acme_alias)) = ? AND adty_sites.status <> ?",
					row.DomainId, []string{model.AdtySiteDomainPending, model.AdtySiteDomainActive}, []string{"", "serve", "redirect_only"}, aliasLabel, model.AdtySiteStatusDeleting).
				Count(&activeCount).Error; err != nil {
				return err
			}
			if activeCount == 0 {
				continue
			}
		}

		claimTime := now.Add(time.Since(started))
		nonce := make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		leaseToken := hex.EncodeToString(nonce)
		claim := model.DB.WithContext(ctx).Model(&model.AdtyEdgeCert{}).
			Where("id = ? AND lease_until <= ? AND next_run_at <= ?", row.Id, claimTime.Unix(), claimTime.Unix()).
			Updates(map[string]any{
				"lease_token": leaseToken,
				"lease_until": claimTime.Add(adtyEdgeCertLeaseTTL).Unix(),
			})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}

		if err := func() error {
			leaseHeld := true
			defer func() {
				if !leaseHeld {
					return
				}
				relCtx, relCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer relCancel()
				_ = model.DB.WithContext(relCtx).Model(&model.AdtyEdgeCert{}).
					Where("id = ? AND lease_token = ?", row.Id, leaseToken).
					Updates(map[string]any{"lease_token": "", "lease_until": 0}).Error
			}()

			var fresh model.AdtyEdgeCert
			if err := model.DB.WithContext(ctx).Where("id = ? AND lease_token = ?", row.Id, leaseToken).First(&fresh).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					leaseHeld = false
					return nil
				}
				return err
			}

			preserveReady := fresh.Status == model.AdtyEdgeCertStatusReady &&
				fresh.Environment == env &&
				fresh.CertPEM != "" &&
				fresh.KeyEncrypted != "" &&
				fresh.NotAfter > claimTime.Add(adtyEdgePreserveReadyMargin).Unix()

			if !preserveReady && fresh.Status != model.AdtyEdgeCertStatusWaitingDNS {
				issuingRes := model.DB.WithContext(ctx).Model(&model.AdtyEdgeCert{}).
					Where("id = ? AND lease_token = ?", fresh.Id, leaseToken).
					Update("status", model.AdtyEdgeCertStatusIssuing)
				if issuingRes.Error == nil && issuingRes.RowsAffected == 1 {
					adtySyncDomainEdgeCertColumns(ctx, &fresh, model.AdtyEdgeCertStatusIssuing, fresh.LastError, fresh.NotAfter)
				}
			}

			runCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			issued, issueErr := adtyIssueEdgeCert(runCtx, cfg, &fresh, env)
			cancel()

			finished := now.Add(time.Since(started))
			updates := map[string]any{
				"lease_token": "",
				"lease_until": 0,
			}
			var syncStatus, syncErr string
			var syncNotAfter int64
			if issueErr == nil {
				updates["status"] = model.AdtyEdgeCertStatusReady
				updates["cert_pem"] = issued.CertPEM
				updates["key_encrypted"] = issued.KeyEncrypted
				updates["not_before"] = issued.NotBefore
				updates["not_after"] = issued.NotAfter
				updates["last_error"] = ""
				updates["attempts"] = 0
				updates["last_issued_at"] = finished.Unix()
				nextRenew := time.Unix(issued.NotAfter, 0).Add(-adtyEdgeRenewBefore)
				if nextRenew.Before(finished.Add(time.Hour)) {
					nextRenew = finished.Add(time.Hour)
				}
				updates["next_run_at"] = nextRenew.Unix()
				syncStatus = model.AdtyEdgeCertStatusReady
				syncErr = ""
				syncNotAfter = issued.NotAfter
			} else if errors.Is(issueErr, errAdtyEdgeWaitingDNS) {
				nextStatus := model.AdtyEdgeCertStatusWaitingDNS
				if preserveReady {
					nextStatus = model.AdtyEdgeCertStatusReady
				}
				msg := adtyEdgeCertUserError(issueErr)
				updates["status"] = nextStatus
				updates["last_error"] = msg
				updates["next_run_at"] = finished.Add(adtyEdgeCertWaitingRetry).Unix()
				syncStatus = nextStatus
				syncErr = msg
				syncNotAfter = fresh.NotAfter
			} else {
				nextStatus := model.AdtyEdgeCertStatusFailed
				if preserveReady {
					nextStatus = model.AdtyEdgeCertStatusReady
				}
				msg := adtyEdgeCertUserError(issueErr)
				backoff := adtyEdgeFailureBackoff(fresh.Attempts, issueErr)
				updates["status"] = nextStatus
				updates["last_error"] = msg
				updates["attempts"] = fresh.Attempts + 1
				updates["next_run_at"] = finished.Add(backoff).Unix()
				syncStatus = nextStatus
				syncErr = msg
				syncNotAfter = fresh.NotAfter
				failures = append(failures, fmt.Errorf("edge cert %s: %w", fresh.CertName, issueErr))
			}

			// Persist with a detached timeout context so an already-issued certificate is
			// never dropped and the lease is never stranded if the outer task ctx expired.
			saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer saveCancel()
			res := model.DB.WithContext(saveCtx).Model(&model.AdtyEdgeCert{}).
				Where("id = ? AND lease_token = ?", fresh.Id, leaseToken).
				Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			leaseHeld = false
			if res.RowsAffected == 1 {
				adtySyncDomainEdgeCertColumns(saveCtx, &fresh, syncStatus, syncErr, syncNotAfter)
			}
			return nil
		}(); err != nil {
			return err
		}
	}
	return errors.Join(failures...)
}

const adtyNotifyTypeEdgeCertExpiry = "adty_edge_cert_expiry"

// adtyEmitEdgeCertExpiryAlerts notifies Root admins when active edge certificates
// cross the <15d, <7d, or <=24h expiry thresholds (GAP-P2-05 / R3-P2-10).
func adtyEmitEdgeCertExpiryAlerts(ctx context.Context, env string, activeCertNames []string, now time.Time) {
	if model.DB == nil || len(activeCertNames) == 0 {
		return
	}
	var certs []model.AdtyEdgeCert
	if err := model.DB.WithContext(ctx).
		Where("cert_name IN ?", activeCertNames).
		Where("status IN ? AND environment = ? AND cert_pem <> '' AND not_after > 0",
			[]string{
				model.AdtyEdgeCertStatusReady,
				model.AdtyEdgeCertStatusFailed,
				model.AdtyEdgeCertStatusWaitingDNS,
				model.AdtyEdgeCertStatusIssuing,
			}, env).
		Find(&certs).Error; err != nil {
		return
	}
	nowUnix := now.Unix()
	dayKey := now.In(adtyFixedBusinessLocation()).Format("2006-01-02")
	for _, cert := range certs {
		remaining := cert.NotAfter - nowUnix
		var tier, zhLevel, enLevel string
		switch {
		case remaining <= 24*3600:
			tier, zhLevel, enLevel = "24h", "24 小时内过期（高危）", "expiring within 24 hours (CRITICAL)"
		case remaining < 7*24*3600:
			tier, zhLevel, enLevel = "7d", "7 天内过期（紧急）", "expiring within 7 days (URGENT)"
		case remaining < 15*24*3600:
			tier, zhLevel, enLevel = "15d", "15 天内过期（预警）", "expiring within 15 days (WARNING)"
		default:
			continue
		}
		eventID := fmt.Sprintf("edge_cert_expiry:%s:%s:%s:%s", env, cert.CertName, tier, dayKey)
		certName := cert.CertName
		expAt := time.Unix(cert.NotAfter, 0).In(adtyFixedBusinessLocation()).Format("2006-01-02 15:04:05 MST")
		notifyAdminsWithEventID(eventID, adtyNotifyTypeEdgeCertExpiry, func(_ int, role int, _ dto.UserSetting) bool {
			return role == common.RoleRootUser
		}, func(lang string) (string, string) {
			if stringsHasZH(lang) {
				return fmt.Sprintf("边缘证书到期告警：%s（%s）", certName, zhLevel),
					fmt.Sprintf("大陆边缘证书 %s 将于 %s 到期，当前级别：%s。请检查自动续期状态与 DNS 解析。", certName, expAt, zhLevel)
			}
			return fmt.Sprintf("Edge certificate expiry alert: %s (%s)", certName, enLevel),
				fmt.Sprintf("Edge certificate %s expires at %s (%s). Please check ACME renewal status and DNS records.", certName, expAt, enLevel)
		})
	}
}

// CheckAdtyCustomEdgeCertNow performs an immediate ACME CNAME check and certificate
// issuance attempt for a single custom website domain, bypassing retry backoff while
// keeping the same per-row lease isolation as RunAdtyEdgeCertOnce.
// When onlyIfCNAMEConfigured is true, it checks DNS first and returns nil without
// modifying error fields if the owner has not opted into Mainland China acceleration.
func CheckAdtyCustomEdgeCertNow(ctx context.Context, domain *model.AdtySiteDomain, onlyIfCNAMEConfigured bool) error {
	cfg := resellerSetting()
	if domain == nil || domain.Id <= 0 || domain.ManagedBy == "platform" || adtyNormalizeDomainRole(domain.Role) != model.AdtySiteDomainRoleSite {
		return nil
	}
	if !cfg.EdgeMainlandEnabled || !cfg.CloudflareConfigured() {
		return nil
	}
	suffix := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.EdgeACMEAliasSuffix)), ".")
	certName := strings.ToLower(strings.TrimSpace(domain.Hostname))
	if suffix == "" || certName == "" {
		return nil
	}
	_, reservedHosts, err := adtyEdgeWebsiteHosts(ctx, cfg)
	if err != nil || reservedHosts[certName] {
		return err
	}
	hasCertTable, err := model.AdtyTableExists(model.DB.WithContext(ctx), &model.AdtyEdgeCert{})
	if err != nil || !hasCertTable {
		return err
	}
	// Re-verify the domain is still active/pending and its site is not deleting so a
	// concurrent remove/rebind cannot resurrect a deleted domain's edge certificate row.
	var liveDomain model.AdtySiteDomain
	liveRes := model.DB.WithContext(ctx).
		Joins("JOIN adty_sites ON adty_sites.id = adty_site_domains.site_id").
		Where("adty_site_domains.id = ? AND adty_site_domains.status IN ? AND adty_site_domains.desired_state IN ? AND adty_sites.status <> ?",
			domain.Id, []string{model.AdtySiteDomainPending, model.AdtySiteDomainActive}, []string{"", "serve", "redirect_only"}, model.AdtySiteStatusDeleting).
		Limit(1).Find(&liveDomain)
	if liveRes.Error != nil {
		return liveRes.Error
	}
	if liveRes.RowsAffected == 0 {
		return nil
	}
	now := time.Now()
	lastCheckedAt := max(domain.LastCheckedAt, liveDomain.LastCheckedAt)
	if !onlyIfCNAMEConfigured && lastCheckedAt > 0 && now.Sub(time.Unix(lastCheckedAt, 0)) < adtyEdgeCertCheckCooldown {
		return common.NewMessage("Please wait a moment before checking this domain's certificate again.")
	}
	alias := strings.TrimSpace(liveDomain.EdgeACMEAlias)
	if alias == "" {
		generated, genErr := adtyGenerateEdgeACMEAlias(domain.Id)
		if genErr != nil {
			return genErr
		}
		res := model.DB.WithContext(ctx).Model(&model.AdtySiteDomain{}).
			Where("id = ? AND status IN ? AND edge_acme_alias = ?", domain.Id, []string{model.AdtySiteDomainPending, model.AdtySiteDomainActive}, "").
			Update("edge_acme_alias", generated)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			alias = generated
			domain.EdgeACMEAlias = generated
		} else {
			var fresh model.AdtySiteDomain
			if err := model.DB.WithContext(ctx).Select("status", "edge_acme_alias").First(&fresh, domain.Id).Error; err == nil {
				if fresh.Status != model.AdtySiteDomainPending && fresh.Status != model.AdtySiteDomainActive {
					return nil
				}
				alias = strings.TrimSpace(fresh.EdgeACMEAlias)
				domain.EdgeACMEAlias = alias
			}
		}
	}
	if alias == "" {
		return nil
	}
	aliasFQDN := strings.ToLower(alias) + "." + suffix
	if onlyIfCNAMEConfigured {
		matched, _, dnsErr := adtyEdgeCheckCNAME(ctx, adtyEdgeChallengeHost(certName), aliasFQDN)
		if dnsErr != nil || !matched {
			return nil
		}
	}
	env := adtyEdgeACMEEnvironment(cfg)
	if err := adtyUpsertEdgeCertRow(ctx, certName, model.AdtyEdgeCertKindCustom, domain.Id, aliasFQDN, env); err != nil {
		return err
	}
	now = time.Now()
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	leaseToken := hex.EncodeToString(nonce)
	claim := model.DB.WithContext(ctx).Model(&model.AdtyEdgeCert{}).
		Where("cert_name = ? AND environment = ? AND lease_until <= ?", certName, env, now.Unix()).
		Updates(map[string]any{
			"lease_token": leaseToken,
			"lease_until": now.Add(adtyEdgeCertLeaseTTL).Unix(),
		})
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected == 0 {
		if onlyIfCNAMEConfigured {
			return nil
		}
		return common.NewMessage("A certificate check is already in progress for this domain. Please try again in a few seconds.")
	}
	leaseHeld := true
	defer func() {
		if !leaseHeld {
			return
		}
		relCtx, relCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer relCancel()
		_ = model.DB.WithContext(relCtx).Model(&model.AdtyEdgeCert{}).
			Where("cert_name = ? AND environment = ? AND lease_token = ?", certName, env, leaseToken).
			Updates(map[string]any{"lease_token": "", "lease_until": 0}).Error
	}()
	var fresh model.AdtyEdgeCert
	if err := model.DB.WithContext(ctx).Where("cert_name = ? AND environment = ? AND lease_token = ?", certName, env, leaseToken).First(&fresh).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			leaseHeld = false
			return nil
		}
		return err
	}
	skipMargin := adtyEdgePreserveReadyMargin
	if !onlyIfCNAMEConfigured {
		skipMargin = adtyEdgeRenewBefore
	}
	keepReadyOnError := fresh.Status == model.AdtyEdgeCertStatusReady &&
		fresh.Environment == env &&
		fresh.CertPEM != "" &&
		fresh.KeyEncrypted != "" &&
		fresh.NotAfter > now.Add(adtyEdgePreserveReadyMargin).Unix()
	preserveReady := keepReadyOnError && fresh.NotAfter > now.Add(skipMargin).Unix()
	if preserveReady {
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer saveCancel()
		if err := model.DB.WithContext(saveCtx).Model(&model.AdtyEdgeCert{}).
			Where("id = ? AND lease_token = ?", fresh.Id, leaseToken).
			Updates(map[string]any{"lease_token": "", "lease_until": 0}).Error; err == nil {
			leaseHeld = false
		}
		adtySyncDomainEdgeCertColumns(saveCtx, &fresh, model.AdtyEdgeCertStatusReady, "", fresh.NotAfter)
		if !onlyIfCNAMEConfigured {
			_ = model.DB.WithContext(saveCtx).Model(&model.AdtySiteDomain{}).Where("id = ?", domain.Id).Update("last_checked_at", now.Unix()).Error
		}
		return nil
	}
	if fresh.Status == model.AdtyEdgeCertStatusFailed && fresh.NextRunAt > now.Unix() && fresh.LastError == adtyEdgeRateLimitErrorMarker {
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer saveCancel()
		if err := model.DB.WithContext(saveCtx).Model(&model.AdtyEdgeCert{}).
			Where("id = ? AND lease_token = ?", fresh.Id, leaseToken).
			Updates(map[string]any{"lease_token": "", "lease_until": 0}).Error; err == nil {
			leaseHeld = false
		}
		if onlyIfCNAMEConfigured {
			return nil
		}
		return common.NewMessage(adtyEdgeRateLimitErrorMarker)
	}
	issued, issueErr := adtyIssueEdgeCert(ctx, cfg, &fresh, env)
	finished := time.Now()
	updates := map[string]any{
		"lease_token": "",
		"lease_until": 0,
	}
	var syncStatus, syncErr string
	var syncNotAfter int64
	if issueErr == nil {
		updates["status"] = model.AdtyEdgeCertStatusReady
		updates["cert_pem"] = issued.CertPEM
		updates["key_encrypted"] = issued.KeyEncrypted
		updates["not_before"] = issued.NotBefore
		updates["not_after"] = issued.NotAfter
		updates["last_error"] = ""
		updates["attempts"] = 0
		updates["last_issued_at"] = finished.Unix()
		nextRenew := time.Unix(issued.NotAfter, 0).Add(-adtyEdgeRenewBefore)
		if nextRenew.Before(finished.Add(time.Hour)) {
			nextRenew = finished.Add(time.Hour)
		}
		updates["next_run_at"] = nextRenew.Unix()
		syncStatus = model.AdtyEdgeCertStatusReady
		syncErr = ""
		syncNotAfter = issued.NotAfter
	} else if errors.Is(issueErr, errAdtyEdgeWaitingDNS) {
		nextStatus := model.AdtyEdgeCertStatusWaitingDNS
		if keepReadyOnError {
			nextStatus = model.AdtyEdgeCertStatusReady
		}
		msg := adtyEdgeCertUserError(issueErr)
		updates["status"] = nextStatus
		updates["last_error"] = msg
		updates["next_run_at"] = finished.Add(adtyEdgeCertWaitingRetry).Unix()
		syncStatus = nextStatus
		syncErr = msg
		syncNotAfter = fresh.NotAfter
	} else {
		nextStatus := model.AdtyEdgeCertStatusFailed
		if keepReadyOnError {
			nextStatus = model.AdtyEdgeCertStatusReady
		}
		msg := adtyEdgeCertUserError(issueErr)
		backoff := adtyEdgeFailureBackoff(fresh.Attempts, issueErr)
		updates["status"] = nextStatus
		updates["last_error"] = msg
		updates["attempts"] = fresh.Attempts + 1
		updates["next_run_at"] = finished.Add(backoff).Unix()
		syncStatus = nextStatus
		syncErr = msg
		syncNotAfter = fresh.NotAfter
	}
	// Persist using a detached DB context so an issued certificate or error state
	// is never dropped and the lease is never stranded if caller ctx timed out.
	saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer saveCancel()
	res := model.DB.WithContext(saveCtx).Model(&model.AdtyEdgeCert{}).
		Where("id = ? AND lease_token = ?", fresh.Id, leaseToken).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	leaseHeld = false
	if res.RowsAffected == 1 {
		adtySyncDomainEdgeCertColumns(saveCtx, &fresh, syncStatus, syncErr, syncNotAfter)
	}
	if !onlyIfCNAMEConfigured {
		_ = model.DB.WithContext(saveCtx).Model(&model.AdtySiteDomain{}).Where("id = ?", domain.Id).Update("last_checked_at", finished.Unix()).Error
	}
	return nil
}

// RetryAdtyEdgeCert resets backoff on one certificate (or the primary wildcard cert if empty).
func RetryAdtyEdgeCert(certName string) error {
	cfg := resellerSetting()
	target := strings.ToLower(strings.TrimSpace(certName))
	if target == "" {
		roots := adtyEdgeRootDomains(cfg)
		if len(roots) == 0 {
			return common.NewMessage("No root domain is configured")
		}
		target = "*." + roots[0]
	}
	var existing model.AdtyEdgeCert
	env := adtyEdgeACMEEnvironment(cfg)
	res := model.DB.Where("cert_name = ? AND environment = ?", target, env).Limit(1).Find(&existing)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		if _, err := adtyEnsureEdgeCertRows(context.Background(), cfg, adtyEdgeACMEEnvironment(cfg), time.Now()); err != nil {
			return err
		}
		res = model.DB.Where("cert_name = ? AND environment = ?", target, env).Limit(1).Find(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return common.NewMessage("Edge certificate record not found")
		}
	}
	if err := model.DB.Model(&model.AdtyEdgeCert{}).Where("id = ?", existing.Id).Updates(map[string]any{
		"next_run_at": 0,
		"last_error":  "",
	}).Error; err != nil {
		return err
	}
	if existing.DomainId > 0 && env == adtyEdgeACMEEnvironment(resellerSetting()) {
		q := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND status <> ?", existing.DomainId, model.AdtySiteDomainRemoved)
		if existing.Kind == model.AdtyEdgeCertKindCustom {
			aliasLabel := adtyEdgeAliasFirstLabel(existing.AliasFQDN)
			if aliasLabel == "" {
				return nil
			}
			q = q.Where("LOWER(TRIM(edge_acme_alias)) = ?", aliasLabel)
		}
		_ = q.Update("edge_cert_error", "").Error
	}
	return nil
}

// GetAdtyEdgeMainSiteCert returns the main site certificate row if enabled and present.
func GetAdtyEdgeMainSiteCert(cfg *adty_setting.ResellerSetting) (*model.AdtyEdgeCert, error) {
	mainHost, _, err := adtyEdgeWebsiteHosts(context.Background(), cfg)
	if err != nil || mainHost == "" {
		return nil, err
	}
	return adtyEdgeMainCertRow(mainHost, adtyEdgeACMEEnvironment(cfg))
}

func adtyEdgeMainCertRow(mainHost, env string) (*model.AdtyEdgeCert, error) {
	var row model.AdtyEdgeCert
	res := model.DB.Where("kind = ? AND cert_name = ? AND environment = ?", model.AdtyEdgeCertKindMain, mainHost, env).Limit(1).Find(&row)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	return &row, nil
}

func startAdtyEdgeCertTask() {
	RunAdtyTickerTask("edge_cert", time.Minute, func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 4*time.Minute)
		defer cancel()
		if err := RunAdtyEdgeCertOnce(ctx, time.Now()); err != nil {
			common.SysError(common.LogText("adty edge cert task: %s", err.Error()))
		}
	})
}
