package jsplugin

import (
	"errors"
	"strings"
	"testing"

	"github.com/Calcium-Ion/moejs"
	"github.com/stretchr/testify/require"
)

func TestWave1B3HostValueFullByteBudgetAccounting(t *testing.T) {
	// GAP-P1-06: Repeating a HostValue inside an exported JS array must deduct
	// the full Go-value byte budget on every occurrence, not a fixed 2-byte constant.
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: 64 << 20})
	mod, err := moejs.Compile("host_budget.js", `
export function repeatHost(h, n) {
  const out = [];
  for (let i = 0; i < n; i++) {
    out.push(h);
  }
  return out;
}
`)
	require.NoError(t, err)
	require.NoError(t, rt.Load(mod))

	payload := map[string]any{
		"blob": strings.Repeat("a", 4096),
	}
	hostVal, err := rt.FromGo(payload)
	require.NoError(t, err)

	hook, err := mod.Hook("repeatHost")
	require.NoError(t, err)
	res, err := rt.Call(hook, hostVal, moejs.Number(12))
	require.NoError(t, err)

	// 12 * ~4100 bytes > 32 KiB limit -> must fail with moejs.ErrTooLarge.
	_, err = newExportWalker(rt.Realm(), moejs.DecodeOptions{
		MaxBytes: 32 * 1024,
		MaxNodes: 10000,
	}).toGo(res, 0)
	require.Error(t, err)
	require.True(t, errors.Is(err, moejs.ErrTooLarge), "expected ErrTooLarge, got %v", err)

	// Single copy (~4100 bytes) fits comfortably within 32 KiB.
	single, err := rt.Call(hook, hostVal, moejs.Number(1))
	require.NoError(t, err)
	got, err := newExportWalker(rt.Realm(), moejs.DecodeOptions{
		MaxBytes: 32 * 1024,
		MaxNodes: 10000,
	}).toGo(single, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
}
