package controller

import (
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	paymentWebhookRejectLogWindow     = 30 * time.Second
	paymentWebhookRejectLogMaxBuckets = 256
)

type paymentWebhookLogBucket struct {
	lastLogged time.Time
	suppressed int
}

var (
	paymentWebhookLogMu      sync.Mutex
	paymentWebhookLogBuckets = make(map[string]*paymentWebhookLogBucket)
	paymentWebhookLogNow     = time.Now
	paymentWebhookLogSink    = common.SysLog
)

// adtyLogThrottledPaymentWebhookReject rate-limits unauthenticated payment webhook
// rejection security logs per bounded key so a callback flood cannot saturate [SYS] logs.
func adtyLogThrottledPaymentWebhookReject(key, msg string) {
	now := paymentWebhookLogNow()
	paymentWebhookLogMu.Lock()
	b, ok := paymentWebhookLogBuckets[key]
	if ok && now.Sub(b.lastLogged) < paymentWebhookRejectLogWindow {
		b.suppressed++
		paymentWebhookLogMu.Unlock()
		return
	}
	suppressed := 0
	if ok {
		suppressed = b.suppressed
		b.lastLogged = now
		b.suppressed = 0
	} else {
		if len(paymentWebhookLogBuckets) >= paymentWebhookRejectLogMaxBuckets {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range paymentWebhookLogBuckets {
				if now.Sub(v.lastLogged) >= paymentWebhookRejectLogWindow {
					delete(paymentWebhookLogBuckets, k)
					continue
				}
				if oldestKey == "" || v.lastLogged.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.lastLogged
				}
			}
			if len(paymentWebhookLogBuckets) >= paymentWebhookRejectLogMaxBuckets && oldestKey != "" {
				delete(paymentWebhookLogBuckets, oldestKey)
			}
		}
		paymentWebhookLogBuckets[key] = &paymentWebhookLogBucket{lastLogged: now}
	}
	paymentWebhookLogMu.Unlock()

	if suppressed > 0 {
		paymentWebhookLogSink(fmt.Sprintf("%s (suppressed=%d)", msg, suppressed))
		return
	}
	paymentWebhookLogSink(msg)
}
