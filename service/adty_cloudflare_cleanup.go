package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

// Archived domains are limited to the external websites bound by the requesting owner.
func adtyArchivedWebsiteDomains(db *gorm.DB, ownerID, siteID int) *gorm.DB {
	sites := db.Model(&model.AdtySite{}).Select("id").Where("id = ? AND status = ?", siteID, model.AdtySiteStatusClosed)
	owned := db.Model(&model.AdtySite{}).Select("id").Where("id = ? AND owner_user_id = ?", siteID, ownerID)
	return db.Model(&model.AdtySiteDomain{}).Where("site_id IN (?) AND role = ? AND managed_by <> ?", sites, model.AdtySiteDomainRoleSite, "platform").
		Where("(bound_by = ? OR (COALESCE(bound_by,0) = 0 AND site_id IN (?)))", ownerID, owned)
}

func ListAdtyArchivedWebsiteDomains(ownerID, siteID int) ([]model.AdtySiteDomain, error) {
	var rows []model.AdtySiteDomain
	err := adtyArchivedWebsiteDomains(model.DB, ownerID, siteID).Where("status <> ? AND desired_state <> ?", model.AdtySiteDomainRemoved, "removed").Order("id").Find(&rows).Error
	if err == nil {
		err = ProjectAdtyDomainEdgeCertificates(context.Background(), rows)
	}
	return rows, err
}

func RemoveAdtyArchivedWebsiteDomain(ctx context.Context, ownerID, siteID, domainID int) error {
	var domain model.AdtySiteDomain
	lookup := adtyArchivedWebsiteDomains(model.DB, ownerID, siteID).Where("id = ?", domainID).Limit(1).Find(&domain)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return ErrAdtySiteNotFound
	}
	return removeAdtySiteDomain(ctx, &domain)
}

// RemoveAdtySiteDomain 是站长删除自己站上的域名（含公示期 closing 站点）。
func RemoveAdtySiteDomain(ctx context.Context, ownerUserId, domainId int) error {
	var site model.AdtySite
	if err := model.DB.Where("owner_user_id = ? AND status IN ?", ownerUserId,
		[]string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).First(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAdtySiteNotFound
		}
		return err
	}
	var domain model.AdtySiteDomain
	if model.DB.Where("id = ? AND site_id = ?", domainId, site.Id).Limit(1).Find(&domain).RowsAffected == 0 {
		return ErrAdtySiteNotFound
	}
	if domain.ManagedBy == "platform" {
		return common.NewMessage("Platform domains are managed by the platform")
	}
	return removeAdtySiteDomain(ctx, &domain)
}

func RemoveAdtySiteDomainByAdminForActor(ctx context.Context, domainId, actorID, actorRole int, denyAdminTarget bool) error {
	var domain model.AdtySiteDomain
	if model.DB.Where("id = ?", domainId).Limit(1).Find(&domain).RowsAffected == 0 {
		return ErrAdtySiteNotFound
	}
	if domain.ManagedBy == "platform" {
		return common.NewMessage("Platform domains are managed by the platform")
	}
	return removeAdtySiteDomainForActor(ctx, &domain, actorID, actorRole, denyAdminTarget)
}

// removeAdtySiteDomain 解绑域名；活跃域名先原子撤销服务并排入后台清理。
func removeAdtySiteDomain(ctx context.Context, domain *model.AdtySiteDomain) error {
	return removeAdtySiteDomainForActor(ctx, domain, 0, 0, false)
}

func removeAdtySiteDomainForActor(ctx context.Context, domain *model.AdtySiteDomain, actorID, actorRole int, denyAdminTarget bool) error {
	if domain == nil || domain.Id <= 0 {
		return ErrAdtySiteNotFound
	}
	unlock := adtyDomainLocks.Lock(domain.Id)
	defer unlock()

	var snapshot model.AdtySiteDomain
	var zone, hostnameID, leaseToken string
	var createAttempted, done bool

	// Tx1: Lock site & domain, validate actor permissions and removability, capture
	// cleanup snapshot, and acquire a short removal lease (or enqueue automation removal).
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if domain.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id", "status").Where("id = ?", domain.SiteId).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteNotFound
				}
				return err
			}
			if site.Status == model.AdtySiteStatusDeleting {
				return ErrAdtySiteStatus
			}
			if actorRole > 0 || denyAdminTarget {
				if err := checkAdtySiteTargetActorTx(tx, &site, actorID, actorRole, denyAdminTarget); err != nil {
					return err
				}
			}
		}
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, domain.Id, &current); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if current.SiteId != domain.SiteId || current.Hostname != domain.Hostname || current.OwnershipToken != domain.OwnershipToken {
			return ErrAdtySiteNotFound
		}
		if current.ManagedBy == "platform" {
			return common.NewMessage("Platform domains are managed by the platform")
		}
		if current.Status == model.AdtySiteDomainRemoved {
			done = true
			return nil
		}
		if current.DesiredState == "removed" {
			if current.AutomationState == "" {
				if err := tx.Model(&current).Updates(map[string]any{
					"automation_state": "queued",
					"generation":       gorm.Expr("generation + 1"),
					"next_run_at":      0,
				}).Error; err != nil {
					return err
				}
			}
			done = true
			return nil
		}
		if current.Status == model.AdtySiteDomainActive {
			if err := tx.Model(&current).Updates(map[string]any{
				"desired_state":    "removed",
				"automation_state": "queued",
				"generation":       gorm.Expr("generation + 1"),
				"next_run_at":      0,
			}).Error; err != nil {
				return err
			}
			done = true
			return nil
		}
		nowUnix := time.Now().Unix()
		if current.LeaseUntil > nowUnix && current.LeaseToken != "" {
			return common.NewMessage("Domain automation is in progress for this site; please try again shortly")
		}
		if current.AutomationState != "" {
			if err := tx.Model(&current).Updates(map[string]any{"desired_state": "removed", "automation_state": "queued", "generation": gorm.Expr("generation + 1"), "next_run_at": 0}).Error; err != nil {
				return err
			}
			done = true
			return nil
		}
		zone = adtyDomainEffectiveZone(&current, resellerSetting())
		hostnameID = current.CFHostnameId
		createAttempted = current.CFCreateStartedAt > 0
		if hostnameID == "" {
			var lookupErr error
			hostnameID, createAttempted, lookupErr = adtyLookupCloudResourceState(tx, zone, &current)
			if lookupErr != nil {
				return lookupErr
			}
		}
		token, tokErr := adtyNewDomainLeaseToken("remove")
		if tokErr != nil {
			return tokErr
		}
		leaseUntil := nowUnix + adtyDomainLifecycleLeaseTTL
		if err := tx.Model(&model.AdtySiteDomain{}).Where("id = ?", current.Id).Updates(map[string]any{
			"lease_token": token,
			"lease_until": leaseUntil,
		}).Error; err != nil {
			return err
		}
		current.LeaseToken = token
		current.LeaseUntil = leaseUntil
		leaseToken = token
		snapshot = current
		return nil
	})
	if err != nil {
		return err
	}
	if done {
		InvalidateAdtySiteCache()
		return nil
	}
	leaseCleared := false
	defer func() {
		if !leaseCleared {
			adtyReleaseDomainLease(snapshot.Id, leaseToken)
		}
	}()

	// External Cloudflare / Turnstile cleanup runs OUTSIDE any DB transaction (R4-16).
	if hostnameID == "" && createAttempted {
		// A remote create was attempted and may have succeeded before the database
		// transaction rolled back. Only our exact generation marker proves it is ours;
		// an unrecorded candidate fails closed so removal cannot orphan it in Cloudflare (R8-030 / R9-018).
		candidate, err := AdtyCloudflare.findCustomHostname(ctx, zone, snapshot.Hostname)
		if err != nil {
			return adtyCloudflareUserError(err)
		}
		if candidate != nil {
			if adtyMatchOrphanCustomHostname(candidate, &snapshot, createAttempted) {
				hostnameID = candidate.Id
			} else {
				return common.NewMessage("Unrecorded Cloudflare creation requires reconciliation before cleanup")
			}
		}
	}
	// Scan configured widgets too: a successful remote PUT may not have been
	// recorded before rollback. The domain lease remains held here.
	if hostnameID != "" || snapshot.TurnstileWidget != "" {
		if err := adtyTurnstileRemoveDomain(ctx, snapshot.TurnstileWidget, snapshot.Hostname); err != nil {
			return adtyCloudflareUserError(err)
		}
	}
	if hostnameID != "" {
		if err := AdtyCloudflare.deleteCustomHostname(ctx, zone, hostnameID); err != nil {
			return adtyCloudflareUserError(err)
		}
	}

	// Tx2: Re-lock site & domain, re-verify permissions and lease, and persist removed state.
	var updatedDomain model.AdtySiteDomain
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if snapshot.SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id", "status").Where("id = ?", snapshot.SiteId).First(&site).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtySiteNotFound
				}
				return err
			}
			if site.Status == model.AdtySiteStatusDeleting {
				return ErrAdtySiteStatus
			}
			if actorRole > 0 || denyAdminTarget {
				if err := checkAdtySiteTargetActorTx(tx, &site, actorID, actorRole, denyAdminTarget); err != nil {
					return err
				}
			}
		}
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, snapshot.Id, &current); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if current.SiteId != snapshot.SiteId || current.Hostname != snapshot.Hostname || current.OwnershipToken != snapshot.OwnershipToken {
			return ErrAdtySiteNotFound
		}
		if current.Status == model.AdtySiteDomainRemoved {
			updatedDomain = current
			return nil
		}
		if current.LeaseToken != leaseToken {
			return common.NewMessage("Domain automation is in progress for this site; please try again shortly")
		}
		res := adtyDomainSnapshotQuery(tx, &snapshot).Where("lease_token = ?", leaseToken).Updates(map[string]any{
			"status":               model.AdtySiteDomainRemoved,
			"cf_hostname_id":       "",
			"cf_create_started_at": 0,
			"turnstile_widget":     "",
			"edge_cert_status":     "",
			"edge_cert_error":      "",
			"edge_cert_not_after":  0,
			"lease_token":          "",
			"lease_until":          0,
			"generation":           gorm.Expr("generation + 1"),
			"last_checked_at":      time.Now().Unix(),
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return common.NewMessage("Domain automation is in progress for this site; please try again shortly")
		}
		if err := model.ClearAdtyDomainCloudResourcesTx(tx, snapshot.Id); err != nil {
			return err
		}
		if err := adtyInvalidateCustomEdgeCertTx(tx, snapshot.Id, snapshot.Hostname); err != nil {
			return err
		}
		updatedDomain = snapshot
		updatedDomain.Status, updatedDomain.CFHostnameId, updatedDomain.CFCreateStartedAt, updatedDomain.TurnstileWidget = model.AdtySiteDomainRemoved, "", 0, ""
		updatedDomain.EdgeCertStatus, updatedDomain.EdgeCertError, updatedDomain.EdgeCertNotAfter = "", "", 0
		updatedDomain.LeaseToken, updatedDomain.LeaseUntil = "", 0
		updatedDomain.Generation = current.Generation + 1
		return nil
	})
	if err == nil {
		leaseCleared = true
		*domain = updatedDomain
		InvalidateAdtySiteCache()
	}
	return err
}

func adtyDomainEffectiveZone(domain *model.AdtySiteDomain, cfg *adty_setting.ResellerSetting) string {
	if domain != nil {
		if z := strings.TrimSpace(domain.ProviderZone); z != "" {
			return z
		}
	}
	if cfg == nil {
		return ""
	}
	return strings.TrimSpace(cfg.CloudflareZoneId)
}

// adtyRemoveDomainsOfClosedSite 在关站后删掉这个站的所有域名（AdtyOnSiteClosed）。失败只记日志，
// 行保持原状，管理员可以在分站管理里再删。
func adtyRemoveDomainsOfClosedSite(site *model.AdtySite) {
	if err := adtyCloseDomainIntentsTx(model.DB, site.Id); err != nil {
		common.SysError(common.LogText("load domains of closed site %d failed: %s", site.Id, err.Error()))
	}
}

// adtyMarkCustomDomainFailed 把超时的域名标成 failed。Cloudflare 上还有主机名（含仅写进云资源流水或已发起创建的）时先删掉；删不掉或存在未记账远端资源就保持 pending，下次再试。
func adtyMarkCustomDomainFailed(ctx context.Context, zone string, domain *model.AdtySiteDomain, leaseToken string, updates map[string]any) error {
	hostnameID := domain.CFHostnameId
	createAttempted := domain.CFCreateStartedAt > 0
	if hostnameID == "" {
		var err error
		hostnameID, createAttempted, err = adtyLookupCloudResourceState(model.DB.WithContext(ctx), zone, domain)
		if err != nil {
			return err
		}
	}
	// External Cloudflare / Turnstile cleanup runs OUTSIDE any DB transaction (R4-16).
	if hostnameID == "" && createAttempted {
		candidate, err := AdtyCloudflare.findCustomHostname(ctx, zone, domain.Hostname)
		if err != nil {
			common.SysError(common.LogText("lookup timed out custom hostname for domain %d failed", domain.Id))
			updates["last_error"] = adtyDomainAutomationUserError(err).Error()
			_, updErr := adtyUpdateLeasedDomainSnapshot(ctx, domain, leaseToken, updates)
			return updErr
		}
		if candidate != nil {
			if adtyMatchOrphanCustomHostname(candidate, domain, createAttempted) {
				hostnameID = candidate.Id
			} else {
				updates["last_error"] = common.NewMessage("Unrecorded Cloudflare creation requires reconciliation before cleanup").Error()
				_, updErr := adtyUpdateLeasedDomainSnapshot(ctx, domain, leaseToken, updates)
				return updErr
			}
		}
	}
	clearedTurnstile := false
	if domain.TurnstileWidget != "" || (hostnameID != "" && resellerSetting().TurnstileConfigured()) {
		if err := adtyTurnstileRemoveDomain(ctx, domain.TurnstileWidget, domain.Hostname); err != nil {
			common.SysError(common.LogText("remove timed out turnstile domain %d failed", domain.Id))
			updates["last_error"] = adtyDomainAutomationUserError(err).Error()
			_, updErr := adtyUpdateLeasedDomainSnapshot(ctx, domain, leaseToken, updates)
			return updErr
		}
		updates["turnstile_widget"] = ""
		clearedTurnstile = true
	}
	clearedCFHostname := false
	if hostnameID != "" {
		if err := AdtyCloudflare.deleteCustomHostname(ctx, zone, hostnameID); err != nil {
			common.SysError(common.LogText("delete timed out custom hostname for domain %d failed", domain.Id))
			updates["last_error"] = adtyDomainAutomationUserError(err).Error()
			_, updErr := adtyUpdateLeasedDomainSnapshot(ctx, domain, leaseToken, updates)
			return updErr
		}
		updates["cf_hostname_id"] = ""
		clearedCFHostname = true
	}
	updates["cf_create_started_at"] = 0
	updates["status"] = model.AdtySiteDomainFailed
	// R7-15: Keep domain.CFHostnameId intact until adtyDomainSnapshotQuery matches
	// the persisted row; otherwise WHERE cf_hostname_id = '' updates 0 rows and
	// loops forever against Cloudflare API.
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, ok, err := adtyVerifyLeasedDomainTx(tx, domain, leaseToken); err != nil {
			return err
		} else if !ok {
			return errors.New("custom domain snapshot changed during timeout cleanup")
		}
		res := adtyDomainSnapshotQuery(tx, domain).Where("lease_token = ?", leaseToken).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errors.New("custom domain snapshot changed during timeout cleanup")
		}
		if err := model.ClearAdtyDomainCloudResourcesTx(tx, domain.Id); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	if clearedTurnstile {
		domain.TurnstileWidget = ""
	}
	if clearedCFHostname {
		domain.CFHostnameId = ""
	}
	domain.CFCreateStartedAt = 0
	domain.Status = model.AdtySiteDomainFailed
	return nil
}
