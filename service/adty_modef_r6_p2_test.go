package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R6_P2_01_TimedOutAutomatedDomainOrphanLookupAndFailClosed(t *testing.T) {
	t.Run("matching orphan hostname and turnstile removed before failing", func(t *testing.T) {
		db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
			rs.CloudflareAccountId = "acc-r6"
			rs.TurnstileWidgets = []adty_setting.ResellerTurnstileWidget{{Id: "tw-r6", SiteKey: "sk-r6"}}
			rs.TurnstileWidgetSecret = map[string]string{"tw-r6": "sec-r6"}
		})

		now := time.Now().UTC()
		dom := model.AdtySiteDomain{
			SiteId:            42,
			Hostname:          "orphan-match.example.com",
			Role:              model.AdtySiteDomainRoleSite,
			ManagedBy:         "owner",
			DesiredState:      "serve",
			Status:            model.AdtySiteDomainPending,
			CFHostnameId:      "",
			CFCreateStartedAt: now.Add(-73 * time.Hour).Unix(),
			Generation:        2,
			LeaseToken:        "lease-match",
			LeaseUntil:        now.Add(5 * time.Minute).Unix(),
		}
		require.NoError(t, db.Create(&dom).Error)
		require.NoError(t, model.AppendAdtyDomainCloudResource(db, dom.Id, model.AdtyDomainCloudResource{
			DomainId:   dom.Id,
			Generation: adtyCustomHostnameGeneration(&dom),
			Zone:       "zone-adtyaicf",
			Hostname:   dom.Hostname,
			ResourceID: "pending:match",
			CreatedAt:  now.Unix(),
		}))

		var (
			mu                sync.Mutex
			deletedHostnameID string
			turnstileUpdated  bool
			turnstileDomains  []string
		)
		cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/custom_hostnames"):
				writeJSON(w, map[string]any{
					"success": true,
					"result": []map[string]any{{
						"id":       "cf-orphan-999",
						"hostname": dom.Hostname,
						"status":   "pending",
						"custom_metadata": map[string]string{
							"site_id":         strconv.Itoa(dom.SiteId),
							"adty_domain_id":  strconv.Itoa(dom.Id),
							"adty_generation": adtyCustomHostnameGeneration(&dom),
						},
					}},
				})
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/challenges/widgets/tw-r6"):
				writeJSON(w, map[string]any{
					"success": true,
					"result": map[string]any{
						"sitekey": "tw-r6",
						"name":    "default",
						"mode":    "managed",
						"domains": []string{"keep.example.com", dom.Hostname},
					},
				})
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/challenges/widgets/tw-r6"):
				var body struct {
					Domains []string `json:"domains"`
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				mu.Lock()
				turnstileUpdated = true
				turnstileDomains = body.Domains
				mu.Unlock()
				writeJSON(w, map[string]any{
					"success": true,
					"result": map[string]any{
						"sitekey": "tw-r6",
						"domains": body.Domains,
					},
				})
			case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/custom_hostnames/cf-orphan-999"):
				mu.Lock()
				deletedHostnameID = "cf-orphan-999"
				mu.Unlock()
				writeJSON(w, map[string]any{"success": true, "result": map[string]any{"id": "cf-orphan-999"}})
			default:
				t.Errorf("unexpected CF request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(cfSrv.Close)

		AdtyCloudflare = &AdtyCloudflareClient{
			BaseURL: cfSrv.URL,
			HTTP:    cfSrv.Client(),
			Token:   func() string { return "cf-test-token" },
		}

		changed, err := adtyFailTimedOutAutomatedCustomDomain(context.Background(), &dom, nil, now)
		require.NoError(t, err)
		assert.True(t, changed)

		mu.Lock()
		assert.Equal(t, "cf-orphan-999", deletedHostnameID, "matching orphan CF hostname must be deleted")
		assert.True(t, turnstileUpdated, "Turnstile domain must be removed even when row.TurnstileWidget is empty")
		assert.Equal(t, []string{"keep.example.com"}, turnstileDomains)
		mu.Unlock()

		var reloaded model.AdtySiteDomain
		require.NoError(t, db.First(&reloaded, dom.Id).Error)
		assert.Equal(t, model.AdtySiteDomainFailed, reloaded.Status)
		assert.Equal(t, int64(0), reloaded.CFCreateStartedAt)
		assert.Empty(t, reloaded.CloudResources)
	})

	t.Run("unmatched remote hostname fails closed and preserves pending journal", func(t *testing.T) {
		db := setupEdgeTestEnv(t, nil)
		now := time.Now().UTC()
		dom := model.AdtySiteDomain{
			SiteId:            43,
			Hostname:          "orphan-conflict.example.com",
			Role:              model.AdtySiteDomainRoleSite,
			ManagedBy:         "owner",
			DesiredState:      "serve",
			Status:            model.AdtySiteDomainPending,
			CFHostnameId:      "",
			CFCreateStartedAt: now.Add(-73 * time.Hour).Unix(),
			Generation:        3,
			LeaseToken:        "lease-conflict",
			LeaseUntil:        now.Add(5 * time.Minute).Unix(),
		}
		require.NoError(t, db.Create(&dom).Error)
		require.NoError(t, model.AppendAdtyDomainCloudResource(db, dom.Id, model.AdtyDomainCloudResource{
			DomainId:   dom.Id,
			Generation: adtyCustomHostnameGeneration(&dom),
			Zone:       "zone-adtyaicf",
			Hostname:   dom.Hostname,
			ResourceID: "pending:conflict",
			CreatedAt:  now.Unix(),
		}))

		deleteCalled := false
		cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/custom_hostnames"):
				writeJSON(w, map[string]any{
					"success": true,
					"result": []map[string]any{{
						"id":       "cf-other-site",
						"hostname": dom.Hostname,
						"status":   "active",
						"custom_metadata": map[string]string{
							"site_id":         "9999",
							"adty_domain_id":  "9999",
							"adty_generation": "1",
						},
					}},
				})
			case r.Method == http.MethodDelete:
				deleteCalled = true
				w.WriteHeader(http.StatusInternalServerError)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(cfSrv.Close)

		AdtyCloudflare = &AdtyCloudflareClient{
			BaseURL: cfSrv.URL,
			HTTP:    cfSrv.Client(),
			Token:   func() string { return "cf-test-token" },
		}

		changed, err := adtyFailTimedOutAutomatedCustomDomain(context.Background(), &dom, nil, now)
		require.Error(t, err)
		assert.False(t, changed)
		assert.False(t, deleteCalled, "unmatched remote hostname must never be deleted")

		var reloaded model.AdtySiteDomain
		require.NoError(t, db.First(&reloaded, dom.Id).Error)
		assert.Equal(t, model.AdtySiteDomainPending, reloaded.Status, "domain must stay pending for reconciliation")
		assert.NotZero(t, reloaded.CFCreateStartedAt, "cf_create_started_at must stay preserved")
		assert.Len(t, reloaded.CloudResources, 1, "cloud resource journal must stay intact on fail-closed")
	})
}

func TestModeF_R6_P2_02_PartnerApprovalEmailUsesSignInRoute(t *testing.T) {
	db, mails, mailMu := setupPartnerV2TestDB(t)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.enabled":      "true",
		"adty_reseller_setting.root_domains": `["partner-r6.example.com"]`,
	}))
	seedPartnerV2ThreeTiers(t)

	root := &model.User{
		Username: "r6_root",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
		SiteId:   0,
	}
	require.NoError(t, db.Create(root).Error)

	lead, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName:      "R6 Partner",
		ContactChannel:   "telegram",
		ContactValue:     "@r6_partner",
		OwnerUsername:    "r6_site_owner",
		OwnerPassword:    "StrongPass#2026!",
		OwnerEmail:       "r6-owner@example.com",
		DesiredSubdomain: "r6-demo",
	}, "198.51.100.77", "")
	require.NoError(t, err)

	site, _, replayed, err := ApproveAdtyPartnerLeadWithAudit(lead.Id, root.Id, AdtyPartnerLeadApproveInput{
		ReviewNote:     "approved r6",
		IdempotencyKey: "approve-r6-p2-02",
	}, "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, replayed)
	require.NotNil(t, site)

	mailMu.Lock()
	defer mailMu.Unlock()
	require.NotEmpty(t, *mails)
	last := (*mails)[len(*mails)-1]
	assert.Equal(t, "r6-owner@example.com", last.To)
	assert.Contains(t, last.Content, "r6-demo.partner-r6.example.com/sign-in")
	assert.NotContains(t, last.Content, "/login")
}
