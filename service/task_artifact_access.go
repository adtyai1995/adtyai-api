package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	TaskArtifactAccessQueryParameter = "access"
	taskArtifactAccessVersion        = "v1"
	taskArtifactAccessLength         = 43
	maxTaskArtifactTaskIDLength      = 191
	maxTaskArtifactKeyLength         = 128
)

var ErrTaskArtifactAccessInvalid = errors.New("task artifact access is invalid")

func validTaskArtifactBinding(taskID, artifactKey string) (string, string, bool) {
	taskID = strings.TrimSpace(taskID)
	artifactKey = strings.TrimSpace(artifactKey)
	if taskID == "" || len(taskID) > maxTaskArtifactTaskIDLength || strings.ContainsRune(taskID, '\x00') {
		return "", "", false
	}
	if artifactKey == "" || len(artifactKey) > maxTaskArtifactKeyLength || strings.ContainsRune(artifactKey, '\x00') {
		return "", "", false
	}
	return taskID, artifactKey, true
}

func taskArtifactAccessMessage(taskID, artifactKey string) []byte {
	return []byte(taskArtifactAccessVersion + "\x00" + taskID + "\x00" + artifactKey)
}

// IssueTaskArtifactAccess creates a stable capability bound to exactly one
// public task ID and artifact key. It contains no user or upstream data.
func IssueTaskArtifactAccess(taskID, artifactKey string) (string, error) {
	taskID, artifactKey, ok := validTaskArtifactBinding(taskID, artifactKey)
	if !ok || common.CryptoSecret == "" {
		return "", ErrTaskArtifactAccessInvalid
	}

	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	_, _ = mac.Write(taskArtifactAccessMessage(taskID, artifactKey))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// VerifyTaskArtifactAccess verifies the route binding without reading task,
// user, or token state. Signature comparison is constant-time.
func VerifyTaskArtifactAccess(access, taskID, artifactKey string) bool {
	taskID, artifactKey, ok := validTaskArtifactBinding(taskID, artifactKey)
	if !ok || len(access) != taskArtifactAccessLength || common.CryptoSecret == "" {
		return false
	}

	actualSignature, err := base64.RawURLEncoding.Strict().DecodeString(access)
	if err != nil || len(actualSignature) != sha256.Size {
		return false
	}

	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	_, _ = mac.Write(taskArtifactAccessMessage(taskID, artifactKey))
	return hmac.Equal(actualSignature, mac.Sum(nil))
}

// ValidateTaskArtifactBaseURL validates configuration syntax only. It
// deliberately performs no DNS lookup or reachability probe.
func ValidateTaskArtifactBaseURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("task artifact base URL is empty")
	}
	if raw != trimmed {
		return errors.New("task artifact base URL must not contain surrounding whitespace")
	}
	raw = trimmed
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return errors.New("task artifact base URL is invalid")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("task artifact base URL must use http or https")
	}
	if parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" {
		return errors.New("task artifact base URL must contain a host and no userinfo")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(raw, "#") {
		return errors.New("task artifact base URL must not contain a query or fragment")
	}
	return nil
}

// ValidateTaskPublicAddressURL validates TaskPublicAddress against syntax rules
// and ensures it matches the main site's dedicated API host (never the website
// domain, a subsite domain, or an arbitrary external host).
func ValidateTaskPublicAddressURL(raw string) error {
	if err := ValidateTaskArtifactBaseURL(raw); err != nil {
		return err
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return errors.New("task artifact base URL is invalid")
	}
	candidateHost := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	serverHost := hostOfURL(system_setting.GetServerAddress())
	if serverHost != "" && candidateHost == serverHost {
		return errors.New("task public address must use a dedicated API domain, not the website domain")
	}
	if AdtyAPIKeyHostStatus(0, parsed.Host) != 0 || !AdtyHostAllowsRelay(parsed.Host) {
		return errors.New("task public address must match the main site's dedicated API domain")
	}
	return nil
}

// ResolveTaskArtifactBaseURL returns the dedicated API base URL for siteID
// (subsite API domain for siteID > 0; TaskPublicAddress or main API domain for siteID == 0).
func ResolveTaskArtifactBaseURL(siteID int) (string, error) {
	return resolveTaskArtifactBaseURL(siteID)
}

// TaskArtifactSiteID extracts the authoritative site ID associated with a task.
// It prefers the owner's live users.site_id (handling closed-site customer migration
// back to site 0) and falls back to BillingContext.SiteId when the user row is unavailable.
func TaskArtifactSiteID(task *model.Task) int {
	if task == nil {
		return 0
	}
	if task.UserId > 0 {
		if liveSiteID, found := lookupUserSiteIDForArtifact(task.UserId); found {
			return liveSiteID
		}
	}
	if task.PrivateData.BillingContext != nil && task.PrivateData.BillingContext.SiteId > 0 {
		return task.PrivateData.BillingContext.SiteId
	}
	return 0
}

// BuildTaskVideoProxyURL builds the /v1/videos/<taskID>/content URL on the task
// owner site's dedicated API domain (never leaking the main website domain).
func BuildTaskVideoProxyURL(task *model.Task) string {
	if task == nil || strings.TrimSpace(task.TaskID) == "" {
		return ""
	}
	base, err := resolveTaskArtifactBaseURL(TaskArtifactSiteID(task))
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(base), "/") + "/v1/videos/" + task.TaskID + "/content"
}

func resolveTaskArtifactBaseURL(siteID int) (string, error) {
	if siteID > 0 {
		site := AdtySiteById(siteID)
		if site == nil || !AdtySiteServesCustomers(site) {
			return "", errors.New("site dedicated API domain is not configured")
		}
		if apiBase := strings.TrimSpace(AdtySiteAPIBaseURL(site)); apiBase != "" {
			return apiBase, nil
		}
		return "", errors.New("site dedicated API domain is not configured")
	}
	if configured := strings.TrimSpace(system_setting.GetTaskPublicAddress()); configured != "" {
		if err := ValidateTaskPublicAddressURL(configured); err != nil {
			return "", err
		}
		return configured, nil
	}
	if apiBase := strings.TrimSpace(AdtySiteAPIBaseURL(nil)); apiBase != "" {
		return apiBase, nil
	}
	return "", errors.New("dedicated API base URL is not configured for task artifacts")
}

func taskOwnerSiteID(taskID string) int {
	if model.DB == nil || strings.TrimSpace(taskID) == "" {
		return 0
	}
	hasTasks, err := model.AdtyTableExists(model.DB, &model.Task{})
	if err != nil || !hasTasks {
		return 0
	}
	var taskRow struct {
		UserId int
	}
	if err := model.DB.Model(&model.Task{}).Select("user_id").Where("task_id = ?", taskID).Limit(1).Scan(&taskRow).Error; err != nil || taskRow.UserId <= 0 {
		return 0
	}
	return userSiteIDForArtifact(taskRow.UserId)
}

func lookupUserSiteIDForArtifact(userID int) (int, bool) {
	if model.DB == nil || userID <= 0 {
		return 0, false
	}
	hasUsers, err := model.AdtyTableExists(model.DB, &model.User{})
	if err != nil || !hasUsers {
		return 0, false
	}
	var userRow struct {
		Id     int
		SiteId int
	}
	res := model.DB.Model(&model.User{}).Select("id, site_id").Where("id = ?", userID).Limit(1).Scan(&userRow)
	if res.Error != nil || res.RowsAffected == 0 || userRow.Id <= 0 {
		return 0, false
	}
	if userRow.SiteId > 0 {
		return userRow.SiteId, true
	}
	return 0, true
}

func userSiteIDForArtifact(userID int) int {
	siteID, _ := lookupUserSiteIDForArtifact(userID)
	return siteID
}

// BuildTaskArtifactContentURL returns an absolute, long-lived capability URL
// anchored to the task owner site's dedicated API domain (no ServerAddress or
// request Host fallback).
func BuildTaskArtifactContentURL(taskID, artifactKey string) (string, error) {
	return BuildTaskArtifactContentURLForSite(taskID, artifactKey, taskOwnerSiteID(taskID))
}

// BuildTaskArtifactContentURLForUser resolves the owner's site and builds the
// capability URL on that site's dedicated API domain.
func BuildTaskArtifactContentURLForUser(taskID, artifactKey string, userID int) (string, error) {
	return BuildTaskArtifactContentURLForSite(taskID, artifactKey, userSiteIDForArtifact(userID))
}

// BuildTaskArtifactContentURLForSite returns an absolute, long-lived capability
// URL on the specified site's dedicated API domain (0 = main site).
func BuildTaskArtifactContentURLForSite(taskID, artifactKey string, siteID int) (string, error) {
	taskID, artifactKey, ok := validTaskArtifactBinding(taskID, artifactKey)
	if !ok {
		return "", ErrTaskArtifactAccessInvalid
	}

	baseAddress, err := resolveTaskArtifactBaseURL(siteID)
	if err != nil {
		return "", err
	}
	if err := ValidateTaskArtifactBaseURL(baseAddress); err != nil {
		return "", err
	}
	baseURL, err := url.Parse(baseAddress)
	if err != nil {
		return "", err
	}

	access, err := IssueTaskArtifactAccess(taskID, artifactKey)
	if err != nil {
		return "", err
	}

	basePath := strings.TrimRight(baseURL.Path, "/")
	escapedBasePath := strings.TrimRight(baseURL.EscapedPath(), "/")
	suffixPath := fmt.Sprintf("/v1/tasks/%s/artifacts/%s/content", taskID, artifactKey)
	escapedSuffixPath := fmt.Sprintf(
		"/v1/tasks/%s/artifacts/%s/content",
		url.PathEscape(taskID),
		url.PathEscape(artifactKey),
	)
	baseURL.Path = basePath + suffixPath
	baseURL.RawPath = escapedBasePath + escapedSuffixPath
	query := baseURL.Query()
	query.Set(TaskArtifactAccessQueryParameter, access)
	baseURL.RawQuery = query.Encode()
	return baseURL.String(), nil
}
