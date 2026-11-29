package ratio_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// DecimalFromFloat converts a float64 setting at the storage or default-literal
// boundary. After that conversion, financial arithmetic must use the decimal
// authority rather than the original float.
func DecimalFromFloat(value float64) decimal.Decimal {
	return decimal.NewFromFloat(value)
}

// GetGroupRatioDecimal reads the decimal group-ratio authority. Missing names
// still default to 1, matching GetGroupRatio.
func GetGroupRatioDecimal(name string) decimal.Decimal {
	if ratio, ok := groupRatioStore.getDecimal(name); ok {
		return ratio
	}
	common.SysLog(common.LogText("group ratio not found: %s", name))
	return decimal.NewFromInt(1)
}

// GetGroupGroupRatioDecimal reads the decimal group-group ratio authority.
func GetGroupGroupRatioDecimal(userGroup, usingGroup string) (decimal.Decimal, bool) {
	return groupGroupRatioStore.getDecimal(userGroup, usingGroup)
}
