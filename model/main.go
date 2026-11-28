package model

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var commonGroupCol = "`group`"
var commonKeyCol = "`key`"
var commonTrueVal = "1"
var commonFalseVal = "0"

var logKeyCol = "`key`"
var logGroupCol = "`group`"

// jsonScanBytes 归一化 json 列的驱动返回值:不同驱动/协议模式下同一列可能
// 以 []byte 或 string 返回,静默丢弃 string 会导致字段被清零而不报错。
func jsonScanBytes(value any) []byte {
	switch v := value.(type) {
	case []byte:
		return v
	case string:
		return []byte(v)
	default:
		return nil
	}
}

func initCol() {
	// init common column names
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		commonGroupCol = `"group"`
		commonKeyCol = `"key"`
		commonTrueVal = "true"
		commonFalseVal = "false"
	} else {
		commonGroupCol = "`group`"
		commonKeyCol = "`key`"
		commonTrueVal = "1"
		commonFalseVal = "0"
	}
	switch common.LogDatabaseType() {
	case common.DatabaseTypePostgreSQL:
		logGroupCol = `"group"`
		logKeyCol = `"key"`
	default:
		logGroupCol = "`group`"
		logKeyCol = "`key`"
	}
}

var DB *gorm.DB

var LOG_DB *gorm.DB

func CheckSetup() {
	setup := GetSetup()
	if setup == nil {
		// No setup record exists, check if we have a root user
		if RootUserExists() {
			common.SysLog(common.LogText("system is not initialized, but root user exists"))
			// Create setup record
			newSetup := Setup{
				Version:       common.Version,
				InitializedAt: time.Now().Unix(),
			}
			err := DB.Create(&newSetup).Error
			if err != nil {
				common.SysLog(common.LogText("failed to create setup record: %s", err.Error()))
			}
			constant.Setup = true
		} else {
			common.SysLog(common.LogText("system is not initialized and no root user exists"))
			constant.Setup = false
		}
	} else {
		// Setup record exists, system is initialized
		common.SysLog(common.LogText("system is already initialized at: %s", time.Unix(setup.InitializedAt, 0).String()))
		constant.Setup = true
	}
}

func chooseDB(envName string, _ bool) (*gorm.DB, common.DatabaseType, error) {
	dsn := strings.TrimSpace(os.Getenv(envName))
	if dsn == "" {
		return nil, "", fmt.Errorf("%s is required and must be a PostgreSQL DSN (MySQL, ClickHouse, and production SQLite are not supported)", envName)
	}
	if !IsPostgresDSN(dsn) {
		return nil, "", fmt.Errorf("%s must be a PostgreSQL DSN; unsupported database backend", envName)
	}
	common.SysLog(common.LogText("using PostgreSQL as database"))
	// 同时关闭 pgx 隐式与 GORM 显式预处理语句:命名 prepared statement 与
	// 事务池代理(PgBouncer/Neon/Supabase)不兼容,会触发 FATAL 08P01/42P05。
	db, err := gorm.Open(postgresMigrationDialector{postgres.Dialector{Config: &postgres.Config{
		DSN:                  dsn,
		PreferSimpleProtocol: true,
	}}}, newGormConfig(false))
	return db, common.DatabaseTypePostgreSQL, err
}

func InitDB() (err error) {
	db, dbType, err := chooseDB("SQL_DSN", false)
	if err == nil {
		common.SetMainDatabaseType(dbType)
		if os.Getenv("LOG_SQL_DSN") == "" {
			common.SetLogDatabaseType(dbType)
		}
		initCol()
		if common.DebugEnabled {
			db = db.Debug()
		}
		DB = db
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			if err := checkPostgreSQLServerVersion(DB, "primary"); err != nil {
				return err
			}
		}
		if err := ensureUserQuotaColumns(DB, common.MainDatabaseType()); err != nil {
			return err
		}
		sqlDB, err := DB.DB()
		if err != nil {
			return err
		}
		sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
		sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))

		if !common.IsMasterNode {
			// Only the master node migrates. A node that cannot read the deadline
			// keeps rejecting legacy access tokens instead of refusing to start.
			if err := EnsureLegacyAccessTokenRetireAt(common.GetTimestamp()); err != nil {
				common.SysError(common.LogText("initialize legacy access token deadline: %s", err.Error()))
			}
			return nil
		}
		common.SysLog(common.LogText("database migration started"))
		err = migrateDB()
		return err
	} else {
		common.FatalLog(err)
	}
	return err
}

func InitLogDB() (err error) {
	if os.Getenv("LOG_SQL_DSN") == "" {
		LOG_DB = DB
		common.SetLogDatabaseType(common.MainDatabaseType())
		initCol()
		if common.IsMasterNode {
			return MigrateAuditLogs()
		}
		return
	}
	db, dbType, err := chooseDB("LOG_SQL_DSN", true)
	if err == nil {
		common.SetLogDatabaseType(dbType)
		initCol()
		if common.DebugEnabled {
			db = db.Debug()
		}
		LOG_DB = db
		if common.UsingLogDatabase(common.DatabaseTypePostgreSQL) {
			if err := checkPostgreSQLServerVersion(LOG_DB, "log"); err != nil {
				return err
			}
		}
		sqlDB, err := LOG_DB.DB()
		if err != nil {
			return err
		}
		sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 100))
		sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 1000))
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 60)))

		if !common.IsMasterNode {
			return nil
		}
		common.SysLog(common.LogText("database migration started"))
		err = migrateLOGDB()
		return err
	} else {
		common.FatalLog(err)
	}
	return err
}

func checkPostgreSQLServerVersion(db *gorm.DB, label string) error {
	if db == nil {
		return errors.New("PostgreSQL database connection is nil")
	}
	var rawVersion string
	if err := db.Raw("SHOW server_version_num").Scan(&rawVersion).Error; err != nil {
		return fmt.Errorf("failed to read PostgreSQL %s server_version_num: %w", label, err)
	}
	versionNum, err := strconv.Atoi(strings.TrimSpace(rawVersion))
	if err != nil {
		return fmt.Errorf("invalid PostgreSQL %s server_version_num %q: %w", label, rawVersion, err)
	}
	common.SysLog(common.LogText("PostgreSQL %s server_version_num=%d", label, versionNum))
	if versionNum >= 180000 && versionNum < 190000 {
		return nil
	}
	requirePG18 := false
	if rawEnv := strings.TrimSpace(os.Getenv("ADTY_REQUIRE_PG18")); rawEnv != "" {
		requirePG18 = common.GetEnvOrDefaultBool("ADTY_REQUIRE_PG18", false)
	} else if !common.DebugEnabled && strings.EqualFold(strings.TrimSpace(os.Getenv("GIN_MODE")), "release") && flag.Lookup("test.v") == nil {
		requirePG18 = true
	}
	msg := fmt.Sprintf("ADTY requires PostgreSQL 18.x (180000 <= server_version_num < 190000) for %s database; got server_version_num=%d", label, versionNum)
	if requirePG18 {
		common.SysError(msg)
		return errors.New(msg)
	}
	common.SysLog(common.LogText("Warning: %s", msg))
	return nil
}

var userQuotaColumns = []string{"quota", "used_quota"}

// ensureUserQuotaColumns rejects a legacy 32-bit wallet schema before any
// migrations run. The 64-bit-only build intentionally does not auto-upgrade
// an existing wallet; operators must migrate it explicitly before starting.
func ensureUserQuotaColumns(db *gorm.DB, dbType common.DatabaseType) error {
	if common.GetEnvOrDefaultBool("SKIP_64BIT_QUOTA_SCHEMA_CHECK", false) {
		common.SysLog(common.LogText("SKIP_64BIT_QUOTA_SCHEMA_CHECK=true; skipping user quota schema check"))
		return nil
	}
	if db == nil || dbType == common.DatabaseTypeSQLite {
		return nil
	}
	if !db.Migrator().HasTable(&User{}) {
		return nil
	}
	columnTypes, err := db.Migrator().ColumnTypes(&User{})
	if err != nil {
		return fmt.Errorf("failed to inspect users schema: %w", err)
	}
	for _, expected := range userQuotaColumns {
		for _, actual := range columnTypes {
			if !strings.EqualFold(actual.Name(), expected) {
				continue
			}
			dataType := actual.DatabaseTypeName()
			if !is64BitIntegerType(dbType, dataType) {
				return fmt.Errorf("users.%s uses %s; 32-bit is not supported", expected, dataType)
			}
		}
	}
	return nil
}

func is64BitIntegerType(dbType common.DatabaseType, dataType string) bool {
	normalized := strings.ToLower(strings.TrimSpace(dataType))
	switch dbType {
	case common.DatabaseTypePostgreSQL:
		return normalized == "bigint" || normalized == "int8"
	default:
		return false
	}
}

// migrateDB reconciles the primary database schema and its compatibility migrations.
func migrateDB() error {
	if err := migrateTokenKeyUniqueness(DB); err != nil {
		return err
	}
	if err := migratePrefillGroupUniqueness(DB); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(DB, "v1_migrate_token_model_limits_to_text", func(_ *gorm.DB) error {
		return migrateTokenModelLimitsToText()
	}); err != nil {
		return err
	}
	if err := migrateOptionPrimaryKey(DB); err != nil {
		common.SysError(common.LogText("failed to migrate options primary key: %s", err.Error()))
		return err
	}
	if err := runAdtyMigrationOnce(DB, "v1_merge_quota_data_duplicates", func(tx *gorm.DB) error {
		return mergeQuotaDataDuplicates(tx)
	}); err != nil {
		return err
	}

	err := DB.AutoMigrate(
		&Channel{},
		&Token{},
		&User{},
		&UserSession{},
		&AuthFlow{},
		&ExternalIdentityClaim{},
		&Option{},
		&AuditIntent{},
		&LoginEncryptionKey{},
		&Ability{},
		&Log{},
		&Midjourney{},
		&TopUp{},
		&QuotaData{},
		&Task{},
		&TaskPlugin{},
		&Model{},
		&Vendor{},
		&PrefillGroup{},
		&Setup{},
		&TwoFA{},
		&TwoFABackupCode{},
		&Checkin{},
		&SystemInstance{},
		&SystemTask{},
		&SystemTaskLock{},
		&CasbinRule{},
		&AuthzRole{},
		&AuthzActionCatalogState{},
		&UserAccessToken{},
	)
	if err != nil {
		return err
	}
	if err := migrateLogTimeIndex(DB); err != nil {
		return err
	}
	if err := EnsureTaskPerfSampledAt(DB); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(DB, "v1_initialize_user_auth_versions", func(_ *gorm.DB) error {
		return InitializeUserAuthVersions()
	}); err != nil {
		return err
	}
	if err := EnsureLegacyAccessTokenRetireAt(common.GetTimestamp()); err != nil {
		return fmt.Errorf("initialize legacy access token deadline: %w", err)
	}
	if err := EnsureExternalIdentityClaimSiteIndexes(DB); err != nil {
		return err
	}
	if err := runAdtyMigrationOnce(DB, "v1_initialize_external_identity_claims", func(_ *gorm.DB) error {
		return InitializeExternalIdentityClaims()
	}); err != nil {
		return err
	}
	if err := EnsureBuiltinOAuthSubjectIndexes(DB); err != nil {
		return err
	}
	if err := EnsureSiteEmailUniqueIndex(DB); err != nil {
		return err
	}
	if err := EnsureUsernameUniqueIndex(DB); err != nil {
		if errors.Is(err, ErrUsernameCaseCollision) {
			common.SysError(common.LogText("username unique index skipped: %s", err.Error()))
		} else {
			return err
		}
	}
	if err := EnsureTaskPluginOneActiveIndex(DB); err != nil {
		return err
	}
	if err := EnsureLiveModelNameIndex(DB); err != nil {
		return err
	}
	if err := EnsureOneRootUserIndex(DB); err != nil {
		return err
	}
	if err := MigrateAdtyTables(); err != nil {
		return err
	}
	return nil
}

// migrateLOGDB reconciles audit and usage-log schemas in a separate log database.
func migrateLOGDB() error {
	if err := MigrateAuditLogs(); err != nil {
		return err
	}
	if err := LOG_DB.AutoMigrate(&Log{}); err != nil {
		return err
	}
	return migrateLogTimeIndex(LOG_DB)
}

// migrateTokenModelLimitsToText migrates model_limits column from varchar(1024) to text
// This is safe to run multiple times - it checks the column type first
func migrateTokenModelLimitsToText() error {
	if !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return nil
	}

	tableName := "tokens"
	columnName := "model_limits"

	if !DB.Migrator().HasTable(tableName) {
		return nil
	}

	if !DB.Migrator().HasColumn(&Token{}, columnName) {
		return nil
	}

	var dataType string
	if err := DB.Raw(`SELECT data_type FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
		tableName, columnName).Scan(&dataType).Error; err != nil {
		common.SysLog(common.LogText("Warning: failed to query metadata for %s.%s: %v", tableName, columnName, err))
	} else if dataType == "text" {
		return nil
	}
	alterSQL := fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s TYPE text`, tableName, columnName)
	if err := DB.Exec(alterSQL).Error; err != nil {
		return fmt.Errorf("failed to migrate %s.%s to text: %w", tableName, columnName, err)
	}
	common.SysLog(common.LogText("Successfully migrated %s.%s to text", tableName, columnName))
	return nil
}

func closeDB(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if LOG_DB != DB {
		err := closeDB(LOG_DB)
		if err != nil {
			return err
		}
	}
	return closeDB(DB)
}

var (
	lastPingTime time.Time
	pingMutex    sync.Mutex
)

// PingDBImmediate checks the database on every call. Readiness probes must
// not reuse PingDB's 10 second success cache.
func PingDBImmediate() error {
	if DB == nil {
		return fmt.Errorf("database is not ready")
	}
	sqlDB, err := DB.DB()
	if err != nil {
		return err
	}
	return sqlDB.Ping()
}

func PingDB() error {
	pingMutex.Lock()
	defer pingMutex.Unlock()

	if time.Since(lastPingTime) < time.Second*10 {
		return nil
	}

	sqlDB, err := DB.DB()
	if err != nil {
		log.Print(common.LogText("Error getting sql.DB from GORM: %v", err))
		return err
	}

	err = sqlDB.Ping()
	if err != nil {
		log.Print(common.LogText("Error pinging DB: %v", err))
		return err
	}

	lastPingTime = time.Now()
	common.SysLog(common.LogText("Database pinged successfully"))
	return nil
}
