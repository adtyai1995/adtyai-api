package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetAdtyAdminSiteDebtRepayments(c *gin.Context) {
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	state, err := service.GetAdtyClosedSiteDebtState(id, c.GetInt("id"), c.GetHeader("Idempotency-Key"))
	if err != nil {
		if errors.Is(err, service.ErrVerificationForbidden) {
			common.ApiErrorStatus(c, http.StatusForbidden, err)
			return
		}
		writeAdtySiteWalletError(c, err)
		return
	}
	common.ApiSuccess(c, state)
}

func PostAdtyAdminSiteDebtRepayment(c *gin.Context) {
	id, ok := adtyPathId(c)
	if !ok {
		return
	}
	var request service.AdtyClosedSiteDebtRepaymentRequest
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if key := c.GetHeader("Idempotency-Key"); key != "" {
		request.IdempotencyKey = key
	}
	request, err := service.NormalizeAdtyDebtRepaymentRequest(request)
	if err != nil {
		writeAdtySiteWalletError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteDebtRepaymentOperation(id, request)) == nil {
		return
	}
	record, eventID, replayed, err := service.RecordAdtyClosedSiteDebtRepaymentWithAudit(id, c.GetInt("id"), request, c.ClientIP())
	if err != nil {
		if errors.Is(err, service.ErrVerificationForbidden) {
			common.ApiErrorStatus(c, http.StatusForbidden, err)
			return
		}
		writeAdtySiteWalletError(c, err)
		return
	}
	recordAdtyPreparedAudit(c, eventID, replayed)
	common.ApiSuccess(c, gin.H{"repayment": record, "replayed": replayed})
}
