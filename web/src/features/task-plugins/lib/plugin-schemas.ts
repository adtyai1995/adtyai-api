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
import { z } from 'zod'

import type {
  MarketplaceIndexVersion,
  MarketplacePlugin,
  PluginMetaPreview,
  PluginPreviewField,
  PluginPreviewValues,
} from '../types'

const nonemptyString = z.string().min(1)

export const pluginProtocolClaimsSchema = z.array(
  z.union([
    nonemptyString,
    z.object({
      name: nonemptyString,
      models: z.array(nonemptyString).optional(),
      supports: z.array(z.enum(['stream', 'sync', 'background'])).optional(),
    }),
  ])
)

export const pluginPreviewSchemas = {
  models: z.array(nonemptyString),
  protocols: pluginProtocolClaimsSchema,
  routes: z.array(
    z.object({
      method: nonemptyString,
      path: nonemptyString,
      type: z.enum(['submit', 'query', 'dynamic']),
      models: z.array(nonemptyString).optional(),
    })
  ),
  channelTypes: z.array(z.number().int().nonnegative()),
  baseUrl: z.string(),
  allowedHosts: z.array(nonemptyString),
  auth: z
    .union([z.string(), z.object({ type: z.string() })])
    .transform((auth) => (typeof auth === 'string' ? auth : auth.type)),
}

/** Source absence is a fact; only unresolved source fields fall back to index hints. */
export function resolvePluginMetaPreview(
  plugin: MarketplacePlugin | undefined,
  version: MarketplaceIndexVersion | undefined,
  source: PluginMetaPreview | undefined
): PluginMetaPreview['fields'] {
  const latest = version?.version === plugin?.latest
  const index = {
    models: latest ? plugin?.models : undefined,
    protocols: latest ? plugin?.protocols : undefined,
    channelTypes: latest ? plugin?.channelTypes : undefined,
    routes: undefined,
    baseUrl: version?.baseUrl,
    allowedHosts: version?.allowedHosts,
    auth: version?.auth,
  }
  const fields = {} as PluginMetaPreview['fields']
  for (const key of Object.keys(
    pluginPreviewSchemas
  ) as (keyof PluginPreviewValues)[]) {
    const fromSource = source?.fields[key]
    let field: PluginPreviewField<unknown> = fromSource ?? { state: 'unknown' }
    if (!fromSource || fromSource.state === 'unknown') {
      const parsed = pluginPreviewSchemas[key].safeParse(index[key])
      if (parsed.success) {
        field = { state: 'value', value: parsed.data, origin: 'index' }
      }
    }
    Object.assign(fields, { [key]: field })
  }
  return fields
}
