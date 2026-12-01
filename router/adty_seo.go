package router

import (
	"bytes"
	"html"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// adtySEOHomeLang 是首页的一个语言网址（任务 9.3，执行层决定 22）。
type adtySEOHomeLang struct {
	path        string // 网址路径，也是 canonical 的路径
	contentLang string // 约定 E 的内容语言码，配置和预渲染文件按它取值
	hreflang    string
	ogLocale    string
}

// adtySEOHomeLangs is the official home language list used for hreflang and
// the sitemap (A.20.1): English `/` and Simplified Chinese `/zh-cn`.
var adtySEOHomeLangs = []adtySEOHomeLang{
	{"/", "en", "en", "en_US"},
	{"/zh-cn", "zh-CN", "zh-Hans", "zh_CN"},
}

const (
	adtySEOHeadStart         = "<!--adty-head-->"
	adtySEOHeadEnd           = "<!--/adty-head-->"
	adtySEOPrerenderFile     = "web/dist/adty-home.json"
	adtySEOSitePrerenderFile = "web/dist/adty-site-home.json"
	adtyHomeStylesFile       = "web/dist/adty-home-styles.json"
	// 上游 system_setting.ServerAddress 的默认值，没改过就当没设
	adtyDefaultServerAddress = "http://localhost:3000"
)

// adtyPrerender 是构建时预渲染的首页正文（web/scripts/adty/prerender-home.tsx 写的 adty-home.json），
// 第一次用到时读一次。读不到只告警一次，之后只写头部。
type adtyPrerender struct {
	once  sync.Once
	pages map[string]string
	file  string
}

func (p *adtyPrerender) load(buildFS fs.FS) map[string]string {
	p.once.Do(func() {
		file := p.file
		if file == "" {
			file = adtySEOPrerenderFile
		}
		data, err := fs.ReadFile(buildFS, file)
		if err == nil {
			err = common.Unmarshal(data, &p.pages)
		}
		if err != nil {
			common.SysError(common.LogText("home page prerender %s unavailable, serving head tags only: %s", file, err.Error()))
		}
	})
	return p.pages
}

// The build records the original link tags, including the deployment's asset
// prefix. An old or incomplete manifest leaves the ordinary document intact.
func adtyOptimizedHomeIndex(indexPage []byte, buildFS fs.FS) []byte {
	var manifest struct {
		CSS         string   `json:"css"`
		Stylesheets []string `json:"stylesheets"`
	}
	data, err := fs.ReadFile(buildFS, adtyHomeStylesFile)
	if err != nil || common.Unmarshal(data, &manifest) != nil || strings.TrimSpace(manifest.CSS) == "" || len(manifest.Stylesheets) == 0 {
		return nil
	}
	if !bytes.Contains(indexPage, []byte(`<div id="root"`)) || !bytes.Contains(indexPage, []byte("</body>")) {
		return nil
	}
	out := indexPage
	for i, link := range manifest.Stylesheets {
		if link == "" || bytes.Count(indexPage, []byte(link)) != 1 {
			return nil
		}
		replacement := `<template data-adty-home-style>` + link + `</template><noscript>` + link + `</noscript>`
		if i == 0 {
			replacement = `<style id="adty-home-critical">` + manifest.CSS + `</style>` + replacement
		}
		out = bytes.Replace(out, []byte(link), []byte(replacement), 1)
	}
	// Install listeners before inserting real links so even cached loads are
	// observed. Keep the static page on failure, including when React is ready.
	const loadStyles = `<script>
requestAnimationFrame(function () {
  requestAnimationFrame(function () {
    var templates = document.querySelectorAll('template[data-adty-home-style]');
    var pending = templates.length;
    templates.forEach(function (template) {
      var link = template.content.firstElementChild.cloneNode(true);
      link.addEventListener('load', function () {
        template.remove();
        if (--pending === 0) document.dispatchEvent(new Event('adty-home-styles-ready'));
      });
      template.before(link);
    });
  });
});
</script></body>`
	return bytes.Replace(out, []byte("</body>"), []byte(loadStyles), 1)
}

// AdtySEOHomePages 处理官方首页语言网址（`/`、`/zh-cn`）的 GET 和 HEAD：把 index.html 里 <!--adty-head-->
// 占位区换成这一页的标题、描述、canonical、hreflang 和分享标签，<html lang> 换成这一页的语言，
// 并在 #root 前插入预渲染的正文（任务 9.3，执行层决定 23）。其余请求原样交给后面的处理。
// indexPage 用 main.go 注入过统计脚本的那份。
func AdtySEOHomePages(indexPage []byte, buildFS fs.FS) gin.HandlerFunc {
	// Capture only persisted completion at router initialization. New installs
	// use the API fallback until restart; requests never read a mutable flag.
	var optimizedIndex []byte
	if model.IsSetupComplete() {
		indexPage = bytes.Replace(indexPage, []byte("</head>"), []byte(`<meta name="adty-setup-complete" content="true"></head>`), 1)
		optimizedIndex = adtyOptimizedHomeIndex(indexPage, buildFS)
	}
	prerender := &adtyPrerender{}
	sitePrerender := &adtyPrerender{file: adtySEOSitePrerenderFile}
	sharedCache := common.GetEnvOrDefaultBool("ADTY_HOME_SHARED_CACHE", false)
	var warnAddressOnce sync.Once
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			return
		}
		page, ok := adtySEOHomePage(c.Request.URL.Path)
		if !ok {
			return
		}
		// 分站（任务 11.3）：默认 noindex；开了 SeoIndex 才写正式头部，canonical 指向分站自己的地址。
		// 分站使用无平台品牌的模板，逐请求填入自己的品牌和专用 API 地址。
		if site := service.AdtySiteForRequest(c); site != nil {
			head := adtySiteSEO(site)
			if service.AdtyIsApiOnlyHost(c.Request.Host) {
				head.noindex = true
			}
			siteIndex := indexPage
			brand := service.AdtyBrandFor(site)
			customSiteHome := strings.TrimSpace(site.HomePageContent) != ""
			body := ""
			if !customSiteHome {
				body = "<main><h1>" + html.EscapeString(brand.Name) + "</h1></main>"
				if strings.TrimSpace(brand.Name) == "" {
					head.noindex = true
					body = ""
				} else if template := sitePrerender.load(buildFS)[page.contentLang]; template != "" {
					brandHTML := "<span>" + html.EscapeString(brand.Name) + "</span>"
					if brand.LogoURL != "" {
						brandHTML = `<img src="` + html.EscapeString(brand.LogoURL) + `" alt="` + html.EscapeString(brand.Name) + `" class="h-7 w-auto max-w-full object-contain" />`
					}
					apiBase := service.AdtySiteAPIBaseURL(site)
					if apiBase == "" {
						apiBase = "<BASE_URL>"
					}
					// Single-pass replacement: brand values cannot introduce template slots.
					body = strings.NewReplacer(
						"__ADTY_SITE_BRAND__", brandHTML,
						"__ADTY_SITE_API__", html.EscapeString(apiBase),
					).Replace(template)
					if optimizedIndex != nil {
						siteIndex = optimizedIndex
					}
				}
			}
			out := adtyRenderHomePage(siteIndex, page, head, body)
			out = adtyBrandDocument(out, site, false)
			if head.noindex {
				c.Header("X-Robots-Tag", "noindex")
			} else {
				c.Header("X-Robots-Tag", "index, follow")
			}
			c.Header("Cache-Control", "private, no-store")
			c.Data(http.StatusOK, "text/html; charset=utf-8", out)
			c.Abort()
			return
		}

		base := adtySEOBaseURL()
		if base == nil {
			warnAddressOnce.Do(func() {
				common.SysError(common.LogText("server address is not set; home pages are served without canonical and hreflang tags"))
			})
		}
		common.OptionMapRWMutex.RLock()
		customHome := strings.TrimSpace(common.OptionMap["HomePageContent"]) != ""
		common.OptionMapRWMutex.RUnlock()

		body := ""
		if !customHome {
			body = prerender.load(buildFS)[page.contentLang]
		}
		// An unset server address must not become an indexable page. The stock
		// index.html noindex is replaced by this head, so keep noindex until a
		// real origin is configured and the request host matches it.
		noindex := base == nil || !adtySameHost(c.Request.Host, base)
		head := adtyMainSEO(base, noindex)
		// 结构化数据只写在请求路径就是 / 的那一页（features.md：「只在 `/` 写」）。
		head.websiteData = adtySEOIsRootPath(c.Request.URL.Path)
		mainIndex := indexPage
		completeHome := optimizedIndex != nil && body != ""
		if completeHome {
			mainIndex = optimizedIndex
		}
		out := adtyRenderHomePage(mainIndex, page, head, body)
		if noindex {
			c.Header("X-Robots-Tag", "noindex")
		} else {
			c.Header("X-Robots-Tag", "index, follow")
		}

		serveAdtyMainHome(c, base, sharedCache, completeHome, out)
		c.Abort()
	}
}

// adtySEOIsRootPath 判断请求路径是不是首页根路径，末尾的 / 不算。
func adtySEOIsRootPath(path string) bool {
	return strings.TrimRight(path, "/") == ""
}

// adtySEOHomePage matches an official home URL, ignoring trailing slashes.
func adtySEOHomePage(path string) (adtySEOHomeLang, bool) {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		trimmed = "/"
	}
	for _, page := range adtySEOHomeLangs {
		if page.path == trimmed {
			return page, true
		}
	}
	return adtySEOHomeLang{}, false
}

// adtySEOBaseURL 是后台的服务器地址；没设或还是上游默认值时返回 nil。
func adtySEOBaseURL() *url.URL {
	raw := strings.TrimRight(strings.TrimSpace(system_setting.GetServerAddress()), "/")
	if raw == "" || raw == adtyDefaultServerAddress {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil
	}
	parsed.Path = ""
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed
}

// adtySameHost 比较请求的域名和服务器地址的域名，不看大小写和端口。
func adtySameHost(requestHost string, base *url.URL) bool {
	host := requestHost
	if h, _, err := net.SplitHostPort(requestHost); err == nil {
		host = h
	}
	return strings.EqualFold(host, base.Hostname())
}

func adtyRenderHomePage(indexPage []byte, page adtySEOHomeLang, head adtySEOHeadInput, body string) []byte {
	headTags := adtySEOHead(page, head)
	out := indexPage
	start := bytes.Index(out, []byte(adtySEOHeadStart))
	end := bytes.Index(out, []byte(adtySEOHeadEnd))
	if start >= 0 && end > start {
		replaced := make([]byte, 0, len(out)+len(headTags))
		replaced = append(replaced, out[:start]...)
		replaced = append(replaced, headTags...)
		replaced = append(replaced, out[end+len(adtySEOHeadEnd):]...)
		out = replaced
	}
	out = bytes.Replace(out, []byte(`<html lang="en">`),
		[]byte(`<html lang="`+page.hreflang+`" data-adty-seo="1">`), 1)
	if body != "" {
		prerendered := []byte(`<div id="adty-prerender">` + body + `</div>` + "\n    ")
		out = bytes.Replace(out, []byte(`<div id="root"`), append(prerendered, []byte(`<div id="root"`)...), 1)
	}
	return out
}

// adtyStripPlatformAnalytics removes platform-level Umami and Google Analytics
// script tags before serving any HTML document to a reseller subsite (GAP-P2-06).
func adtyStripPlatformAnalytics(page []byte) []byte {
	stripBlock := func(src []byte, startMarker, endMarker string) []byte {
		for {
			a, rest, ok := bytes.Cut(src, []byte(startMarker))
			if !ok {
				return src
			}
			_, b, ok := bytes.Cut(rest, []byte(endMarker))
			if !ok {
				return src
			}
			src = bytes.Join([][]byte{a, b}, nil)
		}
	}
	page = stripBlock(page, "<!--adty-umami-start-->", "<!--adty-umami-end-->")
	page = stripBlock(page, "<!--adty-ga-start-->", "<!--adty-ga-end-->")
	// Also strip legacy un-marked Umami / GA injections (e.g. from pre-injected test HTML).
	for {
		idx := bytes.Index(page, []byte(`data-website-id="`))
		if idx < 0 {
			break
		}
		openIdx := bytes.LastIndex(page[:idx], []byte("<script"))
		closeRel := bytes.Index(page[idx:], []byte("</script>"))
		if openIdx < 0 || closeRel < 0 {
			break
		}
		page = append(append([]byte(nil), page[:openIdx]...), page[idx+closeRel+len("</script>"):]...)
	}
	for {
		idx := bytes.Index(page, []byte("googletagmanager.com/gtag/js"))
		if idx < 0 {
			break
		}
		openIdx := bytes.LastIndex(page[:idx], []byte("<script"))
		closeRel := bytes.Index(page[idx:], []byte("</script>"))
		if openIdx < 0 || closeRel < 0 {
			break
		}
		endPos := idx + closeRel + len("</script>")
		// Strip immediately following inline gtag config script if present.
		tail := page[endPos:]
		if bytes.HasPrefix(tail, []byte("<script>window.dataLayer")) {
			if c2 := bytes.Index(tail, []byte("</script>")); c2 >= 0 {
				endPos += c2 + len("</script>")
			}
		}
		page = append(append([]byte(nil), page[:openIdx]...), page[endPos:]...)
	}
	return page
}

// Only server-controlled template markers are replaced. Brand values are data, never markup.
func adtyBrandDocument(page []byte, site *model.AdtySite, direct bool) []byte {
	page = adtyStripPlatformAnalytics(page)
	brand := service.AdtyBrandFor(site)
	esc := html.EscapeString
	title := brand.Title
	if title == "" {
		title = brand.Name
	}
	icon := brand.FaviconURL
	if icon == "" {
		icon = brand.LogoURL
	}
	if icon == "" {
		icon = "data:,"
	}
	block := func(start, end, replacement string) {
		a, _, ok := bytes.Cut(page, []byte(start))
		if !ok {
			return
		}
		_, b, ok := bytes.Cut(page[len(a)+len(start):], []byte(end))
		if !ok {
			return
		}
		page = bytes.Join([][]byte{a, []byte(replacement), b}, nil)
	}
	if direct {
		block(adtySEOHeadStart, adtySEOHeadEnd, `<title>`+esc(title)+`</title><meta name="robots" content="noindex" />`)
	}
	icons := `<meta name="title" content="` + esc(title) + `" /><link rel="icon" href="` + esc(icon) + `" />`
	if icon != "data:," {
		icons += `<link rel="apple-touch-icon" href="` + esc(icon) + `" />`
	}
	block("<!--adty-brand-icons-->", "<!--/adty-brand-icons-->", icons)
	attrs := `<html data-adty-site-id="` + strconv.Itoa(site.Id) + `" data-site-name="` + esc(brand.Name) + `" data-site-title="` + esc(title) + `" data-site-logo="` + esc(brand.LogoURL) + `" data-site-icon="` + esc(icon) + `" data-site-api="` + esc(service.AdtySiteAPIBaseURL(site)) + `" `
	return bytes.Replace(page, []byte("<html "), []byte(attrs), 1)
}

// adtySEOHeadInput 是一页首页头部的内容：主站来自 adty_seo_setting，分站来自站点品牌（任务 11.3）。
type adtySEOHeadInput struct {
	siteName    string
	title       func(lang string) string
	description func(lang string) string
	image       string
	base        *url.URL // nil 时不写 canonical、hreflang、og:url、结构化数据
	noindex     bool
	websiteData bool // 只有主站的 / 写 WebSite 结构化数据
}

// adtyMainSEO 是主站首页的头部。
func adtyMainSEO(base *url.URL, noindex bool) adtySEOHeadInput {
	seo := adty_setting.GetSEOSetting()
	return adtySEOHeadInput{
		siteName: common.AdtyBrandName,
		title: func(lang string) string {
			if title := adtyPickSEOText(seo.HomeTitle, lang); title != "" {
				return title
			}
			return common.AdtyBrandName
		},
		description: func(lang string) string { return adtyPickSEOText(seo.HomeDescription, lang) },
		image:       seo.OGImage,
		base:        base,
		noindex:     noindex,
		websiteData: true,
	}
}

// adtySiteSEO 是分站首页的头部：标题优先用站长自定义 title，否则用站名，分享图是 Logo。
// 没开 SeoIndex 时 noindex，不写 canonical；开了时 canonical 指向分站自己的地址，不指向主站。
func adtySiteSEO(site *model.AdtySite) adtySEOHeadInput {
	brand := service.AdtyBrandFor(site)
	title := brand.Name
	if customTitle := strings.TrimSpace(brand.Title); customTitle != "" {
		title = customTitle
	}
	input := adtySEOHeadInput{
		siteName:    brand.Name,
		title:       func(string) string { return title },
		description: func(string) string { return "" },
		image:       brand.LogoURL,
		noindex:     !site.SeoIndex,
	}
	if site.SeoIndex {
		if parsed, err := url.Parse(brand.BaseURL); err == nil && parsed.Host != "" {
			input.base = parsed
		}
	}
	return input
}

// adtySEOHead 生成占位区换上的标签。所有值都经过 html.EscapeString。
func adtySEOHead(page adtySEOHomeLang, head adtySEOHeadInput) string {
	title := head.title(page.contentLang)
	description := head.description(page.contentLang)
	base := head.base

	var b strings.Builder
	esc := html.EscapeString
	writeMeta := func(attr, name, content string) {
		b.WriteString(`<meta ` + attr + `="` + name + `" content="` + esc(content) + `" />` + "\n    ")
	}
	b.WriteString("<title>" + esc(title) + "</title>\n    ")
	if description != "" {
		writeMeta("name", "description", description)
	}
	if head.noindex {
		writeMeta("name", "robots", "noindex")
	}
	if base != nil {
		origin := base.String()
		canonical := origin + page.path
		b.WriteString(`<link rel="canonical" href="` + esc(canonical) + `" />` + "\n    ")
		for _, alt := range adtySEOHomeLangs {
			b.WriteString(`<link rel="alternate" hreflang="` + alt.hreflang + `" href="` + esc(origin+alt.path) + `" />` + "\n    ")
		}
		b.WriteString(`<link rel="alternate" hreflang="x-default" href="` + esc(origin+"/") + `" />` + "\n    ")
		writeMeta("property", "og:url", canonical)
	}
	writeMeta("property", "og:type", "website")
	writeMeta("property", "og:site_name", head.siteName)
	writeMeta("property", "og:title", title)
	if description != "" {
		writeMeta("property", "og:description", description)
	}
	if image := adtySEOImageURL(head.image, base); image != "" {
		writeMeta("property", "og:image", image)
	}
	writeMeta("property", "og:locale", page.ogLocale)
	writeMeta("name", "twitter:card", "summary_large_image")
	if head.websiteData && base != nil && page.path == "/" {
		// Google 只认根域名首页的这段数据来决定搜索结果里的站名
		data, err := common.Marshal(map[string]any{
			"@context":      "https://schema.org",
			"@type":         "WebSite",
			"name":          common.AdtyBrandName,
			"alternateName": []string{common.AdtyBrandSlug, strings.TrimPrefix(common.AdtyBrandURL, "https://")},
			"url":           base.String() + "/",
		})
		if err == nil {
			b.WriteString(`<script type="application/ld+json">` + string(data) + "</script>\n    ")
		}
	}
	return strings.TrimRight(b.String(), " \n")
}

// adtyPickSEOText 取这种语言的文本，没填就用 en 的。
func adtyPickSEOText(texts map[string]string, lang string) string {
	if text := strings.TrimSpace(texts[lang]); text != "" {
		return text
	}
	return strings.TrimSpace(texts["en"])
}

// adtySEOImageURL 把以 / 开头的分享图拼成绝对地址；没有服务器地址时只能写相对地址。
func adtySEOImageURL(image string, base *url.URL) string {
	image = strings.TrimSpace(image)
	if image == "" || !strings.HasPrefix(image, "/") || strings.HasPrefix(image, "//") {
		return image
	}
	if base == nil {
		return image
	}
	return base.String() + image
}

// AdtyRobotsTxt 按站点返回 /robots.txt（任务 11.3）：没开 SEO 的分站、主站/分站 API 域名整站 Disallow；
// 主站网站域名和开了 SEO 的分站网站域名只屏蔽接口。站点由 11.2 的 AdtySiteContext 放进上下文。
func AdtyRobotsTxt() gin.HandlerFunc {
	return func(c *gin.Context) {
		body := "User-agent: *\nDisallow: /api/\nDisallow: /v1/\nDisallow: /pay/\n"
		site := service.AdtySiteForRequest(c)
		isAPIHost := service.AdtyIsApiOnlyHost(c.Request.Host) || (site == nil && service.AdtyIsMainAPIHost(c.Request.Host) && !service.AdtyIsMainSiteHost(c.Request.Host))
		if isAPIHost || (site != nil && !site.SeoIndex) {
			body = "User-agent: *\nDisallow: /\n"
		} else if base := adtySitemapBase(c); base != "" {
			body += "Sitemap: " + base + "/sitemap.xml\n"
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(body))
	}
}

// AdtySitemap lists only the indexable homepage language URLs. Other pages
// stay noindex and are omitted. A site that is not open for indexing, or a
// main site without a configured server address, returns an empty urlset.
func AdtySitemap() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "application/xml; charset=utf-8", adtySitemapXML(adtySitemapBase(c)))
	}
}

func adtySitemapBase(c *gin.Context) string {
	site := service.AdtySiteForRequest(c)
	isAPIHost := service.AdtyIsApiOnlyHost(c.Request.Host) || (site == nil && service.AdtyIsMainAPIHost(c.Request.Host) && !service.AdtyIsMainSiteHost(c.Request.Host))
	if isAPIHost {
		return ""
	}
	if site != nil {
		if !site.SeoIndex {
			return ""
		}
		return strings.TrimRight(service.AdtySiteBaseURL(site), "/")
	}
	base := adtySEOBaseURL()
	if base == nil {
		return ""
	}
	return strings.TrimRight(base.String(), "/")
}

func adtySitemapXML(base string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	if base != "" {
		for _, page := range adtySEOHomeLangs {
			loc := base + page.path
			b.WriteString("  <url><loc>" + html.EscapeString(loc) + "</loc>")
			for _, alt := range adtySEOHomeLangs {
				b.WriteString(`<xhtml:link rel="alternate" hreflang="` + html.EscapeString(alt.hreflang) + `" href="` + html.EscapeString(base+alt.path) + `"/>`)
			}
			b.WriteString("</url>\n")
		}
	}
	b.WriteString("</urlset>\n")
	return []byte(b.String())
}
