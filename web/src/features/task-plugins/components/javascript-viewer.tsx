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
import { lazy, Suspense } from 'react'

import { cn } from '@/lib/utils'

export type JavaScriptViewerProps = {
  value: string
  className?: string
}

const LazyCodeMirrorReadOnly = lazy(() =>
  import('@/components/ai-elements/code-block-editor-impl').then((m) => ({
    default: m.CodeMirrorReadOnlyView,
  }))
)

export function JavaScriptViewer(props: JavaScriptViewerProps) {
  return (
    <Suspense
      fallback={
        <pre
          className={cn(
            'overflow-auto p-3 font-mono text-xs leading-[1.65] whitespace-pre-wrap',
            props.className
          )}
        >
          {props.value}
        </pre>
      }
    >
      <LazyCodeMirrorReadOnly
        value={props.value}
        language='javascript'
        className={props.className}
      />
    </Suspense>
  )
}
