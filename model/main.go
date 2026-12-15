package model

import (
	"context"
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

// InitColumnNames refreshes the shared SQL column names after a database
// dialect change. Production initialization calls initCol from InitDB;
// integration fixtures that install a PostgreSQL connection must do the same.
func InitColumnNames() {
	initCol()
}

var DB *gorm.DB

var LOG_DB *gorm.DB

func CheckSetup() {
	setup := GetSetup()
	rootExists := RootUserExists()
	optionsOK, optErr := SetupModeOptionsPersistedTx(DB)
	if optErr != nil {
		common.SysError(common.LogText("failed to check setup options: %s", optErr.Error()))
		constant.Setup = false
		return
	}
	if setup == nil {
		// Only backfill the setup marker when both a Root user and both
		// operation mode options already exist; a half-initialized database
		// with only a Root user must stay incomplete so setup can resume.
		if rootExists && optionsOK {
			common.SysLog(common.LogText("system is not initialized, but root user exists"))
			newSetup := Setup{
				Version:       common.Version,
				InitializedAt: time.Now().Unix(),
			}
			if err := SaveSetupTx(DB, &newSetup); err != nil {
				common.SysError(common.LogText("failed to create setup record: %s", err.Error()))
				constant.Setup = false
				return
			}
			constant.Setup = true
			return
		}
		if rootExists {
			common.SysLog(common.LogText("system setup is incomplete: root user exists but operation mode options are missing"))
		} else {
			common.SysLog(common.LogText("system is not initialized and no root user exists"))
		}
		constant.Setup = false
		return
	}
	if !rootExists || !optionsOK {
		common.SysLog(common.LogText("system setup is incomplete: setup record exists without required root or mode options"))
		constant.Setup = false
		return
	}
	common.SysLog(common.LogText("system is already initialized at: %s", time.Unix(setup.InitializedAt, 0).String()))
	constant.Setup = true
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
		if strings.TrimSpace(os.Getenv("LOG_SQL_DSN")) == "" {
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
		sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 25))
		sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 100))
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 300)))
		sqlDB.SetConnMaxIdleTime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_IDLE_TIME", 60)))

		if !common.IsMasterNode {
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

// PreflightLogDB validates connectivity and PostgreSQL 18.x compatibility for
// LOG_SQL_DSN before InitDB() runs primary database migrations (10.2 #13).
// When LOG_SQL_DSN is empty, logs share the primary DB and InitDB() checks it.
func PreflightLogDB() error {
	if strings.TrimSpace(os.Getenv("LOG_SQL_DSN")) == "" {
		return nil
	}
	db, _, err := chooseDB("LOG_SQL_DSN", true)
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer func() {
		_ = sqlDB.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("failed to ping PostgreSQL log database: %w", err)
	}
	return checkPostgreSQLServerVersion(db, "log")
}

func InitLogDB() (err error) {
	if strings.TrimSpace(os.Getenv("LOG_SQL_DSN")) == "" {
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
		sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("SQL_MAX_IDLE_CONNS", 25))
		sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("SQL_MAX_OPEN_CONNS", 100))
		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_LIFETIME", 300)))
		sqlDB.SetConnMaxIdleTime(time.Second * time.Duration(common.GetEnvOrDefault("SQL_MAX_IDLE_TIME", 60)))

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
	// Enforce PostgreSQL 18.x for all non-test connections regardless of GIN_MODE or DEBUG.
	requirePG18 := flag.Lookup("test.v") == nil
	if !requirePG18 {
		if rawEnv := strings.TrimSpace(os.Getenv("ADTY_REQUIRE_PG18")); rawEnv != "" {
			requirePG18 = common.GetEnvOrDefaultBool("ADTY_REQUIRE_PG18", false)
		}
	}
	return evaluatePostgreSQLServerVersion(versionNum, label, requirePG18)
}

func evaluatePostgreSQLServerVersion(versionNum int, label string, requirePG18 bool) error {
	if versionNum >= 180000 && versionNum < 190000 {
		return nil
	}
	if versionNum >= 190000 && common.GetEnvOrDefaultBool("ADTY_ALLOW_PG_NEWER", false) {
		common.SysLog(common.LogText("Warning: PostgreSQL %s server_version_num=%d exceeds 18.x, allowed by ADTY_ALLOW_PG_NEWER=true", label, versionNum))
		return nil
	}
	msg := fmt.Sprintf("ADTY requires PostgreSQL 18.x (180000 <= server_version_num < 190000) for %s database; got server_version_num=%d", label, versionNum)
	if versionNum >= 190000 {
		msg += " (set ADTY_ALLOW_PG_NEWER=true to allow PostgreSQL 19+)"
	}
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

// migrateDB reconciles the primary database schema.
func migrateDB() error {
	managedModels := primaryManagedIndexModels()
	if strings.TrimSpace(os.Getenv("LOG_SQL_DSN")) == "" {
		managedModels = append(managedModels, &AuditLog{}, &Log{})
	}
	if err := preparePGManagedModelColumns(DB, managedModels...); err != nil {
		return err
	}
	// Keep legacy channel and ability columns through the rollback window.
	// Only deploy/adty/channel-routing/finalize.sql retires them.
	err := migrateManagedModels(DB,
		&Channel{},
		&Token{},
		&User{},
		&UserSession{},
		&AuthFlow{},
		&Option{},
		&AuditIntent{},
		&Ability{},
		&PaymentOrder{},
		&QuotaData{},
		&Task{},
		&TaskPlugin{},
		&Model{},
		&Vendor{},
		&TwoFA{},
		&SystemInstance{},
		&SystemTask{},
		&AuthzPolicy{},
		&UserAccessToken{},
	)
	if err != nil {
		return err
	}
	// Only create the usage-logs table on the primary DB when no separate LOG_SQL_DSN is configured.
	if strings.TrimSpace(os.Getenv("LOG_SQL_DSN")) == "" {
		if err := migrateManagedModels(DB, &Log{}); err != nil {
			return err
		}
		if DB.Dialector.Name() != "postgres" {
			if err := EnsureLogCompositeIndexes(DB); err != nil {
				return err
			}
		}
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
	if err := EnsureTaskReferralFinalizationClock(DB); err != nil {
		return err
	}
	if err := EnsureTaskBillingResolutionGuard(DB); err != nil {
		return err
	}
	if err := EnsureLiveModelNameIndex(DB); err != nil {
		return err
	}
	if err := EnsureOneRootUserIndex(DB); err != nil {
		return err
	}
	if err := migrateAdtyTablesOn(DB, true); err != nil {
		return err
	}
	return nil
}

// migrateLOGDB reconciles audit and usage-log schemas in a separate log database.
func migrateLOGDB() error {
	if LOG_DB.Dialector.Name() == "postgres" {
		return migrateManagedModels(LOG_DB, &AuditLog{}, &Log{})
	}
	if err := MigrateAuditLogs(); err != nil {
		return err
	}
	if err := migrateManagedModels(LOG_DB, &Log{}); err != nil {
		return err
	}
	return EnsureLogCompositeIndexes(LOG_DB)
}

func closeDB(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	return err
}

func CloseDB() error {
	if LOG_DB != nil && LOG_DB != DB {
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return sqlDB.PingContext(ctx)
}

func PingDB() error {
	pingMutex.Lock()
	defer pingMutex.Unlock()

	if time.Since(lastPingTime) < time.Second*10 {
		return nil
	}
	if DB == nil {
		return fmt.Errorf("database is not ready")
	}

	sqlDB, err := DB.DB()
	if err != nil {
		log.Print(common.LogText("Error getting sql.DB from GORM: %v", err))
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = sqlDB.PingContext(ctx)
	if err != nil {
		log.Print(common.LogText("Error pinging DB: %v", err))
		return err
	}

	lastPingTime = time.Now()
	common.SysLog(common.LogText("Database pinged successfully"))
	return nil
}
