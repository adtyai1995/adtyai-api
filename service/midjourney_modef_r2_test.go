package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestModeF_R2_P1_01_MidjourneyFreeModelRequiresPositiveBalance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.BillingOperation{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	zeroUser := &model.User{
		Id: 91001, Username: "mj_zero_bal", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Quota: 0,
	}
	posUser := &model.User{
		Id: 91002, Username: "mj_pos_bal", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Quota: 500000,
	}
	for _, u := range []*model.User{zeroUser, posUser} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %d: %v", u.Id, err)
		}
	}

	cZero, _ := gin.CreateTestContext(httptest.NewRecorder())
	cZero.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	zeroTask := &model.Midjourney{
		UserId:              zeroUser.Id,
		BillingOperationKey: "mj-r2-zero-free",
	}
	err = reserveMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, zeroTask, 0, cZero)
	if err == nil {
		t.Fatalf("R2-P1-01: expected zero-balance free/0x Midjourney task to be rejected")
	}

	cPos, _ := gin.CreateTestContext(httptest.NewRecorder())
	cPos.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	posTask := &model.Midjourney{
		UserId:              posUser.Id,
		BillingOperationKey: "mj-r2-pos-free",
	}
	if err := reserveMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, posTask, 0, cPos); err != nil {
		t.Fatalf("R2-P1-01: expected positive-balance free/0x Midjourney task to succeed, got %v", err)
	}
}
