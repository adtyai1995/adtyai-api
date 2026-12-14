package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdtySiteSettingsCommit(t *testing.T) {
	checkAdtySiteSettingsCommit(t, setupR37LegalTest(t).db)
}

func TestAdtySiteSettingsCommitPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AdtySite{}, &model.AdtySiteDomain{}, &model.Option{}, &model.AuditIntent{}, &model.AuditLog{}))
	checkAdtySiteSettingsCommit(t, db)
}

func checkAdtySiteSettingsCommit(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.AdtySitePrice{}, &model.AdtyGroup{}, &model.AdtyPaymentSceneConfig{}, &model.AdtyEpayChannel{}, &model.AdtyAnomalyDisposition{}, &model.AdtyOutboxDelivery{}))
	owner := model.User{Username: "settings_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	root := model.User{Username: "settings_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&root).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "settings", RootDomain: "shops.test", Status: model.AdtySiteStatusActive,
		Brand:     `{"chat_provider":"tawk","tawk_property_id":"p","tawk_widget_id":"w"}`,
		LegalDocs: `{"user_agreement":{"en":"Original terms"},"refund_policy":{"en":"Archive"}}`,
	}
	require.NoError(t, db.Create(&site).Error)
	self := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", owner.Id)
		c.Request = httptest.NewRequest(method, "/api/adty/site/self", strings.NewReader(body))
		if method == http.MethodPut {
			PutAdtyOwnerSite(c)
		} else {
			GetAdtyOwnerSite(c)
		}
		return w
	}
	t.Run("MixedLegalRetry", func(t *testing.T) {
		// Force both deliveries through the outbox, including any accidental extra intent.
		model.LOG_DB = nil
		t.Cleanup(func() { model.LOG_DB = db })
		result := self(http.MethodPut, `{"brand":{"chat_provider":"off"},"expected_brand":{"chat_provider":"tawk","tawk_property_id":"p","tawk_widget_id":"w","salesmartly_project":""},"legal_docs":{"user_agreement":{"zh-CN":"New terms"}}}`)
		model.LOG_DB = db
		decodeStatusResponse(t, result)
		var intents []model.AuditIntent
		require.NoError(t, db.Find(&intents).Error)
		assert.Len(t, intents, 2)
		for _, intent := range intents {
			require.NoError(t, model.DeliverAuditIntent(t.Context(), intent.EventID))
		}
		var logs []model.AuditLog
		require.NoError(t, db.Where("action = ?", "adty.site.legal_update").Find(&logs).Error)
		require.Len(t, logs, 1)
		rows, total, err := model.ListAdtySiteAudits(db, site.Id, "legal_update", 0, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.EqualValues(t, 1, total)
		assert.EqualValues(t, logs[0].Id, rows[0].Id)
		assert.JSONEq(t, `{"user_agreement_langs":["en"],"privacy_policy_langs":[]}`, rows[0].OldValue)
		assert.JSONEq(t, `{"user_agreement_langs":["zh-CN"],"privacy_policy_langs":[]}`, rows[0].NewValue)
	})
	for _, table := range []string{"adty_site_prices", "adty_site_domains"} {
		t.Run("OwnerReadback/"+table, func(t *testing.T) {
			fail := true
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("fail_"+table, func(q *gorm.DB) {
				if fail && q.Statement.Table == table {
					q.AddError(errors.New("details unavailable"))
				}
			}))
			t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove("fail_"+table)) })
			body := `{
                "brand":{"name":"  ` + table + `  ","chat_provider":"off"},
                "expected_brand":{"name":"","chat_provider":"tawk","tawk_property_id":"p","tawk_widget_id":"w","salesmartly_project":""},
                "seo_index":true,"home_page_content":" home ","legal_docs":{"privacy_policy":{"en":" Private "}}
            }`
			require.NoError(t, db.Model(&site).Update("brand", `{"chat_provider":"tawk","tawk_property_id":"p","tawk_widget_id":"w"}`).Error)
			saved := decodeStatusResponse(t, self(http.MethodPut, body))
			assert.Equal(t, true, saved["refresh_required"])
			assert.EqualValues(t, site.Id, saved["id"])
			assert.Subset(t, saved["brand"], map[string]any{"name": table, "chat_provider": "off"})
			assert.Equal(t, "home", saved["home_page_content"])
			assert.Equal(t, true, saved["seo_index"])
			assert.Equal(t, map[string]any{"user_agreement": map[string]any{}, "privacy_policy": map[string]any{"en": "Private"}}, saved["legal_docs"])
			assert.NotContains(t, saved, "domains")
			assert.NotContains(t, saved, "prices")
			assert.Contains(t, self(http.MethodGet, "").Body.String(), `"success":false`)
			assert.Contains(t, self(http.MethodPut, body).Body.String(), `Setting changed since editing began`)
			fail = false
			fresh := decodeStatusResponse(t, self(http.MethodGet, ""))
			assert.Equal(t, saved["brand"], fresh["brand"])
			assert.Contains(t, fresh, "prices")
			assert.Contains(t, fresh, "domains")
		})
	}
	t.Run("AdminMixedAudit", func(t *testing.T) {
		require.NoError(t, db.Model(&site).Updates(map[string]any{
			"brand": `{"chat_provider":"off","notice":"退款请提交工单"}`, "home_page_content": "Before", "seo_index": true,
			"contact_info": "Old contact", "allowed_groups": `["old"]`, "cost_factor": decimal.New(8, -1),
			"pending_cost_factor": decimal.New(9, -1), "pending_cost_factor_at": int64(1234),
		}).Error)
		contact, home, seo := " New contact ", " After ", false
		updated, eventID, err := service.AdjustAdtySiteWithAuditForActor(site.Id, root.Id, root.Role, false, service.AdtySiteAdjust{
			Brand:         map[string]string{"chat_provider": "tawk", "tawk_property_id": "p", "tawk_widget_id": "w"},
			ExpectedBrand: map[string]string{"chat_provider": "off", "tawk_property_id": "", "tawk_widget_id": "", "salesmartly_project": ""},
			SeoIndex:      &seo, HomePageContent: &home, ContactInfo: &contact, ClearAllowedGroups: true, ClearCostFactor: true,
		})
		require.NoError(t, err)
		require.NotNil(t, updated)
		assert.Nil(t, updated.CostFactor)
		assert.Nil(t, updated.PendingCostFactor)
		var audit model.AuditLog
		require.NoError(t, db.Where("event_id = ?", eventID).First(&audit).Error)
		var before, after map[string]any
		require.NoError(t, common.UnmarshalJsonStr(audit.BeforeValue, &before))
		require.NoError(t, common.UnmarshalJsonStr(audit.AfterValue, &after))
		assert.Subset(t, before, map[string]any{"home_page_content": "Before", "seo_index": true, "contact_info": "Old contact", "allowed_groups": `["old"]`,
			"cost_factor": "0.8", "pending_cost_factor": "0.9", "pending_cost_factor_at": float64(1234)})
		assert.Subset(t, after, map[string]any{"home_page_content": "After", "seo_index": false, "contact_info": "New contact", "allowed_groups": "", "cost_factor": nil, "pending_cost_factor": nil, "pending_cost_factor_at": float64(0)})
		assert.Contains(t, before["brand"], "off")
		assert.Contains(t, after["brand"], "tawk")
	})
	t.Run("BlockedImmediateClose", func(t *testing.T) {
		require.NoError(t, db.Model(&site).Update("brand", `{"chat_provider":"tawk","tawk_property_id":"p","tawk_widget_id":"w","docs_url":"http://retired.test"}`).Error)
		require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{SiteId: site.Id, Kind: "other", Status: "open"}).Error)
		_, _, _, err := service.ScheduleAdtySiteCloseWithAudit(site.Id, root.Id, service.AdtySiteClosePlan{Immediate: true, Reason: "incident"})
		require.ErrorIs(t, err, service.ErrAdtySiteCloseBlocked)
		current, err := service.GetAdtySite(site.Id)
		require.NoError(t, err)
		require.Equal(t, model.AdtySiteStatusClosing, current.Status)
		// An unavailable follow-up site read must not turn a committed shutdown into a failed write.
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register("site_unavailable", func(q *gorm.DB) {
			if _, locked := q.Statement.ConnPool.(gorm.TxCommitter); !locked && q.Statement.Table == "adty_sites" {
				q.AddError(errors.New("site unavailable"))
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove("site_unavailable")) })
		updated, eventID, err := service.AdjustAdtySiteWithAuditForActor(site.Id, root.Id, root.Role, false, service.AdtySiteAdjust{
			Brand: map[string]string{"chat_provider": "off"}, Reason: "incident",
			ExpectedBrand: map[string]string{"chat_provider": "tawk", "tawk_property_id": "p", "tawk_widget_id": "w", "salesmartly_project": ""},
		})
		require.NoError(t, err)
		require.NotEmpty(t, eventID)
		assert.Equal(t, "off", service.AdtyBrandFor(updated).ChatProvider)
		assert.Equal(t, model.AdtySiteStatusClosing, updated.Status)
	})
}
