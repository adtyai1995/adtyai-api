package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEdgeTestEnv(t *testing.T, configure func(*adty_setting.ResellerSetting)) *gorm.DB {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtySiteAudit{},
		&model.AdtyDomainCloudResource{},
		&model.AdtyEdgeCert{},
		&model.AdtyEdgeACMEAccount{},
		&model.AdtyEdgeState{},
	))

	oldDB := model.DB
	oldCF := AdtyCloudflare
	oldAli := AdtyAliDNS
	oldProbe := adtyProbeDomainHTTPS
	oldCNAME := adtyEdgeLookupCNAME
	oldTXT := adtyEdgeLookupTXT
	oldSleep := adtyEdgeSleep
	oldWait := adtyEdgeTXTPropagateWait
	oldPolls := adtyEdgeTXTPropagatePolls
	oldDir := adtyEdgeACMEDirectoryURL
	oldACMEHTTP := adtyEdgeACMEHTTPClient
	oldEdgeDial := adtyEdgeProbeDialAddr
	oldEdgeRoots := adtyEdgeProbeRootCAs

	model.DB = db
	adtyEdgeSleep = func(time.Duration) {}
	adtyEdgeTXTPropagateWait = 0
	adtyEdgeTXTPropagatePolls = 1
	adtyProbeDomainHTTPS = func(context.Context, *model.AdtySiteDomain) error { return nil }

	rsPtr, ok := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	require.True(t, ok && rsPtr != nil)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	oldRS := *rsPtr
	oldServer := system_setting.ServerAddress
	nextRS := adty_setting.DefaultResellerSetting()
	nextRS.RootDomains = []string{"adtyai-fz.top"}
	nextRS.AliyunDomain = "adtyai-fz.top"
	nextRS.DomainMainlandTarget = "cn.adtyaicf.top"
	nextRS.CnameTarget = "edge.adtyaicf.top"
	nextRS.FallbackOrigin = "origin.adtyaicf.top"
	nextRS.EdgeACMEAliasSuffix = "acme.adtyaicf.top"
	nextRS.Enabled = true
	nextRS.CustomDomainEnabled = true
	nextRS.DomainAutomationEnabled = true
	nextRS.EdgeMainlandEnabled = true
	nextRS.CloudflareApiToken = "cf-test-token"
	nextRS.CloudflareZoneId = "zone-adtyaicf"
	nextRS.AliyunAccessKeyID = "ali-id"
	nextRS.AliyunAccessKeySecret = "ali-secret"
	if configure != nil {
		configure(&nextRS)
	}
	*rsPtr = nextRS
	if nextRS.EdgeMainSiteEnabled {
		system_setting.ServerAddress = "https://" + nextRS.EdgeMainSiteHost
	}
	common.OptionMapRWMutex.Unlock()

	t.Cleanup(func() {
		model.DB = oldDB
		AdtyCloudflare = oldCF
		AdtyAliDNS = oldAli
		adtyProbeDomainHTTPS = oldProbe
		adtyEdgeLookupCNAME = oldCNAME
		adtyEdgeLookupTXT = oldTXT
		adtyEdgeSleep = oldSleep
		adtyEdgeTXTPropagateWait = oldWait
		adtyEdgeTXTPropagatePolls = oldPolls
		adtyEdgeACMEDirectoryURL = oldDir
		adtyEdgeACMEHTTPClient = oldACMEHTTP
		adtyEdgeProbeDialAddr = oldEdgeDial
		adtyEdgeProbeRootCAs = oldEdgeRoots
		common.OptionMapRWMutex.Lock()
		*rsPtr = oldRS
		system_setting.ServerAddress = oldServer
		common.OptionMapRWMutex.Unlock()
	})
	return db
}

func TestEdgeCertificateEnvironmentIsolation(t *testing.T) {
	for _, database := range []string{"offline", "postgres18"} {
		t.Run(database, func(t *testing.T) {
			db := setupEdgeTestEnv(t, func(cfg *adty_setting.ResellerSetting) {
				cfg.EdgeMainSiteEnabled = true
				cfg.EdgeMainSiteHost = "www.adtyai.com"
			})
			if database == "postgres18" {
				db = openIsolatedServicePG18DB(t)
				var version int
				require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
				require.Less(t, version, 190000)
				t.Logf("PostgreSQL server_version_num=%d", version)
			}
			now := time.Now()
			ctx := context.Background()
			site := model.AdtySite{OwnerUserId: 74001, Status: model.AdtySiteStatusActive}
			require.NoError(t, db.Create(&site).Error)
			domain := model.AdtySiteDomain{SiteId: site.Id, Hostname: "customer.example.com", Role: model.AdtySiteDomainRoleSite,
				Status: model.AdtySiteDomainActive, DesiredState: "serve", EdgeACMEAlias: "customer", EdgeCertStatus: model.AdtyEdgeCertStatusReady}
			platform := model.AdtySiteDomain{SiteId: site.Id, Hostname: "shop.adtyai-fz.top", Role: model.AdtySiteDomainRoleSite,
				ManagedBy: "platform", DNSRoot: "adtyai-fz.top", Status: model.AdtySiteDomainActive}
			require.NoError(t, db.Create(&domain).Error)
			require.NoError(t, db.Create(&platform).Error)
			cfg := resellerSetting()
			_, err := adtyEnsureEdgeCertRows(ctx, cfg, model.AdtyEdgeACMEEnvProduction, now)
			require.NoError(t, err)
			var production []model.AdtyEdgeCert
			require.NoError(t, db.Order("id").Find(&production).Error)
			require.Len(t, production, 3)
			for i := range production {
				row := &production[i]
				key, err := model.SealAdtyPurposeSecret(adtyEdgeCertKeyPurpose(row.CertName), "production key")
				require.NoError(t, err)
				require.NoError(t, db.Model(row).Updates(map[string]any{"cert_pem": "production cert", "key_encrypted": key,
					"not_after": now.Add(80 * 24 * time.Hour).Unix(), "status": model.AdtyEdgeCertStatusReady,
					"next_run_at": now.Add(time.Hour).Unix()}).Error)
			}
			require.NoError(t, db.Order("id").Find(&production).Error)
			setStaging := func(staging bool) {
				common.OptionMapRWMutex.Lock()
				config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting).EdgeACMEStaging = staging
				common.OptionMapRWMutex.Unlock()
			}
			setStaging(true)
			cfg = resellerSetting()
			_, err = adtyEnsureEdgeCertRows(ctx, cfg, model.AdtyEdgeACMEEnvStaging, now)
			require.NoError(t, err)
			var originals []model.AdtyEdgeCert
			require.NoError(t, db.Where("environment = ?", model.AdtyEdgeACMEEnvProduction).Order("id").Find(&originals).Error)
			require.Equal(t, production, originals, "switch must preserve all production material and scheduling")
			rows, err := ListAdtySiteDomainsBySiteID(site.Id)
			require.NoError(t, err)
			for _, row := range rows {
				assert.Equal(t, model.AdtyEdgeCertStatusWaitingDNS, row.EdgeCertStatus, "cached production readiness must not leak")
				assert.Zero(t, row.EdgeCertNotAfter)
			}
			var cachedBefore, cachedAfter model.AdtySiteDomain
			require.NoError(t, db.First(&cachedBefore, domain.Id).Error)
			for _, cert := range production {
				if cert.DomainId == domain.Id {
					adtySyncDomainEdgeCertColumns(ctx, &cert, model.AdtyEdgeCertStatusFailed, "old environment result", 1)
				}
			}
			require.NoError(t, db.First(&cachedAfter, domain.Id).Error)
			assert.Equal(t, cachedBefore, cachedAfter, "old in-flight issuance cannot refresh the current cache")
			manifest, err := BuildAdtyEdgeManifest(ctx, now)
			require.NoError(t, err)
			require.Empty(t, manifest.WildcardCerts)
			for _, row := range manifest.CustomDomains {
				assert.Equal(t, "passthrough_cf", row.Action)
			}
			assert.Contains(t, manifest.WildcardDegradedRoots, "adtyai-fz.top", "missing target material must explicitly allow safe degradation")
			status, err := GetAdtyEdgeStatus()
			require.NoError(t, err)
			assert.Equal(t, model.AdtyEdgeACMEEnvStaging, status.WildcardCert.Environment)
			assert.Equal(t, model.AdtyEdgeCertStatusWaitingDNS, status.MainSiteCert.Status)
			assert.Equal(t, 0, status.CustomCertCounts.Ready)
			// Existing production leases/backoff must not block retrying only staging.
			require.NoError(t, db.Model(&model.AdtyEdgeCert{}).Where("environment = ?", model.AdtyEdgeACMEEnvProduction).Update("next_run_at", 0).Error)
			require.NoError(t, db.Model(&model.AdtyEdgeCert{}).Where("environment = ? AND kind = ?", model.AdtyEdgeACMEEnvProduction, model.AdtyEdgeCertKindMain).
				Updates(map[string]any{"lease_token": "production-lease", "lease_until": now.Add(time.Hour).Unix()}).Error)
			require.NoError(t, db.Where("environment = ?", model.AdtyEdgeACMEEnvProduction).Order("id").Find(&production).Error)
			require.NoError(t, RetryAdtyEdgeCert("www.adtyai.com"))
			cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
			}))
			t.Cleanup(cfSrv.Close)
			AdtyCloudflare = &AdtyCloudflareClient{BaseURL: cfSrv.URL, HTTP: cfSrv.Client(), Token: func() string { return "cf-test-token" }}
			adtyEdgeLookupCNAME = func(context.Context, string) (string, error) { return "", &net.DNSError{IsNotFound: true} }
			require.NoError(t, RunAdtyEdgeCertOnce(ctx, now))
			require.NoError(t, CheckAdtyCustomEdgeCertNow(ctx, &domain, false))
			require.NoError(t, db.Where("environment = ?", model.AdtyEdgeACMEEnvProduction).Order("id").Find(&originals).Error)
			assert.Equal(t, production, originals, "staging issuance/retry must not claim or overwrite production rows")
			var staging []model.AdtyEdgeCert
			require.NoError(t, db.Where("environment = ?", model.AdtyEdgeACMEEnvStaging).Find(&staging).Error)
			for _, cert := range staging {
				key, err := model.SealAdtyPurposeSecret(adtyEdgeCertKeyPurpose(cert.CertName), "staging key")
				require.NoError(t, err)
				require.NoError(t, db.Model(&cert).Updates(map[string]any{"status": model.AdtyEdgeCertStatusReady, "cert_pem": "staging cert", "key_encrypted": key, "not_after": now.Add(80 * 24 * time.Hour).Unix()}).Error)
			}
			stageManifest, err := BuildAdtyEdgeManifest(ctx, now)
			require.NoError(t, err)
			require.Len(t, stageManifest.WildcardCerts, 1)
			assert.Equal(t, "staging cert", stageManifest.WildcardCerts[0].CertPEM)
			assert.Equal(t, "staging key", stageManifest.WildcardCerts[0].KeyPEM)
			for _, row := range stageManifest.CustomDomains {
				assert.Equal(t, "staging cert", row.CertPEM)
			}
			require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
			archived, err := ListAdtyArchivedWebsiteDomains(site.OwnerUserId, site.Id)
			require.NoError(t, err)
			require.Len(t, archived, 1)
			assert.Equal(t, model.AdtyEdgeCertStatusReady, archived[0].EdgeCertStatus)
			setStaging(false)
			_, err = adtyEnsureEdgeCertRows(ctx, resellerSetting(), model.AdtyEdgeACMEEnvProduction, now)
			require.NoError(t, err)
			require.NoError(t, db.Where("environment = ?", model.AdtyEdgeACMEEnvProduction).Order("id").Find(&originals).Error)
			assert.Equal(t, production, originals, "returning to production restores original stored material")
			main, err := GetAdtyEdgeMainSiteCert(resellerSetting())
			require.NoError(t, err)
			require.NotNil(t, main)
			assert.Equal(t, "production cert", main.CertPEM)
			prodManifest, err := BuildAdtyEdgeManifest(ctx, now)
			require.NoError(t, err)
			require.Len(t, prodManifest.WildcardCerts, 1)
			assert.Equal(t, "production cert", prodManifest.WildcardCerts[0].CertPEM)
			assert.Equal(t, "production key", prodManifest.WildcardCerts[0].KeyPEM)
			// Removing an ownership binding must remove both environments.
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return adtyInvalidateCustomEdgeCertTx(tx, domain.Id, domain.Hostname) }))
			var remaining int64
			require.NoError(t, db.Model(&model.AdtyEdgeCert{}).Where("cert_name = ?", domain.Hostname).Count(&remaining).Error)
			assert.Zero(t, remaining)
			require.NoError(t, db.Model(&domain).Update("status", model.AdtySiteDomainRemoved).Error)
			common.OptionMapRWMutex.Lock()
			liveCfg := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
			liveCfg.RootDomains, liveCfg.AliyunDomain, liveCfg.EdgeMainSiteEnabled = []string{"replacement.example.com"}, "replacement.example.com", false
			common.OptionMapRWMutex.Unlock()
			_, err = adtyEnsureEdgeCertRows(ctx, resellerSetting(), model.AdtyEdgeACMEEnvProduction, now)
			require.NoError(t, err)
			_, err = adtyEnsureEdgeCertRows(ctx, resellerSetting(), model.AdtyEdgeACMEEnvProduction, now.Add(adtyEdgeCertCleanupGrace+time.Second))
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.AdtyEdgeCert{}).Where("cert_name IN ?", []string{"*.adtyai-fz.top", "www.adtyai.com"}).Count(&remaining).Error)
			assert.Zero(t, remaining, "one grace period must remove every environment of an inactive managed certificate")
		})
	}
}

func TestEdgeManifestVersionIncludesCertificateEnvironment(t *testing.T) {
	setupEdgeTestEnv(t, func(cfg *adty_setting.ResellerSetting) { cfg.EdgeMainlandEnabled = false })
	first, err := BuildAdtyEdgeManifest(context.Background(), time.Now())
	require.NoError(t, err)
	common.OptionMapRWMutex.Lock()
	config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting).EdgeACMEStaging = true
	common.OptionMapRWMutex.Unlock()
	second, version, unchanged, err := BuildAdtyEdgeManifestIfModified(context.Background(), time.Now(), first.Version)
	require.NoError(t, err)
	assert.False(t, unchanged, "environment-only change requires a new manifest")
	assert.NotEqual(t, first.Version, version)
	require.NotNil(t, second)
	var wire map[string]any
	body, err := common.Marshal(second)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(body, &wire))
	assert.Equal(t, model.AdtyEdgeACMEEnvStaging, wire["certificate_environment"])
}

func TestAdtyEdgeDefaultsAndValidation(t *testing.T) {
	def := adty_setting.DefaultResellerSetting()
	assert.Equal(t, []string{"adtyai-fz.top"}, def.RootDomains)
	assert.Equal(t, "adtyai-fz.top", def.AliyunDomain)
	assert.Equal(t, "cn.adtyaicf.top", def.DomainMainlandTarget)
	assert.Equal(t, "edge.adtyaicf.top", def.CnameTarget)
	assert.Equal(t, "origin.adtyaicf.top", def.FallbackOrigin)
	assert.Equal(t, "acme.adtyaicf.top", def.EdgeACMEAliasSuffix)
	assert.Empty(t, def.CloudflareZoneId)
	assert.Empty(t, def.CloudflareAccountId)
	assert.Empty(t, def.CloudflareApiToken)
	assert.Empty(t, def.AliyunAccessKeyID)
	assert.Empty(t, def.AliyunAccessKeySecret)
	assert.False(t, def.DomainAutomationEnabled)
	assert.False(t, def.EdgeMainlandEnabled)
	assert.False(t, def.EdgeACMEStaging)
	assert.False(t, def.EdgeFailoverToCF)
	assert.False(t, def.EdgeProbeEnabled)

	// RFC 2606 placeholder routing targets (.invalid / .example / .test) must be rejected when enabling domain automation.
	cfg := adty_setting.DefaultResellerSetting()
	cfg.DomainAutomationEnabled = true
	cfg.CloudflareApiToken = "tok"
	cfg.CloudflareZoneId = "zone123"
	cfg.AliyunAccessKeyID = "id"
	cfg.AliyunAccessKeySecret = "sec"
	cfg.RootDomains = []string{"sites.example.invalid"}
	cfg.AliyunDomain = "sites.example.invalid"
	cfg.CnameTarget = "edge.example.invalid"
	cfg.FallbackOrigin = "origin.example.invalid"
	cfg.DomainMainlandTarget = ""
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"domain_automation_enabled": "true", "domain_mainland_target": ""}))

	// Domain automation allows empty domain_mainland_target once real routing domains are configured.
	cfg.RootDomains = []string{"sites.example.com"}
	cfg.AliyunDomain = "sites.example.com"
	cfg.CnameTarget = "edge.example.com"
	cfg.FallbackOrigin = "origin.example.com"
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"domain_automation_enabled": "true", "domain_mainland_target": ""}))

	// Edge node IP validation rejects private/loopback/CGNAT and accepts public IPv4.
	assert.False(t, adty_setting.ValidPublicEdgeIPv4("127.0.0.1"))
	assert.False(t, adty_setting.ValidPublicEdgeIPv4("10.0.0.1"))
	assert.False(t, adty_setting.ValidPublicEdgeIPv4("100.64.0.1"))
	assert.False(t, adty_setting.ValidPublicEdgeIPv4("192.168.1.1"))
	assert.False(t, adty_setting.ValidPublicEdgeIPv4("2001:db8::1"))
	assert.True(t, adty_setting.ValidPublicEdgeIPv4("47.242.10.20"))

	cfg.EdgeNodeIP = "10.0.0.5"
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_node_ip": "10.0.0.5"}))
	cfg.EdgeNodeIP = "47.242.10.20"
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_node_ip": "47.242.10.20"}))

	// Multi-node IP list validation, deduplication, legacy fallback, and auto-failover dependency.
	assert.Equal(t, []string{"47.242.10.20"}, cfg.EffectiveEdgeNodeIPs())
	cfg.EdgeNodeIPs = []string{"47.242.10.20", "47.242.10.21", "47.242.10.20"}
	assert.Equal(t, []string{"47.242.10.20", "47.242.10.21"}, cfg.EffectiveEdgeNodeIPs())
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_node_ips": `["47.242.10.20","47.242.10.21"]`}))
	cfg.EdgeNodeIPs = []string{"47.242.10.20", "10.0.0.8"}
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_node_ips": `["47.242.10.20","10.0.0.8"]`}))
	cfg.EdgeNodeIPs = []string{"47.242.10.20", "47.242.10.21"}
	cfg.EdgeAutoFailover = true
	cfg.EdgeProbeEnabled = false
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_auto_failover": "true"}))
	cfg.EdgeProbeEnabled = true
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_auto_failover": "true", "edge_probe_enabled": "true"}))

	// Enabling edge_mainland_enabled requires mainland target + non-placeholder acme suffix + CF.
	cfg.EdgeMainlandEnabled = true
	cfg.DomainMainlandTarget = ""
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_mainland_enabled": "true"}))
	cfg.DomainMainlandTarget = "cn.adtyaicf.top"
	cfg.EdgeACMEAliasSuffix = "acme.example.invalid"
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_mainland_enabled": "true"}))
	cfg.EdgeACMEAliasSuffix = "acme.example.com"
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_mainland_enabled": "true"}))
}

type fakeAliDNSStore struct {
	mu      sync.Mutex
	nextID  int
	records map[string]AdtyDNSRecord
}

func writeJSON(w http.ResponseWriter, v any) {
	data, _ := common.Marshal(v)
	_, _ = w.Write(data)
}

func newFakeAliDNSServer(t *testing.T) (*httptest.Server, *fakeAliDNSStore) {
	t.Helper()
	store := &fakeAliDNSStore{records: map[string]AdtyDNSRecord{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form
		action := q.Get("Action")
		store.mu.Lock()
		defer store.mu.Unlock()
		switch action {
		case "DescribeDomainRecords":
			domain := q.Get("DomainName")
			rr := q.Get("RRKeyWord")
			typ := q.Get("TypeKeyWord")
			var list []map[string]string
			for _, rec := range store.records {
				recRR := strings.TrimSuffix(rec.Name, "."+domain)
				if (rr == "" || recRR == rr) && (typ == "" || rec.Type == typ) {
					list = append(list, map[string]string{
						"RecordId": rec.ID,
						"RR":       recRR,
						"Type":     rec.Type,
						"Value":    rec.Value,
						"Line":     rec.Line,
					})
				}
			}
			writeJSON(w, map[string]any{
				"DomainRecords": map[string]any{"Record": list},
			})
		case "AddDomainRecord":
			store.nextID++
			id := fmt.Sprintf("rec-%d", store.nextID)
			domain := q.Get("DomainName")
			rec := AdtyDNSRecord{
				ID:    id,
				Type:  q.Get("Type"),
				Name:  q.Get("RR") + "." + domain,
				Value: q.Get("Value"),
				Line:  q.Get("Line"),
			}
			store.records[id] = rec
			writeJSON(w, map[string]any{"RecordId": id})
		case "UpdateDomainRecord":
			id := q.Get("RecordId")
			rec := store.records[id]
			rec.Value = q.Get("Value")
			store.records[id] = rec
			writeJSON(w, map[string]any{"RecordId": id})
		case "DescribeDomainRecordInfo":
			id := q.Get("RecordId")
			rec, ok := store.records[id]
			if !ok {
				writeJSON(w, map[string]any{"Code": "InvalidRecordId.NotFound"})
				return
			}
			rr, domain, _ := strings.Cut(rec.Name, ".")
			writeJSON(w, map[string]any{
				"RecordId":   rec.ID,
				"DomainName": domain,
				"RR":         rr,
				"Type":       rec.Type,
				"Value":      rec.Value,
				"Line":       rec.Line,
			})
		case "DeleteDomainRecord":
			delete(store.records, q.Get("RecordId"))
			writeJSON(w, map[string]any{"RecordId": q.Get("RecordId")})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, store
}

func TestAdtyPhase1AliDNSSplitAndPruning(t *testing.T) {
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

	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "hostname="):
			writeJSON(w, map[string]any{"success": true, "result": []any{}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/custom_hostnames"):
			var body map[string]any
			_ = common.DecodeJson(r.Body, &body)
			writeJSON(w, map[string]any{
				"success": true,
				"result": map[string]any{
					"id":       "cf-" + fmt.Sprint(body["hostname"]),
					"hostname": body["hostname"],
					"status":   "active",
					"ssl":      map[string]any{"status": "active"},
				},
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/custom_hostnames/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			host := strings.TrimPrefix(id, "cf-")
			writeJSON(w, map[string]any{
				"success": true,
				"result": map[string]any{
					"id":       id,
					"hostname": host,
					"status":   "active",
					"ssl":      map[string]any{"status": "active"},
					"ownership_verification": map[string]any{
						"name":  "_cf-custom-hostname." + host,
						"type":  "txt",
						"value": "cf-verify-val",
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
		Subdomain:   "shop1",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, adtyAllocatePlatformDomainsTx(db, &site))

	var rows []model.AdtySiteDomain
	require.NoError(t, db.Where("site_id = ?", site.Id).Order("id ASC").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, model.AdtySiteDomainRoleSite, rows[0].Role)
	assert.Equal(t, "cn.adtyaicf.top", rows[0].MainlandTarget)
	assert.Equal(t, model.AdtySiteDomainRoleBaseURL, rows[1].Role)
	assert.Empty(t, rows[1].MainlandTarget)

	// Seed a legacy oversea + internal CNAME on base_url to verify pruning while keeping TXT.
	legacyAPI := []AdtyDNSRecord{
		{ID: "legacy-oversea", Type: "CNAME", Name: rows[1].Hostname, Value: "edge.adtyaicf.top", Line: "oversea"},
		{ID: "legacy-internal", Type: "CNAME", Name: rows[1].Hostname, Value: "cn.adtyaicf.top", Line: "internal"},
	}
	aliStore.mu.Lock()
	for _, r := range legacyAPI {
		aliStore.records[r.ID] = r
	}
	aliStore.mu.Unlock()
	encLegacy, _ := common.Marshal(legacyAPI)
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("id = ?", rows[1].Id).Update("dns_records", string(encLegacy)).Error)

	// Mainland resolvers use the internal line in preference to the default.
	// An explicit Edge allowlist cannot serve this name until the probe succeeds.
	now := time.Now()
	probes := 0
	adtyProbeDomainHTTPS = func(ctx context.Context, domain *model.AdtySiteDomain) error {
		if domain.Id != rows[0].Id || domain.Status != model.AdtySiteDomainPending {
			return nil
		}
		probes++
		manifest, err := BuildAdtyEdgeManifest(ctx, now)
		require.NoError(t, err)
		require.True(t, manifest.PlatformSubdomainsEnforced)
		assert.NotContains(t, manifest.PlatformSubdomains, domain.Hostname)
		assert.NotContains(t, manifest.RedirectOnlyPlatformSubdomains, domain.Hostname)
		lines := map[string]string{}
		aliStore.mu.Lock()
		for _, rec := range aliStore.records {
			if rec.Type == "CNAME" && rec.Name == domain.Hostname {
				lines[rec.Line] = rec.Value
			}
		}
		aliStore.mu.Unlock()
		assert.Equal(t, map[string]string{"default": "edge.adtyaicf.top"}, lines)
		if probes == 1 {
			return common.NewMessage("Domain HTTPS verification failed")
		}
		identity, err := AdtyDomainProbeForHost(domain.Hostname)
		require.NoError(t, err)
		assert.Equal(t, &AdtyDomainProbeIdentity{SiteID: site.Id, Role: domain.Role, Hostname: domain.Hostname}, identity)
		return nil
	}
	require.ErrorContains(t, RunAdtyDomainAutomationOnce(t.Context(), now), "Domain HTTPS verification failed")
	var pending model.AdtySiteDomain
	require.NoError(t, db.First(&pending, rows[0].Id).Error)
	require.Equal(t, model.AdtySiteDomainPending, pending.Status)

	// A pending binding created before the fix may already have a managed
	// internal CNAME. Remove it before retrying, preserving the default and TXT.
	var records []AdtyDNSRecord
	require.NoError(t, common.UnmarshalJsonStr(pending.DNSRecords, &records))
	legacySite := AdtyDNSRecord{ID: "old-site-cn", Type: "CNAME", Name: pending.Hostname, Value: pending.MainlandTarget, Line: "internal"}
	aliStore.mu.Lock()
	aliStore.records[legacySite.ID] = legacySite
	aliStore.mu.Unlock()
	encoded, err := common.Marshal(append(records, legacySite))
	require.NoError(t, err)
	require.NoError(t, db.Model(&pending).Update("dns_records", string(encoded)).Error)
	require.NoError(t, RunAdtyDomainAutomationOnce(t.Context(), now.Add(time.Minute)))
	require.Equal(t, 2, probes)
	active, err := BuildAdtyEdgeManifest(t.Context(), now.Add(time.Minute))
	require.NoError(t, err)
	require.Contains(t, active.PlatformSubdomains, pending.Hostname)
	aliStore.mu.Lock()
	assert.NotContains(t, aliStore.records, legacySite.ID)
	aliStore.mu.Unlock()

	// The next regular reconcile now sees an active binding in the allowlist.
	require.NoError(t, RunAdtyDomainAutomationOnce(t.Context(), now.Add(7*time.Minute)))
	aliStore.mu.Lock()
	siteLines := map[string]string{}
	apiLines := map[string]string{}
	txtCount := 0
	for _, rec := range aliStore.records {
		if rec.Type == "TXT" {
			txtCount++
			continue
		}
		if rec.Name == rows[0].Hostname {
			siteLines[rec.Line] = rec.Value
		}
		if rec.Name == rows[1].Hostname {
			apiLines[rec.Line] = rec.Value
		}
	}
	aliStore.mu.Unlock()

	assert.Equal(t, map[string]string{"default": "edge.adtyaicf.top", "internal": "cn.adtyaicf.top"}, siteLines)
	assert.Equal(t, map[string]string{"default": "edge.adtyaicf.top"}, apiLines)
	assert.Equal(t, 2, txtCount, "CF ownership TXT records must be preserved")

	// Clearing domain_mainland_target prunes internal CNAME on site domain on next reconcile.
	rsPtr := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	rsPtr.DomainMainlandTarget = ""
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("id = ?", rows[0].Id).Update("next_run_at", 0).Error)

	require.NoError(t, RunAdtyDomainAutomationOnce(t.Context(), now.Add(8*time.Minute)))

	aliStore.mu.Lock()
	siteLinesAfter := map[string]string{}
	for _, rec := range aliStore.records {
		if rec.Type == "CNAME" && rec.Name == rows[0].Hostname {
			siteLinesAfter[rec.Line] = rec.Value
		}
	}
	aliStore.mu.Unlock()
	assert.Equal(t, map[string]string{"default": "edge.adtyaicf.top"}, siteLinesAfter)
}

type mockACMEServer struct {
	server        *httptest.Server
	caCert        *x509.Certificate
	caKey         *ecdsa.PrivateKey
	mu            sync.Mutex
	orderCount    int
	failFinalize  bool
	certValidDays int
	orders        map[string]string // orderID -> dnsName
}

func newMockACMEServer(t *testing.T) *mockACMEServer {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Mock ACME Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	m := &mockACMEServer{
		caCert:        caCert,
		caKey:         caKey,
		certValidDays: 90,
		orders:        map[string]string{},
	}

	decodeJWS := func(r *http.Request) ([]byte, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		var env struct {
			Payload string `json:"payload"`
		}
		if err := common.Unmarshal(body, &env); err != nil {
			return nil, err
		}
		if env.Payload == "" {
			return nil, nil
		}
		return base64.RawURLEncoding.DecodeString(env.Payload)
	}

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", "test-nonce-12345")
		w.Header().Set("Content-Type", "application/json")
		base := srv.URL
		switch {
		case r.URL.Path == "/directory":
			writeJSON(w, map[string]string{
				"newNonce":   base + "/new-nonce",
				"newAccount": base + "/new-acct",
				"newOrder":   base + "/new-order",
			})
		case r.URL.Path == "/new-nonce":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/new-acct":
			payload, _ := decodeJWS(r)
			var acctReq struct {
				OnlyReturnExisting bool `json:"onlyReturnExisting"`
			}
			_ = common.Unmarshal(payload, &acctReq)
			w.Header().Set("Location", base+"/acct/1")
			if acctReq.OnlyReturnExisting {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusCreated)
			}
			writeJSON(w, map[string]any{"status": "valid"})
		case r.URL.Path == "/new-order":
			payload, _ := decodeJWS(r)
			var req struct {
				Identifiers []struct {
					Type  string `json:"type"`
					Value string `json:"value"`
				} `json:"identifiers"`
			}
			_ = common.Unmarshal(payload, &req)
			m.mu.Lock()
			m.orderCount++
			id := fmt.Sprintf("%d", m.orderCount)
			dnsName := ""
			if len(req.Identifiers) > 0 {
				dnsName = req.Identifiers[0].Value
			}
			m.orders[id] = dnsName
			m.mu.Unlock()
			w.Header().Set("Location", base+"/order/"+id)
			w.WriteHeader(http.StatusCreated)
			writeJSON(w, map[string]any{
				"status":         "pending",
				"identifiers":    req.Identifiers,
				"authorizations": []string{base + "/authz/" + id},
				"finalize":       base + "/finalize/" + id,
			})
		case strings.HasPrefix(r.URL.Path, "/authz/"):
			id := strings.TrimPrefix(r.URL.Path, "/authz/")
			m.mu.Lock()
			dnsName := m.orders[id]
			m.mu.Unlock()
			writeJSON(w, map[string]any{
				"status":     "valid",
				"identifier": map[string]string{"type": "dns", "value": strings.TrimPrefix(dnsName, "*.")},
				"challenges": []map[string]any{
					{"type": "dns-01", "status": "pending", "url": base + "/chal/" + id, "token": "tok-" + id},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/chal/"):
			id := strings.TrimPrefix(r.URL.Path, "/chal/")
			writeJSON(w, map[string]any{
				"type": "dns-01", "status": "valid", "url": base + "/chal/" + id, "token": "tok-" + id,
			})
		case strings.HasPrefix(r.URL.Path, "/order/"):
			id := strings.TrimPrefix(r.URL.Path, "/order/")
			writeJSON(w, map[string]any{
				"status":         "ready",
				"authorizations": []string{base + "/authz/" + id},
				"finalize":       base + "/finalize/" + id,
				"certificate":    base + "/cert/" + id,
			})
		case strings.HasPrefix(r.URL.Path, "/finalize/"):
			id := strings.TrimPrefix(r.URL.Path, "/finalize/")
			m.mu.Lock()
			fail := m.failFinalize
			m.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"type": "urn:ietf:params:acme:error:badCSR", "detail": "mock finalize error"})
				return
			}
			_, _ = decodeJWS(r)
			writeJSON(w, map[string]any{
				"status":         "valid",
				"authorizations": []string{base + "/authz/" + id},
				"finalize":       base + "/finalize/" + id,
				"certificate":    base + "/cert/" + id,
			})
		case strings.HasPrefix(r.URL.Path, "/cert/"):
			id := strings.TrimPrefix(r.URL.Path, "/cert/")
			m.mu.Lock()
			dnsName := m.orders[id]
			days := m.certValidDays
			m.mu.Unlock()
			leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			leafTmpl := &x509.Certificate{
				SerialNumber: big.NewInt(time.Now().UnixNano()),
				Subject:      pkix.Name{CommonName: dnsName},
				DNSNames:     []string{dnsName},
				NotBefore:    time.Now().Add(-time.Minute),
				NotAfter:     time.Now().Add(time.Duration(days) * 24 * time.Hour),
				KeyUsage:     x509.KeyUsageDigitalSignature,
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}
			leafDER, _ := x509.CreateCertificate(rand.Reader, leafTmpl, m.caCert, &leafKey.PublicKey, m.caKey)
			w.Header().Set("Content-Type", "application/pem-certificate-chain")
			_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
			_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: m.caCert.Raw})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	m.server = srv
	t.Cleanup(srv.Close)
	return m
}

func TestAdtyPhase2ACMEIssuanceRenewalAndManifest(t *testing.T) {
	db := setupEdgeTestEnv(t, nil)
	acmeSrv := newMockACMEServer(t)
	adtyEdgeACMEDirectoryURL = func(bool) string { return acmeSrv.server.URL + "/directory" }
	adtyEdgeACMEHTTPClient = acmeSrv.server.Client()

	// Make authz initially pending on first fetch so DNS-01 TXT create + delete path executes.
	var cfMu sync.Mutex
	cfTXTs := map[string]AdtyCloudflareDNSRecord{}
	cfCreatedCount := 0
	cfDeletedCount := 0
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfMu.Lock()
		defer cfMu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf":
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			var body AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &body)
			cfCreatedCount++
			body.Id = fmt.Sprintf("txt-%d", cfCreatedCount)
			cfTXTs[body.Id] = body
			writeJSON(w, map[string]any{"success": true, "result": body})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(cfTXTs, id)
			cfDeletedCount++
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": id}})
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

	// Patch mock ACME authz to require DNS-01 challenge (status=pending on first GET, valid after Accept).
	var authzAccepted sync.Map
	origHandler := acmeSrv.server.Config.Handler
	acmeSrv.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/chal/") {
			id := strings.TrimPrefix(r.URL.Path, "/chal/")
			authzAccepted.Store(id, true)
		}
		if strings.HasPrefix(r.URL.Path, "/authz/") {
			id := strings.TrimPrefix(r.URL.Path, "/authz/")
			if _, ok := authzAccepted.Load(id); !ok {
				w.Header().Set("Replay-Nonce", "test-nonce-12345")
				w.Header().Set("Content-Type", "application/json")
				acmeSrv.mu.Lock()
				dnsName := acmeSrv.orders[id]
				acmeSrv.mu.Unlock()
				writeJSON(w, map[string]any{
					"status":     "pending",
					"identifier": map[string]string{"type": "dns", "value": strings.TrimPrefix(dnsName, "*.")},
					"challenges": []map[string]any{
						{"type": "dns-01", "status": "pending", "url": acmeSrv.server.URL + "/chal/" + id, "token": "tok-" + id},
					},
				})
				return
			}
		}
		origHandler.ServeHTTP(w, r)
	})

	// Seed active site with 2 custom site domains (one CNAME ready, one waiting) + 1 closed redirect_only domain.
	site := model.AdtySite{OwnerUserId: 100, Subdomain: "s1", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	closedSite := model.AdtySite{OwnerUserId: 101, Subdomain: "s2", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&closedSite).Error)

	domReady := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "shop.owner.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "serve", Status: model.AdtySiteDomainActive, EdgeACMEAlias: "d10-aabbccdd",
	}
	domWaiting := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "wait.owner.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "serve", Status: model.AdtySiteDomainActive, EdgeACMEAlias: "d11-11223344",
	}
	domRedirect := model.AdtySiteDomain{
		SiteId: closedSite.Id, Hostname: "old.owner.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "redirect_only", Status: model.AdtySiteDomainActive, EdgeACMEAlias: "d12-55667788",
	}
	require.NoError(t, db.Create(&domReady).Error)
	require.NoError(t, db.Create(&domWaiting).Error)
	require.NoError(t, db.Create(&domRedirect).Error)

	cnameMap := map[string]string{}
	adtyEdgeLookupCNAME = func(_ context.Context, name string) (string, error) {
		if target, ok := cnameMap[strings.ToLower(name)]; ok {
			return target + ".", nil
		}
		return "", &net.DNSError{IsNotFound: true}
	}
	adtyEdgeLookupTXT = func(_ context.Context, name string) ([]string, error) {
		cfMu.Lock()
		defer cfMu.Unlock()
		var out []string
		for _, rec := range cfTXTs {
			if rec.Name == name {
				out = append(out, rec.Content)
			}
		}
		return out, nil
	}

	now := time.Now()
	// Run 1: No CNAME configured -> all waiting_dns, ZERO ACME orders and ZERO CF TXT writes.
	require.NoError(t, RunAdtyEdgeCertOnce(context.Background(), now))
	assert.Equal(t, 0, acmeSrv.orderCount)
	assert.Equal(t, 0, cfCreatedCount)

	// Configure CNAME for wildcard and shop.owner.example.com only.
	cnameMap["_acme-challenge.adtyai-fz.top"] = "wild.acme.adtyaicf.top"
	cnameMap["_acme-challenge.shop.owner.example.com"] = "d10-aabbccdd.acme.adtyaicf.top"

	// Run 2 (after 3m waiting retry): issues wildcard + shop.owner.example.com, cleans up all TXT records.
	require.NoError(t, RunAdtyEdgeCertOnce(context.Background(), now.Add(3*time.Minute)))
	assert.Equal(t, 2, acmeSrv.orderCount)
	assert.Equal(t, 2, cfCreatedCount)
	assert.Equal(t, 2, cfDeletedCount)
	assert.Empty(t, cfTXTs, "temporary DNS-01 TXT records must be cleaned up")

	var wcRow model.AdtyEdgeCert
	require.NoError(t, db.Where("cert_name = ?", "*.adtyai-fz.top").First(&wcRow).Error)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, wcRow.Status)
	assert.True(t, strings.HasPrefix(wcRow.KeyEncrypted, "adty:secret:v1:"))
	plainKey, err := model.OpenAdtyPurposeSecret(adtyEdgeCertKeyPurpose(wcRow.CertName), wcRow.KeyEncrypted)
	require.NoError(t, err)
	assert.Contains(t, plainKey, "BEGIN EC PRIVATE KEY")

	var updatedReady model.AdtySiteDomain
	require.NoError(t, db.First(&updatedReady, domReady.Id).Error)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, updatedReady.EdgeCertStatus)
	assert.Greater(t, updatedReady.EdgeCertNotAfter, now.Unix())

	// Manifest: wildcard ready, shop.owner.example.com -> terminate, wait.owner.example.com -> passthrough_cf, old.owner.example.com -> redirect_only.
	m1, err := BuildAdtyEdgeManifest(context.Background(), now.Add(4*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "cn.adtyaicf.top", m1.DomainMainlandTarget)
	assert.Empty(t, m1.EdgeNodeIPs)
	require.Len(t, m1.WildcardCerts, 1)
	assert.Equal(t, "adtyai-fz.top", m1.WildcardCerts[0].RootDomain)
	require.Len(t, m1.CustomDomains, 3)

	byHost := map[string]AdtyEdgeManifestCustomDomain{}
	for _, d := range m1.CustomDomains {
		byHost[d.Hostname] = d
	}
	assert.Equal(t, "terminate", byHost["shop.owner.example.com"].Action)
	assert.NotEmpty(t, byHost["shop.owner.example.com"].CertPEM)
	assert.NotEmpty(t, byHost["shop.owner.example.com"].KeyPEM)
	assert.Equal(t, "passthrough_cf", byHost["wait.owner.example.com"].Action)
	assert.Empty(t, byHost["wait.owner.example.com"].CertPEM)
	assert.Equal(t, "redirect_only", byHost["old.owner.example.com"].Mode)
	assert.Equal(t, "passthrough_cf", byHost["old.owner.example.com"].Action)

	// Manifest version is deterministic across timestamps when content is unchanged.
	m2, err := BuildAdtyEdgeManifest(context.Background(), now.Add(5*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, m1.Version, m2.Version)

	// Updating domain_mainland_target or edge_node_ips updates top-level manifest fields and ETag version.
	rsPtr := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	rsPtr.EdgeNodeIPs = []string{"47.242.10.22", "47.242.10.20"}
	common.OptionMapRWMutex.Unlock()
	m3, err := BuildAdtyEdgeManifest(context.Background(), now.Add(6*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{"47.242.10.20", "47.242.10.22"}, m3.EdgeNodeIPs)
	assert.NotEqual(t, m1.Version, m3.Version)
	common.OptionMapRWMutex.Lock()
	rsPtr.DomainMainlandTarget = "cn2.adtyaicf.top"
	common.OptionMapRWMutex.Unlock()
	m4, err := BuildAdtyEdgeManifest(context.Background(), now.Add(7*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "cn2.adtyaicf.top", m4.DomainMainlandTarget)
	assert.NotEqual(t, m3.Version, m4.Version)
	common.OptionMapRWMutex.Lock()
	rsPtr.EdgeNodeIPs = nil
	rsPtr.DomainMainlandTarget = "cn.adtyaicf.top"
	common.OptionMapRWMutex.Unlock()

	// Renewal within 30 days: simulate failure first -> TXT still deleted, ready status preserved (>24h left).
	require.NoError(t, db.Model(&model.AdtyEdgeCert{}).Where("id = ?", wcRow.Id).Updates(map[string]any{
		"not_after":   now.Add(10 * 24 * time.Hour).Unix(),
		"next_run_at": 0,
	}).Error)
	acmeSrv.mu.Lock()
	acmeSrv.failFinalize = true
	acmeSrv.mu.Unlock()
	err = RunAdtyEdgeCertOnce(context.Background(), now.Add(10*time.Minute))
	require.Error(t, err)
	assert.Empty(t, cfTXTs, "TXT record must be deleted even when ACME finalize fails")
	require.NoError(t, db.First(&wcRow, wcRow.Id).Error)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, wcRow.Status, "valid cert with >24h left must keep ready status on renewal error")
	assert.NotEmpty(t, wcRow.LastError)
	assert.Equal(t, 1, wcRow.Attempts)
	assert.Greater(t, wcRow.NextRunAt, now.Add(10*time.Minute).Unix())

	// Recovery renewal succeeds when finalize recovers and backoff expires.
	acmeSrv.mu.Lock()
	acmeSrv.failFinalize = false
	acmeSrv.mu.Unlock()
	require.NoError(t, RetryAdtyEdgeCert(""))
	require.NoError(t, RunAdtyEdgeCertOnce(context.Background(), now.Add(11*time.Minute)))
	require.NoError(t, db.First(&wcRow, wcRow.Id).Error)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, wcRow.Status)
	assert.Empty(t, wcRow.LastError)
	assert.Equal(t, 0, wcRow.Attempts)
	assert.Greater(t, wcRow.NotAfter, now.Add(60*24*time.Hour).Unix())
}

func TestAdtyPhase4DNSSyncFailoverAndProbe(t *testing.T) {
	db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.EdgeNodeIP = "47.242.10.20"
		rs.EdgeProbeEnabled = true
	})

	var cfMu sync.Mutex
	nextID := 0
	records := map[string]AdtyCloudflareDNSRecord{}
	failCF := false
	hasConflict := func(ignoreID string, candidate AdtyCloudflareDNSRecord) bool {
		for id, rec := range records {
			if id == ignoreID || !strings.EqualFold(rec.Name, candidate.Name) {
				continue
			}
			if (candidate.Type == "CNAME" && (rec.Type == "A" || rec.Type == "AAAA" || rec.Type == "CNAME")) ||
				((candidate.Type == "A" || candidate.Type == "AAAA") && rec.Type == "CNAME") {
				return true
			}
		}
		return false
	}
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfMu.Lock()
		defer cfMu.Unlock()
		if failCF {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 500, "message": "boom"}}})
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf":
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			name := r.URL.Query().Get("name")
			typ := r.URL.Query().Get("type")
			var out []AdtyCloudflareDNSRecord
			for _, rec := range records {
				if (name == "" || rec.Name == name) && (typ == "" || rec.Type == typ) {
					out = append(out, rec)
				}
			}
			writeJSON(w, map[string]any{"success": true, "result": out})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			var rec AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &rec)
			if hasConflict("", rec) {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 81053, "message": "An A, AAAA, or CNAME record with that host already exists."}}})
				return
			}
			nextID++
			rec.Id = fmt.Sprintf("rec-%d", nextID)
			records[rec.Id] = rec
			writeJSON(w, map[string]any{"success": true, "result": rec})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			var rec AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &rec)
			if hasConflict(id, rec) {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 81053, "message": "An A, AAAA, or CNAME record with that host already exists."}}})
				return
			}
			rec.Id = id
			records[id] = rec
			writeJSON(w, map[string]any{"success": true, "result": rec})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(records, id)
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": id}})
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

	// Refuse syncing if domain_mainland_target collides with cname_target.
	rsPtr := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	rsPtr.DomainMainlandTarget = rsPtr.CnameTarget
	common.OptionMapRWMutex.Unlock()
	_, err := SyncAdtyEdgeMainlandDNS(context.Background())
	require.Error(t, err)
	common.OptionMapRWMutex.Lock()
	rsPtr.DomainMainlandTarget = "cn.adtyaicf.top"
	common.OptionMapRWMutex.Unlock()

	// Normal sync creates grey-cloud A record with TTL 60.
	state, err := SyncAdtyEdgeMainlandDNS(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "cn.adtyaicf.top", state.Target)
	assert.Equal(t, "A", state.RecordType)
	assert.Equal(t, "47.242.10.20", state.IP)
	assert.False(t, state.Proxied)
	assert.Equal(t, 60, state.TTL)

	// Failover to CF deletes A record and creates proxied CNAME -> fallback_origin (TTL=1).
	state, err = SetAdtyEdgeFailover(context.Background(), true)
	require.NoError(t, err)
	assert.Equal(t, "CNAME", state.RecordType)
	assert.Equal(t, "origin.adtyaicf.top", state.CNAMETarget)
	assert.True(t, state.Proxied)
	assert.Equal(t, 1, state.TTL)
	assert.True(t, adty_setting.GetResellerSetting().EdgeFailoverToCF)
	cfMu.Lock()
	require.Len(t, records, 1)
	for _, rec := range records {
		assert.Equal(t, "CNAME", rec.Type)
		assert.Equal(t, "origin.adtyaicf.top", rec.Content)
		assert.True(t, rec.Proxied)
	}
	cfMu.Unlock()

	// CF error prevents flipping stored failover flag.
	cfMu.Lock()
	failCF = true
	cfMu.Unlock()
	_, err = SetAdtyEdgeFailover(context.Background(), false)
	require.Error(t, err)
	assert.True(t, adty_setting.GetResellerSetting().EdgeFailoverToCF)

	// Switch back deletes CNAME and recreates grey-cloud A record once CF recovers.
	cfMu.Lock()
	failCF = false
	cfMu.Unlock()
	state, err = SetAdtyEdgeFailover(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, "A", state.RecordType)
	assert.Empty(t, state.CNAMETarget)
	assert.Equal(t, "47.242.10.20", state.IP)
	assert.False(t, state.Proxied)
	assert.Equal(t, 60, state.TTL)
	assert.False(t, adty_setting.GetResellerSetting().EdgeFailoverToCF)
	cfMu.Lock()
	require.Len(t, records, 1)
	for _, rec := range records {
		assert.Equal(t, "A", rec.Type)
		assert.Equal(t, "47.242.10.20", rec.Content)
		assert.False(t, rec.Proxied)
	}
	cfMu.Unlock()

	// Another replica enabled Cloudflare failover and this node's in-memory snapshot is still
	// stale (false): "sync now" must follow the persisted switch, not undo the failover.
	failoverKey := adty_setting.ResellerSettingModule + ".edge_failover_to_cf"
	require.NoError(t, db.Save(&model.Option{Key: failoverKey, Value: "true"}).Error)
	require.False(t, adty_setting.GetResellerSetting().EdgeFailoverToCF)
	state, err = SyncAdtyEdgeMainlandDNS(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "CNAME", state.RecordType)
	assert.True(t, state.Proxied)
	cfMu.Lock()
	require.Len(t, records, 1)
	for _, rec := range records {
		assert.Equal(t, "CNAME", rec.Type, "a stale replica must not point the entry back at the failed edge")
	}
	cfMu.Unlock()

	// When the persisted switch cannot be read, DNS is left untouched instead of guessed from memory.
	require.NoError(t, db.Migrator().RenameTable("options", "options_unreadable"))
	_, err = SyncAdtyEdgeMainlandDNS(context.Background())
	require.Error(t, err)
	require.NoError(t, db.Migrator().RenameTable("options_unreadable", "options"))
	cfMu.Lock()
	for _, rec := range records {
		assert.Equal(t, "CNAME", rec.Type)
	}
	cfMu.Unlock()

	// Back to the direct edge: the persisted switch is the single source for both directions.
	require.NoError(t, db.Save(&model.Option{Key: failoverKey, Value: "false"}).Error)
	state, err = SyncAdtyEdgeMainlandDNS(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "A", state.RecordType)
	assert.False(t, state.Proxied)
	cfMu.Lock()
	for _, rec := range records {
		assert.Equal(t, "A", rec.Type)
	}
	cfMu.Unlock()

	// Origin-to-edge HTTPS health probe test against a local TLS server with matching cert.
	site := model.AdtySite{OwnerUserId: 200, Subdomain: "alpha", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	dom := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "alpha.adtyai-fz.top", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "platform", DesiredState: "serve", Status: model.AdtySiteDomainActive,
	}
	require.NoError(t, db.Create(&dom).Error)

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(10), Subject: pkix.Name{CommonName: "Edge Probe Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(11), Subject: pkix.Name{CommonName: "*.adtyai-fz.top"},
		DNSNames: []string{"*.adtyai-fz.top"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)

	probeStatusCode := http.StatusOK
	edgeSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probeStatusCode != http.StatusOK {
			w.WriteHeader(probeStatusCode)
			return
		}
		writeJSON(w, AdtyDomainProbeIdentity{
			SiteID:   site.Id,
			Role:     model.AdtySiteDomainRoleSite,
			Hostname: "alpha.adtyai-fz.top",
		})
	}))
	edgeSrv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}},
	}
	edgeSrv.StartTLS()
	t.Cleanup(edgeSrv.Close)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	adtyEdgeProbeRootCAs = pool
	adtyEdgeProbeDialAddr = func(string) string { return edgeSrv.Listener.Addr().String() }

	probeState, err := RunAdtyEdgeProbeOnce(context.Background(), time.Now(), false)
	require.NoError(t, err)
	require.NotNil(t, probeState)
	assert.True(t, probeState.Healthy)
	assert.Equal(t, http.StatusOK, probeState.HTTPStatus)
	assert.Equal(t, "alpha.adtyai-fz.top", probeState.ProbeHost)
	assert.Equal(t, 1, probeState.ConsecutiveSuccesses)
	assert.Greater(t, probeState.CertNotAfter, time.Now().Unix())

	probeStatusCode = http.StatusBadGateway
	probeState, err = RunAdtyEdgeProbeOnce(context.Background(), time.Now().Add(time.Minute), false)
	require.NoError(t, err)
	assert.False(t, probeState.Healthy)
	assert.Equal(t, http.StatusBadGateway, probeState.HTTPStatus)
	assert.Equal(t, 1, probeState.ConsecutiveFailures)
	assert.NotEmpty(t, probeState.LastError)
}

func TestAdtyMultiNodeProbeAutoEjectAndRecovery(t *testing.T) {
	ip1 := "47.242.10.20"
	ip2 := "47.242.10.21"
	db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.EdgeNodeIP = ip1
		rs.EdgeNodeIPs = []string{ip1, ip2}
		rs.EdgeProbeEnabled = true
		rs.EdgeAutoFailover = true
	})

	var cfMu sync.Mutex
	nextID := 0
	records := map[string]AdtyCloudflareDNSRecord{}
	hasConflict := func(ignoreID string, candidate AdtyCloudflareDNSRecord) bool {
		for id, rec := range records {
			if id == ignoreID || !strings.EqualFold(rec.Name, candidate.Name) {
				continue
			}
			if (candidate.Type == "CNAME" && (rec.Type == "A" || rec.Type == "AAAA" || rec.Type == "CNAME")) ||
				((candidate.Type == "A" || candidate.Type == "AAAA") && rec.Type == "CNAME") {
				return true
			}
		}
		return false
	}
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfMu.Lock()
		defer cfMu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf":
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			name := r.URL.Query().Get("name")
			typ := r.URL.Query().Get("type")
			var out []AdtyCloudflareDNSRecord
			for _, rec := range records {
				if (name == "" || rec.Name == name) && (typ == "" || rec.Type == typ) {
					out = append(out, rec)
				}
			}
			writeJSON(w, map[string]any{"success": true, "result": out})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			var rec AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &rec)
			if hasConflict("", rec) {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 81053, "message": "An A, AAAA, or CNAME record with that host already exists."}}})
				return
			}
			nextID++
			rec.Id = fmt.Sprintf("rec-%d", nextID)
			records[rec.Id] = rec
			writeJSON(w, map[string]any{"success": true, "result": rec})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			var rec AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &rec)
			if hasConflict(id, rec) {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 81053, "message": "An A, AAAA, or CNAME record with that host already exists."}}})
				return
			}
			rec.Id = id
			records[id] = rec
			writeJSON(w, map[string]any{"success": true, "result": rec})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(records, id)
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": id}})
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

	cfSnapshot := func() (ips []string, cname string, proxied bool) {
		cfMu.Lock()
		defer cfMu.Unlock()
		for _, rec := range records {
			if rec.Name != "cn.adtyaicf.top" {
				continue
			}
			switch rec.Type {
			case "A":
				ips = append(ips, rec.Content)
				proxied = rec.Proxied
			case "CNAME":
				cname = rec.Content
				proxied = rec.Proxied
			}
		}
		return ips, cname, proxied
	}

	// Sync initial 2-node grey-cloud round-robin A records.
	syncState, err := SyncAdtyEdgeMainlandDNS(context.Background())
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{ip1, ip2}, syncState.IPs)
	assert.False(t, syncState.Proxied)
	liveIPs, liveCNAME, liveProxied := cfSnapshot()
	assert.ElementsMatch(t, []string{ip1, ip2}, liveIPs)
	assert.Empty(t, liveCNAME)
	assert.False(t, liveProxied)

	// Setup site + two local TLS servers simulating HK VPS-1 and HK VPS-2.
	site := model.AdtySite{OwnerUserId: 210, Subdomain: "beta", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	dom := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "beta.adtyai-fz.top", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "platform", DesiredState: "serve", Status: model.AdtySiteDomainActive,
	}
	require.NoError(t, db.Create(&dom).Error)

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(20), Subject: pkix.Name{CommonName: "Multi Edge Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(21), Subject: pkix.Name{CommonName: "*.adtyai-fz.top"},
		DNSNames: []string{"*.adtyai-fz.top"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	require.NoError(t, err)

	var statusMu sync.Mutex
	nodeStatus := map[string]int{ip1: http.StatusOK, ip2: http.StatusOK}
	makeEdgeServer := func(ip string) *httptest.Server {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			statusMu.Lock()
			code := nodeStatus[ip]
			statusMu.Unlock()
			if code != http.StatusOK {
				w.WriteHeader(code)
				return
			}
			writeJSON(w, AdtyDomainProbeIdentity{
				SiteID:   site.Id,
				Role:     model.AdtySiteDomainRoleSite,
				Hostname: "beta.adtyai-fz.top",
			})
		}))
		srv.TLS = &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}},
		}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv
	}
	srv1 := makeEdgeServer(ip1)
	srv2 := makeEdgeServer(ip2)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	adtyEdgeProbeRootCAs = pool
	adtyEdgeProbeDialAddr = func(nodeIP string) string {
		if nodeIP == ip2 {
			return srv2.Listener.Addr().String()
		}
		return srv1.Listener.Addr().String()
	}

	t0 := time.Now()
	// 1. Both healthy -> 2/2 healthy, both in DNS.
	p, err := RunAdtyEdgeProbeOnce(context.Background(), t0, false)
	require.NoError(t, err)
	assert.True(t, p.Healthy)
	assert.Equal(t, 2, p.HealthyCount)
	assert.Equal(t, 2, p.TotalCount)
	require.Len(t, p.Nodes, 2)
	assert.False(t, p.Nodes[0].Ejected)
	assert.False(t, p.Nodes[1].Ejected)

	// 2. Node 2 fails twice -> anti-flapping keeps both IPs in DNS.
	statusMu.Lock()
	nodeStatus[ip2] = http.StatusBadGateway
	statusMu.Unlock()
	for step := 1; step <= 2; step++ {
		p, err = RunAdtyEdgeProbeOnce(context.Background(), t0.Add(time.Duration(step)*time.Minute), false)
		require.NoError(t, err)
		assert.Equal(t, 1, p.HealthyCount)
		assert.Equal(t, step, p.Nodes[1].ConsecutiveFailures)
		assert.False(t, p.Nodes[1].Ejected)
		liveIPs, liveCNAME, liveProxied = cfSnapshot()
		assert.ElementsMatch(t, []string{ip1, ip2}, liveIPs)
		assert.Empty(t, liveCNAME)
		assert.False(t, liveProxied)
	}

	// 3. Node 2 fails 3rd consecutive time -> ejected from Cloudflare DNS automatically.
	p, err = RunAdtyEdgeProbeOnce(context.Background(), t0.Add(3*time.Minute), false)
	require.NoError(t, err)
	assert.True(t, p.Nodes[1].Ejected)
	assert.False(t, p.AutoFailoverActive)
	assert.Equal(t, "ejected_unhealthy", p.LastAutoAction)
	assert.Equal(t, []string{ip1}, p.ActiveDNSIPs)
	liveIPs, liveCNAME, liveProxied = cfSnapshot()
	assert.Equal(t, []string{ip1}, liveIPs)
	assert.Empty(t, liveCNAME)
	assert.False(t, liveProxied)

	// 4. Node 1 also fails 3 times -> all nodes ejected -> auto-failover to Cloudflare CNAME (proxied)!
	statusMu.Lock()
	nodeStatus[ip1] = http.StatusServiceUnavailable
	statusMu.Unlock()
	for step := 4; step <= 6; step++ {
		p, err = RunAdtyEdgeProbeOnce(context.Background(), t0.Add(time.Duration(step)*time.Minute), false)
		require.NoError(t, err)
	}
	assert.True(t, p.Nodes[0].Ejected)
	assert.True(t, p.Nodes[1].Ejected)
	assert.True(t, p.AutoFailoverActive)
	assert.Equal(t, "auto_failover_cf", p.LastAutoAction)
	assert.False(t, adty_setting.GetResellerSetting().EdgeFailoverToCF, "manual failover switch must stay unchanged")
	liveIPs, liveCNAME, liveProxied = cfSnapshot()
	assert.Empty(t, liveIPs, "dead HK edge A records must be removed on Cloudflare failover")
	assert.Equal(t, "origin.adtyaicf.top", liveCNAME)
	assert.True(t, liveProxied)

	// 5. Node 2 recovers once (still ejected), recovers 2nd time -> deletes CNAME and restores ip2 to grey-cloud DNS while ip1 stays ejected.
	statusMu.Lock()
	nodeStatus[ip2] = http.StatusOK
	statusMu.Unlock()
	p, err = RunAdtyEdgeProbeOnce(context.Background(), t0.Add(7*time.Minute), false)
	require.NoError(t, err)
	assert.True(t, p.Nodes[1].Ejected)
	assert.True(t, p.AutoFailoverActive)

	p, err = RunAdtyEdgeProbeOnce(context.Background(), t0.Add(8*time.Minute), false)
	require.NoError(t, err)
	assert.False(t, p.Nodes[1].Ejected)
	assert.True(t, p.Nodes[0].Ejected)
	assert.False(t, p.AutoFailoverActive)
	assert.Equal(t, []string{ip2}, p.ActiveDNSIPs)
	liveIPs, liveCNAME, liveProxied = cfSnapshot()
	assert.Equal(t, []string{ip2}, liveIPs)
	assert.Empty(t, liveCNAME)
	assert.False(t, liveProxied)

	// 6. Manual failover locks Cloudflare orange-cloud CNAME even while nodes are healthy; switching back restores both IPs.
	statusMu.Lock()
	nodeStatus[ip1] = http.StatusOK
	statusMu.Unlock()
	_, err = SetAdtyEdgeFailover(context.Background(), true)
	require.NoError(t, err)
	p, err = RunAdtyEdgeProbeOnce(context.Background(), t0.Add(9*time.Minute), false)
	require.NoError(t, err)
	assert.Equal(t, 2, p.HealthyCount)
	liveIPs, liveCNAME, liveProxied = cfSnapshot()
	assert.Empty(t, liveIPs)
	assert.Equal(t, "origin.adtyaicf.top", liveCNAME)
	assert.True(t, liveProxied, "manual Cloudflare failover must not be undone by probe")

	_, err = SetAdtyEdgeFailover(context.Background(), false)
	require.NoError(t, err)
	liveIPs, liveCNAME, liveProxied = cfSnapshot()
	assert.ElementsMatch(t, []string{ip1, ip2}, liveIPs)
	assert.Empty(t, liveCNAME)
	assert.False(t, liveProxied)
}

func TestAdtyEdgeLegacyMainHostCannotBecomeTenantRoute(t *testing.T) {
	const host = "shop.adtyai-fz.top"
	db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.EdgeMainSiteEnabled = true
		rs.EdgeMainSiteHost = host
	})
	now := time.Now()
	ctx := t.Context()
	before, err := BuildAdtyEdgeManifest(ctx, now)
	require.NoError(t, err)
	require.Equal(t, host, before.MainSiteHost)

	// A second node moved ServerAddress; this node has not reloaded yet.
	require.NoError(t, db.Create(&model.Option{Key: "ServerAddress", Value: "https://new.business.net"}).Error)
	withdrawn, _, unchanged, err := BuildAdtyEdgeManifestIfModified(ctx, now, before.Version)
	require.NoError(t, err)
	require.False(t, unchanged)
	require.Empty(t, withdrawn.MainSiteHost)
	assert.Empty(t, withdrawn.CustomDomains)

	// Once the new ServerAddress is loaded locally, the stale Edge name
	// must not fall through to a legacy or materialized tenant website.
	common.OptionMapRWMutex.Lock()
	system_setting.ServerAddress = "https://new.business.net"
	common.OptionMapRWMutex.Unlock()
	site := model.AdtySite{OwnerUserId: 19, Subdomain: "shop", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	legacy, err := BuildAdtyEdgeManifest(ctx, now)
	require.NoError(t, err)
	assert.NotContains(t, legacy.PlatformSubdomains, host)
	require.NoError(t, db.Create(&model.AdtySiteDomain{SiteId: site.Id, Hostname: host, ManagedBy: "platform", Role: model.AdtySiteDomainRoleSite, Status: model.AdtySiteDomainActive, DesiredState: "serve"}).Error)
	cfg := resellerSetting()
	names, err := adtyEnsureEdgeCertRows(ctx, cfg, adtyEdgeACMEEnvironment(cfg), now)
	require.NoError(t, err)
	assert.NotContains(t, names, host)
	target, _, _, err := adtySelectEdgeProbeTargetAt(ctx, cfg, now)
	require.NoError(t, err)
	assert.Equal(t, "adty-edge-probe.adtyai-fz.top", target)
	current, err := BuildAdtyEdgeManifest(ctx, now)
	require.NoError(t, err)
	assert.Empty(t, current.MainSiteHost)
	assert.Empty(t, current.CustomDomains)
	assert.NotContains(t, current.PlatformSubdomains, host)
	assert.NotContains(t, current.RedirectOnlyPlatformSubdomains, host)
}

func TestAdtyEdgeMainSiteCertManifestAndValidation(t *testing.T) {
	// Settings validation for main site edge fields.
	cfg := adty_setting.DefaultResellerSetting()
	cfg.EdgeMainSiteEnabled = true
	cfg.EdgeMainSiteHost = ""
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_main_site_enabled": "true"}))

	cfg.EdgeMainSiteHost = "not a host"
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_main_site_host": "not a host"}))

	cfg.EdgeMainSiteHost = cfg.DomainMainlandTarget
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_main_site_enabled": "true", "edge_main_site_host": cfg.DomainMainlandTarget}))

	cfg.EdgeMainSiteHost = "www.adtyai.com"
	cfg.EdgeMainSiteOriginSNI = "bad host"
	require.Error(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{"edge_main_site_origin_sni": "bad host"}))

	cfg.EdgeMainSiteOriginSNI = "www.adtyai.com"
	require.NoError(t, adty_setting.ValidateResellerPatch(&cfg, false, map[string]string{
		"edge_main_site_enabled":    "true",
		"edge_main_site_host":       "www.adtyai.com",
		"edge_main_site_origin_sni": "www.adtyai.com",
	}))

	// End-to-end ACME issuance + manifest + status for main site website domain.
	db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.EdgeMainSiteEnabled = true
		rs.EdgeMainSiteHost = "www.adtyai.com"
		rs.EdgeMainSiteOriginSNI = "www.adtyai.com"
	})
	acmeSrv := newMockACMEServer(t)
	adtyEdgeACMEDirectoryURL = func(bool) string { return acmeSrv.server.URL + "/directory" }
	adtyEdgeACMEHTTPClient = acmeSrv.server.Client()

	var cfMu sync.Mutex
	cfTXTs := map[string]AdtyCloudflareDNSRecord{}
	cfCreatedCount := 0
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfMu.Lock()
		defer cfMu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf":
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			var body AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &body)
			cfCreatedCount++
			body.Id = fmt.Sprintf("txt-%d", cfCreatedCount)
			cfTXTs[body.Id] = body
			writeJSON(w, map[string]any{"success": true, "result": body})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(cfTXTs, id)
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": id}})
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

	cnameMap := map[string]string{}
	adtyEdgeLookupCNAME = func(_ context.Context, name string) (string, error) {
		if target, ok := cnameMap[strings.ToLower(name)]; ok {
			return target + ".", nil
		}
		return "", &net.DNSError{IsNotFound: true}
	}
	adtyEdgeLookupTXT = func(_ context.Context, name string) ([]string, error) {
		cfMu.Lock()
		defer cfMu.Unlock()
		var out []string
		for _, rec := range cfTXTs {
			if rec.Name == name {
				out = append(out, rec.Content)
			}
		}
		return out, nil
	}

	now := time.Now()
	// Before CNAME is set, manifest includes www.adtyai.com as passthrough_cf with custom origin_sni.
	require.NoError(t, RunAdtyEdgeCertOnce(context.Background(), now))
	mBefore, err := BuildAdtyEdgeManifest(context.Background(), now)
	require.NoError(t, err)
	require.Len(t, mBefore.CustomDomains, 1)
	assert.Equal(t, "www.adtyai.com", mBefore.CustomDomains[0].Hostname)
	assert.Equal(t, "passthrough_cf", mBefore.CustomDomains[0].Action)
	assert.Equal(t, "www.adtyai.com", mBefore.CustomDomains[0].OriginSNI)

	statusBefore, err := GetAdtyEdgeStatus()
	require.NoError(t, err)
	require.NotNil(t, statusBefore.MainSiteCert)
	assert.Equal(t, "www.adtyai.com", statusBefore.MainSiteCert.CertName)
	assert.Equal(t, "_acme-challenge.www.adtyai.com", statusBefore.MainSiteCert.ChallengeHost)
	assert.Equal(t, "main.acme.adtyaicf.top", statusBefore.MainSiteCert.AliasFQDN)
	assert.Equal(t, model.AdtyEdgeCertStatusWaitingDNS, statusBefore.MainSiteCert.Status)

	// Add _acme-challenge.www.adtyai.com -> main.acme.adtyaicf.top and trigger retry + issue.
	cnameMap["_acme-challenge.www.adtyai.com"] = "main.acme.adtyaicf.top"
	require.NoError(t, RetryAdtyEdgeCert("www.adtyai.com"))
	require.NoError(t, RunAdtyEdgeCertOnce(context.Background(), now.Add(3*time.Minute)))

	var mainRow model.AdtyEdgeCert
	require.NoError(t, db.Where("cert_name = ?", "www.adtyai.com").First(&mainRow).Error)
	assert.Equal(t, model.AdtyEdgeCertKindMain, mainRow.Kind)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, mainRow.Status)

	mAfter, err := BuildAdtyEdgeManifest(context.Background(), now.Add(4*time.Minute))
	require.NoError(t, err)
	require.Len(t, mAfter.CustomDomains, 1)
	assert.Equal(t, "www.adtyai.com", mAfter.CustomDomains[0].Hostname)
	assert.Equal(t, "terminate", mAfter.CustomDomains[0].Action)
	assert.Equal(t, "www.adtyai.com", mAfter.CustomDomains[0].OriginSNI)
	assert.NotEmpty(t, mAfter.CustomDomains[0].CertPEM)
	assert.NotEmpty(t, mAfter.CustomDomains[0].KeyPEM)

	statusAfter, err := GetAdtyEdgeStatus()
	require.NoError(t, err)
	require.NotNil(t, statusAfter.MainSiteCert)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, statusAfter.MainSiteCert.Status)

	// Disabling edge_main_site_enabled removes main site from manifest and status summary.
	rsPtr := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	rsPtr.EdgeMainSiteEnabled = false
	common.OptionMapRWMutex.Unlock()
	mDisabled, err := BuildAdtyEdgeManifest(context.Background(), now.Add(5*time.Minute))
	require.NoError(t, err)
	assert.Empty(t, mDisabled.CustomDomains)
	statusDisabled, err := GetAdtyEdgeStatus()
	require.NoError(t, err)
	assert.Nil(t, statusDisabled.MainSiteCert)
}

func TestEdgeCertParallelPendingIssuanceAndOnDemandOwnerCheck(t *testing.T) {
	db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.EdgeMainlandEnabled = true
		rs.EdgeACMEAliasSuffix = "acme.adtyaicf.top"
		rs.DomainMainlandTarget = "cn.adtyaicf.top"
		rs.RootDomains = []string{"adtyai-fz.top"}
	})
	acmeSrv := newMockACMEServer(t)
	adtyEdgeACMEDirectoryURL = func(bool) string { return acmeSrv.server.URL + "/directory" }
	adtyEdgeACMEHTTPClient = acmeSrv.server.Client()

	var cfMu sync.Mutex
	cfTXTs := map[string]AdtyCloudflareDNSRecord{}
	cfSeq := 0
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfMu.Lock()
		defer cfMu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf":
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			var body AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &body)
			cfSeq++
			body.Id = fmt.Sprintf("txt-p-%d", cfSeq)
			cfTXTs[body.Id] = body
			writeJSON(w, map[string]any{"success": true, "result": body})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(cfTXTs, id)
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": id}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(cfSrv.Close)

	AdtyCloudflare = &AdtyCloudflareClient{BaseURL: cfSrv.URL, HTTP: cfSrv.Client(), Token: func() string { return "tok" }}

	site := model.AdtySite{OwnerUserId: 801, Subdomain: "par", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)

	pendingDom := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "www.parallel.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "serve", Status: model.AdtySiteDomainPending, EdgeACMEAlias: "d90-aabbccdd",
	}
	activeDom := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "www.ondemand.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "serve", Status: model.AdtySiteDomainActive, EdgeACMEAlias: "d91-11223344",
		LastCheckedAt: time.Now().Add(-time.Minute).Unix(),
	}
	require.NoError(t, db.Create(&pendingDom).Error)
	require.NoError(t, db.Create(&activeDom).Error)

	cnameMap := map[string]string{
		"_acme-challenge.www.parallel.example.com": "d90-aabbccdd.acme.adtyaicf.top",
	}
	adtyEdgeLookupCNAME = func(_ context.Context, name string) (string, error) {
		if target, ok := cnameMap[strings.ToLower(name)]; ok {
			return target + ".", nil
		}
		return "", &net.DNSError{IsNotFound: true}
	}
	adtyEdgeLookupTXT = func(_ context.Context, name string) ([]string, error) {
		cfMu.Lock()
		defer cfMu.Unlock()
		var out []string
		for _, rec := range cfTXTs {
			if rec.Name == name {
				out = append(out, rec.Content)
			}
		}
		return out, nil
	}

	// 1. Background RunAdtyEdgeCertOnce pre-issues cert for pending custom site domain in parallel,
	//    while BuildAdtyEdgeManifest still keeps the pending domain excluded until status=active.
	now := time.Now()
	require.NoError(t, RunAdtyEdgeCertOnce(context.Background(), now))
	var refreshedPending model.AdtySiteDomain
	require.NoError(t, db.First(&refreshedPending, pendingDom.Id).Error)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, refreshedPending.EdgeCertStatus)

	mPending, err := BuildAdtyEdgeManifest(context.Background(), now.Add(time.Minute))
	require.NoError(t, err)
	for _, entry := range mPending.CustomDomains {
		assert.NotEqual(t, "www.parallel.example.com", entry.Hostname, "pending domain must not enter edge manifest before activation")
	}

	// 2. Owner clicks "Check certificate" on an already-active site domain via CheckAdtySiteDomainNow.
	cnameMap["_acme-challenge.www.ondemand.example.com"] = "d91-11223344.acme.adtyaicf.top"
	checkedActive, err := CheckAdtySiteDomainNow(context.Background(), 801, activeDom.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEdgeCertStatusReady, checkedActive.EdgeCertStatus)
	assert.Empty(t, checkedActive.EdgeCertError)
}

func TestAdtyEdgeFailoverCNAMETargetFallbackAndMutualExclusion(t *testing.T) {
	ip1 := "47.242.10.20"
	ip2 := "47.242.10.21"
	setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.EdgeNodeIP = ip1
		rs.EdgeNodeIPs = []string{ip1, ip2}
		rs.FallbackOrigin = "origin.adtyaicf.top"
		rs.CnameTarget = "edge.adtyaicf.top"
	})

	var cfMu sync.Mutex
	nextID := 0
	writeCalls := 0
	records := map[string]AdtyCloudflareDNSRecord{
		"seed-a1":   {Id: "seed-a1", Type: "A", Name: "cn.adtyaicf.top", Content: ip1, TTL: 60, Proxied: false},
		"seed-a2":   {Id: "seed-a2", Type: "A", Name: "cn.adtyaicf.top", Content: ip2, TTL: 60, Proxied: false},
		"seed-aaaa": {Id: "seed-aaaa", Type: "AAAA", Name: "cn.adtyaicf.top", Content: "2001:db8::1", TTL: 60, Proxied: false},
	}
	hasConflict := func(ignoreID string, candidate AdtyCloudflareDNSRecord) bool {
		for id, rec := range records {
			if id == ignoreID || !strings.EqualFold(rec.Name, candidate.Name) {
				continue
			}
			if (candidate.Type == "CNAME" && (rec.Type == "A" || rec.Type == "AAAA" || rec.Type == "CNAME")) ||
				((candidate.Type == "A" || candidate.Type == "AAAA") && rec.Type == "CNAME") {
				return true
			}
		}
		return false
	}
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfMu.Lock()
		defer cfMu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf":
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": "zone-adtyaicf", "name": "adtyaicf.top"}})
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			name := r.URL.Query().Get("name")
			typ := r.URL.Query().Get("type")
			var out []AdtyCloudflareDNSRecord
			for _, rec := range records {
				if (name == "" || rec.Name == name) && (typ == "" || rec.Type == typ) {
					out = append(out, rec)
				}
			}
			writeJSON(w, map[string]any{"success": true, "result": out})
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone-adtyaicf/dns_records":
			writeCalls++
			var rec AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &rec)
			if hasConflict("", rec) {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 81053, "message": "An A, AAAA, or CNAME record with that host already exists."}}})
				return
			}
			nextID++
			rec.Id = fmt.Sprintf("rec-%d", nextID)
			records[rec.Id] = rec
			writeJSON(w, map[string]any{"success": true, "result": rec})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			writeCalls++
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			var rec AdtyCloudflareDNSRecord
			_ = common.DecodeJson(r.Body, &rec)
			if hasConflict(id, rec) {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"success": false, "errors": []map[string]any{{"code": 81053, "message": "An A, AAAA, or CNAME record with that host already exists."}}})
				return
			}
			rec.Id = id
			records[id] = rec
			writeJSON(w, map[string]any{"success": true, "result": rec})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/zones/zone-adtyaicf/dns_records/"):
			writeCalls++
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			delete(records, id)
			writeJSON(w, map[string]any{"success": true, "result": map[string]string{"id": id}})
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

	// 1. Multiple A + AAAA -> failover deletes conflicting A/AAAA first, then creates proxied CNAME -> FallbackOrigin.
	state, err := SetAdtyEdgeFailover(context.Background(), true)
	require.NoError(t, err)
	assert.Equal(t, "CNAME", state.RecordType)
	assert.Equal(t, "origin.adtyaicf.top", state.CNAMETarget)
	assert.True(t, state.Proxied)
	assert.Equal(t, 1, state.TTL)

	// 2. Repeating failover when CNAME already matches is idempotent (zero DNS writes).
	cfMu.Lock()
	writesBefore := writeCalls
	cfMu.Unlock()
	state, err = SetAdtyEdgeFailover(context.Background(), true)
	require.NoError(t, err)
	assert.Equal(t, "origin.adtyaicf.top", state.CNAMETarget)
	cfMu.Lock()
	assert.Equal(t, writesBefore, writeCalls, "idempotent CNAME failover should not issue redundant writes")
	cfMu.Unlock()

	// 3. When FallbackOrigin is empty, failover uses CnameTarget instead.
	rsPtr := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	rsPtr.FallbackOrigin = ""
	common.OptionMapRWMutex.Unlock()
	state, err = SetAdtyEdgeFailover(context.Background(), true)
	require.NoError(t, err)
	assert.Equal(t, "CNAME", state.RecordType)
	assert.Equal(t, "edge.adtyaicf.top", state.CNAMETarget)
	assert.True(t, state.Proxied)

	// 4. Switching back to HK edge deletes CNAME first, then creates multi-node grey-cloud A records without 81053 collision.
	state, err = SetAdtyEdgeFailover(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, "A", state.RecordType)
	assert.Empty(t, state.CNAMETarget)
	assert.ElementsMatch(t, []string{ip1, ip2}, state.IPs)
	assert.False(t, state.Proxied)
	assert.Equal(t, 60, state.TTL)

	// 5. When both FallbackOrigin and CnameTarget are empty, failover must refuse instead of degrading to a proxied A record.
	common.OptionMapRWMutex.Lock()
	rsPtr.FallbackOrigin = ""
	rsPtr.CnameTarget = ""
	common.OptionMapRWMutex.Unlock()
	cfMu.Lock()
	writesBeforeRefusal := writeCalls
	cfMu.Unlock()
	_, err = SetAdtyEdgeFailover(context.Background(), true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Configure fallback origin or Cloudflare CNAME target")
	assert.False(t, adty_setting.GetResellerSetting().EdgeFailoverToCF)
	cfMu.Lock()
	assert.Equal(t, writesBeforeRefusal, writeCalls, "missing failover CNAME targets must not issue DNS mutations")
	for _, rec := range records {
		assert.False(t, rec.Proxied && rec.Type == "A", "must never create a proxied A record pointing to HK edge IP")
	}
	cfMu.Unlock()
}

func TestAdtyEdgeACMEAccountConcurrentInsertMissingReReadReturnsError(t *testing.T) {
	setupEdgeTestEnv(t, nil)
	acmeSrv := newMockACMEServer(t)
	adtyEdgeACMEDirectoryURL = func(bool) string { return acmeSrv.server.URL + "/directory" }
	adtyEdgeACMEHTTPClient = acmeSrv.server.Client()

	origGet := adtyGetEdgeACMEAccount
	origInsert := adtyInsertEdgeACMEAccountIfAbsent
	t.Cleanup(func() {
		adtyGetEdgeACMEAccount = origGet
		adtyInsertEdgeACMEAccountIfAbsent = origInsert
	})

	// Case 1: !inserted and re-read returns (nil, false, nil) must return an explicit error, never (nil, nil).
	adtyGetEdgeACMEAccount = func(_ *gorm.DB, _ string) (*model.AdtyEdgeACMEAccount, bool, error) {
		return nil, false, nil
	}
	adtyInsertEdgeACMEAccountIfAbsent = func(_ *gorm.DB, _ model.AdtyEdgeACMEAccount) (bool, error) {
		return false, nil
	}
	client, err := adtyLoadOrRegisterACMEAccount(context.Background(), model.AdtyEdgeACMEEnvProduction)
	require.Error(t, err)
	assert.Nil(t, client)

	// Case 2: !inserted and re-read returns (nil, true, nil) must also return an explicit error, never (nil, nil).
	calls := 0
	adtyGetEdgeACMEAccount = func(_ *gorm.DB, _ string) (*model.AdtyEdgeACMEAccount, bool, error) {
		calls++
		if calls == 1 {
			return nil, false, nil
		}
		return nil, true, nil
	}
	client, err = adtyLoadOrRegisterACMEAccount(context.Background(), model.AdtyEdgeACMEEnvProduction)
	require.Error(t, err)
	assert.Nil(t, client)

	// Case 3: !inserted and re-read finds the winning concurrent account -> returns valid client using winning key.
	winKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	winPEM, err := adtyEncodeECPrivateKeyPEM(winKey)
	require.NoError(t, err)
	winSealed, err := model.SealAdtyPurposeSecret(adtyEdgeACMEAccountPurpose(model.AdtyEdgeACMEEnvProduction), winPEM)
	require.NoError(t, err)
	calls = 0
	adtyGetEdgeACMEAccount = func(_ *gorm.DB, env string) (*model.AdtyEdgeACMEAccount, bool, error) {
		calls++
		if calls == 1 {
			return nil, false, nil
		}
		return &model.AdtyEdgeACMEAccount{
			Environment:  env,
			AccountURI:   acmeSrv.server.URL + "/acct/winning",
			KeyEncrypted: winSealed,
		}, true, nil
	}
	client, err = adtyLoadOrRegisterACMEAccount(context.Background(), model.AdtyEdgeACMEEnvProduction)
	require.NoError(t, err)
	require.NotNil(t, client)
	ecKey, ok := client.Key.(*ecdsa.PrivateKey)
	require.True(t, ok)
	assert.True(t, ecKey.Equal(winKey))
}
