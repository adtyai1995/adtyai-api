package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relay"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	_ "github.com/QuantumNous/new-api/setting/performance_setting"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
)

//go:embed web/dist
var buildFS embed.FS

//go:embed web/dist/index.html
var indexPage []byte

func main() {
	if len(os.Args) > 1 && os.Args[1] == "maintain-indexes" {
		if len(os.Args) != 2 {
			log.Print("usage: maintain-indexes (set SQL_DSN and optional LOG_SQL_DSN to direct PostgreSQL 18 connections; pooling proxies and outer transactions are unsupported)")
			os.Exit(2)
		}
		_ = godotenv.Load(".env")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := model.MaintainManagedIndexes(ctx)
		stop()
		if err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(jsplugin.RunCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "break-glass" {
		os.Exit(runBreakGlassCLI(os.Args[2:]))
	}
	startTime := time.Now()
	kitutil.SetLogging(common.SysLog, func(message string) {
		logger.LogError(nil, message)
	})
	kitutil.SetSystemErrorLogging(common.SysError)

	err := InitResources()
	if err != nil {
		common.FatalLog(common.LogText("failed to initialize resources: %s", err.Error()))
		return
	}

	common.SysLog(common.LogText("New API %s started", common.Version))
	if os.Getenv("GIN_MODE") != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}
	if common.DebugEnabled {
		common.SysLog(common.LogText("running in debug mode"))
	}

	kitutil.Debug.Store(common.DebugEnabled)

	defer func() {
		if common.RDB != nil {
			if err := common.RDB.Close(); err != nil {
				common.SysError(common.LogText("failed to close redis: %s", err.Error()))
			}
		}
		err := model.CloseDB()
		if err != nil {
			common.FatalLog(common.LogText("failed to close database: %s", err.Error()))
		}
	}()

	bgCtx := service.AdtyBackgroundContext()

	// 启动系统监控（纳入 bgCtx 生命周期支持优雅停机）
	service.GoAdtySafe("system_monitor", func() {
		common.StartSystemMonitorWithContext(bgCtx)
	})

	if common.RedisEnabled {
		// for compatibility with old versions
		common.MemoryCacheEnabled = true
	}
	if common.MemoryCacheEnabled {
		common.SysLog(common.LogText("memory cache enabled"))
		common.SysLog(common.LogText("sync frequency: %d seconds", common.SyncFrequency))

		// Add panic recovery and retry for InitChannelCache
		func() {
			defer func() {
				if r := recover(); r != nil {
					common.SysLog(common.LogText("InitChannelCache panic: %v, retrying once", r))
					// Retry once
					_, _, fixErr := model.FixAbility()
					if fixErr != nil {
						common.FatalLog(common.LogText("InitChannelCache failed: %s", fixErr.Error()))
					}
				}
			}()
			model.InitChannelCache()
		}()

		service.GoAdtySafe("sync_channel_cache", func() {
			model.SyncChannelCacheWithContext(bgCtx, common.SyncFrequency)
		})
	}
	wsmanager.StartSubscriber(bgCtx)
	service.GoAdtySafe("site_owner_cache_subscriber", func() {
		service.StartAdtySiteOwnerCacheSubscriber(bgCtx)
	})

	// Warm pricing after channel cache initialization so Advanced Custom
	// endpoint inference can read cached route settings on first request.
	model.GetPricing()

	// Complete group migration before exposing options to reload workers.
	if err := service.StartAdty(); err != nil {
		common.FatalLog(common.LogText("failed to initialize resources: %s", err.Error()))
	}
	// 热更新配置（定时轮询 + Redis Pub/Sub 实时同步）
	service.GoAdtySafe("sync_options", func() {
		model.SyncOptionsWithContext(bgCtx, common.SyncFrequency)
	})

	// 周期性重载授权策略，保证多节点/多 master 部署下权限变更能传播到每个实例
	service.GoAdtySafe("authz_policy_sync", func() {
		authz.StartPolicySyncWithContext(bgCtx, common.SyncFrequency)
	})

	// 数据看板
	service.GoAdtySafe("update_quota_data", func() {
		model.UpdateQuotaDataWithContext(bgCtx)
	})

	if os.Getenv("CHANNEL_UPDATE_FREQUENCY") != "" {
		frequency, err := strconv.Atoi(os.Getenv("CHANNEL_UPDATE_FREQUENCY"))
		if err != nil {
			common.FatalLog(common.LogText("failed to parse CHANNEL_UPDATE_FREQUENCY: %s", err.Error()))
		}
		if frequency > 0 {
			service.GoAdtySafe("auto_update_channels", func() {
				controller.AutomaticallyUpdateChannelsWithContext(bgCtx, frequency)
			})
		} else {
			common.SysLog(common.LogText("CHANNEL_UPDATE_FREQUENCY=%d is non-positive, skipping automatic channel balance updates", frequency))
		}
	}

	// Codex credential auto-refresh check every 10 minutes, refresh when expires within 1 day
	service.StartCodexCredentialAutoRefreshTask()

	// Report this process as a system instance so the System Info page can show
	// all currently alive nodes in multi-instance deployments.
	service.StartSystemInstanceReporter()

	// Wire task polling adaptor factory (breaks service -> relay import cycle).
	// Must run before the system task runner starts: the async_task_poll handler
	// calls service.RunTaskPollingOnce, which needs this factory set.
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		a := relay.GetTaskAdaptor(platform)
		if a == nil {
			return nil
		}
		return a
	}
	service.StartBillingRecovery()

	// Register the periodic channel test, upstream model update, and async task
	// polling (Midjourney / Suno / video) jobs as scheduled system tasks
	// (DB-lease dedup across masters + run history), then start the runner that
	// schedules and executes them. Master-only execution and the UpdateTask
	// switch are enforced inside the runner and each handler's Enabled().
	controller.RegisterScheduledSystemTasks()
	service.StartSystemTaskRunnerWithContext(bgCtx)

	if os.Getenv("BATCH_UPDATE_ENABLED") == "true" {
		common.BatchUpdateEnabled = true
		common.SysLog(common.LogText("batch update enabled with interval %ss", strconv.Itoa(common.BatchUpdateInterval)))
		service.GoAdtySafe("batch_updater", func() {
			model.RunBatchUpdaterWithContext(bgCtx)
		})
	}

	var pprofServer *http.Server
	if os.Getenv("ENABLE_PPROF") == "true" {
		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		pprofServer = &http.Server{
			Addr:              pprofListenAddr(),
			Handler:           pprofMux,
			ReadHeaderTimeout: 10 * time.Second,
		}
		service.GoAdtySafe("pprof_server", func() {
			if err := pprofServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Println(err)
			}
		})
		service.GoAdtySafe("pprof_monitor", func() {
			common.MonitorWithContext(bgCtx)
		})
		common.SysLog(common.LogText("pprof enabled"))
	}

	// Initialize HTTP server
	server := gin.New()
	if err := middleware.ConfigureTrustedProxies(server); err != nil {
		common.FatalLog(common.LogText("failed to configure trusted proxies: %s", err.Error()))
		return
	}
	server.Use(middleware.PanicRecover())
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.SecurityHeaders())
	server.Use(middleware.RequestId())
	server.Use(middleware.StatsMiddleware())
	server.Use(middleware.BodyStorageCleanup())
	server.Use(middleware.I18n())
	server.Use(middleware.AdtySiteContext()) // 二开：按 Host 识别分站（任务 11.2）
	middleware.SetUpLogger(server)
	InjectUmamiAnalytics()
	InjectGoogleAnalytics()

	// 设置路由
	router.SetRouter(server, router.WebAssets{
		BuildFS:   buildFS,
		IndexPage: indexPage,
	})
	// ModeF-R6-P1-02: Start DB override plugin sync AFTER SetRouter installs the
	// generation preparer with factory incumbents so overrides never race cold boot.
	service.GoAdtySafe("sync_task_plugins", func() {
		controller.SyncTaskPluginsWithContext(bgCtx)
	})
	var port = os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}

	host := os.Getenv("HOST")
	addr := net.JoinHostPort(host, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		common.FatalLog(common.LogText("failed to start HTTP server: %s", err.Error()))
		return
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           server,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			common.FatalLog(common.LogText("failed to start HTTP server: %s", err.Error()))
		}
	}()

	common.LogStartupSuccess(startTime, port)

	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-signalCtx.Done()
	stop()
	common.SysLog(common.LogText("received signal: %v, shutting down...", "SIGINT/SIGTERM"))

	// SSE streams may run for minutes; give them time to finish before forced exit
	shutdownSeconds := common.GetEnvOrDefault("SHUTDOWN_TIMEOUT_SECONDS", 120)
	if shutdownSeconds < 1 {
		shutdownSeconds = 120
	}
	shutdownTimeout := time.Duration(shutdownSeconds) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		common.SysError(common.LogText("server forced to shutdown: %v", err))
	}
	if pprofServer != nil {
		pprofCtx, pprofCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = pprofServer.Shutdown(pprofCtx)
		pprofCancel()
	}
	stopBgCtx, stopBgCancel := context.WithTimeout(context.Background(), 15*time.Second)
	service.StopAdtyBackgroundTasksWithContext(stopBgCtx)
	stopBgCancel()
	trafficCtx, trafficCancel := context.WithTimeout(context.Background(), 5*time.Second)
	service.ShutdownMonitorTraffic(trafficCtx)
	trafficCancel()
	auditShutdownCtx, auditShutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	middleware.ShutdownAsyncAudit(auditShutdownCtx)
	auditShutdownCancel()
	// 内存中的看板数据保存入库，避免重启丢失未落库数据 (issue #5679)
	if common.GetDataExportEnabled() {
		model.SaveQuotaDataCache()
	}
	// 批量额度还在内存队列里时，退出前写进数据库。
	if err := model.FlushBatchUpdates(); err != nil {
		common.SysError(common.LogText("batch flush failed during shutdown: %s", err.Error()))
	}
	common.SysLog(common.LogText("server exited"))
}

// pprofListenAddr keeps the profiling server off every interface. Production
// compose does not publish this port; loopback is the remaining boundary.
func pprofListenAddr() string {
	return "127.0.0.1:8005"
}

func InjectUmamiAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("UMAMI_WEBSITE_ID") != "" {
		umamiSiteID := os.Getenv("UMAMI_WEBSITE_ID")
		umamiScriptURL := os.Getenv("UMAMI_SCRIPT_URL")
		if umamiScriptURL == "" {
			umamiScriptURL = "https://analytics.umami.is/script.js"
		}
		analyticsInjectBuilder.WriteString("<!--adty-umami-start--><script defer src=\"")
		analyticsInjectBuilder.WriteString(umamiScriptURL)
		analyticsInjectBuilder.WriteString("\" data-website-id=\"")
		analyticsInjectBuilder.WriteString(umamiSiteID)
		analyticsInjectBuilder.WriteString("\"></script><!--adty-umami-end-->")
	}
	analyticsInjectBuilder.WriteString("<!--Umami-->\n")
	analyticsInject := []byte(analyticsInjectBuilder.String())
	placeholder := []byte("<!--umami-->\n")
	indexPage = bytes.ReplaceAll(indexPage, placeholder, analyticsInject)
}

func InjectGoogleAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("GOOGLE_ANALYTICS_ID") != "" {
		gaID := os.Getenv("GOOGLE_ANALYTICS_ID")
		// Google Analytics 4 (gtag.js)
		analyticsInjectBuilder.WriteString("<!--adty-ga-start--><script async src=\"https://www.googletagmanager.com/gtag/js?id=")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("\"></script>")
		analyticsInjectBuilder.WriteString("<script>")
		analyticsInjectBuilder.WriteString("window.dataLayer = window.dataLayer || [];")
		analyticsInjectBuilder.WriteString("function gtag(){dataLayer.push(arguments);}")
		analyticsInjectBuilder.WriteString("gtag('js', new Date());")
		analyticsInjectBuilder.WriteString("gtag('config', '")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("');")
		analyticsInjectBuilder.WriteString("</script><!--adty-ga-end-->")
	}
	analyticsInjectBuilder.WriteString("<!--Google Analytics-->\n")
	analyticsInject := []byte(analyticsInjectBuilder.String())
	placeholder := []byte("<!--Google Analytics-->\n")
	indexPage = bytes.ReplaceAll(indexPage, placeholder, analyticsInject)
}

func InitResources() error {
	// Initialize resources here if needed
	// This is a placeholder function for future resource initialization
	dotenvErr := godotenv.Load(".env")

	// 先解析命令行参数与日志目录并初始化日志输出，再执行环境变量加载，
	// 确保 InitEnv 发出的安全告警能落盘到日志文件，且 .env 中的运行时开关及时生效。
	common.PrepareCLIAndLogDir()
	logger.SetupLogger()
	common.InitEnv()
	service.InitAdtyRuntimeEnv()

	if dotenvErr != nil && common.DebugEnabled {
		common.SysLog(common.LogText("No .env file found, using default environment variables. If needed, please create a .env file and set the relevant variables."))
	}

	service.InitHttpClient()

	// 主库或日志库不是 PostgreSQL 就退出。按 DSN 判断，必须在连库和迁移之前。
	model.CheckAdtyPostgreSQL()
	// 若配置了独立日志库，必须在主库迁移前先验证其连通性与 PG18 版本（10.2 #13），
	// 防止日志库不可达或版本不符时提前迁移污染主库。
	if err := model.PreflightLogDB(); err != nil {
		common.FatalLog(common.LogText("failed to preflight log database: %s", err.Error()))
		return err
	}
	// Initialize SQL Database (master node runs MigrateAdtyTables inside InitDB -> migrateDB)
	err := model.InitDB()
	if err != nil {
		common.FatalLog(common.LogText("failed to initialize database: %s", err.Error()))
		return err
	}
	adty_setting.SetAuthoritativeBonusDB(model.DB)
	// 二开：普通管理员默认没有后台权限，必须在 authz.Init 之前（任务 2.6）
	middleware.EnableAdtyAdminPermissions()
	if err = authz.Init(model.DB); err != nil {
		common.FatalLog(common.LogText("failed to initialize authorization: %s", err.Error()))
		return err
	}
	if common.PasswordLoginEncryptionEnabled {
		if err = model.InitPasswordEncryption(); err != nil {
			common.FatalLog(common.LogText("failed to initialize password encryption: %s", err.Error()))
			return err
		}
	}

	model.CheckSetup()

	// Initialize options, should after model.InitDB()
	model.InitOptionMap()

	// 清理旧的磁盘缓存文件
	common.CleanupOldCacheFiles()

	// Initialize SQL Database
	err = model.InitLogDB()
	if err != nil {
		return err
	}

	// Initialize Redis
	err = common.InitRedisClient()
	if err != nil {
		return err
	}

	// Initialize i18n
	err = i18n.Init()
	if err != nil {
		common.SysError(common.LogText("failed to initialize i18n: %s", err.Error()))
		// Don't return error, i18n is not critical
	} else {
		common.SysLog(common.LogText("i18n initialized with languages: %s", strings.Join(i18n.SupportedLanguages(), ", ")))
	}
	// Register user language loader for lazy loading
	i18n.SetUserLangLoader(model.GetUserLanguage)

	service.StartAuthArtifactCleanup()

	return nil
}

// runBreakGlassCLI initializes only the minimal dependencies required for
// local Root emergency recovery (G.14 #6): configuration, primary PostgreSQL,
// mandatory LOG_DB for immutable auditing, and Redis for auth cache broadcast.
// It never starts the HTTP server, background schedulers, or writes to the
// read-only container filesystem.
func runBreakGlassCLI(args []string) int {
	_ = godotenv.Load(".env")
	common.InitEnvWithoutLogDir()
	// Always force non-master mode AFTER env init so Break-Glass CLI never runs
	// DDL AutoMigrate or master background bootstraps (GAP-P0-09 / G.14 #6).
	common.IsMasterNode = false
	model.CheckAdtyPostgreSQL()
	if err := model.PreflightLogDB(); err != nil {
		_, _ = os.Stderr.WriteString("break-glass preflight LOG_DB failed: " + err.Error() + "\n")
		return 1
	}
	if err := model.InitDB(); err != nil {
		_, _ = os.Stderr.WriteString("break-glass init DB failed: " + err.Error() + "\n")
		return 1
	}
	defer func() {
		_ = model.CloseDB()
	}()
	if err := model.InitLogDB(); err != nil {
		_, _ = os.Stderr.WriteString("break-glass init LOG_DB failed: " + err.Error() + "\n")
		return 1
	}
	if err := common.InitRedisClient(); err != nil {
		_, _ = os.Stderr.WriteString("break-glass init Redis failed: " + err.Error() + "\n")
		return 1
	}
	if common.RDB != nil {
		defer func() {
			_ = common.RDB.Close()
		}()
	}
	return service.ExecuteBreakGlassCLI(args, os.Stdin, os.Stdout, os.Stderr)
}
