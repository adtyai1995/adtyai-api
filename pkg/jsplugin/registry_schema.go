package jsplugin

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/constant"
)

const (
	maxMetaModels        = 512
	maxMetaRoutes        = 128
	maxMetaAllowedHosts  = 64
	maxMetaProtocols     = 16
	maxMetaUsageFields   = 64
	maxMetaUsageProfiles = 64
	maxMetaUsageEnum     = 64
	maxMetaChannelTypes  = 64
)

// UnknownMetaFieldError identifies a manifest field unsupported by this host.
type UnknownMetaFieldError struct {
	Field string
}

func (e *UnknownMetaFieldError) Error() string {
	return fmt.Sprintf("plugin meta has unknown field %q", e.Field)
}

func decodeMeta(value any) (Meta, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return Meta{}, fmt.Errorf("plugin meta must be an object")
	}
	for field := range object {
		switch field {
		case "requiredCapabilities", "submitResponseTypes", "sortPriority", "website", "apiVersion", "key", "name", "icon", "description", "version", "author", "baseUrl", "channelTypes", "channelType", "compatibleChannelTypes", "models", "fetchMode", "allowedHosts", "upstreams", "routes", "protocols", "usageSchema", "usageExamples", "usageProfiles", "auth", "endpoints", "submitPaths", "actions":
		default:
			return Meta{}, &UnknownMetaFieldError{Field: field}
		}
	}
	meta := Meta{}
	var err error
	meta.APIVersion, err = integerMetaField(object, "apiVersion")
	if err != nil {
		return Meta{}, err
	}
	if meta.Key, err = stringMetaField(object, "key"); err != nil {
		return Meta{}, err
	}
	if meta.Name, err = stringMetaField(object, "name"); err != nil {
		return Meta{}, err
	}
	if meta.Icon, err = stringMetaField(object, "icon"); err != nil {
		return Meta{}, err
	}
	if meta.SortPriority, err = integerMetaField(object, "sortPriority"); err != nil {
		return Meta{}, err
	}
	if meta.Website, err = stringMetaField(object, "website"); err != nil {
		return Meta{}, err
	}
	meta.Icon = strings.TrimSpace(meta.Icon)
	if meta.Description, err = localizedTextMetaField(object, "description", maxMetaDescriptionRunes); err != nil {
		return Meta{}, err
	}
	if meta.Version, err = stringMetaField(object, "version"); err != nil {
		return Meta{}, err
	}
	author, ok := object["author"].(map[string]any)
	if !ok {
		return Meta{}, fmt.Errorf("plugin meta author must be an object")
	}
	for field := range author {
		if field != "name" && field != "url" {
			return Meta{}, fmt.Errorf("plugin meta author has unknown field %q", field)
		}
	}
	if meta.Author.Name, err = stringMetaField(author, "name"); err != nil {
		return Meta{}, err
	}
	if rawURL, exists := author["url"]; exists {
		meta.Author.URL, ok = rawURL.(string)
		if !ok {
			return Meta{}, fmt.Errorf("plugin meta author field %q must be a string", "url")
		}
	}
	if meta.BaseURL, err = stringMetaField(object, "baseUrl"); err != nil {
		return Meta{}, err
	}
	if _, exists := object["channelType"]; exists {
		return Meta{}, fmt.Errorf("plugin meta channelType is no longer supported; declare channelTypes instead")
	}
	if _, exists := object["compatibleChannelTypes"]; exists {
		return Meta{}, fmt.Errorf("plugin meta compatibleChannelTypes is no longer supported; declare channelTypes instead")
	}
	meta.ChannelTypes, err = integerSliceMetaField(object, "channelTypes")
	if err != nil {
		return Meta{}, err
	}
	if meta.FetchMode, err = stringMetaField(object, "fetchMode"); err != nil {
		return Meta{}, err
	}
	meta.SubmitResponseTypes = []string{"json"}
	if _, present := object["submitResponseTypes"]; present {
		meta.SubmitResponseTypes, err = strictStringSlice(object, "submitResponseTypes")
		if err != nil {
			return Meta{}, err
		}
		if len(meta.SubmitResponseTypes) == 0 {
			return Meta{}, fmt.Errorf("submitResponseTypes must not be empty")
		}
		seen := make(map[string]bool)
		for _, kind := range meta.SubmitResponseTypes {
			if (kind != "json" && kind != "sse") || seen[kind] {
				return Meta{}, fmt.Errorf("invalid or duplicate submitResponseTypes value %q", kind)
			}
			seen[kind] = true
		}
	}
	meta.RequiredCapabilities, err = strictStringSlice(object, "requiredCapabilities")
	if err != nil {
		return Meta{}, err
	}
	if _, present := object["models"]; !present {
		return Meta{}, fmt.Errorf("plugin meta models is required; use an empty array for a driver without default models")
	}
	meta.Models, err = strictStringSlice(object, "models")
	if err != nil {
		return Meta{}, err
	}
	meta.AllowedHosts, err = strictStringSlice(object, "allowedHosts")
	if err != nil {
		return Meta{}, err
	}
	meta.Upstreams, err = strictStringSlice(object, "upstreams")
	if err != nil {
		return Meta{}, err
	}
	meta.Routes, err = decodeRoutes(object["routes"])
	if err != nil {
		return Meta{}, err
	}
	if _, exists := object["endpoints"]; exists {
		return Meta{}, fmt.Errorf("plugin meta endpoints is no longer supported; declare protocols by name")
	}
	meta.Protocols, err = decodeProtocolClaims(object, "protocols")
	if err != nil {
		return Meta{}, err
	}
	if usageSchema, exists := object["usageSchema"]; exists {
		meta.UsageSchema, err = decodeUsageSchema(usageSchema)
		if err != nil {
			return Meta{}, err
		}
	}
	if usageExamples, exists := object["usageExamples"]; exists {
		meta.UsageExamples, err = decodeUsageExamples(usageExamples)
		if err != nil {
			return Meta{}, err
		}
	}
	if usageProfiles, exists := object["usageProfiles"]; exists {
		meta.UsageProfiles, err = decodeUsageProfiles(usageProfiles)
		if err != nil {
			return Meta{}, err
		}
	}
	for _, removedField := range []string{"submitPaths", "actions"} {
		if _, exists := object[removedField]; exists {
			return Meta{}, fmt.Errorf("plugin meta %s is no longer supported; declare routes instead", removedField)
		}
	}
	switch auth := object["auth"].(type) {
	case nil:
	case string:
		meta.Auth.Type = auth
	case map[string]any:
		for key := range auth {
			if key != "type" {
				return Meta{}, fmt.Errorf("plugin meta auth has unknown field %q", key)
			}
		}
		meta.Auth.Type, err = stringMetaField(auth, "type")
		if err != nil {
			return Meta{}, err
		}
	default:
		return Meta{}, fmt.Errorf("plugin meta auth must be a string or object")
	}
	meta.Auth.Type = strings.TrimSpace(meta.Auth.Type)
	if meta.Auth.Type == "vertex_oauth" {
		meta.Auth.Type = "oauth2_jwt"
	}
	if meta.Auth.Type != "" && meta.Auth.Type != "none" && meta.Auth.Type != "api_key" && meta.Auth.Type != "oauth2_jwt" {
		return Meta{}, fmt.Errorf("unsupported plugin auth type %q", meta.Auth.Type)
	}
	if meta.APIVersion != APIVersion1 {
		return Meta{}, fmt.Errorf("unsupported plugin apiVersion %d", meta.APIVersion)
	}
	if strings.TrimSpace(meta.Key) == "" || strings.TrimSpace(meta.Name) == "" || strings.TrimSpace(meta.Version) == "" {
		return Meta{}, fmt.Errorf("plugin meta key, name, and version are required")
	}
	if len(meta.Key) > 30 {
		return Meta{}, fmt.Errorf("plugin meta key must not exceed 30 characters")
	}
	return meta, nil
}

// ValidateV1Meta applies the metadata constraints published in
// docs/plugin-api/v1.schema.json to administrator uploads.
func ValidateV1Meta(meta Meta) error {
	meta = cloneMeta(meta)
	return normalizeV1Meta(&meta)
}

func normalizeV1Meta(meta *Meta) error {
	seenCapabilities := make(map[string]bool, len(meta.RequiredCapabilities))
	for _, name := range meta.RequiredCapabilities {
		if !HasCapability(name) || seenCapabilities[name] {
			return fmt.Errorf("unsupported or duplicate required capability %q", name)
		}
		if name == CapabilitySubmitSSEDelta && !slices.Contains(meta.SubmitResponseTypes, "sse") {
			return fmt.Errorf("%s requires submitResponseTypes to include sse", name)
		}
		seenCapabilities[name] = true
	}
	seenUpstreams := make(map[string]bool, len(meta.Upstreams))
	for _, kind := range meta.Upstreams {
		if (kind != UpstreamKindVendor && kind != UpstreamKindNewAPI) || seenUpstreams[kind] {
			return fmt.Errorf("unsupported or duplicate upstream kind %q", kind)
		}
		seenUpstreams[kind] = true
	}
	if meta.SortPriority < math.MinInt32 || meta.SortPriority > math.MaxInt32 {
		return fmt.Errorf("plugin meta sortPriority must be a signed 32-bit integer")
	}
	meta.Website = strings.TrimSpace(meta.Website)
	if meta.Website != "" {
		parsed, err := url.Parse(meta.Website)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" {
			return fmt.Errorf("plugin meta website must be an absolute HTTPS URL without credentials")
		}
		for _, character := range meta.Website {
			if unicode.IsSpace(character) || unicode.IsControl(character) || character == '\\' {
				return fmt.Errorf("plugin meta website must not contain whitespace, control characters, or backslashes")
			}
		}
		host := strings.TrimSuffix(parsed.Hostname(), ".")
		if net.ParseIP(host) == nil {
			if len(host) > 253 || host == "" {
				return fmt.Errorf("plugin meta website must have a valid hostname")
			}
			for label := range strings.SplitSeq(host, ".") {
				if !websiteHostLabelPattern.MatchString(label) {
					return fmt.Errorf("plugin meta website must have a valid ASCII hostname; use punycode for internationalized domains")
				}
			}
		}
		if port := parsed.Port(); port != "" {
			number, err := strconv.Atoi(port)
			if err != nil || number < 1 || number > 65535 {
				return fmt.Errorf("plugin meta website has an invalid port")
			}
		}
	}
	if meta.APIVersion != APIVersion1 {
		return fmt.Errorf("unsupported plugin apiVersion %d", meta.APIVersion)
	}
	if strings.TrimSpace(meta.Name) == "" {
		return fmt.Errorf("plugin meta name is required")
	}
	meta.Icon = strings.TrimSpace(meta.Icon)
	if strings.HasPrefix(meta.Icon, "data:") || strings.Contains(meta.Icon, "://") {
		return fmt.Errorf("plugin meta icon must be a LobeHub icon name or text; ship an image logo as an icon.svg or icon.png file next to plugin.js instead")
	}
	if meta.Icon != "" {
		if utf8.RuneCountInString(meta.Icon) > 128 {
			return fmt.Errorf("plugin meta icon must not exceed 128 characters")
		}
		for _, character := range meta.Icon {
			if unicode.IsControl(character) {
				return fmt.Errorf("plugin meta icon must not contain control characters")
			}
		}
	}
	if err := validateLocalizedText(meta.Description, "description", maxMetaDescriptionRunes); err != nil {
		return err
	}
	meta.Author.Name = strings.TrimSpace(meta.Author.Name)
	if meta.Author.Name == "" {
		return fmt.Errorf("plugin meta author name is required")
	}
	meta.Author.URL = strings.TrimSpace(meta.Author.URL)
	if meta.Author.URL != "" {
		for _, character := range meta.Author.URL {
			if unicode.IsSpace(character) || unicode.IsControl(character) || character == '\\' {
				return fmt.Errorf("plugin meta author url must not contain whitespace, control characters, or backslashes")
			}
		}
		parsedURL, err := url.Parse(meta.Author.URL)
		if err != nil || parsedURL.Hostname() == "" || parsedURL.User != nil || parsedURL.Opaque != "" ||
			(!strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https")) {
			return fmt.Errorf("plugin meta author url must be an absolute HTTP(S) URL without credentials")
		}
	}
	meta.BaseURL = strings.TrimSpace(meta.BaseURL)
	if meta.BaseURL != "" {
		normalized, err := normalizeMetaBaseURL(meta.BaseURL)
		if err != nil {
			return err
		}
		meta.BaseURL = normalized
	}
	if len(meta.Key) > 30 {
		return fmt.Errorf("plugin meta key must not exceed 30 characters")
	}
	if !ValidPluginKey(meta.Key) {
		return fmt.Errorf("plugin meta key must match %s", pluginKeyPattern)
	}
	// The host serves the plugin's routes under /{key}, so the key must not
	// name a host namespace.
	if meta.Key == "api" || slices.ContainsFunc(reservedRouteNamespaces, func(namespace string) bool {
		first, _, _ := strings.Cut(strings.TrimPrefix(namespace, "/"), "/")
		return first == meta.Key
	}) {
		return fmt.Errorf("plugin meta key %q is a reserved path segment", meta.Key)
	}
	if !pluginVersionPattern.MatchString(meta.Version) {
		return fmt.Errorf("plugin meta version must be semver")
	}
	if meta.FetchMode != "per_task" && meta.FetchMode != "batch" {
		return fmt.Errorf("plugin meta fetchMode must be per_task or batch")
	}
	if len(meta.ChannelTypes) > maxMetaChannelTypes {
		return fmt.Errorf("plugin meta channelTypes must not exceed %d entries", maxMetaChannelTypes)
	}
	seenChannelTypes := make(map[int]struct{}, len(meta.ChannelTypes))
	for _, channelType := range meta.ChannelTypes {
		if channelType <= 0 {
			return fmt.Errorf("plugin meta channelTypes must contain positive channel types")
		}
		if channelType == constant.ChannelTypeTaskPlugin {
			return fmt.Errorf("plugin meta channelTypes must not contain the task plugin channel type")
		}
		if channelType == constant.ChannelTypeNewAPI {
			return fmt.Errorf("plugin meta channelTypes must not contain the New API channel type; bind the plugin through task_extend_plugin_keys instead")
		}
		if _, duplicate := seenChannelTypes[channelType]; duplicate {
			return fmt.Errorf("plugin meta channelTypes must be unique")
		}
		seenChannelTypes[channelType] = struct{}{}
	}
	if len(meta.Models) > maxMetaModels {
		return fmt.Errorf("plugin meta models must not exceed %d entries", maxMetaModels)
	}
	models := make(map[string]struct{}, len(meta.Models))
	seenFold := make(map[string]struct{}, len(meta.Models))
	for _, model := range meta.Models {
		if strings.TrimSpace(model) == "" || strings.TrimSpace(model) != model {
			return fmt.Errorf("plugin meta models must contain non-empty canonical names")
		}
		folded := asciiFold(model)
		if _, exists := seenFold[folded]; exists {
			return fmt.Errorf("plugin meta models must be unique case-insensitively")
		}
		seenFold[folded] = struct{}{}
		models[model] = struct{}{}
	}
	if len(meta.AllowedHosts) > maxMetaAllowedHosts {
		return fmt.Errorf("plugin meta allowedHosts must not exceed %d entries", maxMetaAllowedHosts)
	}
	hosts := make(map[string]struct{}, len(meta.AllowedHosts))
	for index, host := range meta.AllowedHosts {
		normalized, err := normalizeAllowedHost(host)
		if err != nil {
			return err
		}
		if _, exists := hosts[normalized]; exists {
			return fmt.Errorf("plugin meta allowedHosts must be unique")
		}
		hosts[normalized] = struct{}{}
		meta.AllowedHosts[index] = normalized
	}
	if len(meta.Routes) > maxMetaRoutes {
		return fmt.Errorf("plugin meta routes must not exceed %d entries", maxMetaRoutes)
	}
	routeKeys := make(map[string]struct{}, len(meta.Routes))
	for index := range meta.Routes {
		if err := validateRoute(&meta.Routes[index]); err != nil {
			return err
		}
		for _, model := range meta.Routes[index].Models {
			if _, exists := models[model]; !exists {
				return fmt.Errorf("plugin route %s %s model %q is not declared in plugin meta models", meta.Routes[index].Method, meta.Routes[index].Path, model)
			}
		}
		shape, err := routePathShape(meta.Routes[index].Path)
		if err != nil {
			return err
		}
		key := meta.Routes[index].Method + " " + shape
		if _, exists := routeKeys[key]; exists {
			return fmt.Errorf("plugin meta routes contain duplicate route %s %s", meta.Routes[index].Method, meta.Routes[index].Path)
		}
		routeKeys[key] = struct{}{}
	}
	if len(meta.Protocols) > maxMetaProtocols {
		return fmt.Errorf("plugin meta protocols must not exceed %d entries", maxMetaProtocols)
	}
	protocols := make(map[string]struct{}, len(meta.Protocols))
	for index := range meta.Protocols {
		claim := &meta.Protocols[index]
		definition, known := HostProtocol(claim.Name)
		if !known {
			return fmt.Errorf("plugin meta protocol %q is unknown", claim.Name)
		}
		modes := definition.DefinedModes()
		if len(modes) > 0 {
			modeNames := make([]string, len(modes))
			for modeIndex, mode := range modes {
				modeNames[modeIndex] = mode.Name
			}
			choosingFrom := quotedJoin(modeNames, ", ")
			if claim.Supports == nil {
				if claim.objectForm {
					return fmt.Errorf("plugin %s protocol %q must declare supports; add supports: [...] choosing from %s", meta.Key, claim.Name, choosingFrom)
				}
				return fmt.Errorf("plugin %s protocol %q must declare supports; replace the bare string with {name: %q, supports: [...]} choosing from %s", meta.Key, claim.Name, claim.Name, choosingFrom)
			}
			if len(claim.Supports) == 0 {
				return fmt.Errorf("plugin %s protocol %q supports must contain at least one of %s", meta.Key, claim.Name, choosingFrom)
			}
			seenSupports := make(map[string]struct{}, len(claim.Supports))
			for _, support := range claim.Supports {
				if _, duplicate := seenSupports[support]; duplicate {
					return fmt.Errorf("plugin %s protocol %q supports must be unique", meta.Key, claim.Name)
				}
				seenSupports[support] = struct{}{}
				if !slices.Contains(modeNames, support) {
					if support == "retrieve" {
						return fmt.Errorf("plugin %s protocol %q has no mode %q; retrieval of a created response is always available and is never declared", meta.Key, claim.Name, support)
					}
					return fmt.Errorf("plugin %s protocol %q has no mode %q", meta.Key, claim.Name, support)
				}
			}
			claim.Supports = orderProtocolSupports(claim.Name, claim.Supports)
		} else if claim.Supports != nil {
			return fmt.Errorf("plugin %s protocol %q does not define modes; supports is not allowed", meta.Key, claim.Name)
		}
		if _, duplicate := protocols[claim.Name]; duplicate {
			return fmt.Errorf("plugin meta protocols must be unique")
		}
		protocols[claim.Name] = struct{}{}
		if err := validateModelScope(claim.Models, fmt.Sprintf("protocol %q", claim.Name)); err != nil {
			return err
		}
		for _, model := range claim.Models {
			if _, exists := models[model]; !exists {
				return fmt.Errorf("plugin protocol %q model %q is not declared in plugin meta models", claim.Name, model)
			}
		}
	}
	if err := validateUsageSchema(meta.UsageSchema); err != nil {
		return err
	}
	if err := validateUsageExamples(meta.UsageSchema, meta.UsageExamples); err != nil {
		return err
	}
	if len(meta.UsageProfiles) > maxMetaUsageProfiles {
		return fmt.Errorf("plugin meta usageProfiles must not exceed %d entries", maxMetaUsageProfiles)
	}
	profileModels := make(map[string]struct{})
	for index, profile := range meta.UsageProfiles {
		if len(profile.Models) == 0 {
			return fmt.Errorf("plugin meta usageProfiles[%d] models must contain at least one model", index)
		}
		if err := validateModelScope(profile.Models, fmt.Sprintf("usageProfiles[%d]", index)); err != nil {
			return err
		}
		for _, model := range profile.Models {
			if _, exists := models[model]; !exists {
				return fmt.Errorf("plugin meta usageProfiles[%d] model %q is not declared in plugin meta models", index, model)
			}
			if _, duplicate := profileModels[model]; duplicate {
				return fmt.Errorf("plugin meta usageProfiles model %q belongs to multiple profiles", model)
			}
			profileModels[model] = struct{}{}
		}
		if profile.Schema == nil {
			return fmt.Errorf("plugin meta usageProfiles[%d] schema must be an object", index)
		}
		if err := validateUsageSchema(profile.Schema); err != nil {
			return fmt.Errorf("plugin meta usageProfiles[%d]: %w", index, err)
		}
		if err := validateUsageExamples(profile.Schema, profile.Examples); err != nil {
			return fmt.Errorf("plugin meta usageProfiles[%d]: %w", index, err)
		}
	}
	return nil
}
