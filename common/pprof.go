package common

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"time"

	"github.com/shirou/gopsutil/cpu"
)

var readCPUPercent = cpu.Percent
var monitorIdleSleep = 30 * time.Second
var pprofDir = "./pprof"

const maxPprofFiles = 20

// Monitor 定时监控cpu使用率，超过阈值输出pprof文件。
// 采样失败只记日志，不能把进程打退出。
func Monitor() {
	MonitorWithContext(context.Background())
}

// MonitorWithContext runs the CPU pprof monitor until ctx is canceled,
// ensuring any active CPU profile file is cleanly flushed and closed on shutdown.
func MonitorWithContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	for ctx.Err() == nil {
		monitorCPUOnceWithContext(ctx)
	}
}

func monitorSleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func pruneOldPprofFiles(dir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "cpu-") && strings.HasSuffix(name, ".pprof") {
			names = append(names, name)
		}
	}
	if len(names) <= keep {
		return
	}
	slices.Sort(names)
	for _, name := range names[:len(names)-keep] {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func monitorCPUOnce() {
	monitorCPUOnceWithContext(context.Background())
}

func monitorCPUOnceWithContext(ctx context.Context) {
	percent, err := readCPUPercent(time.Second, false)
	if err != nil {
		SysLog(LogText("failed to read cpu usage: %s", err.Error()))
		monitorSleepContext(ctx, monitorIdleSleep)
		return
	}
	if len(percent) == 0 || percent[0] <= 80 {
		monitorSleepContext(ctx, monitorIdleSleep)
		return
	}
	if ctx.Err() != nil {
		return
	}
	SysLog(LogText("cpu usage too high"))
	if err := os.MkdirAll(pprofDir, 0750); err != nil {
		SysLog(LogText("failed to create the pprof directory: %s", err.Error()))
		monitorSleepContext(ctx, monitorIdleSleep)
		return
	}
	filePath := filepath.Join(pprofDir, fmt.Sprintf("cpu-%s.pprof", time.Now().Format("20060102150405")))
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0640)
	if err != nil {
		SysLog(LogText("failed to create the pprof file: %s", err.Error()))
		monitorSleepContext(ctx, monitorIdleSleep)
		return
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		SysLog(LogText("failed to start pprof: %s", err.Error()))
		_ = f.Close()
		monitorSleepContext(ctx, monitorIdleSleep)
		return
	}
	monitorSleepContext(ctx, 10*time.Second)
	pprof.StopCPUProfile()
	_ = f.Close()
	pruneOldPprofFiles(pprofDir, maxPprofFiles)
	monitorSleepContext(ctx, monitorIdleSleep)
}
