package common

import (
	"fmt"
	"io"
	"time"
)

// BusinessLocation is independent of the host timezone and daylight saving.
var BusinessLocation = func() *time.Location {
	if location, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return location
	}
	return time.FixedZone("Asia/Shanghai", 8*3600)
}()

// ShanghaiLogWriter timestamps standard-library log records without changing
// time.Local, which is also used by external protocol clients.
type ShanghaiLogWriter struct {
	Writer io.Writer
	Prefix string
}

func (w ShanghaiLogWriter) Write(p []byte) (int, error) {
	_, err := fmt.Fprintf(w.Writer, "%s%s %s", w.Prefix, time.Now().In(BusinessLocation).Format("2006/01/02 15:04:05"), p)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}
