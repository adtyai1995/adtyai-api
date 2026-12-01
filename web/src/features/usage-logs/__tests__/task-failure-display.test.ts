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
import { describe, expect, it } from 'vitest'

import { formatTaskFailureReason } from '../lib/task-details'

const t = (key: string) => key

describe('formatTaskFailureReason', () => {
  it.each([
    'Task timed out (a task left by the old system is not refunded; contact the administrator)',
    '任务超时（旧系统遗留任务，不进行退款，请联系管理员）',
  ])('retains timeout guidance for a stored legacy failure: %s', (reason) => {
    expect(formatTaskFailureReason(t, reason)).toBe(
      'Legacy task timed out. Contact the administrator.'
    )
  })

  it('preserves ordinary upstream diagnostics verbatim', () => {
    expect(
      formatTaskFailureReason(t, 'Upstream decoder rejected frame 41')
    ).toBe('Upstream decoder rejected frame 41')
  })

  it('keeps public diagnostic sentences from a mixed failure message', () => {
    expect(
      formatTaskFailureReason(t, 'Renderer 1.2 failed. Quota refunded.')
    ).toBe('Renderer 1.2 failed.')
    expect(formatTaskFailureReason(t, 'Quota refunded')).toBe('Task failed')
  })
})
