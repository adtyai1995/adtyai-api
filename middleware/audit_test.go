package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFullReadAuditQueueFallsBackToDurableWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.AuditIntent{}))
	oldDB, oldLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
	asyncAuditMu.Lock()
	oldQueue, oldClosed := asyncAuditQueue, asyncAuditClosed
	asyncAuditQueue, asyncAuditClosed = make(chan asyncAuditJob, 1), false
	asyncAuditQueue <- asyncAuditJob{}
	asyncAuditMu.Unlock()
	t.Cleanup(func() {
		asyncAuditMu.Lock()
		asyncAuditQueue, asyncAuditClosed = oldQueue, oldClosed
		asyncAuditMu.Unlock()
	})
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/user/self", nil)
	record := model.OfficialAuditWrite{
		UserId: 1, ActorRole: common.RoleRootUser, Username: "audit-reader", Action: "access_token.request",
		Category: model.AuditCategoryAccessToken, EventId: "full-queue-read", AuthMethod: "access_token",
		Status: http.StatusOK, Success: true, Result: model.AuditResultSuccess,
		SiteID: model.OfficialAuditSiteIDPointer(0), ObjectType: "user", ObjectID: "1",
	}
	if !enqueueAsyncAudit(c, "access token request", 1, record.Action, record) {
		writeAuditOrLogFailure(c, "access token request", 1, record.Action, record)
	}
	var logs []model.AuditLog
	require.NoError(t, db.Where("event_id = ?", record.EventId).Find(&logs).Error)
	require.Len(t, logs, 1, "a full queue must not silently discard an authenticated read audit")
	assert.Equal(t, "access_token.request", logs[0].Action)
}
