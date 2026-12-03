package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R6_P1_04_MidjourneyPollStripsBearerResolvesMultiKeyAndAppliesHeaderOverride(t *testing.T) {
	var gotSecret, gotAuth, gotCustom string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSecret = r.Header.Get("mj-api-secret")
		gotAuth = r.Header.Get("Authorization")
		gotCustom = r.Header.Get("X-Proxy-Tag")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Task{}))
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	overrideJSON := `{"Authorization":"Bearer {api_key}","X-Proxy-Tag":"mj-ok"}`
	ch := &model.Channel{
		Id:             99,
		Type:           constant.ChannelTypeMidjourney,
		Status:         common.ChannelStatusEnabled,
		Key:            "Bearer mj-key-1\nBearer mj-key-2",
		HeaderOverride: &overrideJSON,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
		},
	}

	// Verify Midjourney ChannelKey persists cleanly into Task.PrivateData.Key.
	mj := &model.Midjourney{
		UserId:     1,
		MjId:       "mj-r6-001",
		Action:     constant.MjActionImagine,
		Status:     "IN_PROGRESS",
		ChannelId:  ch.Id,
		ChannelKey: "Bearer mj-key-2",
	}
	require.NoError(t, mj.Insert())
	loaded := model.GetByOnlyMJId("mj-r6-001")
	require.NotNil(t, loaded)
	assert.Equal(t, "Bearer mj-key-2", loaded.ChannelKey)

	pollKey, err := service.ResolveTaskChannelPollKey(ch, loaded.ChannelKey)
	require.NoError(t, err)
	assert.Equal(t, "Bearer mj-key-2", pollKey)

	pollMidjourneyTaskBucket(
		context.Background(),
		ch,
		srv.URL+"/mj/task/list-by-condition",
		pollKey,
		[]string{loaded.MjId},
		map[string]*model.Midjourney{loaded.MjId: loaded},
	)

	assert.Equal(t, "mj-key-2", gotSecret, "mj-api-secret must strip Bearer prefix and never contain newlines")
	assert.Equal(t, "Bearer Bearer mj-key-2", gotAuth, "HeaderOverride {api_key} placeholder must be applied on poll")
	assert.Equal(t, "mj-ok", gotCustom, "custom HeaderOverride must be applied on poll")
}
