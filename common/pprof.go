package common

import (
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
	for {
		monitorCPUOnce()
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
	percent, err := readCPUPercent(time.Second, false)
	if err != nil {
		SysLog(LogText("failed to read cpu usage: %s", err.Error()))
		time.Sleep(monitorIdleSleep)
		return
	}
	if len(percent) == 0 || percent[0] <= 80 {
		time.Sleep(monitorIdleSleep)
		return
	}
	SysLog(LogText("cpu usage too high"))
	if err := os.MkdirAll(pprofDir, 0750); err != nil {
		SysLog(LogText("failed to create the pprof directory: %s", err.Error()))
		time.Sleep(monitorIdleSleep)
		return
	}
	filePath := filepath.Join(pprofDir, fmt.Sprintf("cpu-%s.pprof", time.Now().Format("20060102150405")))
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0640)
	if err != nil {
		SysLog(LogText("failed to create the pprof file: %s", err.Error()))
		time.Sleep(monitorIdleSleep)
		return
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		SysLog(LogText("failed to start pprof: %s", err.Error()))
		f.Close()
		time.Sleep(monitorIdleSleep)
		return
	}
	time.Sleep(10 * time.Second)
	pprof.StopCPUProfile()
	f.Close()
	pruneOldPprofFiles(pprofDir, maxPprofFiles)
	time.Sleep(monitorIdleSleep)
}
