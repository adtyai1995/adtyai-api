package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const adtyCloudflareZoneNameCacheTTL = 10 * time.Minute

// AdtyCloudflareDNSRecord represents one DNS record managed in Cloudflare DNS.
type AdtyCloudflareDNSRecord struct {
	Id      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
}

func (c *AdtyCloudflareClient) zoneNameCacheKey(zoneID string) string {
	token := ""
	if c.Token != nil {
		token = strings.TrimSpace(c.Token())
	}
	tokenHash := sha256.Sum256([]byte(token))
	return strings.TrimRight(strings.TrimSpace(c.BaseURL), "/") + "|" + zoneID + "|" + hex.EncodeToString(tokenHash[:8])
}

func (c *AdtyCloudflareClient) getZoneName(ctx context.Context, zoneID string) (string, error) {
	zoneID = strings.TrimSpace(zoneID)
	if !adtyCloudflareZoneIDPattern.MatchString(zoneID) {
		return "", common.NewMessage("Invalid Cloudflare zone ID")
	}
	cacheKey := c.zoneNameCacheKey(zoneID)
	now := time.Now()
	c.zoneCacheMu.RLock()
	if entry, ok := c.zoneCache[cacheKey]; ok && now.Before(entry.expiresAt) && entry.name != "" {
		c.zoneCacheMu.RUnlock()
		return entry.name, nil
	}
	c.zoneCacheMu.RUnlock()

	var out struct {
		Id   string `json:"id"`
		Name string `json:"name"`
	}
	if err := c.do(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID), nil, &out); err != nil {
		return "", err
	}
	zoneName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(out.Name)), ".")
	if zoneName == "" {
		return "", common.NewMessage("Cloudflare zone name could not be determined")
	}
	c.zoneCacheMu.Lock()
	if c.zoneCache == nil {
		c.zoneCache = make(map[string]adtyCloudflareZoneNameCacheEntry)
	}
	if len(c.zoneCache) > 64 {
		for k, entry := range c.zoneCache {
			if !now.Before(entry.expiresAt) {
				delete(c.zoneCache, k)
			}
		}
	}
	c.zoneCache[cacheKey] = adtyCloudflareZoneNameCacheEntry{
		name:      zoneName,
		expiresAt: now.Add(adtyCloudflareZoneNameCacheTTL),
	}
	c.zoneCacheMu.Unlock()
	return zoneName, nil
}

func (c *AdtyCloudflareClient) verifyHostInZone(ctx context.Context, zoneID, host string, allowApex bool) (string, error) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return "", common.NewMessage("DNS record name is required")
	}
	zoneName, err := c.getZoneName(ctx, zoneID)
	if err != nil {
		return "", err
	}
	if host == zoneName {
		if !allowApex {
			return "", common.NewMessage("DNS record must be a subdomain inside the configured Cloudflare zone")
		}
		return zoneName, nil
	}
	if !strings.HasSuffix(host, "."+zoneName) {
		return "", common.NewMessage("DNS record {{host}} is outside the configured Cloudflare zone {{zone}}", map[string]any{
			"host": host,
			"zone": zoneName,
		})
	}
	return zoneName, nil
}

func (c *AdtyCloudflareClient) listDNSRecords(ctx context.Context, zoneID, recordType, name string) ([]AdtyCloudflareDNSRecord, error) {
	query := url.Values{}
	if recordType != "" {
		query.Set("type", recordType)
	}
	if name != "" {
		query.Set("name", strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), "."))
	}
	query.Set("per_page", "100")
	var out []AdtyCloudflareDNSRecord
	path := "/zones/" + url.PathEscape(strings.TrimSpace(zoneID)) + "/dns_records?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *AdtyCloudflareClient) createTXTRecord(ctx context.Context, zoneID, name, value string) (string, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if _, err := c.verifyHostInZone(ctx, zoneID, name, false); err != nil {
		return "", err
	}
	var out AdtyCloudflareDNSRecord
	body := map[string]any{
		"type":    "TXT",
		"name":    name,
		"content": value,
		"ttl":     60,
	}
	if err := c.do(ctx, http.MethodPost, "/zones/"+url.PathEscape(strings.TrimSpace(zoneID))+"/dns_records", body, &out); err != nil {
		return "", err
	}
	if out.Id == "" {
		return "", common.NewMessage("Cloudflare did not return a DNS record ID")
	}
	return out.Id, nil
}

func (c *AdtyCloudflareClient) deleteDNSRecord(ctx context.Context, zoneID, recordID string) error {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return nil
	}
	err := c.do(ctx, http.MethodDelete, "/zones/"+url.PathEscape(strings.TrimSpace(zoneID))+"/dns_records/"+url.PathEscape(recordID), nil, nil)
	var apiErr *AdtyCloudflareError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil
	}
	return err
}

func (c *AdtyCloudflareClient) upsertARecord(ctx context.Context, zoneID, name, ip string, proxied bool) (*AdtyCloudflareDNSRecord, error) {
	records, err := c.upsertARecords(ctx, zoneID, name, []string{ip}, proxied)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, common.NewMessage("Cloudflare did not return an A record")
	}
	return &records[0], nil
}

type adtyCloudflareDNSBatchDelete struct {
	Id string `json:"id"`
}

type adtyCloudflareDNSBatchPut struct {
	Id      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
}

type adtyCloudflareDNSBatchPost struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
}

type adtyCloudflareDNSBatchRequest struct {
	Deletes []adtyCloudflareDNSBatchDelete `json:"deletes,omitempty"`
	Puts    []adtyCloudflareDNSBatchPut    `json:"puts,omitempty"`
	Posts   []adtyCloudflareDNSBatchPost   `json:"posts,omitempty"`
}

type adtyCloudflareDNSBatchResponse struct {
	Deletes []AdtyCloudflareDNSRecord `json:"deletes,omitempty"`
	Puts    []AdtyCloudflareDNSRecord `json:"puts,omitempty"`
	Posts   []AdtyCloudflareDNSRecord `json:"posts,omitempty"`
}

// isBatchUnsupportedError reports whether Cloudflare (or a mock server) does not implement /dns_records/batch.
func isBatchUnsupportedError(err error) bool {
	var apiErr *AdtyCloudflareError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusNotFound ||
		apiErr.StatusCode == http.StatusMethodNotAllowed ||
		apiErr.StatusCode == http.StatusNotImplemented
}

// restoreDeletedDNSRecords performs best-effort compensation after a partial sequential DNS switch failure.
func (c *AdtyCloudflareClient) restoreDeletedDNSRecords(zoneID string, deleted []AdtyCloudflareDNSRecord) {
	if len(deleted) == 0 {
		return
	}
	rollbackCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	zonePath := "/zones/" + url.PathEscape(strings.TrimSpace(zoneID)) + "/dns_records"
	for _, rec := range deleted {
		recType := strings.ToUpper(strings.TrimSpace(rec.Type))
		recName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Name)), ".")
		recContent := strings.TrimSpace(rec.Content)
		if recType == "" || recName == "" || recContent == "" {
			continue
		}
		ttl := rec.TTL
		if ttl <= 0 {
			if rec.Proxied {
				ttl = 1
			} else {
				ttl = 60
			}
		}
		body := map[string]any{
			"type":    recType,
			"name":    recName,
			"content": recContent,
			"ttl":     ttl,
			"proxied": rec.Proxied,
		}
		var restored AdtyCloudflareDNSRecord
		if restoreErr := c.do(rollbackCtx, http.MethodPost, zonePath, body, &restored); restoreErr != nil {
			common.SysError(common.LogText("adty edge DNS rollback failed to restore %s %s (%s): %s", recType, recName, recContent, restoreErr.Error()))
		}
	}
}

// upsertCNAMERecord reconciles name to a single Cloudflare CNAME record pointing at target.
// When switching from A/AAAA to CNAME, it prefers Cloudflare's atomic DNS batch endpoint so there
// is no NXDOMAIN gap; if the batch endpoint is unavailable, it falls back to sequential mutation
// with snapshot rollback compensation if creating/updating the CNAME fails.
func (c *AdtyCloudflareClient) upsertCNAMERecord(ctx context.Context, zoneID, name, target string, proxied bool) (*AdtyCloudflareDNSRecord, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	target = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(target)), ".")
	if _, err := c.verifyHostInZone(ctx, zoneID, name, false); err != nil {
		return nil, err
	}
	if target == "" || target == name {
		return nil, common.NewMessage("Valid CNAME failover target is required")
	}
	ttl := 60
	if proxied {
		ttl = 1
	}

	allExisting, err := c.listDNSRecords(ctx, zoneID, "", name)
	if err != nil {
		return nil, err
	}
	var conflicting []AdtyCloudflareDNSRecord
	var existingCNAMEs []AdtyCloudflareDNSRecord
	for _, rec := range allExisting {
		recName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Name)), ".")
		if recName != "" && recName != name {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(rec.Type)) {
		case "A", "AAAA":
			conflicting = append(conflicting, rec)
		case "CNAME":
			existingCNAMEs = append(existingCNAMEs, rec)
		}
	}

	zonePath := "/zones/" + url.PathEscape(strings.TrimSpace(zoneID)) + "/dns_records"
	if len(conflicting) > 0 {
		batchReq := adtyCloudflareDNSBatchRequest{
			Deletes: make([]adtyCloudflareDNSBatchDelete, 0, len(conflicting)+max(len(existingCNAMEs)-1, 0)),
		}
		for _, rec := range conflicting {
			if rec.Id != "" {
				batchReq.Deletes = append(batchReq.Deletes, adtyCloudflareDNSBatchDelete{Id: rec.Id})
			}
		}
		if len(existingCNAMEs) > 0 {
			primary := existingCNAMEs[0]
			batchReq.Puts = []adtyCloudflareDNSBatchPut{{
				Id:      primary.Id,
				Type:    "CNAME",
				Name:    name,
				Content: target,
				TTL:     ttl,
				Proxied: proxied,
			}}
			for _, extra := range existingCNAMEs[1:] {
				if extra.Id != "" {
					batchReq.Deletes = append(batchReq.Deletes, adtyCloudflareDNSBatchDelete{Id: extra.Id})
				}
			}
		} else {
			batchReq.Posts = []adtyCloudflareDNSBatchPost{{
				Type:    "CNAME",
				Name:    name,
				Content: target,
				TTL:     ttl,
				Proxied: proxied,
			}}
		}
		var batchResp adtyCloudflareDNSBatchResponse
		batchErr := c.do(ctx, http.MethodPost, zonePath+"/batch", batchReq, &batchResp)
		if batchErr == nil {
			if len(batchResp.Puts) > 0 {
				res := batchResp.Puts[0]
				return &res, nil
			}
			if len(batchResp.Posts) > 0 {
				res := batchResp.Posts[0]
				return &res, nil
			}
		} else if !isBatchUnsupportedError(batchErr) {
			return nil, batchErr
		}
	}

	deletedConflicting := make([]AdtyCloudflareDNSRecord, 0, len(conflicting))
	for _, rec := range conflicting {
		if err := c.deleteDNSRecord(ctx, zoneID, rec.Id); err != nil {
			c.restoreDeletedDNSRecords(zoneID, deletedConflicting)
			return nil, err
		}
		deletedConflicting = append(deletedConflicting, rec)
	}

	body := map[string]any{
		"type":    "CNAME",
		"name":    name,
		"content": target,
		"ttl":     ttl,
		"proxied": proxied,
	}

	var result AdtyCloudflareDNSRecord
	if len(existingCNAMEs) > 0 {
		primary := existingCNAMEs[0]
		primaryContent := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(primary.Content)), ".")
		if primaryContent == target && primary.Proxied == proxied && (proxied || primary.TTL == ttl) {
			result = primary
		} else {
			if err := c.do(ctx, http.MethodPut, zonePath+"/"+url.PathEscape(primary.Id), body, &result); err != nil {
				c.restoreDeletedDNSRecords(zoneID, deletedConflicting)
				return nil, err
			}
		}
		for _, extra := range existingCNAMEs[1:] {
			if err := c.deleteDNSRecord(ctx, zoneID, extra.Id); err != nil {
				return &result, err
			}
		}
		return &result, nil
	}

	if err := c.do(ctx, http.MethodPost, zonePath, body, &result); err != nil {
		c.restoreDeletedDNSRecords(zoneID, deletedConflicting)
		return nil, err
	}
	return &result, nil
}

// upsertARecords reconciles the exact set of Cloudflare DNS A records for name.
// When switching back from Cloudflare CNAME failover, it prefers Cloudflare's atomic DNS
// batch endpoint so there is no NXDOMAIN window, falling back to sequential replacement
// with CNAME rollback compensation if creating the replacement A records fails.
func (c *AdtyCloudflareClient) upsertARecords(ctx context.Context, zoneID, name string, ips []string, proxied bool) ([]AdtyCloudflareDNSRecord, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if _, err := c.verifyHostInZone(ctx, zoneID, name, false); err != nil {
		return nil, err
	}
	desired := make([]string, 0, len(ips))
	seen := make(map[string]struct{}, len(ips))
	for _, raw := range ips {
		ip := strings.TrimSpace(raw)
		if ip == "" {
			continue
		}
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		desired = append(desired, ip)
	}
	if len(desired) == 0 {
		return nil, common.NewMessage("At least one edge node IP is required")
	}
	ttl := 60
	if proxied {
		ttl = 1
		desired = desired[:1]
	}

	allExisting, err := c.listDNSRecords(ctx, zoneID, "", name)
	if err != nil {
		return nil, err
	}
	var existingCNAMEs []AdtyCloudflareDNSRecord
	existing := make([]AdtyCloudflareDNSRecord, 0, len(allExisting))
	for _, rec := range allExisting {
		recName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Name)), ".")
		if recName != "" && recName != name {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(rec.Type)) {
		case "CNAME":
			existingCNAMEs = append(existingCNAMEs, rec)
		case "A":
			existing = append(existing, rec)
		}
	}

	zonePath := "/zones/" + url.PathEscape(strings.TrimSpace(zoneID)) + "/dns_records"
	if len(existingCNAMEs) > 0 {
		batchReq := adtyCloudflareDNSBatchRequest{
			Deletes: make([]adtyCloudflareDNSBatchDelete, 0, len(existingCNAMEs)+len(existing)),
			Posts:   make([]adtyCloudflareDNSBatchPost, 0, len(desired)),
		}
		for _, rec := range existingCNAMEs {
			if rec.Id != "" {
				batchReq.Deletes = append(batchReq.Deletes, adtyCloudflareDNSBatchDelete{Id: rec.Id})
			}
		}
		for _, rec := range existing {
			if rec.Id != "" {
				batchReq.Deletes = append(batchReq.Deletes, adtyCloudflareDNSBatchDelete{Id: rec.Id})
			}
		}
		for _, ip := range desired {
			batchReq.Posts = append(batchReq.Posts, adtyCloudflareDNSBatchPost{
				Type:    "A",
				Name:    name,
				Content: ip,
				TTL:     ttl,
				Proxied: proxied,
			})
		}
		var batchResp adtyCloudflareDNSBatchResponse
		batchErr := c.do(ctx, http.MethodPost, zonePath+"/batch", batchReq, &batchResp)
		if batchErr == nil && len(batchResp.Posts) > 0 {
			return batchResp.Posts, nil
		}
		if batchErr != nil && !isBatchUnsupportedError(batchErr) {
			return nil, batchErr
		}
	}

	deletedCNAMEs := make([]AdtyCloudflareDNSRecord, 0, len(existingCNAMEs))
	for _, rec := range existingCNAMEs {
		if err := c.deleteDNSRecord(ctx, zoneID, rec.Id); err != nil {
			c.restoreDeletedDNSRecords(zoneID, deletedCNAMEs)
			return nil, err
		}
		deletedCNAMEs = append(deletedCNAMEs, rec)
	}

	matchedByIP := make(map[string]AdtyCloudflareDNSRecord, len(desired))
	unmatched := make([]AdtyCloudflareDNSRecord, 0, len(existing))
	for _, rec := range existing {
		ip := strings.TrimSpace(rec.Content)
		if _, want := seen[ip]; want {
			if _, already := matchedByIP[ip]; !already && (!proxied || ip == desired[0]) {
				matchedByIP[ip] = rec
				continue
			}
		}
		unmatched = append(unmatched, rec)
	}

	reconciled := make([]AdtyCloudflareDNSRecord, 0, len(desired))
	for _, ip := range desired {
		body := map[string]any{
			"type":    "A",
			"name":    name,
			"content": ip,
			"ttl":     ttl,
			"proxied": proxied,
		}
		if rec, ok := matchedByIP[ip]; ok {
			if rec.Proxied == proxied && (proxied || rec.TTL == ttl) {
				reconciled = append(reconciled, rec)
				continue
			}
			var updated AdtyCloudflareDNSRecord
			if err := c.do(ctx, http.MethodPut, zonePath+"/"+url.PathEscape(rec.Id), body, &updated); err != nil {
				if len(reconciled) == 0 && len(existing) == 0 {
					c.restoreDeletedDNSRecords(zoneID, deletedCNAMEs)
				}
				return reconciled, err
			}
			reconciled = append(reconciled, updated)
			continue
		}
		if len(unmatched) > 0 {
			reuse := unmatched[0]
			unmatched = unmatched[1:]
			var updated AdtyCloudflareDNSRecord
			if err := c.do(ctx, http.MethodPut, zonePath+"/"+url.PathEscape(reuse.Id), body, &updated); err != nil {
				if len(reconciled) == 0 && len(existing) == 0 {
					c.restoreDeletedDNSRecords(zoneID, deletedCNAMEs)
				}
				return reconciled, err
			}
			reconciled = append(reconciled, updated)
			continue
		}
		var created AdtyCloudflareDNSRecord
		if err := c.do(ctx, http.MethodPost, zonePath, body, &created); err != nil {
			if len(reconciled) == 0 && len(existing) == 0 {
				c.restoreDeletedDNSRecords(zoneID, deletedCNAMEs)
			}
			return reconciled, err
		}
		reconciled = append(reconciled, created)
	}

	for _, extra := range unmatched {
		if err := c.deleteDNSRecord(ctx, zoneID, extra.Id); err != nil {
			return reconciled, err
		}
	}
	return reconciled, nil
}
