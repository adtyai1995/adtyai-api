package model

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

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
	require.NoError(t, MigrateAdtyTablesOn(db))

	var reloadedCert AdtyEdgeCert
	require.NoError(t, db.Where("cert_name = ?", "*.adtyai-fz.top").First(&reloadedCert).Error)
	assert.Equal(t, AdtyEdgeCertStatusReady, reloadedCert.Status)

	reloadedState, found, err := ReadAdtyEdgeStateRow(db, AdtyEdgeStateKeyManifestPull)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, `{"version":"v2"}`, reloadedState.Value)
}
