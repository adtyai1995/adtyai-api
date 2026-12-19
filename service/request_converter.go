package service

import (
	"context"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

type relayConvertGinContextKey struct{}

func withRelayConvertGinContext(c *gin.Context) context.Context {
	if c == nil {
		return context.Background()
	}
	return context.WithValue(c, relayConvertGinContextKey{}, c)
}

func ginContextFromContext(ctx context.Context) *gin.Context {
	if ctx == nil {
		return nil
	}
	if ginCtx, ok := ctx.(*gin.Context); ok {
		return ginCtx
	}
	if ginCtx, ok := ctx.Value(relayConvertGinContextKey{}).(*gin.Context); ok && ginCtx != nil {
		return ginCtx
	}
	if ginCtx, ok := ctx.Value(gin.ContextKey).(*gin.Context); ok && ginCtx != nil {
		return ginCtx
	}
	return nil
}

func init() {
	relayconvert.SetMediaResolver(relayconvert.MediaResolver{
		// relayconvert is gin-free and wraps ctx via context.WithValue; recover
		// the underlying *gin.Context through the context value chain so request
		// caching, disk-cache cleanup, and cancellation keep working.
		GetBase64Data: func(ctx context.Context, source types.FileSource, reason ...string) (string, string, error) {
			return GetBase64DataWithContext(ctx, ginContextFromContext(ctx), source, reason...)
		},
		DecodeBase64FileData: DecodeBase64FileData,
	})
}

func ConvertRequest(c *gin.Context, info *relaycommon.RelayInfo, target types.RelayFormat, request any) (*relayconvert.RequestResult, error) {
	result, err := relayconvert.ConvertRequest(withRelayConvertGinContext(c), info, target, request)
	if result != nil {
		info.RecordConversionDiagnostics(c, result.Diagnostics)
	}
	return result, err
}

func ConvertRequestByID(c *gin.Context, info *relaycommon.RelayInfo, converter string, request any) (*relayconvert.RequestResult, error) {
	result, err := relayconvert.ConvertRequestByID(withRelayConvertGinContext(c), info, converter, request)
	if result != nil {
		info.RecordConversionDiagnostics(c, result.Diagnostics)
	}
	return result, err
}

func ConvertRequestVia(c *gin.Context, info *relaycommon.RelayInfo, request any, path ...types.RelayFormat) (*relayconvert.RequestResult, error) {
	result, err := relayconvert.ConvertRequestVia(withRelayConvertGinContext(c), info, request, path...)
	if result != nil {
		info.RecordConversionDiagnostics(c, result.Diagnostics)
	}
	return result, err
}
