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
import { formatTimestampToDate } from '@/lib/format'

import type { TaskPluginOption } from '../../api'
import {
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_VLLM,
  FIELD_PLACEHOLDERS,
} from '../../constants'
import {
  getKeyPromptForType,
  parseModelsString,
  type ChannelFormValues,
} from '../../lib'
import type { ChannelProviderTarget } from '../../lib/channel-configuration'
import { getChannelTypeConfig } from '../../lib/channel-type-config'

export type ModelMappingGuardrail = {
  invalidJson: boolean
  entries: Array<{ source: string; target: string }>
  missingSourceModels: string[]
  exposedTargetModels: string[]
}

export type ModelMappingSyncBaseline = {
  aliases: Set<string>
  targets: Set<string>
}

export type UpstreamUpdateMeta = {
  lastCheckTime: unknown
  detectedModels: string[]
}

export type PrefillGroupOption = {
  id: number
  name: string
  items: string | string[]
}

export const MODEL_MAPPING_PREVIEW_FALLBACK: Array<{
  source: string
  target: string
}> = [{ source: 'client-model', target: 'upstream-model' }]

export const ADVANCED_CUSTOM_ROUTE_TYPE_PREVIEW_LIMIT = 3
export const UPSTREAM_DETECTED_MODEL_PREVIEW_LIMIT = 8

/** Stable empty list so memoized consumers do not re-run on every render. */
export const NO_UPSTREAM_MODELS: string[] = []

export const SENSITIVE_FORM_FIELDS = [
  'type',
  'base_url',
  'key',
  'openai_organization',
  'other',
  'key_mode',
  'param_override',
  'header_override',
  'settings',
  'setting',
  'advanced_custom',
  'is_enterprise_account',
  'vertex_key_type',
  'vertex_project_id',
  'vertex_api_version',
  'aws_key_type',
  'aws_api_type',
  'azure_responses_version',
  'force_format',
  'thinking_to_content',
  'proxy',
  'http_protocol',
  'http2_connection_shards',
  'tls_insecure_skip_verify',
  'pass_through_body_enabled',
  'responses_websocket_enabled',
  'system_prompt',
  'system_prompt_override',
  'allow_service_tier',
  'disable_store',
  'allow_safety_identifier',
  'allow_include_obfuscation',
  'allow_inference_geo',
  'allow_speed',
  'claude_beta_query',
  'ollama_openai_chat',
  'disable_task_polling_sleep',
  'upstream_model_update_check_enabled',
  'upstream_model_update_auto_sync_enabled',
  'upstream_model_update_ignored_models',
] satisfies (keyof ChannelFormValues)[]

export const PARAM_OVERRIDE_NEW_FORMAT_TEMPLATE = JSON.stringify(
  {
    operations: [
      {
        path: 'temperature',
        mode: 'set',
        value: 0.7,
        conditions: [
          {
            path: 'model',
            mode: 'prefix',
            value: 'gpt',
          },
        ],
        logic: 'AND',
      },
    ],
  },
  null,
  2
)

export const HEADER_OVERRIDE_DEFAULT_TEMPLATE = JSON.stringify(
  {
    '*': true,
    're:^X-Trace-.*$': true,
    'X-Foo': '{client_header:X-Foo}',
    Authorization: 'Bearer {api_key}',
  },
  null,
  2
)

export const HEADER_OVERRIDE_PASSTHROUGH_TEMPLATE = JSON.stringify(
  { '*': true },
  null,
  2
)

export function createEmptyModelMappingGuardrail(): ModelMappingGuardrail {
  return {
    invalidJson: false,
    entries: [],
    missingSourceModels: [],
    exposedTargetModels: [],
  }
}

export function analyzeModelMappingGuardrail(
  currentModelMapping: string | undefined,
  currentModelsArray: readonly string[]
): ModelMappingGuardrail {
  if (!currentModelMapping?.trim()) {
    return createEmptyModelMappingGuardrail()
  }

  try {
    const parsed = JSON.parse(currentModelMapping)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return { ...createEmptyModelMappingGuardrail(), invalidJson: true }
    }

    const entries = Object.entries(parsed).reduce<
      Array<{ source: string; target: string }>
    >((acc, [rawSource, rawTarget]) => {
      const source = String(rawSource).trim()
      const target = String(rawTarget ?? '').trim()

      if (!source || !target) {
        return acc
      }

      acc.push({ source, target })
      return acc
    }, [])

    const currentModelsSet = new Set(currentModelsArray)
    const missingSourceModels = [
      ...new Set(
        entries
          .filter(
            (entry) =>
              Boolean(entry.source) && !currentModelsSet.has(entry.source)
          )
          .map((entry) => entry.source)
      ),
    ]

    const exposedTargetModels = [
      ...new Set(
        entries
          .filter(
            (entry) =>
              Boolean(entry.target) && currentModelsSet.has(entry.target)
          )
          .map((entry) => entry.target)
      ),
    ]

    return {
      invalidJson: false,
      entries,
      missingSourceModels,
      exposedTargetModels,
    }
  } catch {
    return { ...createEmptyModelMappingGuardrail(), invalidJson: true }
  }
}

// Mappings already reflected in the model list count as synced, so the
// redirect sync only reverts changes it made for the channel being edited.
export function getModelMappingSyncBaseline(
  mapping: string,
  modelsValue: string
): ModelMappingSyncBaseline {
  const aliases = new Set<string>()
  const targets = new Set<string>()
  let parsed: unknown
  try {
    parsed = JSON.parse(mapping.trim() || '{}')
  } catch {
    return { aliases, targets }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return { aliases, targets }
  }
  const models = new Set(parseModelsString(modelsValue))
  for (const [rawFrom, rawTo] of Object.entries(parsed)) {
    if (typeof rawTo !== 'string') continue
    const from = rawFrom.trim()
    const to = rawTo.trim()
    if (!from || !to) continue
    if (models.has(from)) aliases.add(from)
    if (!models.has(to)) targets.add(to)
  }
  return { aliases, targets }
}

export function computeSyncedModelsForMapping(
  mapping: string,
  currentModelsValue: string,
  previousAliases: ReadonlySet<string>,
  previousTargets: ReadonlySet<string>
): { models: string[]; aliases: Set<string>; targets: Set<string> } | null {
  const aliasSet = new Set<string>()
  const targetSet = new Set<string>()
  let parsed: unknown
  try {
    parsed = JSON.parse(mapping.trim() || '{}')
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return null
  }
  for (const [from, to] of Object.entries(parsed)) {
    if (typeof to !== 'string' || !from.trim() || !to.trim()) continue
    aliasSet.add(from.trim())
    targetSet.add(to.trim())
  }
  let models = parseModelsString(currentModelsValue)
  models = models.filter(
    (model) => !(previousAliases.has(model) && !aliasSet.has(model))
  )
  for (const target of previousTargets) {
    if (!targetSet.has(target) && !models.includes(target)) {
      models.push(target)
    }
  }
  models = models.filter((model) => !targetSet.has(model))
  for (const alias of aliasSet) {
    if (!models.includes(alias)) models.push(alias)
  }
  return { models, aliases: aliasSet, targets: targetSet }
}

// Binding an upstream plugin publishes its models like the type-61 prefill;
// unbinding removes the models that no remaining bound plugin declares.
export function computeTaskExtendPluginModels(
  plugins: readonly TaskPluginOption[],
  previousKeys: readonly string[],
  nextKeys: readonly string[],
  currentModelsValue: string
): string[] {
  const declaredBy = (bound: readonly string[]) =>
    new Set(
      plugins
        .filter((plugin) => bound.includes(plugin.key))
        .flatMap((plugin) => plugin.models)
    )
  const added = declaredBy(nextKeys.filter((key) => !previousKeys.includes(key)))
  const kept = declaredBy(nextKeys)
  const dropped = declaredBy(
    previousKeys.filter((key) => !nextKeys.includes(key))
  )
  const models = parseModelsString(currentModelsValue).filter(
    (model) => kept.has(model) || !dropped.has(model)
  )
  for (const model of added) {
    if (!models.includes(model)) models.push(model)
  }
  return models
}

export function formatModelNames(models: readonly string[]): string {
  return models.map((model) => `"${model}"`).join(', ')
}

export function parseSettingsRecord(
  settings: string | undefined
): Record<string, unknown> {
  if (!settings?.trim()) return {}
  try {
    const parsed = JSON.parse(settings)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>
    }
  } catch {
    return {}
  }
  return {}
}

export function parseUpstreamUpdateMeta(
  currentSettings: string | undefined
): UpstreamUpdateMeta {
  const settings = parseSettingsRecord(currentSettings)
  const detectedModels = Array.isArray(
    settings.upstream_model_update_last_detected_models
  )
    ? settings.upstream_model_update_last_detected_models
        .map((model) => String(model || '').trim())
        .filter(Boolean)
    : []

  return {
    lastCheckTime: settings.upstream_model_update_last_check_time,
    detectedModels: [...new Set(detectedModels)],
  }
}

export function formatUnixTime(timestamp: unknown): string {
  const seconds = Number(timestamp)
  if (!Number.isFinite(seconds) || seconds <= 0) return '-'
  return formatTimestampToDate(seconds, 'seconds')
}

export function resolveBaseUrlPlaceholder(
  currentType: number,
  defaultBaseURLs: Partial<Record<number, string>> | null | undefined,
  t: (key: string) => string
): string {
  if ([CHANNEL_TYPE_VLLM, CHANNEL_TYPE_SGLANG].includes(currentType)) {
    return t(
      getChannelTypeConfig(currentType).hints?.baseUrl ||
        FIELD_PLACEHOLDERS.BASE_URL
    )
  }
  return defaultBaseURLs?.[currentType] || t(FIELD_PLACEHOLDERS.BASE_URL)
}

export function getChannelKeyPlaceholder(params: {
  isEditing: boolean
  currentType: number
  awsKeyType: string | undefined
  isBatchMode: boolean
  t: (key: string) => string
}): string {
  const { isEditing, currentType, awsKeyType, isBatchMode, t } = params
  if (isEditing) {
    return t('Leave empty to keep existing key')
  }
  if (currentType === 33 && awsKeyType === 'api_key' && isBatchMode) {
    return t('Enter API Key, one per line, format: APIKey|Region')
  }
  if (currentType === 33 && awsKeyType === 'api_key') {
    return t('Enter API Key, format: APIKey|Region')
  }
  if (currentType === 33 && isBatchMode) {
    return t(
      'Enter key, one per line, format: AccessKey|SecretAccessKey|Region'
    )
  }
  if (currentType === 33) {
    return t('Enter key, format: AccessKey|SecretAccessKey|Region')
  }
  if (isBatchMode) {
    return t('Enter one key per line for batch creation')
  }
  return t(getKeyPromptForType(currentType))
}

export function getChannelDrawerDescription(params: {
  showProviderPicker: boolean
  providerTarget: ChannelProviderTarget | null
  providerLabel: string
  isEditing: boolean
  t: (key: string) => string
}): string {
  const { showProviderPicker, providerTarget, providerLabel, isEditing, t } =
    params
  if (showProviderPicker && providerTarget) {
    return `${t('Current:')} ${providerLabel}`
  }
  if (isEditing) {
    return t("Update channel configuration and click save when you're done.")
  }
  if (showProviderPicker) {
    return t('Choose a provider or plugin to configure your channel.')
  }
  return t('Configure the connection and models, then create the channel.')
}
