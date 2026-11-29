package controller

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseInferenceMetrics(t *testing.T) {
	raw := "" +
		"# HELP vllm:num_requests_running Number of requests currently running on GPU.\n" +
		"# TYPE vllm:num_requests_running gauge\n" +
		"vllm:num_requests_running{model_name=\"Qwen/Qwen2.5-7B\",engine=\"0\",} 3\n" +
		"# HELP vllm:time_to_first_token_seconds Histogram of TTFT.\n" +
		"# TYPE vllm:time_to_first_token_seconds histogram\n" +
		"vllm:time_to_first_token_seconds_bucket{le=\"0.1\",model_name=\"Qwen/Qwen2.5-7B\"} 2\n" +
		"vllm:time_to_first_token_seconds_bucket{le=\"+Inf\",model_name=\"Qwen/Qwen2.5-7B\"} 5\n" +
		"vllm:time_to_first_token_seconds_sum{model_name=\"Qwen/Qwen2.5-7B\"} 1.25e-1 1700000000000\n" +
		"vllm:time_to_first_token_seconds_count{model_name=\"Qwen/Qwen2.5-7B\"} 5 1700000000.5 # {trace_id=\"abc\"} 0.1 1700000000.5\n" +
		"vllm:escaped_metric{msg=\"a\\\"b\\\\c\\nd, } ok\"} 42.5\n" +
		"vllm:empty_labels{} 0\n" +
		"vllm:nan_metric 	NaN\n" +
		"vllm:pos_inf_metric +Inf\n" +
		"vllm:neg_inf_metric -Inf\n" +
		"vllm:neg_metric -0.5\n" +
		"python_gc_objects_collected_total{generation=\"0\"} 100\n" +
		"process_start_time_seconds 1.712345678e+09\r\n" +
		"# EOF\n"

	metrics, err := parseInferenceMetrics(raw, "vllm:")
	require.NoError(t, err)
	require.Equal(t, []inferenceMetric{
		{
			Name:   "vllm:num_requests_running",
			Labels: map[string]string{"model_name": "Qwen/Qwen2.5-7B", "engine": "0"},
			Value:  3,
		},
		{
			Name:   "vllm:time_to_first_token_seconds_sum",
			Labels: map[string]string{"model_name": "Qwen/Qwen2.5-7B"},
			Value:  0.125,
		},
		{
			Name:   "vllm:time_to_first_token_seconds_count",
			Labels: map[string]string{"model_name": "Qwen/Qwen2.5-7B"},
			Value:  5,
		},
		{
			Name:   "vllm:escaped_metric",
			Labels: map[string]string{"msg": "a\"b\\c\nd, } ok"},
			Value:  42.5,
		},
		{
			Name:   "vllm:empty_labels",
			Labels: map[string]string{},
			Value:  0,
		},
		{
			Name:   "process_start_time_seconds",
			Labels: map[string]string{},
			Value:  1.712345678e+09,
		},
	}, metrics)
}

func TestParseInferenceMetricsSGLangAndEmpty(t *testing.T) {
	metrics, err := parseInferenceMetrics("# comments only\n\n", "sglang:")
	require.NoError(t, err)
	assert.NotNil(t, metrics)
	assert.Empty(t, metrics)

	raw := "sglang:num_running_reqs{model_name=\"deepseek\"} 7\nvllm:num_requests_running 9\n"
	metrics, err = parseInferenceMetrics(raw, "sglang:")
	require.NoError(t, err)
	assert.Equal(t, []inferenceMetric{
		{
			Name:   "sglang:num_running_reqs",
			Labels: map[string]string{"model_name": "deepseek"},
			Value:  7,
		},
	}, metrics)
}

func TestParseInferenceMetricsRejectsMalformedInput(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{name: "html response", raw: "<html><body>502 Bad Gateway</body></html>"},
		{name: "json response", raw: `{"error":"not metrics"}`},
		{name: "missing value", raw: "vllm:num_requests_running"},
		{name: "non-numeric value", raw: "vllm:num_requests_running abc"},
		{name: "underscore numeric literal", raw: "vllm:num_requests_running 1_000"},
		{name: "unclosed labels", raw: `vllm:num_requests_running{model="a" 1`},
		{name: "missing equals", raw: `vllm:num_requests_running{model "a"} 1`},
		{name: "unquoted label value", raw: `vllm:num_requests_running{model=a} 1`},
		{name: "unterminated quote", raw: `vllm:num_requests_running{model="a} 1`},
		{name: "invalid escape", raw: `vllm:num_requests_running{model="a\tb"} 1`},
		{name: "missing whitespace after braces", raw: `vllm:num_requests_running{model="a"}1`},
		{name: "duplicate comma", raw: `vllm:num_requests_running{a="1",,b="2"} 1`},
		{name: "bad timestamp", raw: `vllm:num_requests_running 1 not_a_ts`},
		{name: "trailing garbage", raw: `vllm:num_requests_running 1 1700000000 extra`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseInferenceMetrics(tc.raw, "vllm:")
			assert.Error(t, err)
		})
	}
}
