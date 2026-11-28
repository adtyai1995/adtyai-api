package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

func adtyReconcileDomain(ctx context.Context, row *model.AdtySiteDomain) (bool, error) {
	unlock := adtyDomainLocks.Lock(row.Id)
	defer unlock()

	changed := false
	var site model.AdtySite
	if err := model.DB.WithContext(ctx).Select("id", "status").First(&site, row.SiteId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if site.Status == model.AdtySiteStatusDeleting {
		return false, nil
	}
	cfg := resellerSetting()
	if row.ProviderZone == "" {
		row.ProviderZone = cfg.CloudflareZoneId
		if err := adtySaveDomainResource(row, map[string]any{"provider_zone": row.ProviderZone}); err != nil {
			return changed, err
		}
	}
	if row.ProviderZone != cfg.CloudflareZoneId {
		return changed, common.NewMessage("Stored Cloudflare zone differs; restore credentials or explicitly migrate this domain")
	}
	if row.DNSRoot != "" && row.DNSRoot != cfg.AliyunDomain {
		return changed, common.NewMessage("Stored DNS root differs; restore DNS configuration before continuing")
	}
	if row.DesiredState == "redirect_only" && row.TurnstileWidget != "" {
		prevWidget := row.TurnstileWidget
		if err := releaseRedirectWidget(ctx, row); err != nil {
			return changed, err
		}
		if row.TurnstileWidget != prevWidget {
			changed = true
		}
	}
	var records []AdtyDNSRecord
	if row.DNSRecords != "" {
		if err := common.Unmarshal([]byte(row.DNSRecords), &records); err != nil {
			return changed, common.NewMessage("Stored DNS resource list is invalid")
		}
	}
	if row.DesiredState == "removed" {
		hostnameID := row.CFHostnameId
		createAttempted := row.CFCreateStartedAt > 0
		if strings.HasPrefix(hostnameID, adtyCloudResourcePendingPrefix) {
			hostnameID = ""
			createAttempted = true
		}
		if hostnameID == "" {
			var lookupAttempted bool
			var err error
			hostnameID, lookupAttempted, err = adtyLookupCloudResourceState(model.DB, row.ProviderZone, row)
			if err != nil {
				return changed, err
			}
			createAttempted = createAttempted || lookupAttempted
		}
		if hostnameID == "" && createAttempted {
			candidate, err := AdtyCloudflare.findCustomHostname(ctx, row.ProviderZone, row.Hostname)
			if err != nil {
				return changed, err
			}
			if candidate != nil {
				return changed, common.NewMessage("Unrecorded Cloudflare creation requires reconciliation before cleanup")
			}
		}
		if hostnameID != "" {
			if err := AdtyCloudflare.deleteCustomHostname(ctx, row.ProviderZone, hostnameID); err != nil {
				return changed, err
			}
		}
		if hostnameID != "" || createAttempted || row.CFHostnameId != "" {
			if err := model.DB.Where("domain_id = ? AND generation = ? AND zone = ?", row.Id, adtyCustomHostnameGeneration(row), row.ProviderZone).Delete(&model.AdtyDomainCloudResource{}).Error; err != nil {
				return changed, err
			}
			if row.CFHostnameId != "" || row.CFCreateStartedAt > 0 {
				row.CFHostnameId = ""
				row.CFCreateStartedAt = 0
				if err := adtySaveDomainResource(row, map[string]any{"cf_hostname_id": "", "cf_create_started_at": 0}); err != nil {
					return changed, err
				}
			}
		}
		for len(records) > 0 {
			if records[0].ID == "" {
				found, err := AdtyAliDNS().Find(ctx, row.DNSRoot, records[0])
				if err != nil {
					return changed, err
				}
				if found != nil {
					records[0] = *found
				}
			}
			if records[0].ID != "" {
				if err := AdtyAliDNS().Delete(ctx, row.DNSRoot, records[0]); err != nil {
					return changed, err
				}
			}
			records = records[1:]
			encoded, _ := common.Marshal(records)
			if err := adtySaveDomainResource(row, map[string]any{"dns_records": string(encoded)}); err != nil {
				return changed, err
			}
		}
		var alreadyRemoved, needTurnstileRemove bool
		var widgetID, hostname string
		if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var current model.AdtySiteDomain
			if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
				return err
			}
			if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation || current.DesiredState != "removed" {
				return errAdtyDomainLeaseLost
			}
			if current.Status == model.AdtySiteDomainRemoved {
				alreadyRemoved = true
				return nil
			}
			needTurnstileRemove = current.TurnstileWidget != "" || (current.ManagedBy != "platform" && (hostnameID != "" || createAttempted || current.Status == model.AdtySiteDomainActive) && cfg.TurnstileConfigured())
			widgetID = current.TurnstileWidget
			hostname = current.Hostname
			return nil
		}); err != nil {
			return changed, err
		}
		if alreadyRemoved {
			return changed, nil
		}
		// External Turnstile removal runs OUTSIDE any DB transaction (R4-16).
		if needTurnstileRemove {
			if err := adtyTurnstileRemoveDomain(ctx, widgetID, hostname); err != nil {
				return changed, err
			}
		}
		removed := false
		if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var current model.AdtySiteDomain
			if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
				return err
			}
			if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation || current.DesiredState != "removed" {
				return errAdtyDomainLeaseLost
			}
			if current.Status == model.AdtySiteDomainRemoved {
				return nil
			}
			res := tx.Model(&model.AdtySiteDomain{}).
				Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
				Updates(map[string]any{
					"status":              model.AdtySiteDomainRemoved,
					"automation_state":    "removed",
					"turnstile_widget":    "",
					"edge_cert_status":    "",
					"edge_cert_error":     "",
					"edge_cert_not_after": 0,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errAdtyDomainLeaseLost
			}
			if err := adtyInvalidateCustomEdgeCertTx(tx, row.Id, current.Hostname); err != nil {
				return err
			}
			removed = true
			row.Status = model.AdtySiteDomainRemoved
			row.AutomationState = "removed"
			row.TurnstileWidget = ""
			row.EdgeCertStatus = ""
			row.EdgeCertError = ""
			row.EdgeCertNotAfter = 0
			return nil
		}); err != nil {
			return changed, err
		}
		if removed {
			changed = true
		}
		return changed, nil
	}
	// Persist each successful provider resource immediately, even if close changes
	// the desired state while the request is in flight. The next run cleans it.
	ensure := func(wanted AdtyDNSRecord) error {
		index := -1
		for i, existing := range records {
			if existing.Name == wanted.Name && existing.Type == "CNAME" && existing.Line == wanted.Line && existing.Value != wanted.Value && existing.ID != "" {
				updated, err := AdtyAliDNS().Update(ctx, row.DNSRoot, existing, wanted.Value)
				if err != nil {
					return err
				}
				records[i] = updated
				encoded, _ := common.Marshal(records)
				return adtySaveDomainResource(row, map[string]any{"dns_records": string(encoded)})
			}
			if existing.Name == wanted.Name && existing.Type == wanted.Type && existing.Line == wanted.Line && existing.Value == wanted.Value {
				if existing.ID != "" {
					found, err := AdtyAliDNS().Find(ctx, row.DNSRoot, wanted)
					if err != nil {
						return err
					}
					if found == nil || found.ID != existing.ID {
						return common.NewMessage("Managed DNS record is missing or changed; administrator reconciliation is required")
					}
					return nil
				}
				index = i
				break
			}
		}
		found, err := AdtyAliDNS().Find(ctx, row.DNSRoot, wanted)
		if err != nil {
			return err
		}
		if found != nil {
			if index < 0 {
				return common.NewMessage("A matching unmanaged DNS record exists; administrator reconciliation is required")
			}
			records[index] = *found
			encoded, _ := common.Marshal(records)
			return adtySaveDomainResource(row, map[string]any{"dns_records": string(encoded)})
		}
		if index < 0 {
			index = len(records)
			records = append(records, wanted)
			encoded, _ := common.Marshal(records)
			if err := adtySaveDomainResource(row, map[string]any{"dns_records": string(encoded)}); err != nil {
				return err
			}
		}
		created, err := AdtyAliDNS().Add(ctx, row.DNSRoot, wanted)
		if err != nil {
			return err
		}
		records[index] = created
		encoded, _ := common.Marshal(records)
		return adtySaveDomainResource(row, map[string]any{"dns_records": string(encoded)})
	}
	if row.ManagedBy == "platform" {
		prevDNSTarget, prevMainlandTarget := row.DNSTarget, row.MainlandTarget
		row.DNSTarget = strings.TrimSpace(cfg.CnameTarget)
		if row.Role == model.AdtySiteDomainRoleSite {
			row.MainlandTarget = strings.TrimSpace(cfg.DomainMainlandTarget)
		} else {
			row.MainlandTarget = ""
		}
		if err := adtySaveDomainResource(row, map[string]any{"mainland_target": row.MainlandTarget, "dns_target": row.DNSTarget}); err != nil {
			return changed, err
		}
		if row.DNSTarget != prevDNSTarget || row.MainlandTarget != prevMainlandTarget {
			changed = true
		}
		wanted := []AdtyDNSRecord{{Type: "CNAME", Name: row.Hostname, Value: row.DNSTarget, Line: "default"}}
		if row.Role == model.AdtySiteDomainRoleSite && row.MainlandTarget != "" {
			wanted = append(wanted, AdtyDNSRecord{Type: "CNAME", Name: row.Hostname, Value: row.MainlandTarget, Line: "internal"})
		}
		for _, record := range wanted {
			if err := ensure(record); err != nil {
				return changed, err
			}
		}
		for i := 0; i < len(records); {
			existing := records[i]
			if existing.Type != "CNAME" {
				i++
				continue
			}
			keep := false
			for _, w := range wanted {
				if existing.Name == w.Name && existing.Line == w.Line {
					keep = true
					break
				}
			}
			if keep {
				i++
				continue
			}
			if existing.ID == "" {
				found, err := AdtyAliDNS().Find(ctx, row.DNSRoot, existing)
				if err != nil {
					return changed, err
				}
				if found != nil {
					existing = *found
				}
			}
			if existing.ID != "" {
				if err := AdtyAliDNS().Delete(ctx, row.DNSRoot, existing); err != nil {
					return changed, err
				}
			}
			records = append(records[:i], records[i+1:]...)
			encoded, _ := common.Marshal(records)
			if err := adtySaveDomainResource(row, map[string]any{"dns_records": string(encoded)}); err != nil {
				return changed, err
			}
		}
	}
	prevCFHostnameID := row.CFHostnameId
	if strings.HasPrefix(row.CFHostnameId, adtyCloudResourcePendingPrefix) {
		row.CFHostnameId = ""
		if err := adtySaveDomainResource(row, map[string]any{"cf_hostname_id": ""}); err != nil {
			return changed, err
		}
	}
	if row.CFHostnameId == "" {
		hostnameID, _, err := adtyLookupCloudResourceState(model.DB, row.ProviderZone, row)
		if err != nil {
			return changed, err
		}
		if hostnameID != "" {
			row.CFHostnameId = hostnameID
			if err := adtySaveDomainResource(row, map[string]any{"cf_hostname_id": row.CFHostnameId}); err != nil {
				return changed, err
			}
			if row.CFHostnameId != prevCFHostnameID {
				changed = true
			}
		}
	}
	if row.CFHostnameId == "" {
		// Unknown existing resources need an explicit reconciliation, never deletion
		// based solely on the matching hostname.
		if row.ManagedBy != "platform" {
			matched, err := adtyVerifyCustomDomainOwnership(ctx, row, strings.TrimSpace(cfg.CnameTarget))
			if err != nil {
				return changed, err
			}
			if !matched {
				return changed, common.NewMessage("Domain CNAME is not pointing to the target yet")
			}
		}
		candidate, err := AdtyCloudflare.findCustomHostname(ctx, row.ProviderZone, row.Hostname)
		if err != nil {
			return changed, err
		}
		if candidate != nil {
			return changed, common.NewMessage("An unrecorded Cloudflare hostname exists; administrator reconciliation is required")
		}
		startedAt := time.Now().Unix()
		if err := adtySaveDomainResource(row, map[string]any{"cf_create_started_at": startedAt}); err != nil {
			return changed, err
		}
		row.CFCreateStartedAt = startedAt
		detail, err := AdtyCloudflare.createCustomHostname(ctx, row.ProviderZone, row)
		if err != nil {
			return changed, err
		}
		if detail.Id == "" {
			return changed, common.NewMessage("Cloudflare did not return a hostname ID")
		}
		row.CFHostnameId = detail.Id
		if err := adtySaveDomainResource(row, map[string]any{"cf_hostname_id": detail.Id}); err != nil {
			return changed, err
		}
		if row.CFHostnameId != prevCFHostnameID {
			changed = true
		}
	}
	detail, err := AdtyCloudflare.getCustomHostname(ctx, row.ProviderZone, row.CFHostnameId)
	if err != nil {
		return changed, err
	}
	if !strings.EqualFold(detail.Hostname, row.Hostname) {
		return changed, common.NewMessage("Cloudflare hostname identity mismatch")
	}
	verify := verifyRecordsForDomain(row, row.DNSTarget, detail)
	if row.ManagedBy == "platform" {
		var requested []adtyVerifyRecord
		if err := common.Unmarshal([]byte(verify), &requested); err != nil {
			return changed, err
		}
		for _, record := range requested {
			if record.Type == "TXT" {
				if err := ensure(AdtyDNSRecord{Type: "TXT", Name: record.Name, Value: record.Value, Line: "default"}); err != nil {
					return changed, err
				}
			}
		}
	}
	status, state := model.AdtySiteDomainPending, "validating"
	if detail.Status == "active" && detail.SSL.Status == "active" {
		status, state = model.AdtySiteDomainActive, "ready"
	}
	if row.DesiredState == "redirect_only" && status == model.AdtySiteDomainActive {
		state = "redirect_only"
	}
	if status == model.AdtySiteDomainActive &&
		row.ManagedBy != "platform" &&
		(row.Role == model.AdtySiteDomainRoleSite || row.Role == model.AdtySiteDomainRoleBaseURL) &&
		row.DesiredState == "serve" && row.TurnstileWidget == "" && cfg.TurnstileConfigured() {
		prevWidget := row.TurnstileWidget
		var widget, hostname string
		needAssign := false
		if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var current model.AdtySiteDomain
			if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
				return err
			}
			if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation {
				return errAdtyDomainLeaseLost
			}
			if current.Status == model.AdtySiteDomainRemoved ||
				current.ManagedBy == "platform" ||
				current.DesiredState != "serve" ||
				current.TurnstileWidget != "" {
				widget = current.TurnstileWidget
				return nil
			}
			needAssign = true
			hostname = current.Hostname
			return nil
		}); err != nil {
			return changed, err
		}
		// External Turnstile assignment runs OUTSIDE any DB transaction (R4-16).
		if needAssign {
			assigned, assignErr := adtyTurnstileAssign(ctx, hostname)
			if assignErr != nil {
				return changed, assignErr
			}
			if assigned != "" {
				compensateRemove := false
				txErr := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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
					if current.Status == model.AdtySiteDomainRemoved ||
						current.ManagedBy == "platform" ||
						current.DesiredState != "serve" {
						if current.Status == model.AdtySiteDomainRemoved || current.DesiredState == "removed" || current.DesiredState == "redirect_only" {
							compensateRemove = true
						}
						widget = current.TurnstileWidget
						return nil
					}
					if current.TurnstileWidget != "" {
						widget = current.TurnstileWidget
						return nil
					}
					res := tx.Model(&model.AdtySiteDomain{}).
						Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
						Update("turnstile_widget", assigned)
					if res.Error != nil {
						return res.Error
					}
					if res.RowsAffected != 1 {
						return errAdtyDomainLeaseLost
					}
					widget = assigned
					return nil
				})
				if compensateRemove {
					_ = adtyTurnstileRemoveDomain(ctx, assigned, hostname)
				}
				if txErr != nil {
					return changed, txErr
				}
			}
		}
		if widget != "" {
			row.TurnstileWidget = widget
		}
		if row.TurnstileWidget != prevWidget {
			changed = true
		}
	}
	// Keep an unverified serving host out of the route table, but require
	// consecutive probe failures before demoting an already-active domain so a
	// single transient network or edge error does not cause an instant 404.
	if status == model.AdtySiteDomainActive && row.DesiredState == "serve" {
		if err := adtyProbeDomainHTTPS(ctx, row); err != nil {
			nextStatus := model.AdtySiteDomainPending
			if row.Status == model.AdtySiteDomainActive && row.Attempts+1 < adtyActiveDomainProbeDemoteThreshold {
				nextStatus = model.AdtySiteDomainActive
			}
			probeUpdates := map[string]any{"status": nextStatus, "ssl_status": detail.SSL.Status, "verify_records": verify}
			if nextStatus != row.Status {
				changed = true
				if nextStatus == model.AdtySiteDomainPending {
					nowUnix := time.Now().Unix()
					probeUpdates["pending_since"] = nowUnix
					row.PendingSince = nowUnix
				}
			}
			result := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND generation = ? AND lease_token = ?", row.Id, row.Generation, row.LeaseToken).Updates(probeUpdates)
			if result.Error == nil && result.RowsAffected == 1 {
				row.Status = nextStatus
			}
			return changed, errors.Join(err, result.Error)
		}
	}
	updateFields := map[string]any{"status": status, "automation_state": state, "ssl_status": detail.SSL.Status, "verify_records": verify}
	if status == model.AdtySiteDomainActive {
		updateFields["verified_site_id"] = row.SiteId
		updateFields["require_ownership_txt"] = false
		updateFields["pending_since"] = int64(0)
	} else if status == model.AdtySiteDomainPending && row.Status != model.AdtySiteDomainPending {
		// Reset the 72-hour grace window whenever an active domain demotes back to pending
		// (e.g. during Cloudflare SSL renewal), preventing immediate destruction of domains >72h old.
		nowUnix := time.Now().Unix()
		updateFields["pending_since"] = nowUnix
		row.PendingSince = nowUnix
	}
	result := model.DB.Model(&model.AdtySiteDomain{}).Where("id = ? AND generation = ? AND lease_token = ?", row.Id, row.Generation, row.LeaseToken).Updates(updateFields)
	if result.Error != nil {
		return changed, result.Error
	}
	if result.RowsAffected != 1 {
		return changed, fmt.Errorf("Domain intent changed during reconciliation")
	}
	if status != row.Status || state != row.AutomationState {
		changed = true
	}
	row.Status = status
	row.AutomationState = state
	if status == model.AdtySiteDomainActive {
		row.VerifiedSiteId = row.SiteId
		row.RequireOwnershipTXT = false
		row.PendingSince = 0
	}
	if state == "redirect_only" {
		if changed {
			InvalidateAdtySiteCache()
		}
		return changed, adtyProbeDomainHTTPS(ctx, row)
	}
	return changed, nil
}

func adtyAliDNSUserError(err error) error {
	if err == nil {
		return nil
	}
	var msg *common.Message
	if errors.As(err, &msg) {
		return msg
	}
	common.SysError(common.LogText("aliyun dns request failed: %s", err.Error()))
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "invalidaccesskey") || strings.Contains(lower, "signaturedoesnotmatch") ||
		strings.Contains(lower, "forbidden") || strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "401") || strings.Contains(lower, "403") {
		return common.NewMessage("Aliyun DNS rejected the configured credentials")
	}
	return common.NewMessage("Aliyun DNS request failed. Check the DNS configuration and try again")
}

func adtyDomainAutomationUserError(err error) error {
	if err == nil {
		return nil
	}
	var msg *common.Message
	if errors.As(err, &msg) {
		return msg
	}
	var cfErr *AdtyCloudflareError
	if errors.As(err, &cfErr) {
		return adtyCloudflareUserError(err)
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "aliyun dns") || strings.Contains(lower, "alidns") {
		return adtyAliDNSUserError(err)
	}
	common.SysError(common.LogText("domain automation error: %s", err.Error()))
	return common.NewMessage("Domain automation failed. Please check the domain provider settings and try again")
}

func releaseRedirectWidget(ctx context.Context, row *model.AdtySiteDomain) error {
	cfg := resellerSetting()
	if cfg.CloudflareAccountId == "" {
		return common.NewMessage("Restore the Turnstile account to release the hostname")
	}
	var widgetID, hostname string
	needRemove := false
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
			return err
		}
		if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation {
			return errAdtyDomainLeaseLost
		}
		if current.DesiredState != "redirect_only" || current.TurnstileWidget == "" {
			return nil
		}
		widgetID = current.TurnstileWidget
		hostname = current.Hostname
		needRemove = true
		return nil
	}); err != nil {
		return err
	}
	if !needRemove {
		return nil
	}
	// External Turnstile removal runs OUTSIDE any DB transaction (R4-16).
	if err := adtyTurnstileRemoveDomain(ctx, widgetID, hostname); err != nil {
		return err
	}
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.AdtySiteDomain
		if err := adtyLockDomainRow(tx, row.Id, &current); err != nil {
			return err
		}
		if current.LeaseToken != row.LeaseToken || current.Generation != row.Generation {
			return errAdtyDomainLeaseLost
		}
		if current.DesiredState != "redirect_only" || current.TurnstileWidget == "" {
			return nil
		}
		res := tx.Model(&model.AdtySiteDomain{}).
			Where("id = ? AND lease_token = ? AND generation = ?", row.Id, row.LeaseToken, row.Generation).
			Update("turnstile_widget", "")
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errAdtyDomainLeaseLost
		}
		row.TurnstileWidget = ""
		return nil
	}); err != nil {
		return err
	}
	return nil
}

// CheckAdtyDomainProvider only reads provider configuration; it does not claim
// that reading configuration proves write privileges or public TLS readiness.
func CheckAdtyDomainProvider(ctx context.Context, provider string) error {
	cfg := adty_setting.GetResellerSetting()
	switch provider {
	case "aliyun":
		if err := AdtyAliDNS().Check(ctx, cfg.AliyunDomain); err != nil {
			return adtyAliDNSUserError(err)
		}
		return nil
	case "cloudflare":
		zoneID := strings.TrimSpace(cfg.CloudflareZoneId)
		if !adtyCloudflareZoneIDPattern.MatchString(zoneID) {
			return common.NewMessage("Invalid Cloudflare zone ID")
		}
		var fallback struct {
			Origin string `json:"origin"`
			Status string `json:"status"`
		}
		if err := AdtyCloudflare.do(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/custom_hostnames/fallback_origin", nil, &fallback); err != nil {
			return adtyCloudflareUserError(err)
		}
		if fallback.Origin != cfg.FallbackOrigin || fallback.Status != "active" {
			return common.NewMessage("Cloudflare fallback origin is not active or does not match configuration")
		}
		return nil
	default:
		return common.NewMessage("Unknown domain provider")
	}
}
