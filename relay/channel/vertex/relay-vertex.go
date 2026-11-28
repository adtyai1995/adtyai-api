package vertex

import "github.com/QuantumNous/new-api/common"

func GetModelRegion(other string, localModelName string) string {
	// if other is json string
	if common.IsJsonObject(other) {
		m, err := common.StrToMap(other)
		if err != nil {
			return other // return original if parsing fails
		}
		if val, ok := m[localModelName]; ok && val != nil {
			if region, ok := val.(string); ok {
				return region
			}
		}
		if v, ok := m["default"]; ok {
			if region, ok := v.(string); ok {
				return region
			}
		}
		return "global"
	}
	return other
}
