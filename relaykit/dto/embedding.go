package dto

import (
	"net/http"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type EmbeddingRequest struct {
	Model            string   `json:"model"`
	Input            any      `json:"input"`
	EncodingFormat   string   `json:"encoding_format,omitempty"`
	Dimensions       *int     `json:"dimensions,omitempty"`
	User             string   `json:"user,omitempty"`
	Seed             *float64 `json:"seed,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	TopP             *float64 `json:"top_p,omitempty"`
	FrequencyPenalty *float64 `json:"frequency_penalty,omitempty"`
	PresencePenalty  *float64 `json:"presence_penalty,omitempty"`
}

func collectPreTokenizedOrTextInput(v any, texts *[]string, preTokenized *int) {
	switch item := v.(type) {
	case string:
		*texts = append(*texts, item)
	case []string:
		*texts = append(*texts, item...)
	case float64, float32, int, int64, int32, int16, int8, uint, uint64, uint32, uint16, uint8:
		*preTokenized++
	case interface{ Int64() (int64, error) }:
		*preTokenized++
	case []int:
		*preTokenized += len(item)
	case []int64:
		*preTokenized += len(item)
	case []float64:
		*preTokenized += len(item)
	case [][]int:
		for _, sub := range item {
			*preTokenized += len(sub)
		}
	case [][]int64:
		for _, sub := range item {
			*preTokenized += len(sub)
		}
	case []any:
		for _, elem := range item {
			collectPreTokenizedOrTextInput(elem, texts, preTokenized)
		}
	}
}

func (r *EmbeddingRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var texts []string
	var preTokenized int
	collectPreTokenizedOrTextInput(r.Input, &texts, &preTokenized)
	var files []*types.FileMeta
	// Chat-style parts count like chat message content: text parts as text,
	// image and video parts as files.
	items, _ := r.Input.([]any)
	for _, item := range items {
		if _, ok := item.(map[string]any); !ok {
			continue
		}
		part, err := kitutil.Any2Type[MediaContent](item)
		if err != nil {
			continue
		}
		switch part.Type {
		case ContentTypeText:
			texts = append(texts, part.Text)
		case ContentTypeImageURL:
			if source := part.ToFileSource(); source != nil {
				files = append(files, &types.FileMeta{FileType: types.FileTypeImage, Source: source, Detail: part.GetImageMedia().Detail})
			}
		case ContentTypeVideoUrl:
			if source := part.ToFileSource(); source != nil {
				files = append(files, &types.FileMeta{FileType: types.FileTypeVideo, Source: source})
			}
		}
	}

	return &types.TokenCountMeta{
		CombineText:        strings.Join(texts, "\n"),
		PreTokenizedTokens: preTokenized,
		Files:              files,
	}
}

func (r *EmbeddingRequest) IsStream(c *http.Request) bool {
	return false
}

func (r *EmbeddingRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}

func (r *EmbeddingRequest) ParseInput() []string {
	if r.Input == nil {
		return make([]string, 0)
	}
	var input []string
	switch r.Input.(type) {
	case string:
		input = []string{r.Input.(string)}
	case []any:
		input = make([]string, 0, len(r.Input.([]any)))
		for _, item := range r.Input.([]any) {
			if str, ok := item.(string); ok {
				input = append(input, str)
			}
		}
	}
	return input
}

type EmbeddingResponseItem struct {
	Object    string    `json:"object"`
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

type EmbeddingResponse struct {
	Object string                  `json:"object"`
	Data   []EmbeddingResponseItem `json:"data"`
	Model  string                  `json:"model"`
	Usage  `json:"usage"`
}
