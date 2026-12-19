/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  CHANNEL_TYPE_NEW_API,
  CHANNEL_TYPE_TASK_PLUGIN,
  CLAUDE_FIELD_PASSTHROUGH_TYPES,
  FIELD_PASSTHROUGH_TYPES,
  MODEL_FETCHABLE_TYPES,
  OPENAI_FIELD_PASSTHROUGH_TYPES,
} from '../constants'
import type { Channel } from '../types'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  parseAdvancedCustomConfig,
  stringifyAdvancedCustomConfig,
} from './advanced-custom'
import {
  HTTP_PROTOCOL_AUTO,
  HTTP_PROTOCOL_HTTP1,
  isJsonObjectValue,
  normalizeHttp2ConnectionShards,
  normalizeHttpProtocol,
  type ChannelFormValues,
} from './channel-form-schema'
import { readTaskExtendPluginKeys } from './channel-plugin-extensions'
import { supportsResponsesWebSocket } from './responses-websocket'

export {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  type ChannelFormValues,
} from './channel-form-schema'

// ============================================================================
// Transform Functions
// ============================================================================

/**
 * Transform Channel from API to Form default values
 */
export function transformChannelToFormDefaults(
  channel: Channel
): ChannelFormValues {
  let extraSettings = {
    task_plugin_key: '',
    task_extend_plugin_keys: [] as string[],
    force_format: false,
    thinking_to_content: false,
    proxy: '',
    http_protocol: HTTP_PROTOCOL_AUTO as 'auto' | 'http1',
    http2_connection_shards: 1,
    tls_insecure_skip_verify: false,
    pass_through_body_enabled: false,
    responses_websocket_enabled: false,
    system_prompt: '',
    system_prompt_override: false,
  }

  if (channel.setting) {
    try {
      const parsed: unknown = JSON.parse(channel.setting)
      if (isJsonObjectValue(parsed)) {
        const protocol = normalizeHttpProtocol(
          parsed.http_protocol as string | undefined
        )
        const shards = normalizeHttp2ConnectionShards(
          parsed.http2_connection_shards as number | undefined
        )
        extraSettings = {
          task_plugin_key:
            typeof parsed.task_plugin_key === 'string'
              ? parsed.task_plugin_key
              : '',
          task_extend_plugin_keys: readTaskExtendPluginKeys(
            channel.type,
            parsed
          ),
          force_format: Boolean(parsed.force_format),
          thinking_to_content: Boolean(parsed.thinking_to_content),
          proxy: typeof parsed.proxy === 'string' ? parsed.proxy : '',
          http_protocol: protocol,
          http2_connection_shards:
            protocol === HTTP_PROTOCOL_HTTP1 ? 1 : shards,
          tls_insecure_skip_verify: parsed.tls_insecure_skip_verify === true,
          pass_through_body_enabled: Boolean(parsed.pass_through_body_enabled),
          responses_websocket_enabled:
            parsed.responses_websocket_enabled === true,
          system_prompt:
            typeof parsed.system_prompt === 'string'
              ? parsed.system_prompt
              : '',
          system_prompt_override: Boolean(parsed.system_prompt_override),
        }
      }
    } catch (error) {
      if (import.meta.env.DEV) {
        // eslint-disable-next-line no-console
        console.error('Failed to parse channel setting:', error)
      }
    }
  }

  let vertexKeyType: 'json' | 'api_key' = 'json'
  let vertexProjectId = ''
  let vertexApiVersion: 'v1' | 'v1beta1' = 'v1'
  let azureResponsesVersion = ''
  let isEnterpriseAccount = false
  let awsKeyType: 'ak_sk' | 'api_key' = 'ak_sk'
  let awsApiType: 'invoke_model' | 'mantle' = 'invoke_model'
  let allowServiceTier = false
  let disableStore = false
  let allowSafetyIdentifier = false
  let allowIncludeObfuscation = false
  let allowInferenceGeo = false
  let allowSpeed = false
  let claudeBetaQuery = false
  let disableTaskPollingSleep = false
  let upstreamModelUpdateCheckEnabled = false
  let upstreamModelUpdateAutoSyncEnabled = false
  let upstreamModelUpdateIgnoredModels = ''
  let advancedCustom = ''

  if (channel.settings) {
    try {
      const parsed: unknown = JSON.parse(channel.settings)
      if (isJsonObjectValue(parsed)) {
        vertexKeyType =
          parsed.vertex_key_type === 'api_key' ? 'api_key' : 'json'
        vertexProjectId =
          typeof parsed.vertex_project_id === 'string'
            ? parsed.vertex_project_id
            : ''
        vertexApiVersion =
          parsed.vertex_api_version === 'v1beta1' ? 'v1beta1' : 'v1'
        azureResponsesVersion =
          typeof parsed.azure_responses_version === 'string'
            ? parsed.azure_responses_version
            : ''
        isEnterpriseAccount = parsed.openrouter_enterprise === true
        awsKeyType = parsed.aws_key_type === 'api_key' ? 'api_key' : 'ak_sk'
        awsApiType =
          parsed.aws_api_type === 'mantle' ? 'mantle' : 'invoke_model'
        allowServiceTier = parsed.allow_service_tier === true
        disableStore = parsed.disable_store === true
        allowSafetyIdentifier = parsed.allow_safety_identifier === true
        allowIncludeObfuscation = parsed.allow_include_obfuscation === true
        allowInferenceGeo = parsed.allow_inference_geo === true
        allowSpeed = parsed.allow_speed === true
        claudeBetaQuery = parsed.claude_beta_query === true
        disableTaskPollingSleep = parsed.disable_task_polling_sleep === true
        upstreamModelUpdateCheckEnabled =
          parsed.upstream_model_update_check_enabled === true
        upstreamModelUpdateAutoSyncEnabled =
          parsed.upstream_model_update_auto_sync_enabled === true
        upstreamModelUpdateIgnoredModels = Array.isArray(
          parsed.upstream_model_update_ignored_models
        )
          ? parsed.upstream_model_update_ignored_models.join(',')
          : ''
        if (parsed.advanced_custom) {
          advancedCustom = stringifyAdvancedCustomConfig(parsed.advanced_custom)
        }
      }
    } catch (error) {
      if (import.meta.env.DEV) {
        // eslint-disable-next-line no-console
        console.error('Failed to parse channel settings:', error)
      }
    }
  }

  return {
    name: channel.name || '',
    type: channel.type,
    base_url: channel.base_url || '',
    key: '', // Never populate key from backend for security
    openai_organization: channel.openai_organization || '',
    models: channel.models || '',
    group: parseGroups(channel.group || 'default'),
    model_mapping: channel.model_mapping || '',
    channel_source: channel.channel_source || undefined,
    supply_cost_multiplier: channel.supply_cost_multiplier ?? undefined,
    test_model: channel.test_model || '',
    auto_ban: channel.auto_ban ?? 1,
    status: channel.status,
    status_code_mapping: channel.status_code_mapping || '',
    tag: channel.tag || '',
    remark: channel.remark || '',
    setting: channel.setting || '',
    param_override: channel.param_override || '',
    header_override: channel.header_override || '',
    settings: channel.settings || '{}',
    other: channel.other || '',
    multi_key_mode: 'single',
    multi_key_type: channel.channel_info.multi_key_mode || 'random',
    batch_add_set_key_prefix_2_name: false,
    key_mode: 'append',
    ...extraSettings,
    is_enterprise_account: isEnterpriseAccount,
    vertex_key_type: vertexKeyType,
    vertex_project_id: vertexProjectId,
    vertex_api_version: vertexApiVersion,
    azure_responses_version: azureResponsesVersion,
    aws_key_type: awsKeyType,
    aws_api_type: awsApiType,
    allow_service_tier: allowServiceTier,
    disable_store: disableStore,
    allow_include_obfuscation: allowIncludeObfuscation,
    allow_inference_geo: allowInferenceGeo,
    allow_speed: allowSpeed,
    claude_beta_query: claudeBetaQuery,
    disable_task_polling_sleep: disableTaskPollingSleep,
    allow_safety_identifier: allowSafetyIdentifier,
    upstream_model_update_check_enabled: upstreamModelUpdateCheckEnabled,
    upstream_model_update_auto_sync_enabled: upstreamModelUpdateAutoSyncEnabled,
    upstream_model_update_ignored_models: upstreamModelUpdateIgnoredModels,
    advanced_custom: advancedCustom,
  }
}

function buildSettingJSON(
  formData: ChannelFormValues,
  previousSetting?: string
): string {
  let previous: unknown
  if (previousSetting?.trim()) {
    try {
      previous = JSON.parse(previousSetting)
    } catch {
      // Fall back to the field values when the stored value is invalid JSON.
    }
  }

  const settingObj: Record<string, unknown> = {
    ...(isJsonObjectValue(previous) ? previous : {}),
    task_plugin_key:
      formData.type === CHANNEL_TYPE_TASK_PLUGIN
        ? formData.task_plugin_key?.trim() || ''
        : undefined,
    task_extend_plugin_keys:
      formData.type === CHANNEL_TYPE_NEW_API &&
      formData.task_extend_plugin_keys?.length
        ? formData.task_extend_plugin_keys
        : undefined,
    force_format: formData.force_format || false,
    thinking_to_content: formData.thinking_to_content || false,
    proxy: formData.proxy?.trim() || '',
    pass_through_body_enabled: formData.pass_through_body_enabled === true,
    responses_websocket_enabled:
      supportsResponsesWebSocket(formData.type) &&
      formData.responses_websocket_enabled === true,
    system_prompt: formData.system_prompt || '',
    system_prompt_override: formData.system_prompt_override || false,
    http_protocol: undefined,
    http2_connection_shards: undefined,
    tls_insecure_skip_verify: undefined,
  }

  const protocol = normalizeHttpProtocol(formData.http_protocol)
  const shards =
    protocol === HTTP_PROTOCOL_HTTP1
      ? 1
      : normalizeHttp2ConnectionShards(formData.http2_connection_shards)

  if (protocol === HTTP_PROTOCOL_HTTP1) {
    settingObj.http_protocol = HTTP_PROTOCOL_HTTP1
  } else if (shards > 1) {
    settingObj.http2_connection_shards = shards
  }
  if (formData.tls_insecure_skip_verify === true) {
    settingObj.tls_insecure_skip_verify = true
  }

  return JSON.stringify(settingObj)
}

function buildSettingsJSON(formData: ChannelFormValues): string {
  let settingsObj: Record<string, unknown> = {}

  if (formData.settings && formData.settings !== '{}') {
    try {
      const parsed: unknown = JSON.parse(formData.settings)
      if (isJsonObjectValue(parsed)) {
        settingsObj = parsed
      }
    } catch (error) {
      if (import.meta.env.DEV) {
        // eslint-disable-next-line no-console
        console.error('Failed to parse existing settings:', error)
      }
    }
  }

  // Vertex AI (type 41)
  if (formData.type === 41) {
    settingsObj.vertex_key_type = formData.vertex_key_type || 'json'
    const vertexProjectId = formData.vertex_project_id?.trim()
    if (settingsObj.vertex_key_type === 'api_key' && vertexProjectId) {
      settingsObj.vertex_project_id = vertexProjectId
    } else {
      delete settingsObj.vertex_project_id
    }
    settingsObj.vertex_api_version = formData.vertex_api_version || 'v1'
  } else {
    delete settingsObj.vertex_key_type
    delete settingsObj.vertex_project_id
    delete settingsObj.vertex_api_version
  }

  // Azure (type 3)
  if (formData.type === 3 && formData.azure_responses_version) {
    settingsObj.azure_responses_version = formData.azure_responses_version
  } else if ('azure_responses_version' in settingsObj) {
    delete settingsObj.azure_responses_version
  }

  // OpenRouter (type 20)
  if (formData.type === 20) {
    settingsObj.openrouter_enterprise = formData.is_enterprise_account === true
  } else if ('openrouter_enterprise' in settingsObj) {
    delete settingsObj.openrouter_enterprise
  }

  // AWS (type 33)
  if (formData.type === 33) {
    settingsObj.aws_key_type = formData.aws_key_type || 'ak_sk'
    settingsObj.aws_api_type = formData.aws_api_type || 'invoke_model'
  } else {
    delete settingsObj.aws_key_type
    delete settingsObj.aws_api_type
  }

  // Field passthrough controls
  if (FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_service_tier = formData.allow_service_tier === true
  } else if ('allow_service_tier' in settingsObj) {
    delete settingsObj.allow_service_tier
  }

  if (OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.disable_store = formData.disable_store === true
    settingsObj.allow_safety_identifier =
      formData.allow_safety_identifier === true
    settingsObj.allow_include_obfuscation =
      formData.allow_include_obfuscation === true
  } else {
    delete settingsObj.disable_store
    delete settingsObj.allow_safety_identifier
    delete settingsObj.allow_include_obfuscation
  }

  if (
    OPENAI_FIELD_PASSTHROUGH_TYPES.has(formData.type) ||
    CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)
  ) {
    settingsObj.allow_inference_geo = formData.allow_inference_geo === true
  } else if ('allow_inference_geo' in settingsObj) {
    delete settingsObj.allow_inference_geo
  }

  if (CLAUDE_FIELD_PASSTHROUGH_TYPES.has(formData.type)) {
    settingsObj.allow_speed = formData.allow_speed === true
  } else if ('allow_speed' in settingsObj) {
    delete settingsObj.allow_speed
  }

  if (formData.type === 14) {
    settingsObj.claude_beta_query = formData.claude_beta_query === true
  } else if ('claude_beta_query' in settingsObj) {
    delete settingsObj.claude_beta_query
  }

  if ('ollama_openai_chat' in settingsObj) {
    delete settingsObj.ollama_openai_chat
  }

  settingsObj.disable_task_polling_sleep =
    formData.disable_task_polling_sleep === true

  // Upstream model update settings
  if (MODEL_FETCHABLE_TYPES.has(formData.type)) {
    settingsObj.upstream_model_update_check_enabled =
      formData.upstream_model_update_check_enabled === true
    settingsObj.upstream_model_update_auto_sync_enabled =
      settingsObj.upstream_model_update_check_enabled === true &&
      formData.upstream_model_update_auto_sync_enabled === true
    settingsObj.upstream_model_update_ignored_models = [
      ...new Set(
        String(formData.upstream_model_update_ignored_models || '')
          .split(',')
          .map((model) => model.trim())
          .filter(Boolean)
      ),
    ]
    if (
      !Array.isArray(settingsObj.upstream_model_update_last_detected_models) ||
      settingsObj.upstream_model_update_check_enabled !== true
    ) {
      settingsObj.upstream_model_update_last_detected_models = []
    }
    if (typeof settingsObj.upstream_model_update_last_check_time !== 'number') {
      settingsObj.upstream_model_update_last_check_time = 0
    }
  }

  if (formData.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
    const advancedCustomConfig = parseAdvancedCustomConfig(
      formData.advanced_custom
    )
    if (advancedCustomConfig) {
      settingsObj.advanced_custom = advancedCustomConfig
    }
  } else if ('advanced_custom' in settingsObj) {
    delete settingsObj.advanced_custom
  }

  return JSON.stringify(settingsObj)
}

function normalizeBaseUrl(value: string | undefined): string {
  return String(value || '')
    .trim()
    .replace(/\/+$/, '')
}

function normalizeChannelKey(value: string | undefined): string {
  const trimmed = value?.trim() ?? ''
  if (!trimmed) return ''
  if (trimmed.startsWith('{') || trimmed.startsWith('[')) return trimmed
  return trimmed
    .split(/\r?\n/)
    .map((key) => key.trim())
    .filter((key) => key !== '')
    .join('\n')
}

export function transformFormDataToCreatePayload(formData: ChannelFormValues): {
  mode: 'single' | 'batch' | 'multi_to_single'
  multi_key_mode?: 'random' | 'polling'
  batch_add_set_key_prefix_2_name?: boolean
  channel: Partial<Channel>
} {
  const mode = formData.multi_key_mode || 'single'

  const channel: Partial<Channel> = {
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || null,
    key: normalizeChannelKey(formData.key),
    openai_organization: formData.openai_organization || null,
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || null,
    channel_source: formData.channel_source ?? null,
    supply_cost_multiplier: formData.supply_cost_multiplier ?? null,
    test_model: formData.test_model || null,
    auto_ban: formData.auto_ban ?? 1,
    status: formData.status,
    status_code_mapping: formData.status_code_mapping || null,
    tag: formData.tag || null,
    remark: formData.remark || '',
    setting: buildSettingJSON(formData),
    param_override: formData.param_override || null,
    header_override: formData.header_override || null,
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  Object.keys(channel).forEach((key) => {
    if (channel[key as keyof typeof channel] === '') {
      ;(channel as Record<string, unknown>)[key] = null
    }
  })

  return {
    mode,
    multi_key_mode:
      mode === 'multi_to_single' ? formData.multi_key_type : undefined,
    batch_add_set_key_prefix_2_name:
      mode === 'batch' ? formData.batch_add_set_key_prefix_2_name : undefined,
    channel,
  }
}

export function transformFormDataToUpdatePayload(
  formData: ChannelFormValues,
  channelId: number
): Partial<Channel> {
  // Send explicit empty strings for clearable fields so GORM updates can clear them.
  const payload: Partial<Channel> = {
    id: channelId,
    name: formData.name,
    type: formData.type,
    base_url: normalizeBaseUrl(formData.base_url) || '',
    openai_organization: formData.openai_organization || '',
    models: formData.models,
    group: formatGroups(formData.group),
    model_mapping: formData.model_mapping || '',
    channel_source: formData.channel_source ?? null,
    supply_cost_multiplier: formData.supply_cost_multiplier ?? null,
    test_model: formData.test_model || '',
    auto_ban: formData.auto_ban ?? 1,
    status_code_mapping: formData.status_code_mapping || '',
    tag: formData.tag || '',
    remark: formData.remark || '',
    setting: buildSettingJSON(formData, formData.setting),
    param_override: formData.param_override || '',
    header_override: formData.header_override || '',
    settings: buildSettingsJSON(formData),
    other: formData.other || '',
  }

  const normalizedKey = normalizeChannelKey(formData.key)
  if (normalizedKey) {
    payload.key = normalizedKey
  }

  return payload
}

export function channelRequiresTaskPluginBind(
  channel: Pick<Channel, 'type' | 'setting'> | null | undefined
): boolean {
  if (!channel) return false
  if (channel.type === CHANNEL_TYPE_TASK_PLUGIN) return true
  if (!channel.setting) return false
  try {
    const parsed: unknown = JSON.parse(channel.setting)
    if (!isJsonObjectValue(parsed)) return false
    if (
      typeof parsed.task_plugin_key === 'string' &&
      parsed.task_plugin_key.trim() !== ''
    ) {
      return true
    }
    return Array.isArray(parsed.task_extend_plugin_keys)
      ? parsed.task_extend_plugin_keys.some(
          (k) => typeof k === 'string' && k.trim() !== ''
        )
      : false
  } catch {
    return false
  }
}

function parseGroups(groups: string): string[] {
  if (!groups) return []
  return groups
    .split(',')
    .map((g) => g.trim())
    .filter((g) => g.length > 0)
}

function formatGroups(groups: string[]): string {
  return groups.join(',')
}
