package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func adtyNewOwnershipToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func adtyOwnershipTXTName(host string) string {
	return "_cf-custom-hostname." + host
}

func adtyOwnershipRecordsForMode(host, token, cnameTarget string, requireTXT bool) string {
	var records []adtyVerifyRecord
	if requireTXT && token != "" {
		records = append(records, adtyVerifyRecord{Type: "TXT", Name: adtyOwnershipTXTName(host), Value: token})
	}
	records = append(records, adtyVerifyRecord{Type: "CNAME", Name: host, Value: cnameTarget})
	data, _ := common.Marshal(records)
	return string(data)
}

func adtyDomainRequiresOwnershipTXT(domain *model.AdtySiteDomain) bool {
	if domain == nil {
		return false
	}
	if domain.RequireOwnershipTXT {
		return true
	}
	if strings.TrimSpace(domain.OwnershipToken) == "" || strings.TrimSpace(domain.VerifyRecords) == "" {
		return false
	}
	var records []adtyVerifyRecord
	if err := common.Unmarshal([]byte(domain.VerifyRecords), &records); err != nil {
		return false
	}
	txtName := adtyOwnershipTXTName(domain.Hostname)
	token := strings.TrimSpace(domain.OwnershipToken)
	for _, r := range records {
		if strings.EqualFold(strings.TrimSpace(r.Type), "TXT") &&
			strings.EqualFold(strings.TrimSpace(r.Name), txtName) &&
			strings.TrimSpace(r.Value) == token {
			return true
		}
	}
	return false
}

func adtyOwnershipCNAMEMatches(ctx context.Context, host, cnameTarget string) (bool, error) {
	expected := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cnameTarget)), ".")
	cleanHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if expected == "" || cleanHost == "" {
		return false, nil
	}
	target, err := adtyLookupOwnershipCNAME(ctx, cleanHost)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return false, nil
		}
		return false, err
	}
	actual := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target)), ".")
	if actual == "" || actual == cleanHost {
		return false, nil
	}
	if actual == expected {
		return true, nil
	}
	if expectedTarget, expErr := adtyLookupOwnershipCNAME(ctx, expected); expErr == nil {
		expectedCanon := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(expectedTarget)), ".")
		if expectedCanon != "" && expectedCanon != expected && actual == expectedCanon {
			return true, nil
		}
	}
	return false, nil
}

func adtyVerifyCustomDomainOwnership(ctx context.Context, domain *model.AdtySiteDomain, cnameTarget string) (bool, error) {
	if domain == nil || strings.TrimSpace(domain.OwnershipToken) == "" {
		return false, common.NewMessage("Domain ownership verification is required")
	}
	if adtyDomainRequiresOwnershipTXT(domain) {
		matched, err := adtyOwnershipTXTMatches(ctx, domain.Hostname, domain.OwnershipToken)
		if err != nil {
			return false, common.NewMessage("Domain ownership lookup failed")
		}
		if !matched {
			return false, common.NewMessage("Domain ownership TXT is not verified")
		}
		return true, nil
	}
	cnameMatched, cnameErr := adtyOwnershipCNAMEMatches(ctx, domain.Hostname, cnameTarget)
	if cnameMatched {
		return true, nil
	}
	// Accept matching TXT as an optional zero-downtime pre-validation fallback.
	if txtMatched, err := adtyOwnershipTXTMatches(ctx, domain.Hostname, domain.OwnershipToken); err == nil && txtMatched {
		return true, nil
	}
	if cnameErr != nil {
		return false, common.NewMessage("Domain CNAME lookup failed")
	}
	return false, common.NewMessage("Domain CNAME is not pointing to the target yet")
}

func adtyOwnershipTXTMatches(ctx context.Context, host, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	values, err := adtyLookupOwnershipTXT(ctx, adtyOwnershipTXTName(host))
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return false, nil
		}
		return false, err
	}
	for _, value := range values {
		if strings.TrimSpace(value) == token {
			return true, nil
		}
	}
	return false, nil
}

// adtyDomainSnapshotQuery 构造按当前域名快照精确匹配的条件，避免覆盖并发变更后的行。
func adtyDomainSnapshotQuery(tx *gorm.DB, domain *model.AdtySiteDomain) *gorm.DB {
	return tx.Model(&model.AdtySiteDomain{}).Where(
		"id = ? AND site_id = ? AND hostname = ? AND status = ? AND ownership_token = ? AND cf_hostname_id = ?",
		domain.Id, domain.SiteId, domain.Hostname, domain.Status, domain.OwnershipToken, domain.CFHostnameId)
}

// The write acquires a database row lock on PostgreSQL/MySQL and a writer lock
// on SQLite before reading. Callers keep transactions short (validation/lease
// acquisition and final state persistence only) and NEVER hold a DB transaction
// or row lock across external network I/O, DNS lookups, HTTPS probes, or sleeps (R4-16).
func adtyLockDomainRow(tx *gorm.DB, id int, current *model.AdtySiteDomain) error {
	if err := tx.Model(&model.AdtySiteDomain{}).Where("id = ?", id).UpdateColumn("id", gorm.Expr("id")).Error; err != nil {
		return err
	}
	return model.AdtyLockForUpdate(tx).First(current, id).Error
}

type adtyKeyedLockEntry struct {
	mu   sync.Mutex
	refs int
}

// AdtyKeyedLocker provides reference-counted per-key mutual exclusion without
// leaking map entries once all waiters for a key finish.
type AdtyKeyedLocker[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*adtyKeyedLockEntry
}

// NewAdtyKeyedLocker constructs a new generic keyed locker.
func NewAdtyKeyedLocker[K comparable]() *AdtyKeyedLocker[K] {
	return &AdtyKeyedLocker[K]{entries: map[K]*adtyKeyedLockEntry{}}
}

func newAdtyKeyedLocker[K comparable]() *AdtyKeyedLocker[K] {
	return NewAdtyKeyedLocker[K]()
}

func (l *AdtyKeyedLocker[K]) Has(key K) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.entries[key]
	return ok
}

func (l *AdtyKeyedLocker[K]) Lock(key K) func() {
	l.mu.Lock()
	entry, ok := l.entries[key]
	if !ok {
		entry = &adtyKeyedLockEntry{}
		l.entries[key] = entry
	}
	entry.refs++
	l.mu.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			l.mu.Lock()
			entry.refs--
			if entry.refs == 0 && l.entries[key] == entry {
				delete(l.entries, key)
			}
			l.mu.Unlock()
		})
	}
}

// Canonical in-process lock order: adtyDomainLocks -> adtyTurnstileAccountLocks.
// Short DB transactions are leaf operations and must never wrap external I/O.
var adtyDomainLocks = newAdtyKeyedLocker[int]()

const adtyDomainLifecycleLeaseTTL int64 = 180

func adtyNewDomainLeaseToken(prefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + ":" + hex.EncodeToString(buf), nil
}

func adtyReleaseDomainLease(domainID int, leaseToken string) {
	if domainID <= 0 || leaseToken == "" || model.DB == nil {
		return
	}
	releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = model.DB.WithContext(releaseCtx).Model(&model.AdtySiteDomain{}).
		Where("id = ? AND lease_token = ?", domainID, leaseToken).
		Updates(map[string]any{"lease_token": "", "lease_until": 0}).Error
}

func adtyAcquireDomainLifecycleLease(ctx context.Context, snapshot *model.AdtySiteDomain, prefix string, nowUnix int64, allowedStatuses ...string) (current model.AdtySiteDomain, leaseToken string, acquired bool, err error) {
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := adtyLockDomainRow(tx, snapshot.Id, &current); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if current.SiteId != snapshot.SiteId || current.Hostname != snapshot.Hostname || current.OwnershipToken != snapshot.OwnershipToken || current.DesiredState == "removed" || current.AutomationState != "" {
			return nil
		}
		if current.LeaseUntil > nowUnix && current.LeaseToken != "" {
			return nil
		}
		if len(allowedStatuses) > 0 {
			matchedStatus := false
			for _, st := range allowedStatuses {
				if current.Status == st {
					matchedStatus = true
					break
				}
			}
			if !matchedStatus {
				return nil
			}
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
		token, tokErr := adtyNewDomainLeaseToken(prefix)
		if tokErr != nil {
			return tokErr
		}
		leaseUntil := max(time.Now().Unix(), nowUnix) + adtyDomainLifecycleLeaseTTL
		if err := tx.Model(&model.AdtySiteDomain{}).Where("id = ?", current.Id).Updates(map[string]any{
			"lease_token": token,
			"lease_until": leaseUntil,
		}).Error; err != nil {
			return err
		}
		current.LeaseToken = token
		current.LeaseUntil = leaseUntil
		leaseToken = token
		acquired = true
		return nil
	})
	return current, leaseToken, acquired, err
}

func adtyVerifyLeasedDomainTx(tx *gorm.DB, snapshot *model.AdtySiteDomain, leaseToken string) (*model.AdtySiteDomain, bool, error) {
	var current model.AdtySiteDomain
	if err := adtyLockDomainRow(tx, snapshot.Id, &current); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if current.SiteId != snapshot.SiteId || current.Hostname != snapshot.Hostname || current.OwnershipToken != snapshot.OwnershipToken ||
		current.Status != snapshot.Status || current.CFHostnameId != snapshot.CFHostnameId ||
		current.DesiredState == "removed" || current.AutomationState != "" || current.LeaseToken != leaseToken {
		return nil, false, nil
	}
	var site model.AdtySite
	if err := tx.Select("id", "status").First(&site, current.SiteId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if site.Status == model.AdtySiteStatusDeleting {
		return nil, false, nil
	}
	return &current, true, nil
}

func adtyUpdateLeasedDomainSnapshot(ctx context.Context, domain *model.AdtySiteDomain, leaseToken string, updates map[string]any) (int64, error) {
	var rowsAffected int64
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, ok, err := adtyVerifyLeasedDomainTx(tx, domain, leaseToken); err != nil || !ok {
			return err
		}
		res := adtyDomainSnapshotQuery(tx, domain).Where("lease_token = ?", leaseToken).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		rowsAffected = res.RowsAffected
		return nil
	})
	return rowsAffected, err
}

func adtyAttachCustomHostname(ctx context.Context, domain *model.AdtySiteDomain) error {
	if domain == nil || domain.Id <= 0 {
		return nil
	}
	unlock := adtyDomainLocks.Lock(domain.Id)
	defer unlock()

	current, leaseToken, acquired, err := adtyAcquireDomainLifecycleLease(ctx, domain, "attach", time.Now().Unix(), model.AdtySiteDomainPending)
	if err != nil || !acquired {
		return err
	}
	defer adtyReleaseDomainLease(current.Id, leaseToken)

	if err := adtyAttachCustomHostnameWithLease(ctx, &current, leaseToken, false); err != nil {
		return err
	}
	current.LeaseToken, current.LeaseUntil = "", 0
	*domain = current
	return nil
}

func adtyAttachCustomHostnameWithLease(ctx context.Context, domain *model.AdtySiteDomain, leaseToken string, recordUnverifiedErr bool) error {
	if domain.Status != model.AdtySiteDomainPending || domain.CFHostnameId != "" || domain.OwnershipToken == "" {
		return nil
	}
	cfg := resellerSetting()
	// External DNS lookup runs OUTSIDE any DB transaction.
	matched, verifyErr := adtyVerifyCustomDomainOwnership(ctx, domain, strings.TrimSpace(cfg.CnameTarget))
	if !matched {
		if verifyErr != nil && (recordUnverifiedErr || strings.Contains(strings.ToLower(verifyErr.Error()), "lookup failed")) {
			_, _ = adtyUpdateLeasedDomainSnapshot(ctx, domain, leaseToken, map[string]any{
				"last_error": verifyErr.Error(),
			})
			domain.LastError = verifyErr.Error()
		}
		return nil
	}
	zone := adtyDomainEffectiveZone(domain, cfg)

	// Tx1: Durably commit cf_create_started_at BEFORE calling createCustomHostname so a
	// remote creation followed by local error/timeout always leaves a recovery marker on disk (R4-16).
	proceed := false
	if err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		current, ok, err := adtyVerifyLeasedDomainTx(tx, domain, leaseToken)
		if err != nil || !ok {
			return err
		}
		if current.Status != model.AdtySiteDomainPending || current.CFHostnameId != "" || current.OwnershipToken == "" {
			*domain = *current
			return nil
		}
		if current.CFCreateStartedAt == 0 {
			startedAt := time.Now().Unix()
			if err := adtyDomainSnapshotQuery(tx, current).Where("lease_token = ?", leaseToken).Update("cf_create_started_at", startedAt).Error; err != nil {
				return err
			}
			current.CFCreateStartedAt = startedAt
		}
		*domain = *current
		proceed = true
		return nil
	}); err != nil {
		return err
	}
	if !proceed {
		return nil
	}

	// External Cloudflare API calls and retry/record delay run OUTSIDE any DB transaction.
	created, err := AdtyCloudflare.createCustomHostname(ctx, zone, domain)
	var apiErr *AdtyCloudflareError
	if errors.As(err, &apiErr) && apiErr.Code == adtyCloudflareDuplicateCode {
		// R9-018: Never blindly adopt an unowned duplicate 1406 hostname. Only
		// recover a resource ID already journaled for this exact domain generation.
		recordedID, _, lookupErr := adtyLookupCloudResourceState(model.DB.WithContext(ctx), zone, domain)
		if lookupErr == nil && recordedID != "" {
			created = &adtyCustomHostname{Id: recordedID, Hostname: domain.Hostname}
			err = nil
		}
	}
	if err != nil {
		return adtyCloudflareUserError(err)
	}
	if adtyCustomHostnameRecordDelay > 0 {
		if sleepErr := adtyCloudflareSleepCtx(ctx, adtyCustomHostnameRecordDelay); sleepErr != nil {
			return sleepErr
		}
	}
	detail, err := AdtyCloudflare.getCustomHostname(ctx, zone, created.Id)
	if err != nil {
		common.SysError(common.LogText("cloudflare custom hostname detail failed for site %d", domain.SiteId))
		detail = created
	}
	now := time.Now().Unix()
	records := verifyRecordsForDomain(domain, strings.TrimSpace(cfg.CnameTarget), detail)

	// Tx2: Re-verify leased domain state and persist the Cloudflare hostname record.
	rowsAffected, err := adtyUpdateLeasedDomainSnapshot(ctx, domain, leaseToken, map[string]any{
		"cf_hostname_id":  created.Id,
		"ssl_status":      detail.SSL.Status,
		"verify_records":  records,
		"last_error":      "",
		"last_checked_at": now,
	})
	if err == nil && rowsAffected > 0 {
		domain.CFHostnameId, domain.SSLStatus = created.Id, detail.SSL.Status
		domain.VerifyRecords, domain.LastCheckedAt = records, now
		domain.LastError = ""
	}
	return err
}
