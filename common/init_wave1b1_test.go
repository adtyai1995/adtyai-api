package common

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInitEnvWithoutLogDirDoesNotCreateLogsDirectory(t *testing.T) {
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	origLogDir := *LogDir
	*LogDir = "./logs"
	t.Cleanup(func() {
		*LogDir = origLogDir
	})

	InitEnvWithoutLogDir()

	if _, err := os.Stat(filepath.Join(tmp, "logs")); !os.IsNotExist(err) {
		t.Fatalf("expected ./logs not to be created by InitEnvWithoutLogDir, stat err=%v", err)
	}
}
