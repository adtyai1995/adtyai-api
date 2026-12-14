package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func adtyAssignCheckedDomainTurnstile(ctx context.Context, domain *model.AdtySiteDomain, leaseToken string) error {
	if domain.Status != model.AdtySiteDomainActive || domain.TurnstileWidget != "" {
		return nil
	}
	widget, err := adtyTurnstileAssign(ctx, domain.Hostname)
	if err != nil {
		common.SysError(common.LogText("turnstile assign for domain %d failed", domain.Id))
		return nil
	}
	if widget == "" {
		return nil
	}
	var rowsAffected int64
	compensateRemove := false
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, domain.Id, &current); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				compensateRemove = true
				return nil
			}
			return err
		}
		if current.LeaseToken != leaseToken {
			return nil
		}
		if current.Status == model.AdtySiteDomainRemoved || current.DesiredState == "removed" || current.DesiredState == "redirect_only" {
			compensateRemove = true
			return nil
		}
		if current.SiteId != domain.SiteId || current.Hostname != domain.Hostname || current.OwnershipToken != domain.OwnershipToken ||
			current.Status != model.AdtySiteDomainActive || current.CFHostnameId != domain.CFHostnameId ||
			current.AutomationState != "" || current.TurnstileWidget != "" {
			return nil
		}
		var site model.AdtySite
		if err := tx.Select("id", "status").First(&site, current.SiteId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				compensateRemove = true
				return nil
			}
			return err
		}
		if site.Status == model.AdtySiteStatusDeleting {
			compensateRemove = true
			return nil
		}
		res := adtyDomainSnapshotQuery(tx, &current).Where("lease_token = ? AND turnstile_widget = ?", leaseToken, "").Update("turnstile_widget", widget)
		if res.Error != nil {
			return res.Error
		}
		rowsAffected = res.RowsAffected
		return nil
	}); err != nil {
		return err
	}
	if compensateRemove {
		_ = adtyTurnstileRemoveDomain(ctx, widget, domain.Hostname)
		return nil
	}
	if rowsAffected > 0 {
		domain.TurnstileWidget = widget
	}
	return nil
}

// RunAdtySiteDomainCheckOnce 查一遍 pending 的域名：status 和 ssl.status 都 active 才改成 active 并登记
// Turnstile；超过 72 小时还没通就标 failed，并删掉 Cloudflare 上的主机名。active 但还没登记进 widget 的也重试登记。
func RunAdtySiteDomainCheckOnce(ctx context.Context, now time.Time) error {
	cfg := resellerSetting()
	if !cfg.CloudflareConfigured() {
		return nil
	}
	var domains []model.AdtySiteDomain
	nonDeletingSites := model.DB.Model(&model.AdtySite{}).Select("id").Where("status <> ?", model.AdtySiteStatusDeleting)
	if err := model.DB.WithContext(ctx).
		Where("automation_state = ? AND lease_until <= ? AND site_id IN (?)", "", now.Unix(), nonDeletingSites).
		Where("status IN ?", []string{model.AdtySiteDomainPending, model.AdtySiteDomainActive}).
		Find(&domains).Error; err != nil {
		return err
	}
	changed := false
	// 一行坏域名不能把整轮停在自己身上：后面的行照样要查。失败逐行留痕，全部跑完
	// 再一起报上去——改成 continue 不等于让 DB 故障看不见。
	var failures []string
	for i := range domains {
		activated, err := adtyCheckDomainSnapshot(ctx, &domains[i], now)
		if err != nil {
			common.SysError(common.LogText("adty domain check failed for domain %d: %s", domains[i].Id, err.Error()))
			failures = append(failures, fmt.Sprintf("domain %d: %s", domains[i].Id, err.Error()))
			continue
		}
		changed = changed || activated
	}
	if changed {
		InvalidateAdtySiteCache()
	}
	if len(failures) > 0 {
		return fmt.Errorf("adty domain check failed for %d of %d domains: %s", len(failures), len(domains), strings.Join(failures, "; "))
	}
	return nil
}

func adtyCheckDomainSnapshot(ctx context.Context, snapshot *model.AdtySiteDomain, now time.Time) (changed bool, err error) {
	if snapshot == nil || snapshot.Id <= 0 {
		return false, nil
	}
	unlock := adtyDomainLocks.Lock(snapshot.Id)
	defer unlock()

	// Tx1: Validate preconditions and acquire a short lifecycle lease.
	domain, leaseToken, acquired, err := adtyAcquireDomainLifecycleLease(
		ctx, snapshot, "check", now.Unix(),
		model.AdtySiteDomainActive, model.AdtySiteDomainPending,
	)
	if err != nil || !acquired {
		return false, err
	}
	defer adtyReleaseDomainLease(domain.Id, leaseToken)

	syncSnapshot := func() {
		domain.LeaseToken, domain.LeaseUntil = "", 0
		*snapshot = domain
	}

	cfg := resellerSetting()
	zone := adtyDomainEffectiveZone(&domain, cfg)
	if domain.Status == model.AdtySiteDomainActive {
		detail, err := AdtyCloudflare.getCustomHostname(ctx, zone, domain.CFHostnameId)
		if err != nil {
			return false, err
		}
		if detail.Status != "active" || detail.SSL.Status != "active" {
			rowsAffected, err := adtyUpdateLeasedDomainSnapshot(ctx, &domain, leaseToken, map[string]any{
				"status":          model.AdtySiteDomainPending,
				"ssl_status":      detail.SSL.Status,
				"verify_records":  verifyRecordsForDomain(&domain, strings.TrimSpace(cfg.CnameTarget), detail),
				"last_checked_at": now.Unix(),
				"pending_since":   now.Unix(),
				"attempts":        0,
			})
			if err != nil {
				return false, err
			}
			if rowsAffected > 0 {
				changed = true
				domain.Status = model.AdtySiteDomainPending
				domain.SSLStatus = detail.SSL.Status
				domain.LastCheckedAt = now.Unix()
				domain.PendingSince = now.Unix()
				domain.Attempts = 0
				syncSnapshot()
			}
			return changed, nil
		}
		if err := adtyProbeDomainHTTPS(ctx, &domain); err != nil {
			attempts := domain.Attempts + 1
			errMsg := adtyDomainAutomationUserError(err).Error()
			updates := map[string]any{
				"attempts":        attempts,
				"last_error":      errMsg,
				"last_checked_at": now.Unix(),
			}
			demote := attempts >= adtyActiveDomainProbeDemoteThreshold
			if demote {
				updates["status"] = model.AdtySiteDomainPending
				updates["pending_since"] = now.Unix()
			}
			rowsAffected, updErr := adtyUpdateLeasedDomainSnapshot(ctx, &domain, leaseToken, updates)
			if updErr != nil {
				return false, updErr
			}
			if rowsAffected > 0 {
				domain.Attempts = attempts
				domain.LastError = errMsg
				domain.LastCheckedAt = now.Unix()
				if demote {
					changed = true
					domain.Status = model.AdtySiteDomainPending
					domain.PendingSince = now.Unix()
				}
				syncSnapshot()
			}
			return changed, nil
		}
		if domain.Attempts != 0 || domain.LastError != "" {
			rowsAffected, updErr := adtyUpdateLeasedDomainSnapshot(ctx, &domain, leaseToken, map[string]any{
				"attempts":        0,
				"last_error":      "",
				"last_checked_at": now.Unix(),
			})
			if updErr != nil {
				return false, updErr
			}
			if rowsAffected > 0 {
				domain.Attempts = 0
				domain.LastError = ""
				domain.LastCheckedAt = now.Unix()
			}
		}
		if err := adtyAssignCheckedDomainTurnstile(ctx, &domain, leaseToken); err != nil {
			return false, err
		}
		syncSnapshot()
		return false, nil
	}
	if domain.Status != model.AdtySiteDomainPending {
		return false, nil
	}
	pendingStart := domain.PendingSince
	if pendingStart <= 0 {
		pendingStart = domain.CreatedAt
	}
	if domain.CFHostnameId == "" {
		if now.Sub(time.Unix(pendingStart, 0)) > adtyCustomDomainTimeout {
			if err := adtyMarkCustomDomainFailed(ctx, zone, &domain, leaseToken, map[string]any{"last_checked_at": now.Unix()}); err != nil {
				return false, err
			}
			syncSnapshot()
			return false, nil
		}
		if err := adtyAttachCustomHostnameWithLease(ctx, &domain, leaseToken, true); err != nil {
			// Cloudflare 拒绝这个主机名（非法、已被别的 zone 占用、token 缺权限……）
			// 是这一行的属性，不是整批的：记账，并让超时判断也能看到它。
			// 其它错误（DB 写失败之类）照旧上抛：事务已经坏了，不能装作没事。
			if !errors.Is(err, ErrAdtyCloudflareFailed) && !errors.Is(err, ErrAdtyCloudflareRejected) {
				return false, err
			}
			updates := map[string]any{"last_checked_at": now.Unix(), "last_error": adtyDomainAutomationUserError(err).Error()}
			if now.Sub(time.Unix(pendingStart, 0)) > adtyCustomDomainTimeout {
				if failErr := adtyMarkCustomDomainFailed(ctx, zone, &domain, leaseToken, updates); failErr != nil {
					return false, failErr
				}
				syncSnapshot()
				return false, nil
			}
			if _, updErr := adtyUpdateLeasedDomainSnapshot(ctx, &domain, leaseToken, updates); updErr != nil {
				return false, updErr
			}
			syncSnapshot()
			return false, nil
		}
		if domain.CFHostnameId == "" {
			updates := map[string]any{"last_checked_at": now.Unix()}
			if now.Sub(time.Unix(pendingStart, 0)) > adtyCustomDomainTimeout {
				if failErr := adtyMarkCustomDomainFailed(ctx, zone, &domain, leaseToken, updates); failErr != nil {
					return false, failErr
				}
				syncSnapshot()
				return false, nil
			}
			if _, updErr := adtyUpdateLeasedDomainSnapshot(ctx, &domain, leaseToken, updates); updErr != nil {
				return false, updErr
			}
			syncSnapshot()
			return false, nil
		}
	}
	updates := map[string]any{"last_checked_at": now.Unix()}
	detail, err := AdtyCloudflare.getCustomHostname(ctx, zone, domain.CFHostnameId)
	var cfErr *AdtyCloudflareError
	switch {
	case err != nil && errors.As(err, &cfErr) && cfErr.StatusCode == http.StatusNotFound:
		// Remote Cloudflare custom hostname was deleted externally; clear stale local ID
		// so the next check/retry immediately recreates it instead of looping on 404.
		_ = model.DeleteAdtyDomainCloudResourcesMatching(model.DB.WithContext(ctx), domain.Id, adtyCustomHostnameGeneration(&domain), zone)
		updates["cf_hostname_id"] = ""
		updates["cf_create_started_at"] = 0
		updates["last_error"] = adtyDomainAutomationUserError(err).Error()
	case err != nil:
		// 网络或 Cloudflare 出错：保持 pending，下次再查。
		updates["last_error"] = adtyDomainAutomationUserError(err).Error()
	case detail.Status == "active" && detail.SSL.Status == "active":
		if err := adtyProbeDomainHTTPS(ctx, &domain); err != nil {
			updates["last_error"] = adtyDomainAutomationUserError(err).Error()
		} else {
			updates["status"], updates["ssl_status"], updates["last_error"], updates["attempts"] = model.AdtySiteDomainActive, detail.SSL.Status, "", 0
			updates["verified_site_id"] = domain.SiteId
			updates["require_ownership_txt"] = false
			updates["pending_since"] = int64(0)
		}
	default:
		updates["ssl_status"] = detail.SSL.Status
		updates["verify_records"] = verifyRecordsForDomain(&domain, strings.TrimSpace(cfg.CnameTarget), detail)
		if len(detail.VerificationErrors) > 0 {
			updates["last_error"] = strings.Join(detail.VerificationErrors, "; ")
		}
	}
	if updates["status"] == nil && now.Sub(time.Unix(pendingStart, 0)) > adtyCustomDomainTimeout {
		if failErr := adtyMarkCustomDomainFailed(ctx, zone, &domain, leaseToken, updates); failErr != nil {
			return false, failErr
		}
		syncSnapshot()
		return false, nil
	}
	rowsAffected, err := adtyUpdateLeasedDomainSnapshot(ctx, &domain, leaseToken, updates)
	if err != nil {
		return false, err
	}
	if rowsAffected > 0 && updates["status"] == model.AdtySiteDomainActive {
		changed = true
		domain.Status = model.AdtySiteDomainActive
		domain.SSLStatus = detail.SSL.Status
		domain.LastError = ""
		domain.Attempts = 0
		domain.VerifiedSiteId = domain.SiteId
		domain.RequireOwnershipTXT = false
		domain.PendingSince = 0
		if err := adtyAssignCheckedDomainTurnstile(ctx, &domain, leaseToken); err != nil {
			return changed, err
		}
	}
	syncSnapshot()
	return changed, nil
}

func startAdtySiteDomainTask() {
	var nextLegacyCheck time.Time
	RunAdtyTickerTask("site_domain", 15*time.Second, func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 4*time.Minute)
		defer cancel()
		if err := RunAdtyDomainAutomationOnce(ctx, time.Now()); err != nil {
			common.SysError(common.LogText("custom domain automation: %s", err.Error()))
		}
		if time.Now().After(nextLegacyCheck) {
			if err := RunAdtySiteDomainCheckOnce(ctx, time.Now()); err != nil {
				common.SysError(common.LogText("custom domain check task: %s", err.Error()))
			}
			nextLegacyCheck = time.Now().Add(5 * time.Minute)
		}
	})
}

// ListAdtySiteDomains 列出站长自己站上没删除的自定义域名。closing 仍可查看（11.6）。
func ListAdtySiteDomains(ownerUserId int) ([]model.AdtySiteDomain, error) {
	site, err := AdtyOwnerSite(ownerUserId)
	if errors.Is(err, ErrAdtySiteNotOwner) {
		return nil, ErrAdtySiteNotFound
	}
	if err != nil {
		return nil, err
	}
	return ListAdtySiteDomainsBySiteID(site.Id)
}

// ListAdtySiteDomainsBySiteID lists non-removed domains for an explicit site ID
// (including closed/archived sites accessed via archived_site_id accounting endpoints).
func ListAdtySiteDomainsBySiteID(siteID int) ([]model.AdtySiteDomain, error) {
	domains := []model.AdtySiteDomain{}
	err := model.DB.Where("site_id = ? AND status <> ?", siteID, model.AdtySiteDomainRemoved).Order("id").Find(&domains).Error
	if err != nil {
		return nil, err
	}
	for i := range domains {
		if domains[i].ManagedBy != "platform" && adtyNormalizeDomainRole(domains[i].Role) == model.AdtySiteDomainRoleSite && strings.TrimSpace(domains[i].EdgeACMEAlias) == "" {
			if alias, genErr := adtyGenerateEdgeACMEAlias(domains[i].Id); genErr == nil {
				res := model.DB.Model(&model.AdtySiteDomain{}).
					Where("id = ? AND edge_acme_alias = ?", domains[i].Id, "").
					Update("edge_acme_alias", alias)
				if res.Error == nil {
					if res.RowsAffected > 0 {
						domains[i].EdgeACMEAlias = alias
					} else {
						var fresh model.AdtySiteDomain
						if model.DB.Select("edge_acme_alias").First(&fresh, domains[i].Id).Error == nil {
							domains[i].EdgeACMEAlias = fresh.EdgeACMEAlias
						}
					}
				}
			}
		}
	}
	if err := ProjectAdtyDomainEdgeCertificates(context.Background(), domains); err != nil {
		return nil, err
	}
	return domains, nil
}
