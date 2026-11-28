package common

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeepCopyPureReflection(t *testing.T) {
	type nested struct {
		Label string
		Tags  []string
		Self  *nested
	}
	type payload struct {
		Model    string
		Flag     *bool
		Raw      json.RawMessage
		EmptyRaw json.RawMessage
		NilRaw   json.RawMessage
		Items    []nested
		Meta     map[string]any
		AnyVal   any
		When     time.Time
		Price    decimal.Decimal
		hidden   string
	}

	_, err := DeepCopy[payload](nil)
	assert.Error(t, err)

	flagVal := true
	n := &nested{Label: "root", Tags: []string{"a", "b"}}
	n.Self = n
	now := time.Now().UTC().Truncate(time.Second)
	src := &payload{
		Model:    "gpt-5",
		Flag:     &flagVal,
		Raw:      json.RawMessage(`{"x":1}`),
		EmptyRaw: json.RawMessage{},
		NilRaw:   nil,
		Items:    []nested{*n},
		Meta: map[string]any{
			"nested": map[string]any{"k": []string{"v1"}},
		},
		AnyVal: n,
		When:   now,
		Price:  decimal.RequireFromString("12.345678"),
		hidden: "private",
	}

	dst, err := DeepCopy(src)
	require.NoError(t, err)
	require.NotSame(t, src, dst)
	require.NotSame(t, src.Flag, dst.Flag)
	assert.Equal(t, "gpt-5", dst.Model)
	assert.True(t, *dst.Flag)
	assert.Equal(t, `{"x":1}`, string(dst.Raw))
	assert.NotNil(t, dst.EmptyRaw)
	assert.Nil(t, dst.NilRaw)
	assert.True(t, dst.When.Equal(now))
	assert.True(t, dst.Price.Equal(src.Price))
	assert.Equal(t, "", dst.hidden)

	// Mutating copied slices, maps, pointers, and json.RawMessage must not affect src.
	*dst.Flag = false
	dst.Raw[0] = '['
	dst.Items[0].Tags[0] = "mutated"
	dst.Meta["nested"].(map[string]any)["k"].([]string)[0] = "mutated"
	copiedNode := dst.AnyVal.(*nested)
	assert.Same(t, copiedNode, copiedNode.Self)
	assert.NotSame(t, n, copiedNode)

	assert.True(t, *src.Flag)
	assert.Equal(t, `{"x":1}`, string(src.Raw))
	assert.Equal(t, "a", src.Items[0].Tags[0])
	assert.Equal(t, "v1", src.Meta["nested"].(map[string]any)["k"].([]string)[0])
}
