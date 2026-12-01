package service

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func GetUserUsableGroups(userGroup string) map[string]string {
	groupsCopy := setting.GetUserUsableGroupsCopy()
	for groupName := range ratio_setting.GetGroupRatioCopy() {
		if groupName == "" || groupName == "auto" {
			continue
		}
		if _, ok := groupsCopy[groupName]; !ok {
			groupsCopy[groupName] = setting.GetUsableGroupDescription(groupName)
		}
	}
	deletedGroups := map[string]struct{}{}
	if model.DB != nil {
		if allGroups, err := model.ListAdtyGroups(true); err == nil {
			for _, g := range allGroups {
				id := strings.TrimSpace(g.ID)
				if id == "" || id == "auto" {
					continue
				}
				if g.Deleted() {
					deletedGroups[id] = struct{}{}
					delete(groupsCopy, id)
					continue
				}
				label := g.DisplayDesc()
				if existing, ok := groupsCopy[id]; !ok || strings.TrimSpace(existing) == "" || existing == id {
					groupsCopy[id] = label
				}
			}
		}
	}
	if userGroup != "" {
		if _, deleted := deletedGroups[userGroup]; !deleted {
			// 如果userGroup不在UserUsableGroups中，返回UserUsableGroups + userGroup。
			// 描述是英文源文本，由 web 控制台翻译；管理员配置的描述原样显示。
			if _, ok := groupsCopy[userGroup]; !ok {
				groupsCopy[userGroup] = "User group"
			}
		}
	}
	return groupsCopy
}

func IsUserSelectableGroup(userGroup, groupName string) bool {
	if groupName == "" || groupName == "auto" {
		return false
	}
	return ratio_setting.ContainsGroupRatio(groupName)
}

// GetUserGroupRatio 获取用户使用某个分组的倍率
// userGroup 用户分组
// group 需要获取倍率的分组
func GetUserGroupRatio(userGroup, group string) float64 {
	return ratio_setting.GetGroupRatio(group)
}
