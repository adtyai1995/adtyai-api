package controller

import (
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func GetGroups(c *gin.Context) {
	siteID := service.AdtyRequestSiteID(c)
	legacy := make(map[string]struct{})
	siteAllowed := service.NewSiteGroupAllowance(siteID)
	groupNames := make([]string, 0)
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupName = strings.TrimSpace(groupName)
		if groupName != "" && groupName != "auto" && siteAllowed(groupName) {
			legacy[groupName] = struct{}{}
		}
	}
	if model.DB != nil {
		if adtyGroups, err := model.ListAdtyGroups(false); err == nil {
			for _, g := range adtyGroups {
				id := strings.TrimSpace(g.ID)
				if id != "" && id != "auto" && siteAllowed(id) {
					groupNames = append(groupNames, id)
					delete(legacy, id)
				}
			}
		} else {
			common.SysError(common.LogText("list active adty groups failed: %s", err.Error()))
		}
	}
	// Configuration-only groups have no creation time. Keep them last in a stable order.
	remaining := make([]string, 0, len(legacy))
	for id := range legacy {
		remaining = append(remaining, id)
	}
	slices.Sort(remaining)
	groupNames = append(groupNames, remaining...)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    groupNames,
	})
}

func GetUserGroups(c *gin.Context) {
	siteID := service.AdtyRequestSiteID(c)
	usableGroups := make(map[string]map[string]any)
	userGroup := ""
	userId := c.GetInt("id")
	if userId > 0 {
		if user, err := model.GetUserMetadataCache(userId); err == nil && user != nil {
			userGroup = user.Group
			if siteID == 0 && user.SiteId > 0 {
				siteID = user.SiteId
			}
		}
	}
	siteAllowed := service.NewSiteGroupAllowance(siteID)
	groupRatios := make(map[string]float64)
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		groupName = strings.TrimSpace(groupName)
		if groupName == "" || groupName == "auto" {
			continue
		}
		if !siteAllowed(groupName) {
			continue
		}
		groupRatios[groupName] = service.GetUserGroupRatio(userGroup, groupName)
	}
	rawGroupRatios := make(map[string]float64, len(groupRatios))
	for k, v := range groupRatios {
		rawGroupRatios[k] = v
	}
	if err := service.AdtyApplySitePricing(c, groupRatios); err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, err)
		return
	}
	if _, err := applyPricingTeamMultiplier(c, userId, siteID, rawGroupRatios, groupRatios, nil); err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, err)
		return
	}
	for groupName, ratio := range groupRatios {
		usableGroups[groupName] = map[string]any{
			"ratio": ratio,
			"desc":  setting.GetUsableGroupDescription(groupName),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}
