package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_09_ChannelSatisfyRejectsInvalidRoutingConfig(t *testing.T) {
	db := setupB2ModelTestDB(t, &Channel{}, &Ability{})
	oldMem := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = oldMem })

	// Enabled channel missing ChannelSource & SupplyCostMultiplier -> invalid routing config.
	ch := Channel{
		Name:   "invalid-routing",
		Type:   1,
		Status: common.ChannelStatusEnabled,
		Models: "gpt-4o",
		Group:  "default",
	}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&Ability{
		Group:     "default",
		Model:     "gpt-4o",
		ChannelId: ch.Id,
		Enabled:   true,
	}).Error)

	assert.False(t, IsChannelEnabledForGroupModel("default", "gpt-4o", ch.Id),
		"channel with invalid routing configuration must be rejected by IsChannelEnabledForGroupModel")
}

func TestModeF_P2_12_GrokViolationDeductionAmountValidation(t *testing.T) {
	assert.Error(t, validateOptionValue("grok.violation_deduction_amount", "-0.05"))
	assert.Error(t, validateOptionValue("grok.violation_deduction_amount", "NaN"))
	assert.Error(t, validateOptionValue("grok.violation_deduction_amount", "Inf"))
	assert.Error(t, validateOptionValue("grok.violation_deduction_amount", "not-a-number"))
	assert.Error(t, validateOptionValue("grok.violation_deduction_amount", "1e20"))
	assert.Error(t, validateOptionValue("grok.violation_deduction_amount", "100.01"))
	assert.NoError(t, validateOptionValue("grok.violation_deduction_amount", "0"))
	assert.NoError(t, validateOptionValue("grok.violation_deduction_amount", "0.05"))
	assert.NoError(t, validateOptionValue("grok.violation_deduction_amount", "100"))
}
