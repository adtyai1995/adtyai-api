package vertex

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetModelRegion(other string, localModelName string) string {
	// if other is json string
	if common.IsJsonObject(other) {
		m, err := common.StrToMap(other)
		if err != nil {
			return other // return original if parsing fails
		}
		if val, ok := m[localModelName]; ok && val != nil {
			if region, ok := val.(string); ok {
				return region
			}
		}
		if v, ok := m["default"]; ok {
			if region, ok := v.(string); ok {
				return region
			}
		}
		return "global"
	}
	return other
}

type vertexEmbeddingResponse struct {
	Predictions []struct {
		Embeddings struct {
			Values     []float64 `json:"values"`
			Statistics struct {
				TokenCount int `json:"token_count"`
			} `json:"statistics"`
		} `json:"embeddings"`
	} `json:"predictions"`
	Embeddings []struct {
		Values []float64 `json:"values"`
	} `json:"embeddings"`
	Error json.RawMessage `json:"error"`
}

// VertexEmbeddingHandler decodes Vertex AI `:predict` embedding responses (and
// falls back to Gemini AI Studio `embeddings[]` payloads when proxied) into the
// standard OpenAI embedding response format.
func VertexEmbeddingHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp != nil {
		defer service.CloseResponseBodyGracefully(resp)
	}
	responseBody, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeBadResponseBody)
	if apiErr != nil {
		return nil, apiErr
	}

	var parsed vertexEmbeddingResponse
	if err := common.Unmarshal(responseBody, &parsed); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if rawErr := bytes.TrimSpace(parsed.Error); len(rawErr) > 0 && !bytes.Equal(rawErr, []byte("null")) {
		errMsg := "upstream vertex embedding error"
		var googleErr struct {
			Message string `json:"message"`
		}
		if common.Unmarshal(rawErr, &googleErr) == nil && strings.TrimSpace(googleErr.Message) != "" {
			errMsg = strings.TrimSpace(googleErr.Message)
		}
		return nil, types.NewOpenAIError(errors.New(errMsg), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}

	openAIResponse := dto.OpenAIEmbeddingResponse{
		Object: "list",
		Model:  info.UpstreamModelName,
	}
	promptTokens := 0
	if len(parsed.Predictions) > 0 {
		openAIResponse.Data = make([]dto.OpenAIEmbeddingResponseItem, 0, len(parsed.Predictions))
		for i, pred := range parsed.Predictions {
			openAIResponse.Data = append(openAIResponse.Data, dto.OpenAIEmbeddingResponseItem{
				Object:    "embedding",
				Embedding: pred.Embeddings.Values,
				Index:     i,
			})
			if pred.Embeddings.Statistics.TokenCount > 0 {
				promptTokens += pred.Embeddings.Statistics.TokenCount
			}
		}
	} else {
		openAIResponse.Data = make([]dto.OpenAIEmbeddingResponseItem, 0, len(parsed.Embeddings))
		for i, emb := range parsed.Embeddings {
			openAIResponse.Data = append(openAIResponse.Data, dto.OpenAIEmbeddingResponseItem{
				Object:    "embedding",
				Embedding: emb.Values,
				Index:     i,
			})
		}
	}

	if len(openAIResponse.Data) == 0 {
		return nil, helper.EmptyResponse()
	}

	var usage *dto.Usage
	if promptTokens > 0 {
		usage = &dto.Usage{
			PromptTokens: promptTokens,
			TotalTokens:  promptTokens,
		}
	} else {
		usage = service.ResponseText2Usage(c, "", info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	openAIResponse.Usage = *usage

	jsonResponse, err := common.Marshal(openAIResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	service.IOCopyBytesGracefully(c, resp, jsonResponse)
	return usage, nil
}
