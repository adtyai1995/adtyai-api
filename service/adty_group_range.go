package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// NewSiteGroupAllowance resolves the site's allowed group set once and returns
// an O(1) predicate for repeated group checks within a single request.
func NewSiteGroupAllowance(siteID int) func(group string) bool {
	if siteID <= 0 {
		return func(string) bool { return true }
	}
	if model.DB == nil {
		return func(group string) bool {
			group = strings.TrimSpace(group)
			return group == "" || group == "auto"
		}
	}
	site, err := GetAdtySite(siteID)
	if err != nil {
		return func(group string) bool {
			group = strings.TrimSpace(group)
			return group == "" || group == "auto"
		}
	}
	raw := strings.TrimSpace(site.AllowedGroups)
	if raw == "" {
		return func(string) bool { return true }
	}
	var groups []string
	if err := common.UnmarshalJsonStr(raw, &groups); err != nil || len(groups) == 0 {
		return func(group string) bool {
			group = strings.TrimSpace(group)
			return group == "" || group == "auto"
		}
	}
	allowed := make(map[string]struct{}, len(groups))
	for _, id := range groups {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}
	return func(group string) bool {
		group = strings.TrimSpace(group)
		if group == "" || group == "auto" {
			return true
		}
		_, ok := allowed[group]
		return ok
	}
}

// GetSiteAllowedGroupModels returns enabled models callable across the given
// groups for siteID, enforcing SiteGroupAllowed and CatalogModelCallable (R2-009).
func GetSiteAllowedGroupModels(siteID int, groups []string) []string {
	siteAllowed := NewSiteGroupAllowance(siteID)
	seenGroup := make(map[string]struct{}, len(groups))
	allowedGroups := make([]string, 0, len(groups))
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g == "" || g == "auto" {
			continue
		}
		if _, dup := seenGroup[g]; dup {
			continue
		}
		seenGroup[g] = struct{}{}
		if !siteAllowed(g) {
			continue
		}
		allowedGroups = append(allowedGroups, g)
	}
	if len(allowedGroups) == 0 {
		return []string{}
	}
	models := model.GetGroupsEnabledModels(allowedGroups)
	seenModel := make(map[string]struct{}, len(models))
	result := make([]string, 0, len(models))
	for _, modelName := range models {
		if _, dup := seenModel[modelName]; dup {
			continue
		}
		if !model.CatalogModelCallable(modelName) {
			continue
		}
		seenModel[modelName] = struct{}{}
		result = append(result, modelName)
	}
	return result
}

// SelectedBillingGroupAllowed reports whether a resolved concrete billing group
// satisfies the current site group allow-list. Unlike pre-selection checks, it
// rejects empty or unresolved "auto" placeholders.
func SelectedBillingGroupAllowed(c *gin.Context, group, _ string) bool {
	group = strings.TrimSpace(group)
	if group == "" || group == "auto" {
		return false
	}
	siteID := AdtyRequestSiteID(c)
	if siteID == 0 && c != nil {
		siteID = common.GetContextKeyInt(c, constant.ContextKeyUserSiteId)
	}
	return SiteGroupAllowed(siteID, group)
}

// SiteGroupAllowed reports whether a site may use a billing group.
// An empty site list keeps the live group ratio. A configured list is closed.
func SiteGroupAllowed(siteID int, group string) bool {
	group = strings.TrimSpace(group)
	if siteID <= 0 || group == "" || group == "auto" {
		return true
	}
	if model.DB == nil {
		return false
	}
	site, err := GetAdtySite(siteID)
	if err != nil {
		return false
	}
	return adtySiteRowAllowsGroup(site, group)
}

// adtySiteRowAllowsGroup is the transaction-safe half of SiteGroupAllowed.
// Callers that already hold a site row must not query model.DB again: on the
// SQLite test backend that would wait for the transaction's only connection,
// and on PostgreSQL it would also read outside the writer's snapshot.
func adtySiteRowAllowsGroup(site *model.AdtySite, group string) bool {
	group = strings.TrimSpace(group)
	if site == nil || site.Id <= 0 || group == "" || group == "auto" {
		return true
	}
	raw := strings.TrimSpace(site.AllowedGroups)
	if raw == "" {
		return true
	}
	var groups []string
	if err := common.UnmarshalJsonStr(raw, &groups); err != nil {
		return false
	}
	if len(groups) == 0 {
		return false
	}
	for _, id := range groups {
		if strings.TrimSpace(id) == group {
			return true
		}
	}
	return false
}

// parseAdtyAllowedGroupIDs validates JSON structure and normalizes group IDs without touching DB.
func parseAdtyAllowedGroupIDs(raw string) ([]string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}
	var groups []string
	if err := common.UnmarshalJsonStr(raw, &groups); err != nil || len(groups) == 0 {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	seen := map[string]struct{}{}
	clean := make([]string, 0, len(groups))
	for _, id := range groups {
		id = strings.TrimSpace(id)
		if id == "" || id == "auto" {
			return nil, "", common.NewMessage("Invalid parameters")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	encoded, err := common.Marshal(clean)
	if err != nil {
		return nil, "", err
	}
	return clean, string(encoded), nil
}
