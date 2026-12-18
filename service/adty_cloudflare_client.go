package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

// 自定义域名（任务 11.8），走 Cloudflare for SaaS 的自定义主机名。按官方 API 文档的示例写，没有实测
// （11.0 推迟到上线前），摘要在 adtyai-design/research/verify-p11/cf_api_digest.md。
// 测试替换 AdtyCloudflare 的 BaseURL 和 HTTP，指向 httptest 假服务器。API Token 和响应原文都不打日志：
// Turnstile widget 的 PUT 响应带 secret。

const adtyCloudflareDefaultBaseURL = "https://api.cloudflare.com/client/v4"

type adtyCloudflareZoneNameCacheEntry struct {
	name      string
	expiresAt time.Time
}

// AdtyCloudflareClient 调 Cloudflare 的 REST API。字段都可以在测试里换掉。
type AdtyCloudflareClient struct {
	BaseURL string
	HTTP    *http.Client
	Token   func() string

	zoneCacheMu sync.RWMutex
	zoneCache   map[string]adtyCloudflareZoneNameCacheEntry
}

// AdtyCloudflare 是业务代码用的客户端，Token 读分站设置里的 cloudflare_apiToken。
var AdtyCloudflare = &AdtyCloudflareClient{
	BaseURL: adtyCloudflareDefaultBaseURL,
	HTTP:    NewVerifiedDirectNoRedirectHTTPClient(20 * time.Second),
	Token:   func() string { return adty_setting.GetResellerSetting().CloudflareApiToken },
}

var (
	// adtyCustomHostnameRecordDelay：创建后隔多久再 GET 取验证记录（POST 的响应可能不带）。测试换成 0。
	adtyCustomHostnameRecordDelay = 3 * time.Second
	// adtyCustomDomainTimeout：这么久还没通就标 failed。
	adtyCustomDomainTimeout = 72 * time.Hour
	// adtyLookupOwnershipTXT 查归属 TXT。测试换成假的，避免真去解析。
	adtyLookupOwnershipTXT = func(ctx context.Context, name string) ([]string, error) {
		return net.DefaultResolver.LookupTXT(ctx, name)
	}
	// adtyLookupOwnershipCNAME 查自定义域名 CNAME 指向。测试换成假的，避免真去解析。
	adtyLookupOwnershipCNAME = func(ctx context.Context, name string) (string, error) {
		return net.DefaultResolver.LookupCNAME(ctx, name)
	}
)

const (
	adtyCloudflareMaxRetries                 = 3
	adtyCloudflareMaxRetryAfter              = 20 * time.Second
	adtyCloudflareDuplicateCode              = 1406
	adtyCloudflareCustomMetadataDeniedCode   = 1413
	adtyTurnstileDomainsPerWidget            = 10
)

func isAdtyCloudflareCustomMetadataUnsupported(apiErr *AdtyCloudflareError) bool {
	if apiErr == nil || apiErr.StatusCode < 400 || apiErr.StatusCode >= 500 {
		return false
	}
	match := func(code int, message string) bool {
		if code == adtyCloudflareCustomMetadataDeniedCode {
			return true
		}
		msg := strings.ToLower(message)
		return strings.Contains(msg, "custom_metadata") || strings.Contains(msg, "custom metadata")
	}
	if match(apiErr.Code, apiErr.Message) {
		return true
	}
	for _, item := range apiErr.AllErrors {
		if match(item.Code, item.Message) {
			return true
		}
	}
	return false
}

func adtyCloudflareSleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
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

var (
	ErrAdtyCustomDomainOff          = common.NewMessage("Custom domains are not available")
	ErrAdtyCustomDomainInvalid      = common.NewMessage("Enter a subdomain such as api.example.com; root domains and our own domains cannot be used")
	ErrAdtyCustomDomainTaken        = common.NewMessage("This domain is already used by another site")
	ErrAdtyCustomDomainLimit        = common.NewMessage("This site already has the maximum number of custom domains")
	ErrAdtyCustomDomainRoleInvalid  = common.NewMessage("Domain role must be site or base_url")
	ErrAdtyCustomDomainRoleLimit    = common.NewMessage("This site already has a custom domain for this purpose; remove it first to replace")
	ErrAdtyCustomDomainPairRequired = common.NewMessage("Both site domain and API domain are required")
	ErrAdtyCustomDomainPairSame     = common.NewMessage("Site domain and API domain must be different")
	ErrAdtyCloudflareRejected       = common.NewMessage("Cloudflare rejected the request; check the API token permissions")
	ErrAdtyCloudflareFailed         = common.NewMessage("Cloudflare could not complete the request; try again later")
)

type adtyCloudflareErrorItem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// AdtyCloudflareError 是 Cloudflare 返回的错误（外壳 success=false 或非 2xx）。
type AdtyCloudflareError struct {
	StatusCode int
	Code       int
	Message    string
	AllErrors  []adtyCloudflareErrorItem
}

func (e *AdtyCloudflareError) Error() string {
	return fmt.Sprintf("cloudflare api error: status=%d code=%d message=%s", e.StatusCode, e.Code, e.Message)
}

type adtyCloudflareEnvelope struct {
	Success bool                      `json:"success"`
	Errors  []adtyCloudflareErrorItem `json:"errors"`
	Result  common.RawMessage         `json:"result"`
}

// do 发一个请求，429 时按 Retry-After 退避后重试。out 为 nil 时丢弃 result。
func (c *AdtyCloudflareClient) do(ctx context.Context, method, path string, body any, out any) error {
	token := strings.TrimSpace(c.Token())
	if token == "" {
		return ErrAdtyCustomDomainOff
	}
	var payload []byte
	if body != nil {
		var err error
		if payload, err = common.Marshal(body); err != nil {
			return err
		}
	}
	for attempt := 0; ; attempt++ {
		var reader io.Reader
		if payload != nil {
			reader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, reader)
		if err != nil {
			return common.SanitizeOutboundError(err, token)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return common.SanitizeOutboundError(err, token)
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < adtyCloudflareMaxRetries {
			wait := time.Second
			if seconds, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && seconds > 0 {
				wait = time.Duration(seconds) * time.Second
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
			resp.Body.Close()
			if err := adtyCloudflareSleepCtx(ctx, min(wait, adtyCloudflareMaxRetryAfter)); err != nil {
				return err
			}
			continue
		}
		var envelope adtyCloudflareEnvelope
		decodeErr := common.DecodeJson(io.LimitReader(resp.Body, 4<<20), &envelope)
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.Success || decodeErr != nil {
			apiErr := &AdtyCloudflareError{StatusCode: resp.StatusCode, AllErrors: envelope.Errors}
			if len(envelope.Errors) > 0 {
				apiErr.Code, apiErr.Message = envelope.Errors[0].Code, envelope.Errors[0].Message
			}
			return apiErr
		}
		if out == nil || len(envelope.Result) == 0 {
			return nil
		}
		return common.Unmarshal(envelope.Result, out)
	}
}

// adtyCustomHostname 是自定义主机名接口的 result，只取用得到的字段。
type adtyCustomHostname struct {
	CreatedAt             string            `json:"created_at"`
	Id                    string            `json:"id"`
	Hostname              string            `json:"hostname"`
	Status                string            `json:"status"`
	Metadata              map[string]string `json:"custom_metadata"`
	OwnershipVerification struct {
		Name  string `json:"name"`
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"ownership_verification"`
	SSL struct {
		Status            string `json:"status"`
		ValidationRecords []struct {
			TxtName  string `json:"txt_name"`
			TxtValue string `json:"txt_value"`
		} `json:"validation_records"`
	} `json:"ssl"`
	VerificationErrors []string `json:"verification_errors"`
}

func adtyCustomHostnameGeneration(domain *model.AdtySiteDomain) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s:%s", domain.Id, domain.SiteId, domain.Hostname, domain.OwnershipToken))))
}

const adtyCloudResourcePendingPrefix = "pending:"

func adtyPendingCloudResourceID(domain *model.AdtySiteDomain) string {
	gen := adtyCustomHostnameGeneration(domain)
	maxGen := 64 - len(adtyCloudResourcePendingPrefix)
	if len(gen) > maxGen {
		gen = gen[:maxGen]
	}
	return adtyCloudResourcePendingPrefix + gen
}

func adtyRecordCloudCreateIntent(zone string, domain *model.AdtySiteDomain) error {
	if domain == nil || domain.Id <= 0 || model.DB == nil {
		return nil
	}
	// Persist a pre-create journal row independently of the caller's tx so even
	// if the caller tx rolls back after an outbound Cloudflare POST, cleanup
	// knows a remote creation was attempted for this generation (R9-018).
	intent := model.AdtyDomainCloudResource{
		DomainId:   domain.Id,
		Generation: adtyCustomHostnameGeneration(domain),
		Zone:       zone,
		Hostname:   domain.Hostname,
		ResourceID: adtyPendingCloudResourceID(domain),
	}
	return model.AppendAdtyDomainCloudResource(model.DB, domain.Id, intent)
}

func adtyLookupCloudResourceState(tx *gorm.DB, zone string, domain *model.AdtySiteDomain) (resourceID string, createAttempted bool, err error) {
	if domain == nil || domain.Id <= 0 {
		return "", false, nil
	}
	createAttempted = domain.CFCreateStartedAt > 0
	var dom model.AdtySiteDomain
	if err = tx.Select("id", "cloud_resources").Where("id = ?", domain.Id).Limit(1).Find(&dom).Error; err != nil {
		return "", createAttempted, err
	}
	gen := adtyCustomHostnameGeneration(domain)
	for i := len(dom.CloudResources) - 1; i >= 0; i-- {
		r := dom.CloudResources[i]
		if r.Generation != gen || r.Zone != zone || r.Hostname != domain.Hostname {
			continue
		}
		if strings.HasPrefix(r.ResourceID, adtyCloudResourcePendingPrefix) {
			createAttempted = true
			continue
		}
		if r.ResourceID != "" && resourceID == "" {
			resourceID = r.ResourceID
			createAttempted = true
		}
	}
	return resourceID, createAttempted, nil
}

// adtyMatchOrphanCustomHostname verifies whether an unrecorded Cloudflare custom
// hostname belongs to domain before orphan cleanup or site hard-delete (S04-P1-03).
// When remote custom_metadata is present, all three ADTY keys must match strictly.
// For legacy hostnames created without metadata (or on CF plans without custom_metadata),
// ownership is verified via local create intent plus hostname + verification/timestamp correlation.
func adtyMatchOrphanCustomHostname(candidate *adtyCustomHostname, domain *model.AdtySiteDomain, createAttempted bool) bool {
	if candidate == nil || domain == nil || strings.TrimSpace(candidate.Id) == "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(candidate.Hostname), strings.TrimSpace(domain.Hostname)) {
		return false
	}
	if len(candidate.Metadata) > 0 {
		return candidate.Metadata["site_id"] == strconv.Itoa(domain.SiteId) &&
			candidate.Metadata["adty_domain_id"] == strconv.Itoa(domain.Id) &&
			candidate.Metadata["adty_generation"] == adtyCustomHostnameGeneration(domain)
	}
	if !createAttempted {
		return false
	}
	// Legacy/no-metadata compatibility: correlate via persisted verify_records TXT token
	// or creation timestamp window when available.
	if rawVerify := strings.TrimSpace(domain.VerifyRecords); rawVerify != "" {
		if ov := strings.TrimSpace(candidate.OwnershipVerification.Value); ov != "" && strings.Contains(rawVerify, ov) {
			return true
		}
		for _, rec := range candidate.SSL.ValidationRecords {
			if tv := strings.TrimSpace(rec.TxtValue); tv != "" && strings.Contains(rawVerify, tv) {
				return true
			}
		}
	}
	if domain.CFCreateStartedAt > 0 {
		if tsRaw := strings.TrimSpace(candidate.CreatedAt); tsRaw != "" {
			if createdAt, err := time.Parse(time.RFC3339Nano, tsRaw); err == nil {
				return createdAt.Unix() >= domain.CFCreateStartedAt-60
			}
			if createdAt, err := time.Parse(time.RFC3339, tsRaw); err == nil {
				return createdAt.Unix() >= domain.CFCreateStartedAt-60
			}
			return false
		}
		return true
	}
	return false
}

func (c *AdtyCloudflareClient) createCustomHostname(ctx context.Context, zone string, domain *model.AdtySiteDomain) (*adtyCustomHostname, error) {
	if err := adtyRecordCloudCreateIntent(zone, domain); err != nil {
		return nil, fmt.Errorf("Cloudflare hostname creation journal could not be recorded")
	}
	var out adtyCustomHostname
	body := map[string]any{
		"hostname": domain.Hostname,
		"ssl":      map[string]string{"method": "http", "type": "dv"},
		"custom_metadata": map[string]string{
			"site_id":         strconv.Itoa(domain.SiteId),
			"adty_domain_id":  strconv.Itoa(domain.Id),
			"adty_generation": adtyCustomHostnameGeneration(domain),
		},
	}
	if domain.ManagedBy == "platform" {
		body["ssl"] = map[string]string{"method": "txt", "type": "dv"}
	}
	path := "/zones/" + url.PathEscape(zone) + "/custom_hostnames"
	err := c.do(ctx, http.MethodPost, path, body, &out)
	var apiErr *AdtyCloudflareError
	if errors.As(err, &apiErr) && isAdtyCloudflareCustomMetadataUnsupported(apiErr) {
		delete(body, "custom_metadata")
		out = adtyCustomHostname{}
		err = c.do(ctx, http.MethodPost, path, body, &out)
	}
	if err == nil && domain.Id > 0 && out.Id != "" {
		resource := model.AdtyDomainCloudResource{DomainId: domain.Id, Generation: adtyCustomHostnameGeneration(domain), Zone: zone, Hostname: domain.Hostname, ResourceID: out.Id}
		if saveErr := model.AppendAdtyDomainCloudResource(model.DB, domain.Id, resource); saveErr != nil {
			return &out, fmt.Errorf("Cloudflare hostname created but resource journal could not be saved")
		}
	}
	return &out, err
}

func (c *AdtyCloudflareClient) findCustomHostname(ctx context.Context, zone, hostname string) (*adtyCustomHostname, error) {
	var out []adtyCustomHostname
	path := "/zones/" + url.PathEscape(zone) + "/custom_hostnames?hostname=" + url.QueryEscape(hostname)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	for i := range out {
		if strings.EqualFold(out[i].Hostname, hostname) {
			return &out[i], nil
		}
	}
	return nil, nil
}

func (c *AdtyCloudflareClient) getCustomHostname(ctx context.Context, zone, id string) (*adtyCustomHostname, error) {
	var out adtyCustomHostname
	err := c.do(ctx, http.MethodGet, "/zones/"+url.PathEscape(zone)+"/custom_hostnames/"+url.PathEscape(id), nil, &out)
	return &out, err
}

func (c *AdtyCloudflareClient) deleteCustomHostname(ctx context.Context, zone, id string) error {
	err := c.do(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zone)+"/custom_hostnames/"+url.PathEscape(id), nil, nil)
	var apiErr *AdtyCloudflareError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil // 已经不在了
	}
	return err
}
