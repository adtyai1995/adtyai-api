package router

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	pathpkg "path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
)

const (
	adtyDocsDefaultName        = "ADTY AI"
	adtyDocsDefaultSiteURL     = "https://www.adtyai.com"
	adtyDocsDefaultAPIBase     = "https://api.adtyai.com"
	adtyDocsDefaultSiteHost    = "www.adtyai.com"
	adtyDocsDefaultAPIHost     = "api.adtyai.com"
	adtyDocsDefaultRootHost    = "adtyai.com"
	adtyDocsSubsiteAPIHolder   = "https://YOUR_API_DOMAIN"
	adtyDocsSubsiteHostHold    = "YOUR_API_DOMAIN"
	adtyDocsMaxCacheEntries    = 4096
	adtyDocsMaxCacheBytes      = 128 << 20
	adtyDocsMaxReadBytes       = 32 << 20
	adtyDocsMaxJSTemplateDepth = 64
)

var (
	adtyDocsPartnerPreloadRe = regexp.MustCompile(`(?i)<link\b[^>]*guides_partner[^>]*>`)
	adtyDocsHTMLTagRe        = regexp.MustCompile(`(?i)<html\b([^>]*)>`)
	adtyDocsClassAttrRe      = regexp.MustCompile(`(?i)\bclass="([^"]*)"`)
	adtyDocsBrandTokenRe     = regexp.MustCompile(`(?i)https?://(?:(?:api|www)\.)?adtyai\.com|(?:(?:api|www)\.)?adtyai\.com|(?:(?:api|www)-)?adtyai-com|adty-ai|adty ai`)
)

type adtyDocsRenderProfile struct {
	IsSubsite  bool   `json:"isSubsite"`
	IsMainSite bool   `json:"isMainSite"`
	Name       string `json:"name"`
	SiteURL    string `json:"siteUrl"`
	SiteHost   string `json:"-"`
	APIBase    string `json:"apiBase"`
	APIHost    string `json:"-"`
	Logo       string `json:"logo"`
	Favicon    string `json:"favicon"`
}

func (p adtyDocsRenderProfile) needsRewrite() bool {
	if p.IsSubsite {
		return true
	}
	return p.Name != adtyDocsDefaultName ||
		(p.SiteURL != "" && p.SiteURL != adtyDocsDefaultSiteURL) ||
		(p.APIBase != "" && p.APIBase != adtyDocsDefaultAPIBase)
}

func (p adtyDocsRenderProfile) cacheKey() string {
	return strings.Join([]string{
		strconv.FormatBool(p.IsSubsite),
		p.Name,
		p.SiteURL,
		p.APIBase,
		p.Logo,
		p.Favicon,
	}, "\x00")
}

func adtyDocsSlugify(raw, fallback string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" || strings.Contains(res, "adty") {
		return fallback
	}
	return res
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func indexFoldASCII(s, lowerNeedle string, from int) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		if from < 0 {
			return 0
		}
		if from > len(s) {
			return -1
		}
		return from
	}
	if from < 0 {
		from = 0
	}
	limit := len(s) - nLen
	if from > limit {
		return -1
	}
	first := lowerNeedle[0]
	for i := from; i <= limit; i++ {
		if asciiLowerByte(s[i]) != first {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			if asciiLowerByte(s[i+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func indexFoldASCIIBytes(b []byte, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return 0
	}
	limit := len(b) - nLen
	if limit < 0 {
		return -1
	}
	first := lowerNeedle[0]
	for i := 0; i <= limit; i++ {
		if asciiLowerByte(b[i]) != first {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			if asciiLowerByte(b[i+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func adtyDocsMaybeContainsBrandString(s string) bool {
	return indexFoldASCII(s, "adtyai", 0) >= 0 ||
		indexFoldASCII(s, "adty ai", 0) >= 0 ||
		indexFoldASCII(s, "adty-ai", 0) >= 0
}

func adtyDocsMaybeContainsBrandBytes(b []byte) bool {
	return indexFoldASCIIBytes(b, "adtyai") >= 0 ||
		indexFoldASCIIBytes(b, "adty ai") >= 0 ||
		indexFoldASCIIBytes(b, "adty-ai") >= 0
}

func (p adtyDocsRenderProfile) replaceText(input string, escapeNameForHTML bool) string {
	if input == "" || (!p.IsSubsite && !p.needsRewrite()) {
		return input
	}
	if !adtyDocsMaybeContainsBrandString(input) {
		return input
	}
	targetName := p.Name
	if targetName == "" {
		if p.IsSubsite {
			targetName = "API Docs"
		} else {
			targetName = adtyDocsDefaultName
		}
	}
	targetSiteURL := p.SiteURL
	if targetSiteURL == "" {
		targetSiteURL = adtyDocsDefaultSiteURL
		if p.IsSubsite {
			targetSiteURL = "https://YOUR_SITE_DOMAIN"
		}
	}
	targetAPIBase := p.APIBase
	if targetAPIBase == "" {
		if p.IsSubsite {
			targetAPIBase = adtyDocsSubsiteAPIHolder
		} else {
			targetAPIBase = adtyDocsDefaultAPIBase
		}
	}
	targetSiteHost := p.SiteHost
	if targetSiteHost == "" {
		if p.IsSubsite {
			targetSiteHost = "YOUR_SITE_DOMAIN"
		} else {
			targetSiteHost = adtyDocsDefaultSiteHost
		}
	}
	targetAPIHost := p.APIHost
	if targetAPIHost == "" {
		if p.IsSubsite {
			targetAPIHost = adtyDocsSubsiteHostHold
		} else {
			targetAPIHost = adtyDocsDefaultAPIHost
		}
	}
	apiHostSlug := adtyDocsSlugify(targetAPIHost, "api-domain")
	siteHostSlug := adtyDocsSlugify(targetSiteHost, "site-domain")
	// Always derive anchor slug from the raw name so HTML IDs match JS/search hashes.
	nameSlug := adtyDocsSlugify(targetName, "platform")
	displayName := targetName
	if escapeNameForHTML {
		displayName = html.EscapeString(targetName)
	}

	return adtyDocsBrandTokenRe.ReplaceAllStringFunc(input, func(match string) string {
		switch strings.ToLower(match) {
		case "https://api.adtyai.com", "http://api.adtyai.com":
			return targetAPIBase
		case "https://www.adtyai.com", "http://www.adtyai.com", "https://adtyai.com", "http://adtyai.com":
			return targetSiteURL
		case adtyDocsDefaultAPIHost:
			return targetAPIHost
		case adtyDocsDefaultSiteHost, adtyDocsDefaultRootHost:
			return targetSiteHost
		case "api-adtyai-com":
			if !p.IsSubsite && strings.EqualFold(targetAPIHost, adtyDocsDefaultAPIHost) {
				return match
			}
			return apiHostSlug
		case "www-adtyai-com", "adtyai-com":
			if !p.IsSubsite && strings.EqualFold(targetSiteHost, adtyDocsDefaultSiteHost) {
				return match
			}
			return siteHostSlug
		case "adty-ai":
			if !p.IsSubsite && strings.EqualFold(targetName, adtyDocsDefaultName) {
				return match
			}
			return nameSlug
		case "adty ai":
			return displayName
		default:
			return match
		}
	})
}

func (p adtyDocsRenderProfile) replacePlainText(input string) string {
	return p.replaceText(input, false)
}

func (p adtyDocsRenderProfile) replaceHTMLText(input string) string {
	return p.replaceText(input, true)
}

type adtyDocsCachedEntry struct {
	body []byte
	etag string
}

type adtyDocsCacheItem struct {
	key   string
	entry adtyDocsCachedEntry
}

type adtyDocsTransformCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	totalBytes int
	order      *list.List
	entries    map[string]*list.Element
	sf         singleflight.Group
}

func newAdtyDocsTransformCache(maxEntries, maxBytes int) *adtyDocsTransformCache {
	return &adtyDocsTransformCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		order:      list.New(),
		entries:    make(map[string]*list.Element),
	}
}

func (c *adtyDocsTransformCache) get(key string) (adtyDocsCachedEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return adtyDocsCachedEntry{}, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(*adtyDocsCacheItem).entry, true
}

func (c *adtyDocsTransformCache) put(key string, entry adtyDocsCachedEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.maxEntries <= 0 {
		return
	}
	entrySize := len(entry.body)
	if c.maxBytes > 0 && entrySize > c.maxBytes {
		if elem, ok := c.entries[key]; ok {
			old := elem.Value.(*adtyDocsCacheItem)
			c.totalBytes -= len(old.entry.body)
			c.order.Remove(elem)
			delete(c.entries, key)
		}
		return
	}
	if elem, ok := c.entries[key]; ok {
		item := elem.Value.(*adtyDocsCacheItem)
		c.totalBytes += entrySize - len(item.entry.body)
		item.entry = entry
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(&adtyDocsCacheItem{key: key, entry: entry})
		c.entries[key] = elem
		c.totalBytes += entrySize
	}
	for c.order.Len() > c.maxEntries || (c.maxBytes > 0 && c.totalBytes > c.maxBytes && c.order.Len() > 1) {
		back := c.order.Back()
		if back == nil {
			break
		}
		old := back.Value.(*adtyDocsCacheItem)
		c.totalBytes -= len(old.entry.body)
		c.order.Remove(back)
		delete(c.entries, old.key)
	}
}

func (c *adtyDocsTransformCache) getOrCompute(key string, compute func() ([]byte, error)) (adtyDocsCachedEntry, error) {
	if entry, ok := c.get(key); ok {
		return entry, nil
	}
	val, err, _ := c.sf.Do(key, func() (any, error) {
		if entry, ok := c.get(key); ok {
			return entry, nil
		}
		body, err := compute()
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(body)
		entry := adtyDocsCachedEntry{
			body: body,
			etag: `"` + hex.EncodeToString(sum[:16]) + `"`,
		}
		c.put(key, entry)
		return entry, nil
	})
	if err != nil {
		return adtyDocsCachedEntry{}, err
	}
	return val.(adtyDocsCachedEntry), nil
}

var adtyDocsCache = newAdtyDocsTransformCache(adtyDocsMaxCacheEntries, adtyDocsMaxCacheBytes)

func getCachedAdtyDocsTransform(key string, compute func() ([]byte, error)) (adtyDocsCachedEntry, error) {
	return adtyDocsCache.getOrCompute(key, compute)
}

func readAdtyDocsFileBounded(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, adtyDocsMaxReadBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > adtyDocsMaxReadBytes {
		return nil, fmt.Errorf("adty docs asset exceeds %d bytes limit", adtyDocsMaxReadBytes)
	}
	return data, nil
}

func isSelfDocsRedirect(rawTarget, requestHost string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawTarget))
	if err != nil || parsed.Host == "" {
		return true
	}
	targetHost, ok := service.AdtyCanonicalURLHost(parsed.Host)
	if !ok {
		return true
	}
	if targetHost != service.AdtyNormalizeHost(requestHost) {
		return false
	}
	return parsed.Path == "/docs" || strings.HasPrefix(parsed.Path, "/docs/")
}

func appendRawQuery(target, rawQuery string) string {
	if rawQuery == "" {
		return target
	}
	return target + "?" + rawQuery
}

func isMainSiteOnlyDocPath(relClean string) bool {
	trimmed := strings.Trim(strings.ToLower(relClean), "/")
	trimmed = strings.TrimSuffix(trimmed, "/index.html")
	trimmed = strings.TrimSuffix(trimmed, ".html")
	trimmed = strings.TrimSuffix(trimmed, "/")
	for _, prefix := range []string{"guides/partner", "zh-cn/guides/partner"} {
		if trimmed == prefix ||
			strings.HasPrefix(trimmed, prefix+"/") ||
			strings.HasPrefix(trimmed, prefix+".") {
			return true
		}
	}
	return false
}

func isMainSiteOnlyAssetPath(relClean string) bool {
	lower := strings.TrimPrefix(strings.ToLower(relClean), "/")
	if !strings.HasPrefix(lower, "assets/") {
		return false
	}
	base := pathpkg.Base(lower)
	return strings.Contains(base, "guides_partner")
}

func isLocalSearchIndexAsset(relClean string) bool {
	lower := strings.TrimPrefix(strings.ToLower(relClean), "/")
	if !strings.HasPrefix(lower, "assets/") || !strings.HasSuffix(lower, ".js") {
		return false
	}
	return strings.Contains(pathpkg.Base(lower), "@localsearchindex")
}

func isMarkdownPageChunkAsset(relClean string) bool {
	lower := strings.TrimPrefix(strings.ToLower(relClean), "/")
	if !strings.HasPrefix(lower, "assets/") || !strings.HasSuffix(lower, ".js") {
		return false
	}
	return strings.Contains(pathpkg.Base(lower), ".md.")
}

func isAdtyDocsLocalHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return addr.IsLoopback()
	}
	return false
}

func adtyDocsRequestOrigin(c *gin.Context) string {
	host := service.AdtyNormalizeHost(c.Request.Host)
	if host == "" || strings.ContainsAny(host, "/\\@?# \t\r\n") {
		return ""
	}
	// Never trust arbitrary client-forged X-Forwarded-Proto headers.
	// Public hosts always canonicalize to https so forged headers cannot
	// downgrade or poison white-label caches; local loopback hosts honor
	// TLS or TRUSTED_PROXIES-validated X-Forwarded-Proto and fall back to http.
	scheme := "https"
	if isAdtyDocsLocalHost(host) {
		if reqScheme, ok := common.RequestScheme(c.Request); ok && (reqScheme == "http" || reqScheme == "https") {
			scheme = reqScheme
		} else if c.Request.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

func adtyDocsHostFromOrigin(origin string) string {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" || trimmed == adtyDocsSubsiteAPIHolder {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return strings.ToLower(parsed.Host)
}

func buildAdtyDocsRenderProfile(c *gin.Context, site *model.AdtySite) adtyDocsRenderProfile {
	if site != nil {
		brand := service.AdtyBrandFor(site)
		name := strings.TrimSpace(brand.Name)
		if name == "" || strings.EqualFold(name, adtyDocsDefaultName) {
			if sub := strings.TrimSpace(site.Subdomain); sub != "" {
				name = sub
			} else {
				name = "API Docs"
			}
		}
		siteURL := adtyDocsRequestOrigin(c)
		if siteURL == "" {
			siteURL = strings.TrimRight(strings.TrimSpace(brand.BaseURL), "/")
		}
		siteHost := adtyDocsHostFromOrigin(siteURL)
		if siteHost == "" {
			siteHost = "YOUR_SITE_DOMAIN"
		}
		apiBase := strings.TrimRight(strings.TrimSpace(service.AdtySiteAPIBaseURL(site)), "/")
		apiHost := adtyDocsHostFromOrigin(apiBase)
		if apiBase == "" {
			apiBase = adtyDocsSubsiteAPIHolder
			apiHost = adtyDocsSubsiteHostHold
		}
		return adtyDocsRenderProfile{
			IsSubsite:  true,
			IsMainSite: false,
			Name:       name,
			SiteURL:    siteURL,
			SiteHost:   siteHost,
			APIBase:    apiBase,
			APIHost:    apiHost,
			Logo:       strings.TrimSpace(brand.LogoURL),
			Favicon:    strings.TrimSpace(brand.FaviconURL),
		}
	}

	name := strings.TrimSpace(common.GetSystemName())
	if name == "" {
		name = adtyDocsDefaultName
	}
	siteURL := strings.TrimRight(strings.TrimSpace(service.AdtySiteBaseURL(nil)), "/")
	if siteURL == "" || strings.HasPrefix(strings.ToLower(siteURL), "http://localhost") || strings.HasPrefix(strings.ToLower(siteURL), "http://127.0.0.1") {
		siteURL = adtyDocsDefaultSiteURL
	}
	apiBase := strings.TrimRight(strings.TrimSpace(service.AdtySiteAPIBaseURL(nil)), "/")
	if apiBase == "" {
		apiBase = adtyDocsDefaultAPIBase
	}
	return adtyDocsRenderProfile{
		IsSubsite:  false,
		IsMainSite: true,
		Name:       name,
		SiteURL:    siteURL,
		SiteHost:   adtyDocsHostFromOrigin(siteURL),
		APIBase:    apiBase,
		APIHost:    adtyDocsHostFromOrigin(apiBase),
	}
}

func openRegularInRoot(root *os.Root, rel string) (*os.File, os.FileInfo, bool) {
	if rel == "" {
		return nil, nil, false
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, false
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		_ = f.Close()
		return nil, nil, false
	}
	return f, info, true
}

func marshalSafeInlineScriptJSON(v any) ([]byte, error) {
	raw, err := common.Marshal(v)
	if err != nil {
		return nil, err
	}
	s := string(raw)
	s = strings.ReplaceAll(s, "</", `<\/`)
	s = strings.ReplaceAll(s, "\u2028", `\u2028`)
	s = strings.ReplaceAll(s, "\u2029", `\u2029`)
	return []byte(s), nil
}

func isPartnerLinkString(link string) bool {
	lower := strings.ToLower(strings.TrimSpace(link))
	return strings.Contains(lower, "/guides/partner")
}

func filterPartnerItemsSlice(items []any) []any {
	out := make([]any, 0, len(items))
	for _, raw := range items {
		m, ok := raw.(map[string]any)
		if !ok {
			out = append(out, raw)
			continue
		}
		if link, ok := m["link"].(string); ok && isPartnerLinkString(link) {
			continue
		}
		if subItems, ok := m["items"].([]any); ok {
			filtered := filterPartnerItemsSlice(subItems)
			if len(filtered) == 0 {
				continue
			}
			m["items"] = filtered
		}
		out = append(out, m)
	}
	return out
}

func stripPartnerFromThemeConfig(tc map[string]any) {
	if nav, ok := tc["nav"].([]any); ok {
		tc["nav"] = filterPartnerItemsSlice(nav)
	}
	switch sb := tc["sidebar"].(type) {
	case []any:
		tc["sidebar"] = filterPartnerItemsSlice(sb)
	case map[string]any:
		for k, v := range sb {
			if list, ok := v.([]any); ok {
				sb[k] = filterPartnerItemsSlice(list)
			}
		}
	}
}

func replaceJSONStrings(val any, p adtyDocsRenderProfile) any {
	switch v := val.(type) {
	case string:
		return p.replacePlainText(v)
	case []any:
		for i, item := range v {
			v[i] = replaceJSONStrings(item, p)
		}
		return v
	case map[string]any:
		for k, item := range v {
			v[k] = replaceJSONStrings(item, p)
		}
		return v
	default:
		return val
	}
}

func scanJSONDoubleQuotedLiteral(s string, start int) (int, bool) {
	if start >= len(s) || s[start] != '"' {
		return -1, false
	}
	escaped := false
	for i := start + 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			return i + 1, true
		}
	}
	return -1, false
}

func rewriteVPJSONParseScript(htmlStr, marker string, transform func(data map[string]any)) string {
	idx := strings.Index(htmlStr, marker)
	if idx < 0 {
		return htmlStr
	}
	litStart := idx + len(marker)
	litEnd, ok := scanJSONDoubleQuotedLiteral(htmlStr, litStart)
	if !ok {
		return htmlStr
	}
	var embedded string
	if err := common.Unmarshal([]byte(htmlStr[litStart:litEnd]), &embedded); err != nil {
		return htmlStr
	}
	var parsed map[string]any
	if err := common.Unmarshal([]byte(embedded), &parsed); err != nil {
		return htmlStr
	}
	transform(parsed)
	updatedInner, err := common.Marshal(parsed)
	if err != nil {
		return htmlStr
	}
	updatedLiteral, err := marshalSafeInlineScriptJSON(string(updatedInner))
	if err != nil {
		return htmlStr
	}
	return htmlStr[:litStart] + string(updatedLiteral) + htmlStr[litEnd:]
}

func isASCIIHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func lastIndexAnchorOpen(s string, minPos, end int) int {
	if end-minPos < 3 {
		return -1
	}
	for i := end - 3; i >= minPos; i-- {
		if s[i] == '<' && asciiLowerByte(s[i+1]) == 'a' && isASCIIHTMLSpace(s[i+2]) {
			return i
		}
	}
	return -1
}

func stripSSRPartnerLinks(htmlStr string) string {
	htmlStr = adtyDocsPartnerPreloadRe.ReplaceAllString(htmlStr, "")

	const needle = "/guides/partner"
	var out strings.Builder
	searchFrom := 0
	lastKeptEnd := 0

	for {
		pos := indexFoldASCII(htmlStr, needle, searchFrom)
		if pos < 0 {
			break
		}
		// Locate the enclosing <a ...> ... </a> around this href.
		anchorStart := lastIndexAnchorOpen(htmlStr, lastKeptEnd, pos)
		if anchorStart < 0 {
			searchFrom = pos + len(needle)
			continue
		}
		openTagRel := strings.IndexByte(htmlStr[anchorStart:], '>')
		if openTagRel < 0 || anchorStart+openTagRel < pos {
			searchFrom = pos + len(needle)
			continue
		}
		openTagEnd := anchorStart + openTagRel
		anchorClose := indexFoldASCII(htmlStr, "</a>", openTagEnd+1)
		if anchorClose < 0 {
			searchFrom = pos + len(needle)
			continue
		}

		removeStart := anchorStart
		removeEnd := anchorClose + len("</a>")

		// If this is a VitePress navbar fragment <!--[--><a ...VPNavBarMenuLink...>...</a><!--]-->, strip the wrapper too.
		if removeStart-lastKeptEnd >= len("<!--[-->") &&
			strings.HasSuffix(htmlStr[lastKeptEnd:removeStart], "<!--[-->") &&
			strings.HasPrefix(htmlStr[removeEnd:], "<!--]-->") {
			openTag := htmlStr[anchorStart:openTagEnd]
			if strings.Contains(openTag, "VPNavBarMenuLink") ||
				strings.Contains(openTag, "VPNavScreenMenuLink") {
				removeStart -= len("<!--[-->")
				removeEnd += len("<!--]-->")
			}
		}

		// If this is a VitePress sidebar item <div class="VPSidebarItem ...">...<a>...</a><!----></div><!----></div>, strip the full item.
		if sbRel := strings.LastIndex(htmlStr[lastKeptEnd:anchorStart], `<div class="VPSidebarItem`); sbRel >= 0 {
			sbStart := lastKeptEnd + sbRel
			if anchorStart-sbStart < 400 {
				between := htmlStr[sbStart:anchorStart]
				if indexFoldASCII(between, "</a>", 0) < 0 && !strings.Contains(between, `</div><div class="VPSidebarItem`) {
					const tailSuffix = "<!----></div><!----></div>"
					if strings.HasPrefix(htmlStr[removeEnd:], tailSuffix) {
						removeStart = sbStart
						removeEnd += len(tailSuffix)
					}
				}
			}
		}

		if out.Cap() == 0 {
			out.Grow(len(htmlStr))
		}
		out.WriteString(htmlStr[lastKeptEnd:removeStart])
		lastKeptEnd = removeEnd
		searchFrom = removeEnd
	}

	if lastKeptEnd == 0 {
		return htmlStr
	}
	out.WriteString(htmlStr[lastKeptEnd:])
	return out.String()
}

func addSubsiteClassToHTMLTag(htmlStr string) string {
	return adtyDocsHTMLTagRe.ReplaceAllStringFunc(htmlStr, func(tag string) string {
		if strings.Contains(tag, "adty-is-subsite") {
			return tag
		}
		if adtyDocsClassAttrRe.MatchString(tag) {
			return adtyDocsClassAttrRe.ReplaceAllString(tag, `class="$1 adty-is-subsite"`)
		}
		return tag[:len(tag)-1] + ` class="adty-is-subsite">`
	})
}

func findNextScriptTagOpen(s string, from int) int {
	const needle = "<script"
	pos := from
	for {
		idx := indexFoldASCII(s, needle, pos)
		if idx < 0 {
			return -1
		}
		after := idx + len(needle)
		if after >= len(s) {
			return idx
		}
		ch := s[after]
		if ch == '>' || ch == '/' || isASCIIHTMLSpace(ch) {
			return idx
		}
		pos = after
	}
}

func transformAdtyDocsHTMLNonScript(seg string, p adtyDocsRenderProfile) string {
	if seg == "" {
		return ""
	}
	if p.IsSubsite {
		seg = stripSSRPartnerLinks(seg)
	}
	if p.IsSubsite || p.needsRewrite() {
		seg = p.replaceHTMLText(seg)
	}
	return seg
}

func transformAdtyDocsHTMLScriptBody(body string, p adtyDocsRenderProfile) string {
	if body == "" {
		return ""
	}
	handledVP := false
	if p.IsSubsite && strings.Contains(body, `window.__VP_HASH_MAP__=JSON.parse(`) {
		handledVP = true
		body = rewriteVPJSONParseScript(body, `window.__VP_HASH_MAP__=JSON.parse(`, func(data map[string]any) {
			for k := range data {
				if strings.Contains(strings.ToLower(k), "guides_partner") {
					delete(data, k)
				}
			}
		})
	}
	if (p.IsSubsite || p.needsRewrite()) && strings.Contains(body, `window.__VP_SITE_DATA__=JSON.parse(`) {
		handledVP = true
		body = rewriteVPJSONParseScript(body, `window.__VP_SITE_DATA__=JSON.parse(`, func(data map[string]any) {
			if p.IsSubsite {
				if tc, ok := data["themeConfig"].(map[string]any); ok {
					stripPartnerFromThemeConfig(tc)
				}
				if locales, ok := data["locales"].(map[string]any); ok {
					for _, locRaw := range locales {
						if locMap, ok := locRaw.(map[string]any); ok {
							if tc, ok := locMap["themeConfig"].(map[string]any); ok {
								stripPartnerFromThemeConfig(tc)
							}
						}
					}
				}
			}
			replaceJSONStrings(data, p)
		})
	}
	if !handledVP && (p.IsSubsite || p.needsRewrite()) && adtyDocsMaybeContainsBrandString(body) {
		body = string(transformAdtyDocsJSWithOptions([]byte(body), p, true))
	}
	return body
}

func transformAdtyDocsHTML(raw []byte, p adtyDocsRenderProfile) []byte {
	s := string(raw)

	if p.IsSubsite {
		s = addSubsiteClassToHTMLTag(s)
	}

	if p.IsSubsite || p.needsRewrite() {
		var out strings.Builder
		out.Grow(len(s) + 128)
		cursor := 0
		for cursor < len(s) {
			scriptStart := findNextScriptTagOpen(s, cursor)
			if scriptStart < 0 {
				out.WriteString(transformAdtyDocsHTMLNonScript(s[cursor:], p))
				break
			}
			out.WriteString(transformAdtyDocsHTMLNonScript(s[cursor:scriptStart], p))

			openEndRel := strings.IndexByte(s[scriptStart:], '>')
			if openEndRel < 0 {
				out.WriteString(s[scriptStart:])
				break
			}
			bodyStart := scriptStart + openEndRel + 1
			openTag := s[scriptStart:bodyStart]
			out.WriteString(p.replaceHTMLText(openTag))

			closeTagStart := indexFoldASCII(s, "</script>", bodyStart)
			if closeTagStart < 0 {
				out.WriteString(transformAdtyDocsHTMLScriptBody(s[bodyStart:], p))
				break
			}
			out.WriteString(transformAdtyDocsHTMLScriptBody(s[bodyStart:closeTagStart], p))
			closeTagEnd := closeTagStart + len("</script>")
			out.WriteString(s[closeTagStart:closeTagEnd])
			cursor = closeTagEnd
		}
		s = out.String()
	}

	if headClose := indexFoldASCII(s, "</head>", 0); headClose >= 0 {
		var headInject strings.Builder
		if p.IsSubsite {
			icon := strings.TrimSpace(p.Favicon)
			if icon == "" {
				icon = strings.TrimSpace(p.Logo)
			}
			if icon == "" {
				icon = "data:,"
			}
			escIcon := html.EscapeString(icon)
			headInject.WriteString(`<link rel="icon" href="` + escIcon + `" />`)
			if icon != "data:," {
				headInject.WriteString(`<link rel="apple-touch-icon" href="` + escIcon + `" />`)
			}
		}
		if snapshot, err := marshalSafeInlineScriptJSON(p); err == nil {
			headInject.WriteString(`<script>window.__ADTY_DOCS_SITE__=` + string(snapshot) + `;</script>`)
		}
		if headInject.Len() > 0 {
			s = s[:headClose] + headInject.String() + s[headClose:]
		}
	}

	return []byte(s)
}

func decodeJSStringLiteral(lit []byte) (string, error) {
	if len(lit) < 2 {
		return "", errors.New("short js string literal")
	}
	quote := lit[0]
	if (quote != '\'' && quote != '"' && quote != '`') || lit[len(lit)-1] != quote {
		return "", errors.New("invalid js string quotes")
	}
	return decodeJSStringBody(lit[1 : len(lit)-1])
}

func decodeJSStringBody(inner []byte) (string, error) {
	var b strings.Builder
	b.Grow(len(inner))
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if ch != '\\' {
			b.WriteByte(ch)
			continue
		}
		i++
		if i >= len(inner) {
			return "", errors.New("dangling escape")
		}
		switch inner[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'v':
			b.WriteByte('\v')
		case '0':
			b.WriteByte(0)
		case '\\', '\'', '"', '`', '$':
			b.WriteByte(inner[i])
		case 'x':
			if i+2 >= len(inner) {
				return "", errors.New("invalid hex escape")
			}
			v, err := strconv.ParseUint(string(inner[i+1:i+3]), 16, 8)
			if err != nil {
				return "", err
			}
			b.WriteRune(rune(v))
			i += 2
		case 'u':
			if i+1 < len(inner) && inner[i+1] == '{' {
				end := bytes.IndexByte(inner[i+2:], '}')
				if end < 0 {
					return "", errors.New("unterminated unicode codepoint escape")
				}
				v, err := strconv.ParseUint(string(inner[i+2:i+2+end]), 16, 32)
				if err != nil {
					return "", err
				}
				b.WriteRune(rune(v))
				i = i + 2 + end
			} else {
				if i+4 >= len(inner) {
					return "", errors.New("invalid unicode escape")
				}
				v1, err := strconv.ParseUint(string(inner[i+1:i+5]), 16, 16)
				if err != nil {
					return "", err
				}
				r1 := rune(v1)
				i += 4
				if utf16.IsSurrogate(r1) && i+6 < len(inner) && inner[i+1] == '\\' && inner[i+2] == 'u' {
					if v2, err2 := strconv.ParseUint(string(inner[i+3:i+7]), 16, 16); err2 == nil {
						r2 := rune(v2)
						decoded := utf16.DecodeRune(r1, r2)
						if decoded != unicode.ReplacementChar {
							b.WriteRune(decoded)
							i += 6
							continue
						}
					}
				}
				b.WriteRune(r1)
			}
		case '\n':
			// Line continuation.
		case '\r':
			if i+1 < len(inner) && inner[i+1] == '\n' {
				i++
			}
		default:
			b.WriteByte(inner[i])
		}
	}
	return b.String(), nil
}

func encodeJSStringContent(value string, quote byte, escapeCloseTag bool) string {
	var b strings.Builder
	b.Grow(len(value) + 8)
	for i := 0; i < len(value); {
		r, size := utf8.DecodeRuneInString(value[i:])
		i += size
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			if r == rune(quote) {
				b.WriteByte('\\')
				b.WriteRune(r)
			} else if escapeCloseTag && r == '<' && i < len(value) && value[i] == '/' {
				b.WriteString(`<\/`)
				i++
			} else if quote == '`' && r == '$' && i < len(value) && value[i] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

type miniSearchSerialized struct {
	DocumentCount      int                       `json:"documentCount"`
	NextID             int                       `json:"nextId"`
	DocumentIDs        map[string]string         `json:"documentIds"`
	FieldIDs           map[string]int            `json:"fieldIds"`
	FieldLength        map[string][]int          `json:"fieldLength"`
	AverageFieldLength []float64                 `json:"averageFieldLength"`
	StoredFields       map[string]map[string]any `json:"storedFields"`
	DirtCount          int                       `json:"dirtCount"`
	Index              []common.RawMessage       `json:"index"`
	SerializationVer   int                       `json:"serializationVersion"`
}

func extractBrandSearchTokens(p adtyDocsRenderProfile) []string {
	seen := make(map[string]struct{})
	var out []string
	addTokens := func(raw string) {
		fields := strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		for _, tok := range fields {
			if tok == "" || strings.Contains(tok, "adty") {
				continue
			}
			if _, ok := seen[tok]; !ok {
				seen[tok] = struct{}{}
				out = append(out, tok)
			}
		}
	}
	addTokens(p.Name)
	addTokens(p.SiteHost)
	addTokens(p.APIHost)
	return out
}

func rewriteSearchTermTargets(term string, p adtyDocsRenderProfile, brandTokens []string) []string {
	lower := strings.ToLower(term)
	replaced := strings.ToLower(p.replacePlainText(term))
	if !strings.Contains(lower, "adty") && replaced == lower {
		return []string{term}
	}
	if !strings.Contains(replaced, "adty") && replaced != "" {
		return []string{replaced}
	}
	// MiniSearch splits "ADTY AI" / "adtyai.com" into tokens like "adty" and "adtyai".
	if lower == "adty" || lower == "adtyai" || strings.Contains(lower, "adtyai") {
		return brandTokens
	}
	return nil
}

func transformAdtyDocsSearchIndex(raw []byte, p adtyDocsRenderProfile) ([]byte, error) {
	eqIdx := bytes.IndexByte(raw, '=')
	expIdx := bytes.LastIndex(raw, []byte(";export"))
	if eqIdx < 0 || expIdx <= eqIdx {
		return nil, errors.New("unexpected local search index wrapper")
	}
	lit := bytes.TrimSpace(raw[eqIdx+1 : expIdx])
	jsonStr, err := decodeJSStringLiteral(lit)
	if err != nil {
		return nil, err
	}
	var doc miniSearchSerialized
	if err := common.Unmarshal([]byte(jsonStr), &doc); err != nil {
		return nil, err
	}

	removedDocs := make(map[string]struct{})
	if p.IsSubsite {
		for docID, route := range doc.DocumentIDs {
			if isPartnerLinkString(route) {
				removedDocs[docID] = struct{}{}
			}
		}
		for docID := range removedDocs {
			delete(doc.DocumentIDs, docID)
			delete(doc.StoredFields, docID)
			delete(doc.FieldLength, docID)
		}
		doc.DocumentCount = len(doc.DocumentIDs)
		if len(doc.AverageFieldLength) > 0 {
			sums := make([]float64, len(doc.AverageFieldLength))
			for _, lens := range doc.FieldLength {
				for idx := 0; idx < len(sums) && idx < len(lens); idx++ {
					sums[idx] += float64(lens[idx])
				}
			}
			for idx := range sums {
				if doc.DocumentCount > 0 {
					doc.AverageFieldLength[idx] = sums[idx] / float64(doc.DocumentCount)
				} else {
					doc.AverageFieldLength[idx] = 0
				}
			}
		}
	}

	for docID, route := range doc.DocumentIDs {
		doc.DocumentIDs[docID] = p.replacePlainText(route)
	}

	for docID, fields := range doc.StoredFields {
		if replaced, ok := replaceJSONStrings(fields, p).(map[string]any); ok {
			doc.StoredFields[docID] = replaced
		}
	}

	brandTokens := extractBrandSearchTokens(p)
	type mergedTermEntry struct {
		term   string
		fields map[string]map[string]int
	}
	mergedOrder := make([]*mergedTermEntry, 0, len(doc.Index))
	mergedByTerm := make(map[string]*mergedTermEntry, len(doc.Index))

	addPosting := func(targetTerm string, fieldDocs map[string]map[string]int) {
		entry, ok := mergedByTerm[targetTerm]
		if !ok {
			entry = &mergedTermEntry{
				term:   targetTerm,
				fields: make(map[string]map[string]int, len(fieldDocs)),
			}
			mergedByTerm[targetTerm] = entry
			mergedOrder = append(mergedOrder, entry)
		}
		for fieldID, docsMap := range fieldDocs {
			destDocs, ok := entry.fields[fieldID]
			if !ok {
				destDocs = make(map[string]int, len(docsMap))
				entry.fields[fieldID] = destDocs
			}
			for docID, count := range docsMap {
				destDocs[docID] += count
			}
		}
	}

	for _, entryRaw := range doc.Index {
		var pair [2]common.RawMessage
		if err := common.Unmarshal(entryRaw, &pair); err != nil {
			continue
		}
		var term string
		if err := common.Unmarshal(pair[0], &term); err != nil {
			continue
		}
		var fieldDocs map[string]map[string]int
		if err := common.Unmarshal(pair[1], &fieldDocs); err != nil {
			continue
		}
		if len(removedDocs) > 0 {
			for fieldID, docsMap := range fieldDocs {
				for docID := range removedDocs {
					delete(docsMap, docID)
				}
				if len(docsMap) == 0 {
					delete(fieldDocs, fieldID)
				}
			}
			if len(fieldDocs) == 0 {
				continue
			}
		}
		targets := rewriteSearchTermTargets(term, p, brandTokens)
		for _, targetTerm := range targets {
			addPosting(targetTerm, fieldDocs)
		}
	}

	newIndex := make([]common.RawMessage, 0, len(mergedOrder))
	for _, entry := range mergedOrder {
		encoded, err := common.Marshal([2]any{entry.term, entry.fields})
		if err != nil {
			continue
		}
		newIndex = append(newIndex, encoded)
	}
	doc.Index = newIndex

	outJSON, err := common.Marshal(doc)
	if err != nil {
		return nil, err
	}
	jsStrLiteral, err := marshalSafeInlineScriptJSON(string(outJSON))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(len(jsStrLiteral) + 32)
	out.WriteString("const e=")
	out.Write(jsStrLiteral)
	out.WriteString(";export{e as default};")
	return out.Bytes(), nil
}

func isJSIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$' || b >= 0x80
}

func isJSIdentPart(b byte) bool {
	return isJSIdentStart(b) || (b >= '0' && b <= '9')
}

func isJSRegexPrefixKeyword(word string) bool {
	switch word {
	case "return", "case", "throw", "in", "of", "typeof", "void", "delete", "new", "else", "do", "yield", "await", "instanceof":
		return true
	default:
		return false
	}
}

func writeTransformedJSStringSegment(out *bytes.Buffer, seg []byte, quote byte, p adtyDocsRenderProfile, escapeCloseTag bool) {
	if !adtyDocsMaybeContainsBrandBytes(seg) {
		out.Write(seg)
		return
	}
	decoded, err := decodeJSStringBody(seg)
	if err != nil {
		out.Write(seg)
		return
	}
	var replaced string
	if strings.Contains(decoded, "<") && strings.Contains(decoded, ">") {
		replaced = p.replaceHTMLText(decoded)
	} else {
		replaced = p.replacePlainText(decoded)
	}
	out.WriteString(encodeJSStringContent(replaced, quote, escapeCloseTag))
}

func scanAndTransformJSTemplate(raw []byte, start int, out *bytes.Buffer, p adtyDocsRenderProfile, escapeCloseTag bool, depth int) int {
	n := len(raw)
	out.WriteByte('`')
	i := start + 1
	segStart := i
	for i < n {
		c := raw[i]
		if c == '\\' {
			i++
			if i < n {
				i++
			}
			continue
		}
		if c == '`' {
			writeTransformedJSStringSegment(out, raw[segStart:i], '`', p, escapeCloseTag)
			out.WriteByte('`')
			return i + 1
		}
		if c == '$' && i+1 < n && raw[i+1] == '{' {
			writeTransformedJSStringSegment(out, raw[segStart:i], '`', p, escapeCloseTag)
			out.WriteString("${")
			i += 2
			if depth < adtyDocsMaxJSTemplateDepth {
				i = scanAndTransformJSCode(raw, i, out, p, escapeCloseTag, true, depth+1)
			} else {
				// Depth guard: balance braces without transforming deeper nested templates.
				braceDepth := 1
				exprStart := i
				for i < n && braceDepth > 0 {
					if raw[i] == '{' {
						braceDepth++
					} else if raw[i] == '}' {
						braceDepth--
					}
					i++
				}
				out.Write(raw[exprStart:i])
			}
			segStart = i
			continue
		}
		i++
	}
	out.Write(raw[segStart:])
	return n
}

func scanAndTransformJSCode(raw []byte, start int, out *bytes.Buffer, p adtyDocsRenderProfile, escapeCloseTag bool, stopOnClosingBrace bool, depth int) int {
	n := len(raw)
	braceDepth := 0
	if stopOnClosingBrace {
		braceDepth = 1
	}
	canStartRegex := true

	for i := start; i < n; {
		ch := raw[i]

		// Line comment: // ...
		if ch == '/' && i+1 < n && raw[i+1] == '/' {
			cStart := i
			i += 2
			for i < n && raw[i] != '\n' && raw[i] != '\r' {
				i++
			}
			out.Write(raw[cStart:i])
			continue
		}

		// Block comment: /* ... */
		if ch == '/' && i+1 < n && raw[i+1] == '*' {
			cStart := i
			i += 2
			for i < n {
				if raw[i] == '*' && i+1 < n && raw[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			out.Write(raw[cStart:i])
			continue
		}

		// Regex literal: /pattern/flags
		if ch == '/' && canStartRegex {
			rStart := i
			i++
			inClass := false
			closed := false
			for i < n {
				c := raw[i]
				if c == '\\' {
					i++
					if i < n && raw[i] != '\n' && raw[i] != '\r' {
						i++
					}
					continue
				}
				if c == '\n' || c == '\r' {
					break
				}
				if c == '[' {
					inClass = true
					i++
					continue
				}
				if c == ']' {
					inClass = false
					i++
					continue
				}
				if c == '/' && !inClass {
					i++
					for i < n && isJSIdentPart(raw[i]) {
						i++
					}
					closed = true
					break
				}
				i++
			}
			out.Write(raw[rStart:i])
			if closed {
				canStartRegex = false
			}
			continue
		}

		// Single-quoted or double-quoted string literal.
		if ch == '\'' || ch == '"' {
			qStart := i
			quote := ch
			i++
			escaped := false
			closed := false
			for i < n {
				c := raw[i]
				if escaped {
					escaped = false
					if c == '\r' && i+1 < n && raw[i+1] == '\n' {
						i += 2
						continue
					}
					i++
					continue
				}
				if c == '\\' {
					escaped = true
					i++
					continue
				}
				if c == '\n' || c == '\r' {
					break
				}
				if c == quote {
					i++
					closed = true
					break
				}
				i++
			}
			lit := raw[qStart:i]
			if closed && adtyDocsMaybeContainsBrandBytes(lit) {
				out.WriteByte(quote)
				writeTransformedJSStringSegment(out, lit[1:len(lit)-1], quote, p, escapeCloseTag)
				out.WriteByte(quote)
			} else {
				out.Write(lit)
			}
			canStartRegex = false
			continue
		}

		// Template literal with nested ${...} support.
		if ch == '`' {
			i = scanAndTransformJSTemplate(raw, i, out, p, escapeCloseTag, depth)
			canStartRegex = false
			continue
		}

		// Whitespace preserves regex prefix eligibility.
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' || ch == '\v' {
			out.WriteByte(ch)
			i++
			continue
		}

		// Identifier or keyword.
		if isJSIdentStart(ch) {
			wStart := i
			i++
			for i < n && isJSIdentPart(raw[i]) {
				i++
			}
			word := raw[wStart:i]
			out.Write(word)
			canStartRegex = isJSRegexPrefixKeyword(string(word))
			continue
		}

		// Numeric literal.
		if ch >= '0' && ch <= '9' {
			nStart := i
			i++
			for i < n && (isJSIdentPart(raw[i]) || raw[i] == '.') {
				i++
			}
			out.Write(raw[nStart:i])
			canStartRegex = false
			continue
		}

		out.WriteByte(ch)
		i++

		if stopOnClosingBrace {
			if ch == '{' {
				braceDepth++
				canStartRegex = true
				continue
			}
			if ch == '}' {
				braceDepth--
				if braceDepth == 0 {
					return i
				}
				canStartRegex = true
				continue
			}
		}

		switch ch {
		case ')', ']':
			canStartRegex = false
		default:
			canStartRegex = true
		}
	}
	return n
}

func transformAdtyDocsJSWithOptions(raw []byte, p adtyDocsRenderProfile, escapeCloseTag bool) []byte {
	if !p.IsSubsite && !p.needsRewrite() {
		return raw
	}
	if !adtyDocsMaybeContainsBrandBytes(raw) {
		return raw
	}
	var out bytes.Buffer
	out.Grow(len(raw))
	scanAndTransformJSCode(raw, 0, &out, p, escapeCloseTag, false, 0)
	return out.Bytes()
}

func transformAdtyDocsPageJS(raw []byte, p adtyDocsRenderProfile) []byte {
	return transformAdtyDocsJSWithOptions(raw, p, false)
}

func transformAdtyDocsHashmapJSON(raw []byte) []byte {
	var data map[string]any
	if err := common.Unmarshal(raw, &data); err != nil {
		return raw
	}
	for k := range data {
		if strings.Contains(strings.ToLower(k), "guides_partner") {
			delete(data, k)
		}
	}
	out, err := common.Marshal(data)
	if err != nil {
		return raw
	}
	return out
}

func serveTransformedBytes(c *gin.Context, serveName string, modTime os.FileInfo, entry adtyDocsCachedEntry, contentType string) {
	if contentType != "" {
		c.Header("Content-Type", contentType)
	}
	c.Header("ETag", entry.etag)
	if common.ETagMatches(c.GetHeader("If-None-Match"), entry.etag) {
		c.AbortWithStatus(http.StatusNotModified)
		return
	}
	http.ServeContent(c.Writer, c.Request, serveName, modTime.ModTime(), bytes.NewReader(entry.body))
	c.Abort()
}

func serveAdtyDocsTransformError(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatus(http.StatusInternalServerError)
}

func serveAdtyDocsNotFound(c *gin.Context, root *os.Root, dir string, profile adtyDocsRenderProfile) {
	c.Header("Vary", "Host")
	c.Header("Cache-Control", "no-cache")
	if nf, info, found404 := openRegularInRoot(root, "404.html"); found404 {
		defer func() { _ = nf.Close() }()
		c.Header("Content-Type", "text/html; charset=utf-8")
		if profile.IsSubsite || profile.needsRewrite() {
			cacheKey := fmt.Sprintf("404|%s|%d|%d|%s", dir, info.ModTime().UnixNano(), info.Size(), profile.cacheKey())
			entry, err := getCachedAdtyDocsTransform(cacheKey, func() ([]byte, error) {
				raw, readErr := readAdtyDocsFileBounded(nf)
				if readErr != nil {
					return nil, readErr
				}
				return transformAdtyDocsHTML(raw, profile), nil
			})
			c.Status(http.StatusNotFound)
			if c.Request.Method != http.MethodHead {
				if err != nil {
					_, _ = c.Writer.Write([]byte("<html><head><title>404</title></head><body>Not Found</body></html>"))
				} else {
					_, _ = c.Writer.Write(entry.body)
				}
			}
			c.Abort()
			return
		}
		c.Status(http.StatusNotFound)
		if c.Request.Method != http.MethodHead {
			_, _ = io.Copy(c.Writer, nf)
		}
		c.Abort()
		return
	}
	c.AbortWithStatus(http.StatusNotFound)
}

// AdtyStaticDocs serves externally built same-domain white-label static docs
// (e.g. VitePress with base="/docs/") mounted under ADTY_DOCS_DIR, and honors
// per-subsite external docs_url overrides on /docs and /docs/.
// For subsites, partner pages, partner JS chunks, search index partner entries,
// and main-site brand/domain references are strictly stripped/rewritten server-side.
func AdtyStaticDocs() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if reqPath != "/docs" && !strings.HasPrefix(reqPath, "/docs/") {
			return
		}
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			if _, ok := service.AdtyStaticDocsRootDir(); ok {
				c.Header("Vary", "Host")
				c.AbortWithStatus(http.StatusMethodNotAllowed)
			}
			return
		}

		site := service.AdtySiteForRequest(c)
		if site != nil && (reqPath == "/docs" || reqPath == "/docs/" || reqPath == "/docs/zh-cn" || reqPath == "/docs/zh-cn/") {
			if customDocs := service.AdtyBrandFor(site).DocsURL; customDocs != "" && !isSelfDocsRedirect(customDocs, c.Request.Host) {
				c.Header("Vary", "Host")
				c.Header("Cache-Control", "private, no-store")
				c.Redirect(http.StatusFound, customDocs)
				c.Abort()
				return
			}
		}

		dir, ok := service.AdtyStaticDocsRootDir()
		if !ok {
			return
		}

		c.Header("Vary", "Host")

		if reqPath == "/docs" {
			c.Header("Cache-Control", "public, max-age=0, must-revalidate")
			c.Redirect(http.StatusMovedPermanently, appendRawQuery("/docs/", c.Request.URL.RawQuery))
			c.Abort()
			return
		}
		if reqPath == "/docs/zh-cn" {
			c.Header("Cache-Control", "public, max-age=0, must-revalidate")
			c.Redirect(http.StatusMovedPermanently, appendRawQuery("/docs/zh-cn/", c.Request.URL.RawQuery))
			c.Abort()
			return
		}

		rawRel := strings.TrimPrefix(reqPath, "/docs/")
		if strings.ContainsAny(rawRel, "\\\x00") {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		for seg := range strings.SplitSeq(rawRel, "/") {
			if seg == ".." {
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
		}

		root, err := os.OpenRoot(dir)
		if err != nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		defer func() { _ = root.Close() }()

		noindex := false
		if site == nil {
			noindex = !service.AdtyIsMainSiteHost(c.Request.Host)
		} else {
			noindex = !site.SeoIndex || service.AdtyIsApiOnlyHost(c.Request.Host)
		}
		if noindex {
			c.Header("X-Robots-Tag", "noindex")
		} else {
			c.Header("X-Robots-Tag", "index, follow")
		}

		profile := buildAdtyDocsRenderProfile(c, site)
		relClean := strings.TrimPrefix(pathpkg.Clean("/"+rawRel), "/")

		if site != nil {
			if isMainSiteOnlyAssetPath(relClean) {
				c.Header("Cache-Control", "no-cache")
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
			if isMainSiteOnlyDocPath(relClean) {
				serveAdtyDocsNotFound(c, root, dir, profile)
				return
			}
		}

		var (
			file      *os.File
			info      os.FileInfo
			serveName string
			targetRel string
		)
		if rawRel == "" || strings.HasSuffix(reqPath, "/") {
			target := "index.html"
			if relClean != "" {
				target = pathpkg.Join(relClean, "index.html")
			}
			file, info, _ = openRegularInRoot(root, target)
			serveName = "index.html"
			targetRel = target
		} else {
			if f, fi, found := openRegularInRoot(root, relClean); found {
				file, info, serveName, targetRel = f, fi, pathpkg.Base(relClean), relClean
			} else if df, di, foundDirIndex := openRegularInRoot(root, pathpkg.Join(relClean, "index.html")); foundDirIndex {
				_ = df.Close()
				_ = di
				c.Header("Cache-Control", "public, max-age=0, must-revalidate")
				c.Redirect(http.StatusMovedPermanently, appendRawQuery("/docs/"+relClean+"/", c.Request.URL.RawQuery))
				c.Abort()
				return
			} else if hf, hi, foundClean := openRegularInRoot(root, relClean+".html"); foundClean {
				file, info, serveName, targetRel = hf, hi, pathpkg.Base(relClean+".html"), relClean+".html"
			}
		}

		if file != nil {
			defer func() { _ = file.Close() }()

			lowerTarget := strings.ToLower(targetRel)
			isHTML := strings.HasSuffix(lowerTarget, ".html")
			isSearchIndex := isLocalSearchIndexAsset(targetRel)
			isPageChunk := isMarkdownPageChunkAsset(targetRel)
			isHashmap := lowerTarget == "hashmap.json"

			if isSearchIndex && (profile.IsSubsite || profile.needsRewrite()) {
				c.Header("Cache-Control", "private, max-age=300, must-revalidate")
				cacheKey := fmt.Sprintf("idx|%s|%s|%d|%d|%s", dir, targetRel, info.ModTime().UnixNano(), info.Size(), profile.cacheKey())
				entry, tfErr := getCachedAdtyDocsTransform(cacheKey, func() ([]byte, error) {
					raw, readErr := readAdtyDocsFileBounded(file)
					if readErr != nil {
						return nil, readErr
					}
					out, idxErr := transformAdtyDocsSearchIndex(raw, profile)
					if idxErr != nil {
						return nil, idxErr
					}
					return out, nil
				})
				if tfErr != nil {
					serveAdtyDocsTransformError(c)
					return
				}
				serveTransformedBytes(c, serveName, info, entry, "text/javascript; charset=utf-8")
				return
			}

			if isPageChunk && (profile.IsSubsite || profile.needsRewrite()) {
				c.Header("Cache-Control", "private, max-age=300, must-revalidate")
				cacheKey := fmt.Sprintf("chunk|%s|%s|%d|%d|%s", dir, targetRel, info.ModTime().UnixNano(), info.Size(), profile.cacheKey())
				entry, tfErr := getCachedAdtyDocsTransform(cacheKey, func() ([]byte, error) {
					raw, readErr := readAdtyDocsFileBounded(file)
					if readErr != nil {
						return nil, readErr
					}
					return transformAdtyDocsPageJS(raw, profile), nil
				})
				if tfErr != nil {
					serveAdtyDocsTransformError(c)
					return
				}
				serveTransformedBytes(c, serveName, info, entry, "text/javascript; charset=utf-8")
				return
			}

			if isHashmap && profile.IsSubsite {
				c.Header("Cache-Control", "private, max-age=300, must-revalidate")
				cacheKey := fmt.Sprintf("hashmap|%s|%s|%d|%d|sub", dir, targetRel, info.ModTime().UnixNano(), info.Size())
				entry, tfErr := getCachedAdtyDocsTransform(cacheKey, func() ([]byte, error) {
					raw, readErr := readAdtyDocsFileBounded(file)
					if readErr != nil {
						return nil, readErr
					}
					return transformAdtyDocsHashmapJSON(raw), nil
				})
				if tfErr != nil {
					serveAdtyDocsTransformError(c)
					return
				}
				serveTransformedBytes(c, serveName, info, entry, "application/json; charset=utf-8")
				return
			}

			if isHTML {
				if profile.IsSubsite {
					c.Header("Cache-Control", "private, no-cache, must-revalidate")
				} else {
					c.Header("Cache-Control", "public, max-age=0, s-maxage=300, must-revalidate")
				}
				cacheKey := fmt.Sprintf("html|%s|%s|%d|%d|%s", dir, targetRel, info.ModTime().UnixNano(), info.Size(), profile.cacheKey())
				entry, tfErr := getCachedAdtyDocsTransform(cacheKey, func() ([]byte, error) {
					raw, readErr := readAdtyDocsFileBounded(file)
					if readErr != nil {
						return nil, readErr
					}
					return transformAdtyDocsHTML(raw, profile), nil
				})
				if tfErr != nil {
					serveAdtyDocsTransformError(c)
					return
				}
				serveTransformedBytes(c, serveName, info, entry, "text/html; charset=utf-8")
				return
			}

			if strings.HasPrefix(relClean, "assets/") {
				c.Header("Cache-Control", "public, max-age=2592000, immutable")
			} else {
				c.Header("Cache-Control", "public, max-age=0, s-maxage=300, must-revalidate")
			}
			http.ServeContent(c.Writer, c.Request, serveName, info.ModTime(), file)
			c.Abort()
			return
		}

		serveAdtyDocsNotFound(c, root, dir, profile)
	}
}
