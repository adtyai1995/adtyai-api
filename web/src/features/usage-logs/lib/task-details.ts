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
import { mentionsRefund } from '@/lib/finance-display'
import { translateServerText } from '@/lib/server-error-message'

import type { TaskLog, TaskPluginInfo, TaskPluginRuntimeInfo } from '../types'

export function formatTaskFailureReason(
  t: Parameters<typeof translateServerText>[0],
  reason: string
): string {
  if (
    reason ===
      'Task timed out (a task left by the old system is not refunded; contact the administrator)' ||
    reason === '任务超时（旧系统遗留任务，不进行退款，请联系管理员）'
  ) {
    return t('Legacy task timed out. Contact the administrator.')
  }
  const text = translateServerText(t, reason)
  if (!mentionsRefund(text)) return text
  const diagnostic = text
    .split(/(?<=[.!?;])\s+|(?<=[。！？；])\s*|\n+/u)
    .filter((sentence) => !mentionsRefund(sentence))
    .join(' ')
    .trim()
  return diagnostic || t('Task failed')
}

interface TaskDetailAccess {
  plugin?: TaskPluginInfo
  runtime?: TaskPluginRuntimeInfo
  upstreamTaskId?: string
  nodeName?: string
}

export function resolveTaskDetailAccess(
  log: TaskLog,
  isAdmin: boolean,
  isRoot: boolean
): TaskDetailAccess {
  if (!isAdmin) return {}

  const access: TaskDetailAccess = {
    plugin: log.admin_info?.task_plugin,
  }
  if (!isRoot) return access

  access.runtime = log.root_info?.task_plugin
  access.upstreamTaskId = log.root_info?.upstream_task_id
  access.nodeName = log.root_info?.node_name
  return access
}
