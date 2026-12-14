package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type adtyUserLedgerItem struct {
	model.AdtyBalanceLedger
	OperatorUsername string `json:"operator_username,omitempty"`
}

// GetAdtyUserLedger 分页列出一个用户的余额流水（任务 7.2，用户·查看）：退款、人工调额、佣金转余额。
func GetAdtyUserLedger(c *gin.Context) {
	userID, ok := adtyPathId(c)
	if !ok {
		return
	}
	myRole := c.GetInt("role")
	targetUser, err := model.GetUserByIdIncludingDeleted(userID, false)
	if err != nil || targetUser == nil {
		if myRole != common.RoleRootUser {
			common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("User not found"))
			return
		}
	} else if !canManageTargetRole(myRole, targetUser.Role) {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to access users of same or higher level"))
		return
	} else if myRole != common.RoleRootUser && targetUser.SiteId != 0 {
		// Site customers' orders and funds are hard-isolated from non-Root administrators (rules/03 §4).
		// Report the same "not found" an unknown user gets, so the id does not reveal who belongs to a site.
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("User not found"))
		return
	}
	pageInfo := common.GetPageQuery(c)
	// A non-Root administrator also loses whatever in a main-site user's history came from a site:
	// a customer inherited from a closed site keeps ledger rows tied to that site's orders.
	rows, total, err := model.ListAdtyLedgers(userID, pageInfo, myRole != common.RoleRootUser)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	opIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.OperatorId > 0 {
			opIDs = append(opIDs, row.OperatorId)
		}
	}
	names := loadAdtyUserDisplayMap(opIDs...)
	items := make([]adtyUserLedgerItem, len(rows))
	for i, row := range rows {
		items[i] = adtyUserLedgerItem{
			AdtyBalanceLedger: row,
			OperatorUsername:  names[row.OperatorId],
		}
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}
