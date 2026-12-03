package jsplugin

import (
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

type compiledRouteMatcher struct {
	method   string
	segments []string
}

// RoutingGeneration is an immutable, request-pinnable view of all effective
// plugins and their deterministic routing indexes.
type RoutingGeneration struct {
	Number      uint64
	PublishedAt time.Time

	enabled              bool
	byKey                map[string]*LoadedPlugin
	byModel              map[string]*LoadedPlugin
	modelPlugins         map[string][]*LoadedPlugin
	canonicalModelByFold map[string]string
	byChannelType        map[int]*LoadedPlugin
	routeIndex           map[string][]RouteBinding
	protocolIndex        map[string][]ProtocolBinding
	plugins              []*LoadedPlugin
	routes               []RouteBinding
	activeRouteMatchers  []compiledRouteMatcher
	factoryKeys          map[string]struct{}
	skipped              []SkippedRoute
	runtime              http.Handler
	retainCurrent        map[string]struct{}
}

func (g *RoutingGeneration) Get(key string) (*LoadedPlugin, bool) {
	if g == nil {
		return nil, false
	}
	plugin, ok := g.byKey[key]
	return plugin, ok
}

func (g *RoutingGeneration) GetByChannelType(channelType int) (*LoadedPlugin, bool) {
	if g == nil || channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
		return nil, false
	}
	plugin, ok := g.byChannelType[channelType]
	return plugin, ok
}

// GetByModel returns the deterministic effective plugin metadata used for a
// model-level host concern such as billing. When multiple providers expose the
// same model name, the first plugin in generation order owns that shared
// metadata view.
func (g *RoutingGeneration) GetByModel(model string) (*LoadedPlugin, bool) {
	if g == nil || model == "" {
		return nil, false
	}
	plugin, ok := g.byModel[model]
	return plugin, ok
}

// PluginsByModel returns all plugins declaring model, in ascending key order.
func (g *RoutingGeneration) PluginsByModel(model string) []*LoadedPlugin {
	if g == nil {
		return nil
	}
	return slices.Clone(g.modelPlugins[model])
}

// SharedModel reports whether multiple plugins declare a model without copying
// its provider list on the relay hot path.
func (g *RoutingGeneration) SharedModel(model string) bool {
	return g != nil && len(g.modelPlugins[model]) >= 2
}

// CanonicalModel returns the declared spelling for model. An exact byModel
// hit wins and returns the input unchanged; otherwise the ASCII-folded
// index is consulted. Miss and nil-receiver return ("", false).
func (g *RoutingGeneration) CanonicalModel(model string) (string, bool) {
	if g == nil || model == "" {
		return "", false
	}
	if _, ok := g.byModel[model]; ok {
		return model, true
	}
	declared, ok := g.canonicalModelByFold[asciiFold(model)]
	return declared, ok
}

// LookupDeclaredRoute resolves a manifest path declaration, or its /{key}
// copy, to the first binding in ascending key order. It does not match an
// incoming concrete URL; runtime matching is delegated to Gin.
func (g *RoutingGeneration) LookupDeclaredRoute(method, path string) (RouteBinding, bool) {
	bindings := g.LookupDeclaredRoutes(method, path)
	if len(bindings) == 0 {
		return RouteBinding{}, false
	}
	return bindings[0], true
}

// LookupDeclaredRoutes returns every binding of a path shape, in ascending
// key order.
func (g *RoutingGeneration) LookupDeclaredRoutes(method, path string) []RouteBinding {
	if g == nil {
		return nil
	}
	normalizedMethod, err := normalizeRouteMethod(method)
	if err != nil {
		return nil
	}
	shape, err := routePathShape(path)
	if err != nil {
		return nil
	}
	return slices.Clone(g.routeIndex[normalizedMethod+" "+shape])
}

func (g *RoutingGeneration) LookupEndpoint(method, path, model string) (ProtocolBinding, bool) {
	if g == nil {
		return ProtocolBinding{}, false
	}
	normalizedMethod, err := normalizeRouteMethod(method)
	if err != nil {
		return ProtocolBinding{}, false
	}
	bindings := g.protocolIndex[endpointIndexKey(normalizedMethod, path, model)]
	if len(bindings) == 0 {
		return ProtocolBinding{}, false
	}
	return bindings[0], true
}

// LookupEndpointCandidates returns every plugin that can serve a shared model
// endpoint, in ascending key order. Each candidate decodes before distribution.
func (g *RoutingGeneration) LookupEndpointCandidates(method, path, model string) []ProtocolBinding {
	if g == nil {
		return nil
	}
	normalizedMethod, err := normalizeRouteMethod(method)
	if err != nil {
		return nil
	}
	bindings := g.protocolIndex[endpointIndexKey(normalizedMethod, path, model)]
	return append([]ProtocolBinding(nil), bindings...)
}

func (g *RoutingGeneration) Plugins() []*LoadedPlugin {
	if g == nil {
		return nil
	}
	return append([]*LoadedPlugin(nil), g.plugins...)
}

func (g *RoutingGeneration) Routes() []RouteBinding {
	if g == nil {
		return nil
	}
	return append([]RouteBinding(nil), g.routes...)
}

// MatchesRoute reports whether concretePath (with actual parameter values, not
// declared :param templates) matches any active (non-skipped) plugin route
// declared for method (or any method when method is empty). Used by site
// middleware (R1-098).
func (g *RoutingGeneration) MatchesRoute(method, concretePath string) bool {
	if g == nil || len(g.routes) == 0 || concretePath == "" {
		return false
	}
	cleaned := path.Clean("/" + strings.TrimLeft(concretePath, "/"))
	reqSegs := splitCleanPathSegments(cleaned)
	if len(reqSegs) == 0 {
		return false
	}
	wantMethod := strings.ToUpper(strings.TrimSpace(method))
	matchers := g.activeRouteMatchers
	if matchers == nil && len(g.routes) > 0 {
		matchers = compileActiveRouteMatchers(g.routes, g.skipped)
	}
	for _, matcher := range matchers {
		if wantMethod != "" && matcher.method != wantMethod {
			continue
		}
		if matchRouteSegments(matcher.segments, reqSegs) {
			return true
		}
	}
	return false
}

func compileActiveRouteMatchers(routes []RouteBinding, skipped []SkippedRoute) []compiledRouteMatcher {
	if len(routes) == 0 {
		return nil
	}
	var skippedSet map[string]struct{}
	if len(skipped) > 0 {
		skippedSet = make(map[string]struct{}, len(skipped))
		for _, route := range skipped {
			skippedSet[route.PluginKey+" "+route.Route.Method+" "+route.Route.Path] = struct{}{}
		}
	}
	matchers := make([]compiledRouteMatcher, 0, len(routes))
	for _, rb := range routes {
		if skippedSet != nil && rb.Plugin != nil {
			if _, skip := skippedSet[rb.Plugin.Meta.Key+" "+rb.Route.Method+" "+rb.Route.Path]; skip {
				continue
			}
		}
		matchers = append(matchers, compiledRouteMatcher{
			method:   strings.ToUpper(strings.TrimSpace(rb.Route.Method)),
			segments: splitCleanPathSegments(rb.Route.Path),
		})
	}
	return matchers
}

func splitCleanPathSegments(p string) []string {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func matchRouteSegments(pattern, actual []string) bool {
	for i, seg := range pattern {
		if strings.HasPrefix(seg, "*") {
			return i < len(actual)
		}
		if i >= len(actual) {
			return false
		}
		if strings.HasPrefix(seg, ":") {
			if actual[i] == "" {
				return false
			}
			continue
		}
		if seg != actual[i] {
			return false
		}
	}
	return len(pattern) == len(actual)
}

// RouteGroups returns the inner router's registrations: one per method and
// path shape, without the skipped routes.
func (g *RoutingGeneration) RouteGroups() []RouteGroup {
	if g == nil {
		return nil
	}
	skipped := make(map[string]struct{}, len(g.skipped))
	for _, route := range g.skipped {
		skipped[route.PluginKey+" "+route.Route.Method+" "+route.Route.Path] = struct{}{}
	}
	groups := make([]RouteGroup, 0, len(g.routes))
	positions := make(map[string]int, len(g.routes))
	for _, binding := range g.routes {
		if _, skip := skipped[binding.Plugin.Meta.Key+" "+binding.Route.Method+" "+binding.Route.Path]; skip {
			continue
		}
		shape, err := routePathShape(binding.Route.Path)
		if err != nil {
			continue
		}
		indexKey := binding.Route.Method + " " + shape
		position, exists := positions[indexKey]
		if !exists {
			segments := strings.Split(strings.TrimPrefix(shape, "/"), "/")
			for index, segment := range segments {
				if segment == ":" || segment == "*" {
					segments[index] = segment + "s" + strconv.Itoa(index)
				}
			}
			position = len(groups)
			positions[indexKey] = position
			groups = append(groups, RouteGroup{Method: binding.Route.Method, Shape: shape, GinPath: "/" + strings.Join(segments, "/")})
		}
		groups[position].Bindings = append(groups[position].Bindings, binding)
	}
	return groups
}

// RouteParams names the inner router's positional wildcards after the
// parameters route declares.
func RouteParams(params gin.Params, route Route) map[string]string {
	named := make(map[string]string, len(params))
	for index, segment := range strings.Split(strings.TrimPrefix(route.Path, "/"), "/") {
		name, wildcard := strings.CutPrefix(segment, ":")
		if !wildcard {
			name, wildcard = strings.CutPrefix(segment, "*")
		}
		if !wildcard {
			continue
		}
		if value, found := params.Get("s" + strconv.Itoa(index)); found {
			named[name] = value
		}
	}
	return named
}

// FactoryKey reports whether key belongs to a built-in plugin, whether or not
// an override or the disabled list replaces it in this generation.
func (g *RoutingGeneration) FactoryKey(key string) bool {
	if g == nil {
		return false
	}
	_, found := g.factoryKeys[key]
	return found
}

// SkippedRoutes returns the declared top-level routes the gateway does not
// register.
func (g *RoutingGeneration) SkippedRoutes() []SkippedRoute {
	if g == nil {
		return nil
	}
	return slices.Clone(g.skipped)
}

// WithSkippedRoutes returns a shallow immutable copy that leaves the given
// routes out of RouteGroups. Callers use it before publication.
func (g *RoutingGeneration) WithSkippedRoutes(skipped []SkippedRoute) *RoutingGeneration {
	if g == nil {
		return nil
	}
	prepared := *g
	prepared.skipped = slices.Clone(skipped)
	prepared.activeRouteMatchers = compileActiveRouteMatchers(prepared.routes, prepared.skipped)
	return &prepared
}

// RuntimeHandler is the inner router built for this exact generation. It is
// published in the same atomic pointer as the routing indexes.
func (g *RoutingGeneration) RuntimeHandler() http.Handler {
	if g == nil {
		return nil
	}
	return g.runtime
}

func (g *RoutingGeneration) RetainsIncumbent(key string) bool {
	if g == nil {
		return false
	}
	_, retained := g.retainCurrent[key]
	return retained
}

// RebuildWithPlugins creates a generation from the supplied exact plugin
// pointers. It is used when a rejected hot update must retain the incumbent
// runtime object for that key.
func (g *RoutingGeneration) RebuildWithPlugins(plugins []*LoadedPlugin) (*RoutingGeneration, error) {
	if g == nil {
		return nil, fmt.Errorf("cannot rebuild a nil routing generation")
	}
	byKey := make(map[string]*LoadedPlugin, len(plugins))
	for _, plugin := range plugins {
		if plugin == nil {
			return nil, fmt.Errorf("cannot rebuild routing generation with a nil plugin")
		}
		if _, exists := g.byKey[plugin.Meta.Key]; !exists {
			return nil, fmt.Errorf("plugin %q is not present in routing generation %d", plugin.Meta.Key, g.Number)
		}
		if _, duplicate := byKey[plugin.Meta.Key]; duplicate {
			return nil, fmt.Errorf("plugin %q appears more than once in routing generation rebuild", plugin.Meta.Key)
		}
		byKey[plugin.Meta.Key] = plugin
	}
	rebuilt, err := buildRoutingGeneration(byKey, nil, g.Number)
	if err != nil {
		return nil, err
	}
	rebuilt.PublishedAt = g.PublishedAt
	rebuilt.enabled = g.enabled
	rebuilt.factoryKeys = cloneStringSet(g.factoryKeys)
	if len(g.skipped) > 0 {
		rebuilt.skipped = make([]SkippedRoute, 0, len(g.skipped))
		for _, route := range g.skipped {
			if _, exists := byKey[route.PluginKey]; exists {
				rebuilt.skipped = append(rebuilt.skipped, route)
			}
		}
	}
	rebuilt.activeRouteMatchers = compileActiveRouteMatchers(rebuilt.routes, rebuilt.skipped)
	rebuilt.retainCurrent = cloneStringSet(g.retainCurrent)
	return rebuilt, nil
}

// WithRuntime returns a shallow immutable copy carrying the prepared inner
// handler. Callers use it before publication; published generations must not
// be mutated.
func (g *RoutingGeneration) WithRuntime(handler http.Handler) *RoutingGeneration {
	if g == nil {
		return nil
	}
	prepared := *g
	prepared.runtime = handler
	return &prepared
}

func cloneStringSet(source map[string]struct{}) map[string]struct{} {
	if len(source) == 0 {
		return nil
	}
	clone := make(map[string]struct{}, len(source))
	for key := range source {
		clone[key] = struct{}{}
	}
	return clone
}

func buildRoutingGeneration(factory, override map[string]*LoadedPlugin, number uint64) (*RoutingGeneration, error) {
	effective := effectivePlugins(factory, override)
	return buildRoutingGenerationFromPlugins(effective, number)
}

func buildRoutingGenerationAdmitting(
	factory, override map[string]*LoadedPlugin,
	number uint64,
	current *RoutingGeneration,
	retainCurrent map[string]struct{},
) (*RoutingGeneration, map[string]string, error) {
	candidates := effectivePlugins(factory, override)
	accepted := make(map[string]*LoadedPlugin, len(candidates))
	currentByKey := make(map[string]*LoadedPlugin)
	if current != nil {
		for _, plugin := range current.plugins {
			currentByKey[plugin.Meta.Key] = plugin
		}
	}
	generation, err := buildRoutingGenerationFromPlugins(accepted, number)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize routing generation: %w", err)
	}

	unchangedKeys := make([]string, 0)
	changedKeys := make([]string, 0)
	newKeys := make([]string, 0)
	for key, candidate := range candidates {
		incumbent, exists := currentByKey[key]
		switch {
		case exists && candidate == incumbent:
			unchangedKeys = append(unchangedKeys, key)
		case exists:
			changedKeys = append(changedKeys, key)
		default:
			newKeys = append(newKeys, key)
		}
	}
	sort.Strings(unchangedKeys)
	sort.Strings(changedKeys)
	sort.Strings(newKeys)

	routingErrors := make(map[string]string)
	orderedKeys := append(unchangedKeys, changedKeys...)
	orderedKeys = append(orderedKeys, newKeys...)
	rejectedKeys := make([]string, 0)
	for _, key := range orderedKeys {
		candidate := candidates[key]
		accepted[key] = candidate
		trial, trialErr := buildRoutingGenerationFromPlugins(accepted, number)
		if trialErr == nil {
			generation = trial
			continue
		}
		delete(accepted, key)
		routingErrors[key] = fmt.Sprintf("plugin %s rejected from routing generation: %v", key, trialErr)
		rejectedKeys = append(rejectedKeys, key)
	}

	for _, key := range rejectedKeys {
		candidate := candidates[key]
		incumbent, hasIncumbent := currentByKey[key]
		_, mayRetain := retainCurrent[key]
		if !hasIncumbent || !mayRetain || incumbent == candidate {
			continue
		}
		accepted[key] = incumbent
		fallback, fallbackErr := buildRoutingGenerationFromPlugins(accepted, number)
		if fallbackErr == nil {
			generation = fallback
			continue
		}
		delete(accepted, key)
	}
	generation.retainCurrent = cloneStringSet(retainCurrent)
	return generation, routingErrors, nil
}

func effectivePlugins(factory, override map[string]*LoadedPlugin) map[string]*LoadedPlugin {
	effective := make(map[string]*LoadedPlugin, len(factory)+len(override))
	maps.Copy(effective, factory)
	maps.Copy(effective, override)
	return effective
}

func buildRoutingGenerationFromPlugins(effective map[string]*LoadedPlugin, number uint64) (*RoutingGeneration, error) {
	keys := make([]string, 0, len(effective))
	for key := range effective {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	generation := &RoutingGeneration{
		Number:               number,
		PublishedAt:          time.Now(),
		byKey:                make(map[string]*LoadedPlugin, len(effective)),
		byModel:              make(map[string]*LoadedPlugin),
		modelPlugins:         make(map[string][]*LoadedPlugin),
		canonicalModelByFold: make(map[string]string),
		byChannelType:        make(map[int]*LoadedPlugin),
		routeIndex:           make(map[string][]RouteBinding),
		protocolIndex:        make(map[string][]ProtocolBinding),
		plugins:              make([]*LoadedPlugin, 0, len(effective)),
	}
	for _, key := range keys {
		plugin := effective[key]
		generation.byKey[key] = plugin
		generation.plugins = append(generation.plugins, plugin)
		for _, model := range plugin.Meta.Models {
			generation.modelPlugins[model] = append(generation.modelPlugins[model], plugin)
			if _, exists := generation.byModel[model]; !exists {
				generation.byModel[model] = plugin
			}
			folded := asciiFold(model)
			if existing, exists := generation.canonicalModelByFold[folded]; exists {
				if existing != model {
					otherKey := plugin.Meta.Key
					if other, ok := generation.byModel[existing]; ok {
						otherKey = other.Meta.Key
					}
					return nil, fmt.Errorf("plugin %s model %q conflicts with plugin %s model %q", plugin.Meta.Key, model, otherKey, existing)
				}
				continue
			}
			generation.canonicalModelByFold[folded] = model
		}

		for _, channelType := range plugin.Meta.ChannelTypes {
			if channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
				continue
			}
			if other, exists := generation.byChannelType[channelType]; exists {
				return nil, fmt.Errorf("plugin %s channelType %d conflicts with plugin %s", plugin.Meta.Key, channelType, other.Meta.Key)
			}
			generation.byChannelType[channelType] = plugin
		}

		// Plugins may share a path shape; the request resolves which one
		// serves it (see PinnedRoute).
		for _, binding := range PluginRouteBindings(plugin) {
			shape, err := routePathShape(binding.Route.Path)
			if err != nil {
				return nil, err
			}
			indexKey := binding.Route.Method + " " + shape
			generation.routeIndex[indexKey] = append(generation.routeIndex[indexKey], binding)
			generation.routes = append(generation.routes, binding)
		}

		for _, claim := range plugin.Meta.Protocols {
			definition, _ := HostProtocol(claim.Name)
			boundModels := plugin.Meta.Models
			if len(claim.Models) > 0 {
				boundModels = claim.Models
			}
			for _, operation := range definition.Operations {
				if operation.ModelField == "" {
					continue
				}
				for _, method := range operation.Methods {
					for _, model := range boundModels {
						indexKey := endpointIndexKey(method, operation.Path, model)
						bindings := generation.protocolIndex[indexKey]
						if len(bindings) > 0 {
							other := bindings[0]
							if claim.Name != other.Protocol {
								return nil, fmt.Errorf("plugin %s protocol %s %s model %q conflicts with plugin %s", plugin.Meta.Key, method, operation.Path, model, other.Plugin.Meta.Key)
							}
						}
						generation.protocolIndex[indexKey] = append(bindings, ProtocolBinding{Plugin: plugin, Protocol: claim.Name, Operation: operation, Model: model})
					}
				}
			}
		}
	}
	generation.activeRouteMatchers = compileActiveRouteMatchers(generation.routes, generation.skipped)
	return generation, nil
}

// PreflightRoutingConflict reports whether admitting candidate into the
// current generation would collide on a channel type, a case-folded model
// name, a protocol-model binding, or a native route. A same-key entry is
// replaced first so re-uploading a plugin (or overriding a factory built-in)
// does not self-conflict.
func PreflightRoutingConflict(current *RoutingGeneration, candidate *LoadedPlugin) error {
	if candidate == nil {
		return fmt.Errorf("cannot preflight a nil plugin")
	}
	effective := make(map[string]*LoadedPlugin)
	number := uint64(0)
	if current != nil {
		for _, plugin := range current.Plugins() {
			effective[plugin.Meta.Key] = plugin
		}
		number = current.Number
	}
	effective[candidate.Meta.Key] = candidate
	if _, err := buildRoutingGenerationFromPlugins(effective, number); err != nil {
		return err
	}
	return preflightNativeRouteConflicts(current, candidate, effective)
}

type preflightRouteSegment struct {
	value    string
	dynamic  bool
	catchAll bool
}

func parsePreflightRoutePattern(routePath string) []preflightRouteSegment {
	parts := strings.Split(strings.TrimPrefix(routePath, "/"), "/")
	segments := make([]preflightRouteSegment, 0, len(parts))
	for _, part := range parts {
		segments = append(segments, preflightRouteSegment{
			value:    part,
			dynamic:  strings.HasPrefix(part, ":") || strings.HasPrefix(part, "*"),
			catchAll: strings.HasPrefix(part, "*"),
		})
	}
	return segments
}

func preflightRoutePatternsIntersect(leftPath, rightPath string) bool {
	left := parsePreflightRoutePattern(leftPath)
	right := parsePreflightRoutePattern(rightPath)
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

func preflightRoutesGinShapeCompatible(leftPath, rightPath string) bool {
	left := parsePreflightRoutePattern(leftPath)
	right := parsePreflightRoutePattern(rightPath)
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

func preflightRouteFirstSegment(routePath string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(routePath, "/"), "/")
	return first
}

func preflightNativeRouteConflicts(current *RoutingGeneration, candidate *LoadedPlugin, effective map[string]*LoadedPlugin) error {
	skippedSet := make(map[string]struct{})
	if current != nil {
		for _, sr := range current.SkippedRoutes() {
			skippedSet[sr.PluginKey+" "+sr.Route.Method+" "+sr.Route.Path] = struct{}{}
		}
	}
	collectActive := func(plugin *LoadedPlugin, applyCurrentSkipped bool) ([]RouteBinding, error) {
		bindings := PluginRouteBindings(plugin)
		active := make([]RouteBinding, 0, len(bindings))
		for _, binding := range bindings {
			if applyCurrentSkipped {
				if _, skip := skippedSet[plugin.Meta.Key+" "+binding.Route.Method+" "+binding.Route.Path]; skip {
					continue
				}
			}
			canSkip := !binding.Pinned && !binding.OwnPrefix
			firstSeg := preflightRouteFirstSegment(binding.Route.Path)
			if firstSeg == "api" {
				if canSkip {
					continue
				}
				return nil, fmt.Errorf("route %s %s enters reserved host namespace /api", binding.Route.Method, binding.Route.Path)
			}
			if canSkip && firstSeg != "" && firstSeg != plugin.Meta.Key {
				_, isKnown := effective[firstSeg]
				if isKnown || (current != nil && current.FactoryKey(firstSeg)) {
					continue
				}
			}
			active = append(active, binding)
		}
		return active, nil
	}

	candActive, err := collectActive(candidate, false)
	if err != nil {
		return err
	}
	for index, left := range candActive {
		for _, right := range candActive[index+1:] {
			if left.Route.Method != right.Route.Method {
				continue
			}
			if preflightRoutePatternsIntersect(left.Route.Path, right.Route.Path) {
				return fmt.Errorf("routes %s %s and %s overlap", left.Route.Method, left.Route.Path, right.Route.Path)
			}
			if !preflightRoutesGinShapeCompatible(left.Route.Path, right.Route.Path) {
				return fmt.Errorf("routes %s %s and %s use incompatible wildcard shapes", left.Route.Method, left.Route.Path, right.Route.Path)
			}
		}
	}

	otherKeys := make([]string, 0, len(effective))
	for key := range effective {
		if key != candidate.Meta.Key {
			otherKeys = append(otherKeys, key)
		}
	}
	sort.Strings(otherKeys)
	for _, otherKey := range otherKeys {
		other := effective[otherKey]
		otherActive, otherErr := collectActive(other, true)
		if otherErr != nil {
			continue
		}
		for _, binding := range candActive {
			for _, otherBinding := range otherActive {
				if binding.Route.Method != otherBinding.Route.Method {
					continue
				}
				if preflightRoutePatternsIntersect(binding.Route.Path, otherBinding.Route.Path) {
					return fmt.Errorf("route %s %s overlaps plugin %s route %s %s", binding.Route.Method, binding.Route.Path, otherKey, otherBinding.Route.Method, otherBinding.Route.Path)
				}
				if !preflightRoutesGinShapeCompatible(binding.Route.Path, otherBinding.Route.Path) {
					return fmt.Errorf("route %s %s is structurally incompatible with plugin %s route %s %s", binding.Route.Method, binding.Route.Path, otherKey, otherBinding.Route.Method, otherBinding.Route.Path)
				}
			}
		}
	}
	return nil
}
