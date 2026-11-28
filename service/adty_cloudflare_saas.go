package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"golang.org/x/net/publicsuffix"
	"gorm.io/gorm"
)

// adtyVerifyRecord 是给站长看的一条 DNS 记录。
type adtyVerifyRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// verifyRecordsForDomain 按域名托管方式生成验证记录：
// 平台域名使用 ssl.method=txt 且由阿里云自动化代写，须保留 Cloudflare 返回的 ownership_verification TXT；
// 站长自定义域名使用 ssl.method=http，CNAME 指向 cname_target 后由 Cloudflare 自动通过 HTTP 完成所有权与 SSL 签发，
// 无需再要求站长添加冗余的 ownership_verification TXT。
func verifyRecordsForDomain(domain *model.AdtySiteDomain, cnameTarget string, h *adtyCustomHostname) string {
	includeOwnershipTXT := domain != nil && domain.ManagedBy == "platform"
	host := ""
	if domain != nil {
		host = domain.Hostname
	}
	return verifyRecordsForMode(host, cnameTarget, h, includeOwnershipTXT)
}

func verifyRecordsForMode(hostname, cnameTarget string, h *adtyCustomHostname, includeOwnershipTXT bool) string {
	records := []adtyVerifyRecord{{Type: "CNAME", Name: hostname, Value: cnameTarget}}
	if h != nil {
		if includeOwnershipTXT && h.OwnershipVerification.Name != "" && h.OwnershipVerification.Value != "" {
			records = append(records, adtyVerifyRecord{Type: "TXT", Name: h.OwnershipVerification.Name, Value: h.OwnershipVerification.Value})
		}
		for _, record := range h.SSL.ValidationRecords {
			if record.TxtName != "" && record.TxtValue != "" {
				records = append(records, adtyVerifyRecord{Type: "TXT", Name: record.TxtName, Value: record.TxtValue})
			}
		}
	}
	data, _ := common.Marshal(records)
	return string(data)
}

// adtyMainHost 是主站的域名（来自后台的服务器地址），小写，没设就是空。
func adtyMainHost() string {
	parsed, err := url.Parse(strings.TrimSpace(system_setting.GetServerAddress()))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// adtyAPIBaseHost 是主站配置的 API 域名（来自 adty_site_setting.api_base_url），小写，没设就是空。
func adtyAPIBaseHost() string {
	parsed, err := url.Parse(strings.TrimSpace(adty_setting.GetSiteSetting().APIBaseURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// adtyRegistrableDomain 按公共后缀表取注册域名（eTLD+1），用来判断主站、CNAME 目标和回源域名下的子域名。
func adtyRegistrableDomain(host string) string {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return ""
	}
	if registrable, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && registrable != "" {
		return registrable
	}
	return host
}

func adtyHostUnder(host, domain string) bool {
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// normalizeCustomDomain 校验站长填的域名：小写、去掉末尾的点；必须是子域名（注册域本身拒绝，
// example.co.uk 这种多段后缀的根域名也拒绝），不能是 root_domains、cname_target、主站域名下的。
func normalizeCustomDomain(raw string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if host == "" || len(host) > 253 || adtyCustomDomainIsApex(host) {
		return "", ErrAdtyCustomDomainInvalid
	}
	for _, label := range strings.Split(host, ".") {
		if !adty_setting.ResellerLabelPattern.MatchString(label) {
			return "", ErrAdtyCustomDomainInvalid
		}
	}
	cfg := resellerSetting()
	blocked := append([]string{}, cfg.RootDomains...)
	if target := strings.ToLower(strings.TrimSpace(cfg.CnameTarget)); target != "" {
		blocked = append(blocked, adtyRegistrableDomain(target))
	}
	if fallback := strings.ToLower(strings.TrimSpace(cfg.FallbackOrigin)); fallback != "" {
		blocked = append(blocked, adtyRegistrableDomain(fallback))
	}
	if mainland := strings.ToLower(strings.TrimSpace(cfg.DomainMainlandTarget)); mainland != "" {
		blocked = append(blocked, adtyRegistrableDomain(mainland))
	}
	if acmeSuffix := strings.ToLower(strings.TrimSpace(cfg.EdgeACMEAliasSuffix)); acmeSuffix != "" {
		blocked = append(blocked, adtyRegistrableDomain(acmeSuffix))
	}
	if main := adtyMainHost(); main != "" && main != "localhost" {
		blocked = append(blocked, adtyRegistrableDomain(main))
	}
	if apiHost := adtyAPIBaseHost(); apiHost != "" && apiHost != "localhost" {
		blocked = append(blocked, adtyRegistrableDomain(apiHost))
	}
	blocked = append(blocked, strings.TrimPrefix(common.AdtyBrandURL, "https://"))
	for _, domain := range blocked {
		if adtyHostUnder(host, strings.ToLower(strings.TrimSpace(domain))) {
			return "", ErrAdtyCustomDomainInvalid
		}
	}
	return host, nil
}

// adtyCustomDomainIsApex 用公共后缀表判断主机名是不是注册域本身。认不出的也当作根域名拒绝。
func adtyCustomDomainIsApex(host string) bool {
	registrable, err := publicsuffix.EffectiveTLDPlusOne(host)
	return err != nil || registrable == host
}

const adtySiteDomainCreateAuditAction = "domain_create"

// adtyCustomDomainAllowCreate 检查这个站还能不能再新建一个自定义域名。
// reusingCountedRow 为真时，这一行已经是本站的 pending、active 或 failed，不占新名额；每小时新建数两种都算。
func adtyCustomDomainAllowCreate(tx *gorm.DB, siteId int, reusingCountedRow bool, now int64) error {
	newQuotaCount := 1
	if reusingCountedRow {
		newQuotaCount = 0
	}
	return adtyCustomDomainAllowCreateCount(tx, siteId, newQuotaCount, 1, now)
}

func adtyCustomDomainAllowCreateCount(tx *gorm.DB, siteId, newQuotaCount, createCount int, now int64) error {
	cfg := resellerSetting()
	if newQuotaCount > 0 {
		var counted int64
		err := tx.Model(&model.AdtySiteDomain{}).Where("managed_by <> ?", "platform").
			Where("site_id = ? AND status IN ?", siteId, []string{
				model.AdtySiteDomainPending, model.AdtySiteDomainActive, model.AdtySiteDomainFailed,
			}).Count(&counted).Error
		if err != nil {
			return err
		}
		if int(counted)+newQuotaCount > cfg.MaxCustomDomainsPerSite {
			return ErrAdtyCustomDomainLimit
		}
	}
	if createCount > 0 {
		var recentDomains int64
		if err := tx.Model(&model.AdtySiteDomain{}).Where("managed_by <> ?", "platform").
			Where("site_id = ? AND created_at >= ?", siteId, now-3600).Count(&recentDomains).Error; err != nil {
			return err
		}
		var recentAudits int64
		if err := tx.Model(&model.AdtySiteAudit{}).
			Where("site_id = ? AND action = ? AND created_at >= ?", siteId, adtySiteDomainCreateAuditAction, now-3600).Count(&recentAudits).Error; err != nil {
			return err
		}
		if int(max(recentDomains, recentAudits))+createCount > cfg.CustomDomainCreatesPerHour {
			return ErrAdtyCustomDomainRate
		}
	}
	return nil
}

func adtyNormalizeDomainRole(role string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		return model.AdtySiteDomainRoleSite
	}
	return role
}

func adtyCustomDomainRoleOccupied(tx *gorm.DB, siteId int, role string, excludeIds ...int) (bool, error) {
	query := tx.Model(&model.AdtySiteDomain{}).
		Where("site_id = ? AND managed_by <> ? AND status IN ?",
			siteId, "platform", []string{
				model.AdtySiteDomainPending, model.AdtySiteDomainActive, model.AdtySiteDomainFailed,
			})
	if role == model.AdtySiteDomainRoleSite {
		query = query.Where("role IN ?", []string{"", model.AdtySiteDomainRoleSite})
	} else {
		query = query.Where("role = ?", role)
	}
	var filtered []int
	for _, id := range excludeIds {
		if id > 0 {
			filtered = append(filtered, id)
		}
	}
	if len(filtered) > 0 {
		query = query.Where("id NOT IN ?", filtered)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func adtyGenerateEdgeACMEAlias(domainID int) (string, error) {
	if domainID <= 0 {
		return "", common.NewMessage("Invalid parameters")
	}
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return fmt.Sprintf("d%d-%s", domainID, hex.EncodeToString(buf)), nil
}

func adtyUpsertCustomDomainTx(tx *gorm.DB, cfg *adty_setting.ResellerSetting, siteId, ownerUserId int, host, role string, found bool, existing *model.AdtySiteDomain, now int64) (model.AdtySiteDomain, error) {
	token, err := adtyNewOwnershipToken()
	if err != nil {
		return model.AdtySiteDomain{}, err
	}
	// Fresh domains and same-site re-binds of a site's own verified domain only
	// require CNAME pointing to cname_target; reclaiming a hostname previously
	// bound or verified by another site (or orphaned by a hard-delete tombstone)
	// strictly requires a fresh TXT record until ownership is re-verified (R1-001).
	requireTXT := found && existing != nil && (existing.RequireOwnershipTXT ||
		(existing.VerifiedSiteId > 0 && existing.VerifiedSiteId != siteId) ||
		(existing.VerifiedSiteId == 0 && existing.SiteId != siteId))
	domain := model.AdtySiteDomain{
		SiteId: siteId, BoundBy: ownerUserId, Hostname: host, Role: role, OwnershipToken: token, RequireOwnershipTXT: requireTXT, Status: model.AdtySiteDomainPending,
		ManagedBy: "owner", DesiredState: "serve", ProviderZone: cfg.CloudflareZoneId, DNSTarget: cfg.CnameTarget,
		VerifyRecords: adtyOwnershipRecordsForMode(host, token, strings.TrimSpace(cfg.CnameTarget), requireTXT),
		LastCheckedAt: now, CreatedAt: now,
	}
	if cfg.DomainAutomationEnabled {
		domain.AutomationState = "queued"
	}
	if !found {
		if err := tx.Create(&domain).Error; err != nil {
			return model.AdtySiteDomain{}, err
		}
		if role == model.AdtySiteDomainRoleSite {
			alias, err := adtyGenerateEdgeACMEAlias(domain.Id)
			if err != nil {
				return model.AdtySiteDomain{}, err
			}
			if err := tx.Model(&model.AdtySiteDomain{}).Where("id = ?", domain.Id).Update("edge_acme_alias", alias).Error; err != nil {
				return model.AdtySiteDomain{}, err
			}
			domain.EdgeACMEAlias = alias
		}
	} else {
		domain.Id = existing.Id
		domain.Generation = existing.Generation + 1
		alias := ""
		if role == model.AdtySiteDomainRoleSite {
			if existing.SiteId == siteId && adtyNormalizeDomainRole(existing.Role) == model.AdtySiteDomainRoleSite && strings.TrimSpace(existing.EdgeACMEAlias) != "" {
				alias = strings.TrimSpace(existing.EdgeACMEAlias)
			} else {
				var err error
				alias, err = adtyGenerateEdgeACMEAlias(existing.Id)
				if err != nil {
					return model.AdtySiteDomain{}, err
				}
			}
		}
		domain.EdgeACMEAlias = alias
		domain.VerifiedSiteId = existing.VerifiedSiteId
		if err := tx.Model(&model.AdtySiteDomain{}).Where("id = ?", existing.Id).Updates(map[string]any{
			"site_id": siteId, "bound_by": ownerUserId, "role": role, "ownership_token": token, "require_ownership_txt": requireTXT, "cf_hostname_id": "", "status": model.AdtySiteDomainPending,
			"ssl_status": "", "verify_records": domain.VerifyRecords, "turnstile_widget": "",
			"last_error": "", "last_checked_at": now, "created_at": now,
			"edge_acme_alias": alias, "edge_cert_status": "", "edge_cert_error": "", "edge_cert_not_after": 0,
			"managed_by": "owner", "desired_state": "serve", "automation_state": domain.AutomationState, "provider_zone": cfg.CloudflareZoneId, "dns_root": "", "dns_target": cfg.CnameTarget, "dns_records": "", "mainland_target": "", "lease_token": "", "lease_until": 0, "next_run_at": 0, "attempts": 0, "cf_create_started_at": 0, "generation": gorm.Expr("generation + 1"),
		}).Error; err != nil {
			return model.AdtySiteDomain{}, err
		}
	}
	if err := adtyInvalidateCustomEdgeCertTx(tx, domain.Id, host); err != nil {
		return model.AdtySiteDomain{}, err
	}
	if err := tx.Create(&model.AdtySiteAudit{
		SiteId:     siteId,
		Action:     adtySiteDomainCreateAuditAction,
		OperatorId: ownerUserId,
		NewValue:   host,
		CreatedAt:  now,
	}).Error; err != nil {
		return model.AdtySiteDomain{}, err
	}
	return domain, nil
}

func adtyLockSiteRow(tx *gorm.DB, id int, current *model.AdtySite) error {
	if err := tx.Model(&model.AdtySite{}).Where("id = ?", id).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
		return err
	}
	return model.AdtyLockForUpdate(tx).First(current, id).Error
}

// adtyOwnerSite 是这个用户名下能绑定域名的站：active 或 paused；closing 时返回 ErrAdtySiteClosing。
func adtyOwnerSite(ownerUserId int) (*model.AdtySite, error) {
	var site model.AdtySite
	err := model.DB.Where("owner_user_id = ? AND status IN ?", ownerUserId,
		[]string{model.AdtySiteStatusActive, model.AdtySiteStatusPaused}).First(&site).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var closingSite model.AdtySite
		if closingErr := model.DB.Select("id").Where("owner_user_id = ? AND status = ?", ownerUserId, model.AdtySiteStatusClosing).First(&closingSite).Error; closingErr == nil {
			return nil, ErrAdtySiteClosing
		} else if !errors.Is(closingErr, gorm.ErrRecordNotFound) {
			return nil, closingErr
		}
		return nil, ErrAdtySiteNotFound
	}
	return &site, err
}

// adtyCloudflareUserError 把 Cloudflare 的错误换成给人看的提示；原始错误只记日志（不含响应原文和 Token）。
func adtyCloudflareUserError(err error) error {
	var apiErr *AdtyCloudflareError
	if errors.As(err, &apiErr) {
		common.SysError(common.LogText("cloudflare request failed: status=%d code=%d", apiErr.StatusCode, apiErr.Code))
		if apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden {
			return ErrAdtyCloudflareRejected
		}
		return ErrAdtyCloudflareFailed
	}
	common.SysError(common.LogText("cloudflare request failed: %s", err.Error()))
	return ErrAdtyCloudflareFailed
}

// AddAdtySiteDomain 给站长的站绑定一个自定义域名。首次绑定或同站重绑验证 CNAME 指向目标
// （跨站重用或孤立历史域名须验证归属 TXT）后再在 Cloudflare 建主机名。
// 别的站 pending、active、failed 的主机名算占用。removed 可以重加，但必须换新令牌并重新验证。
func AddAdtySiteDomain(ctx context.Context, ownerUserId int, rawHost string) (*model.AdtySiteDomain, error) {
	return AddAdtySiteDomainWithRole(ctx, ownerUserId, rawHost, model.AdtySiteDomainRoleSite)
}

// AddAdtySiteDomainWithRole 是 AddAdtySiteDomain 的带用途版本：role 只有 site（站点域名）
// 和 base_url（API 地址）两种，空值按 site 处理。数量仍受 MaxCustomDomainsPerSite 限制。
func AddAdtySiteDomainWithRole(ctx context.Context, ownerUserId int, rawHost, role string) (*model.AdtySiteDomain, error) {
	cfg := resellerSetting()
	if !cfg.CustomDomainEnabled || !cfg.CloudflareConfigured() {
		return nil, ErrAdtyCustomDomainOff
	}
	site, err := adtyOwnerSite(ownerUserId)
	if err != nil {
		return nil, err
	}
	host, err := normalizeCustomDomain(rawHost)
	if err != nil {
		return nil, err
	}
	role = strings.ToLower(strings.TrimSpace(role))
	switch role {
	case "", model.AdtySiteDomainRoleSite:
		role = model.AdtySiteDomainRoleSite
	case model.AdtySiteDomainRoleBaseURL:
	default:
		return nil, ErrAdtyCustomDomainRoleInvalid
	}
	var domain model.AdtySiteDomain
	skipAttach := false
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lockedSite model.AdtySite
		if err := adtyLockSiteRow(tx, site.Id, &lockedSite); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if lockedSite.OwnerUserId != ownerUserId {
			return ErrAdtySiteNotFound
		}
		if lockedSite.Status == model.AdtySiteStatusClosing {
			return ErrAdtySiteClosing
		}
		if lockedSite.Status != model.AdtySiteStatusActive && lockedSite.Status != model.AdtySiteStatusPaused {
			return ErrAdtySiteNotFound
		}
		var existing model.AdtySiteDomain
		result := tx.Where("hostname = ?", host).Limit(1).Find(&existing)
		if result.Error != nil {
			return result.Error
		}
		found := result.RowsAffected > 0
		if found {
			// Re-read after taking the same lock used by checker and removal.
			if err := adtyLockDomainRow(tx, existing.Id, &existing); err != nil {
				return err
			}
		}
		if found && existing.Status != model.AdtySiteDomainRemoved && existing.DesiredState == "removed" {
			return common.NewMessage("Domain removal is in progress; please try again shortly")
		}
		if found && existing.Status != model.AdtySiteDomainRemoved && existing.LeaseUntil > time.Now().Unix() && existing.LeaseToken != "" {
			if strings.HasPrefix(existing.LeaseToken, "remove:") {
				return common.NewMessage("Domain removal is in progress; please try again shortly")
			}
			return common.NewMessage("Domain automation is in progress for this site; please try again shortly")
		}
		if found && existing.SiteId != site.Id && existing.Status != model.AdtySiteDomainRemoved {
			return ErrAdtyCustomDomainTaken
		}
		if found && existing.SiteId == site.Id && (existing.Status == model.AdtySiteDomainPending || existing.Status == model.AdtySiteDomainActive) {
			if existing.ManagedBy != "platform" && adtyNormalizeDomainRole(existing.Role) == role {
				domain = existing
				skipAttach = existing.Status == model.AdtySiteDomainActive || existing.CFHostnameId != ""
				return nil
			}
			return ErrAdtyCustomDomainRoleLimit
		}
		var activeCustomCount int64
		if err := tx.Model(&model.AdtySiteDomain{}).
			Where("site_id = ? AND managed_by <> ? AND status <> ?", site.Id, "platform", model.AdtySiteDomainRemoved).
			Count(&activeCustomCount).Error; err != nil {
			return err
		}
		if activeCustomCount == 0 {
			return common.NewMessage("Please configure both website and API custom domains together first")
		}
		excludeId := 0
		if found {
			excludeId = existing.Id
		}
		occupied, err := adtyCustomDomainRoleOccupied(tx, site.Id, role, excludeId)
		if err != nil {
			return err
		}
		if occupied {
			return ErrAdtyCustomDomainRoleLimit
		}
		now := time.Now().Unix()
		reusingCounted := found && existing.SiteId == site.Id && existing.Status != model.AdtySiteDomainRemoved
		if err := adtyCustomDomainAllowCreate(tx, site.Id, reusingCounted, now); err != nil {
			return err
		}
		domain, err = adtyUpsertCustomDomainTx(tx, cfg, site.Id, ownerUserId, host, role, found, &existing, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !skipAttach {
		if err := adtyAttachCustomHostname(ctx, &domain); err != nil {
			return nil, err
		}
	}
	return &domain, nil
}

// AddAdtySiteDomainPair 在同一个数据库事务里同时绑定一个站点域名（role=site）和一个 API 域名（role=base_url）。
// 任一域名校验失败、被其他站点占用、或对应用途槽位已被其他自定义域名占用时整体回滚，不产生半成品。
func AddAdtySiteDomainPair(ctx context.Context, ownerUserId int, rawSiteHost, rawAPIHost string) ([]model.AdtySiteDomain, error) {
	cfg := resellerSetting()
	if !cfg.CustomDomainEnabled || !cfg.CloudflareConfigured() {
		return nil, ErrAdtyCustomDomainOff
	}
	site, err := adtyOwnerSite(ownerUserId)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rawSiteHost) == "" || strings.TrimSpace(rawAPIHost) == "" {
		return nil, ErrAdtyCustomDomainPairRequired
	}
	siteHost, err := normalizeCustomDomain(rawSiteHost)
	if err != nil {
		return nil, err
	}
	apiHost, err := normalizeCustomDomain(rawAPIHost)
	if err != nil {
		return nil, err
	}
	if siteHost == apiHost {
		return nil, ErrAdtyCustomDomainPairSame
	}

	domains := make([]model.AdtySiteDomain, 2)
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lockedSite model.AdtySite
		if err := adtyLockSiteRow(tx, site.Id, &lockedSite); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if lockedSite.OwnerUserId != ownerUserId {
			return ErrAdtySiteNotFound
		}
		if lockedSite.Status == model.AdtySiteStatusClosing {
			return ErrAdtySiteClosing
		}
		if lockedSite.Status != model.AdtySiteStatusActive && lockedSite.Status != model.AdtySiteStatusPaused {
			return ErrAdtySiteNotFound
		}

		type pairItem struct {
			host       string
			role       string
			found      bool
			existing   model.AdtySiteDomain
			idempotent bool
		}
		items := [2]pairItem{
			{host: siteHost, role: model.AdtySiteDomainRoleSite},
			{host: apiHost, role: model.AdtySiteDomainRoleBaseURL},
		}

		for i := range items {
			res := tx.Where("hostname = ?", items[i].host).Limit(1).Find(&items[i].existing)
			if res.Error != nil {
				return res.Error
			}
			items[i].found = res.RowsAffected > 0
		}

		// Lock any existing rows in ascending ID order to avoid lock-order deadlocks.
		lockOrder := []int{}
		for i := range items {
			if items[i].found {
				lockOrder = append(lockOrder, i)
			}
		}
		if len(lockOrder) == 2 && items[lockOrder[0]].existing.Id > items[lockOrder[1]].existing.Id {
			lockOrder[0], lockOrder[1] = lockOrder[1], lockOrder[0]
		}
		for _, idx := range lockOrder {
			if err := adtyLockDomainRow(tx, items[idx].existing.Id, &items[idx].existing); err != nil {
				return err
			}
		}

		// Validate ownership and idempotency for BOTH hosts before mutating either.
		var excludeIds []int
		newQuotaCount := 0
		createCount := 0
		for i := range items {
			item := &items[i]
			if item.found && item.existing.Status != model.AdtySiteDomainRemoved && item.existing.DesiredState == "removed" {
				return common.NewMessage("Domain removal is in progress; please try again shortly")
			}
			if item.found && item.existing.Status != model.AdtySiteDomainRemoved && item.existing.LeaseUntil > time.Now().Unix() && item.existing.LeaseToken != "" {
				if strings.HasPrefix(item.existing.LeaseToken, "remove:") {
					return common.NewMessage("Domain removal is in progress; please try again shortly")
				}
				return common.NewMessage("Domain automation is in progress for this site; please try again shortly")
			}
			if item.found && item.existing.SiteId != site.Id && item.existing.Status != model.AdtySiteDomainRemoved {
				return ErrAdtyCustomDomainTaken
			}
			if item.found && item.existing.SiteId == site.Id {
				excludeIds = append(excludeIds, item.existing.Id)
				if item.existing.Status == model.AdtySiteDomainPending || item.existing.Status == model.AdtySiteDomainActive {
					if item.existing.ManagedBy != "platform" && adtyNormalizeDomainRole(item.existing.Role) == item.role {
						item.idempotent = true
						continue
					}
					return ErrAdtyCustomDomainRoleLimit
				}
			}
			createCount++
			reusingCounted := item.found && item.existing.SiteId == site.Id && item.existing.Status != model.AdtySiteDomainRemoved
			if !reusingCounted {
				newQuotaCount++
			}
		}

		// Enforce 1-per-role custom domain slot cap for BOTH roles.
		for i := range items {
			occupied, err := adtyCustomDomainRoleOccupied(tx, site.Id, items[i].role, excludeIds...)
			if err != nil {
				return err
			}
			if occupied {
				return ErrAdtyCustomDomainRoleLimit
			}
		}

		now := time.Now().Unix()
		if err := adtyCustomDomainAllowCreateCount(tx, site.Id, newQuotaCount, createCount, now); err != nil {
			return err
		}

		for i := range items {
			if items[i].idempotent {
				domains[i] = items[i].existing
				continue
			}
			created, err := adtyUpsertCustomDomainTx(tx, cfg, site.Id, ownerUserId, items[i].host, items[i].role, items[i].found, &items[i].existing, now)
			if err != nil {
				return err
			}
			domains[i] = created
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var attachErr error
	for i := range domains {
		if err := adtyAttachCustomHostname(ctx, &domains[i]); err != nil && attachErr == nil {
			attachErr = err
		}
	}
	if attachErr != nil {
		return nil, attachErr
	}
	return domains, nil
}
