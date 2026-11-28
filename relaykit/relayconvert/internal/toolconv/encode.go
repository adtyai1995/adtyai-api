package toolconv

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	sharedgemini "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/gemini"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func AttachRequest(format types.RelayFormat, request any, set Set, options *convmeta.Options) (any, []types.ConversionDiagnostic, error) {
	if set.Empty() {
		return request, nil, nil
	}
	var (
		value       any
		diagnostics []types.ConversionDiagnostic
		err         error
	)
	switch format {
	case types.RelayFormatOpenAI:
		value, diagnostics, err = attachOpenAIChatRequest(request, set, options)
	case types.RelayFormatOpenAIResponses:
		value, diagnostics, err = attachOpenAIResponsesRequest(request, set, options)
	case types.RelayFormatClaude:
		value, diagnostics, err = attachClaudeRequest(request, set, options)
	case types.RelayFormatGemini:
		value, diagnostics, err = attachGeminiRequest(request, set, options)
	default:
		value = request
	}
	diagnostics = append(set.Diagnostics, diagnostics...)
	if err != nil {
		return nil, diagnostics, err
	}
	for index := range diagnostics {
		diagnostics[index].From = set.Source
		diagnostics[index].To = format
	}
	if err := types.RejectConversionLoss(options.EffectiveToolLossPolicy(), diagnostics); err != nil {
		return nil, diagnostics, err
	}
	return value, diagnostics, nil
}

// newWebSearchCall describes one hosted web-search definition for the host
// encoder; the caller sets the typed target request.
func newWebSearchCall(set Set, index int, definition Definition, target types.RelayFormat) convmeta.WebSearchCall {
	call := convmeta.WebSearchCall{
		Source:     set.Source,
		Target:     target,
		NativeType: definition.NativeType,
		Index:      index,
		Forced:     forcedWebSearch(set.Choice),
	}
	if definition.WebSearch != nil {
		call.Spec = *definition.WebSearch
	}
	return call
}

func forcedWebSearch(choice *Choice) bool {
	return choice != nil && choice.Mode == ChoiceNamed && choice.Kind == KindWebSearch
}

// encodeWebSearch runs the host web-search encoder for one definition.
// handled is false when no encoder is set or it returned nil; the caller then
// keeps its default encoding and default diagnostics. When handled, the
// encoder's diagnostics replace the default ones and tool (possibly nil) is
// what the caller appends.
func encodeWebSearch(call convmeta.WebSearchCall, options *convmeta.Options) (tool any, diagnostics []types.ConversionDiagnostic, handled bool, err error) {
	if options == nil || options.WebSearch == nil {
		return nil, nil, false, nil
	}
	encoding, err := options.WebSearch(call)
	if err != nil {
		return nil, nil, false, fmt.Errorf("%s: %w", call.Path(), err)
	}
	if encoding == nil {
		return nil, nil, false, nil
	}
	if encoding.Omitted {
		return nil, append(encoding.Diagnostics, call.SemanticLoss(
			"hosted_web_search_omitted",
			"the upstream has no hosted web search for this protocol; the web search tool was omitted",
		)), true, nil
	}
	return encoding.Tool, encoding.Diagnostics, true, nil
}

// appendEncodedWebSearch runs the host encoder for a Responses, Claude, or
// Gemini target. When the encoder handled the definition, its diagnostics and
// tool (if any) are appended and the caller skips its default encoding.
func appendEncodedWebSearch(tools *[]any, diagnostics *[]types.ConversionDiagnostic, call convmeta.WebSearchCall, options *convmeta.Options) (bool, error) {
	tool, encoderDiagnostics, handled, err := encodeWebSearch(call, options)
	if err != nil || !handled {
		return false, err
	}
	*diagnostics = append(*diagnostics, encoderDiagnostics...)
	if tool != nil {
		*tools = append(*tools, tool)
	}
	return true, nil
}

// toolChoiceWithoutToolsDiagnostics reports the tool_choice and
// parallel_tool_calls controls omitted because no tool reached the target;
// upstreams reject either control in a request without tools.
func toolChoiceWithoutToolsDiagnostics(set Set) []types.ConversionDiagnostic {
	if set.Choice == nil && set.ParallelAllowed == nil {
		return nil
	}
	return []types.ConversionDiagnostic{presentationLoss("tool_choice", "tool_choice_without_tools",
		"the target request has no function tools, so tool_choice and parallel_tool_calls were omitted")}
}

// jsonSchemaParameters returns function parameters as JSON Schema for a
// non-Gemini target, rewriting Gemini's OpenAPI schema subset.
func jsonSchemaParameters(index int, function *Function) (json.RawMessage, []types.ConversionDiagnostic, error) {
	if !function.OpenAPISchema || function.Parameters == nil {
		return function.Parameters, nil, nil
	}
	var schema any
	if err := kitutil.Unmarshal(function.Parameters, &schema); err != nil {
		return nil, nil, fmt.Errorf("tools[%d].parameters: %w", index, err)
	}
	converted, dropped := sharedgemini.OpenAPISchemaToJSONSchema(schema)
	parameters, err := kitutil.Marshal(converted)
	if err != nil {
		return nil, nil, fmt.Errorf("tools[%d].parameters: %w", index, err)
	}
	if len(dropped) == 0 {
		return parameters, nil, nil
	}
	return parameters, []types.ConversionDiagnostic{presentationLoss(
		fmt.Sprintf("tools[%d]", index),
		"gemini_schema_keyword_dropped",
		fmt.Sprintf("JSON Schema has no equivalent for Gemini schema keywords %s; they were dropped", strings.Join(dropped, ", ")),
	)}, nil
}

// responsesCustomTool is a Responses custom (freeform) tool sent upstream as
// a function whose only argument is the raw input string.
type responsesCustomTool struct {
	name        string
	description string
}

// inputSchema is the parameters schema of the function that carries a custom
// tool: a single required string argument holding the raw input.
func (tool *responsesCustomTool) inputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			convmeta.CustomToolInputArgument: map[string]any{
				"type":        "string",
				"description": "Raw input for the tool.",
			},
		},
		"required":             []string{convmeta.CustomToolInputArgument},
		"additionalProperties": false,
	}
}

func (tool *responsesCustomTool) chatTool() dto.ToolCallRequest {
	parameters, _ := kitutil.Marshal(tool.inputSchema())
	return dto.ToolCallRequest{
		Type: "function",
		Function: dto.FunctionRequest{
			Name:        tool.name,
			Description: tool.description,
			Parameters:  parameters,
		},
	}
}

const responsesCustomToolType = "custom"

// ResponsesCustomToolNames returns the Responses custom tools that
// AttachRequest sends upstream as functions. The response side restores
// function calls with these names as custom_tool_call items.
func ResponsesCustomToolNames(set Set) map[string]struct{} {
	customTools, _ := responsesCustomTools(set)
	var names map[string]struct{}
	for _, tool := range customTools {
		if tool == nil {
			continue
		}
		if names == nil {
			names = make(map[string]struct{}, len(customTools))
		}
		names[tool.name] = struct{}{}
	}
	return names
}

// ResponsesToolNamespaces maps the upstream name of every tool flattened
// from a non-default Responses tool namespace to that namespace. The response
// side restores the namespace on calls to these tools.
func ResponsesToolNamespaces(set Set) map[string]string {
	if set.Source != types.RelayFormatOpenAIResponses {
		return nil
	}
	var namespaces map[string]string
	for _, definition := range set.Definitions {
		if definition.Namespace == "" || definition.Namespace == convmeta.DefaultResponsesToolNamespace || definition.Name == "" {
			continue
		}
		if namespaces == nil {
			namespaces = make(map[string]string)
		}
		namespaces[definition.Name] = definition.Namespace
	}
	return namespaces
}

// responsesCustomTools selects, by definition index, the Responses custom
// tools that the upstream receives as functions. A nil entry marks a custom
// tool that was dropped with a diagnostic; indexes without an entry fall back
// to the generic unsupported-tool loss. Request encoding and
// ResponsesCustomToolNames share this selection so the restored names always
// match the functions that were sent.
func responsesCustomTools(set Set) (map[int]*responsesCustomTool, []types.ConversionDiagnostic) {
	if set.Source != types.RelayFormatOpenAIResponses {
		return nil, nil
	}
	functionNames := make(map[string]struct{})
	for _, definition := range set.Definitions {
		if definition.Kind == KindFunction && definition.Function != nil {
			functionNames[definition.Function.Name] = struct{}{}
		}
	}
	var (
		tools       map[int]*responsesCustomTool
		diagnostics []types.ConversionDiagnostic
	)
	for index, definition := range set.Definitions {
		if definition.Kind != KindNative || definition.NativeType != responsesCustomToolType {
			continue
		}
		tool := decodeResponsesCustomTool(definition.Raw)
		if tool == nil {
			continue
		}
		if tools == nil {
			tools = make(map[int]*responsesCustomTool)
		}
		path := fmt.Sprintf("tools[%d]", index)
		if _, exists := functionNames[tool.name]; exists {
			tools[index] = nil
			diagnostics = append(diagnostics, semanticLoss(path, "custom_tool_name_conflict",
				fmt.Sprintf("custom tool %q shares its name with another tool, so the target protocol cannot tell their calls apart", tool.name)))
			continue
		}
		functionNames[tool.name] = struct{}{}
		tools[index] = tool
		diagnostics = append(diagnostics, presentationLoss(path, "custom_tool_as_function",
			fmt.Sprintf("the target protocol has no freeform tools; custom tool %q is sent as a function with one string argument and its input format becomes a description hint", tool.name)))
	}
	return tools, diagnostics
}

func decodeResponsesCustomTool(raw json.RawMessage) *responsesCustomTool {
	var value map[string]any
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return nil
	}
	name := strings.TrimSpace(kitutil.Interface2String(value["name"]))
	if name == "" {
		return nil
	}
	parts := make([]string, 0, 3)
	if description := strings.TrimSpace(kitutil.Interface2String(value["description"])); description != "" {
		parts = append(parts, description)
	}
	parts = append(parts, `This tool takes freeform text. Put the complete raw text in the "input" argument.`)
	if format, ok := value["format"].(map[string]any); ok && strings.TrimSpace(kitutil.Interface2String(format["type"])) == "grammar" {
		if definition := strings.TrimSpace(kitutil.Interface2String(format["definition"])); definition != "" {
			switch syntax := strings.TrimSpace(kitutil.Interface2String(format["syntax"])); syntax {
			case "lark":
				parts = append(parts, "The input must match this Lark grammar:\n"+definition)
			case "regex":
				parts = append(parts, "The input must match this regular expression:\n"+definition)
			default:
				parts = append(parts, fmt.Sprintf("The input must match this %s grammar:\n%s", syntax, definition))
			}
		}
	}
	return &responsesCustomTool{name: name, description: strings.Join(parts, "\n\n")}
}

// responsesCustomToolChoice rewrites a Responses {"type":"custom"} tool choice
// into a named function choice when that custom tool was sent as a function.
// Other choices are returned unchanged.
func responsesCustomToolChoice(choice *Choice, customTools map[int]*responsesCustomTool) *Choice {
	if choice == nil || choice.Mode != ChoiceOpaque || choice.NativeType != responsesCustomToolType {
		return choice
	}
	var value map[string]any
	if err := kitutil.Unmarshal(choice.Raw, &value); err != nil {
		return choice
	}
	name := convmeta.NamespacedToolName(strings.TrimSpace(kitutil.Interface2String(value["namespace"])), strings.TrimSpace(kitutil.Interface2String(value["name"])))
	for _, tool := range customTools {
		if tool != nil && tool.name == name {
			return &Choice{Mode: ChoiceNamed, Kind: KindFunction, Name: name}
		}
	}
	return choice
}

func unsupportedHostedHistoryDiagnostics(format types.RelayFormat, history []HostedHistoryItem) []types.ConversionDiagnostic {
	if len(history) == 0 {
		return nil
	}
	diagnostics := make([]types.ConversionDiagnostic, 0, len(history))
	for index, item := range history {
		diagnostics = append(diagnostics, semanticLoss(
			fmt.Sprintf("hosted_history[%d]", index),
			"hosted_tool_history_unsupported",
			fmt.Sprintf("%s cannot preserve hosted-tool continuation item %q", format, item.NativeType),
		))
	}
	return diagnostics
}

func buildSourceToTargetMap(set Set, targetLen int, hostedOnly map[int]bool, maxSourceIndex int) map[int]int {
	if targetLen <= 0 {
		return nil
	}
	var sourceIndexes []int
	if len(set.RegularMessageIndexes) > 0 {
		if len(set.RegularMessageIndexes) == targetLen {
			sourceIndexes = set.RegularMessageIndexes
		} else if len(set.RegularMessageRoles) == len(set.RegularMessageIndexes) {
			nonSystem := make([]int, 0, len(set.RegularMessageIndexes))
			for i, idx := range set.RegularMessageIndexes {
				role := strings.ToLower(strings.TrimSpace(set.RegularMessageRoles[i]))
				if role == "system" || role == "developer" {
					continue
				}
				nonSystem = append(nonSystem, idx)
			}
			if len(nonSystem) > 0 {
				sourceIndexes = nonSystem
			} else {
				sourceIndexes = set.RegularMessageIndexes
			}
		} else {
			sourceIndexes = set.RegularMessageIndexes
		}
	} else {
		for s := 0; s <= maxSourceIndex || len(sourceIndexes) < targetLen; s++ {
			if !hostedOnly[s] {
				sourceIndexes = append(sourceIndexes, s)
			}
		}
	}
	mapping := make(map[int]int, min(len(sourceIndexes), targetLen))
	if len(sourceIndexes) == 0 {
		return mapping
	}
	if len(sourceIndexes) == targetLen {
		for targetIdx, srcIdx := range sourceIndexes {
			mapping[srcIdx] = targetIdx
		}
		return mapping
	}
	for i, srcIdx := range sourceIndexes {
		targetIdx := (i * targetLen) / len(sourceIndexes)
		if targetIdx >= targetLen {
			targetIdx = targetLen - 1
		}
		mapping[srcIdx] = targetIdx
	}
	return mapping
}

func narrowAllowedFunctionChoice(choice *Choice, target types.RelayFormat) (*Choice, []types.ConversionDiagnostic) {
	if choice == nil || len(choice.AllowedNames) == 0 {
		return choice, nil
	}
	normalized := *choice
	normalized.AllowedNames = nil
	if len(choice.AllowedNames) == 1 {
		normalized.Mode = ChoiceNamed
		normalized.Kind = KindFunction
		normalized.Name = choice.AllowedNames[0]
		return &normalized, nil
	}
	return &normalized, []types.ConversionDiagnostic{semanticLoss(
		"tool_choice.allowed_function_names",
		"allowed_function_subset_unrepresentable",
		fmt.Sprintf("%s cannot restrict a required tool call to Gemini's %d-name function subset", target, len(choice.AllowedNames)),
	)}
}

func semanticLoss(path string, code string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{Code: code, Path: path, Message: message, Severity: types.ConversionDiagnosticError}
}

func presentationLoss(path string, code string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{Code: code, Path: path, Message: message, Severity: types.ConversionDiagnosticWarning}
}

func locationMap(location *ApproximateLocation) map[string]any {
	value := map[string]any{
		"city":     location.City,
		"region":   location.Region,
		"country":  location.Country,
		"timezone": location.Timezone,
	}
	deleteEmptyStrings(value)
	return value
}

func deleteEmptyStrings(value map[string]any) {
	for key, item := range value {
		if text, ok := item.(string); ok && text == "" {
			delete(value, key)
		}
	}
}
