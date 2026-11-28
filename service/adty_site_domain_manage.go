package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const adtyActiveDomainProbeDemoteThreshold = 3

var adtyOwnerDomainCheckCooldown = 10 * time.Second

var (
	adtyCloudflareZoneIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	errAdtyDomainLeaseLost      = errors.New("domain automation lease lost")
)

var AdtyAliDNS = func() *AdtyAliDNSClient {
	cfg := resellerSetting()
	return &AdtyAliDNSClient{AccessKeyID: cfg.AliyunAccessKeyID, AccessKeySecret: cfg.AliyunAccessKeySecret}
}

func adtyAllocatePlatformDomainsTx(tx *gorm.DB, site *model.AdtySite) error {
	cfg := resellerSetting()
	if !cfg.DomainAutomationEnabled {
		return nil
	}
	if site.RootDomain != cfg.AliyunDomain {
		return common.NewMessage("Site root is outside the managed DNS domain")
	}
	for _, role := range []string{model.AdtySiteDomainRoleSite, model.AdtySiteDomainRoleBaseURL} {
		host := site.Subdomain + "." + site.RootDomain
		mainlandTarget := strings.TrimSpace(cfg.DomainMainlandTarget)
		if role == model.AdtySiteDomainRoleBaseURL {
			host = fmt.Sprintf("api-s%d.%s", site.Id, site.RootDomain)
			mainlandTarget = ""
		}
		row := model.AdtySiteDomain{SiteId: site.Id, Hostname: host, Role: role, ManagedBy: "platform", DesiredState: "serve", Status: model.AdtySiteDomainPending, AutomationState: "queued", Generation: 1, ProviderZone: cfg.CloudflareZoneId, DNSRoot: cfg.AliyunDomain, DNSTarget: strings.TrimSpace(cfg.CnameTarget), MainlandTarget: mainlandTarget, CreatedAt: time.Now().Unix()}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

func AdtyDomainCloseAction(row model.AdtySiteDomain) string {
	// R5-046: Only already-active website domains transition to redirect_only on close.
	// Never-activated (pending/failed) website domains and all base_url domains are removed.
	if row.Role == model.AdtySiteDomainRoleSite && row.Status == model.AdtySiteDomainActive && row.DesiredState != "removed" {
		return "redirect_only"
	}
	return "removed"
}

func adtyCloseDomainIntentsTx(tx *gorm.DB, siteID int) error {
	if err := tx.Model(&model.AdtySiteDomain{}).
		Where("site_id = ? AND role = ? AND status = ? AND desired_state NOT IN ?", siteID, model.AdtySiteDomainRoleSite, model.AdtySiteDomainActive, []string{"redirect_only", "removed"}).
		Updates(map[string]any{"desired_state": "redirect_only", "automation_state": "queued", "next_run_at": 0, "generation": gorm.Expr("generation + 1")}).Error; err != nil {
		return err
	}
	if err := tx.Model(&model.AdtySiteDomain{}).
		Where("site_id = ? AND status <> ? AND desired_state <> ? AND NOT (role = ? AND status = ?)", siteID, model.AdtySiteDomainRemoved, "removed", model.AdtySiteDomainRoleSite, model.AdtySiteDomainActive).
		Updates(map[string]any{"desired_state": "removed", "automation_state": "queued", "next_run_at": 0, "generation": gorm.Expr("generation + 1")}).Error; err != nil {
		return err
	}
	return nil
}

// RunAdtyDomainAutomationOnce reconciles durable intent. Leases serialize cloud
// operations across instances without holding database transactions over HTTP.
func RunAdtyDomainAutomationOnce(ctx context.Context, now time.Time) error {
	started := time.Now()
	var rows []model.AdtySiteDomain
	nonDeletingSites := model.DB.Model(&model.AdtySite{}).Select("id").Where("status <> ?", model.AdtySiteStatusDeleting)
	if err := model.DB.WithContext(ctx).
		Where("automation_state NOT IN ? AND status <> ? AND next_run_at <= ? AND lease_until <= ? AND site_id IN (?)",
			[]string{"", "failed", "removed"}, model.AdtySiteDomainRemoved, now.Unix(), now.Unix(), nonDeletingSites).
		Order("next_run_at, id").Limit(50).Find(&rows).Error; err != nil {
		return err
	}
	changed := false
	defer func() {
		if changed {
			InvalidateAdtySiteCache()
		}
	}()
	var failures []error
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		claimTime := now.Add(time.Since(started))
		row := &rows[i]
		nonce := make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		row.LeaseToken = hex.EncodeToString(nonce)
		claim := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND lease_until <= ? AND generation = ? AND next_run_at <= ? AND status <> ?", row.Id, claimTime.Unix(), row.Generation, claimTime.Unix(), model.AdtySiteDomainRemoved).Updates(map[string]any{"lease_token": row.LeaseToken, "lease_until": claimTime.Add(5 * time.Minute).Unix()})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		var fresh model.AdtySiteDomain
		if err := model.DB.WithContext(ctx).
			Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
			First(&fresh).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return err
		}
		row = &fresh
		runctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		rowChanged, err := adtyReconcileDomain(runctx, row)
		cancel()
		if rowChanged {
			changed = true
		}
		finished := now.Add(time.Since(started))
		pendingSince := row.PendingSince
		if pendingSince <= 0 {
			pendingSince = row.CreatedAt
		}
		if row.ManagedBy != "platform" && row.DesiredState == "serve" && row.Status == model.AdtySiteDomainPending &&
			pendingSince > 0 && finished.Sub(time.Unix(pendingSince, 0)) > adtyCustomDomainTimeout {
			failCtx, failCancel := context.WithTimeout(ctx, time.Minute)
			failChanged, failErr := adtyFailTimedOutAutomatedCustomDomain(failCtx, row, err, finished)
			failCancel()
			if failChanged {
				changed = true
			}
			if failErr == nil {
				continue
			}
			err = errors.Join(err, failErr)
		}
		updates := map[string]any{"lease_token": "", "lease_until": 0, "last_checked_at": finished.Unix(), "next_run_at": finished.Add(5 * time.Minute).Unix()}
		if err != nil {
			safeErr := adtyDomainAutomationUserError(err)
			updates["attempts"] = row.Attempts + 1
			updates["last_error"] = safeErr.Error()
			updates["automation_state"] = "retry"
			updates["next_run_at"] = finished.Add(time.Duration(min(3600, 30*(1<<min(row.Attempts, 7)))) * time.Second).Unix()
			failures = append(failures, fmt.Errorf("domain %d: %w", row.Id, err))
		} else {
			updates["attempts"] = 0
			updates["last_error"] = ""
		}
		// A close may have changed the intent during HTTP. Never overwrite its schedule.
		if err := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).Updates(updates).Error; err != nil {
			return err
		}
		if err := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND lease_token = ? AND generation <> ?", row.Id, row.LeaseToken, row.Generation).Updates(map[string]any{"lease_token": "", "lease_until": 0, "next_run_at": 0}).Error; err != nil {
			return err
		}
	}
	backfillChanged, err := adtyBackfillActiveCustomBaseURLTurnstile(ctx, now.Add(time.Since(started)))
	if backfillChanged {
		changed = true
	}
	if err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// CheckAdtySiteDomainNow runs a single immediate DNS/Cloudflare verification check
// (and opportunistic or explicit Mainland China edge certificate check) for an
// owner's custom domain, bypassing retry backoff while preserving ownership checks,
// active-site checks, per-domain cooldown, and lease isolation.
func CheckAdtySiteDomainNow(ctx context.Context, ownerUserID int, domainID int) (*model.AdtySiteDomain, error) {
	return CheckAdtySiteDomainNowWithMode(ctx, ownerUserID, domainID, "")
}

// CheckAdtySiteDomainNowWithMode runs an immediate verification check for an owner's
// custom domain with an optional explicit mode:
//   - "dns": check DNS/Cloudflare verification only
//   - "edge_cert": check Mainland China ACME CNAME and issue edge certificate only
//     (supported for both pending and active custom website domains)
//   - "": legacy default (DNS check + opportunistic edge cert on pending; edge cert on active)
func CheckAdtySiteDomainNowWithMode(ctx context.Context, ownerUserID int, domainID int, mode string) (*model.AdtySiteDomain, error) {
	if domainID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "" && mode != "dns" && mode != "edge_cert" {
		return nil, common.NewMessage("Invalid parameters")
	}
	site, err := AdtyOwnerSite(ownerUserID)
	if errors.Is(err, ErrAdtySiteNotOwner) {
		return nil, ErrAdtySiteNotFound
	}
	if err != nil {
		return nil, err
	}
	if site.Status != model.AdtySiteStatusActive {
		return nil, ErrAdtySiteStatus
	}
	reloadDomain := func(id int) (*model.AdtySiteDomain, error) {
		dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dbCancel()
		var updated model.AdtySiteDomain
		if err := model.DB.WithContext(dbCtx).Where("id = ? AND site_id = ?", id, site.Id).First(&updated).Error; err != nil {
			return nil, err
		}
		return &updated, nil
	}
	var row model.AdtySiteDomain
	if err := model.DB.WithContext(ctx).
		Where("id = ? AND site_id = ?", domainID, site.Id).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, common.NewMessage("Domain not found")
		}
		return nil, err
	}
	if row.ManagedBy == "platform" {
		return nil, common.NewMessage("Platform domains are managed by the platform")
	}
	if row.Status == model.AdtySiteDomainRemoved || row.DesiredState == "removed" {
		return nil, common.NewMessage("Domain not found")
	}
	isSiteRole := adtyNormalizeDomainRole(row.Role) == model.AdtySiteDomainRoleSite
	if mode == "edge_cert" {
		if row.Status != model.AdtySiteDomainPending && row.Status != model.AdtySiteDomainActive {
			return nil, common.NewMessage("This domain failed verification. Delete it and add it again.")
		}
		cfg := resellerSetting()
		if !isSiteRole || !cfg.EdgeMainlandEnabled {
			return &row, nil
		}
		now := time.Now()
		hasEdgeCheckHistory := row.LastCheckedAt > 0 &&
			(row.LastCheckedAt > row.CreatedAt || strings.TrimSpace(row.EdgeCertStatus) != "" || strings.TrimSpace(row.EdgeCertError) != "")
		if hasEdgeCheckHistory && adtyOwnerDomainCheckCooldown > 0 {
			cooldownSec := int64(adtyOwnerDomainCheckCooldown / time.Second)
			elapsed := now.Unix() - row.LastCheckedAt
			if elapsed >= 0 && elapsed < cooldownSec {
				return nil, common.NewMessage("Please wait {{seconds}} seconds before checking DNS again", map[string]any{"seconds": cooldownSec - elapsed})
			}
		}
		runctx, cancel := context.WithTimeout(ctx, 50*time.Second)
		edgeErr := CheckAdtyCustomEdgeCertNow(runctx, &row, false)
		cancel()
		if edgeErr != nil {
			return nil, edgeErr
		}
		return reloadDomain(row.Id)
	}
	if row.Status == model.AdtySiteDomainActive {
		if mode == "dns" {
			return &row, nil
		}
		cfg := resellerSetting()
		if isSiteRole && cfg.EdgeMainlandEnabled && row.EdgeCertStatus != model.AdtyEdgeCertStatusReady {
			now := time.Now()
			if adtyOwnerDomainCheckCooldown > 0 && row.LastCheckedAt > 0 {
				cooldownSec := int64(adtyOwnerDomainCheckCooldown / time.Second)
				elapsed := now.Unix() - row.LastCheckedAt
				if elapsed >= 0 && elapsed < cooldownSec {
					return nil, common.NewMessage("Please wait {{seconds}} seconds before checking DNS again", map[string]any{"seconds": cooldownSec - elapsed})
				}
			}
			runctx, cancel := context.WithTimeout(ctx, 50*time.Second)
			edgeErr := CheckAdtyCustomEdgeCertNow(runctx, &row, false)
			cancel()
			if edgeErr != nil {
				return nil, edgeErr
			}
			return reloadDomain(row.Id)
		}
		return &row, nil
	}
	if row.Status != model.AdtySiteDomainPending {
		return nil, common.NewMessage("This domain failed verification. Delete it and add it again.")
	}
	now := time.Now()
	if row.LeaseUntil > now.Unix() {
		return nil, common.NewMessage("A DNS check is already in progress for this domain. Please try again in a few seconds.")
	}
	hasBeenChecked := row.LastCheckedAt > 0 &&
		(row.LastCheckedAt > row.CreatedAt || row.Attempts > 0 || strings.TrimSpace(row.LastError) != "" || strings.TrimSpace(row.CFHostnameId) != "")
	if hasBeenChecked && adtyOwnerDomainCheckCooldown > 0 {
		cooldownSec := int64(adtyOwnerDomainCheckCooldown / time.Second)
		elapsed := now.Unix() - row.LastCheckedAt
		if elapsed >= 0 && elapsed < cooldownSec {
			return nil, common.NewMessage("Please wait {{seconds}} seconds before checking DNS again", map[string]any{"seconds": cooldownSec - elapsed})
		}
	}

	if strings.TrimSpace(row.AutomationState) == "" {
		if !resellerSetting().CloudflareConfigured() {
			return nil, common.NewMessage("Custom domain service is not configured")
		}
		runctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		changed, checkErr := adtyCheckDomainSnapshot(runctx, &row, now)
		cancel()
		if changed {
			InvalidateAdtySiteCache()
		}
		if checkErr != nil {
			return nil, adtyDomainAutomationUserError(checkErr)
		}
		updated, err := reloadDomain(row.Id)
		if err != nil {
			return nil, err
		}
		if mode == "" && adtyNormalizeDomainRole(updated.Role) == model.AdtySiteDomainRoleSite && resellerSetting().EdgeMainlandEnabled && updated.EdgeCertStatus != model.AdtyEdgeCertStatusReady {
			edgeCtx, edgeCancel := context.WithTimeout(ctx, 45*time.Second)
			_ = CheckAdtyCustomEdgeCertNow(edgeCtx, updated, true)
			edgeCancel()
			return reloadDomain(row.Id)
		}
		return updated, nil
	}

	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	leaseToken := hex.EncodeToString(nonce)
	claim := model.DB.WithContext(ctx).Model(&model.AdtySiteDomain{}).
		Where("id = ? AND site_id = ? AND lease_until <= ? AND generation = ? AND status = ?",
			row.Id, site.Id, now.Unix(), row.Generation, model.AdtySiteDomainPending).
		Updates(map[string]any{
			"lease_token": leaseToken,
			"lease_until": now.Add(2 * time.Minute).Unix(),
			"next_run_at": 0,
		})
	if claim.Error != nil {
		return nil, claim.Error
	}
	if claim.RowsAffected == 0 {
		return nil, common.NewMessage("A DNS check is already in progress for this domain. Please try again in a few seconds.")
	}
	var fresh model.AdtySiteDomain
	if err := model.DB.WithContext(ctx).
		Where("id = ? AND lease_token = ? AND generation = ?", row.Id, leaseToken, row.Generation).
		First(&fresh).Error; err != nil {
		return nil, err
	}

	runctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	rowChanged, recErr := adtyReconcileDomain(runctx, &fresh)
	cancel()

	finished := time.Now()
	pendingSince := fresh.PendingSince
	if pendingSince <= 0 {
		pendingSince = fresh.CreatedAt
	}
	if fresh.DesiredState == "serve" && fresh.Status == model.AdtySiteDomainPending &&
		pendingSince > 0 && finished.Sub(time.Unix(pendingSince, 0)) > adtyCustomDomainTimeout {
		failCtx, failCancel := context.WithTimeout(context.Background(), 30*time.Second)
		failChanged, failErr := adtyFailTimedOutAutomatedCustomDomain(failCtx, &fresh, recErr, finished)
		failCancel()
		if rowChanged || failChanged {
			InvalidateAdtySiteCache()
		}
		if failErr == nil {
			return reloadDomain(fresh.Id)
		}
		recErr = errors.Join(recErr, failErr)
	}
	updates := map[string]any{
		"lease_token":     "",
		"lease_until":     0,
		"last_checked_at": finished.Unix(),
		"next_run_at":     finished.Add(5 * time.Minute).Unix(),
	}
	if recErr != nil {
		safeErr := adtyDomainAutomationUserError(recErr)
		updates["attempts"] = fresh.Attempts + 1
		updates["last_error"] = safeErr.Error()
		updates["automation_state"] = "retry"
		updates["next_run_at"] = finished.Add(time.Duration(min(3600, 30*(1<<min(fresh.Attempts, 7)))) * time.Second).Unix()
	} else {
		updates["attempts"] = 0
		updates["last_error"] = ""
	}
	if err := model.DB.Model(&model.AdtySiteDomain{}).
		Where("id = ? AND lease_token = ? AND generation = ?", fresh.Id, fresh.LeaseToken, fresh.Generation).
		Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := model.DB.Model(&model.AdtySiteDomain{}).
		Where("id = ? AND lease_token = ? AND generation <> ?", fresh.Id, fresh.LeaseToken, fresh.Generation).
		Updates(map[string]any{"lease_token": "", "lease_until": 0, "next_run_at": 0}).Error; err != nil {
		return nil, err
	}
	if rowChanged {
		InvalidateAdtySiteCache()
	}
	updated, err := reloadDomain(fresh.Id)
	if err != nil {
		return nil, err
	}
	if mode == "" && adtyNormalizeDomainRole(updated.Role) == model.AdtySiteDomainRoleSite && resellerSetting().EdgeMainlandEnabled && updated.EdgeCertStatus != model.AdtyEdgeCertStatusReady {
		edgeCtx, edgeCancel := context.WithTimeout(ctx, 45*time.Second)
		_ = CheckAdtyCustomEdgeCertNow(edgeCtx, updated, true)
		edgeCancel()
		return reloadDomain(fresh.Id)
	}
	return updated, nil
}

// adtyFailTimedOutAutomatedCustomDomain enforces the 72-hour custom-domain timeout
// on domain-automation paths (R1-040): deletes any provisioned Cloudflare hostname
// and Turnstile assignment, invalidates custom edge certs, and transitions the row
// to status=failed / automation_state=failed while holding the active lease.
func adtyFailTimedOutAutomatedCustomDomain(ctx context.Context, row *model.AdtySiteDomain, cause error, now time.Time) (bool, error) {
	if row == nil || row.Id <= 0 {
		return false, nil
	}
	cfg := resellerSetting()
	zone := adtyDomainEffectiveZone(row, cfg)
	hostnameID := row.CFHostnameId
	createAttempted := row.CFCreateStartedAt > 0
	if strings.HasPrefix(hostnameID, adtyCloudResourcePendingPrefix) {
		hostnameID = ""
		createAttempted = true
	}
	if hostnameID == "" {
		foundID, lookupAttempted, err := adtyLookupCloudResourceState(model.DB, zone, row)
		if err != nil {
			return false, err
		}
		hostnameID = foundID
		createAttempted = createAttempted || lookupAttempted
	}
	if hostnameID != "" {
		if err := AdtyCloudflare.deleteCustomHostname(ctx, zone, hostnameID); err != nil {
			return false, err
		}
	}
	if row.TurnstileWidget != "" {
		if err := adtyTurnstileRemoveDomain(ctx, row.TurnstileWidget, row.Hostname); err != nil {
			return false, err
		}
	}
	lastErr := strings.TrimSpace(row.LastError)
	if cause != nil {
		lastErr = adtyDomainAutomationUserError(cause).Error()
	}
	if lastErr == "" {
		lastErr = common.NewMessage("Custom domain verification timed out").Error()
	}
	changed := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
			return err
		}
		if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation {
			return errAdtyDomainLeaseLost
		}
		if current.Status != model.AdtySiteDomainPending || current.DesiredState != "serve" {
			return nil
		}
		updates := map[string]any{
			"status":               model.AdtySiteDomainFailed,
			"automation_state":     "failed",
			"cf_hostname_id":       "",
			"cf_create_started_at": 0,
			"turnstile_widget":     "",
			"last_error":           lastErr,
			"last_checked_at":      now.Unix(),
			"lease_token":          "",
			"lease_until":          0,
			"next_run_at":          0,
			"edge_cert_status":     "",
			"edge_cert_error":      "",
			"edge_cert_not_after":  0,
		}
		res := tx.Model(&model.AdtySiteDomain{}).
			Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errAdtyDomainLeaseLost
		}
		if hostnameID != "" || createAttempted || current.CFHostnameId != "" {
			hasCloudResTable, err := model.AdtyTableExists(tx, &model.AdtyDomainCloudResource{})
			if err != nil {
				return err
			}
			if hasCloudResTable {
				if err := tx.Where("domain_id = ?", row.Id).Delete(&model.AdtyDomainCloudResource{}).Error; err != nil {
					return err
				}
			}
		}
		if err := adtyInvalidateCustomEdgeCertTx(tx, row.Id, current.Hostname); err != nil {
			return err
		}
		changed = true
		row.Status = model.AdtySiteDomainFailed
		row.AutomationState = "failed"
		row.CFHostnameId = ""
		row.CFCreateStartedAt = 0
		row.TurnstileWidget = ""
		row.LastError = lastErr
		return nil
	})
	return changed, err
}

func adtyBackfillActiveCustomBaseURLTurnstile(ctx context.Context, now time.Time) (bool, error) {
	if !resellerSetting().TurnstileConfigured() {
		return false, nil
	}
	started := time.Now()
	var rows []model.AdtySiteDomain
	nonDeletingSites := model.DB.Model(&model.AdtySite{}).Select("id").Where("status <> ?", model.AdtySiteStatusDeleting)
	if err := model.DB.WithContext(ctx).
		Where("status = ? AND role = ? AND managed_by <> ? AND turnstile_widget = ? AND desired_state IN ? AND lease_until <= ? AND site_id IN (?)",
			model.AdtySiteDomainActive, model.AdtySiteDomainRoleBaseURL, "platform", "", []string{"", "serve"}, now.Unix(), nonDeletingSites).
		Order("id ASC").Limit(50).Find(&rows).Error; err != nil {
		return false, err
	}
	changed := false
	var failures []error
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return changed, errors.Join(append(failures, err)...)
		}
		claimTime := now.Add(time.Since(started))
		row := &rows[i]
		nonce := make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			return changed, err
		}
		row.LeaseToken = hex.EncodeToString(nonce)
		claim := model.DB.Model(&model.AdtySiteDomain{}).
			Where("id = ? AND lease_until <= ? AND generation = ? AND status = ? AND turnstile_widget = ?",
				row.Id, claimTime.Unix(), row.Generation, model.AdtySiteDomainActive, "").
			Updates(map[string]any{"lease_token": row.LeaseToken, "lease_until": claimTime.Add(2 * time.Minute).Unix()})
		if claim.Error != nil {
			return changed, claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		runctx, cancel := context.WithTimeout(ctx, time.Minute)
		widget, err := adtyBackfillOneBaseURLTurnstile(runctx, row)
		cancel()
		updates := map[string]any{"lease_token": "", "lease_until": 0}
		if err != nil {
			updates["last_error"] = adtyCloudflareUserError(err).Error()
			failures = append(failures, fmt.Errorf("domain %d turnstile backfill: %w", row.Id, err))
		} else if widget != "" {
			updates["last_error"] = ""
			changed = true
		}
		if err := model.DB.Model(&model.AdtySiteDomain{}).
			Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
			Updates(updates).Error; err != nil {
			return changed, err
		}
		genChangedUpdates := map[string]any{"lease_token": "", "lease_until": 0, "next_run_at": 0}
		if err := model.DB.Model(&model.AdtySiteDomain{}).
			Where("id = ? AND lease_token = ? AND generation <> ?", row.Id, row.LeaseToken, row.Generation).
			Updates(genChangedUpdates).Error; err != nil {
			return changed, err
		}
	}
	return changed, errors.Join(failures...)
}

func adtyBackfillOneBaseURLTurnstile(ctx context.Context, row *model.AdtySiteDomain) (string, error) {
	unlock := adtyDomainLocks.Lock(row.Id)
	defer unlock()

	// Tx1: Verify lease, eligibility, and site state without holding locks over HTTP.
	var hostname string
	eligible := false
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
			return err
		}
		if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation {
			return errAdtyDomainLeaseLost
		}
		if current.Status != model.AdtySiteDomainActive ||
			current.Role != model.AdtySiteDomainRoleBaseURL ||
			current.ManagedBy == "platform" ||
			current.TurnstileWidget != "" ||
			(current.DesiredState != "" && current.DesiredState != "serve") {
			return nil
		}
		var site model.AdtySite
		if err := tx.Select("id", "status").First(&site, current.SiteId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if site.Status == model.AdtySiteStatusDeleting {
			return nil
		}
		hostname = current.Hostname
		eligible = true
		return nil
	}); err != nil {
		return "", err
	}
	if !eligible {
		return "", nil
	}

	// External Turnstile API call runs OUTSIDE any DB transaction (R4-16).
	widget, err := adtyTurnstileAssign(ctx, hostname)
	if err != nil || widget == "" {
		return "", err
	}

	// Tx2: Re-verify lease, generation, eligibility, and persist turnstile_widget.
	compensateRemove := false
	savedWidget := ""
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
			return err
		}
		if current.LeaseToken != row.LeaseToken {
			return errAdtyDomainLeaseLost
		}
		if current.Generation != row.Generation {
			if current.Status == model.AdtySiteDomainRemoved || current.DesiredState == "removed" || current.DesiredState == "redirect_only" {
				compensateRemove = true
			}
			return errAdtyDomainLeaseLost
		}
		if current.Status != model.AdtySiteDomainActive ||
			current.Role != model.AdtySiteDomainRoleBaseURL ||
			current.ManagedBy == "platform" ||
			(current.DesiredState != "" && current.DesiredState != "serve") {
			if current.Status == model.AdtySiteDomainRemoved || current.DesiredState == "removed" || current.DesiredState == "redirect_only" {
				compensateRemove = true
			}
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
		if current.TurnstileWidget != "" {
			savedWidget = current.TurnstileWidget
			return nil
		}
		res := tx.Model(&model.AdtySiteDomain{}).
			Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
			Update("turnstile_widget", widget)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errAdtyDomainLeaseLost
		}
		savedWidget = widget
		return nil
	})
	if compensateRemove {
		_ = adtyTurnstileRemoveDomain(ctx, widget, hostname)
	}
	if err != nil {
		return "", err
	}
	if savedWidget != "" {
		row.TurnstileWidget = savedWidget
	}
	return savedWidget, nil
}

func adtySaveDomainResource(row *model.AdtySiteDomain, values map[string]any) error {
	result := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND lease_token = ?", row.Id, row.LeaseToken).Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("Domain worker lease was lost")
	}
	return nil
}
