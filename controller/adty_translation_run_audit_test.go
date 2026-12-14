package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Running a translation by hand spends the translation quota and can replace the
// stored text of any entry, so it has to leave an audit record the way retrying,
// completing and editing a translation do.
func TestManualTranslationRunIsAudited(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/translation/run",
		strings.NewReader(`{"object_key":"notice:manual","source":""}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.RemoteAddr = "203.0.113.9:40000"
	rootAuth.apply(c, "")
	PostAdtyTranslationRun(c)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var audit model.AuditLog
	require.NoError(t, db.Where("action = ?", "adty.translation.run").Order("id DESC").First(&audit).Error,
		"a manual translation run must be audited")
	assert.Equal(t, "203.0.113.9", audit.Ip)
	assert.Contains(t, audit.Content, "notice:manual")
}
