package model

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func openIsolatedPG18Schema(t *testing.T, baseDSN string) *gorm.DB {
	t.Helper()
	adminDB, err := gorm.Open(postgres.Open(baseDSN), &gorm.Config{})
	require.NoError(t, err)
	adminSQL, err := adminDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = adminSQL.Close() })

	schema := fmt.Sprintf("adty_edge_mig_%d", time.Now().UnixNano())
	require.NoError(t, adminDB.Exec(fmt.Sprintf(`CREATE SCHEMA "%s"`, schema)).Error)
	t.Cleanup(func() {
		_ = adminDB.Exec(fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, schema)).Error
	})

	scopedDSN := baseDSN
	if parsed, parseErr := url.Parse(baseDSN); parseErr == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		q := parsed.Query()
		q.Set("search_path", schema)
		parsed.RawQuery = q.Encode()
		scopedDSN = parsed.String()
	} else {
		scopedDSN = baseDSN + " search_path=" + schema
	}

	db, err := gorm.Open(postgres.Open(scopedDSN), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

// TestAdtyEdgeMigrationPostgres18 verifies fresh and repeated startup migration
// on a real PostgreSQL 18 instance when ADTY_TEST_PG18_DSN is configured.
func TestAdtyEdgeMigrationPostgres18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN to run PostgreSQL 18 schema/migration verification")
	}

	db := openIsolatedPG18Schema(t, dsn)

	var versionNum int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&versionNum).Error)
	t.Logf("PostgreSQL server_version_num=%d", versionNum)
	require.GreaterOrEqual(t, versionNum, 180000, "verification must run on PostgreSQL 18")
	require.Less(t, versionNum, 190000, "verification must run on PostgreSQL 18")

	// Fresh DB startup migration.
	require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &Token{}, &PaymentOrder{}))
	require.NoError(t, MigrateAdtyTablesOn(db))

	for _, table := range []string{"adty_edge_certs", "adty_site_domains", "options"} {
		require.True(t, db.Migrator().HasTable(table), "expected table %s", table)
	}
	for _, col := range []string{"edge_acme_alias", "edge_cert_status", "edge_cert_error", "edge_cert_not_after"} {
		require.True(t, db.Migrator().HasColumn(&AdtySiteDomain{}, col), "expected adty_site_domains.%s", col)
	}

	// Verify unique constraints, upserts, and round-trip persistence on PostgreSQL 18.
	now := time.Now().Unix()
	cert := AdtyEdgeCert{
		CertName:    "*.adtyai-fz.top",
		Kind:        AdtyEdgeCertKindWildcard,
		AliasFQDN:   "wild.acme.adtyaicf.top",
		Environment: AdtyEdgeACMEEnvProduction,
		Status:      AdtyEdgeCertStatusReady,
		NotBefore:   now,
		NotAfter:    now + 90*86400,
	}
	require.NoError(t, db.Create(&cert).Error)
	staging := cert
	staging.Id = 0
	staging.Environment = AdtyEdgeACMEEnvStaging
	staging.CertPEM = "staging certificate"
	require.NoError(t, db.Create(&staging).Error, "both environments must coexist")
	duplicate := staging
	duplicate.Id = 0
	require.Error(t, db.Create(&duplicate).Error, "same certificate/environment remains unique")

	acct := AdtyEdgeACMEAccount{
		Environment:  AdtyEdgeACMEEnvProduction,
		AccountURI:   "https://acme-v02.api.letsencrypt.org/acme/acct/1",
		KeyEncrypted: "adty:secret:v1:placeholder",
	}
	inserted, err := InsertAdtyEdgeACMEAccountIfAbsent(db, acct)
	require.NoError(t, err)
	require.True(t, inserted)

	state := AdtyEdgeState{StateKey: AdtyEdgeStateKeyManifestPull, Value: `{"version":"v1"}`, UpdatedAt: now}
	require.NoError(t, WriteAdtyEdgeStateRow(db, state))
	state.Value = `{"version":"v2"}`
	require.NoError(t, WriteAdtyEdgeStateRow(db, state))

	// Repeated startup migration (idempotency check).
	legacyEvent := AdtySiteEarningEvent{OperationKey: "migration-legacy", SiteId: 1, UserId: 1, Quota: 1}
	require.NoError(t, db.Create(&legacyEvent).Error)
	factEvent := AdtySiteEarningEvent{OperationKey: "migration-partner-facts", SiteId: 1, UserId: 1, Quota: -1,
		PartnerAccounting: AdtyJSONObject[AdtyPartnerEventAccounting]{Data: &AdtyPartnerEventAccounting{
			Version: 1, SourcesKnown: true, Sources: []AdtyPartnerRefundSource{{OperationKey: legacyEvent.OperationKey, Quota: 1}},
		}}}
	require.NoError(t, db.Create(&factEvent).Error)
	var columnType string
	require.NoError(t, db.Raw("SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'adty_site_earning_events' AND column_name = 'partner_accounting'").Scan(&columnType).Error)
	assert.Equal(t, "jsonb", columnType)
	require.NoError(t, MigrateAdtyTablesOn(db))
	var oldEvent, reloadedEvent AdtySiteEarningEvent
	require.NoError(t, db.First(&oldEvent, "operation_key = ?", legacyEvent.OperationKey).Error)
	assert.Nil(t, oldEvent.PartnerAccounting.Data, "historical unknown must remain SQL NULL")
	require.NoError(t, db.First(&reloadedEvent, "operation_key = ?", factEvent.OperationKey).Error)
	require.NotNil(t, reloadedEvent.PartnerAccounting.Data)
	assert.Equal(t, factEvent.PartnerAccounting.Data.Sources, reloadedEvent.PartnerAccounting.Data.Sources)

	var reloadedCert AdtyEdgeCert
	require.NoError(t, db.Where("cert_name = ? AND environment = ?", "*.adtyai-fz.top", AdtyEdgeACMEEnvProduction).First(&reloadedCert).Error)
	assert.Equal(t, AdtyEdgeCertStatusReady, reloadedCert.Status)

	reloadedState, found, err := ReadAdtyEdgeStateRow(db, AdtyEdgeStateKeyManifestPull)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, `{"version":"v2"}`, reloadedState.Value)
}

func TestGroupPricingUpgradePG18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not set")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var server int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&server).Error)
	require.GreaterOrEqual(t, server, 180000)
	require.Less(t, server, 190000)
	require.NoError(t, db.AutoMigrate(&AdtySite{}, &AdtySitePrice{}, &AuditIntent{}))
	site := AdtySite{OwnerUserId: 42, Subdomain: "upgrade", Status: AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&[]AdtySitePrice{
		{SiteId: site.Id, Markup: decimal.New(15, -1), Version: 4},
		{SiteId: site.Id, Group: "vip", Markup: decimal.NewFromInt(9), Version: 32},
		{SiteId: site.Id, Group: "vip", Model: "retired-model", Markup: decimal.NewFromInt(8), Version: 20},
		{SiteId: site.Id, UserId: 13, Group: "vip", Markup: decimal.NewFromInt(7), Version: 60},
	}).Error)
	// Exercise an actual upgrade from a schema with no activation marker.
	require.NoError(t, db.Migrator().DropColumn(&AdtySitePrice{}, "GroupEnabled"))
	require.NoError(t, migrateAdtySiteTablesOnWithPreMigrated(db, true))
	var rows []AdtySitePrice
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 3)
	require.Equal(t, "1.5", rows[0].Markup.String())
	require.Equal(t, "retired-model", rows[1].Model)
	require.Equal(t, 13, rows[2].UserId)
	require.NoError(t, db.First(&site, site.Id).Error)
	require.Equal(t, int64(33), site.PriceVersion)
	require.Equal(t, int64(60), (*site.PriceScopeVersions.Data)[13])
	require.NoError(t, db.Create(&AdtySitePrice{SiteId: site.Id, Group: "vip", GroupEnabled: true, Markup: decimal.NewFromInt(2), Version: 34}).Error)
	require.NoError(t, migrateAdtySiteTablesOnWithPreMigrated(db, true))
	require.NoError(t, db.First(&site, site.Id).Error)
	require.Equal(t, int64(34), site.PriceVersion)
	var current AdtySitePrice
	require.NoError(t, db.Where("group_enabled").First(&current).Error)
	require.Equal(t, "2", current.Markup.String())
	var intents []AuditIntent
	require.NoError(t, db.Find(&intents).Error)
	require.Len(t, intents, 1)
	require.Contains(t, intents[0].Payload, "legacy_retired")
	require.Contains(t, intents[0].Payload, "vip")
}

func TestGroupPricingLifecyclePostgres18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not set")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var versionNum int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&versionNum).Error)
	require.GreaterOrEqual(t, versionNum, 180000)
	require.Less(t, versionNum, 190000)
	require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &Token{}, &Channel{}, &Ability{}, &AdtySite{}, &AdtySitePrice{}, &AdtyTeam{}, &AdtyTeamPriceRule{}, &AdtyGroup{}, &AuditIntent{}, &AuditLog{}))
	oldDB, oldLog := DB, LOG_DB
	oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldCache := common.RedisEnabled, common.MemoryCacheEnabled
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	DB, LOG_DB = db, db
	initCol()
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	common.OptionMapRWMutex.Lock()
	oldOptions := make(map[string]string, len(common.OptionMap))
	for key, value := range common.OptionMap {
		oldOptions[key] = value
	}
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLog
		common.SetDatabaseTypes(oldMain, oldLogType)
		initCol()
		common.RedisEnabled, common.MemoryCacheEnabled = oldRedis, oldCache
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
	})
	actor := User{Id: 123, Username: "group-auditor", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&actor).Error)
	for _, id := range []string{"vip", "other", "standard"} {
		require.NoError(t, db.Create(&AdtyGroup{ID: id, Names: AdtyLangText{"en": id}, Descs: AdtyLangText{}}).Error)
	}
	site := AdtySite{OwnerUserId: 222, Subdomain: "group-lifecycle", Status: AdtySiteStatusActive, AllowedGroups: `["vip","other"]`}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&[]AdtySitePrice{
		{SiteId: site.Id, Markup: decimal.NewFromInt(2), Version: 5},
		{SiteId: site.Id, Group: "vip", GroupEnabled: true, Markup: decimal.New(12, -1), Version: 17},
		{SiteId: site.Id, Group: "other", GroupEnabled: true, Markup: decimal.New(17, -1), Version: 21},
	}).Error)
	team := AdtyTeam{SiteId: site.Id, Name: "lifecycle", Discount: decimal.New(12, -1), Status: AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&[]AdtyTeamPriceRule{
		{TeamId: team.Id, Group: "vip", PayRatio: decimal.New(15, -1)},
		{TeamId: team.Id, Group: "other", PayRatio: decimal.New(25, -1)},
	}).Error)
	require.NoError(t, BackfillAdtySitePriceScopes(db))
	beforeSiteVersion, err := GetAdtySitePriceScopeVersionTx(db, site.Id, 0)
	require.NoError(t, err)
	_, err = MigrateAdtyGroup("vip", "other", 123)
	require.ErrorIs(t, err, ErrAdtySiteMailNotConfigured)
	require.NoError(t, SaveAdtySiteMailConfigRowTx(db, AdtySiteMailConfig{SiteId: site.Id, Provider: AdtySiteMailProviderSMTP, SMTPServer: "mail.invalid", SMTPFrom: "pricing@example.invalid"}))
	refs, err := MigrateAdtyGroup("vip", "other", 123)
	require.NoError(t, err)
	require.EqualValues(t, 1, refs.Sites)
	require.Len(t, refs.RetailRaises, 1)
	require.True(t, refs.RetailRaises[0].SourceRaised)
	require.False(t, refs.RetailRaises[0].TargetRaised)
	var currentSite AdtySite
	require.NoError(t, db.First(&currentSite, site.Id).Error)
	require.Equal(t, `["other"]`, currentSite.AllowedGroups)
	migratedVersion, err := GetAdtySitePriceScopeVersionTx(db, site.Id, 0)
	require.NoError(t, err)
	require.Greater(t, migratedVersion, beforeSiteVersion)
	var rules []AdtySitePrice
	require.NoError(t, db.Where("site_id = ? AND group_enabled", site.Id).Find(&rules).Error)
	require.Len(t, rules, 1)
	require.Equal(t, "other", rules[0].Group)
	require.Equal(t, "1.7", rules[0].Markup.String())
	var teamRules []AdtyTeamPriceRule
	require.NoError(t, db.Where("team_id = ?", team.Id).Find(&teamRules).Error)
	require.Len(t, teamRules, 1)
	require.Equal(t, "other", teamRules[0].Group)
	require.Equal(t, "2.5", teamRules[0].PayRatio.String())
	var intents []AuditIntent
	require.NoError(t, db.Find(&intents).Error)
	var retailAudit, teamAudit bool
	for _, intent := range intents {
		var audit AuditLog
		require.NoError(t, common.UnmarshalJsonStr(intent.Payload, &audit))
		require.Equal(t, 123, audit.UserId)
		if rev, ok := auditLogToAdtyPriceRevision(audit); ok {
			require.Equal(t, "target_kept", rev.Action)
			require.Equal(t, "vip", rev.Group)
			require.Equal(t, "1.2", rev.Before)
			require.Equal(t, "1.7", rev.After)
			require.Equal(t, int64(22), rev.Version)
			retailAudit = true
		}
		if audit.Action == "adty.team.pricing.target_kept" {
			require.Contains(t, audit.BeforeValue, "vip")
			require.Contains(t, audit.AfterValue, "2.5")
			teamAudit = true
		}
	}
	require.True(t, retailAudit)
	require.True(t, teamAudit)
	require.Error(t, DeleteAdtyGroup("other", 123)) // sole allowed group
	require.NoError(t, db.Model(&AdtySite{}).Where("id = ?", site.Id).Update("allowed_groups", "").Error)
	_, err = MigrateAdtyGroup("other", "standard", 123)
	require.NoError(t, err)
	var moved AdtySitePrice
	require.NoError(t, db.Where(`"group" = ?`, "standard").First(&moved).Error)
	require.Equal(t, int64(23), moved.Version)
	require.Equal(t, "1.7", moved.Markup.String())
	var movedTeam AdtyTeamPriceRule
	require.NoError(t, db.Where(`"group" = ?`, "standard").First(&movedTeam).Error)
	require.Equal(t, "2.5", movedTeam.PayRatio.String())
	require.NoError(t, DeleteAdtyGroup("standard", 123))
	deletedVersion, err := GetAdtySitePriceScopeVersionTx(db, site.Id, 0)
	require.NoError(t, err)
	require.Equal(t, migratedVersion+2, deletedVersion)
	var retained int64
	require.NoError(t, db.Model(&AdtySitePrice{}).Where("site_id = ? AND group_enabled", site.Id).Count(&retained).Error)
	require.Zero(t, retained)
	require.NoError(t, db.Model(&AdtyTeamPriceRule{}).Where("team_id = ?", team.Id).Count(&retained).Error)
	require.Zero(t, retained)
	var auditCount int64
	require.NoError(t, db.Model(&AuditIntent{}).Count(&auditCount).Error)
	require.Equal(t, int64(6), auditCount)
	_, err = GetAdtyGroup("standard")
	require.ErrorIs(t, err, ErrAdtyGroupNotFound)
}

func TestAdtyEdgeEnvironmentMigrationPostgres18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN for PostgreSQL 18 migration verification")
	}
	for _, legacy := range []string{"index", "constraint"} {
		t.Run(legacy, func(t *testing.T) {
			db := openIsolatedPG18Schema(t, dsn)
			var version int
			require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
			require.GreaterOrEqual(t, version, 180000)
			require.Less(t, version, 190000)
			t.Logf("PostgreSQL server_version_num=%d", version)
			require.NoError(t, db.Exec(`CREATE TABLE adty_edge_certs (id bigint PRIMARY KEY, cert_name varchar(253) NOT NULL, environment varchar(16), cert_pem text, key_encrypted text, status varchar(24) NOT NULL, updated_at bigint, kind varchar(16) NOT NULL DEFAULT 'wildcard')`).Error)
			if legacy == "index" {
				require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_adty_edge_certs_cert_name ON adty_edge_certs(cert_name)`).Error)
			} else {
				require.NoError(t, db.Exec(`ALTER TABLE adty_edge_certs ADD CONSTRAINT legacy_cert_name UNIQUE(cert_name)`).Error)
			}
			require.NoError(t, db.Exec(`INSERT INTO adty_edge_certs (id, cert_name, environment, cert_pem, key_encrypted, status, updated_at) VALUES (1, '*.example.com', NULL, 'production bytes', 'sealed bytes', 'ready', 123), (2, ' *.EXAMPLE.COM ', ' STAGING ', 'staging bytes', 'sealed staging', 'ready', 456)`).Error)
			require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &Token{}, &PaymentOrder{}))
			require.NoError(t, MigrateAdtyTablesOn(db))
			var rows []AdtyEdgeCert
			require.NoError(t, db.Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			assert.Equal(t, AdtyEdgeACMEEnvProduction, rows[0].Environment)
			assert.Equal(t, AdtyEdgeACMEEnvStaging, rows[1].Environment)
			assert.Equal(t, rows[0].CertName, rows[1].CertName, "case variants in different environments must normalize without losing either record")
			assert.Equal(t, "production bytes", rows[0].CertPEM)
			assert.Equal(t, "sealed bytes", rows[0].KeyEncrypted)
			assert.Equal(t, int64(123), rows[0].UpdatedAt)
			other := rows[0]
			other.Id = 3
			other.CertName = "other.example.com"
			other.Environment = AdtyEdgeACMEEnvStaging
			require.NoError(t, db.Create(&other).Error)
			duplicate := other
			duplicate.Id = 4
			require.Error(t, db.Create(&duplicate).Error)
			require.NoError(t, MigrateAdtyTablesOn(db))
			var after AdtyEdgeCert
			require.NoError(t, db.First(&after, 1).Error)
			assert.Equal(t, rows[0], after, "repeat migration must not touch certificate, lease, or timestamps")
			require.Error(t, db.Exec(`UPDATE adty_edge_certs SET environment = NULL WHERE id = 1`).Error)
		})
	}
	for _, invalid := range []string{"unknown_environment", "normalized_duplicate", "wrong_index", "partial_index", "wrong_table_index"} {
		t.Run(invalid, func(t *testing.T) {
			db := openIsolatedPG18Schema(t, dsn)
			require.NoError(t, db.Exec(`CREATE TABLE adty_edge_certs (id bigint PRIMARY KEY, cert_name varchar(253) NOT NULL, environment varchar(16), cert_pem text, kind varchar(16) NOT NULL DEFAULT 'wildcard', status varchar(24) NOT NULL DEFAULT 'ready')`).Error)
			require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_adty_edge_certs_cert_name ON adty_edge_certs(cert_name)`).Error)
			require.NoError(t, db.Exec(`INSERT INTO adty_edge_certs (id, cert_name, environment, cert_pem) VALUES (1, 'example.com', '', 'original')`).Error)
			switch invalid {
			case "unknown_environment":
				require.NoError(t, db.Exec(`UPDATE adty_edge_certs SET environment = 'preview'`).Error)
			case "normalized_duplicate":
				require.NoError(t, db.Exec(`INSERT INTO adty_edge_certs (id, cert_name, environment, cert_pem) VALUES (2, ' EXAMPLE.COM ', 'production', 'second')`).Error)
			case "wrong_index":
				require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_adty_edge_cert_environment ON adty_edge_certs(environment, cert_name)`).Error)
			case "partial_index":
				require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_adty_edge_cert_environment ON adty_edge_certs(cert_name, environment) WHERE environment = 'production'`).Error)
			case "wrong_table_index":
				require.NoError(t, db.Exec(`CREATE TABLE unrelated (cert_name text, environment text)`).Error)
				require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_adty_edge_cert_environment ON unrelated(cert_name, environment)`).Error)
			}
			require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &Token{}, &PaymentOrder{}))
			require.Error(t, MigrateAdtyTablesOn(db), "unsafe migration must stop without dropping old uniqueness")
			require.True(t, db.Migrator().HasIndex(&AdtyEdgeCert{}, "idx_adty_edge_certs_cert_name"))
			var material string
			require.NoError(t, db.Raw(`SELECT cert_pem FROM adty_edge_certs WHERE id = 1`).Scan(&material).Error)
			assert.Equal(t, "original", material)
		})
	}
}
