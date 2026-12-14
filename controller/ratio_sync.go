package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	defaultTimeoutSeconds      = 10
	maxRatioSyncTimeoutSeconds = 30
	maxRatioSyncUpstreams      = 100
	defaultEndpoint            = "/api/pricing"
	maxConcurrentFetches       = 8
	maxRatioConfigBytes        = 10 << 20 // 10MB
	floatEpsilon               = 1e-9
	modelsDevPresetID          = -101
	modelsDevPresetName        = "models.dev 价格预设"
	modelsDevPresetBaseURL     = "https://models.dev"
	modelsDevHost              = "models.dev"
	modelsDevPath              = "/api.json"
)

type syncedExprEntry struct {
	Expr      string
	Confident bool
}

type upstreamSyncResult struct {
	Name    string
	Entries map[string]syncedExprEntry
	Err     string
}

func doRatioSyncAttempt(ctx context.Context, baseClient *http.Client, initialURL, authHeader, proxy string, chSetting appdto.ChannelSettings) (*http.Response, error) {
	if proxy == "" {
		client := baseClient
		var closeTransport func()
		if chSetting.TLSInsecureSkipVerify {
			var cErr error
			client, closeTransport, cErr = service.CloneSSRFProtectedClientWithInsecureTLS(baseClient)
			if cErr != nil {
				return nil, cErr
			}
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, initialURL, nil)
		if err != nil {
			if closeTransport != nil {
				closeTransport()
			}
			return nil, err
		}
		if authHeader != "" {
			httpReq.Header.Set("Authorization", authHeader)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			if closeTransport != nil {
				closeTransport()
			}
			return nil, err
		}
		if closeTransport != nil && resp.Body != nil {
			resp.Body = &taskMediaCancelBody{
				ReadCloser:     resp.Body,
				closeTransport: closeTransport,
			}
		} else if closeTransport != nil {
			closeTransport()
		}
		return resp, nil
	}

	currentLogicalURL := initialURL
	seenHTTPS := false
	for hop := 0; hop <= 5; hop++ {
		currentParsed, err := url.Parse(currentLogicalURL)
		if err != nil || (currentParsed.Scheme != "http" && currentParsed.Scheme != "https") ||
			currentParsed.Host == "" || currentParsed.User != nil {
			return nil, fmt.Errorf("%w: invalid upstream URL", errTaskMediaRequestRejected)
		}
		if strings.EqualFold(currentParsed.Scheme, "https") {
			seenHTTPS = true
		} else if seenHTTPS {
			return nil, fmt.Errorf("%w: https to non-https redirect blocked", errTaskMediaRequestRejected)
		}
		pinnedURL, serverName, requestHost, err := pinTaskMediaURL(currentLogicalURL)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errTaskMediaRequestRejected, err)
		}
		transport, err := service.NewPinnedRelayProxyTransport(proxy, pinnedURL, serverName, chSetting)
		if err != nil {
			return nil, err
		}
		oneOff := &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, pinnedURL, nil)
		if err != nil {
			transport.CloseIdleConnections()
			return nil, err
		}
		if requestHost != "" {
			req.Host = requestHost
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		resp, err := oneOff.Do(req)
		if err != nil {
			transport.CloseIdleConnections()
			return nil, err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			transport.CloseIdleConnections()
			if loc == "" || hop >= 5 {
				return nil, fmt.Errorf("%w: too many redirects", errTaskMediaRequestRejected)
			}
			refParsed, parseErr := url.Parse(loc)
			if parseErr != nil {
				return nil, fmt.Errorf("%w: invalid redirect URL", errTaskMediaRequestRejected)
			}
			nextParsed := currentParsed.ResolveReference(refParsed)
			if (nextParsed.Scheme != "http" && nextParsed.Scheme != "https") ||
				nextParsed.Host == "" || nextParsed.User != nil {
				return nil, fmt.Errorf("%w: invalid redirect URL", errTaskMediaRequestRejected)
			}
			if seenHTTPS && !strings.EqualFold(nextParsed.Scheme, "https") {
				return nil, fmt.Errorf("%w: https to non-https redirect blocked", errTaskMediaRequestRejected)
			}
			if authHeader != "" && !sameTaskMediaOrigin(currentParsed, nextParsed) {
				return nil, fmt.Errorf("%w: cross-origin credential redirect blocked", errTaskMediaRequestRejected)
			}
			currentLogicalURL = nextParsed.String()
			continue
		}
		if resp.Body != nil {
			resp.Body = &taskMediaCancelBody{
				ReadCloser:     resp.Body,
				closeTransport: transport.CloseIdleConnections,
			}
		}
		return resp, nil
	}
	return nil, fmt.Errorf("%w: too many redirects", errTaskMediaRequestRejected)
}

func nearlyEqual(a, b float64) bool {
	return math.Abs(a-b) < floatEpsilon
}

func asFloat64(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, !math.IsNaN(typed) && !math.IsInf(typed, 0)
	case float32:
		v := float64(typed)
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0)
	default:
		return 0, false
	}
}

func formatSyncDecimal(d decimal.Decimal) string {
	return d.Round(10).String()
}

func formatFixedBillingExpr(price decimal.Decimal) string {
	if price.IsZero() {
		return `tier("free", fixed(0))`
	}
	return fmt.Sprintf(`tier("request", fixed(%s))`, formatSyncDecimal(price))
}

func formatTokenBillingExpr(pUSD, cUSD decimal.Decimal, crUSD, ccUSD, imgUSD, aiUSD, aoUSD *decimal.Decimal) string {
	if pUSD.IsZero() && cUSD.IsZero() && crUSD == nil && ccUSD == nil && imgUSD == nil && aiUSD == nil && aoUSD == nil {
		return `tier("free", p * 0 + c * 0)`
	}
	var b strings.Builder
	b.WriteString(`tier("standard", p * `)
	b.WriteString(formatSyncDecimal(pUSD))
	if crUSD != nil && !crUSD.Equal(pUSD) && !(crUSD.IsZero() && pUSD.IsPositive()) {
		b.WriteString(" + cr * ")
		b.WriteString(formatSyncDecimal(*crUSD))
	}
	if ccUSD != nil && !(ccUSD.IsZero() && pUSD.IsPositive()) {
		b.WriteString(" + cc * ")
		b.WriteString(formatSyncDecimal(*ccUSD))
	}
	if imgUSD != nil && !imgUSD.Equal(pUSD) {
		b.WriteString(" + img * ")
		b.WriteString(formatSyncDecimal(*imgUSD))
	}
	if aiUSD != nil && !aiUSD.Equal(pUSD) {
		b.WriteString(" + ai * ")
		b.WriteString(formatSyncDecimal(*aiUSD))
	}
	if aoUSD != nil {
		b.WriteString(" + ao * ")
		b.WriteString(formatSyncDecimal(*aoUSD))
	}
	b.WriteString(" + c * ")
	b.WriteString(formatSyncDecimal(cUSD))
	b.WriteByte(')')
	return b.String()
}

func FetchUpstreamRatios(c *gin.Context) {
	markIdempotentReplayNoAudit(c)
	var req struct {
		appdto.UpstreamRequest
		IncludeUnchanged bool `json:"include_unchanged"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.SysError(common.LogText("failed to bind upstream request: %s", err.Error()))
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request parameter format"))
		return
	}

	if req.Timeout <= 0 {
		req.Timeout = defaultTimeoutSeconds
	} else if req.Timeout > maxRatioSyncTimeoutSeconds {
		req.Timeout = maxRatioSyncTimeoutSeconds
	}
	if len(req.Upstreams) > maxRatioSyncUpstreams || len(req.ChannelIDs) > maxRatioSyncUpstreams {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}

	var upstreams []appdto.UpstreamDTO
	dbChannelMap := make(map[int]*model.Channel)

	if len(req.Upstreams) > 0 {
		for _, u := range req.Upstreams {
			if strings.HasPrefix(u.BaseURL, "http") {
				if u.Endpoint == "" {
					u.Endpoint = defaultEndpoint
				}
				u.BaseURL = strings.TrimRight(u.BaseURL, "/")
				upstreams = append(upstreams, u)
			}
		}
	} else if len(req.ChannelIDs) > 0 {
		intIds := make([]int, 0, len(req.ChannelIDs))
		for _, id64 := range req.ChannelIDs {
			intIds = append(intIds, int(id64))
		}
		dbChannels, err := model.GetChannelsByIds(intIds)
		if err != nil {
			logger.LogError(c.Request.Context(), common.LogText("failed to query channels: %s", err.Error()))
			common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Failed to query channels"))
			return
		}
		for _, ch := range dbChannels {
			dbChannelMap[ch.Id] = ch
			if base := ch.GetBaseURL(); strings.HasPrefix(base, "http") {
				upstreams = append(upstreams, appdto.UpstreamDTO{
					ID:       ch.Id,
					Name:     ch.Name,
					BaseURL:  strings.TrimRight(base, "/"),
					Endpoint: "",
				})
			}
		}
	}

	if len(upstreams) == 0 {
		common.ApiErrorT(c, "No valid upstream channel")
		return
	}

	var wg sync.WaitGroup
	ch := make(chan upstreamSyncResult, len(upstreams))
	sem := make(chan struct{}, maxConcurrentFetches)

	baseClient := service.GetSSRFProtectedHTTPClient()
	if baseClient == nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("HTTP client is not initialized"))
		return
	}

	reqCtx := c.Request.Context()
	for _, chn := range upstreams {
		if reqCtx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(chItem appdto.UpstreamDTO) {
			defer wg.Done()

			uniqueName := chItem.Name
			if chItem.ID != 0 {
				uniqueName = fmt.Sprintf("%s(%d)", chItem.Name, chItem.ID)
			}

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-reqCtx.Done():
				ch <- upstreamSyncResult{Name: uniqueName, Err: "request canceled"}
				return
			}

			isOpenRouter := chItem.Endpoint == "openrouter"
			var dbCh *model.Channel
			var chSetting appdto.ChannelSettings
			effectiveBaseURL := chItem.BaseURL
			if chItem.ID > 0 {
				if cached, ok := dbChannelMap[chItem.ID]; ok {
					dbCh = cached
				} else {
					var chErr error
					dbCh, chErr = model.GetChannelById(chItem.ID, true)
					if chErr != nil {
						common.SysError(common.LogText("ratio sync failed to load channel %d: %s", chItem.ID, chErr.Error()))
						ch <- upstreamSyncResult{Name: uniqueName, Err: "failed to load channel"}
						return
					}
				}
				if dbCh == nil {
					ch <- upstreamSyncResult{Name: uniqueName, Err: "channel not found"}
					return
				}
				dbBaseURL := strings.TrimRight(strings.TrimSpace(dbCh.GetBaseURL()), "/")
				if dbBaseURL == "" {
					ch <- upstreamSyncResult{Name: uniqueName, Err: "channel base URL is not configured"}
					return
				}
				dbParsed, dbParseErr := url.Parse(dbBaseURL)
				if dbParseErr != nil || (dbParsed.Scheme != "http" && dbParsed.Scheme != "https") || dbParsed.Host == "" {
					ch <- upstreamSyncResult{Name: uniqueName, Err: "channel base URL is invalid"}
					return
				}
				if chItem.BaseURL != "" {
					reqParsed, reqParseErr := url.Parse(chItem.BaseURL)
					if reqParseErr != nil || !sameTaskMediaOrigin(reqParsed, dbParsed) {
						ch <- upstreamSyncResult{Name: uniqueName, Err: "upstream base URL does not match channel configuration"}
						return
					}
				}
				if isOpenRouter && dbCh.Type != constant.ChannelTypeOpenRouter {
					ch <- upstreamSyncResult{Name: uniqueName, Err: "channel is not an OpenRouter channel"}
					return
				}
				effectiveBaseURL = dbBaseURL
				chSetting = dbCh.GetSetting()
			}
			proxy := strings.TrimSpace(chSetting.Proxy)

			endpoint := chItem.Endpoint
			var fullURL string
			if isOpenRouter {
				fullURL = effectiveBaseURL + "/v1/models"
			} else if strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://") {
				if dbCh != nil {
					dbParsed, _ := url.Parse(effectiveBaseURL)
					epParsed, epErr := url.Parse(endpoint)
					if epErr != nil || !sameTaskMediaOrigin(epParsed, dbParsed) {
						ch <- upstreamSyncResult{Name: uniqueName, Err: "upstream endpoint does not match channel configuration"}
						return
					}
				}
				fullURL = endpoint
			} else {
				if endpoint == "" {
					endpoint = defaultEndpoint
				} else if !strings.HasPrefix(endpoint, "/") {
					endpoint = "/" + endpoint
				}
				fullURL = effectiveBaseURL + endpoint
			}
			isModelsDev := isModelsDevAPIEndpoint(fullURL)

			if err := validateTaskMediaURL(fullURL, proxy); err != nil {
				sanitized := service.SanitizeOutboundError(err)
				logger.LogWarn(c.Request.Context(), common.LogText("upstream ratio URL rejected: %s", sanitized.Error()))
				ch <- upstreamSyncResult{Name: uniqueName, Err: sanitized.Error()}
				return
			}

			ctx, cancel := context.WithTimeout(c.Request.Context(), time.Duration(req.Timeout)*time.Second)
			defer cancel()

			authHeader := ""
			if isOpenRouter && chItem.ID > 0 {
				if dbCh == nil {
					ch <- upstreamSyncResult{Name: uniqueName, Err: "failed to get channel key"}
					return
				}
				key, _, apiErr := dbCh.GetNextEnabledKey()
				if apiErr != nil {
					common.SysError(common.LogText("ratio sync failed to get enabled key for channel %d: %s", chItem.ID, apiErr.Error()))
					ch <- upstreamSyncResult{Name: uniqueName, Err: "failed to get enabled channel key"}
					return
				}
				if strings.TrimSpace(key) == "" {
					ch <- upstreamSyncResult{Name: uniqueName, Err: "no API key configured for this channel"}
					return
				}
				authHeader = "Bearer " + strings.TrimSpace(key)
			} else if isOpenRouter {
				ch <- upstreamSyncResult{Name: uniqueName, Err: "OpenRouter requires a valid channel with API key"}
				return
			}

			var resp *http.Response
			var lastErr error
			for attempt := range 3 {
				resp, lastErr = doRatioSyncAttempt(ctx, baseClient, fullURL, authHeader, proxy, chSetting)
				if lastErr == nil {
					break
				}
				if ctx.Err() != nil || errors.Is(lastErr, errTaskMediaRequestRejected) {
					break
				}
				if attempt < 2 {
					if sleepErr := sleepWithContext(ctx, time.Duration(200*(1<<attempt))*time.Millisecond); sleepErr != nil {
						lastErr = sleepErr
						break
					}
				}
			}
			if lastErr != nil {
				sanitized := service.SanitizeOutboundError(lastErr)
				logger.LogWarn(c.Request.Context(), common.LogText("http error on %s: %s", chItem.Name, sanitized.Error()))
				ch <- upstreamSyncResult{Name: uniqueName, Err: sanitized.Error()}
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				logger.LogWarn(c.Request.Context(), common.LogText("non-200 from %s: %s", chItem.Name, resp.Status))
				ch <- upstreamSyncResult{Name: uniqueName, Err: resp.Status}
				return
			}

			if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(strings.ToLower(ct), "application/json") {
				logger.LogWarn(c.Request.Context(), common.LogText("unexpected content-type from %s: %s", chItem.Name, ct))
			}
			bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxRatioConfigBytes))
			if err != nil {
				sanitized := service.SanitizeOutboundError(err)
				logger.LogWarn(c.Request.Context(), common.LogText("read response failed from %s: %s", chItem.Name, sanitized.Error()))
				ch <- upstreamSyncResult{Name: uniqueName, Err: sanitized.Error()}
				return
			}

			var entries map[string]syncedExprEntry
			switch {
			case isOpenRouter:
				entries, err = convertOpenRouterToBillingExprs(bytes.NewReader(bodyBytes))
			case isModelsDev:
				entries, err = convertModelsDevToBillingExprs(bytes.NewReader(bodyBytes))
			default:
				entries, err = convertNewAPIToBillingExprs(bytes.NewReader(bodyBytes))
			}
			if err != nil {
				logger.LogWarn(c.Request.Context(), common.LogText("upstream pricing parse failed from %s: %s", chItem.Name, err.Error()))
				ch <- upstreamSyncResult{Name: uniqueName, Err: err.Error()}
				return
			}
			ch <- upstreamSyncResult{Name: uniqueName, Entries: entries}
		}(chn)
	}

	wg.Wait()
	close(ch)

	localExprs := billing_setting.GetBillingExprCopy()

	var testResults []appdto.TestResult
	var successfulChannels []upstreamSyncResult
	for r := range ch {
		if r.Err != "" {
			testResults = append(testResults, appdto.TestResult{
				Name:   r.Name,
				Status: "error",
				Error:  r.Err,
			})
			continue
		}
		testResults = append(testResults, appdto.TestResult{
			Name:   r.Name,
			Status: "success",
		})
		successfulChannels = append(successfulChannels, r)
	}

	differences := buildSingleTrackDifferences(localExprs, successfulChannels)

	type modelSyncPrices struct {
		Current   map[string]any            `json:"current"`
		Upstreams map[string]map[string]any `json:"upstreams"`
	}
	models := make(map[string]struct{}, len(differences))
	for name := range differences {
		models[name] = struct{}{}
	}
	if req.IncludeUnchanged {
		for _, channel := range successfulChannels {
			for name := range channel.Entries {
				models[name] = struct{}{}
			}
		}
	}
	prices := make(map[string]modelSyncPrices, len(models))
	for name := range models {
		current := map[string]any{}
		if localExpr, ok := localExprs[name]; ok && strings.TrimSpace(localExpr) != "" {
			current[billing_setting.BillingModeField] = billing_setting.BillingModeTieredExpr
			current[billing_setting.BillingExprField] = strings.TrimSpace(localExpr)
		}
		row := modelSyncPrices{Current: current, Upstreams: make(map[string]map[string]any)}
		for _, channel := range successfulChannels {
			entry, ok := channel.Entries[name]
			if !ok || strings.TrimSpace(entry.Expr) == "" {
				continue
			}
			row.Upstreams[channel.Name] = map[string]any{
				billing_setting.BillingModeField: billing_setting.BillingModeTieredExpr,
				billing_setting.BillingExprField: entry.Expr,
			}
		}
		if len(row.Upstreams) > 0 {
			prices[name] = row
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"differences":  differences,
			"prices":       prices,
			"test_results": testResults,
		},
	})
}

func buildSingleTrackDifferences(localExprs map[string]string, successfulChannels []upstreamSyncResult) map[string]map[string]appdto.DifferenceItem {
	allModels := make(map[string]struct{})
	for name := range localExprs {
		allModels[name] = struct{}{}
	}
	for _, channel := range successfulChannels {
		for name := range channel.Entries {
			allModels[name] = struct{}{}
		}
	}

	differences := make(map[string]map[string]appdto.DifferenceItem)
	for modelName := range allModels {
		localExpr := strings.TrimSpace(localExprs[modelName])
		var localExprVal any
		var localModeVal any
		if localExpr != "" {
			localExprVal = localExpr
			localModeVal = billing_setting.BillingModeTieredExpr
		}

		exprUpstreams := make(map[string]any, len(successfulChannels))
		modeUpstreams := make(map[string]any, len(successfulChannels))
		confidence := make(map[string]bool, len(successfulChannels))
		hasExprDiff := false
		hasModeDiff := false

		for _, channel := range successfulChannels {
			entry, ok := channel.Entries[modelName]
			if !ok || strings.TrimSpace(entry.Expr) == "" {
				if localExpr == "" {
					exprUpstreams[channel.Name] = "same"
					modeUpstreams[channel.Name] = "same"
				} else {
					exprUpstreams[channel.Name] = nil
					modeUpstreams[channel.Name] = nil
				}
				confidence[channel.Name] = true
				continue
			}
			confidence[channel.Name] = entry.Confident
			upExpr := strings.TrimSpace(entry.Expr)
			if localExpr == upExpr {
				exprUpstreams[channel.Name] = "same"
			} else {
				exprUpstreams[channel.Name] = upExpr
				hasExprDiff = true
			}
			if localExpr != "" {
				modeUpstreams[channel.Name] = "same"
			} else {
				modeUpstreams[channel.Name] = billing_setting.BillingModeTieredExpr
				hasModeDiff = true
			}
		}

		if hasExprDiff {
			differences[modelName] = map[string]appdto.DifferenceItem{
				billing_setting.BillingExprField: {
					Current:    localExprVal,
					Upstreams:  exprUpstreams,
					Confidence: confidence,
				},
			}
			if hasModeDiff {
				differences[modelName][billing_setting.BillingModeField] = appdto.DifferenceItem{
					Current:    localModeVal,
					Upstreams:  modeUpstreams,
					Confidence: confidence,
				}
			}
		}
	}

	channelHasDiff := make(map[string]bool)
	for _, fieldMap := range differences {
		for _, item := range fieldMap {
			for chName, val := range item.Upstreams {
				if val != nil && val != "same" {
					channelHasDiff[chName] = true
				}
			}
		}
	}
	for modelName, fieldMap := range differences {
		for field, item := range fieldMap {
			for chName := range item.Upstreams {
				if !channelHasDiff[chName] {
					delete(item.Upstreams, chName)
					delete(item.Confidence, chName)
				}
			}
			allSame := true
			for _, v := range item.Upstreams {
				if v != "same" {
					allSame = false
					break
				}
			}
			if len(item.Upstreams) == 0 || allSame {
				delete(fieldMap, field)
			} else {
				fieldMap[field] = item
			}
		}
		if len(fieldMap) == 0 {
			delete(differences, modelName)
		}
	}
	return differences
}

func isModelsDevAPIEndpoint(rawURL string) bool {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if strings.ToLower(parsedURL.Hostname()) != modelsDevHost {
		return false
	}
	path := strings.TrimSuffix(parsedURL.Path, "/")
	if path == "" {
		path = "/"
	}
	return path == modelsDevPath
}

func isValidSyncedBillingExpr(exprStr string) bool {
	if err := billingexpr.ValidateExpr(exprStr); err != nil {
		return false
	}
	return billing_setting.SmokeTestExpr(exprStr) == nil
}

func isTaskUsageBillingExprUncached(exprStr string) bool {
	compiled, err := billingexpr.CompileUncached(exprStr)
	if err != nil || compiled == nil {
		return false
	}
	return compiled.UsedVars()["u"] || len(compiled.UsedUsageKeys()) > 0
}

// convertNewAPIToBillingExprs translates either `/api/ratio_config` (map form)
// or `/api/pricing` (list form) from an upstream New API gateway directly into
// canonical single-track billingexpr strings.
func convertNewAPIToBillingExprs(reader io.Reader) (map[string]syncedExprEntry, error) {
	var body struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Message string          `json:"message"`
	}
	if err := common.DecodeJson(reader, &body); err != nil {
		return nil, err
	}
	if !body.Success {
		return nil, errors.New(body.Message)
	}

	// Format 1: /api/ratio_config map format.
	var type1 map[string]map[string]any
	if err := common.Unmarshal(body.Data, &type1); err == nil && len(type1) > 0 {
		entries := make(map[string]syncedExprEntry)
		names := make(map[string]struct{})
		for _, field := range []string{
			billing_setting.BillingExprField,
			"model_price",
			"model_ratio",
		} {
			for name := range type1[field] {
				names[name] = struct{}{}
			}
		}
		two := decimal.NewFromInt(2)
		for name := range names {
			skipZeroLegacyFallback := false
			if mode, _ := type1[billing_setting.BillingModeField][name].(string); mode == billing_setting.BillingModeTieredExpr {
				if expr, _ := type1[billing_setting.BillingExprField][name].(string); strings.TrimSpace(expr) != "" {
					trimmed := strings.TrimSpace(expr)
					if isValidSyncedBillingExpr(trimmed) {
						entries[name] = syncedExprEntry{Expr: trimmed, Confident: true}
						continue
					}
					if isTaskUsageBillingExprUncached(trimmed) {
						// Never degrade a task usage expression to legacy chat/fixed(0) pricing.
						continue
					}
					skipZeroLegacyFallback = true
				}
			}
			if rawPrice, ok := type1["model_price"][name]; ok {
				if price, ok := asFloat64(rawPrice); ok && price >= 0 && (!skipZeroLegacyFallback || price > 0) {
					entries[name] = syncedExprEntry{
						Expr:      formatFixedBillingExpr(decimal.NewFromFloat(price)),
						Confident: true,
					}
					continue
				}
			}
			rawRatio, ok := type1["model_ratio"][name]
			if !ok {
				continue
			}
			modelRatio, ok := asFloat64(rawRatio)
			if !ok || modelRatio < 0 || (skipZeroLegacyFallback && modelRatio == 0) {
				continue
			}
			compRatio := 1.0
			if rawComp, exists := type1["completion_ratio"][name]; exists {
				if parsed, ok := asFloat64(rawComp); ok && parsed >= 0 {
					compRatio = parsed
				}
			}
			confident := !(nearlyEqual(modelRatio, 37.5) && nearlyEqual(compRatio, 1.0))
			pUSD := decimal.NewFromFloat(modelRatio).Mul(two)
			cUSD := pUSD.Mul(decimal.NewFromFloat(compRatio))
			var crUSD, ccUSD, imgUSD, aiUSD, aoUSD *decimal.Decimal
			if raw, exists := type1["cache_ratio"][name]; exists {
				if parsed, ok := asFloat64(raw); ok && parsed >= 0 && !nearlyEqual(parsed, 1.0) {
					v := pUSD.Mul(decimal.NewFromFloat(parsed))
					crUSD = &v
				}
			}
			if raw, exists := type1["create_cache_ratio"][name]; exists {
				if parsed, ok := asFloat64(raw); ok && parsed >= 0 {
					v := pUSD.Mul(decimal.NewFromFloat(parsed))
					ccUSD = &v
				}
			}
			if raw, exists := type1["image_ratio"][name]; exists {
				if parsed, ok := asFloat64(raw); ok && parsed >= 0 && !nearlyEqual(parsed, 1.0) {
					v := pUSD.Mul(decimal.NewFromFloat(parsed))
					imgUSD = &v
				}
			}
			if raw, exists := type1["audio_ratio"][name]; exists {
				if parsed, ok := asFloat64(raw); ok && parsed >= 0 && !nearlyEqual(parsed, 1.0) {
					v := pUSD.Mul(decimal.NewFromFloat(parsed))
					aiUSD = &v
				}
			}
			if raw, exists := type1["audio_completion_ratio"][name]; exists {
				if parsed, ok := asFloat64(raw); ok && parsed >= 0 && !nearlyEqual(parsed, 1.0) {
					base := pUSD
					if aiUSD != nil {
						base = *aiUSD
					}
					v := base.Mul(decimal.NewFromFloat(parsed))
					aoUSD = &v
				}
			}
			entries[name] = syncedExprEntry{
				Expr:      formatTokenBillingExpr(pUSD, cUSD, crUSD, ccUSD, imgUSD, aiUSD, aoUSD),
				Confident: confident,
			}
		}
		return entries, nil
	}

	// Format 2: /api/pricing array format.
	var pricingItems []struct {
		ModelName            string   `json:"model_name"`
		QuotaType            int      `json:"quota_type"`
		ModelRatio           *float64 `json:"model_ratio"`
		ModelPrice           *float64 `json:"model_price"`
		CompletionRatio      *float64 `json:"completion_ratio"`
		CacheRatio           *float64 `json:"cache_ratio"`
		CreateCacheRatio     *float64 `json:"create_cache_ratio"`
		ImageRatio           *float64 `json:"image_ratio"`
		AudioRatio           *float64 `json:"audio_ratio"`
		AudioCompletionRatio *float64 `json:"audio_completion_ratio"`
		BillingMode          string   `json:"billing_mode"`
		BillingExpr          string   `json:"billing_expr"`
	}
	if err := common.Unmarshal(body.Data, &pricingItems); err != nil {
		return nil, errors.New("failed to parse the upstream response")
	}

	entries := make(map[string]syncedExprEntry, len(pricingItems))
	two := decimal.NewFromInt(2)
	for _, item := range pricingItems {
		if item.ModelName == "" {
			continue
		}
		skipZeroLegacyFallback := false
		if item.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(item.BillingExpr) != "" {
			trimmed := strings.TrimSpace(item.BillingExpr)
			if isValidSyncedBillingExpr(trimmed) {
				entries[item.ModelName] = syncedExprEntry{Expr: trimmed, Confident: true}
				continue
			}
			if isTaskUsageBillingExprUncached(trimmed) {
				// Never degrade a task usage expression to legacy quota_type=1, model_price=0 -> fixed(0).
				continue
			}
			skipZeroLegacyFallback = true
		}
		if item.QuotaType == 1 && item.ModelPrice != nil && isValidNonNegativeCost(*item.ModelPrice) && (!skipZeroLegacyFallback || *item.ModelPrice > 0) {
			entries[item.ModelName] = syncedExprEntry{
				Expr:      formatFixedBillingExpr(decimal.NewFromFloat(*item.ModelPrice)),
				Confident: true,
			}
			continue
		}
		if item.ModelRatio == nil || !isValidNonNegativeCost(*item.ModelRatio) || (skipZeroLegacyFallback && *item.ModelRatio == 0) {
			continue
		}
		compRatio := 1.0
		if item.CompletionRatio != nil && isValidNonNegativeCost(*item.CompletionRatio) {
			compRatio = *item.CompletionRatio
		}
		confident := !(nearlyEqual(*item.ModelRatio, 37.5) && nearlyEqual(compRatio, 1.0))
		pUSD := decimal.NewFromFloat(*item.ModelRatio).Mul(two)
		cUSD := pUSD.Mul(decimal.NewFromFloat(compRatio))
		var crUSD, ccUSD, imgUSD, aiUSD, aoUSD *decimal.Decimal
		if item.CacheRatio != nil && isValidNonNegativeCost(*item.CacheRatio) && !nearlyEqual(*item.CacheRatio, 1.0) {
			v := pUSD.Mul(decimal.NewFromFloat(*item.CacheRatio))
			crUSD = &v
		}
		if item.CreateCacheRatio != nil && isValidNonNegativeCost(*item.CreateCacheRatio) {
			v := pUSD.Mul(decimal.NewFromFloat(*item.CreateCacheRatio))
			ccUSD = &v
		}
		if item.ImageRatio != nil && isValidNonNegativeCost(*item.ImageRatio) && !nearlyEqual(*item.ImageRatio, 1.0) {
			v := pUSD.Mul(decimal.NewFromFloat(*item.ImageRatio))
			imgUSD = &v
		}
		if item.AudioRatio != nil && isValidNonNegativeCost(*item.AudioRatio) && !nearlyEqual(*item.AudioRatio, 1.0) {
			v := pUSD.Mul(decimal.NewFromFloat(*item.AudioRatio))
			aiUSD = &v
		}
		if item.AudioCompletionRatio != nil && isValidNonNegativeCost(*item.AudioCompletionRatio) && !nearlyEqual(*item.AudioCompletionRatio, 1.0) {
			base := pUSD
			if aiUSD != nil {
				base = *aiUSD
			}
			v := base.Mul(decimal.NewFromFloat(*item.AudioCompletionRatio))
			aoUSD = &v
		}
		entries[item.ModelName] = syncedExprEntry{
			Expr:      formatTokenBillingExpr(pUSD, cUSD, crUSD, ccUSD, imgUSD, aiUSD, aoUSD),
			Confident: confident,
		}
	}
	return entries, nil
}

// parseOpenRouterTokenPrice bounds the literal before decimal rescaling. Keep
// scientific notation for real provider prices, within the expression engine's
// 64-digit exponent/magnitude budget after conversion to USD per million.
func parseOpenRouterTokenPrice(raw string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return decimal.Zero, nil
	}
	if len(raw) > 64 {
		return decimal.Zero, fmt.Errorf("OpenRouter price literal is too long")
	}
	mantissa := raw
	if index := strings.IndexAny(raw, "eE"); index >= 0 {
		exponent, err := strconv.ParseInt(raw[index+1:], 10, 16)
		if err != nil || exponent < -64 || exponent > 64 {
			return decimal.Zero, fmt.Errorf("OpenRouter price exponent is out of bounds")
		}
		mantissa = raw[:index]
	}
	if _, err := common.ParseBoundedDecimalString(mantissa, 64, 64); err != nil {
		return decimal.Zero, err
	}
	value, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, err
	}
	exponent := int(value.Exponent())
	if value.IsNegative() || exponent < -64 || exponent > 64 || len(value.Coefficient().String())+exponent+6 > 64 {
		return decimal.Zero, fmt.Errorf("OpenRouter price is outside the billing expression budget")
	}
	return value, nil
}

// convertOpenRouterToBillingExprs parses OpenRouter's /v1/models response
// (USD per single token) directly into canonical USD/1M billingexpr strings.
func convertOpenRouterToBillingExprs(reader io.Reader) (map[string]syncedExprEntry, error) {
	var orResp struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt          string `json:"prompt"`
				Completion      string `json:"completion"`
				InputCacheRead  string `json:"input_cache_read"`
				InputCacheWrite string `json:"input_cache_write"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := common.DecodeJson(reader, &orResp); err != nil {
		return nil, fmt.Errorf("failed to decode OpenRouter response: %w", err)
	}

	oneMillion := decimal.NewFromInt(1_000_000)
	entries := make(map[string]syncedExprEntry, len(orResp.Data))
	for _, m := range orResp.Data {
		if m.ID == "" {
			continue
		}
		if strings.TrimSpace(m.Pricing.Prompt) == "" && strings.TrimSpace(m.Pricing.Completion) == "" {
			continue
		}
		promptDec, promptErr := parseOpenRouterTokenPrice(m.Pricing.Prompt)
		compDec, compErr := parseOpenRouterTokenPrice(m.Pricing.Completion)
		cacheDec, cacheErr := parseOpenRouterTokenPrice(m.Pricing.InputCacheRead)
		cacheWriteDec, cacheWriteErr := parseOpenRouterTokenPrice(m.Pricing.InputCacheWrite)
		if promptErr != nil || compErr != nil || cacheErr != nil || cacheWriteErr != nil {
			continue
		}
		pUSD := promptDec.Mul(oneMillion)
		cUSD := compDec.Mul(oneMillion)
		var crUSD, ccUSD *decimal.Decimal
		if rawCache := strings.TrimSpace(m.Pricing.InputCacheRead); rawCache != "" {
			v := cacheDec.Mul(oneMillion)
			crUSD = &v
		}
		if rawCacheWrite := strings.TrimSpace(m.Pricing.InputCacheWrite); rawCacheWrite != "" {
			v := cacheWriteDec.Mul(oneMillion)
			ccUSD = &v
		}
		entries[m.ID] = syncedExprEntry{
			Expr:      formatTokenBillingExpr(pUSD, cUSD, crUSD, ccUSD, nil, nil, nil),
			Confident: true,
		}
	}
	return entries, nil
}

type modelsDevProvider struct {
	Models map[string]modelsDevModel `json:"models"`
}

type modelsDevModel struct {
	Cost modelsDevCost `json:"cost"`
}

type modelsDevCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

type modelsDevCandidate struct {
	Provider   string
	Input      float64
	Output     *float64
	CacheRead  *float64
	CacheWrite *float64
}

func cloneFloatPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func isValidNonNegativeCost(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func buildModelsDevCandidate(provider string, cost modelsDevCost) (modelsDevCandidate, bool) {
	if cost.Input == nil || !isValidNonNegativeCost(*cost.Input) {
		return modelsDevCandidate{}, false
	}
	var output *float64
	if cost.Output != nil {
		if !isValidNonNegativeCost(*cost.Output) {
			return modelsDevCandidate{}, false
		}
		output = cloneFloatPtr(cost.Output)
	}
	var cacheRead *float64
	if cost.CacheRead != nil && isValidNonNegativeCost(*cost.CacheRead) {
		cacheRead = cloneFloatPtr(cost.CacheRead)
	}
	var cacheWrite *float64
	if cost.CacheWrite != nil && isValidNonNegativeCost(*cost.CacheWrite) {
		cacheWrite = cloneFloatPtr(cost.CacheWrite)
	}
	return modelsDevCandidate{
		Provider:   provider,
		Input:      *cost.Input,
		Output:     output,
		CacheRead:  cacheRead,
		CacheWrite: cacheWrite,
	}, true
}

func shouldReplaceModelsDevCandidate(current, next modelsDevCandidate) bool {
	currentNonZero := current.Input > 0
	nextNonZero := next.Input > 0
	if currentNonZero != nextNonZero {
		return nextNonZero
	}
	if nextNonZero && !nearlyEqual(next.Input, current.Input) {
		return next.Input < current.Input
	}
	return next.Provider < current.Provider
}

// convertModelsDevToBillingExprs parses models.dev /api.json (USD per 1M tokens)
// directly into canonical billingexpr strings.
func convertModelsDevToBillingExprs(reader io.Reader) (map[string]syncedExprEntry, error) {
	var upstreamData map[string]modelsDevProvider
	if err := common.DecodeJson(reader, &upstreamData); err != nil {
		return nil, fmt.Errorf("failed to decode models.dev response: %w", err)
	}
	if len(upstreamData) == 0 {
		return nil, fmt.Errorf("empty models.dev response")
	}

	providers := make([]string, 0, len(upstreamData))
	for provider := range upstreamData {
		providers = append(providers, provider)
	}
	sort.Strings(providers)

	selectedCandidates := make(map[string]modelsDevCandidate)
	for _, provider := range providers {
		providerData := upstreamData[provider]
		if len(providerData.Models) == 0 {
			continue
		}
		modelNames := make([]string, 0, len(providerData.Models))
		for modelName := range providerData.Models {
			modelNames = append(modelNames, modelName)
		}
		sort.Strings(modelNames)
		for _, modelName := range modelNames {
			candidate, ok := buildModelsDevCandidate(provider, providerData.Models[modelName].Cost)
			if !ok {
				continue
			}
			current, exists := selectedCandidates[modelName]
			if !exists || shouldReplaceModelsDevCandidate(current, candidate) {
				selectedCandidates[modelName] = candidate
			}
		}
	}
	if len(selectedCandidates) == 0 {
		return nil, fmt.Errorf("no valid models.dev pricing entries found")
	}

	entries := make(map[string]syncedExprEntry, len(selectedCandidates))
	for modelName, candidate := range selectedCandidates {
		pUSD := decimal.NewFromFloat(candidate.Input)
		cUSD := pUSD
		if candidate.Output != nil {
			cUSD = decimal.NewFromFloat(*candidate.Output)
		}
		var crUSD, ccUSD *decimal.Decimal
		if candidate.CacheRead != nil {
			v := decimal.NewFromFloat(*candidate.CacheRead)
			crUSD = &v
		}
		if candidate.CacheWrite != nil {
			v := decimal.NewFromFloat(*candidate.CacheWrite)
			ccUSD = &v
		}
		entries[modelName] = syncedExprEntry{
			Expr:      formatTokenBillingExpr(pUSD, cUSD, crUSD, ccUSD, nil, nil, nil),
			Confident: true,
		}
	}
	return entries, nil
}

func GetSyncableChannels(c *gin.Context) {
	channels, err := model.GetAllChannels(0, 0, true, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	var syncableChannels []appdto.SyncableChannel
	for _, channel := range channels {
		if channel.GetBaseURL() != "" {
			syncableChannels = append(syncableChannels, appdto.SyncableChannel{
				ID:      channel.Id,
				Name:    channel.Name,
				BaseURL: channel.GetBaseURL(),
				Status:  channel.Status,
				Type:    channel.Type,
			})
		}
	}

	syncableChannels = append(syncableChannels, appdto.SyncableChannel{
		ID:      modelsDevPresetID,
		Name:    modelsDevPresetName,
		BaseURL: modelsDevPresetBaseURL,
		Status:  1,
	})

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    syncableChannels,
	})
}
