package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound7P2_03_SubsiteNoticeTemplateSystemNameWhiteLabel(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.AdtySite{}, &model.AuditLog{}, &model.AuditIntent{})
	origName := common.SystemName
	common.SystemName = "ADTY AI"
	t.Cleanup(func() { common.SystemName = origName })

	store := map[string]AdtyBilingualNoticeTemplate{
		"quota_exceed": {
			Key:       "quota_exceed",
			Category:  "quota",
			TitleZh:   "{{SystemName}} 余额不足",
			ContentZh: "您的 {{SystemName}} 账户余额为 {{1}}，低于阈值 {{2}}。",
			TitleEn:   "{{SystemName}} Low Balance",
			ContentEn: "Your {{SystemName}} balance is {{1}}, below {{2}}.",
			Revision:  2,
		},
	}
	encoded, err := common.Marshal(store)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Option{Key: adtyStoreNoticeTemplatesKey, Value: string(encoded)}).Error)

	subsite := &model.AdtySite{Id: 991, Subdomain: "acme", Brand: `{"name":"AcmeAI"}`, Status: model.AdtySiteStatusActive}
	subj, content := ResolveAdtyNoticeTemplateForSiteNotify(subsite, "quota_exceed", "zh-CN", "def", "", []any{"$1.00", "$5.00"})
	assert.Equal(t, "AcmeAI 余额不足", subj)
	assert.Equal(t, "您的 AcmeAI 账户余额为 $1.00，低于阈值 $5.00。", content)
	assert.NotContains(t, content, "ADTY AI")

	// Main site still resolves to main-site SystemName.
	mainSubj, mainContent := ResolveAdtyNoticeTemplateForSiteNotify(nil, "quota_exceed", "en", "def", "", []any{"$1.00", "$5.00"})
	assert.Equal(t, "ADTY AI Low Balance", mainSubj)
	assert.Equal(t, "Your ADTY AI balance is $1.00, below $5.00.", mainContent)
}
