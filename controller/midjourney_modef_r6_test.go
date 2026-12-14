package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestMidjourneyPollingRotatesPastAFullPage(t *testing.T) {
	var dialector gorm.Dialector = sqlite.Open(":memory:")
	if dsn := os.Getenv("ADTY_TEST_PG18_DSN"); dsn != "" {
		admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		adminSQL, err := admin.DB()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
		var version int
		require.NoError(t, admin.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		t.Logf("PostgreSQL server_version_num=%d", version)
		schema := fmt.Sprintf("mj_poll_page_%d", time.Now().UnixNano())
		require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
		parsed, err := url.Parse(dsn)
		require.NoError(t, err)
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		dialector = postgres.Open(parsed.String())
	}
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Task{}, &model.Channel{}))
	priorDB, priorCache := model.DB, common.MemoryCacheEnabled
	model.DB, common.MemoryCacheEnabled = db, false
	t.Cleanup(func() { model.DB, common.MemoryCacheEnabled = priorDB, priorCache })
	var batches [][]string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			IDs []string `json:"ids"`
		}
		if err := common.DecodeJson(r.Body, &request); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		batches = append(batches, request.IDs)
		for _, id := range request.IDs {
			if id == "tail" {
				_, _ = w.Write([]byte(`[{"id":"tail","status":"SUCCESS","progress":"100%","imageUrl":"https://example.invalid/tail.png"}]`))
				return
			}
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{Type: constant.ChannelTypeMidjourney, Status: common.ChannelStatusEnabled, Key: "synthetic-key", BaseURL: &upstream.URL}
	require.NoError(t, db.Create(&channel).Error)
	rows := make([]model.Task, 1001)
	for i := range rows {
		rows[i] = model.Task{Platform: constant.TaskPlatformMidjourney, TaskID: fmt.Sprintf("waiting-%04d", i), ChannelId: channel.Id, Status: model.TaskStatusInProgress, Progress: "10%", SubmitTime: time.Now().UnixMilli()}
	}
	rows[1000].TaskID = "tail"
	require.NoError(t, db.CreateInBatches(&rows, 200).Error)
	runMidjourneyTaskUpdateOnce(context.Background(), nil)
	require.Len(t, batches, 1)
	require.Len(t, batches[0], 1000)
	arrival := model.Task{Platform: constant.TaskPlatformMidjourney, TaskID: "later-arrival", ChannelId: channel.Id, Status: model.TaskStatusInProgress, Progress: "10%", SubmitTime: time.Now().UnixMilli()}
	require.NoError(t, db.Create(&arrival).Error)
	runMidjourneyTaskUpdateOnce(context.Background(), nil)
	require.Len(t, batches, 2)
	assert.Equal(t, []string{"tail"}, batches[1], "the persisted page must advance beyond the first 1000 tasks")
	var tail model.Task
	require.NoError(t, db.First(&tail, rows[1000].ID).Error)
	assert.Equal(t, model.TaskStatusSuccess, string(tail.Status), "the completed tail task must actually receive its result")
	runMidjourneyTaskUpdateOnce(context.Background(), nil)
	require.Len(t, batches, 3)
	assert.Equal(t, batches[0], batches[2], "new arrivals cannot prevent a sweep from wrapping to older tasks")
}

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

func TestMidjourneyPollReplyCannotTouchTasksOutsideItsRequestBatch(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	prior := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prior
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	requested := &model.Midjourney{UserId: 1, ChannelId: 11, MjId: "requested", Status: "IN_PROGRESS", Progress: "10%", Code: 1, SubmitTime: time.Now().UnixMilli()}
	foreign := &model.Midjourney{UserId: 2, ChannelId: 22, MjId: "foreign", Status: "IN_PROGRESS", Progress: "10%", Code: 1, SubmitTime: time.Now().UnixMilli()}
	require.NoError(t, requested.Insert())
	require.NoError(t, foreign.Insert())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"foreign","status":"FAILURE","progress":"100%","failReason":"wrong task"}]`))
	}))
	t.Cleanup(srv.Close)
	channel := &model.Channel{Id: 11, Key: "key-a", BaseURL: common.GetPointer(srv.URL)}

	pollMidjourneyTaskBucket(context.Background(), channel, srv.URL, "key-a", []string{"requested"},
		map[string]*model.Midjourney{"requested": requested, "foreign": foreign})

	got := model.GetMidjourneyByRowAndMJId(foreign.Id, foreign.MjId)
	require.NotNil(t, got)
	assert.Equal(t, "IN_PROGRESS", got.Status, "an upstream reply must not select a task outside this channel and request batch")
	assert.Equal(t, "10%", got.Progress)
}

// A progress note on a task the upstream still reports as running must not finish the task:
// finishing it refunds the pre-charge while the upstream may still draw and bill the image.
// Only an upstream status of FAILURE ends and refunds a task.
func TestMidjourneyPollOnlyUpstreamFailureEndsATask(t *testing.T) {
	cases := []struct {
		name       string
		reply      string
		wantStatus string
		wantDone   bool
	}{
		{"running with a note stays running", `[{"id":"t","status":"IN_PROGRESS","progress":"40%","failReason":"slow queue, retrying"}]`, "IN_PROGRESS", false},
		{"submitted with a note stays submitted", `[{"id":"t","status":"SUBMITTED","progress":"","failReason":"waiting for a slot"}]`, "SUBMITTED", false},
		{"upstream FAILURE ends the task", `[{"id":"t","status":"FAILURE","progress":"0%","failReason":"banned prompt"}]`, "FAILURE", true},
		{"upstream SUCCESS stays a success", `[{"id":"t","status":"SUCCESS","progress":"100%","imageUrl":"https://img.example/1.png"}]`, "SUCCESS", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			require.NoError(t, db.AutoMigrate(&model.Task{}))
			prior := model.DB
			model.DB = db
			t.Cleanup(func() {
				model.DB = prior
				if sqlDB, e := db.DB(); e == nil {
					_ = sqlDB.Close()
				}
			})
			task := &model.Midjourney{UserId: 1, ChannelId: 11, MjId: "t", Status: "IN_PROGRESS", Progress: "10%", Code: 1, SubmitTime: time.Now().UnixMilli()}
			require.NoError(t, task.Insert())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.reply))
			}))
			t.Cleanup(srv.Close)
			channel := &model.Channel{Id: 11, Key: "key-a", BaseURL: common.GetPointer(srv.URL)}

			pollMidjourneyTaskBucket(context.Background(), channel, srv.URL, "key-a", []string{"t"},
				map[string]*model.Midjourney{"t": task})

			got := model.GetMidjourneyByRowAndMJId(task.Id, task.MjId)
			require.NotNil(t, got)
			assert.Equal(t, tc.wantStatus, got.Status)
			if !tc.wantDone {
				assert.NotEqual(t, "100%", got.Progress, "a task the upstream still runs must not be marked finished")
			}
		})
	}
}

func TestMidjourneyDuplicateUpstreamIDsKeepTheirOwnChannelAndKey(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}, &model.Option{}))
	priorDB, priorCache := model.DB, common.MemoryCacheEnabled
	model.DB, common.MemoryCacheEnabled = db, false
	t.Cleanup(func() {
		model.DB, common.MemoryCacheEnabled = priorDB, priorCache
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	keys := make(map[int]string)
	makeServer := func(id int, image string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			keys[id] = r.Header.Get("mj-api-secret")
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "shared-upstream-id", "status": "SUCCESS", "progress": "100%", "imageUrl": image}})
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	a := makeServer(11, "https://a.example/image.png")
	b := makeServer(22, "https://b.example/image.png")
	channels := []model.Channel{
		{Id: 11, Type: constant.ChannelTypeMidjourney, Status: common.ChannelStatusEnabled, Key: "key-a", BaseURL: &a.URL},
		{Id: 22, Type: constant.ChannelTypeMidjourney, Status: common.ChannelStatusEnabled, Key: "key-b", BaseURL: &b.URL},
	}
	for i := range channels {
		require.NoError(t, db.Create(&channels[i]).Error)
	}
	tasks := []*model.Midjourney{
		{UserId: 1, ChannelId: 11, ChannelKey: "key-a", MjId: "shared-upstream-id", Status: "IN_PROGRESS", Progress: "10%", Code: 1, SubmitTime: time.Now().UnixMilli()},
		{UserId: 2, ChannelId: 22, ChannelKey: "key-b", MjId: "shared-upstream-id", Status: "IN_PROGRESS", Progress: "10%", Code: 1, SubmitTime: time.Now().UnixMilli()},
	}
	for _, task := range tasks {
		require.NoError(t, task.Insert())
	}

	runMidjourneyTaskUpdateOnce(context.Background(), nil)

	wantImages := []string{"https://a.example/image.png", "https://b.example/image.png"}
	for i, task := range tasks {
		got := model.GetMidjourneyByRowAndMJId(task.Id, task.MjId)
		require.NotNil(t, got)
		assert.Equal(t, "SUCCESS", got.Status)
		assert.Equal(t, wantImages[i], got.ImageUrl)
	}
	assert.Equal(t, map[int]string{11: "key-a", 22: "key-b"}, keys, "each channel must use the key recorded for its own local task")
}
