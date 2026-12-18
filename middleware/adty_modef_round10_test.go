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

func TestModeF_R10_03_TryUserAuthDowngradesArchivedOwnerPATAndForcedReset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMain, prevLog := common.MainDatabaseType(), common.LogDatabaseType()
	prevRedis, prevRDB := common.RedisEnabled, common.RDB
	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.RDB = nil
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.SetDatabaseTypes(prevMain, prevLog)
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		_ = sqlDB.Close()
	})

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserAccessToken{},
		&model.AdtySite{},
		&model.AuditIntent{},
		&model.AuditLog{},
	))

	createPAT := func(userID int, raw string) model.UserAccessToken {
		tok := model.UserAccessToken{
			UserId:       userID,
			Name:         "test-pat",
			TokenHash:    model.AccessTokenFingerprint(raw),
			TokenHint:    model.AccessTokenHint(raw),
			ScopeVersion: model.AccessTokenScopeVersion,
			ExpiresAt:    common.GetTimestamp() + 3600,
		}
		require.NoError(t, tok.SetScopes([]string{"profile:read"}))
		require.NoError(t, db.Create(&tok).Error)
		return tok
	}

	// 1. Normal enabled user PAT authenticates on GET /api/pricing (TryUserAuth).
	normalUser := model.User{
		Username:    "r10-normal-user",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&normalUser).Error)
	normalRaw := model.AccessTokenPrefix + "normaluserpat000000000000000000001"
	createPAT(normalUser.Id, normalRaw)

	// 2. Archived-only site owner PAT MUST be downgraded to anonymous and NOT touched.
	archivedOwner := model.User{
		Username:    "r10-archived-owner",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&archivedOwner).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		OwnerUserId: archivedOwner.Id,
		Subdomain:   "r10-closed-site",
		Status:      model.AdtySiteStatusClosed,
	}).Error)
	archivedRaw := model.AccessTokenPrefix + "archivedownerpat000000000000000002"
	archivedPAT := createPAT(archivedOwner.Id, archivedRaw)

	// 3. MustChangePassword user PAT MUST be downgraded to anonymous.
	mustChangeUser := model.User{
		Username:           "r10-must-change",
		Role:               common.RoleCommonUser,
		Status:             common.UserStatusEnabled,
		Group:              "default",
		AuthVersion:        1,
		MustChangePassword: true,
	}
	require.NoError(t, db.Create(&mustChangeUser).Error)
	mustChangeRaw := model.AccessTokenPrefix + "mustchangepat000000000000000000003"
	mustChangePAT := createPAT(mustChangeUser.Id, mustChangeRaw)

	// 4. TwoFARebindRequired user PAT MUST be downgraded to anonymous.
	rebindUser := model.User{
		Username:            "r10-twofa-rebind",
		Role:                common.RoleCommonUser,
		Status:              common.UserStatusEnabled,
		Group:               "default",
		AuthVersion:         1,
		TwoFARebindRequired: true,
	}
	require.NoError(t, db.Create(&rebindUser).Error)
	rebindRaw := model.AccessTokenPrefix + "twofarebindpat00000000000000000004"
	rebindPAT := createPAT(rebindUser.Id, rebindRaw)

	router := gin.New()
	var seenUserID int
	var seenPAT bool
	router.GET("/api/pricing", TryUserAuth(), func(c *gin.Context) {
		seenUserID = c.GetInt("id")
		seenPAT = c.GetBool("use_access_token")
		c.Status(http.StatusOK)
	})

	call := func(raw string) *httptest.ResponseRecorder {
		seenUserID = 0
		seenPAT = false
		req := httptest.NewRequest(http.MethodGet, "https://www.example.test/api/pricing", nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Normal user PAT authenticates cleanly.
	rec := call(normalRaw)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, normalUser.Id, seenUserID)
	assert.True(t, seenPAT)

	// Archived site owner PAT stays anonymous and does NOT update last_used_at.
	rec = call(archivedRaw)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 0, seenUserID, "archived site owner PAT must be downgraded to anonymous in TryUserAuth")
	assert.False(t, seenPAT)
	var archivedAfter model.UserAccessToken
	require.NoError(t, db.First(&archivedAfter, archivedPAT.Id).Error)
	assert.Equal(t, int64(0), archivedAfter.LastUsedAt, "downgraded archived owner PAT must not be touched")

	// MustChangePassword PAT stays anonymous and is not touched.
	rec = call(mustChangeRaw)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 0, seenUserID, "must_change_password user must be downgraded to anonymous in TryUserAuth")
	assert.False(t, seenPAT)
	var mustChangeAfter model.UserAccessToken
	require.NoError(t, db.First(&mustChangeAfter, mustChangePAT.Id).Error)
	assert.Equal(t, int64(0), mustChangeAfter.LastUsedAt)

	// TwoFARebindRequired PAT stays anonymous and is not touched.
	rec = call(rebindRaw)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 0, seenUserID, "twofa_rebind_required user must be downgraded to anonymous in TryUserAuth")
	assert.False(t, seenPAT)
	var rebindAfter model.UserAccessToken
	require.NoError(t, db.First(&rebindAfter, rebindPAT.Id).Error)
	assert.Equal(t, int64(0), rebindAfter.LastUsedAt)
}
