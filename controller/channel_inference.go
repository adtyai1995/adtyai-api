package controller

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type inferenceEndpointStatus struct {
	Status int    `json:"status"`
	Error  string `json:"error,omitempty"`
}

type inferenceModel struct {
	ID          string `json:"id"`
	Root        string `json:"root"`
	MaxModelLen *int64 `json:"max_model_len"`
}

type inferenceMetric struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	Value  float64           `json:"value"`
}

type inferenceStatus struct {
	SampledAt  int64                              `json:"sampled_at"`
	Endpoints  map[string]inferenceEndpointStatus `json:"endpoints"`
	Version    string                             `json:"version"`
	Models     []inferenceModel                   `json:"models"`
	Metrics    []inferenceMetric                  `json:"metrics"`
	RawMetrics string                             `json:"raw_metrics"`
}

func GetVLLMChannelStatus(c *gin.Context) {
	getInferenceChannelStatus(c, constant.ChannelTypeVLLM)
}

func GetSGLangChannelStatus(c *gin.Context) {
	getInferenceChannelStatus(c, constant.ChannelTypeSGLang)
}

func getInferenceChannelStatus(c *gin.Context, channelType int) {
	c.Header("Cache-Control", "no-store")
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid channel ID"))
		return
	}
	channel, err := model.GetChannelById(id, true)
	if err != nil || channel == nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Channel not found"))
		return
	}
	if channel.Type != channelType {
		common.ApiError(c, common.NewMessage("Channel type does not match the status endpoint"))
		return
	}
	status, err := fetchInferenceStatus(c.Request.Context(), channel)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, status)
}

// fetchInferenceStatus reads only fixed paths on an operator-configured channel.
// Each endpoint can fail independently; upstream errors never echo credentials.
func fetchInferenceStatus(ctx context.Context, channel *model.Channel) (*inferenceStatus, error) {
	if channel.Type != constant.ChannelTypeVLLM && channel.Type != constant.ChannelTypeSGLang {
		return nil, common.NewMessage("This operation is only supported for vLLM or SGLang channels")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	parsedURL, err := url.Parse(baseURL)
	if err != nil || parsedURL.Host == "" || parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil, common.NewMessage("Invalid inference server address")
	}
	key, _, keyErr := channel.GetNextEnabledKey()
	if keyErr != nil {
		return nil, common.NewMessage("No enabled channel key")
	}
	key = strings.TrimSpace(key)
	headers, err := buildFetchModelsHeaders(channel, key)
	if err != nil {
		return nil, common.NewMessage("Invalid channel header override")
	}
	if (key == "" || key == "EMPTY") && headers.Get("Authorization") == "Bearer "+key {
		headers.Del("Authorization")
	}
	settings := channel.GetSetting()
	client, err := service.GetHttpClientWithProxySettings(settings.Proxy, settings)
	if err != nil {
		return nil, common.NewMessage("Invalid channel proxy")
	}
	// Do not mutate the shared client or forward channel credentials on redirects.
	statusClient := *client
	statusClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	versionPath, metricPrefix := "/version", "vllm:"
	if channel.Type == constant.ChannelTypeSGLang {
		versionPath, metricPrefix = "/server_info", "sglang:"
	}
	paths := []string{"/health", versionPath, "/v1/models", "/metrics"}
	results := make([]struct {
		inferenceEndpointStatus
		body []byte
		at   int64
	}, len(paths))
	var wg sync.WaitGroup
	for i, path := range paths {
		wg.Go(func() {
			result := &results[i]
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
			if err != nil {
				result.Error = "request_failed"
				return
			}
			req.Header = headers.Clone()
			req.Host = headers.Get("Host")
			resp, err := statusClient.Do(req)
			if err != nil {
				result.Error = "request_failed"
				return
			}
			defer resp.Body.Close()
			result.Status = resp.StatusCode
			if resp.StatusCode != http.StatusOK {
				result.Error = "http_error"
				return
			}
			const maxResponseBytes = 4 << 20
			body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
			if err != nil {
				result.Error = "request_failed"
				return
			}
			if len(body) > maxResponseBytes {
				result.Error = "response_too_large"
				return
			}
			result.body = body
			result.at = time.Now().UnixMilli()
		})
	}
	wg.Wait()
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, context.Canceled
	}
	status := &inferenceStatus{
		SampledAt: time.Now().UnixMilli(),
		Endpoints: make(map[string]inferenceEndpointStatus, len(paths)),
		Models:    []inferenceModel{},
		Metrics:   []inferenceMetric{},
	}
	for i, path := range paths {
		result := &results[i]
		if result.Error == "" {
			switch path {
			case versionPath:
				// /server_info includes the launch configuration. Decode only the
				// version so API keys and other server settings never reach the browser.
				var version struct {
					Version string `json:"version"`
				}
				if err := common.Unmarshal(result.body, &version); err != nil || version.Version == "" {
					result.Error = "invalid_response"
				} else {
					status.Version = version.Version
				}
			case "/v1/models":
				var models struct {
					Data []inferenceModel `json:"data"`
				}
				if err := common.Unmarshal(result.body, &models); err != nil || models.Data == nil {
					result.Error = "invalid_response"
				} else {
					status.Models = models.Data
				}
			case "/metrics":
				metrics, err := parseInferenceMetrics(string(result.body), metricPrefix)
				if err != nil {
					result.Error = "invalid_response"
				} else {
					status.Metrics = metrics
					status.RawMetrics = string(result.body)
					status.SampledAt = result.at
				}
			}
		}
		status.Endpoints[path] = result.inferenceEndpointStatus
	}
	return status, nil
}

func parseInferenceMetrics(raw string, prefix string) ([]inferenceMetric, error) {
	metrics := []inferenceMetric{}
	for rawLine := range strings.SplitSeq(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || line[0] == '#' {
			continue
		}
		name, labels, value, err := parsePrometheusSampleLine(line)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(name, prefix) && name != "process_start_time_seconds" {
			continue
		}
		if strings.HasSuffix(name, "_bucket") || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			continue
		}
		metrics = append(metrics, inferenceMetric{Name: name, Labels: labels, Value: value})
	}
	return metrics, nil
}

func isPromIdentifierByte(c byte, first, allowColon bool) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (allowColon && c == ':') {
		return true
	}
	return !first && c >= '0' && c <= '9'
}

func parsePrometheusSampleLine(line string) (string, map[string]string, float64, error) {
	i := 0
	for i < len(line) && isPromIdentifierByte(line[i], i == 0, true) {
		i++
	}
	if i == 0 || i == len(line) || (line[i] != '{' && line[i] != ' ' && line[i] != '\t') {
		return "", nil, 0, errors.New("invalid prometheus metric name")
	}
	name := line[:i]
	rest := strings.TrimLeft(line[i:], " \t")
	if rest == "" {
		return "", nil, 0, errors.New("missing prometheus metric value")
	}

	labels := map[string]string{}
	if rest[0] == '{' {
		var err error
		labels, rest, err = parsePrometheusLabels(rest[1:])
		if err != nil {
			return "", nil, 0, err
		}
		if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			return "", nil, 0, errors.New("missing whitespace after prometheus labels")
		}
		rest = strings.TrimLeft(rest, " \t")
	}

	valEnd := strings.IndexAny(rest, " \t#")
	var valStr string
	if valEnd < 0 {
		valStr, rest = rest, ""
	} else {
		valStr, rest = rest[:valEnd], strings.TrimLeft(rest[valEnd:], " \t")
	}
	if valStr == "" || strings.ContainsRune(valStr, '_') {
		return "", nil, 0, errors.New("invalid prometheus metric value")
	}
	value, err := strconv.ParseFloat(valStr, 64)
	if err != nil {
		return "", nil, 0, err
	}

	// Optional timestamp (int64 ms in Prometheus 0.0.4 or finite float64 s in OpenMetrics)
	// followed by optional `# ...` exemplar comment.
	if rest != "" && rest[0] != '#' {
		tsEnd := strings.IndexAny(rest, " \t#")
		var tsStr string
		if tsEnd < 0 {
			tsStr, rest = rest, ""
		} else {
			tsStr, rest = rest[:tsEnd], strings.TrimLeft(rest[tsEnd:], " \t")
		}
		if tsStr == "" || strings.ContainsRune(tsStr, '_') {
			return "", nil, 0, errors.New("invalid prometheus timestamp")
		}
		if _, err := strconv.ParseInt(tsStr, 10, 64); err != nil {
			tsFloat, fErr := strconv.ParseFloat(tsStr, 64)
			if fErr != nil || math.IsNaN(tsFloat) || math.IsInf(tsFloat, 0) {
				return "", nil, 0, errors.New("invalid prometheus timestamp")
			}
		}
		if rest != "" && rest[0] != '#' {
			return "", nil, 0, errors.New("unexpected trailing tokens in prometheus sample")
		}
	}
	return name, labels, value, nil
}

func parsePrometheusLabels(s string) (map[string]string, string, error) {
	labels := map[string]string{}
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return nil, "", errors.New("unclosed prometheus label set")
		}
		if s[0] == '}' {
			return labels, s[1:], nil
		}
		k := 0
		for k < len(s) && isPromIdentifierByte(s[k], k == 0, false) {
			k++
		}
		if k == 0 {
			return nil, "", errors.New("invalid prometheus label name")
		}
		key := s[:k]
		s = strings.TrimLeft(s[k:], " \t")
		if s == "" || s[0] != '=' {
			return nil, "", errors.New("expected '=' in prometheus label")
		}
		s = strings.TrimLeft(s[1:], " \t")
		if s == "" || s[0] != '"' {
			return nil, "", errors.New("expected quoted prometheus label value")
		}
		var val strings.Builder
		closed := false
		for j := 1; j < len(s); j++ {
			switch s[j] {
			case '\\':
				if j+1 >= len(s) {
					return nil, "", errors.New("unterminated escape in prometheus label value")
				}
				j++
				switch s[j] {
				case '\\':
					val.WriteByte('\\')
				case '"':
					val.WriteByte('"')
				case 'n':
					val.WriteByte('\n')
				default:
					return nil, "", errors.New("invalid escape sequence in prometheus label value")
				}
			case '"':
				s = s[j+1:]
				closed = true
			default:
				val.WriteByte(s[j])
			}
			if closed {
				break
			}
		}
		if !closed {
			return nil, "", errors.New("unterminated prometheus label value")
		}
		if key != "__name__" {
			labels[key] = val.String()
		}
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return nil, "", errors.New("unclosed prometheus label set")
		}
		switch s[0] {
		case ',':
			s = s[1:]
		case '}':
			return labels, s[1:], nil
		default:
			return nil, "", errors.New("expected ',' or '}' in prometheus label set")
		}
	}
}
