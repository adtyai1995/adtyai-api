package router

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type pluginDispatchStateKey struct{}

type pluginDispatchState struct {
	site       *model.AdtySite
	generation *jsplugin.RoutingGeneration
	hit        atomic.Bool
	writer     *gatedResponseWriter
	requestID  string
	language   string
}

func (s *pluginDispatchState) markHit() {
	s.hit.Store(true)
	s.writer.activate()
}

type pluginRouteHandlers func(*jsplugin.RoutingGeneration, jsplugin.RouteGroup) []gin.HandlerFunc

type pluginGenerationBuilder struct {
	staticRoutes   []gin.RouteInfo
	trustedProxies []string
	routeHandlers  pluginRouteHandlers
	registerRoute  func(*gin.Engine, jsplugin.RouteGroup, []gin.HandlerFunc)
	configure      func(*gin.Engine) error
}

type pluginRouteDispatcher struct {
	registry *jsplugin.Registry
}

func SetPluginRouter(outer *gin.Engine) gin.HandlerFunc {
	trustedProxies, _, err := common.ResolveTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	dispatcher := &pluginRouteDispatcher{registry: jsplugin.DefaultRegistry}
	if err != nil {
		common.SysError(common.LogText("configure plugin router trusted proxies: %s", err.Error()))
		return dispatcher.dispatch
	}
	builder := newPluginGenerationBuilder(outer.Routes(), trustedProxies, productionPluginRouteHandlers)
	if err = jsplugin.DefaultRegistry.SetGenerationPreparer(builder.prepare); err != nil {
		common.SysError(common.LogText("build initial plugin router: %s", err.Error()))
	}
	return dispatcher.dispatch
}

func newPluginGenerationBuilder(staticRoutes []gin.RouteInfo, trustedProxies []string, handlers pluginRouteHandlers) *pluginGenerationBuilder {
	builder := &pluginGenerationBuilder{
		staticRoutes:   append([]gin.RouteInfo(nil), staticRoutes...),
		trustedProxies: append([]string(nil), trustedProxies...),
		routeHandlers:  handlers,
	}
	builder.registerRoute = func(engine *gin.Engine, group jsplugin.RouteGroup, routeHandlers []gin.HandlerFunc) {
		engine.Handle(group.Method, group.GinPath, routeHandlers...)
	}
	builder.configure = func(engine *gin.Engine) error {
		return common.ConfigureTrustedProxies(engine, builder.trustedProxies)
	}
	return builder
}

func productionPluginRouteHandlers(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
	binding := group.Bindings[0]
	pinRoute := func(c *gin.Context) {
		if abortPluginRelayHostDisallowed(c) {
			return
		}
		pinnedGeneration := generation
		if state, _ := c.Request.Context().Value(pluginDispatchStateKey{}).(*pluginDispatchState); state != nil && state.generation != nil {
			pinnedGeneration = state.generation
		}
		c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
			Generation: pinnedGeneration,
			Plugin:     binding.Plugin,
		})
		c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{
			Generation: pinnedGeneration,
			Plugin:     binding.Plugin,
			Route:      binding.Route,
			Candidates: group.Bindings,
		})
		logger.LogDebug(
			c,
			"task_plugin subsystem=router event=route_matched generation=%d plugin=%q version=%q method=%q route_type=%q",
			pinnedGeneration.Number,
			binding.Plugin.Meta.Key,
			binding.Plugin.Meta.Version,
			binding.Route.Method,
			binding.Route.Type,
		)
		c.Next()
		logger.LogDebug(
			c,
			"task_plugin subsystem=router event=route_complete generation=%d plugin=%q method=%q status=%d",
			pinnedGeneration.Number,
			binding.Plugin.Meta.Key,
			binding.Route.Method,
			c.Writer.Status(),
		)
	}
	return []gin.HandlerFunc{
		pinRoute,
		middleware.CORS(),
		middleware.TokenAuth(),
		middleware.SystemPerformanceCheck(),
		middleware.DecompressRequestMiddleware(),
		middleware.PrepareTaskPluginRoute(),
		middleware.Distribute(),
		controller.RelayTask,
	}
}

func (b *pluginGenerationBuilder) prepare(candidate, current *jsplugin.RoutingGeneration) (jsplugin.PreparedRoutingGeneration, error) {
	blocked := make(map[*jsplugin.LoadedPlugin]string)
	for {
		accepted, skipped, routingErrors := b.admitPlugins(candidate, current, blocked)
		plugins := sortedPlugins(accepted)
		filtered, err := candidate.RebuildWithPlugins(plugins)
		if err != nil {
			return jsplugin.PreparedRoutingGeneration{}, err
		}
		filtered = filtered.WithSkippedRoutes(skipped)
		engine, offender, buildErr := b.buildInnerEngine(filtered)
		if buildErr == nil {
			return jsplugin.PreparedRoutingGeneration{
				Generation: filtered.WithRuntime(engine),
				Errors:     routingErrors,
			}, nil
		}
		if offender == "" {
			return jsplugin.PreparedRoutingGeneration{}, buildErr
		}

		failedPlugin := accepted[offender]
		if failedPlugin == nil {
			return jsplugin.PreparedRoutingGeneration{}, fmt.Errorf("public route rebuild attributed failure to absent plugin %q: %w", offender, buildErr)
		}
		blocked[failedPlugin] = fmt.Sprintf("plugin %s rejected while rebuilding public routes: %v", offender, buildErr)
	}
}

func (b *pluginGenerationBuilder) admitPlugins(
	candidate, current *jsplugin.RoutingGeneration,
	blocked map[*jsplugin.LoadedPlugin]string,
) (map[string]*jsplugin.LoadedPlugin, []jsplugin.SkippedRoute, map[string]string) {
	accepted := make(map[string]*jsplugin.LoadedPlugin)
	acceptedActive := make(map[string][]jsplugin.RouteBinding)
	skipped := make([]jsplugin.SkippedRoute, 0)
	currentByKey := make(map[string]*jsplugin.LoadedPlugin)
	knownKeys := make(map[string]struct{})
	if current != nil && current.RuntimeHandler() != nil {
		for _, plugin := range current.Plugins() {
			currentByKey[plugin.Meta.Key] = plugin
			knownKeys[plugin.Meta.Key] = struct{}{}
		}
	}

	unchangedKeys := make([]string, 0)
	changedKeys := make([]string, 0)
	newFactoryKeys := make([]string, 0)
	newOverrideKeys := make([]string, 0)
	for _, plugin := range candidate.Plugins() {
		knownKeys[plugin.Meta.Key] = struct{}{}
		incumbent, existed := currentByKey[plugin.Meta.Key]
		switch {
		case existed && incumbent == plugin:
			unchangedKeys = append(unchangedKeys, plugin.Meta.Key)
		case existed:
			changedKeys = append(changedKeys, plugin.Meta.Key)
		case candidate.FactoryKey(plugin.Meta.Key):
			newFactoryKeys = append(newFactoryKeys, plugin.Meta.Key)
		default:
			newOverrideKeys = append(newOverrideKeys, plugin.Meta.Key)
		}
	}
	sort.Strings(unchangedKeys)
	sort.Strings(changedKeys)
	sort.Strings(newFactoryKeys)
	sort.Strings(newOverrideKeys)

	routingErrors := make(map[string]string)
	orderedKeys := append(unchangedKeys, changedKeys...)
	orderedKeys = append(orderedKeys, newFactoryKeys...)
	orderedKeys = append(orderedKeys, newOverrideKeys...)
	rejectedKeys := make([]string, 0)
	for _, key := range orderedKeys {
		plugin, _ := candidate.Get(key)
		if blockedError := blocked[plugin]; blockedError != "" {
			routingErrors[key] = blockedError
		} else if activeBindings, pluginSkipped, err := b.admitPluginRoutes(plugin, candidate, knownKeys, acceptedActive); err != nil {
			routingErrors[key] = fmt.Sprintf("plugin %s rejected from public routes: %v", key, err)
		} else {
			accepted[key] = plugin
			acceptedActive[key] = activeBindings
			skipped = append(skipped, pluginSkipped...)
			continue
		}
		rejectedKeys = append(rejectedKeys, key)
	}

	for _, key := range rejectedKeys {
		plugin, _ := candidate.Get(key)
		incumbent := currentByKey[key]
		if incumbent == nil || incumbent == plugin || !candidate.RetainsIncumbent(key) {
			continue
		}
		if blockedError := blocked[incumbent]; blockedError != "" {
			routingErrors[key] = blockedError
			continue
		}
		if activeBindings, pluginSkipped, err := b.admitPluginRoutes(incumbent, candidate, knownKeys, acceptedActive); err == nil {
			accepted[key] = incumbent
			acceptedActive[key] = activeBindings
			skipped = append(skipped, pluginSkipped...)
		}
	}
	return accepted, skipped, routingErrors
}

func (b *pluginGenerationBuilder) admitPluginRoutes(
	plugin *jsplugin.LoadedPlugin,
	candidate *jsplugin.RoutingGeneration,
	knownKeys map[string]struct{},
	acceptedActive map[string][]jsplugin.RouteBinding,
) ([]jsplugin.RouteBinding, []jsplugin.SkippedRoute, error) {
	bindings := jsplugin.PluginRouteBindings(plugin)
	active := make([]jsplugin.RouteBinding, 0, len(bindings))
	pluginSkipped := make([]jsplugin.SkippedRoute, 0)
	for _, binding := range bindings {
		canSkip := !binding.Pinned && !binding.OwnPrefix
		firstSegment := routeFirstSegment(binding.Route.Path)
		if firstSegment == "api" {
			if canSkip {
				pluginSkipped = append(pluginSkipped, jsplugin.SkippedRoute{
					PluginKey: plugin.Meta.Key,
					Route:     binding.Route,
					Reason:    "host_namespace",
				})
				continue
			}
			return nil, nil, fmt.Errorf("route %s %s enters reserved host namespace /api", binding.Route.Method, binding.Route.Path)
		}
		if staticRoute, conflicted := b.findStaticRouteConflict(binding.Route); conflicted {
			if canSkip {
				pluginSkipped = append(pluginSkipped, jsplugin.SkippedRoute{
					PluginKey: plugin.Meta.Key,
					Route:     binding.Route,
					Reason:    "host_route",
				})
				continue
			}
			return nil, nil, fmt.Errorf("route %s %s intersects static route %s %s", binding.Route.Method, binding.Route.Path, staticRoute.Method, staticRoute.Path)
		}
		if canSkip && firstSegment != "" && firstSegment != plugin.Meta.Key {
			_, isKnownKey := knownKeys[firstSegment]
			if isKnownKey || (candidate != nil && candidate.FactoryKey(firstSegment)) {
				pluginSkipped = append(pluginSkipped, jsplugin.SkippedRoute{
					PluginKey: plugin.Meta.Key,
					Route:     binding.Route,
					Reason:    "key_namespace",
				})
				continue
			}
		}
		active = append(active, binding)
	}

	for index, left := range active {
		for _, right := range active[index+1:] {
			if left.Route.Method != right.Route.Method {
				continue
			}
			if routePatternsIntersect(left.Route.Path, right.Route.Path) {
				return nil, nil, fmt.Errorf("routes %s %s and %s overlap", left.Route.Method, left.Route.Path, right.Route.Path)
			}
			if !routesGinShapeCompatible(left.Route.Path, right.Route.Path) {
				return nil, nil, fmt.Errorf("routes %s %s and %s use incompatible wildcard shapes", left.Route.Method, left.Route.Path, right.Route.Path)
			}
		}
	}

	otherKeys := make([]string, 0, len(acceptedActive))
	for otherKey := range acceptedActive {
		if otherKey != plugin.Meta.Key {
			otherKeys = append(otherKeys, otherKey)
		}
	}
	sort.Strings(otherKeys)
	for _, otherKey := range otherKeys {
		for _, binding := range active {
			for _, otherBinding := range acceptedActive[otherKey] {
				if binding.Route.Method != otherBinding.Route.Method {
					continue
				}
				if routePatternsIntersect(binding.Route.Path, otherBinding.Route.Path) {
					return nil, nil, fmt.Errorf("route %s %s overlaps plugin %s route %s %s", binding.Route.Method, binding.Route.Path, otherKey, otherBinding.Route.Method, otherBinding.Route.Path)
				}
				if !routesGinShapeCompatible(binding.Route.Path, otherBinding.Route.Path) {
					return nil, nil, fmt.Errorf("route %s %s is structurally incompatible with plugin %s route %s", binding.Route.Method, binding.Route.Path, otherKey, otherBinding.Route.Path)
				}
			}
		}
	}
	return active, pluginSkipped, nil
}

func (b *pluginGenerationBuilder) findStaticRouteConflict(route jsplugin.Route) (gin.RouteInfo, bool) {
	for _, staticRoute := range b.staticRoutes {
		if !strings.EqualFold(route.Method, staticRoute.Method) {
			continue
		}
		if staticRouteConflictsWithPluginPath(route.Path, staticRoute.Path) {
			return staticRoute, true
		}
	}
	return gin.RouteInfo{}, false
}

func (b *pluginGenerationBuilder) buildInnerEngine(generation *jsplugin.RoutingGeneration) (engine *gin.Engine, offender string, err error) {
	currentPlugin := ""
	defer func() {
		if recovered := recover(); recovered != nil {
			offender = currentPlugin
			err = fmt.Errorf("inner Gin registration panic: %v", recovered)
			engine = nil
		}
	}()

	engine = gin.New()
	engine.RedirectTrailingSlash = false
	engine.HandleMethodNotAllowed = true
	if err = b.configure(engine); err != nil {
		return nil, "", err
	}
	engine.Use(importPluginDispatchState())
	engine.Use(pluginRouteRecovery())
	engine.Use(middleware.BodyStorageCleanup())
	corsHandler := middleware.CORS()
	engine.NoMethod(func(c *gin.Context) {
		markPluginRouteHit(c)
		if abortPluginRelayHostDisallowed(c) {
			return
		}
		if c.Request.Method == http.MethodOptions {
			corsHandler(c)
			if !c.IsAborted() {
				c.AbortWithStatus(http.StatusNoContent)
			}
			return
		}
		generation := uint64(0)
		if state, _ := c.Request.Context().Value(pluginDispatchStateKey{}).(*pluginDispatchState); state != nil && state.generation != nil {
			generation = state.generation.Number
		}
		logger.LogDebug(
			c,
			"task_plugin subsystem=router event=method_not_allowed generation=%d request_method=%q status=%d",
			generation,
			c.Request.Method,
			http.StatusMethodNotAllowed,
		)
		c.AbortWithStatus(http.StatusMethodNotAllowed)
	})

	for _, group := range generation.RouteGroups() {
		if len(group.Bindings) == 0 {
			continue
		}
		currentPlugin = group.Bindings[0].Plugin.Meta.Key
		b.registerRoute(engine, group, b.routeHandlers(generation, group))
	}
	currentPlugin = ""
	return engine, "", nil
}

func importPluginDispatchState() gin.HandlerFunc {
	return func(c *gin.Context) {
		state, _ := c.Request.Context().Value(pluginDispatchStateKey{}).(*pluginDispatchState)
		if state != nil {
			if state.site != nil {
				c.Set(service.AdtySiteContextKey, state.site)
			}
			if c.FullPath() != "" {
				state.markHit()
			}
			if state.requestID != "" {
				c.Set(common.RequestIdKey, state.requestID)
			}
			if state.language != "" {
				c.Set(string(constant.ContextKeyLanguage), state.language)
			}
		}
		c.Set(middleware.RouteTagKey, "relay")
		c.Next()
	}
}

func markPluginRouteHit(c *gin.Context) {
	state, _ := c.Request.Context().Value(pluginDispatchStateKey{}).(*pluginDispatchState)
	if state != nil {
		state.markHit()
	}
}

// abortPluginRelayHostDisallowed answers 403 api_domain_required, and reports
// true, when the request's host may not carry relay calls (the website domain).
// Every way into a plugin route has to apply it before anything is forwarded:
// the matched route's pinRoute and the engine's method-not-allowed handler.
func abortPluginRelayHostDisallowed(c *gin.Context) bool {
	if service.AdtyHostAllowsRelay(c.Request.Host) {
		return false
	}
	// Gin has already listed the methods the path accepts; that must not reach a
	// caller who is not allowed to use plugin routes at all.
	c.Writer.Header().Del("Allow")
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error": gin.H{
			"message": i18n.T(c, i18n.MsgAdtyRelayHostDisallowed),
			"type":    "invalid_request_error",
			"code":    "api_domain_required",
		},
	})
	return true
}

func pluginRouteRecovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recover() == nil {
				return
			}
			common.SysError(common.LogText("panic recovered in plugin route"))
			if pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedRoute); exists {
				if pinned, ok := pinnedValue.(jsplugin.PinnedRoute); ok && pinned.Plugin != nil && pinned.Generation != nil {
					logger.LogDebug(
						c,
						"task_plugin subsystem=router event=panic_recovered generation=%d plugin=%q method=%q",
						pinned.Generation.Number,
						pinned.Plugin.Meta.Key,
						pinned.Route.Method,
					)
				}
			}
			c.Abort()
			if !c.Writer.Written() {
				c.JSON(http.StatusInternalServerError, gin.H{
					"error": gin.H{
						"message": "internal plugin route error",
						"type":    "plugin_route_error",
					},
				})
			}
		}()
		c.Next()
	}
}

func (d *pluginRouteDispatcher) dispatch(c *gin.Context) {
	if !d.tryDispatch(c) {
		c.Next()
	}
}

func (d *pluginRouteDispatcher) tryDispatch(c *gin.Context) bool {
	generation := d.registry.Generation()
	if generation == nil || generation.RuntimeHandler() == nil {
		return false
	}

	previousTag, hadPreviousTag := c.Get(middleware.RouteTagKey)
	c.Set(middleware.RouteTagKey, "relay")
	originalContext := c.Request.Context()
	state := &pluginDispatchState{
		site:       service.AdtySiteForRequest(c),
		generation: generation,
		requestID:  c.GetString(common.RequestIdKey),
		language:   c.GetString(string(constant.ContextKeyLanguage)),
	}
	gatedWriter := newGatedResponseWriter(c.Writer)
	state.writer = gatedWriter
	c.Request = c.Request.WithContext(context.WithValue(originalContext, pluginDispatchStateKey{}, state))

	generation.RuntimeHandler().ServeHTTP(gatedWriter, c.Request)
	if state.hit.Load() {
		if !c.Writer.Written() {
			c.Writer.WriteHeaderNow()
		}
		c.Abort()
		return true
	}

	c.Request = c.Request.WithContext(originalContext)
	if hadPreviousTag {
		c.Set(middleware.RouteTagKey, previousTag)
	} else {
		delete(c.Keys, middleware.RouteTagKey)
	}
	return false
}

type gatedResponseWriter struct {
	underlying    gin.ResponseWriter
	privateHeader http.Header
	active        atomic.Bool
	activateOnce  sync.Once
	pendingStatus int
}

func newGatedResponseWriter(underlying gin.ResponseWriter) *gatedResponseWriter {
	return &gatedResponseWriter{
		underlying:    underlying,
		privateHeader: underlying.Header().Clone(),
	}
}

func (w *gatedResponseWriter) activate() {
	w.activateOnce.Do(func() {
		target := w.underlying.Header()
		for key := range target {
			target.Del(key)
		}
		for key, values := range w.privateHeader {
			target[key] = append([]string(nil), values...)
		}
		w.active.Store(true)
		if w.pendingStatus != 0 {
			w.underlying.WriteHeader(w.pendingStatus)
		}
	})
}

func (w *gatedResponseWriter) Header() http.Header {
	if w.active.Load() {
		return w.underlying.Header()
	}
	return w.privateHeader
}

func (w *gatedResponseWriter) WriteHeader(statusCode int) {
	if w.active.Load() {
		w.underlying.WriteHeader(statusCode)
		return
	}
	if w.pendingStatus == 0 {
		w.pendingStatus = statusCode
	}
}

func (w *gatedResponseWriter) Write(data []byte) (int, error) {
	if !w.active.Load() {
		return len(data), nil
	}
	return w.underlying.Write(data)
}

func (w *gatedResponseWriter) Flush() {
	if w.active.Load() {
		w.underlying.Flush()
	}
}

func (w *gatedResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if !w.active.Load() {
		return nil, nil, errors.New("cannot hijack an unmatched plugin route")
	}
	return w.underlying.Hijack()
}

func (w *gatedResponseWriter) CloseNotify() <-chan bool {
	if w.active.Load() {
		return w.underlying.CloseNotify()
	}
	never := make(chan bool)
	return never
}

func (w *gatedResponseWriter) Push(target string, options *http.PushOptions) error {
	if !w.active.Load() {
		return http.ErrNotSupported
	}
	pusher := w.underlying.Pusher()
	if pusher == nil {
		return http.ErrNotSupported
	}
	return pusher.Push(target, options)
}

func sortedPluginKeys(plugins map[string]*jsplugin.LoadedPlugin) []string {
	keys := make([]string, 0, len(plugins))
	for key := range plugins {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedPlugins(plugins map[string]*jsplugin.LoadedPlugin) []*jsplugin.LoadedPlugin {
	keys := sortedPluginKeys(plugins)
	sorted := make([]*jsplugin.LoadedPlugin, 0, len(keys))
	for _, key := range keys {
		sorted = append(sorted, plugins[key])
	}
	return sorted
}

type routePatternSegment struct {
	value    string
	dynamic  bool
	catchAll bool
}

func parseRoutePattern(routePath string) []routePatternSegment {
	parts := strings.Split(strings.TrimPrefix(routePath, "/"), "/")
	segments := make([]routePatternSegment, 0, len(parts))
	for _, part := range parts {
		segments = append(segments, routePatternSegment{
			value:    part,
			dynamic:  strings.HasPrefix(part, ":") || strings.HasPrefix(part, "*"),
			catchAll: strings.HasPrefix(part, "*"),
		})
	}
	return segments
}

func routePatternsIntersect(leftPath, rightPath string) bool {
	left := parseRoutePattern(leftPath)
	right := parseRoutePattern(rightPath)
	for index := 0; ; index++ {
		leftDone := index >= len(left)
		rightDone := index >= len(right)
		if leftDone || rightDone {
			return leftDone && rightDone
		}
		if left[index].catchAll || right[index].catchAll {
			return true
		}
		if !left[index].dynamic && !right[index].dynamic && left[index].value != right[index].value {
			return false
		}
		if (left[index].dynamic && right[index].value == "") || (right[index].dynamic && left[index].value == "") {
			return false
		}
	}
}

func routeFirstSegment(routePath string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(routePath, "/"), "/")
	return first
}

func routesGinShapeCompatible(leftPath, rightPath string) bool {
	left := parseRoutePattern(leftPath)
	right := parseRoutePattern(rightPath)
	limit := min(len(right), len(left))
	for index := range limit {
		leftSegment := left[index]
		rightSegment := right[index]
		if leftSegment.catchAll || rightSegment.catchAll {
			return leftSegment.catchAll && rightSegment.catchAll
		}
		if !leftSegment.dynamic && !rightSegment.dynamic {
			if leftSegment.value != rightSegment.value {
				return true
			}
			continue
		}
		if leftSegment.dynamic && rightSegment.dynamic {
			continue
		}
		return true
	}
	return true
}

// routePatternCovers reports whether every concrete path matched by targetPath
// is also matched by coverPath.
func routePatternCovers(coverPath, targetPath string) bool {
	cover := parseRoutePattern(coverPath)
	target := parseRoutePattern(targetPath)
	for index := 0; ; index++ {
		coverDone := index >= len(cover)
		targetDone := index >= len(target)
		if coverDone || targetDone {
			return coverDone && targetDone
		}
		if cover[index].catchAll {
			return true
		}
		if target[index].catchAll {
			return false
		}
		if cover[index].dynamic {
			if !target[index].dynamic && target[index].value == "" {
				return false
			}
			continue
		}
		if target[index].dynamic || cover[index].value != target[index].value {
			return false
		}
	}
}

func staticRouteConflictsWithPluginPath(pluginPath, staticPath string) bool {
	if strings.Contains(pluginPath, "/*") && routeIntersectsStaticRoute(pluginPath, staticPath) {
		return true
	}
	if routePatternCovers(staticPath, pluginPath) {
		return true
	}
	if catchAllIndex := strings.LastIndex(staticPath, "/*"); catchAllIndex >= 0 && catchAllIndex+2 < len(staticPath) {
		prefix := staticPath[:catchAllIndex]
		return routePatternCovers(prefix, pluginPath) || routePatternCovers(prefix+"/", pluginPath)
	}
	if staticPath == "/" {
		return false
	}
	alternate := strings.TrimSuffix(staticPath, "/")
	if alternate == staticPath {
		alternate += "/"
	}
	return routePatternCovers(alternate, pluginPath)
}

func routeIntersectsStaticRoute(pluginPath, staticPath string) bool {
	if routePatternsIntersect(pluginPath, staticPath) {
		return true
	}
	if catchAllIndex := strings.LastIndex(staticPath, "/*"); catchAllIndex >= 0 && catchAllIndex+2 < len(staticPath) {
		prefix := staticPath[:catchAllIndex]
		if routePatternsIntersect(pluginPath, prefix) || routePatternsIntersect(pluginPath, prefix+"/") {
			return true
		}
		return false
	}
	if staticPath == "/" {
		return false
	}
	alternate := strings.TrimSuffix(staticPath, "/")
	if alternate == staticPath {
		alternate += "/"
	}
	return routePatternsIntersect(pluginPath, alternate)
}
