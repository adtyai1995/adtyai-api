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
import i18next from 'i18next'

export const EXTERNAL_FETCH_TIMEOUT_MS = 15_000
export const MAX_MARKETPLACE_INDEX_BYTES = 2 * 1024 * 1024

export class ResponseTooLargeError extends Error {
  constructor(maxBytes: number) {
    const message = i18next.isInitialized
      ? i18next.t('Response exceeds the {{maxBytes}}-byte size limit', {
          maxBytes,
        })
      : `Response exceeds the ${maxBytes}-byte size limit`
    super(message)
    this.name = 'ResponseTooLargeError'
  }
}

export function createExternalFetchSignal(
  signal?: AbortSignal,
  timeoutMs: number = EXTERNAL_FETCH_TIMEOUT_MS
): AbortSignal {
  const timeoutSignal = AbortSignal.timeout(timeoutMs)
  return signal ? AbortSignal.any([signal, timeoutSignal]) : timeoutSignal
}

export async function readResponseBytesWithLimit(
  response: Response,
  maxBytes: number
): Promise<Uint8Array<ArrayBuffer>> {
  const declaredLength = Number(response.headers?.get('content-length'))
  if (Number.isFinite(declaredLength) && declaredLength > maxBytes) {
    await response.body?.cancel()
    throw new ResponseTooLargeError(maxBytes)
  }

  const reader = response.body?.getReader()
  if (!reader) {
    const buffer = await response.arrayBuffer()
    if (buffer.byteLength > maxBytes) {
      throw new ResponseTooLargeError(maxBytes)
    }
    return new Uint8Array(buffer)
  }

  const chunks: Uint8Array[] = []
  let totalBytes = 0
  let completed = false
  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) {
        completed = true
        break
      }
      if (!value || value.byteLength === 0) continue
      totalBytes += value.byteLength
      if (totalBytes > maxBytes) {
        throw new ResponseTooLargeError(maxBytes)
      }
      chunks.push(value)
    }
  } finally {
    if (completed) {
      reader.releaseLock()
    } else {
      await reader.cancel()
    }
  }

  const combined = new Uint8Array(new ArrayBuffer(totalBytes))
  let offset = 0
  for (const chunk of chunks) {
    combined.set(chunk, offset)
    offset += chunk.byteLength
  }
  return combined
}
