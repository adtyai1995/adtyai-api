package logger

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

// QuotaDisplayConfig decouples logger from setting/operation_setting so the
// low-level logging package never imports business settings.
type QuotaDisplayConfig struct {
	DisplayType  string
	USDRate      float64
	CustomRate   float64
	CustomSymbol string
}

var quotaDisplayProvider atomic.Pointer[func() QuotaDisplayConfig]

// SetQuotaDisplayProvider registers how FormatQuota/LogQuota read the active
// currency display configuration (wired by setting/operation_setting).
func SetQuotaDisplayProvider(fn func() QuotaDisplayConfig) {
	if fn == nil {
		quotaDisplayProvider.Store(nil)
		return
	}
	quotaDisplayProvider.Store(&fn)
}

const (
	loggerINFO  = "INFO"
	loggerWarn  = "WARN"
	loggerError = "ERR"
	loggerDebug = "DEBUG"
)

const maxLogCount = 1000000

var logCount atomic.Int64
var setupLogLock sync.Mutex
var setupLogWorking atomic.Bool
var currentLogPath string
var currentLogPathMu sync.RWMutex
var currentLogFile *os.File

func GetCurrentLogPath() string {
	currentLogPathMu.RLock()
	defer currentLogPathMu.RUnlock()
	return currentLogPath
}

func SetupLogger() {
	setupLogger(true)
}

func setupLogger(fatalOnError bool) {
	if *common.LogDir == "" {
		return
	}
	ok := setupLogLock.TryLock()
	if !ok {
		log.Println(common.LogText("setup log is already working"))
		return
	}
	defer setupLogLock.Unlock()

	logPath := filepath.Join(*common.LogDir, fmt.Sprintf("oneapi-%s.log", time.Now().In(common.BusinessLocation).Format("20060102150405")))
	fd, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0640)
	if err != nil {
		if fatalOnError {
			log.Fatal(common.LogText("failed to open log file"))
		}
		log.Printf("%s: %v", common.LogText("failed to open log file"), err)
		return
	}
	currentLogPathMu.Lock()
	oldFile := currentLogFile
	currentLogPath = logPath
	currentLogFile = fd
	currentLogPathMu.Unlock()

	common.LogWriterMu.Lock()
	gin.DefaultWriter = io.MultiWriter(os.Stdout, fd)
	gin.DefaultErrorWriter = io.MultiWriter(os.Stderr, fd)
	if oldFile != nil {
		_ = oldFile.Close()
	}
	common.LogWriterMu.Unlock()
}

func LogInfo(ctx context.Context, msg string) {
	logHelper(ctx, loggerINFO, msg)
}

func LogWarn(ctx context.Context, msg string, args ...any) {
	if len(args) > 0 {
		msg = fmt.Sprintf(msg, args...)
	}
	logHelper(ctx, loggerWarn, msg)
}

func LogError(ctx context.Context, msg string) {
	logHelper(ctx, loggerError, msg)
}

// LogDebug formats msg with common.LogText only when debug logging is on, so
// callers pass the format and its arguments instead of a formatted string.
func LogDebug(ctx context.Context, msg string, args ...any) {
	if common.DebugEnabled {
		logHelper(ctx, loggerDebug, common.LogText(msg, args...))
	}
}

func logHelper(ctx context.Context, level string, msg string) {
	var id any = "SYSTEM"
	if ctx != nil {
		if requestID := ctx.Value(common.RequestIdKey); requestID != nil {
			id = requestID
		}
	}
	now := time.Now().In(common.BusinessLocation)
	common.LogWriterMu.RLock()
	writer := gin.DefaultErrorWriter
	if level == loggerINFO {
		writer = gin.DefaultWriter
	}
	_, _ = fmt.Fprintf(writer, "[%s] %v | %s | %s \n", level, now.Format("2006/01/02 - 15:04:05"), id, msg)
	common.LogWriterMu.RUnlock()
	if *common.LogDir != "" && logCount.Add(1) > maxLogCount && setupLogWorking.CompareAndSwap(false, true) {
		logCount.Store(0)
		common.Go(func() {
			defer setupLogWorking.Store(false)
			setupLogger(false)
		})
	}
}

func formatQuota(quota int, forLog bool) string {
	q := float64(quota)
	quotaPerUnit := float64(common.FixedQuotaPerUnit)
	cfg := QuotaDisplayConfig{DisplayType: "USD", USDRate: 1, CustomRate: 1, CustomSymbol: "¤"}
	if provider := quotaDisplayProvider.Load(); provider != nil && *provider != nil {
		cfg = (*provider)()
	}
	switch cfg.DisplayType {
	case "CNY":
		cny := (q / quotaPerUnit) * cfg.USDRate
		if forLog {
			return common.LogText("¥%.6f quota", cny)
		}
		return fmt.Sprintf("¥%.6f", cny)
	case "CUSTOM":
		rate := cfg.CustomRate
		symbol := cfg.CustomSymbol
		if symbol == "" {
			symbol = "¤"
		}
		if rate <= 0 {
			rate = 1
		}
		v := (q / quotaPerUnit) * rate
		if forLog {
			return common.LogText("%s%.6f quota", symbol, v)
		}
		return fmt.Sprintf("%s%.6f", symbol, v)
	case "TOKENS":
		if forLog {
			return common.LogText("%d quota points", quota)
		}
		return fmt.Sprintf("%d", quota)
	default: // USD
		usd := q / quotaPerUnit
		if forLog {
			return common.LogText("＄%.6f quota", usd)
		}
		return fmt.Sprintf("＄%.6f", usd)
	}
}

// LogQuota formats a quota for a server log line.
func LogQuota(quota int) string {
	return formatQuota(quota, true)
}

func FormatQuota(quota int) string {
	return formatQuota(quota, false)
}

// LogJson 仅供测试使用 only for test
func LogJson(ctx context.Context, msg string, obj any) {
	if !common.DebugEnabled {
		return
	}
	jsonStr, err := common.Marshal(obj)
	if err != nil {
		LogError(ctx, common.LogText("json marshal failed: %s", err.Error()))
		return
	}
	LogDebug(ctx, "%s | %s", msg, jsonStr)
}
