package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelManagementSourceAndCost(t *testing.T) {
	db, _ := setupWave2ControlPlaneTestDB(t)
	const pool = model.ChannelSourceOfficialPool
	const relay = model.ChannelSourceUpstreamRelay
	cost := common.GetPointer[float64]
	tag := common.GetPointer[string]
	rows := []model.Channel{
		{Id: 1, Type: 1, Name: "match 1", Tag: tag("beta"), ChannelSource: pool, SupplyCostMultiplier: cost(0)},
		{Id: 2, Type: 2, Name: "match 2", Tag: tag("beta"), ChannelSource: pool, SupplyCostMultiplier: cost(0.8)},
		{Id: 3, Type: 1, Name: "match 3", Tag: tag("alpha"), ChannelSource: pool, SupplyCostMultiplier: cost(0.8)},
		{Id: 4, Type: 1, Name: "match 4", Tag: tag("beta"), ChannelSource: relay, SupplyCostMultiplier: cost(0.2)},
		{Id: 5, Type: 1, Name: "match 5", Tag: tag("beta"), ChannelSource: pool, Status: common.ChannelStatusAutoDisabled},
		{Id: 6, Type: 1, Name: "other", ChannelSource: pool},
		{Id: 7, Type: 1, Name: "legacy"},
		{Id: 8, Type: 2, Name: "legacy"},
		{Id: 9, Type: 1, Name: "other", Tag: tag("alpha"), ChannelSource: pool, Group: "another"},
	}
	for i := range rows {
		rows[i].Key = "private"
		if rows[i].Group == "" {
			rows[i].Group = "default"
		}
		rows[i].Models = "gpt-5"
	}
	require.NoError(t, db.Create(&rows).Error)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = 7").UpdateColumn("channel_source", nil).Error)
	for _, test := range []struct {
		query  string
		ids    []int
		total  int
		counts map[string]int
	}{
		{"?channel_source=official_pool&status=enabled", []int{6, 3, 2, 1}, 4, map[string]int{"1": 3, "2": 1}},
		{"?channel_source=missing", []int{8, 7}, 2, map[string]int{"1": 1, "2": 1}},
		{"?channel_source=official_pool&sort_by=supply_cost_multiplier&sort_order=asc&p=2&page_size=2", []int{2, 6}, 5, map[string]int{"1": 4, "2": 1}},
		{"/search?channel_source=official_pool&keyword=match&sort_by=supply_cost_multiplier&sort_order=desc", []int{3, 2, 1, 5}, 4, map[string]int{"1": 3, "2": 1}},
		{"/search?channel_source=official_pool&keyword=match&model=gpt-5&type=1&status=enabled&p=2&page_size=1", []int{1}, 2, map[string]int{"1": 2, "2": 1}},
		{"?tag_mode=true&channel_source=official_pool&status=enabled&page_size=1&sort_by=supply_cost_multiplier&sort_order=asc", []int{1, 2}, 2, map[string]int{"1": 2, "2": 1}},
		{"/search?tag_mode=true&channel_source=official_pool&status=enabled&keyword=match&p=2&page_size=1", []int{2, 1}, 2, map[string]int{"1": 2, "2": 1}},
		{"/search?tag_mode=true&channel_source=upstream_relay&keyword=match&type=1", []int{4}, 1, map[string]int{"1": 1}},
		{"/search?tag_mode=true&channel_source=official_pool&keyword=4", []int{}, 0, map[string]int{}},
		{"?channel_source=invalid", nil, 0, nil},
	} {
		t.Run(test.query, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/channel"+test.query+"&group=default", nil)
			if strings.HasPrefix(test.query, "/search") {
				SearchChannels(c)
			} else {
				GetAllChannels(c)
			}
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					Items  []model.Channel `json:"items"`
					Total  int             `json:"total"`
					Counts map[string]int  `json:"type_counts"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
			require.Equal(t, test.ids != nil, result.Success, rec.Body.String())
			if !result.Success {
				return
			}
			ids := make([]int, 0, len(result.Data.Items))
			for _, item := range result.Data.Items {
				ids = append(ids, item.Id)
				assert.Empty(t, item.Key)
			}
			assert.Equal(t, test.ids, ids)
			assert.Equal(t, test.total, result.Data.Total)
			assert.Equal(t, test.counts, result.Data.Counts)
		})
	}
}

func TestChannelManagementBackfillSource(t *testing.T) {
	db, auth := setupWave2ControlPlaneTestDB(t)
	rows := []model.Channel{
		{Id: 1, Name: "legacy", Group: "default", Models: "gpt-5", Key: "unchanged"},
		{Id: 2, Name: "free", Group: "default", Models: "gpt-5", SupplyCostMultiplier: common.GetPointer(0.0)},
		{Id: 3, Name: "configured", ChannelSource: model.ChannelSourceUpstreamRelay, SupplyCostMultiplier: common.GetPointer(0.75)},
	}
	require.NoError(t, db.Create(&rows).Error)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = 1").UpdateColumn("channel_source", nil).Error)
	for i := range rows[:2] {
		require.NoError(t, rows[i].AddAbilities(db))
	}
	post := func(body string, success bool) int {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/batch/source", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		auth.apply(c, "")
		BatchSetChannelSource(c)
		var result struct {
			Success bool `json:"success"`
			Data    int  `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		require.Equal(t, success, result.Success, rec.Body.String())
		return result.Data
	}
	for _, ids := range []string{"", "0", "-1", "1,1", "1,999", strings.Repeat("1,", 500) + "2"} {
		post(`{"ids":[`+ids+`],"channel_source":"official_pool"}`, false)
	}
	post(`{"ids":[1],"channel_source":"invalid"}`, false)
	post(`{"ids":[1],"channel_source":"official_pool","supply_cost_multiplier":1}`, false)
	post(`{"ids":[1],"channel_source":"official_pool","channel_source":"upstream_relay"}`, false)
	assert.Equal(t, 2, post(`{"ids":[3,1,2],"channel_source":"official_pool"}`, true))
	assert.Zero(t, post(`{"ids":[1,2],"channel_source":"upstream_relay"}`, true))
	var saved []model.Channel
	require.NoError(t, db.Order("id").Find(&saved).Error)
	require.Len(t, saved, 3)
	assert.Equal(t, model.ChannelSourceOfficialPool, saved[0].ChannelSource)
	assert.Nil(t, saved[0].SupplyCostMultiplier)
	assert.Equal(t, "unchanged", saved[0].Key)
	assert.Equal(t, common.ChannelStatusEnabled, saved[0].Status)
	assert.Equal(t, model.ChannelSourceUpstreamRelay, saved[2].ChannelSource)
	assert.Equal(t, rows[2].SupplyCostMultiplier, saved[2].SupplyCostMultiplier)
	eligible, err := model.SelectSatisfiedChannelsFromDB("default", "gpt-5", nil)
	require.NoError(t, err)
	require.Len(t, eligible, 1)
	assert.Equal(t, 2, eligible[0].Id)
	var audit model.AuditLog
	require.NoError(t, db.Where("action = ?", "channel.source_batch_set").First(&audit).Error)
	require.NotNil(t, audit.Other.Op)
	params, err := common.Marshal(audit.Other.Op.Params)
	require.NoError(t, err)
	assert.JSONEq(t, `{"channel_source":"official_pool","ids":[1,2],"count":2}`, string(params))
}
