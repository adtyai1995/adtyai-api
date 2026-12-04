package router

import (
	"embed"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// WebAssets holds the embedded dashboard frontend assets.
type WebAssets struct {
	BuildFS   embed.FS
	IndexPage []byte
}

func SetWebRouter(router *gin.Engine, assets WebAssets, pluginDispatcher gin.HandlerFunc) {
	setWebRouter(router, assets, pluginDispatcher, nil)
}

func isReservedWebPath(path string) bool {
	p := strings.ToLower(path)
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" || trimmed == "/zh-cn" ||
		trimmed == "/docs" || strings.HasPrefix(p, "/docs/") ||
		trimmed == "/partner" || strings.HasPrefix(p, "/partner/") ||
		trimmed == "/site.webmanifest" || trimmed == "/index.html" {
		return true
	}
	return false
}

func isSubsiteBlockedBrandAssetPath(p string) bool {
	switch strings.ToLower(p) {
	case "/site.webmanifest",
		"/adty-home.json",
		"/adty-site-home.json",
		"/adty-home-styles.json",
		"/favicon.ico",
		"/favicon-16x16.png",
		"/favicon-32x32.png",
		"/favicon-48x48.png",
		"/favicon-128x128.png",
		"/favicon-256x256.png",
		"/adty-apple-touch-icon.png",
		"/adty-og.png",
		"/android-chrome-192x192.png",
		"/android-chrome-512x512.png",
		"/maskable-512x512.png",
		"/mstile-150x150.png",
		"/logo.png",
		"/logo-dark.png",
		"/adty-logo.png",
		"/adty-logo-dark.png",
		"/adty-logo-480.png",
		"/adty-logo-960.png",
		"/adty-mark.png":
		return true
	default:
		return false
	}
}

func setWebRouter(router *gin.Engine, assets WebAssets, pluginDispatcher, external gin.HandlerFunc) {
	frontendFS := common.EmbedFolder(assets.BuildFS, "web/dist")
	compress := gzip.Gzip(gzip.DefaultCompression)

	rejectSubsiteReservedPath := func(c *gin.Context) {
		if service.AdtySiteForRequest(c) == nil {
			return
		}
		p := strings.ToLower(c.Request.URL.Path)
		if isSubsiteBlockedBrandAssetPath(p) || p == "/partner" || strings.HasPrefix(p, "/partner/") {
			c.Header("Cache-Control", "private, no-store")
			c.AbortWithStatus(http.StatusNotFound)
		}
	}
	compressHandler := func(c *gin.Context) {
		// ServeFrontendFiles sends build files already compressed.
		if !frontendFS.Exists("/", c.Request.URL.Path) {
			compress(c)
		}
	}
	staticDocs := AdtyStaticDocs()
	seoHomePages := AdtySEOHomePages(assets.IndexPage, assets.BuildFS)
	subsiteIndexHandler := func(c *gin.Context) {
		if site := service.AdtySiteForRequest(c); site != nil && strings.EqualFold(c.Request.URL.Path, "/index.html") {
			c.Header("Cache-Control", "private, no-store")
			c.Data(http.StatusOK, "text/html; charset=utf-8", adtyBrandDocument(assets.IndexPage, site, true))
			c.Abort()
		}
	}
	spaFallbackHandler := func(c *gin.Context) {
		// A missing build file must not fall back to the page: edges cache
		// /static/ across hosts, so a fallback page would leak one site's brand.
		if strings.HasPrefix(c.Request.RequestURI, "/v1") || strings.HasPrefix(c.Request.RequestURI, "/api") || strings.HasPrefix(c.Request.RequestURI, "/assets") ||
			strings.HasPrefix(c.Request.URL.Path, "/static/") {
			controller.RelayNotFound(c)
			return
		}
		if site := service.AdtySiteForRequest(c); site != nil {
			c.Header("Cache-Control", "private, no-store")
			c.Data(http.StatusOK, "text/html; charset=utf-8", adtyBrandDocument(assets.IndexPage, site, true))
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", assets.IndexPage)
	}

	buildWebHandlers := func(includePlugin bool) gin.HandlersChain {
		chain := gin.HandlersChain{
			rejectRetiredFeaturePath,
			rejectSubsiteReservedPath,
		}
		if includePlugin && pluginDispatcher != nil {
			chain = append(chain, func(c *gin.Context) {
				if isReservedWebPath(c.Request.URL.Path) || frontendFS.Exists("/", c.Request.URL.Path) {
					return
				}
				pluginDispatcher(c)
			})
		}
		chain = append(chain,
			middleware.RouteTag("web"),
		)
		if external != nil {
			chain = append(chain, external)
		}
		chain = append(chain,
			compressHandler,
			middleware.Cache(),
			// Serve externally mounted white-label /docs/ static site and subsite docs_url redirects.
			staticDocs,
			// Serve SEO metadata and prerendered content for the two official homes.
			seoHomePages,
			subsiteIndexHandler,
			middleware.ServeFrontendFiles(frontendFS),
			spaFallbackHandler,
		)
		return chain
	}

	// Register /docs and /docs/*filepath explicitly without pluginDispatcher so Gin
	// resolves /docs/ against a static prefix instead of falling into /:mode/mj
	// (preventing RedirectTrailingSlash loops) and plugins can never intercept /docs/*.
	docsHandlers := buildWebHandlers(false)
	router.Any("/docs", docsHandlers...)
	router.Any("/docs/*filepath", docsHandlers...)
	router.NoRoute(buildWebHandlers(true)...)
}

// rejectRetiredFeaturePath returns JSON 404 for retired namespaces, including
// official Playground /pg paths and the retired marketing module entry.
// /marketing has no page and neither plugins nor an external frontend may take
// it over. This is not a live relay route. See docs/adty/deleted-features.md.
func rejectRetiredFeaturePath(c *gin.Context) {
	p := strings.ToLower(c.Request.URL.Path)
	switch strings.TrimRight(p, "/") {
	case "/refund-policy", "/zh-tw", "/fr", "/ja", "/ko", "/ru", "/vi":
		// Reject retired pages before the SPA fallback, plugins, or an external frontend.
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	for _, prefix := range []string{"/pg", "/marketing", "/api/adty/marketing", "/api/adty/admin/marketing", "/api/deployments"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			controller.RelayNotFound(c)
			c.Abort()
			return
		}
	}
}
