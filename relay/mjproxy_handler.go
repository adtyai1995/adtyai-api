package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const maxMidjourneyImageBytes int64 = 50 << 20

func RelayMidjourneyImage(c *gin.Context) {
	taskId := c.Param("id")
	exp, _ := strconv.ParseInt(c.Query("exp"), 10, 64)
	// Links carry the task row they were issued for. Without it (links issued
	// before the binding) the upstream id must still identify one task.
	rowID, rowErr := strconv.Atoi(c.DefaultQuery("t", "0"))
	if rowErr != nil || rowID < 0 || !service.VerifyMidjourneyImageAccess(taskId, rowID, c.Query("sig"), exp, time.Now().Unix()) {
		c.JSON(http.StatusNotFound, gin.H{"error": "midjourney_task_not_found"})
		return
	}
	var midjourneyTask *model.Midjourney
	if rowID > 0 {
		midjourneyTask = model.GetMidjourneyByRowAndMJId(rowID, taskId)
	} else {
		midjourneyTask = model.GetUniqueByOnlyMJId(taskId)
	}
	if midjourneyTask == nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "midjourney_task_not_found",
		})
		return
	}
	owner, err := model.GetUserMetadataCache(midjourneyTask.UserId)
	if err != nil || owner == nil || owner.Status != common.UserStatusEnabled {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "midjourney_task_not_found",
		})
		return
	}
	host := ""
	if c.Request != nil {
		host = c.Request.Host
	}
	if service.AdtyAPIKeyHostStatus(owner.SiteId, host) != 0 {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "midjourney_task_not_found",
		})
		return
	}
	var httpClient *http.Client
	var proxy string
	var channelSetting dto.ChannelSettings
	if channel, err := model.CacheGetChannel(midjourneyTask.ChannelId); err == nil {
		channelSetting = channel.GetSetting()
		proxy = strings.TrimSpace(channelSetting.Proxy)
		if proxy != "" {
			if httpClient, err = service.GetHttpClientWithProxySettings(proxy, channelSetting); err != nil {
				c.JSON(400, gin.H{
					"error": "proxy_url_invalid",
				})
				return
			}
		}
	}
	if httpClient == nil {
		httpClient = service.GetSSRFProtectedHTTPClient()
	}
	var validateErr error
	logicalURL := midjourneyTask.ImageUrl
	imageURL := logicalURL
	serverName := ""
	requestHost := ""
	if proxy == "" {
		validateErr = service.ValidateSSRFProtectedFetchURL(imageURL)
	} else {
		fetchSetting := system_setting.GetFetchSetting()
		validateErr = common.ValidateURLWithFetchSetting(imageURL, fetchSetting.EnableSSRFProtection, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain)
		if validateErr == nil {
			imageURL, serverName, requestHost, validateErr = pinMidjourneyImageURL(imageURL)
		}
	}
	if validateErr != nil {
		c.JSON(http.StatusForbidden, gin.H{
			"error": fmt.Sprintf("request blocked: %v", service.SanitizeOutboundError(validateErr)),
		})
		return
	}
	resp, err := fetchMidjourneyImage(c, httpClient, imageURL, logicalURL, serverName, requestHost, proxy != "", proxy, channelSetting)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "http_get_image_failed",
		})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		c.JSON(resp.StatusCode, gin.H{
			"error": "upstream_image_fetch_failed",
		})
		return
	}
	contentType, ok := midjourneyImageContentType(resp.Header.Get("Content-Type"))
	if !ok {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{
			"error": "upstream_content_type_not_image",
		})
		return
	}
	if resp.ContentLength > maxMidjourneyImageBytes {
		c.JSON(http.StatusBadGateway, gin.H{
			"error": "upstream_image_too_large",
		})
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Type", contentType)
	_, err = io.Copy(c.Writer, io.LimitReader(resp.Body, maxMidjourneyImageBytes))
	if err != nil {
		logger.LogWarn(c, common.LogText("Failed to stream image: %v", err))
	}
	return
}

// lookupMidjourneyImageIPs resolves the image host immediately before a proxied fetch.
func lookupMidjourneyImageIPs(host string) ([]net.IP, error) {
	return net.LookupIP(host)
}

// pinMidjourneyImageURL resolves a proxied image URL and rewrites it to one
// allowed IP. The proxy then connects to that IP instead of resolving the name again.
func pinMidjourneyImageURL(raw string) (pinnedURL, serverName, requestHost string, err error) {
	fetchSetting := system_setting.GetFetchSetting()
	if fetchSetting == nil || !fetchSetting.EnableSSRFProtection {
		return raw, "", "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", "", err
	}
	host := parsed.Hostname()
	if host == "" {
		return "", "", "", fmt.Errorf("invalid host")
	}
	// Redirect targets, including IP literals, must repeat the URL, private-network and port checks.
	// Returning a literal early let a public image redirect the proxy onto loopback.
	if err := common.ValidateURLWithFetchSetting(raw, true, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain); err != nil {
		return "", "", "", err
	}
	if net.ParseIP(host) != nil {
		return raw, "", "", nil
	}
	ips, err := lookupMidjourneyImageIPs(host)
	if err != nil {
		return "", "", "", fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}
	if len(ips) == 0 {
		return "", "", "", fmt.Errorf("DNS resolution failed for %s", host)
	}
	protection, err := common.NewSSRFProtectionFromFetchSetting(fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain)
	if err != nil {
		return "", "", "", err
	}
	for _, ip := range ips {
		if err := protection.ValidateResolvedIP(host, ip); err != nil {
			return "", "", "", err
		}
	}
	origHost := parsed.Host
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	parsed.Host = net.JoinHostPort(ips[0].String(), port)
	if parsed.Scheme == "https" {
		serverName = host
	}
	return parsed.String(), serverName, origHost, nil
}

type transportClosingBody struct {
	io.ReadCloser
	closeTransport func()
}

func (b *transportClosingBody) Close() error {
	err := b.ReadCloser.Close()
	if b.closeTransport != nil {
		b.closeTransport()
	}
	return err
}

func fetchMidjourneyImage(c *gin.Context, client *http.Client, rawURL, logicalURL, serverName, requestHost string, pinRedirects bool, proxy string, channelSetting dto.ChannelSettings) (*http.Response, error) {
	if client == nil {
		return nil, fmt.Errorf("http client is nil")
	}
	currentURL := rawURL
	currentLogicalURL := logicalURL
	if currentLogicalURL == "" {
		currentLogicalURL = rawURL
	}
	currentServerName := serverName
	currentRequestHost := requestHost
	for hop := 0; hop <= 5; hop++ {
		oneOff := *client
		oneOff.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		var clonedTransport *http.Transport
		if currentServerName != "" {
			var tErr error
			clonedTransport, tErr = service.NewPinnedRelayProxyTransport(proxy, currentURL, currentServerName, channelSetting)
			if tErr != nil {
				return nil, tErr
			}
			oneOff.Transport = clonedTransport
		}
		req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, currentURL, nil)
		if err != nil {
			if clonedTransport != nil {
				clonedTransport.CloseIdleConnections()
			}
			return nil, err
		}
		if currentRequestHost != "" {
			req.Host = currentRequestHost
		}
		resp, err := oneOff.Do(req)
		if err != nil {
			if clonedTransport != nil {
				clonedTransport.CloseIdleConnections()
			}
			return nil, err
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if clonedTransport != nil {
				clonedTransport.CloseIdleConnections()
			}
			if loc == "" || hop >= 5 {
				return nil, fmt.Errorf("stopped after redirects")
			}
			baseParsed, parseErr := url.Parse(currentLogicalURL)
			if parseErr != nil {
				return nil, parseErr
			}
			refParsed, parseErr := url.Parse(loc)
			if parseErr != nil {
				return nil, parseErr
			}
			nextParsed := baseParsed.ResolveReference(refParsed)
			if strings.EqualFold(baseParsed.Scheme, "https") && !strings.EqualFold(nextParsed.Scheme, "https") {
				return nil, fmt.Errorf("https to non-https redirect blocked")
			}
			nextURL := nextParsed.String()
			currentLogicalURL = nextURL
			if pinRedirects {
				pinned, nextServerName, nextRequestHost, pinErr := pinMidjourneyImageURL(nextURL)
				if pinErr != nil {
					return nil, pinErr
				}
				currentURL = pinned
				currentServerName = nextServerName
				currentRequestHost = nextRequestHost
			} else {
				if valErr := service.ValidateSSRFProtectedFetchURL(nextURL); valErr != nil {
					return nil, valErr
				}
				currentURL = nextURL
				currentServerName = ""
				currentRequestHost = ""
			}
			continue
		}
		if clonedTransport != nil && resp.Body != nil {
			resp.Body = &transportClosingBody{
				ReadCloser:     resp.Body,
				closeTransport: clonedTransport.CloseIdleConnections,
			}
		}
		return resp, nil
	}
	return nil, fmt.Errorf("stopped after redirects")
}

func isAmbiguousMidjourneySubmitError(resp *dto.MidjourneyResponseWithStatusCode, err error) bool {
	if resp != nil && (operation_setting.IsAmbiguousTimeoutStatusCode(resp.StatusCode) || (err != nil && resp.StatusCode >= 200 && resp.StatusCode < 300)) {
		return true
	}
	if err == nil {
		return false
	}
	if errors.Is(err, service.ErrMidjourneyAmbiguousSubmitTransport) {
		return true
	}
	if IsAmbiguousTaskSubmitTransportError(err) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

func midjourneyImageContentType(header string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/avif", "image/bmp":
		return strings.ToLower(mediaType), true
	default:
		return "", false
	}
}

// shouldSkipMidjourneyQuota restricts INPAINT and CUSTOM_ZOOM fee waivers to
// requests originating from RelayModeMidjourneyAction (the interactive modal
// trigger step whose subsequent modal submit bills the job), preventing direct
// /mj/submit/change callers from spoofing those actions to bypass billing.
func shouldSkipMidjourneyQuota(originRelayMode int, action string) bool {
	if originRelayMode != relayconstant.RelayModeMidjourneyAction {
		return false
	}
	return action == constant.MjActionInPaint || action == constant.MjActionCustomZoom
}

// rewriteMidjourneyResponseCode updates the top-level JSON "code" field from
// fromCode to toCode without clobbering unrelated occurrences inside string fields.
func rewriteMidjourneyResponseCode(responseBody []byte, fromCode, toCode int) []byte {
	codeVal := gjson.GetBytes(responseBody, "code")
	if !codeVal.Exists() || codeVal.Int() != int64(fromCode) {
		return responseBody
	}
	updated, err := sjson.SetBytes(responseBody, "code", toCode)
	if err != nil {
		return responseBody
	}
	return updated
}

func coverMidjourneyTaskDto(c *gin.Context, originTask *model.Midjourney) (midjourneyTask dto.MidjourneyDto) {
	midjourneyTask.MjId = originTask.MjId
	midjourneyTask.Progress = originTask.Progress
	midjourneyTask.PromptEn = originTask.PromptEn
	midjourneyTask.State = originTask.State
	midjourneyTask.SubmitTime = originTask.SubmitTime
	midjourneyTask.StartTime = originTask.StartTime
	midjourneyTask.FinishTime = originTask.FinishTime
	midjourneyTask.ImageUrl = ""
	if originTask.ImageUrl != "" && setting.GetMjForwardUrlEnabled() {
		imagePath, err := service.MidjourneyImagePath(originTask.Id, originTask.MjId, time.Now())
		if err != nil {
			midjourneyTask.ImageUrl = ""
		} else {
			apiBase := service.AdtySiteAPIBaseURLForUser(originTask.UserId, service.AdtySiteForRequest(c))
			if apiBase == "" {
				midjourneyTask.ImageUrl = ""
			} else {
				midjourneyTask.ImageUrl = apiBase + imagePath
				if originTask.Status != "SUCCESS" {
					sep := "?"
					if strings.Contains(midjourneyTask.ImageUrl, "?") {
						sep = "&"
					}
					midjourneyTask.ImageUrl += sep + "rand=" + strconv.FormatInt(time.Now().UnixNano(), 10)
				}
			}
		}
	} else {
		midjourneyTask.ImageUrl = originTask.ImageUrl
	}
	if originTask.VideoUrl != "" {
		midjourneyTask.VideoUrl = originTask.VideoUrl
	}
	midjourneyTask.Status = originTask.Status
	midjourneyTask.FailReason = originTask.FailReason
	midjourneyTask.Action = originTask.Action
	midjourneyTask.Description = originTask.Description
	midjourneyTask.Prompt = originTask.Prompt
	if originTask.Buttons != "" {
		var buttons []dto.ActionButton
		err := common.Unmarshal([]byte(originTask.Buttons), &buttons)
		if err == nil {
			midjourneyTask.Buttons = buttons
		}
	}
	if originTask.VideoUrls != "" {
		var videoUrls []dto.ImgUrls
		err := common.Unmarshal([]byte(originTask.VideoUrls), &videoUrls)
		if err == nil {
			midjourneyTask.VideoUrls = videoUrls
		}
	}
	if originTask.Properties != "" {
		var properties dto.Properties
		err := common.Unmarshal([]byte(originTask.Properties), &properties)
		if err == nil {
			midjourneyTask.Properties = &properties
		}
	}
	return
}

func validateMidjourneyJSONRequest(c *gin.Context) *dto.MidjourneyResponse {
	if !common.IsJSONMediaType(common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type"))) {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "invalid_content_type")
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "bind_request_body_failed")
	}
	rawBody, err := storage.Bytes()
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "bind_request_body_failed")
	}
	if err := common.ValidateJSONNoDuplicateOrFoldedKeys(rawBody, []string{
		"taskId", "customId", "action", "index", "content", "prompt",
		"notifyHook", "accountFilter", "sourceBase64", "targetBase64",
		"maskBase64", "base64", "base64Array", "state", "mode",
	}); err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "bind_request_body_failed")
	}
	return nil
}

func RelaySwapFace(c *gin.Context, info *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	if mjErr := validateMidjourneyJSONRequest(c); mjErr != nil {
		return mjErr
	}
	var swapFaceRequest dto.SwapFaceRequest
	err := common.UnmarshalBodyReusable(c, &swapFaceRequest)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "bind_request_body_failed")
	}

	info.InitChannelMeta(c)

	if swapFaceRequest.SourceBase64 == "" || swapFaceRequest.TargetBase64 == "" {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "sour_base64_and_target_base64_is_required")
	}
	modelName := service.CovertMjpActionToModelName(constant.MjActionSwapFace)

	priceData, err := helper.ModelPriceHelperPerCall(c, info)
	if err != nil {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: err.Error(),
		}
	}

	// R2-018: Authoritative balance/payer check (Personal / Owner Self-Use / Team)
	// is enforced transactionally in service.PrepareMidjourneyTaskBilling below.
	requestURL, pathErr := canonicalMjUpstreamPath(relayconstant.RelayModeSwapFace, "")
	if pathErr != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "invalid_midjourney_path")
	}
	baseURL := strings.TrimRight(c.GetString("base_url"), "/")
	fullRequestURL := fmt.Sprintf("%s%s", baseURL, requestURL)
	midjourneyTask := &model.Midjourney{
		UserId:     info.UserId,
		Action:     constant.MjActionSwapFace,
		Prompt:     "InsightFace",
		PromptEn:   "",
		State:      "",
		SubmitTime: info.StartTime.UnixNano() / int64(time.Millisecond),
		StartTime:  time.Now().UnixNano() / int64(time.Millisecond),
		FinishTime: 0,
		ImageUrl:   "",
		Status:     "",
		Progress:   "0%",
		FailReason: "",
		ChannelId:  c.GetInt("channel_id"),
		ChannelKey: common.GetContextKeyString(c, constant.ContextKeyChannelKey),
	}
	billingPrepared, billingErr := service.PrepareMidjourneyTaskBilling(
		info,
		midjourneyTask,
		priceData.Quota,
		true,
		c,
	)
	if billingErr != nil {
		if errors.Is(billingErr, model.ErrBillingWalletInsufficient) {
			return &dto.MidjourneyResponse{Code: 4, Description: "quota_not_enough"}
		}
		if errors.Is(billingErr, model.ErrBillingTokenInsufficient) {
			return &dto.MidjourneyResponse{Code: 4, Description: "token_quota_not_enough"}
		}
		return service.MidjourneyErrorWrapper(constant.MjRequestError, billingErr.Error())
	}
	billingApplied := false
	upstreamAcceptedBillable := false
	defer func() {
		// R4-021 / R6-010: Once upstream accepted or returned an ambiguous outcome
		// for a billable job, transition out of BillingReserved instead of releasing
		// or leaving reference_id=0 eligible for lease-expiry auto-refund.
		if !billingApplied {
			if upstreamAcceptedBillable {
				service.SettleAmbiguousMidjourneyTaskBilling(midjourneyTask, priceData.Quota)
			} else {
				service.ReleaseMidjourneyTaskBilling(midjourneyTask)
			}
		}
	}()
	service.RequestPolicy(c).BeginAttempt(&model.Channel{Id: c.GetInt("channel_id")}, info.UsingGroup)
	mjResp, _, err := service.DoMidjourneyHttpRequest(c, time.Second*60, fullRequestURL)
	if err != nil {
		service.RecordMidjourneyPolicyResponse(c, mjResp, err)
		if priceData.Quota > 0 && isAmbiguousMidjourneySubmitError(mjResp, err) {
			// Same as the ordinary submit: the upstream may have accepted this job, so keep the
			// charge and leave a task row and a consume log to reconcile. Returning here without
			// them would take the money and leave nothing to look up or refund.
			upstreamAcceptedBillable = true
			midjourneyTask.Code = mjResp.Response.Code
			midjourneyTask.Description = mjResp.Response.Description
			midjourneyTask.TrafficExcluded = true
			midjourneyTask.Status, midjourneyTask.Progress = "AMBIGUOUS", "100%"
			midjourneyTask.FailReason = "ambiguous_upstream_submit"
			if insertErr := midjourneyTask.Insert(); insertErr != nil {
				return &dto.MidjourneyResponse{Code: 4, Description: "insert_midjourney_task_failed"}
			}
			var settleErr error
			billingApplied, settleErr = service.SettleMidjourneyTaskBilling(info, midjourneyTask, billingPrepared)
			if settleErr != nil {
				common.SysLog(common.LogText("error settling Midjourney quota: %s", settleErr.Error()))
			}
			if billingApplied {
				recordMidjourneyCharge(c, info, midjourneyTask, priceData)
			}
		}
		return &mjResp.Response
	}
	midjResponse := &mjResp.Response
	billingApplied, upstreamAcceptedBillable, err = persistMidjourneySubmission(c, info, midjourneyTask, mjResp, billingPrepared && midjResponse.Code != 21, priceData.Quota)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "insert_midjourney_task_failed")
	}
	if service.RecordMidjourneyPolicyResponse(c, mjResp, nil) {
		service.MarkRequestPolicySuccess(c, nil)
	}
	if billingApplied {
		billingChannelId := midjourneyTask.GetBillingChannelId()
		tokenName := c.GetString("token_name")
		logContent := []*common.Message{common.NewMessage("Model fixed price {{model_price}}, group ratio {{group_ratio}}, action {{action}}", map[string]any{
			"model_price": fmt.Sprintf("%.2f", priceData.ModelPrice),
			"group_ratio": fmt.Sprintf("%.2f", priceData.GroupRatioInfo.GroupRatio),
			"action":      constant.MjActionSwapFace,
		})}
		other := service.GenerateMjOtherInfo(info, priceData)
		service.AppendRelayLogAdminInfo(c, info, other)
		model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
			ChannelId: billingChannelId,
			ModelName: modelName,
			TokenName: tokenName,
			Quota:     midjourneyTask.Quota,
			Content:   logContent,
			TokenId:   midjourneyTask.TokenId,
			Group:     info.UsingGroup,
			Other:     other,
		})
		if midjourneyTask.Status == model.TaskStatusFailure && midjourneyTask.Quota > 0 {
			service.RefundMidjourneyQuota(c, midjourneyTask, "Composition failed")
		}
	}
	c.Writer.WriteHeader(mjResp.StatusCode)
	respBody, err := common.Marshal(midjResponse)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "unmarshal_response_body_failed")
	}
	_, err = io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "copy_response_body_failed")
	}
	return nil
}

func midjourneyLookupError(err error) *dto.MidjourneyResponse {
	if errors.Is(err, model.ErrAmbiguousMidjourneyID) {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, err.Error())
	}
	return &dto.MidjourneyResponse{Code: 4, Description: "database_error"}
}

func RelayMidjourneyTaskImageSeed(c *gin.Context) *dto.MidjourneyResponse {
	taskId := c.Param("id")
	userId := c.GetInt("id")
	originTask, err := model.GetByMJId(userId, taskId)
	if err != nil {
		return midjourneyLookupError(err)
	}
	if originTask == nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_no_found")
	}
	channel, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "get_channel_info_failed")
	}
	if channel.Status != common.ChannelStatusEnabled {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, i18n.T(c, i18n.MsgRelayTaskChannelDisabled))
	}
	key, keyErr := service.ResolveTaskChannelPollKey(channel, originTask.ChannelKey)
	if keyErr != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, keyErr.Error())
	}
	common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, channel.GetOtherSettings())
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, channel.GetParamOverride())
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, channel.GetHeaderOverride())
	c.Set("channel_id", originTask.ChannelId)

	requestURL, pathErr := canonicalMjUpstreamPath(relayconstant.RelayModeMidjourneyTaskImageSeed, originTask.MjId)
	if pathErr != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "invalid_midjourney_path")
	}
	fullRequestURL := fmt.Sprintf("%s%s", strings.TrimRight(channel.GetBaseURL(), "/"), requestURL)
	midjResponseWithStatus, _, err := service.DoMidjourneyHttpRequest(c, time.Second*30, fullRequestURL)
	if err != nil {
		return &midjResponseWithStatus.Response
	}
	midjResponse := &midjResponseWithStatus.Response
	respBody, err := common.Marshal(midjResponse)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "unmarshal_response_body_failed")
	}
	statusCode := midjResponseWithStatus.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	service.IOCopyBytesGracefully(c, &http.Response{
		StatusCode: statusCode,
		Header: http.Header{
			"Content-Type": []string{"application/json"},
		},
	}, respBody)
	return nil
}

func RelayMidjourneyTask(c *gin.Context, relayMode int) *dto.MidjourneyResponse {
	userId := c.GetInt("id")
	var err error
	var respBody []byte
	switch relayMode {
	case relayconstant.RelayModeMidjourneyTaskFetch:
		taskId := c.Param("id")
		originTask, err := model.GetByMJId(userId, taskId)
		if err != nil {
			return midjourneyLookupError(err)
		}
		if originTask == nil {
			return &dto.MidjourneyResponse{
				Code:        4,
				Description: "task_no_found",
			}
		}
		midjourneyTask := coverMidjourneyTaskDto(c, originTask)
		respBody, err = common.Marshal(midjourneyTask)
		if err != nil {
			return &dto.MidjourneyResponse{
				Code:        4,
				Description: "unmarshal_response_body_failed",
			}
		}
	case relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		var condition = struct {
			IDs []string `json:"ids"`
		}{}
		err = common.UnmarshalBodyReusable(c, &condition)
		if err != nil {
			return &dto.MidjourneyResponse{
				Code:        4,
				Description: "do_request_failed",
			}
		}
		var tasks []dto.MidjourneyDto
		if len(condition.IDs) != 0 {
			originTasks, err := model.LookupMidjourneyJobs(userId, condition.IDs)
			if err != nil {
				return midjourneyLookupError(err)
			}
			for _, originTask := range originTasks {
				midjourneyTask := coverMidjourneyTaskDto(c, originTask)
				tasks = append(tasks, midjourneyTask)
			}
		}
		if tasks == nil {
			tasks = make([]dto.MidjourneyDto, 0)
		}
		respBody, err = common.Marshal(tasks)
		if err != nil {
			return &dto.MidjourneyResponse{
				Code:        4,
				Description: "unmarshal_response_body_failed",
			}
		}
	}

	c.Writer.Header().Set("Content-Type", "application/json")

	_, err = io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		logger.LogError(c, common.LogText("midjourney copy response body failed: %s", err.Error()))
	}
	return nil
}

func RelayMidjourneySubmit(c *gin.Context, relayInfo *relaycommon.RelayInfo) *dto.MidjourneyResponse {
	if mjErr := validateMidjourneyJSONRequest(c); mjErr != nil {
		return mjErr
	}
	consumeQuota := true
	var midjRequest dto.MidjourneyRequest
	err := common.UnmarshalBodyReusable(c, &midjRequest)
	if err != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "bind_request_body_failed")
	}

	relayInfo.InitChannelMeta(c)

	originRelayMode := relayInfo.RelayMode
	if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyAction { // midjourney plus，需要从customId中获取任务信息
		mjErr := service.CoverPlusActionToNormalAction(&midjRequest)
		if mjErr != nil {
			return mjErr
		}
		relayInfo.RelayMode = relayconstant.RelayModeMidjourneyChange
	}
	if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyVideo {
		midjRequest.Action = constant.MjActionVideo
	}

	if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyImagine { //绘画任务，此类任务可重复
		if midjRequest.Prompt == "" {
			return service.MidjourneyErrorWrapper(constant.MjRequestError, "prompt_is_required")
		}
		midjRequest.Action = constant.MjActionImagine
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyDescribe { //按图生文任务，此类任务可重复
		midjRequest.Action = constant.MjActionDescribe
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyEdits { //编辑任务，此类任务可重复
		midjRequest.Action = constant.MjActionEdits
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyShorten { //缩短任务，此类任务可重复，plus only
		midjRequest.Action = constant.MjActionShorten
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyBlend { //绘画任务，此类任务可重复
		midjRequest.Action = constant.MjActionBlend
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyUpload { //绘画任务，此类任务可重复
		midjRequest.Action = constant.MjActionUpload
	} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneySimpleChange ||
		relayInfo.RelayMode == relayconstant.RelayModeMidjourneyChange ||
		relayInfo.RelayMode == relayconstant.RelayModeMidjourneyModal ||
		relayInfo.RelayMode == relayconstant.RelayModeMidjourneyVideo ||
		midjRequest.TaskId != "" { //放大、变换任务，此类任务，如果重复且已有结果，远端api会直接返回最终结果
		mjId := ""
		if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyChange {
			if midjRequest.TaskId == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_id_is_required")
			} else if midjRequest.Action == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "action_is_required")
			} else if midjRequest.Index == 0 {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "index_is_required")
			}
			//action = midjRequest.Action
			mjId = midjRequest.TaskId
		} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneySimpleChange {
			if midjRequest.Content == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "content_is_required")
			}
			params := service.ConvertSimpleChangeParams(midjRequest.Content)
			if params == nil {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "content_parse_failed")
			}
			mjId = params.TaskId
			midjRequest.TaskId = params.TaskId
			midjRequest.Action = params.Action
			midjRequest.Index = params.Index
		} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyModal {
			if midjRequest.TaskId == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_id_is_required")
			}
			mjId = midjRequest.TaskId
			midjRequest.Action = constant.MjActionModal
		} else if relayInfo.RelayMode == relayconstant.RelayModeMidjourneyVideo {
			if midjRequest.TaskId == "" {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_id_is_required")
			}
			mjId = midjRequest.TaskId
		} else {
			mjId = midjRequest.TaskId
		}

		originTask, err := model.GetByMJId(relayInfo.UserId, mjId)
		if err != nil {
			return midjourneyLookupError(err)
		}
		if originTask == nil {
			return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_not_found")
		} else { //原任务的Status=SUCCESS，则可以做放大UPSCALE、变换VARIATION等动作，此时必须使用原来的请求地址才能正确处理
			if setting.GetMjActionCheckSuccessEnabled() {
				if originTask.Status != "SUCCESS" && relayInfo.RelayMode != relayconstant.RelayModeMidjourneyModal {
					return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_status_not_success")
				}
			}
			channel, err := model.GetChannelById(originTask.ChannelId, true)
			if err != nil {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, "get_channel_info_failed")
			}
			if channel.Status != common.ChannelStatusEnabled {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, i18n.T(c, i18n.MsgRelayTaskChannelDisabled))
			}
			// R9-04: Enforce current group/model authorization and re-resolve
			// "auto" group for the origin channel before reusing it (mirroring R8-05).
			actionModelName := service.CovertMjpActionToModelName(midjRequest.Action)
			if actionModelName != "" && relayInfo != nil {
				if relayInfo.TokenGroup == "auto" || relayInfo.UsingGroup == "auto" {
					return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_channel_forbidden")
				}
				effectiveGroup := relayInfo.UsingGroup
				if effectiveGroup == "" {
					effectiveGroup = relayInfo.TokenGroup
				}
				if effectiveGroup == "" ||
					!service.SelectedBillingGroupAllowed(c, effectiveGroup, actionModelName) ||
					!model.IsChannelEnabledForGroupModel(effectiveGroup, actionModelName, channel.Id) {
					return service.MidjourneyErrorWrapper(constant.MjRequestError, "task_channel_forbidden")
				}
			}
			key, keyErr := service.ResolveTaskChannelPollKey(channel, originTask.ChannelKey)
			if keyErr != nil {
				return service.MidjourneyErrorWrapper(constant.MjRequestError, keyErr.Error())
			}
			channelSetting := channel.GetSetting()
			channelOtherSettings := channel.GetOtherSettings()
			common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)
			common.SetContextKey(c, constant.ContextKeyChannelKey, key)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())
			common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, channelSetting)
			common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, channelOtherSettings)
			common.SetContextKey(c, constant.ContextKeyChannelParamOverride, channel.GetParamOverride())
			common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, channel.GetHeaderOverride())
			c.Set("base_url", channel.GetBaseURL())
			c.Set("channel_id", originTask.ChannelId)
			if relayInfo != nil {
				relayInfo.ChannelId = originTask.ChannelId
				relayInfo.ChannelBaseUrl = channel.GetBaseURL()
				relayInfo.ChannelType = channel.Type
				relayInfo.ApiKey = key
				relayInfo.ChannelSetting = channelSetting
				relayInfo.ChannelOtherSettings = channelOtherSettings
			}
			logger.LogDebug(c, "Midjourney action uses origin channel: id=%s, base_url=%s", strconv.Itoa(originTask.ChannelId), channel.GetBaseURL())
		}
		midjRequest.Prompt = originTask.Prompt

		//if channelType == common.ChannelTypeMidjourneyPlus {
		//	// plus
		//} else {
		//	// 普通版渠道
		//
		//}
	}

	if shouldSkipMidjourneyQuota(originRelayMode, midjRequest.Action) {
		consumeQuota = false
	}

	//baseURL := common.ChannelBaseURLs[channelType]
	requestURL, pathErr := canonicalMjUpstreamPath(originRelayMode, "")
	if pathErr != nil {
		return service.MidjourneyErrorWrapper(constant.MjRequestError, "invalid_midjourney_path")
	}

	baseURL := strings.TrimRight(c.GetString("base_url"), "/")

	//midjRequest.NotifyHook = "http://127.0.0.1:3000/mj/notify"

	fullRequestURL := fmt.Sprintf("%s%s", baseURL, requestURL)

	priceData, err := helper.ModelPriceHelperPerCall(c, relayInfo)
	if err != nil {
		return &dto.MidjourneyResponse{
			Code:        4,
			Description: err.Error(),
		}
	}

	// R2-018: Authoritative balance/payer check (Personal / Owner Self-Use / Team)
	// is enforced transactionally in service.PrepareMidjourneyTaskBilling below.
	midjourneyTask := &model.Midjourney{
		UserId:     relayInfo.UserId,
		Action:     midjRequest.Action,
		Prompt:     midjRequest.Prompt,
		PromptEn:   "",
		State:      "",
		SubmitTime: time.Now().UnixNano() / int64(time.Millisecond),
		StartTime:  0,
		FinishTime: 0,
		ImageUrl:   "",
		Status:     "",
		Progress:   "0%",
		FailReason: "",
		ChannelId:  c.GetInt("channel_id"),
		ChannelKey: common.GetContextKeyString(c, constant.ContextKeyChannelKey),
	}
	billingPrepared, billingErr := service.PrepareMidjourneyTaskBilling(relayInfo, midjourneyTask, priceData.Quota, consumeQuota, c)
	if billingErr != nil {
		if errors.Is(billingErr, model.ErrBillingWalletInsufficient) {
			return &dto.MidjourneyResponse{Code: 4, Description: "quota_not_enough"}
		}
		if errors.Is(billingErr, model.ErrBillingTokenInsufficient) {
			return &dto.MidjourneyResponse{Code: 4, Description: "token_quota_not_enough"}
		}
		return service.MidjourneyErrorWrapper(constant.MjRequestError, billingErr.Error())
	}
	billingApplied := false
	upstreamAcceptedBillable := false
	defer func() {
		// R4-021 / R6-010: Never auto-refund (or leave in BillingReserved) after
		// upstream accepted or returned an ambiguous outcome for a billable submit.
		if !billingApplied {
			if upstreamAcceptedBillable {
				service.SettleAmbiguousMidjourneyTaskBilling(midjourneyTask, priceData.Quota)
			} else {
				service.ReleaseMidjourneyTaskBilling(midjourneyTask)
			}
		}
	}()
	service.RequestPolicy(c).BeginAttempt(&model.Channel{Id: c.GetInt("channel_id")}, relayInfo.UsingGroup)
	midjResponseWithStatus, responseBody, err := service.DoMidjourneyHttpRequest(c, time.Second*60, fullRequestURL)
	if err != nil {
		service.RecordMidjourneyPolicyResponse(c, midjResponseWithStatus, err)
		if consumeQuota && priceData.Quota > 0 && isAmbiguousMidjourneySubmitError(midjResponseWithStatus, err) {
			upstreamAcceptedBillable = true
			midjourneyTask.Code = midjResponseWithStatus.Response.Code
			midjourneyTask.Description = midjResponseWithStatus.Response.Description
			midjourneyTask.TrafficExcluded = true
			midjourneyTask.Status, midjourneyTask.Progress = "AMBIGUOUS", "100%"
			midjourneyTask.FailReason = "ambiguous_upstream_submit"
			if insertErr := midjourneyTask.Insert(); insertErr != nil {
				return &dto.MidjourneyResponse{Code: 4, Description: "insert_midjourney_task_failed"}
			}
			var settleErr error
			billingApplied, settleErr = service.SettleMidjourneyTaskBilling(relayInfo, midjourneyTask, billingPrepared)
			if settleErr != nil {
				common.SysLog(common.LogText("error settling Midjourney quota: %s", settleErr.Error()))
			}
			if billingApplied {
				recordMidjourneyCharge(c, relayInfo, midjourneyTask, priceData)
			}
		}
		return &midjResponseWithStatus.Response
	}
	midjResponse := &midjResponseWithStatus.Response

	// 文档：https://github.com/novicezk/midjourney-proxy/blob/main/docs/api.md
	//1-提交成功
	// 21-任务已存在（处理中或者有结果了） {"code":21,"description":"任务已存在","result":"0741798445574458","properties":{"status":"SUCCESS","imageUrl":"https://xxxx"}}
	// 22-排队中 {"code":22,"description":"排队中，前面还有1个任务","result":"0741798445574458","properties":{"numberOfQueues":1,"discordInstanceId":"1118138338562560102"}}
	// 23-队列已满，请稍后再试 {"code":23,"description":"队列已满，请稍后尝试","result":"14001929738841620","properties":{"discordInstanceId":"1118138338562560102"}}
	// 24-prompt包含敏感词 {"code":24,"description":"可能包含敏感词","properties":{"promptEn":"nude body","bannedWord":"nude"}}
	// other: 提交错误，description为错误描述
	if midjResponse.Code == 3 {
		//无实例账号自动禁用渠道（No available account instance）
		channel, err := model.GetChannelById(midjourneyTask.ChannelId, true)
		if err != nil {
			common.SysLog(common.LogText("get_channel_null: %s", err.Error()))
		}
		if channel != nil && channel.GetAutoBan() && common.GetAutomaticDisableChannelEnabled() {
			if model.UpdateChannelStatus(midjourneyTask.ChannelId, "", common.ChannelStatusManuallyDisabled, "No available account instance") {
				service.CloseActiveWebSocketsForChannel(midjourneyTask.ChannelId, service.ChannelDisabledCloseReason)
				service.RequestPolicy(c).AddEvent(service.PolicyEvent{ChannelID: midjourneyTask.ChannelId, Decision: service.PolicyDecision{Action: "stop", Reason: "task_failed", Source: "upstream"}, Health: "channel_disable_requested"})
			}
		}
	}
	// Code 21 reuses an existing job, so only the original submission pays.
	billingApplied, upstreamAcceptedBillable, err = persistMidjourneySubmission(c, relayInfo, midjourneyTask, midjResponseWithStatus, billingPrepared && midjResponse.Code != 21, priceData.Quota)
	if err != nil {
		return &dto.MidjourneyResponse{Code: 4, Description: "insert_midjourney_task_failed"}
	}
	// Preserve top-level provider extensions and the array-valued upload
	// result. Only the delivery properties may have changed under the job lock.
	providerStatus := gjson.GetBytes(responseBody, "properties.status").Str
	if midjourneyTask.Action == constant.MjActionUpload && midjourneyTask.Status == model.TaskStatusFailure {
		responseBody = rewriteMidjourneyResponseCode(responseBody, 1, constant.MjRequestError)
	}
	if midjourneyTask.Status == model.TaskStatusFailure || (midjourneyTask.Action != constant.MjActionUpload && (midjourneyTask.Status == model.TaskStatusSuccess ||
		providerStatus == model.TaskStatusSuccess || providerStatus == model.TaskStatusFailure)) {
		responseBody, err = sjson.SetBytes(responseBody, "properties", midjResponse.Properties)
		if err != nil {
			return service.MidjourneyErrorWrapper(constant.MjRequestError, "unmarshal_response_body_failed")
		}
	}
	if midjResponse.Code == 21 && midjRequest.Action != constant.MjActionInPaint && midjRequest.Action != constant.MjActionCustomZoom {
		responseBody = rewriteMidjourneyResponseCode(responseBody, 21, 1)
	}
	if service.RecordMidjourneyPolicyResponse(c, midjResponseWithStatus, nil) {
		service.MarkRequestPolicySuccess(c, nil)
	}
	if billingApplied {
		recordMidjourneyCharge(c, relayInfo, midjourneyTask, priceData)
		if midjourneyTask.Status == model.TaskStatusFailure && midjourneyTask.Quota > 0 {
			service.RefundMidjourneyQuota(c, midjourneyTask, "Composition failed")
		}
	}

	if midjResponse.Code == 22 { //22-排队中，说明任务已存在
		//修改返回值
		responseBody = rewriteMidjourneyResponseCode(responseBody, 22, 1)
	}
	//resp.Body = io.NopCloser(bytes.NewBuffer(responseBody))
	bodyReader := io.NopCloser(bytes.NewBuffer(responseBody))

	//for k, v := range resp.Header {
	//	c.Writer.Header().Set(k, v[0])
	//}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(midjResponseWithStatus.StatusCode)

	_, err = io.Copy(c.Writer, bodyReader)
	if err != nil {
		logger.LogError(c, common.LogText("midjourney copy response body failed: %s", err.Error()))
	}
	if closeErr := bodyReader.Close(); closeErr != nil {
		logger.LogError(c, common.LogText("midjourney close response body failed: %s", closeErr.Error()))
	}
	return nil
}

// persistMidjourneySubmission returns whether billing was applied and whether
// a reservation must be kept on error. A rejected response can carry an ID
// (notably code 23), but it did not create a pollable job.
func persistMidjourneySubmission(c *gin.Context, info *relaycommon.RelayInfo, task *model.Midjourney, resp *dto.MidjourneyResponseWithStatusCode, bill bool, quota int) (bool, bool, error) {
	result := resp.Response
	accepted := resp.StatusCode == http.StatusOK && model.AcceptedMidjourneyCode(result.Code)
	// A declared rejection (e.g. queue full) can carry the ID of a different job.
	ambiguous := operation_setting.IsAmbiguousTimeoutStatusCode(resp.StatusCode) && quota > 0 && (result.Code == 0 || model.AcceptedMidjourneyCode(result.Code))
	trackedTimeout := service.MidjourneyTimeoutWithJob(resp)
	if !accepted && !ambiguous && !trackedTimeout {
		return false, false, nil
	}
	task.Code, task.MjId, task.Description = result.Code, strings.TrimSpace(result.Result), result.Description
	if ambiguous && !trackedTimeout {
		// No accepted job identity. Only the HTTP failure is measurable.
		task.TrafficExcluded = true
		task.MjId = ""
		task.Status, task.Progress = "AMBIGUOUS", "100%"
		task.FailReason = "ambiguous_upstream_submit"
	} else if !bill {
		_, _ = service.PrepareMidjourneyTaskBilling(info, task, 0, false)
	}
	if accepted || trackedTimeout {
		properties, _ := result.Properties.(map[string]any)
		status, _ := properties["status"].(string)
		if task.Action == constant.MjActionUpload && task.Code == 1 && status != model.TaskStatusFailure {
			urls, _ := common.Marshal(resp.UploadURLs)
			task.Properties = string(urls)
			status = model.TaskStatusSuccess
			if !task.HasDelivery() {
				status = model.TaskStatusFailure
			}
		}
		if status == model.TaskStatusSuccess {
			if task.Action == constant.MjActionDescribe || task.Action == constant.MjActionShorten {
				task.PromptEn, _ = properties["promptEn"].(string)
				var text dto.Properties
				text.FinalPrompt, _ = properties["finalPrompt"].(string)
				text.FinalZhPrompt, _ = properties["finalZhPrompt"].(string)
				encoded, _ := common.Marshal(text)
				task.Properties = string(encoded)
			}
			task.ImageUrl, _ = properties["imageUrl"].(string)
			task.VideoUrl, _ = properties["videoUrl"].(string)
			if urls, ok := properties["videoUrls"].([]any); ok {
				encoded, _ := common.Marshal(urls)
				task.VideoUrls = string(encoded)
			}
		}
		if task.MjId == "" && (status != model.TaskStatusSuccess || !task.HasDelivery()) {
			status = model.TaskStatusFailure
		}
		if status == model.TaskStatusFailure || status == model.TaskStatusSuccess && task.HasDelivery() {
			task.Status, task.Progress = status, "100%"
			task.FinishTime = time.Now().UnixMilli()
			task.StartTime = task.FinishTime
			if status == model.TaskStatusFailure {
				task.FailReason, _ = properties["failReason"].(string)
				if task.FailReason == "" && task.MjId == "" {
					task.FailReason = "Composition failed"
				}
			}
		} else {
			task.ImageUrl, task.VideoUrl, task.VideoUrls = "", "", ""
		}
	}
	keepCharge := task.BillingChargePending && quota > 0
	completed, err := task.InsertSubmission()
	if err != nil {
		return false, keepCharge, err
	}
	if accepted || trackedTimeout {
		projectMidjourneyDelivery(&resp.Response, task)
	}
	service.CompleteMidjourneyDeliveries(c, completed, "Composition failed")
	if task.Id == 0 {
		return false, false, nil
	}
	service.RecordMidjourneyTraffic(task)
	applied, err := service.SettleMidjourneyTaskBilling(info, task, task.BillingChargePending)
	if err != nil {
		common.SysLog(common.LogText("error settling Midjourney quota: %s", err.Error()))
	}
	return applied, keepCharge, nil
}

// Project the committed result in the submission envelope, including for
// swap-face. A contradictory replay must not leak its image or failure reason.
func projectMidjourneyDelivery(response *dto.MidjourneyResponse, task *model.Midjourney) {
	properties, _ := response.Properties.(map[string]any)
	terminal := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	if !terminal && properties["status"] != model.TaskStatusSuccess && properties["status"] != model.TaskStatusFailure {
		return
	}
	if properties == nil {
		properties = make(map[string]any)
		response.Properties = properties
	}
	for _, key := range []string{"status", "failReason", "imageUrl", "videoUrl", "videoUrls"} {
		delete(properties, key)
	}
	if task.Action == constant.MjActionDescribe || task.Action == constant.MjActionShorten {
		for _, key := range []string{"promptEn", "finalPrompt", "finalZhPrompt"} {
			delete(properties, key)
		}
		if task.Status == model.TaskStatusSuccess {
			if task.PromptEn != "" {
				properties["promptEn"] = task.PromptEn
			}
			var text dto.Properties
			if common.UnmarshalJsonStr(task.Properties, &text) == nil {
				if text.FinalPrompt != "" {
					properties["finalPrompt"] = text.FinalPrompt
				}
				if text.FinalZhPrompt != "" {
					properties["finalZhPrompt"] = text.FinalZhPrompt
				}
			}
		}
	}
	if !terminal {
		return
	}
	properties["status"] = task.Status
	if task.Status == model.TaskStatusFailure {
		if task.FailReason != "" {
			properties["failReason"] = task.FailReason
		}
		return
	}
	if task.ImageUrl != "" {
		properties["imageUrl"] = task.ImageUrl
	}
	if task.VideoUrl != "" {
		properties["videoUrl"] = task.VideoUrl
	}
	var urls []dto.ImgUrls
	if task.VideoUrls != "" && common.UnmarshalJsonStr(task.VideoUrls, &urls) == nil {
		properties["videoUrls"] = urls
	}
}

func recordMidjourneyCharge(c *gin.Context, info *relaycommon.RelayInfo, task *model.Midjourney, price hosttypes.PriceData) {
	channelID := task.GetBillingChannelId()
	content := []*common.Message{common.NewMessage("Model fixed price {{model_price}}, group ratio {{group_ratio}}, action {{action}}, ID {{id}}", map[string]any{
		"model_price": fmt.Sprintf("%.2f", price.ModelPrice),
		"group_ratio": fmt.Sprintf("%.2f", price.GroupRatioInfo.GroupRatio),
		"action":      task.Action,
		"id":          task.MjId,
	})}
	other := service.GenerateMjOtherInfo(info, price)
	service.AppendRelayLogAdminInfo(c, info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: channelID,
		ModelName: service.CovertMjpActionToModelName(task.Action),
		TokenName: c.GetString("token_name"),
		Quota:     task.Quota,
		Content:   content,
		TokenId:   task.TokenId,
		Group:     info.UsingGroup,
		Other:     other,
	})
}

type taskChangeParams struct {
	ID     string
	Action string
	Index  int
}

func canonicalMjUpstreamPath(relayMode int, taskID string) (string, error) {
	switch relayMode {
	case relayconstant.RelayModeMidjourneyAction:
		return "/mj/submit/action", nil
	case relayconstant.RelayModeMidjourneyShorten:
		return "/mj/submit/shorten", nil
	case relayconstant.RelayModeMidjourneyModal:
		return "/mj/submit/modal", nil
	case relayconstant.RelayModeMidjourneyImagine:
		return "/mj/submit/imagine", nil
	case relayconstant.RelayModeMidjourneyChange:
		return "/mj/submit/change", nil
	case relayconstant.RelayModeMidjourneySimpleChange:
		return "/mj/submit/simple-change", nil
	case relayconstant.RelayModeMidjourneyDescribe:
		return "/mj/submit/describe", nil
	case relayconstant.RelayModeMidjourneyBlend:
		return "/mj/submit/blend", nil
	case relayconstant.RelayModeMidjourneyEdits:
		return "/mj/submit/edits", nil
	case relayconstant.RelayModeMidjourneyVideo:
		return "/mj/submit/video", nil
	case relayconstant.RelayModeSwapFace:
		return "/mj/insight-face/swap", nil
	case relayconstant.RelayModeMidjourneyUpload:
		return "/mj/submit/upload-discord-images", nil
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		trimmed := strings.TrimSpace(taskID)
		if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, "/\\?#%") {
			return "", errors.New("invalid midjourney task id")
		}
		return "/mj/task/" + url.PathEscape(trimmed) + "/image-seed", nil
	default:
		return "", fmt.Errorf("unsupported midjourney relay mode: %d", relayMode)
	}
}
