package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound2P2_09_AdminSiteMarginCreditAndDebitForwardClientIP(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)
	now := time.Now().Unix()

	cfDiamond := decimal.RequireFromString("0.9")
	require.NoError(t, service.SaveAdtySiteTiers([]model.AdtySiteTier{
		{
			Code:            "diamond",
			Name:            "Diamond",
			MinPrincipalUSD: decimal.Zero,
			DepositUSD:      decimal.Zero,
			CostFactor:      &cfDiamond,
			Enabled:         true,
			SortOrder:       1,
		},
	}))

	owner := model.User{
		Username: "ctrl_margin_ip_owner",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&owner).Error)

	site := model.AdtySite{
		OwnerUserId:    owner.Id,
		Subdomain:      "ctrl-margin-ip",
		RootDomain:     "adtyai-fz.top",
		Status:         model.AdtySiteStatusActive,
		TierCode:       "diamond",
		TierMode:       service.AdtySiteTierModeAuto,
		TierCostFactor: &cfDiamond,
		CreatedAt:      now - 3600,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, service.EnsureAdtySiteWallets(site.Id))

	// 1. POST /api/adty/admin/sites/:id/margin forwards ClientIP to official audit.
	creditKey := "ctrl-ip-credit-1"
	creditBody, err := json.Marshal(map[string]any{
		"amount_usd":      "120",
		"reason":          "root credit with ip",
		"idempotency_key": creditKey,
	})
	require.NoError(t, err)
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/margin", strings.NewReader(string(creditBody)))
		c.Request.RemoteAddr = "203.0.113.77:51234"
		rootAuth.apply(c, rootAuth.issueProof(t, service.AdtyAdminSiteMarginOperation(site.Id, "120", "root credit with ip", creditKey)))
		PostAdtyAdminSiteMargin(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var audit model.AuditLog
		require.NoError(t, db.Where("action = ? AND object_id = ?", "margin.root_credit", strconv.Itoa(site.Id)).Order("id DESC").First(&audit).Error)
		assert.Equal(t, "203.0.113.77", audit.Ip)
	}

	// 2. POST /api/adty/admin/sites/:id/margin/debit forwards ClientIP to official audit.
	debitKey := "ctrl-ip-debit-1"
	debitBody, err := json.Marshal(map[string]any{
		"amount_usd":      "40",
		"reason":          "root debit with ip",
		"idempotency_key": debitKey,
	})
	require.NoError(t, err)
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/margin/debit", strings.NewReader(string(debitBody)))
		c.Request.RemoteAddr = "198.51.100.88:54321"
		rootAuth.apply(c, rootAuth.issueProof(t, service.AdtyAdminSiteMarginDebitOperation(site.Id, "40", "root debit with ip", debitKey)))
		PostAdtyAdminSiteMarginDebit(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var audit model.AuditLog
		require.NoError(t, db.Where("action = ? AND object_id = ?", "margin.root_debit", strconv.Itoa(site.Id)).Order("id DESC").First(&audit).Error)
		assert.Equal(t, "198.51.100.88", audit.Ip)
	}
}
