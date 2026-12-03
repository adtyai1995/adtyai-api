package service

import (
	"testing"
	"time"
)

func TestEffectiveAdtyImageProbeTimeoutKeepsConsoleRange(t *testing.T) {
	cases := []time.Duration{
		5 * time.Second,
		15 * time.Second,
		60 * time.Second,
	}
	for _, want := range cases {
		if got := effectiveAdtyImageProbeTimeout(want); got != want {
			t.Fatalf("image probe timeout %s became %s", want, got)
		}
	}
}
