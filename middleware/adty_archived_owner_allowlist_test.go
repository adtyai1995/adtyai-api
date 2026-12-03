package middleware

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestArchivedOwnerAllowlistKeepsFiveCapabilities(t *testing.T) {
	allowed := []struct{ method, path string }{
		{http.MethodGet, "/api/adty/site/wallets"},
		{http.MethodPut, "/api/user/self"},
		{http.MethodPost, "/api/user/2fa/setup"},
		{http.MethodPost, "/api/adty/site/withdrawals"},
		{http.MethodPost, "/api/adty/site/margin-refunds"},
		{http.MethodDelete, "/api/adty/site/domains/12"},
		{http.MethodGet, "/api/adty/site/settlement-sheets"},
		{http.MethodGet, "/api/adty/site/orders"},
	}
	for _, item := range allowed {
		assert.True(t, adtyArchivedOwnerPathAllowed(item.method, item.path, item.path), item.method+" "+item.path)
	}

	denied := []struct{ method, path string }{
		{http.MethodGet, "/api/user/self/groups"},
		{http.MethodPut, "/api/user/setting"},
		{http.MethodGet, "/api/adty/notifications"},
		{http.MethodGet, "/api/adty/badges"},
		{http.MethodGet, "/api/adty/workspace"},
		{http.MethodGet, "/api/adty/site/stats"},
		{http.MethodGet, "/api/adty/site/export"},
		{http.MethodGet, "/api/adty/site/self"},
		{http.MethodPost, "/api/adty/notifications/read"},
		{http.MethodPost, "/api/adty/notifications/hide"},
		{http.MethodPost, "/api/adty/notifications/todo/complete"},
		{http.MethodPost, "/api/adty/badges/seen"},
	}
	for _, item := range denied {
		assert.False(t, adtyArchivedOwnerPathAllowed(item.method, item.path, item.path), item.method+" "+item.path)
	}
}
