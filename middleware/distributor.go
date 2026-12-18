package middleware

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type ModelRequest struct {
	Model string `json:"model"`
	Group string `json:"group,omitempty"`
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		var channel *model.Channel
		var retryParam *service.RetryParam
		var selectErr *service.ChannelSelectError
		defer func() {
			if c.Writer.Status() >= 400 {
				service.RecordRequestPolicyTermination(c, types.NewErrorWithStatusCode(errors.New("request rejected"), types.ErrorCodeInvalidRequest, c.Writer.Status(), types.ErrOptionWithSkipRetry()))
			}
		}()
		constraints := service.GetChannelConstraints(c)
		constraints.AddFilter(taskdto.ChannelFilter{
			Kind:        taskdto.FilterRequestPath,
			RequestPath: c.Request.URL.Path,
		})
		service.AppendTaskPluginIdentityFilter(c, c.GetString("expected_task_plugin_key"))
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		if err != nil {
			status, msg := safeBodyReadError(c, "distributor.get_model_request", err)
			abortWithOpenAiMessage(c, status, i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": msg}))
			return
		}
		if modelRequest.Model != "" {
			if err := relaycommon.ValidateClientModelName(modelRequest.Model); err != nil {
				abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
				return
			}
		}
		checkModelPolicy := shouldSelectChannel || (c.Request.Method == http.MethodPost && modelRequest.Model != "")
		if checkModelPolicy && !model.CatalogModelCallable(modelRequest.Model) {
			abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorModelShelved))
			return
		}
		_, pinned, _ := constraints.ResolvedPin()
		// R7-06: Always enforce token model limits regardless of channel pinning
		// (including PinSourceOriginTask) so pinned task/plugin requests cannot
		// bypass API key model allowlists.
		if checkModelPolicy {
			modelLimitEnable := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
			if modelLimitEnable {
				s, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
				if !ok {
					// token model limit is empty, all models are not allowed
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
					return
				}
				var tokenModelLimit map[string]bool
				tokenModelLimit, ok = s.(map[string]bool)
				if !ok {
					tokenModelLimit = map[string]bool{}
				}
				if !TokenModelLimitAllows(tokenModelLimit, modelRequest.Model) {
					abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": modelRequest.Model}))
					return
				}
			}
		}
		if !pinned {
			if shouldSelectChannel {
				if modelRequest.Model == "" {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorModelNameRequired))
					return
				}
			}
		}
		if pinned || shouldSelectChannel {
			usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
			retryParam = &service.RetryParam{
				Ctx:              c,
				ModelName:        modelRequest.Model,
				TokenGroup:       usingGroup,
				RequestPath:      c.Request.URL.Path,
				Retry:            common.GetPointer(0),
				UseCostRetryPlan: true,
			}
			directEndpointSelection := false
			directAffinityUsed := false
			directAffinityGroup := ""
			if value, exists := c.Get(contextKeyTaskPluginEndpointSelection); exists && !pinned {
				if selected, ok := value.(taskPluginEndpointSelection); ok && selected.Model == modelRequest.Model && selected.Channel != nil && selected.Channel.Status == common.ChannelStatusEnabled {
					if matches, _ := model.ChannelSatisfiesFilters(selected.Channel, modelRequest.Model, constraints.Filters); matches {
						channel = selected.Channel
						directEndpointSelection = true
						directAffinityUsed = selected.AffinityUsed
						directAffinityGroup = selected.AffinityGroup
					}
				}
			}
			if channel == nil {
				channel, _, selectErr = service.SelectChannelForRequest(c, modelRequest.Model, retryParam)
			} else if directEndpointSelection {
				if directAffinityUsed {
					affinityGroup := directAffinityGroup
					if affinityGroup == "" {
						affinityGroup = usingGroup
					}
					service.MarkChannelAffinityUsed(c, affinityGroup, channel.Id)
				}
				if err := retryParam.PrepareChannelRetryPlan(usingGroup); err != nil {
					service.RecordUnavailableTraffic(c, usingGroup, modelRequest.Model)
					logger.LogError(c, common.LogText("prepare channel retry plan failed for group=%s model=%s: %s", usingGroup, modelRequest.Model, err.Error()))
					abortWithOpenAiMessage(c, http.StatusServiceUnavailable, i18n.T(c, i18n.MsgRelayRetryGetChannelFailed, map[string]any{"Group": usingGroup, "Model": modelRequest.Model, "Error": "service temporarily unavailable"}), types.ErrorCodeGetChannelFailed)
					return
				}
				retryParam.StartChannelRetries(channel.Id)
			}
			if selectErr != nil {
				// A strict session with an unavailable binding returns a routing
				// 503 without an error code or NoAvailableChannel flag.
				if selectErr.StatusCode == http.StatusServiceUnavailable {
					service.RecordRouteMissTraffic(c, usingGroup, modelRequest.Model)
				}
				if selectErr.FilterKind == taskdto.FilterTaskPluginIdentity {
					service.LogTaskPluginChannelDecision(c, selectErr.Channel, modelRequest.Model, "channel_rejected", "identity_mismatch")
				}
				message := selectErr.Message
				if selectErr.NoAvailableChannel {
					message = noAvailableChannelMessage(c, usingGroup, modelRequest.Model)
				} else if selectErr.MessageID != "" {
					message = i18n.T(c, selectErr.MessageID, selectErr.Params)
				}
				abortWithOpenAiMessage(c, selectErr.StatusCode, message, selectErr.Code)
				return
			}
		}
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		if pinned || shouldSelectChannel {
			for {
				setupErr := SetupContextForSelectedChannel(c, channel, modelRequest.Model)
				if setupErr == nil {
					break
				}
				retry := service.RetryAfterChannelSetupFailure(c, channel, setupErr, retryParam)
				service.ProcessChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, "", channel.GetAutoBan()), setupErr, nil)
				if !retry {
					if types.IsChannelError(setupErr) || setupErr.GetErrorCode() == types.ErrorCodeGetChannelFailed {
						service.RecordUnavailableTraffic(c, retryParam.TokenGroup, modelRequest.Model)
					}
					abortWithOpenAiMessage(c, http.StatusServiceUnavailable, setupErr.Error(), setupErr.GetErrorCode())
					return
				}
				retryParam.IncreaseRetry()
				channel, _, selectErr = service.SelectChannelForRequest(c, modelRequest.Model, retryParam)
				if selectErr != nil || channel == nil {
					if selectErr == nil || selectErr.StatusCode == http.StatusServiceUnavailable {
						service.RecordUnavailableTraffic(c, retryParam.TokenGroup, modelRequest.Model)
					}
					if selectErr != nil && selectErr.MessageID != "" {
						message := i18n.T(c, selectErr.MessageID, selectErr.Params)
						abortWithOpenAiMessage(c, selectErr.StatusCode, message, selectErr.Code)
					} else {
						abortWithOpenAiMessage(c, http.StatusServiceUnavailable, setupErr.Error(), setupErr.GetErrorCode())
					}
					return
				}
			}
		} else {
			c.Set("original_model", modelRequest.Model)
		}
		c.Next()
		policy := service.RequestPolicy(c)
		if channel != nil && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest && (policy.Attempts == 0 || policy.Successful) {
			service.RecordChannelAffinity(c, channel.Id)
		}
	}
}

// noAvailableChannelMessage explains a 503 for a task-plugin-claimed model.
// The response tells the caller the model is plugin-claimed without naming the
// plugin; the candidate plugin keys go to the server log under the request id.
func noAvailableChannelMessage(c *gin.Context, group, modelName string) string {
	value, exists := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, ok := value.(jsplugin.PinnedPlugin)
	if exists && ok && pinned.Plugin != nil {
		keys := []string{pinned.Plugin.Meta.Key}
		if value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint); exists {
			if endpoint, ok := value.(jsplugin.PinnedEndpoint); ok && len(endpoint.Candidates) > 0 {
				keys = nil
				for _, candidate := range endpoint.Candidates {
					if candidate.Plugin != nil {
						keys = append(keys, candidate.Plugin.Meta.Key)
					}
				}
			}
		}
		logger.LogWarn(c, common.LogText("task_plugin subsystem=distribution event=no_available_channel group=%q model=%q plugins=%q reason=no_eligible_channel", group, modelName, strings.Join(keys, ",")))
		return i18n.T(c, i18n.MsgDistributorNoAvailableChannelTaskPlugin, map[string]any{"Group": group, "Model": modelName})
	}
	return i18n.T(c, i18n.MsgDistributorNoAvailableChannel, map[string]any{"Group": group, "Model": modelName})
}

// getModelFromRequest 从请求中读取模型信息
// 根据 Content-Type 自动处理：
// - application/json
// - application/x-www-form-urlencoded
// - multipart/form-data
func getModelFromRequest(c *gin.Context) (*ModelRequest, error) {
	if cached, exists := c.Get(contextKeyTaskPluginEndpointModel); exists {
		if modelRequest, ok := cached.(ModelRequest); ok {
			cachedRequest := modelRequest
			return &cachedRequest, nil
		}
	}
	mediaType := common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type"))
	if mediaType == gin.MIMEPOSTForm {
		return nil, errors.New("Content-Type must be application/json")
	}
	if common.IsJSONMediaType(mediaType) || mediaType != gin.MIMEMultipartPOSTForm {
		return getModelFromJSONBody(c)
	}

	var modelRequest ModelRequest
	err := common.UnmarshalBodyReusable(c, &modelRequest)
	if err != nil {
		return nil, err
	}
	return &modelRequest, nil
}

var billingSensitiveJSONPaths = []string{
	"model",
	"group",
	"n",
	"quality",
	"size",
	"stream",
	"max_tokens",
	"max_completion_tokens",
	"max_output_tokens",
	"parameters",
	"parameters.size",
	"parameters.n",
	"parameters.quality",
	"parameters.resolution",
	"parameters.duration",
	"service_tier",
	"inference_geo",
	"output_config",
	"output_config.effort",
	"reasoning",
	"reasoning.effort",
	"reasoning.summary",
	"reasoning_effort",
	"thinking",
	"thinking.type",
	"thinking.budget_tokens",
	"imageConfig",
	"imageConfig.imageSize",
	"imageConfig.image_size",
	"imageConfig.aspectRatio",
	"imageConfig.aspect_ratio",
	"extra_body",
	"extra_body.google",
	"extra_body.google.thinking_config",
	"extra_body.google.thinking_config.thinking_budget",
	"extra_body.google.thinking_config.thinking_level",
	"extra_body.google.thinking_config.include_thoughts",
	"extra_body.google.image_config",
	"extra_body.google.image_config.image_size",
	"extra_body.google.image_config.aspect_ratio",
	"extra_body.thinking",
	"extra_body.thinking.type",
	"extra_body.thinking.budget_tokens",
	"resolution",
	"aspect_ratio",
	"duration",
	"speed",
	"verbosity",
	"audio",
	"audio.voice",
	"audio.format",
	"modalities",
	"tools",
	"web_search_options",
	"web_search_options.search_context_size",
	"generationConfig",
	"generationConfig.thinkingConfig",
	"generationConfig.thinkingConfig.thinkingBudget",
	"generationConfig.thinkingConfig.thinking_budget",
	"generationConfig.thinkingConfig.thinkingLevel",
	"generationConfig.thinkingConfig.thinking_level",
	"generationConfig.thinkingConfig.includeThoughts",
	"generationConfig.thinkingConfig.include_thoughts",
	"generationConfig.thinking_config",
	"generationConfig.thinking_config.thinkingBudget",
	"generationConfig.thinking_config.thinking_budget",
	"generationConfig.thinking_config.thinkingLevel",
	"generationConfig.thinking_config.thinking_level",
	"generationConfig.thinking_config.includeThoughts",
	"generationConfig.thinking_config.include_thoughts",
	"generationConfig.imageConfig",
	"generationConfig.imageConfig.imageSize",
	"generationConfig.imageConfig.image_size",
	"generationConfig.imageConfig.aspectRatio",
	"generationConfig.imageConfig.aspect_ratio",
	"generationConfig.image_config",
	"generationConfig.image_config.imageSize",
	"generationConfig.image_config.image_size",
	"generationConfig.image_config.aspectRatio",
	"generationConfig.image_config.aspect_ratio",
	"generationConfig.maxOutputTokens",
	"generationConfig.max_output_tokens",
	"generationConfig.candidateCount",
	"generationConfig.candidate_count",
	"generationConfig.responseModalities",
	"generationConfig.response_modalities",
	"generationConfig.mediaResolution",
	"generationConfig.media_resolution",
	"generation_config",
	"generation_config.thinkingConfig",
	"generation_config.thinkingConfig.thinkingBudget",
	"generation_config.thinkingConfig.thinking_budget",
	"generation_config.thinkingConfig.thinkingLevel",
	"generation_config.thinkingConfig.thinking_level",
	"generation_config.thinkingConfig.includeThoughts",
	"generation_config.thinkingConfig.include_thoughts",
	"generation_config.thinking_config",
	"generation_config.thinking_config.thinkingBudget",
	"generation_config.thinking_config.thinking_budget",
	"generation_config.thinking_config.thinkingLevel",
	"generation_config.thinking_config.thinking_level",
	"generation_config.thinking_config.includeThoughts",
	"generation_config.thinking_config.include_thoughts",
	"generation_config.imageConfig",
	"generation_config.imageConfig.imageSize",
	"generation_config.imageConfig.image_size",
	"generation_config.imageConfig.aspectRatio",
	"generation_config.imageConfig.aspect_ratio",
	"generation_config.image_config",
	"generation_config.image_config.imageSize",
	"generation_config.image_config.image_size",
	"generation_config.image_config.aspectRatio",
	"generation_config.image_config.aspect_ratio",
	"generation_config.maxOutputTokens",
	"generation_config.max_output_tokens",
	"generation_config.candidateCount",
	"generation_config.candidate_count",
	"generation_config.responseModalities",
	"generation_config.response_modalities",
	"generation_config.mediaResolution",
	"generation_config.media_resolution",
	"response_format",
	"store",
	"background",
}

var midjourneySensitiveJSONPaths = []string{
	"taskId",
	"customId",
	"action",
	"index",
	"content",
	"prompt",
	"notifyHook",
	"accountFilter",
	"sourceBase64",
	"targetBase64",
	"maskBase64",
	"base64",
	"base64Array",
	"state",
	"mode",
}

var (
	billingSensitiveJSONPathMap    = common.BuildCanonicalPathMap(billingSensitiveJSONPaths)
	midjourneySensitiveJSONPathMap = common.BuildCanonicalPathMap(midjourneySensitiveJSONPaths)
)

func safeBodyReadError(c *gin.Context, label string, err error) (int, string) {
	if common.IsRequestBodyTooLargeError(err) {
		return http.StatusRequestEntityTooLarge, "request body too large"
	}
	if common.IsInternalInfraError(err) {
		method, path := "", ""
		if c != nil {
			if c.Request != nil {
				method = c.Request.Method
			}
			path = c.FullPath()
		}
		common.SysError(common.LogText("%s redacted (%s %s): %s", label, method, path, err.Error()))
		return http.StatusInternalServerError, "failed to read request body"
	}
	return invalidRequestStatus(err), err.Error()
}

func validateGeminiNoCamelSnakeConflict(requestBody []byte) error {
	if bytes.IndexByte(requestBody, '_') < 0 && bytes.IndexByte(requestBody, '\\') < 0 {
		return nil
	}
	findFold := func(obj gjson.Result, target string) (matchedKey string, val gjson.Result, found bool) {
		if !obj.IsObject() {
			return "", gjson.Result{}, false
		}
		obj.ForEach(func(k, v gjson.Result) bool {
			if strings.EqualFold(k.String(), target) {
				matchedKey = k.String()
				val = v
				found = true
				return false
			}
			return true
		})
		return matchedKey, val, found
	}
	checkPair := func(obj gjson.Result, camel, snake string) error {
		if !obj.IsObject() {
			return nil
		}
		camelKey, _, hasCamel := findFold(obj, camel)
		snakeKey, _, hasSnake := findFold(obj, snake)
		if hasCamel && camelKey != camel {
			return fmt.Errorf("non-canonical field %q (expected %q)", camelKey, camel)
		}
		if hasSnake && snakeKey != snake {
			return fmt.Errorf("non-canonical field %q (expected %q)", snakeKey, snake)
		}
		if hasCamel && hasSnake {
			return fmt.Errorf("conflicting fields %q and %q", camel, snake)
		}
		return nil
	}
	root := gjson.ParseBytes(requestBody)
	if err := checkPair(root, "generationConfig", "generation_config"); err != nil {
		return err
	}
	for _, genKey := range []string{"generationConfig", "generation_config"} {
		_, gen, ok := findFold(root, genKey)
		if !ok || !gen.IsObject() {
			continue
		}
		for _, pair := range [][2]string{
			{"thinkingConfig", "thinking_config"},
			{"imageConfig", "image_config"},
			{"maxOutputTokens", "max_output_tokens"},
			{"candidateCount", "candidate_count"},
			{"responseModalities", "response_modalities"},
			{"mediaResolution", "media_resolution"},
		} {
			if err := checkPair(gen, pair[0], pair[1]); err != nil {
				return err
			}
		}
		for _, thinkKey := range []string{"thinkingConfig", "thinking_config"} {
			_, tc, ok := findFold(gen, thinkKey)
			if !ok || !tc.IsObject() {
				continue
			}
			if err := checkPair(tc, "thinkingBudget", "thinking_budget"); err != nil {
				return err
			}
			if err := checkPair(tc, "thinkingLevel", "thinking_level"); err != nil {
				return err
			}
			if err := checkPair(tc, "includeThoughts", "include_thoughts"); err != nil {
				return err
			}
		}
		for _, imgKey := range []string{"imageConfig", "image_config"} {
			_, ic, ok := findFold(gen, imgKey)
			if !ok || !ic.IsObject() {
				continue
			}
			if err := checkPair(ic, "imageSize", "image_size"); err != nil {
				return err
			}
			if err := checkPair(ic, "aspectRatio", "aspect_ratio"); err != nil {
				return err
			}
		}
	}
	return nil
}

func getModelFromJSONBody(c *gin.Context) (*ModelRequest, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	requestBody, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(requestBody) {
		return nil, errors.New("invalid JSON request body")
	}
	// R8-02, R9-11 & R10-02: Validate the entire JSON tree in a single O(n) pass
	// to reject duplicate keys, case/Unicode-folded collisions at any nesting depth,
	// and non-canonical casing of routing/billing paths so gjson (billingexpr /
	// distributor) and encoding/json (DTOs) can never diverge.
	if err := common.ValidateJSONNoDuplicateOrFoldedKeysMap(requestBody, billingSensitiveJSONPathMap); err != nil {
		return nil, err
	}

	values := gjson.GetManyBytes(requestBody, "model", "group")
	model, err := getJSONStringValue(values[0], "model")
	if err != nil {
		return nil, err
	}
	group, err := getJSONStringValue(values[1], "group")
	if err != nil {
		return nil, err
	}

	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	c.Request.Body = io.NopCloser(storage)

	return &ModelRequest{
		Model: model,
		Group: group,
	}, nil
}

func getJSONStringValue(result gjson.Result, field string) (string, error) {
	if !result.Exists() || result.Type == gjson.Null {
		return "", nil
	}
	if result.Type != gjson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

func getModelRequest(c *gin.Context) (*ModelRequest, bool, error) {
	var modelRequest ModelRequest
	shouldSelectChannel := true
	var err error
	if modelName := c.GetString("resolved_task_model"); modelName != "" {
		modelRequest.Model = modelName
	} else if strings.Contains(c.Request.URL.Path, "/mj/") {
		relayMode := relayconstant.Path2RelayModeMidjourney(c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeMidjourneyTaskFetch ||
			relayMode == relayconstant.RelayModeMidjourneyTaskFetchByCondition ||
			relayMode == relayconstant.RelayModeMidjourneyTaskImageSeed {
			shouldSelectChannel = false
		} else {
			if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
				if !common.IsJSONMediaType(common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type"))) {
					return nil, false, errors.New("unsupported Content-Type: expected application/json")
				}
				storage, storageErr := common.GetBodyStorage(c)
				if storageErr != nil {
					return nil, false, storageErr
				}
				requestBody, bytesErr := storage.Bytes()
				if bytesErr != nil {
					return nil, false, bytesErr
				}
				if !gjson.ValidBytes(requestBody) {
					return nil, false, errors.New("invalid JSON request body")
				}
				if err := common.ValidateJSONNoDuplicateOrFoldedKeysMap(requestBody, midjourneySensitiveJSONPathMap); err != nil {
					return nil, false, err
				}
				if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
					return nil, false, seekErr
				}
				c.Request.Body = io.NopCloser(storage)
			}
			midjourneyRequest := taskdto.MidjourneyRequest{}
			err = common.UnmarshalBodyReusable(c, &midjourneyRequest)
			if err != nil {
				return nil, false, err
			}
			midjourneyModel, mjErr, success := service.GetMjRequestModel(relayMode, &midjourneyRequest)
			if mjErr != nil {
				return nil, false, fmt.Errorf("%s", mjErr.Description)
			}
			if midjourneyModel == "" {
				if !success {
					return nil, false, fmt.Errorf("%s", i18n.T(c, i18n.MsgDistributorInvalidParseModel))
				} else {
					// task fetch, task fetch by condition, notify
					shouldSelectChannel = false
				}
			}
			modelRequest.Model = midjourneyModel
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos/") && strings.HasSuffix(c.Request.URL.Path, "/remix") {
		relayMode := relayconstant.RelayModeVideoSubmit
		c.Set("relay_mode", relayMode)
		shouldSelectChannel = false
		modelRequest.Model = getRemixOriginModelName(c)
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos") {
		//curl https://api.openai.com/v1/videos \
		//  -H "Authorization: Bearer $OPENAI_API_KEY" \
		//  -F "model=sora-2" \
		//  -F "prompt=A calico cat playing a piano on stage"
		//	-F input_reference="@image.jpg"
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			relayMode = relayconstant.RelayModeVideoSubmit
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil {
				modelRequest.Model = req.Model
			}
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
			modelRequest.Model = getTaskOriginModelName(c)
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/video/generations") {
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			modelRequest.Model = req.Model
			relayMode = relayconstant.RelayModeVideoSubmit
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
			modelRequest.Model = getTaskOriginModelName(c)
		}
		if _, ok := c.Get("relay_mode"); !ok {
			c.Set("relay_mode", relayMode)
		}
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models/") || strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
		// Gemini API 路径处理: /v1beta/models/gemini-2.0-flash:generateContent
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			mediaType := common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type"))
			if mediaType == "" || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
				storage, storageErr := common.GetBodyStorage(c)
				if storageErr != nil {
					return nil, false, storageErr
				}
				requestBody, bytesErr := storage.Bytes()
				if bytesErr != nil {
					return nil, false, bytesErr
				}
				if len(bytes.TrimSpace(requestBody)) > 0 {
					if !gjson.ValidBytes(requestBody) {
						return nil, false, errors.New("invalid JSON request body")
					}
					if err := common.ValidateJSONNoDuplicateOrFoldedKeysMap(requestBody, billingSensitiveJSONPathMap); err != nil {
						return nil, false, err
					}
					if err := validateGeminiNoCamelSnakeConflict(requestBody); err != nil {
						return nil, false, err
					}
				}
				if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
					return nil, false, seekErr
				}
				c.Request.Body = io.NopCloser(storage)
			}
		}
		relayMode := relayconstant.RelayModeGemini
		requireAction := c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead
		modelName, _, err := relaycommon.ParseGeminiModelPath(c.Request.URL.Path, c.Request.URL.RawPath, requireAction)
		if err != nil {
			return nil, false, err
		}
		if modelName != "" {
			modelRequest.Model = modelName
		}
		c.Set("relay_mode", relayMode)
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/realtime") {
		// wss://api.openai.com/v1/realtime?model=gpt-4o-realtime-preview-2024-10-01
		modelRequest.Model = c.Query("model")
	} else if !strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") &&
		!strings.HasPrefix(c.Request.URL.Path, "/v1/audio/translations") &&
		common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type")) != gin.MIMEMultipartPOSTForm {
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/moderations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "text-moderation-stable"
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "embeddings") {
		if modelRequest.Model == "" {
			modelRequest.Model = c.Param("model")
		}
	}
	// The routing name is also the billing name, so a model named in the body
	// must not replace it: DeepSeek ignores that field.
	if strings.HasPrefix(c.Request.URL.Path, "/v1/tools/search") {
		modelRequest.Model = constant.DeepSeekSearchModel
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/tools/fetch") {
		modelRequest.Model = constant.DeepSeekFetchModel
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/images/generations") {
		if common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type")) == gin.MIMEMultipartPOSTForm {
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
		}
		modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "dall-e")
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/images/edits") || strings.HasPrefix(c.Request.URL.Path, "/v1/edits") {
		//modelRequest.Model = common.GetStringIfEmpty(c.PostForm("model"), "gpt-image-1")
		contentType := common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type"))
		if contentType == gin.MIMEMultipartPOSTForm {
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/audio") {
		relayMode := relayconstant.RelayModeAudioSpeech
		if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/speech") {

			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "tts-1")
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/translations") {
			// 先尝试从请求读取
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranslation
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") {
			// 先尝试从请求读取
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranscription
		}
		c.Set("relay_mode", relayMode)
	}

	return &modelRequest, shouldSelectChannel, nil
}

// TokenModelLimitAllows reports whether a token model-limit map authorizes
// model. Exact name, wildcard-normalized name, and routing-normalized name
// (modifiers and legacy aliases stripped) are all accepted. The Responses
// WebSocket relay shares this rule so both transports admit the same names.
func TokenModelLimitAllows(limit map[string]bool, model string) bool {
	return service.TokenModelLimitAllows(limit, model)
}

// 修复 #4834: GET /v1/video/generations/:task_id && /v1/video/:task_id 此前不解析 model，
// 当 token 启用「可用模型限制」时，下游 modelLimitEnable 校验会因
// modelRequest.Model 为空而误报 "This token has no access to model"。
// 从已存储的任务记录中回填 OriginModelName 即可让校验走在正确的模型上。
func getTaskOriginModelName(c *gin.Context) string {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return ""
	}

	taskId := c.Param("task_id")
	if taskId == "" {
		return ""
	}

	userId := c.GetInt("id")
	if task, exist, err := model.GetByTaskId(userId, taskId); err == nil && exist && task != nil {
		return task.Properties.OriginModelName
	}
	return ""
}

// R14-009: Resolve the origin video task's model name for POST /v1/videos/:video_id/remix
// so catalog callability, group access, and token model limits validate the real model.
func getRemixOriginModelName(c *gin.Context) string {
	videoID := strings.TrimSpace(c.Param("video_id"))
	if videoID == "" {
		return ""
	}
	userId := c.GetInt("id")
	task, exist, err := model.GetByTaskId(userId, videoID)
	if err != nil || !exist || task == nil {
		return ""
	}
	if task.Properties.OriginModelName != "" {
		return task.Properties.OriginModelName
	}
	if task.Properties.UpstreamModelName != "" {
		return task.Properties.UpstreamModelName
	}
	if len(task.Data) > 0 {
		var taskData map[string]any
		if err := common.Unmarshal(task.Data, &taskData); err == nil {
			if m, ok := taskData["model"].(string); ok && strings.TrimSpace(m) != "" {
				return strings.TrimSpace(m)
			}
		}
	}
	return ""
}

func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	return service.SetupContextForSelectedChannel(c, channel, modelName)
}

// extractModelNameFromGeminiPath 从 Gemini API URL 路径中提取模型名
// 输入格式: /v1beta/models/gemini-2.0-flash:generateContent
// 输出: gemini-2.0-flash
func extractModelNameFromGeminiPath(path string) string {
	modelName, _, err := relaycommon.ParseGeminiModelPath(path, "", false)
	if err != nil {
		return ""
	}
	return modelName
}
