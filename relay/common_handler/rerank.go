package common_handler

import (
	"net/http"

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
	var jinaResp dto.RerankResponse
	if err := common.Unmarshal(responseBody, &jinaResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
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
