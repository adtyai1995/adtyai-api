package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetAdtyProbeModelsByGroup(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.AdtyGroup{}))
	for _, id := range []string{"mixed", "azure", "empty"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{}, Descs: model.AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&model.Channel{Group: "mixed,azure", Models: "shared,exclusive", Type: constant.ChannelTypeAzure}).Error)
	require.NoError(t, db.Create(&model.Channel{Group: "mixed,absent", Models: "shared, chat,shared", Type: constant.ChannelTypeOpenAI}).Error)

	const assigned = `{"mixed":["chat","exclusive","shared"],"azure":["exclusive","shared"],"empty":[]}`
	const active = `{"mixed":["chat","shared"],"azure":[],"empty":[]}`
	for _, tc := range []struct{ query, data string }{
		{"", assigned},
		{"?include_active=true", `{"assigned":` + assigned + `,"active":` + active + `}`},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("role", common.RoleRootUser)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/uptime/probe/models"+tc.query, nil)
		GetAdtyProbeModelsByGroup(c)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true,"message":"","data":`+tc.data+`}`, rec.Body.String(), tc.query)
	}
}
