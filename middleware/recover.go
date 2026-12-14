package middleware

import (
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// Gin emits its own two local timestamps. Convert just those known header
// fields, leaving the panic text and stack intact and preserving log rotation.
type recoveryLogWriter struct{}

func (recoveryLogWriter) Write(p []byte) (int, error) {
	text := string(p)
	const prefix = "\n\n\x1b[31m"
	if rest, ok := strings.CutPrefix(text, prefix); ok && len(rest) >= 19 {
		const layout = "2006/01/02 15:04:05"
		if stamp, err := time.ParseInLocation(layout, rest[:19], time.Local); err == nil {
			text = prefix + stamp.In(common.BusinessLocation).Format(layout) + rest[19:]
		}
	}
	if before, rest, ok := strings.Cut(text, " [Recovery] "); ok && len(rest) >= 21 {
		const layout = "2006/01/02 - 15:04:05"
		if stamp, err := time.ParseInLocation(layout, rest[:21], time.Local); err == nil {
			text = before + " [Recovery] " + stamp.In(common.BusinessLocation).Format(layout) + rest[21:]
		}
	}
	if _, err := common.ErrorLogWriter.Write([]byte(text)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// PanicRecover is the server-wide panic recovery. Gin logs the panic stack
// through common.ErrorLogWriter so it reaches the current log file.
func PanicRecover() gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(recoveryLogWriter{}, func(c *gin.Context, err any) {
		common.SysLog(common.LogText("panic detected: %v", err))
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"message": "Internal server error, please contact support",
				"type":    "internal_error",
			},
		})
	})
}
