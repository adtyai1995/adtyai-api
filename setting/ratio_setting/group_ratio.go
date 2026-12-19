package ratio_setting

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

var defaultGroupRatio = map[string]float64{
	"default": 1,
	"vip":     1,
	"svip":    1,
}

var groupRatioMap = types.NewRWMap[string, float64]()
var groupRatioDecimals = types.NewRWMap[string, decimal.Decimal]()
var groupRatioStore = newRatioJSONMap(groupRatioMap, groupRatioDecimals)

var defaultGroupSpecialUsableGroup = map[string]map[string]string{}

type GroupRatioSetting struct {
	GroupRatio              *ratioJSONMap                           `json:"group_ratio"`
	GroupSpecialUsableGroup *types.RWMap[string, map[string]string] `json:"group_special_usable_group"`
}

var groupRatioSetting GroupRatioSetting

func init() {
	groupSpecialUsableGroup := types.NewRWMap[string, map[string]string]()
	groupSpecialUsableGroup.AddAll(defaultGroupSpecialUsableGroup)

	groupRatioMap.AddAll(defaultGroupRatio)
	groupRatioStore.syncFromFloats()

	groupRatioSetting = GroupRatioSetting{
		GroupSpecialUsableGroup: groupSpecialUsableGroup,
		GroupRatio:              groupRatioStore,
	}

	config.GlobalConfig.Register("group_ratio_setting", &groupRatioSetting)
}

func GetGroupRatioSetting() *GroupRatioSetting {
	return &groupRatioSetting
}

func GetGroupRatioCopy() map[string]float64 {
	return groupRatioMap.ReadAll()
}

func ContainsGroupRatio(name string) bool {
	_, ok := groupRatioMap.Get(name)
	return ok
}

func GroupRatio2JSONString() string {
	return groupRatioStore.marshalDecimalJSONString()
}

func UpdateGroupRatioByJSONString(jsonStr string) error {
	return groupRatioStore.loadJSON(jsonStr)
}

func GetGroupRatio(name string) float64 {
	ratio, ok := groupRatioMap.Get(name)
	if !ok {
		common.SysLog(common.LogText("group ratio not found: %s", name))
		return 1
	}
	return ratio
}

func CheckGroupRatio(jsonStr string) error {
	if err := common.ValidateJSONNoDuplicateOrFoldedKeys([]byte(jsonStr), nil); err != nil {
		return err
	}
	checkGroupRatio, err := parseDecimalObject(jsonStr)
	if err != nil {
		return err
	}
	for name, ratio := range checkGroupRatio {
		if name == "" || name != strings.TrimSpace(name) {
			return common.NewMessage("Invalid parameters")
		}
		if ratio.IsNegative() {
			return errors.New("group ratio must be not less than 0: " + name)
		}
	}
	return nil
}
