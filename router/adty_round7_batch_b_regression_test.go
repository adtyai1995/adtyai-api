package router

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRound7P2_04_SubsiteBrandAssetBlockingAndDocsFavicon(t *testing.T) {
	// Main-site brand assets blocked on subsites.
	for _, blocked := range []string{
		"/site.webmanifest", "/favicon.ico", "/favicon-16x16.png", "/favicon-32x32.png",
		"/adty-apple-touch-icon.png", "/adty-og.png", "/logo.png", "/logo-dark.png",
		"/android-chrome-192x192.png", "/maskable-512x512.png", "/mstile-150x150.png",
	} {
		assert.True(t, isSubsiteBlockedBrandAssetPath(blocked), "expected %s to be blocked on subsite", blocked)
	}
	// Brand-neutral hero map asset stays allowed.
	assert.False(t, isSubsiteBlockedBrandAssetPath("/adty-world-dots.svg"))

	// Subsite docs HTML injects explicit favicon (or data:, fallback) to avoid browser /favicon.ico fetch.
	raw := []byte(`<!doctype html><html><head><title>ADTY AI Docs</title></head><body>ok</body></html>`)
	outWithIcon := string(transformAdtyDocsHTML(raw, adtyDocsRenderProfile{
		IsSubsite: true, Name: "Acme", Favicon: "https://acme.example/icon.png",
	}))
	assert.Contains(t, outWithIcon, `<link rel="icon" href="https://acme.example/icon.png" />`)
	assert.Contains(t, outWithIcon, `<link rel="apple-touch-icon" href="https://acme.example/icon.png" />`)

	outEmptyIcon := string(transformAdtyDocsHTML(raw, adtyDocsRenderProfile{
		IsSubsite: true, Name: "Acme",
	}))
	assert.Contains(t, outEmptyIcon, `<link rel="icon" href="data:," />`)
	assert.NotContains(t, outEmptyIcon, `apple-touch-icon`)
}
