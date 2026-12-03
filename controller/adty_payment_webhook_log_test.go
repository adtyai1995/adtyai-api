package controller

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestModeF_R4_P2_01_ThrottledPaymentWebhookRejectLog(t *testing.T) {
	paymentWebhookLogMu.Lock()
	oldBuckets := paymentWebhookLogBuckets
	oldNow := paymentWebhookLogNow
	oldSink := paymentWebhookLogSink
	paymentWebhookLogBuckets = make(map[string]*paymentWebhookLogBucket)
	paymentWebhookLogMu.Unlock()
	t.Cleanup(func() {
		paymentWebhookLogMu.Lock()
		paymentWebhookLogBuckets = oldBuckets
		paymentWebhookLogNow = oldNow
		paymentWebhookLogSink = oldSink
		paymentWebhookLogMu.Unlock()
	})

	now := time.Unix(1700000000, 0)
	paymentWebhookLogNow = func() time.Time { return now }
	var emitted []string
	paymentWebhookLogSink = func(s string) { emitted = append(emitted, s) }

	// First hit logs immediately; next 4 hits within 30s are suppressed.
	for i := 0; i < 5; i++ {
		adtyLogThrottledPaymentWebhookReject("epay:42:bad_sig", "epay notify rejected channel=42: bad signature or pid")
	}
	if len(emitted) != 1 {
		t.Fatalf("expected 1 emitted log within window, got %d: %v", len(emitted), emitted)
	}

	// After 30s window elapses, next hit logs and reports suppressed=4.
	now = now.Add(paymentWebhookRejectLogWindow)
	adtyLogThrottledPaymentWebhookReject("epay:42:bad_sig", "epay notify rejected channel=42: bad signature or pid")
	if len(emitted) != 2 || !strings.Contains(emitted[1], "suppressed=4") {
		t.Fatalf("expected second log with suppressed=4, got %v", emitted)
	}

	// Cardinality stays strictly bounded under > maxBuckets distinct keys.
	for i := 0; i < paymentWebhookRejectLogMaxBuckets+50; i++ {
		adtyLogThrottledPaymentWebhookReject(fmt.Sprintf("flood:%d", i), "flood")
	}
	paymentWebhookLogMu.Lock()
	bucketCount := len(paymentWebhookLogBuckets)
	paymentWebhookLogMu.Unlock()
	if bucketCount > paymentWebhookRejectLogMaxBuckets {
		t.Fatalf("expected bucket count <= %d, got %d", paymentWebhookRejectLogMaxBuckets, bucketCount)
	}
}
