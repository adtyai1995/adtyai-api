package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestAdtyCloudflareCustomMetadata1413Fallback(t *testing.T) {
	db := setupEdgeTestEnv(t, nil)

	var (
		mu         sync.Mutex
		postBodies []map[string]any
	)
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.True(t, strings.HasSuffix(r.URL.Path, "/custom_hostnames"))
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		mu.Lock()
		postBodies = append(postBodies, body)
		mu.Unlock()
		if _, hasMeta := body["custom_metadata"]; hasMeta {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{
				"success": false,
				"errors": []map[string]any{{
					"code":    1413,
					"message": "No custom metadata access has been allocated for this zone or account. If you're already a paid SSL for SaaS customer, please contact your Customer Success Manager for additional provisioning.",
				}},
			})
			return
		}
		writeJSON(w, map[string]any{
			"success": true,
			"result": map[string]any{
				"id":       "cf-fallback-1413",
				"hostname": body["hostname"],
				"status":   "pending",
				"ssl":      map[string]any{"status": "pending_validation"},
			},
		})
	}))
	t.Cleanup(cfSrv.Close)

	client := &AdtyCloudflareClient{
		BaseURL: cfSrv.URL,
		HTTP:    cfSrv.Client(),
		Token:   func() string { return "cf-test-token" },
	}
	dom := model.AdtySiteDomain{
		SiteId:       1,
		Hostname:     "api-s1.adtyai-fz.top",
		Role:         model.AdtySiteDomainRoleBaseURL,
		ManagedBy:    "platform",
		DesiredState: "serve",
		Status:       model.AdtySiteDomainPending,
	}
	require.NoError(t, db.Create(&dom).Error)

	created, err := client.createCustomHostname(context.Background(), "zone-adtyaicf", &dom)
	require.NoError(t, err)
	require.Equal(t, "cf-fallback-1413", created.Id)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, postBodies, 2, "must retry once without custom_metadata after HTTP 403 code 1413")
	assert.Contains(t, postBodies[0], "custom_metadata")
	assert.NotContains(t, postBodies[1], "custom_metadata")
}

func TestAdtyAliDNSFindUsesCombinationSearchModeAndNormalizesCNAME(t *testing.T) {
	var (
		mu         sync.Mutex
		lastParams map[string]string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		mu.Lock()
		lastParams = map[string]string{
			"Action":     r.Form.Get("Action"),
			"DomainName": r.Form.Get("DomainName"),
			"RRKeyWord":  r.Form.Get("RRKeyWord"),
			"Type":       r.Form.Get("Type"),
			"Line":       r.Form.Get("Line"),
			"SearchMode": r.Form.Get("SearchMode"),
		}
		mu.Unlock()
		writeJSON(w, map[string]any{
			"DomainRecords": map[string]any{
				"Record": []map[string]string{{
					"RecordId": "rec-norm-1",
					"RR":       "S2PBXM0XV5Y",
					"Type":     "CNAME",
					"Value":    "EDGE.ADTYAICF.TOP.",
					"Line":     "default",
				}},
			},
		})
	}))
	t.Cleanup(srv.Close)

	ali := &AdtyAliDNSClient{
		Endpoint:        srv.URL,
		HTTP:            srv.Client(),
		AccessKeyID:     "ali-id",
		AccessKeySecret: "ali-secret",
	}
	found, err := ali.Find(context.Background(), "adtyai-fz.top", AdtyDNSRecord{
		Type:  "CNAME",
		Name:  "s2pbxm0xv5y.adtyai-fz.top",
		Value: "edge.adtyaicf.top",
		Line:  "default",
	})
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, "rec-norm-1", found.ID)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "DescribeDomainRecords", lastParams["Action"])
	assert.Equal(t, "COMBINATION", lastParams["SearchMode"])
	assert.Equal(t, "s2pbxm0xv5y", lastParams["RRKeyWord"])
	assert.Equal(t, "CNAME", lastParams["Type"])
	assert.Equal(t, "default", lastParams["Line"])
}

func TestAdtyAdminRetryRepairsDeletedAliDNSAndQueuesMissingEdgeCert(t *testing.T) {
	db := setupEdgeTestEnv(t, nil)
	aliSrv, aliStore := newFakeAliDNSServer(t)
	AdtyAliDNS = func() *AdtyAliDNSClient {
		return &AdtyAliDNSClient{
			Endpoint:        aliSrv.URL,
			AccessKeyID:     "ali-id",
			AccessKeySecret: "ali-secret",
			HTTP:            aliSrv.Client(),
		}
	}

	oldDispatch := adtyDispatchEdgeCertRepair
	edgeDispatchCount := 0
	adtyDispatchEdgeCertRepair = func(fn func(context.Context)) {
		edgeDispatchCount++
	}
	t.Cleanup(func() { adtyDispatchEdgeCertRepair = oldDispatch })

	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "hostname="):
			writeJSON(w, map[string]any{"success": true, "result": []any{}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/custom_hostnames"):
			var body map[string]any
			_ = common.DecodeJson(r.Body, &body)
			if _, hasMeta := body["custom_metadata"]; hasMeta {
				w.WriteHeader(http.StatusForbidden)
				writeJSON(w, map[string]any{
					"success": false,
					"errors": []map[string]any{{
						"code":    1413,
						"message": "No custom metadata access has been allocated for this zone or account.",
					}},
				})
				return
			}
			writeJSON(w, map[string]any{
				"success": true,
				"result": map[string]any{
					"id":       "cf-repaired-site-1",
					"hostname": body["hostname"],
					"status":   "pending",
					"ssl":      map[string]any{"status": "pending_validation"},
				},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/custom_hostnames/cf-repaired-site-1"):
			writeJSON(w, map[string]any{
				"success": true,
				"result": map[string]any{
					"id":       "cf-repaired-site-1",
					"hostname": "s2pbxm0xv5y.adtyai-fz.top",
					"status":   "pending",
					"ssl":      map[string]any{"status": "pending_validation"},
					"ownership_verification": map[string]any{
						"name":  "_cf-custom-hostname.s2pbxm0xv5y.adtyai-fz.top",
						"type":  "txt",
						"value": "cf-txt-token-1",
					},
				},
			})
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

	site := model.AdtySite{
		OwnerUserId: 10,
		Subdomain:   "s2pbxm0xv5y",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, adtyAllocatePlatformDomainsTx(db, &site))

	var siteDom model.AdtySiteDomain
	require.NoError(t, db.Where("site_id = ? AND role = ?", site.Id, model.AdtySiteDomainRoleSite).First(&siteDom).Error)

	// Simulate old AliDNS records that were previously created and then manually deleted in the AliDNS console.
	staleRecords, _ := common.Marshal([]AdtyDNSRecord{
		{ID: "deleted-default-id", Type: "CNAME", Name: "s2pbxm0xv5y.adtyai-fz.top", Value: "edge.adtyaicf.top", Line: "default"},
		{ID: "deleted-internal-id", Type: "CNAME", Name: "s2pbxm0xv5y.adtyai-fz.top", Value: "cn.adtyaicf.top", Line: "internal"},
	})
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("id = ?", siteDom.Id).Updates(map[string]any{
		"dns_records":      string(staleRecords),
		"automation_state": "retry",
	}).Error)

	// 1) Background passive reconcile still fails closed without silently overwriting manual drift.
	err := RunAdtyDomainAutomationOnce(context.Background(), time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Managed DNS record is missing or changed")

	// 2) Explicit super-admin retry repairs the default CNAME, creates CF hostname via 1413 fallback,
	//    writes CF verification TXT, and queues missing *.adtyai-fz.top edge cert issuance.
	res, err := RetryAdtyDomainAutomationNow(context.Background(), siteDom.Id)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.True(t, res.Queued)
	assert.True(t, res.Executed)
	assert.True(t, res.EdgeCertQueued)
	assert.Equal(t, 1, edgeDispatchCount)
	require.NotNil(t, res.Domain)
	assert.Equal(t, "cf-repaired-site-1", res.Domain.CFHostnameId)
	assert.Equal(t, "validating", res.Domain.AutomationState)
	assert.Empty(t, res.Domain.LastError)

	aliStore.mu.Lock()
	var gotDefault, gotInternal, gotTXT bool
	for _, rec := range aliStore.records {
		if rec.Name == "s2pbxm0xv5y.adtyai-fz.top" && rec.Type == "CNAME" && rec.Line == "default" && rec.Value == "edge.adtyaicf.top" {
			gotDefault = true
		}
		if rec.Name == "s2pbxm0xv5y.adtyai-fz.top" && rec.Type == "CNAME" && rec.Line == "internal" && rec.Value == "cn.adtyaicf.top" {
			gotInternal = true
		}
		if rec.Name == "_cf-custom-hostname.s2pbxm0xv5y.adtyai-fz.top" && rec.Type == "TXT" && rec.Value == "cf-txt-token-1" {
			gotTXT = true
		}
	}
	aliStore.mu.Unlock()
	assert.True(t, gotDefault, "default CNAME should be recreated")
	assert.False(t, gotInternal, "admin repair must not send a pending domain to the Edge allowlist")
	assert.True(t, gotTXT, "Cloudflare verification TXT should be created")

	// 3) Once wildcard edge cert is ready and well within validity, retry does NOT re-queue edge cert issuance.
	require.NoError(t, db.Model(&model.AdtyEdgeCert{}).Where("cert_name = ?", "*.adtyai-fz.top").Updates(map[string]any{
		"status":        model.AdtyEdgeCertStatusReady,
		"cert_pem":      "-----BEGIN CERTIFICATE-----\nOK\n-----END CERTIFICATE-----",
		"key_encrypted": "enc-key",
		"environment":   model.AdtyEdgeACMEEnvProduction,
		"not_after":     time.Now().Add(80 * 24 * time.Hour).Unix(),
	}).Error)
	res2, err := RetryAdtyDomainAutomationNow(context.Background(), siteDom.Id)
	require.NoError(t, err)
	assert.False(t, res2.EdgeCertQueued)
	assert.Equal(t, 1, edgeDispatchCount)
}

func TestAdtyAdminRetryAdoptsUnrecordedCFHostnameRecreates404AndFixesDriftedCNAME(t *testing.T) {
	db := setupEdgeTestEnv(t, nil)
	aliSrv, aliStore := newFakeAliDNSServer(t)
	AdtyAliDNS = func() *AdtyAliDNSClient {
		return &AdtyAliDNSClient{
			Endpoint:        aliSrv.URL,
			AccessKeyID:     "ali-id",
			AccessKeySecret: "ali-secret",
			HTTP:            aliSrv.Client(),
		}
	}

	var (
		mu           sync.Mutex
		cfHostnames  = map[string]string{"cf-preexisting-api": "api-s1.adtyai-fz.top"}
		nextCFID     = 1
		createCalled = 0
	)
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "hostname="):
			want := r.URL.Query().Get("hostname")
			var list []map[string]any
			for id, h := range cfHostnames {
				if strings.EqualFold(h, want) {
					list = append(list, map[string]any{
						"id":       id,
						"hostname": h,
						"status":   "active",
						"ssl":      map[string]any{"status": "active"},
					})
				}
			}
			writeJSON(w, map[string]any{"success": true, "result": list})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/custom_hostnames"):
			var body map[string]any
			_ = common.DecodeJson(r.Body, &body)
			createCalled++
			id := fmt.Sprintf("cf-recreated-%d", nextCFID)
			nextCFID++
			host := fmt.Sprint(body["hostname"])
			cfHostnames[id] = host
			writeJSON(w, map[string]any{
				"success": true,
				"result": map[string]any{
					"id":       id,
					"hostname": host,
					"status":   "active",
					"ssl":      map[string]any{"status": "active"},
				},
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/custom_hostnames/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			host, ok := cfHostnames[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				writeJSON(w, map[string]any{
					"success": false,
					"errors":  []map[string]any{{"code": 1436, "message": "The custom hostname was not found."}},
				})
				return
			}
			writeJSON(w, map[string]any{
				"success": true,
				"result": map[string]any{
					"id":       id,
					"hostname": host,
					"status":   "active",
					"ssl":      map[string]any{"status": "active"},
				},
			})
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

	site := model.AdtySite{
		OwnerUserId: 11,
		Subdomain:   "shop2",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, adtyAllocatePlatformDomainsTx(db, &site))

	var apiDom model.AdtySiteDomain
	require.NoError(t, db.Where("site_id = ? AND role = ?", site.Id, model.AdtySiteDomainRoleBaseURL).First(&apiDom).Error)

	// Seed a drifted AliDNS record (same RecordId, wrong CNAME value) and an unrecorded CF hostname.
	aliStore.mu.Lock()
	aliStore.records["rec-drifted"] = AdtyDNSRecord{
		ID:    "rec-drifted",
		Type:  "CNAME",
		Name:  apiDom.Hostname,
		Value: "wrong.example.invalid",
		Line:  "default",
	}
	aliStore.mu.Unlock()
	storedRecs, _ := common.Marshal([]AdtyDNSRecord{{
		ID:    "rec-drifted",
		Type:  "CNAME",
		Name:  apiDom.Hostname,
		Value: "edge.adtyaicf.top",
		Line:  "default",
	}})
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("id = ?", apiDom.Id).Updates(map[string]any{
		"dns_records":      string(storedRecs),
		"automation_state": "retry",
	}).Error)

	// Case A: Admin retry fixes drifted CNAME back to edge.adtyaicf.top and adopts preexisting CF hostname.
	res, err := RetryAdtyDomainAutomationNow(context.Background(), apiDom.Id)
	require.NoError(t, err)
	require.NotNil(t, res.Domain)
	assert.Equal(t, "cf-preexisting-api", res.Domain.CFHostnameId)
	assert.Equal(t, model.AdtySiteDomainActive, res.Domain.Status)
	assert.Equal(t, "ready", res.Domain.AutomationState)
	aliStore.mu.Lock()
	assert.Equal(t, "edge.adtyaicf.top", aliStore.records["rec-drifted"].Value)
	aliStore.mu.Unlock()

	// Case B: Simulate manual deletion of the Cloudflare custom hostname (404) -> Admin retry recreates it!
	mu.Lock()
	delete(cfHostnames, "cf-preexisting-api")
	mu.Unlock()

	res2, err := RetryAdtyDomainAutomationNow(context.Background(), apiDom.Id)
	require.NoError(t, err)
	require.NotNil(t, res2.Domain)
	assert.Equal(t, "cf-recreated-1", res2.Domain.CFHostnameId)
	assert.Equal(t, model.AdtySiteDomainActive, res2.Domain.Status)
	mu.Lock()
	assert.Equal(t, 1, createCalled)
	mu.Unlock()
}

func TestAdtyAliDNSNotBelongToUserAndTurnstile404DoNotBlockCleanup(t *testing.T) {
	for _, notFoundCode := range []string{"InvalidRR.NoExist", "DomainRecordNotBelongToUser", "InvalidRecordId.NotFound"} {
		t.Run(notFoundCode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.NoError(t, r.ParseForm())
				switch r.Form.Get("Action") {
				case "DescribeDomainRecordInfo":
					w.WriteHeader(http.StatusBadRequest)
					writeJSON(w, map[string]any{"Code": notFoundCode})
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(srv.Close)

			ali := &AdtyAliDNSClient{
				Endpoint:        srv.URL,
				HTTP:            srv.Client(),
				AccessKeyID:     "ali-id",
				AccessKeySecret: "ali-secret",
			}
			info, err := ali.DescribeByID(context.Background(), "rec-deleted-externally")
			require.NoError(t, err)
			assert.Nil(t, info)
			require.NoError(t, ali.Delete(context.Background(), "adtyai-fz.top", AdtyDNSRecord{
				ID:    "rec-deleted-externally",
				Type:  "CNAME",
				Name:  "s2pbxm0xv5y.adtyai-fz.top",
				Value: "edge.adtyaicf.top",
				Line:  "default",
			}))
		})
	}

	// Turnstile widget deleted externally (HTTP 404) must not block domain removal.
	_ = setupEdgeTestEnv(t, func(cfg *adty_setting.ResellerSetting) {
		cfg.CloudflareAccountId = "acc-test"
		cfg.TurnstileWidgets = []adty_setting.ResellerTurnstileWidget{{Id: "widget-gone", SiteKey: "site-key"}}
	})
	cf404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 10001, "message": "not found"}}})
	}))
	t.Cleanup(cf404.Close)
	AdtyCloudflare = &AdtyCloudflareClient{
		BaseURL: cf404.URL,
		HTTP:    cf404.Client(),
		Token:   func() string { return "cf-test-token" },
	}
	require.NoError(t, adtyTurnstileRemoveDomain(context.Background(), "widget-gone", "shop.example.org"))
}

func TestAdtyDomainNextCheckDelayAdaptivePolling(t *testing.T) {
	assert.Equal(t, 15*time.Second, adtyDomainNextCheckDelay(&model.AdtySiteDomain{
		Status:          model.AdtySiteDomainPending,
		AutomationState: "validating",
		SSLStatus:       "initializing",
	}))
	assert.Equal(t, 15*time.Second, adtyDomainNextCheckDelay(&model.AdtySiteDomain{
		Status:          model.AdtySiteDomainPending,
		AutomationState: "validating",
		SSLStatus:       "",
	}))
	assert.Equal(t, 30*time.Second, adtyDomainNextCheckDelay(&model.AdtySiteDomain{
		Status:          model.AdtySiteDomainPending,
		AutomationState: "validating",
		SSLStatus:       "pending_validation",
	}))
	assert.Equal(t, 5*time.Minute, adtyDomainNextCheckDelay(&model.AdtySiteDomain{
		Status:          model.AdtySiteDomainActive,
		AutomationState: "ready",
		SSLStatus:       "active",
	}))
	assert.Equal(t, 5*time.Minute, adtyDomainNextCheckDelay(&model.AdtySiteDomain{
		Status:          model.AdtySiteDomainActive,
		AutomationState: "redirect_only",
		SSLStatus:       "active",
	}))
}
