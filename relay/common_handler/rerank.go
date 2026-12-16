package common_handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func RerankHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp != nil {
		defer service.CloseResponseBodyGracefully(resp)
	}
	responseBody, readErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if readErr != nil {
		return nil, readErr
	}
	logger.LogDebug(c, "reranker response body: %s", responseBody)
	var envelope struct {
		Error  json.RawMessage `json:"error"`
		Detail json.RawMessage `json:"detail"`
	}
	if err := common.Unmarshal(responseBody, &envelope); err == nil {
		if rawErr := bytes.TrimSpace(envelope.Error); len(rawErr) > 0 && !bytes.Equal(rawErr, []byte("null")) {
			errMsg := "upstream rerank error"
			var errObj struct {
				Message string `json:"message"`
			}
			var errStr string
			if common.Unmarshal(rawErr, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
				errMsg = strings.TrimSpace(errObj.Message)
			} else if common.Unmarshal(rawErr, &errStr) == nil && strings.TrimSpace(errStr) != "" {
				errMsg = strings.TrimSpace(errStr)
			}
			return nil, types.NewOpenAIError(errors.New(errMsg), types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
	}
	var jinaResp dto.RerankResponse
	if err := common.Unmarshal(responseBody, &jinaResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if jinaResp.Results == nil {
		if rawDetail := bytes.TrimSpace(envelope.Detail); len(rawDetail) > 0 && !bytes.Equal(rawDetail, []byte("null")) {
			return nil, types.NewOpenAIError(errors.New("upstream rerank error"), types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		if jinaResp.Usage.PromptTokens <= 0 && jinaResp.Usage.CompletionTokens <= 0 && jinaResp.Usage.TotalTokens <= 0 {
			return nil, helper.EmptyResponse()
		}
	}
	jinaResp.Usage.PromptTokens = max(jinaResp.Usage.PromptTokens, 0)
	jinaResp.Usage.CompletionTokens = max(jinaResp.Usage.CompletionTokens, 0)
	jinaResp.Usage.TotalTokens = max(jinaResp.Usage.TotalTokens, 0)
	if jinaResp.Usage.TotalTokens <= 0 && jinaResp.Usage.PromptTokens <= 0 && jinaResp.Usage.CompletionTokens <= 0 {
		est := info.GetEstimatePromptTokens()
		jinaResp.Usage.PromptTokens = est
		jinaResp.Usage.TotalTokens = est
	} else if jinaResp.Usage.PromptTokens <= 0 && jinaResp.Usage.CompletionTokens <= 0 {
		jinaResp.Usage.PromptTokens = jinaResp.Usage.TotalTokens
	} else if jinaResp.Usage.TotalTokens <= 0 {
		jinaResp.Usage.TotalTokens = jinaResp.Usage.PromptTokens + jinaResp.Usage.CompletionTokens
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	c.JSON(http.StatusOK, jinaResp)
	return &jinaResp.Usage, nil
}
