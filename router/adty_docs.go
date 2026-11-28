package router

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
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
)

const (
	adtyDocsDefaultName      = "ADTY AI"
	adtyDocsDefaultSiteURL   = "https://www.adtyai.com"
	adtyDocsDefaultAPIBase   = "https://api.adtyai.com"
	adtyDocsDefaultSiteHost  = "www.adtyai.com"
	adtyDocsDefaultAPIHost   = "api.adtyai.com"
	adtyDocsDefaultRootHost  = "adtyai.com"
	adtyDocsSubsiteAPIHolder = "https://YOUR_API_DOMAIN"
	adtyDocsSubsiteHostHold  = "YOUR_API_DOMAIN"
	adtyDocsMaxCacheEntries  = 512
)

var (
	adtyDocsPartnerPreloadRe = regexp.MustCompile(`(?i)<link\b[^>]*guides_partner[^>]*>`)
	adtyDocsHTMLTagRe        = regexp.MustCompile(`(?i)<html\b([^>]*)>`)
	adtyDocsClassAttrRe      = regexp.MustCompile(`(?i)\bclass="([^"]*)"`)
	adtyDocsEmptySearchIndex = []byte(`const e='{"documentCount":0,"nextId":0,"documentIds":{},"fieldIds":{"title":0,"text":1,"titles":2},"fieldLength":{},"averageFieldLength":[0,0,0],"storedFields":{},"dirtCount":0,"index":[],"serializationVersion":2}';export{e as default};`)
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

func (p adtyDocsRenderProfile) replacePlainText(input string) string {
	if input == "" || (!p.IsSubsite && !p.needsRewrite()) {
		return input
	}
	lower := strings.ToLower(input)
	if !strings.Contains(lower, "adtyai") &&
		!strings.Contains(input, "ADTY AI") &&
		!strings.Contains(lower, "adty-ai") {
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
	nameSlug := adtyDocsSlugify(targetName, "platform")

	replacer := strings.NewReplacer(
		"https://api.adtyai.com", targetAPIBase,
		"http://api.adtyai.com", targetAPIBase,
		"https://www.adtyai.com", targetSiteURL,
		"http://www.adtyai.com", targetSiteURL,
		"https://adtyai.com", targetSiteURL,
		"http://adtyai.com", targetSiteURL,
		adtyDocsDefaultAPIHost, targetAPIHost,
		adtyDocsDefaultSiteHost, targetSiteHost,
		adtyDocsDefaultRootHost, targetSiteHost,
		"api-adtyai-com", apiHostSlug,
		"www-adtyai-com", siteHostSlug,
		"adtyai-com", siteHostSlug,
		"adty-ai", nameSlug,
		adtyDocsDefaultName, targetName,
	)
	return replacer.Replace(input)
}

func (p adtyDocsRenderProfile) replaceHTMLText(input string) string {
	if input == "" || (!p.IsSubsite && !p.needsRewrite()) {
		return input
	}
	escaped := p
	escaped.Name = html.EscapeString(p.Name)
	return escaped.replacePlainText(input)
}

type adtyDocsCachedEntry struct {
	body []byte
	etag string
}

var adtyDocsCache = struct {
	mu      sync.RWMutex
	entries map[string]adtyDocsCachedEntry
}{
	entries: make(map[string]adtyDocsCachedEntry),
}

func getCachedAdtyDocsTransform(key string, compute func() []byte) adtyDocsCachedEntry {
	adtyDocsCache.mu.RLock()
	if entry, ok := adtyDocsCache.entries[key]; ok {
		adtyDocsCache.mu.RUnlock()
		return entry
	}
	adtyDocsCache.mu.RUnlock()

	body := compute()
	sum := sha256.Sum256(body)
	entry := adtyDocsCachedEntry{
		body: body,
		etag: `"` + hex.EncodeToString(sum[:16]) + `"`,
	}

	adtyDocsCache.mu.Lock()
	if len(adtyDocsCache.entries) >= adtyDocsMaxCacheEntries {
		clear(adtyDocsCache.entries)
	}
	adtyDocsCache.entries[key] = entry
	adtyDocsCache.mu.Unlock()
	return entry
}

func isSelfDocsRedirect(rawTarget, requestHost string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawTarget))
	if err != nil || parsed.Host == "" {
		return true
	}
	if service.AdtyNormalizeHost(parsed.Host) != service.AdtyNormalizeHost(requestHost) {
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

func adtyDocsRequestOrigin(c *gin.Context) string {
	host := service.AdtyNormalizeHost(c.Request.Host)
	if host == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")))
	if idx := strings.IndexByte(scheme, ','); idx >= 0 {
		scheme = strings.TrimSpace(scheme[:idx])
	}
	if scheme != "http" && scheme != "https" {
		if c.Request.TLS != nil {
			scheme = "https"
		} else if c.Request.URL != nil && (c.Request.URL.Scheme == "http" || c.Request.URL.Scheme == "https") {
			scheme = c.Request.URL.Scheme
		} else {
			scheme = "https"
		}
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

func stripSSRPartnerLinks(htmlStr string) string {
	htmlStr = adtyDocsPartnerPreloadRe.ReplaceAllString(htmlStr, "")

	const needle = "/guides/partner"
	for {
		pos := strings.Index(strings.ToLower(htmlStr), needle)
		if pos < 0 {
			break
		}
		// Locate the enclosing <a ...> ... </a> around this href.
		anchorStart := strings.LastIndex(htmlStr[:pos], "<a ")
		if anchorStart < 0 {
			break
		}
		openTagEnd := strings.IndexByte(htmlStr[anchorStart:], '>')
		if openTagEnd < 0 || anchorStart+openTagEnd < pos {
			break
		}
		anchorCloseRel := strings.Index(htmlStr[pos:], "</a>")
		if anchorCloseRel < 0 {
			break
		}
		removeStart := anchorStart
		removeEnd := pos + anchorCloseRel + len("</a>")

		// If this is a VitePress navbar fragment <!--[--><a ...VPNavBarMenuLink...>...</a><!--]-->, strip the wrapper too.
		if strings.HasSuffix(htmlStr[:removeStart], "<!--[-->") && strings.HasPrefix(htmlStr[removeEnd:], "<!--]-->") {
			if strings.Contains(htmlStr[anchorStart:anchorStart+openTagEnd], "VPNavBarMenuLink") ||
				strings.Contains(htmlStr[anchorStart:anchorStart+openTagEnd], "VPNavScreenMenuLink") {
				removeStart -= len("<!--[-->")
				removeEnd += len("<!--]-->")
			}
		}

		// If this is a VitePress sidebar item <div class="VPSidebarItem ...">...<a>...</a><!----></div><!----></div>, strip the full item.
		if sbStart := strings.LastIndex(htmlStr[:anchorStart], `<div class="VPSidebarItem`); sbStart >= 0 && anchorStart-sbStart < 400 {
			between := htmlStr[sbStart:anchorStart]
			if !strings.Contains(between, "</a>") && !strings.Contains(between, `</div><div class="VPSidebarItem`) {
				const tailSuffix = "<!----></div><!----></div>"
				if strings.HasPrefix(htmlStr[removeEnd:], tailSuffix) {
					removeStart = sbStart
					removeEnd += len(tailSuffix)
				}
			}
		}

		htmlStr = htmlStr[:removeStart] + htmlStr[removeEnd:]
	}
	return htmlStr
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

func transformAdtyDocsHTML(raw []byte, p adtyDocsRenderProfile) []byte {
	s := string(raw)

	if p.IsSubsite {
		s = addSubsiteClassToHTMLTag(s)
		s = rewriteVPJSONParseScript(s, `window.__VP_HASH_MAP__=JSON.parse(`, func(data map[string]any) {
			for k := range data {
				if strings.Contains(strings.ToLower(k), "guides_partner") {
					delete(data, k)
				}
			}
		})
	}

	if p.IsSubsite || p.needsRewrite() {
		s = rewriteVPJSONParseScript(s, `window.__VP_SITE_DATA__=JSON.parse(`, func(data map[string]any) {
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

	if p.IsSubsite {
		s = stripSSRPartnerLinks(s)
	}

	if p.IsSubsite || p.needsRewrite() {
		s = p.replaceHTMLText(s)
	}

	if headClose := strings.Index(strings.ToLower(s), "</head>"); headClose >= 0 {
		if snapshot, err := marshalSafeInlineScriptJSON(p); err == nil {
			script := `<script>window.__ADTY_DOCS_SITE__=` + string(snapshot) + `;</script>`
			s = s[:headClose] + script + s[headClose:]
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
	inner := lit[1 : len(lit)-1]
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

func encodeJSStringContent(value string, quote byte) string {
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
	Index              []json.RawMessage         `json:"index"`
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
		var pair [2]json.RawMessage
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

	newIndex := make([]json.RawMessage, 0, len(mergedOrder))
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

func transformAdtyDocsPageJS(raw []byte, p adtyDocsRenderProfile) []byte {
	if !p.IsSubsite && !p.needsRewrite() {
		return raw
	}
	if !bytes.Contains(raw, []byte("adtyai")) &&
		!bytes.Contains(raw, []byte("ADTY AI")) &&
		!bytes.Contains(raw, []byte("adty-ai")) &&
		!bytes.Contains(bytes.ToLower(raw), []byte("adtyai")) {
		return raw
	}

	var out bytes.Buffer
	out.Grow(len(raw))
	n := len(raw)
	for i := 0; i < n; {
		ch := raw[i]
		if ch == '\'' || ch == '"' || ch == '`' {
			start := i
			quote := ch
			i++
			escaped := false
			closed := false
			for i < n {
				c := raw[i]
				if escaped {
					escaped = false
					i++
					continue
				}
				if c == '\\' {
					escaped = true
					i++
					continue
				}
				if quote != '`' && (c == '\n' || c == '\r') {
					break
				}
				if quote == '`' && c == '$' && i+1 < n && raw[i+1] == '{' {
					// Keep template expressions intact by not rewriting across ${...}.
					break
				}
				if c == quote {
					i++
					closed = true
					break
				}
				i++
			}
			lit := raw[start:i]
			if closed && (bytes.Contains(lit, []byte("adtyai")) || bytes.Contains(lit, []byte("ADTY AI")) || bytes.Contains(lit, []byte("adty-ai")) || bytes.Contains(bytes.ToLower(lit), []byte("adtyai"))) {
				if decoded, err := decodeJSStringLiteral(lit); err == nil {
					var replaced string
					if strings.Contains(decoded, "<") && strings.Contains(decoded, ">") {
						replaced = p.replaceHTMLText(decoded)
					} else {
						replaced = p.replacePlainText(decoded)
					}
					out.WriteByte(quote)
					out.WriteString(encodeJSStringContent(replaced, quote))
					out.WriteByte(quote)
					continue
				}
			}
			out.Write(lit)
			continue
		}
		out.WriteByte(ch)
		i++
	}
	return out.Bytes()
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
	if inm := c.GetHeader("If-None-Match"); inm != "" && strings.TrimSpace(inm) == entry.etag {
		c.AbortWithStatus(http.StatusNotModified)
		return
	}
	http.ServeContent(c.Writer, c.Request, serveName, modTime.ModTime(), bytes.NewReader(entry.body))
	c.Abort()
}

func serveAdtyDocsNotFound(c *gin.Context, root *os.Root, dir string, profile adtyDocsRenderProfile) {
	c.Header("Vary", "Host")
	c.Header("Cache-Control", "no-cache")
	if nf, info, found404 := openRegularInRoot(root, "404.html"); found404 {
		defer func() { _ = nf.Close() }()
		c.Header("Content-Type", "text/html; charset=utf-8")
		if profile.IsSubsite || profile.needsRewrite() {
			cacheKey := fmt.Sprintf("404|%s|%d|%d|%s", dir, info.ModTime().UnixNano(), info.Size(), profile.cacheKey())
			entry := getCachedAdtyDocsTransform(cacheKey, func() []byte {
				raw, err := io.ReadAll(nf)
				if err != nil {
					return []byte("<html><head><title>404</title></head><body>Not Found</body></html>")
				}
				return transformAdtyDocsHTML(raw, profile)
			})
			c.Status(http.StatusNotFound)
			if c.Request.Method != http.MethodHead {
				_, _ = c.Writer.Write(entry.body)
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
		if site != nil && (reqPath == "/docs" || reqPath == "/docs/") {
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
				entry := getCachedAdtyDocsTransform(cacheKey, func() []byte {
					raw, readErr := io.ReadAll(file)
					if readErr != nil {
						return adtyDocsEmptySearchIndex
					}
					out, tfErr := transformAdtyDocsSearchIndex(raw, profile)
					if tfErr != nil {
						if profile.IsSubsite {
							return adtyDocsEmptySearchIndex
						}
						return raw
					}
					return out
				})
				serveTransformedBytes(c, serveName, info, entry, "text/javascript; charset=utf-8")
				return
			}

			if isPageChunk && (profile.IsSubsite || profile.needsRewrite()) {
				c.Header("Cache-Control", "private, max-age=300, must-revalidate")
				cacheKey := fmt.Sprintf("chunk|%s|%s|%d|%d|%s", dir, targetRel, info.ModTime().UnixNano(), info.Size(), profile.cacheKey())
				entry := getCachedAdtyDocsTransform(cacheKey, func() []byte {
					raw, readErr := io.ReadAll(file)
					if readErr != nil {
						return nil
					}
					return transformAdtyDocsPageJS(raw, profile)
				})
				serveTransformedBytes(c, serveName, info, entry, "text/javascript; charset=utf-8")
				return
			}

			if isHashmap && profile.IsSubsite {
				c.Header("Cache-Control", "private, max-age=300, must-revalidate")
				cacheKey := fmt.Sprintf("hashmap|%s|%s|%d|%d|sub", dir, targetRel, info.ModTime().UnixNano(), info.Size())
				entry := getCachedAdtyDocsTransform(cacheKey, func() []byte {
					raw, readErr := io.ReadAll(file)
					if readErr != nil {
						return []byte("{}")
					}
					return transformAdtyDocsHashmapJSON(raw)
				})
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
				entry := getCachedAdtyDocsTransform(cacheKey, func() []byte {
					raw, readErr := io.ReadAll(file)
					if readErr != nil {
						return nil
					}
					return transformAdtyDocsHTML(raw, profile)
				})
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
