package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func postLogin(t *testing.T, username string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/login",
		bytes.NewBufferString(`{"username":"`+username+`","password":"wrong-password"}`))
	Login(c)
	return rec
}

// heldSlots takes n in-flight password attempts for username, as concurrent
// requests that are still comparing a password would.
func heldSlots(t *testing.T, username string, n int) []*common.LoginAttempt {
	t.Helper()
	held := make([]*common.LoginAttempt, 0, n)
	for i := 0; i < n; i++ {
		attempt, ok := common.BeginLoginAttempt(username, 0, 0)
		require.True(t, ok)
		held = append(held, attempt)
	}
	return held
}

func TestLoginRefusesWithoutComparingWhenAttemptsAreAlreadyInFlight(t *testing.T) {
	setupEpayLifecycleTestDB(t)
	common.ResetLoginFailuresForTest()
	t.Cleanup(common.ResetLoginFailuresForTest)

	held := heldSlots(t, "inflight-user", common.LoginLockLimit)
	rec := postLogin(t, "inflight-user")
	assert.Contains(t, rec.Body.String(), `"success":false`)

	// A refused request never reached the password comparison, so it recorded
	// no failure: once the others finish, the full set of attempts is still there.
	for _, attempt := range held {
		attempt.Done()
	}
	assert.False(t, common.LoginLockedForSite("inflight-user", 0))
	again := heldSlots(t, "inflight-user", common.LoginLockLimit)
	for _, attempt := range again {
		attempt.Done()
	}
}

func TestLoginReturnsItsAttemptSlotAfterAWrongPassword(t *testing.T) {
	setupEpayLifecycleTestDB(t)
	common.ResetLoginFailuresForTest()
	t.Cleanup(common.ResetLoginFailuresForTest)

	// Each sequential wrong password leaves a counted failure but no slot behind,
	// so exactly LoginLockLimit of them are compared before the lock closes.
	for i := 0; i < common.LoginLockLimit; i++ {
		rec := postLogin(t, "sequential-user")
		assert.Contains(t, rec.Body.String(), `"success":false`)
	}
	assert.True(t, common.LoginLockedForSite("sequential-user", 0))
	_, ok := common.BeginLoginAttempt("sequential-user", 0, 0)
	assert.False(t, ok)
}
