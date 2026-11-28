package jsplugin

import (
	"fmt"
	"maps"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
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

func validateUsageSchema(schema map[string]UsageFieldSchema) error {
	if len(schema) > maxMetaUsageFields {
		return fmt.Errorf("plugin meta usageSchema must not exceed %d fields", maxMetaUsageFields)
	}
	for name, field := range schema {
		if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name {
			return fmt.Errorf("plugin meta usageSchema keys must be non-empty canonical names")
		}
		if err := validateUsageFieldSchema(name, field); err != nil {
			return err
		}
	}
	return nil
}

func decodeUsageProfiles(value any) ([]UsageProfile, error) {
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta usageProfiles must be an array")
	}
	if len(items) > maxMetaUsageProfiles {
		return nil, fmt.Errorf("plugin meta usageProfiles must not exceed %d entries", maxMetaUsageProfiles)
	}
	profiles := make([]UsageProfile, 0, len(items))
	for index, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin meta usageProfiles[%d] must be an object", index)
		}
		for key := range object {
			if key != "models" && key != "schema" && key != "examples" {
				return nil, fmt.Errorf("plugin meta usageProfiles[%d] has unknown field %q", index, key)
			}
		}
		models, err := strictStringSlice(object, "models")
		if err != nil {
			return nil, fmt.Errorf("plugin meta usageProfiles[%d]: %w", index, err)
		}
		schema, err := decodeUsageSchema(object["schema"])
		if err != nil {
			return nil, fmt.Errorf("plugin meta usageProfiles[%d]: %w", index, err)
		}
		profile := UsageProfile{Models: models, Schema: schema}
		if examples, exists := object["examples"]; exists {
			profile.Examples, err = decodeUsageExamples(examples)
			if err != nil {
				return nil, fmt.Errorf("plugin meta usageProfiles[%d]: %w", index, err)
			}
		}
		profiles = append(profiles, profile)
	}
	return profiles, nil
}

func decodeUsageSchema(value any) (map[string]UsageFieldSchema, error) {
	if value == nil {
		return nil, fmt.Errorf("plugin meta usageSchema must be an object")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta usageSchema must be an object")
	}
	if len(object) > maxMetaUsageFields {
		return nil, fmt.Errorf("plugin meta usageSchema must not exceed %d fields", maxMetaUsageFields)
	}
	schema := make(map[string]UsageFieldSchema, len(object))
	for name, rawField := range object {
		fieldObject, ok := rawField.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin meta usageSchema field %q must be an object", name)
		}
		for key := range fieldObject {
			switch key {
			case "type", "unit", "unitLabel", "enum", "description", "enumLabels":
			default:
				return nil, fmt.Errorf("plugin meta usageSchema field %q has unknown property %q", name, key)
			}
		}
		field := UsageFieldSchema{}
		var err error
		if field.Type, err = stringMetaField(fieldObject, "type"); err != nil {
			return nil, err
		}
		if field.Unit, err = stringMetaField(fieldObject, "unit"); err != nil {
			return nil, err
		}
		if field.UnitLabel, err = localizedTextMetaField(fieldObject, "unitLabel", maxUsageFieldDescriptionRunes); err != nil {
			return nil, err
		}
		if field.Description, err = localizedTextMetaField(fieldObject, "description", maxUsageFieldDescriptionRunes); err != nil {
			return nil, err
		}
		if _, exists := fieldObject["enum"]; exists {
			if field.Enum, err = strictStringSlice(fieldObject, "enum"); err != nil {
				return nil, err
			}
		}
		if rawLabels, exists := fieldObject["enumLabels"]; exists {
			labels, ok := rawLabels.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("plugin meta usageSchema field %q enumLabels must be an object", name)
			}
			field.EnumLabels = make(map[string]LocalizedText, len(labels))
			for value := range labels {
				label, err := localizedTextMetaField(labels, value, maxUsageFieldDescriptionRunes)
				if err != nil {
					return nil, fmt.Errorf("plugin meta usageSchema field %q enumLabels: %w", name, err)
				}
				field.EnumLabels[value] = label
			}
		}
		if err = validateUsageFieldSchema(name, field); err != nil {
			return nil, err
		}
		schema[name] = field
	}
	return schema, nil
}

func validateUsageFieldSchema(name string, field UsageFieldSchema) error {
	if field.UnitLabel != nil {
		if field.Type != "number" || field.Unit != "count" || field.Enum != nil {
			return fmt.Errorf("plugin meta usageSchema field %q unitLabel requires a number field with count unit", name)
		}
		if err := validateLocalizedText(field.UnitLabel, fmt.Sprintf("usageSchema field %q unitLabel", name), maxUsageFieldDescriptionRunes); err != nil {
			return err
		}
	}
	if err := validateLocalizedText(field.Description, fmt.Sprintf("usageSchema field %q description", name), maxUsageFieldDescriptionRunes); err != nil {
		return err
	}
	if field.EnumLabels != nil && field.Enum == nil {
		return fmt.Errorf("plugin meta usageSchema field %q enumLabels requires enum", name)
	}
	if field.Enum != nil {
		if field.Type != "" || field.Unit != "" {
			return fmt.Errorf("plugin meta usageSchema field %q cannot combine enum with type or unit", name)
		}
		if len(field.Enum) == 0 {
			return fmt.Errorf("plugin meta usageSchema field %q enum must contain at least one value", name)
		}
		if len(field.Enum) > maxMetaUsageEnum {
			return fmt.Errorf("plugin meta usageSchema field %q enum must not exceed %d values", name, maxMetaUsageEnum)
		}
		values := make(map[string]struct{}, len(field.Enum))
		for _, value := range field.Enum {
			if _, exists := values[value]; exists {
				return fmt.Errorf("plugin meta usageSchema field %q enum values must be unique", name)
			}
			values[value] = struct{}{}
		}
		for value, label := range field.EnumLabels {
			if _, exists := values[value]; !exists {
				return fmt.Errorf("plugin meta usageSchema field %q enumLabels has undeclared enum value %q", name, value)
			}
			if label == nil {
				return fmt.Errorf("plugin meta usageSchema field %q enumLabels value %q must include a non-empty label", name, value)
			}
			if err := validateLocalizedText(label, fmt.Sprintf("usageSchema field %q enumLabels value %q", name, value), maxUsageFieldDescriptionRunes); err != nil {
				return err
			}
		}
		return nil
	}
	if field.Type == "boolean" {
		if field.Unit != "" {
			return fmt.Errorf("plugin meta usageSchema field %q cannot combine boolean with unit", name)
		}
		return nil
	}
	if field.Type != "number" {
		return fmt.Errorf("plugin meta usageSchema field %q type must be number or boolean", name)
	}
	if field.Unit != "second" && field.Unit != "count" && field.Unit != "token" && field.Unit != "credit" {
		return fmt.Errorf("plugin meta usageSchema field %q unit must be second, count, token, or credit", name)
	}
	return nil
}

const maxUsageExamples = 16
const maxUsageExampleLabelRunes = 48

func decodeUsageExamples(value any) ([]UsageExample, error) {
	if value == nil {
		return nil, fmt.Errorf("plugin meta usageExamples must be an array")
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta usageExamples must be an array")
	}
	if len(items) > maxUsageExamples {
		return nil, fmt.Errorf("plugin meta usageExamples must not exceed %d entries", maxUsageExamples)
	}
	examples := make([]UsageExample, 0, len(items))
	for index, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin meta usageExamples[%d] must be an object", index)
		}
		for key := range object {
			if key != "label" && key != "facts" {
				return nil, fmt.Errorf("plugin meta usageExamples[%d] has unknown field %q", index, key)
			}
		}
		label, err := stringMetaField(object, "label")
		if err != nil {
			return nil, fmt.Errorf("plugin meta usageExamples[%d] %w", index, err)
		}
		rawFacts, exists := object["facts"]
		if !exists || rawFacts == nil {
			return nil, fmt.Errorf("plugin meta usageExamples[%d] facts must be an object", index)
		}
		facts, ok := rawFacts.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin meta usageExamples[%d] facts must be an object", index)
		}
		examples = append(examples, UsageExample{Label: label, Facts: facts})
	}
	return examples, nil
}

func usageSchemaHasTokenUnit(schema map[string]UsageFieldSchema) bool {
	for _, field := range schema {
		if field.Type == "number" && field.Unit == "token" {
			return true
		}
	}
	return false
}

func validateUsageExamples(schema map[string]UsageFieldSchema, examples []UsageExample) error {
	if len(examples) == 0 {
		if usageSchemaHasTokenUnit(schema) {
			return fmt.Errorf("plugin meta usageExamples is required when usageSchema declares a token unit")
		}
		return nil
	}
	if len(schema) == 0 {
		return fmt.Errorf("plugin meta usageExamples requires usageSchema")
	}
	if len(examples) > maxUsageExamples {
		return fmt.Errorf("plugin meta usageExamples must not exceed %d entries", maxUsageExamples)
	}
	for index := range examples {
		label := strings.TrimSpace(examples[index].Label)
		if label == "" {
			return fmt.Errorf("plugin meta usageExamples[%d] label is required", index)
		}
		if utf8.RuneCountInString(label) > maxUsageExampleLabelRunes {
			return fmt.Errorf("plugin meta usageExamples[%d] label must not exceed %d characters", index, maxUsageExampleLabelRunes)
		}
		examples[index].Label = label
		if examples[index].Facts == nil {
			return fmt.Errorf("plugin meta usageExamples[%d] facts must be an object", index)
		}
		for key := range schema {
			if _, exists := examples[index].Facts[key]; !exists {
				return fmt.Errorf("plugin meta usageExamples[%d] facts missing key %q", index, key)
			}
		}
		for key, value := range examples[index].Facts {
			field, declared := schema[key]
			if !declared {
				return fmt.Errorf("plugin meta usageExamples[%d] facts has undeclared key %q", index, key)
			}
			if err := validateUsageExampleValue(value, field); err != nil {
				return fmt.Errorf("plugin meta usageExamples[%d] facts field %q %s", index, key, err.Error())
			}
		}
	}
	return nil
}

func validateUsageExampleValue(value any, field UsageFieldSchema) error {
	if len(field.Enum) > 0 {
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("enum is not an allowed value")
		}
		if slices.Contains(field.Enum, text) {
			return nil
		}
		return fmt.Errorf("enum is not an allowed value")
	}
	if field.Type == "boolean" {
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("must be a boolean")
		}
		return nil
	}
	number, ok := usageExampleNumber(value)
	if !ok {
		return fmt.Errorf("must be a finite non-negative number")
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
		return fmt.Errorf("must be a finite non-negative number")
	}
	limit := float64(constant.MaxTaskDurationSeconds)
	if field.Unit == "count" {
		limit = float64(dto.MaxImageN)
	} else if field.Unit == "token" || field.Unit == "credit" {
		limit = float64(common.MaxQuota)
	}
	if number > limit {
		return fmt.Errorf("exceeds the host limit")
	}
	return nil
}

func usageExampleNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case int64:
		return float64(number), true
	case int:
		return float64(number), true
	default:
		return 0, false
	}
}

func decodeRoutes(value any) ([]Route, error) {
	if value == nil {
		return []Route{}, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta routes must be an array")
	}
	if len(items) > maxMetaRoutes {
		return nil, fmt.Errorf("plugin meta routes must not exceed %d entries", maxMetaRoutes)
	}
	routes := make([]Route, 0, len(items))
	for index, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plugin meta route %d must be an object", index)
		}
		if _, exists := object["renderer"]; exists {
			return nil, fmt.Errorf("plugin meta route %d field renderer is no longer supported", index)
		}
		for key := range object {
			switch key {
			case "method", "path", "type", "action", "decode", "render", "taskIdParam", "models", "retainResult":
			default:
				return nil, fmt.Errorf("plugin meta route %d has unknown field %q", index, key)
			}
		}
		route := Route{}
		var err error
		if route.Method, err = stringMetaField(object, "method"); err != nil {
			return nil, err
		}
		if route.Path, err = stringMetaField(object, "path"); err != nil {
			return nil, err
		}
		routeType, err := stringMetaField(object, "type")
		if err != nil {
			return nil, err
		}
		route.Type = RouteType(routeType)
		if route.Action, err = stringMetaField(object, "action"); err != nil {
			return nil, err
		}
		if route.Decode, err = stringMetaField(object, "decode"); err != nil {
			return nil, err
		}
		if route.Render, err = stringMetaField(object, "render"); err != nil {
			return nil, err
		}
		if route.TaskIDParam, err = stringMetaField(object, "taskIdParam"); err != nil {
			return nil, err
		}
		if _, exists := object["models"]; exists {
			if route.Models, err = strictStringSlice(object, "models"); err != nil {
				return nil, err
			}
			if len(route.Models) == 0 {
				return nil, fmt.Errorf("plugin meta route %d models must contain at least one model", index)
			}
		}
		if value, exists := object["retainResult"]; exists {
			retain, ok := value.(bool)
			if !ok {
				return nil, fmt.Errorf("plugin meta route %d retainResult must be a boolean", index)
			}
			route.RetainResult = &retain
		}
		routes = append(routes, route)
	}
	return routes, nil
}

// decodeProtocolClaims accepts both protocol entry shapes: a bare protocol
// name string (binds every meta.models entry) and an object {name, models,
// supports}. An absent key is empty; a present null or non-array is rejected.
// The supports key is decoded only when present so an absent key stays nil.
func decodeProtocolClaims(object map[string]any, name string) ([]ProtocolClaim, error) {
	value, exists := object[name]
	if !exists {
		return []ProtocolClaim{}, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta %s must be an array", name)
	}
	if len(items) > maxMetaProtocols {
		return nil, fmt.Errorf("plugin meta %s must not exceed %d entries", name, maxMetaProtocols)
	}
	claims := make([]ProtocolClaim, 0, len(items))
	for index, item := range items {
		switch entry := item.(type) {
		case string:
			claims = append(claims, ProtocolClaim{Name: entry})
		case map[string]any:
			for key := range entry {
				switch key {
				case "name", "models", "supports":
				default:
					return nil, fmt.Errorf("plugin meta protocol %d has unknown field %q", index, key)
				}
			}
			claim := ProtocolClaim{objectForm: true}
			var err error
			if claim.Name, err = stringMetaField(entry, "name"); err != nil {
				return nil, err
			}
			if _, exists := entry["models"]; exists {
				if claim.Models, err = strictStringSlice(entry, "models"); err != nil {
					return nil, err
				}
				if len(claim.Models) == 0 {
					return nil, fmt.Errorf("plugin meta protocol %d models must contain at least one model", index)
				}
			}
			if _, exists := entry["supports"]; exists {
				if claim.Supports, err = strictStringSlice(entry, "supports"); err != nil {
					return nil, err
				}
				claim.Supports = orderProtocolSupports(claim.Name, claim.Supports)
			}
			claims = append(claims, claim)
		default:
			return nil, fmt.Errorf("plugin meta protocol %d must be a string or an object", index)
		}
	}
	return claims, nil
}

func integerMetaField(object map[string]any, name string) (int, error) {
	value, exists := object[name]
	if !exists {
		return 0, nil
	}
	switch number := value.(type) {
	case int64:
		converted := int(number)
		if int64(converted) != number {
			return 0, fmt.Errorf("plugin meta %s is outside the supported integer range", name)
		}
		return converted, nil
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
			return 0, fmt.Errorf("plugin meta %s must be an integer", name)
		}
		converted := int(number)
		if float64(converted) != number {
			return 0, fmt.Errorf("plugin meta %s is outside the supported integer range", name)
		}
		return converted, nil
	default:
		return 0, fmt.Errorf("plugin meta %s must be an integer", name)
	}
}

func integerSliceMetaField(object map[string]any, name string) ([]int, error) {
	value, exists := object[name]
	if !exists {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta %s must be an array of integers", name)
	}
	numbers := make([]int, 0, len(items))
	for index, item := range items {
		element := map[string]any{name: item}
		number, err := integerMetaField(element, name)
		if err != nil {
			return nil, fmt.Errorf("plugin meta %s element %d must be an integer", name, index+1)
		}
		numbers = append(numbers, number)
	}
	return numbers, nil
}

// MaxMetaBaseURLLength bounds a normalized plugin default base URL. The value
// is persisted into channel.base_url, which the pinned MySQL driver creates as
// varchar(191); a longer default would store on SQLite and PostgreSQL but fail
// on MySQL.
const MaxMetaBaseURLLength = 191

// normalizeMetaBaseURL admits an absolute http(s) URL that a channel can adopt
// verbatim as its base URL: no credentials, query, or fragment, an ASCII
// lowercase host, and no trailing slash so plugins can concatenate paths.
func normalizeMetaBaseURL(raw string) (string, error) {
	for _, character := range raw {
		if unicode.IsSpace(character) || unicode.IsControl(character) {
			return "", fmt.Errorf("plugin meta baseUrl must not contain whitespace or control characters")
		}
	}
	if strings.ContainsAny(raw, "?#") {
		return "", fmt.Errorf("plugin meta baseUrl must not contain a query or fragment")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("plugin meta baseUrl must be an absolute HTTP(S) URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("plugin meta baseUrl must use the http or https scheme")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("plugin meta baseUrl must not contain credentials")
	}
	hostname := parsed.Hostname()
	for _, character := range hostname {
		if character > unicode.MaxASCII {
			return "", fmt.Errorf("plugin meta baseUrl host must be ASCII; use punycode for internationalized domains")
		}
	}
	host := strings.ToLower(hostname)
	if hostIsPrivateOrMetadata(host) {
		return "", fmt.Errorf("plugin meta baseUrl must not use loopback, private, or link-local addresses")
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("plugin meta baseUrl port must be between 1 and 65535")
		}
		host += ":" + port
	}
	normalized := scheme + "://" + host + strings.TrimRight(parsed.EscapedPath(), "/")
	if len(normalized) > MaxMetaBaseURLLength {
		return "", fmt.Errorf("plugin meta baseUrl must not exceed %d characters", MaxMetaBaseURLLength)
	}
	return normalized, nil
}

// normalizeAllowedHost accepts "host" or "host:port" (IPv6 literals bracketed)
// and rejects schemes, paths, credentials, and queries so the entry stays a
// pure host match for ValidateRequestURL.
func normalizeAllowedHost(raw string) (string, error) {
	entry := strings.TrimSpace(raw)
	if entry == "" || strings.ContainsAny(entry, "/?#@") {
		return "", fmt.Errorf("plugin meta allowedHosts must contain hostnames (optionally with a port) without schemes, paths, or credentials")
	}
	host, port := entry, ""
	if splitHost, splitPort, err := net.SplitHostPort(entry); err == nil {
		host, port = splitHost, splitPort
	} else if strings.HasPrefix(entry, "[") && strings.HasSuffix(entry, "]") {
		host = entry[1 : len(entry)-1]
	}
	if host == "" {
		return "", fmt.Errorf("plugin meta allowedHosts must contain hostnames (optionally with a port) without schemes, paths, or credentials")
	}
	for _, character := range host {
		if character > unicode.MaxASCII || unicode.IsSpace(character) || unicode.IsControl(character) {
			return "", fmt.Errorf("plugin meta allowedHosts must contain ASCII hostnames; use punycode for internationalized domains")
		}
	}
	host = strings.ToLower(host)
	if hostIsPrivateOrMetadata(host) {
		return "", fmt.Errorf("plugin meta allowedHosts must not list loopback, private, or link-local addresses")
	}
	if strings.Contains(host, ":") {
		if net.ParseIP(host) == nil {
			return "", fmt.Errorf("plugin meta allowedHosts entries must be host or host:port; IPv6 literals must be bracketed")
		}
		host = "[" + host + "]"
	}
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("plugin meta allowedHosts port must be between 1 and 65535")
		}
		host += ":" + port
	}
	return host, nil
}

func stringMetaField(object map[string]any, name string) (string, error) {
	value, exists := object[name]
	if !exists {
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("plugin meta %s must be a string", name)
	}
	return text, nil
}

func localizedTextMetaField(object map[string]any, name string, maxRunes int) (LocalizedText, error) {
	value, exists := object[name]
	if !exists {
		return nil, nil
	}
	var text LocalizedText
	switch typed := value.(type) {
	case string:
		text = LocalizedText{"en": typed}
	case map[string]any:
		text = make(LocalizedText, len(typed))
		for locale, raw := range typed {
			item, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("plugin meta %s locale %q must be a string", name, locale)
			}
			text[locale] = item
		}
	default:
		return nil, fmt.Errorf("plugin meta %s must be a string or object", name)
	}
	if err := validateLocalizedText(text, name, maxRunes); err != nil {
		return nil, err
	}
	return text, nil
}

func validateLocalizedText(text LocalizedText, name string, maxRunes int) error {
	if text == nil {
		return nil
	}
	if len(text) > maxLocalizedTextLocales {
		return fmt.Errorf("plugin meta %s must not exceed %d locales", name, maxLocalizedTextLocales)
	}
	canonical := make(map[string]string, len(text))
	for locale, value := range text {
		if !localeTagPattern.MatchString(locale) {
			return fmt.Errorf("plugin meta %s has invalid locale %q", name, locale)
		}
		canonicalLocale := canonicalLocaleTag(locale)
		if _, duplicate := canonical[canonicalLocale]; duplicate {
			return fmt.Errorf("plugin meta %s has duplicate locale %q", name, canonicalLocale)
		}
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return fmt.Errorf("plugin meta %s value for %q must be a non-empty string", name, locale)
		}
		for _, character := range trimmed {
			if unicode.IsControl(character) {
				return fmt.Errorf("plugin meta %s value for %q must not contain control characters", name, locale)
			}
		}
		if utf8.RuneCountInString(trimmed) > maxRunes {
			return fmt.Errorf("plugin meta %s must not exceed %d characters", name, maxRunes)
		}
		canonical[canonicalLocale] = trimmed
	}
	if strings.TrimSpace(canonical["en"]) == "" {
		return fmt.Errorf("plugin meta %s must include a non-empty \"en\" value", name)
	}
	for locale := range text {
		delete(text, locale)
	}
	maps.Copy(text, canonical)
	return nil
}

// canonicalLocaleTag applies BCP-47 case conventions so lookups can use
// exact matching: language lowercase, 2-letter region uppercase, 4-letter
// script title case (zh-tw -> zh-TW, EN -> en, zh-hans -> zh-Hans).
func canonicalLocaleTag(tag string) string {
	parts := strings.Split(tag, "-")
	parts[0] = strings.ToLower(parts[0])
	for index := 1; index < len(parts); index++ {
		switch len(parts[index]) {
		case 2:
			parts[index] = strings.ToUpper(parts[index])
		case 4:
			lowered := strings.ToLower(parts[index])
			parts[index] = strings.ToUpper(lowered[:1]) + lowered[1:]
		default:
			parts[index] = strings.ToLower(parts[index])
		}
	}
	return strings.Join(parts, "-")
}

func quotedJoin(items []string, sep string) string {
	parts := make([]string, len(items))
	for index, item := range items {
		parts[index] = fmt.Sprintf("%q", item)
	}
	return strings.Join(parts, sep)
}

func strictStringSlice(object map[string]any, name string) ([]string, error) {
	value, exists := object[name]
	if !exists {
		return []string{}, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("plugin meta %s must be an array of strings", name)
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("plugin meta %s must be an array of strings", name)
		}
		result = append(result, text)
	}
	return result, nil
}
