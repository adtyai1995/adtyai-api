package controller

import (
	"github.com/QuantumNous/new-api/common"
)

// 口令失败计数的实现在 common/login_lock.go：登录和别的「拿口令换凭据」的入口
// 必须共用同一份计数，否则后者就是绕开锁定的密码预言机（ISS-R4-0105）。
// 这里只保留 controller 里既有的名字，登录链路和它的测试不用改。

const adtyLoginFailureLimit = common.LoginLockLimit

func adtyLoginLockedUser(userID int) bool {
	return common.LoginLockedUser(userID)
}

func adtyRecordLoginFailureUser(userID int) error {
	return common.RecordLoginFailureUser(userID)
}

func adtyLoginLockedForSite(identifier string, siteID int) bool {
	return common.LoginLockedForSite(identifier, siteID)
}

func adtyRecordLoginFailureForSite(identifier string, siteID int) error {
	return common.RecordLoginFailureForSite(identifier, siteID)
}

func adtyClearLoginFailuresForSite(identifier string, siteID int) {
	common.ClearLoginFailuresForSite(identifier, siteID)
}

// adtyBeginLoginAttempt reserves an in-flight password attempt before the
// password is checked, so concurrent requests cannot all pass the lock check
// before the first failure is counted.
func adtyBeginLoginAttempt(identifier string, siteID int, userID int) (*common.LoginAttempt, bool) {
	return common.BeginLoginAttempt(identifier, siteID, userID)
}

func adtyLoginFailureResponse() *common.Message {
	return common.NewMessage("Username or password is incorrect, or user has been banned")
}
