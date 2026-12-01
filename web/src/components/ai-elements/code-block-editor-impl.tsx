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
'use client'

import { javascript } from '@codemirror/lang-javascript'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { EditorState, type Extension } from '@codemirror/state'
import {
  EditorView,
  lineNumbers,
  placeholder as placeholderExtension,
} from '@codemirror/view'
import { tags as highlightTags } from '@lezer/highlight'
import { type CSSProperties, useEffect, useMemo, useRef } from 'react'

import { CodeBlockFrame } from './code-block-frame'
import {
  getRequestedCodeLanguage,
  type CodeBlockEditorProps,
  type CodeBlockLanguage,
} from './code-block-types'

const codeMirrorTheme = EditorView.theme({
  '&': {
    background: 'transparent',
    color: 'var(--foreground)',
    fontSize: '13px',
  },
  '.cm-content': {
    caretColor: 'var(--foreground)',
    fontFamily: 'var(--font-mono)',
    lineHeight: '1.5rem',
    minHeight: 'var(--code-editor-min-height)',
    minWidth: 'max-content',
    padding: '1rem 1rem 1rem 0',
  },
  '.cm-editor': {
    background: 'transparent',
    width: '100%',
  },
  '.cm-focused': {
    outline: 'none',
  },
  '.cm-gutters': {
    background: 'transparent',
    borderRight: '0',
    color: 'var(--muted-foreground)',
    fontFamily: 'var(--font-mono)',
    fontSize: '13px',
    lineHeight: '1.5rem',
    padding: '0 1rem 0 0',
  },
  '.cm-gutters:empty': {
    display: 'none',
  },
  '.cm-lineNumbers .cm-gutterElement': {
    minWidth: '2.5rem',
    padding: '0 1rem 0 0',
    textAlign: 'right',
  },
  '.cm-line': {
    padding: '0',
  },
  '.cm-scroller': {
    fontFamily: 'var(--font-mono)',
    lineHeight: '1.5rem',
    minHeight: 'var(--code-editor-min-height)',
    overflow: 'auto',
  },
  '.cm-selectionBackground': {
    background:
      'color-mix(in oklch, var(--primary) 28%, transparent) !important',
  },
})

const codeMirrorReadOnlyTheme = EditorView.theme({
  '&': { height: '100%', backgroundColor: 'transparent', fontSize: '13px' },
  '.cm-scroller': {
    overflow: 'auto',
    fontFamily: 'var(--font-mono)',
    lineHeight: '1.65',
  },
  '.cm-content': { padding: '12px 0' },
  '.cm-gutters': {
    backgroundColor: 'transparent',
    color: 'var(--muted-foreground)',
    borderColor: 'var(--border)',
  },
  '.cm-line': { padding: '0 12px' },
})

const codeMirrorHighlightStyle = syntaxHighlighting(
  HighlightStyle.define([
    { tag: highlightTags.heading, color: '#e06c75', fontWeight: '600' },
    { tag: [highlightTags.strong, highlightTags.emphasis], color: '#d19a66' },
    { tag: [highlightTags.link, highlightTags.url], color: '#61afef' },
    {
      tag: [highlightTags.monospace, highlightTags.contentSeparator],
      color: '#98c379',
    },
    {
      tag: [highlightTags.keyword, highlightTags.processingInstruction],
      color: '#c678dd',
    },
    {
      tag: [highlightTags.atom, highlightTags.bool, highlightTags.number],
      color: '#d19a66',
    },
    { tag: [highlightTags.string, highlightTags.inserted], color: '#98c379' },
    { tag: [highlightTags.deleted, highlightTags.invalid], color: '#e06c75' },
    {
      tag: [highlightTags.meta, highlightTags.comment],
      color: 'var(--muted-foreground)',
    },
  ])
)

function getCodeMirrorLanguageExtension(language: CodeBlockLanguage) {
  const requestedLanguage = getRequestedCodeLanguage(language)
  if (requestedLanguage === 'javascript' || requestedLanguage === 'jsx') {
    return javascript({ jsx: requestedLanguage === 'jsx' })
  }
  if (requestedLanguage === 'typescript' || requestedLanguage === 'tsx') {
    return javascript({ jsx: requestedLanguage === 'tsx', typescript: true })
  }
  return []
}

function getCodeMirrorExtensions(options: {
  language: CodeBlockLanguage
  onKeyDown?: (event: globalThis.KeyboardEvent) => void
  placeholder?: string
  readOnly?: boolean
  lineWrapping?: boolean
}): Extension[] {
  const extensions: Extension[] = [
    lineNumbers(),
    getCodeMirrorLanguageExtension(options.language),
    codeMirrorHighlightStyle,
    options.readOnly ? codeMirrorReadOnlyTheme : codeMirrorTheme,
    EditorState.tabSize.of(2),
  ]

  if (options.readOnly) {
    extensions.push(
      EditorState.readOnly.of(true),
      EditorView.editable.of(false)
    )
  } else if (options.onKeyDown) {
    const onKeyDown = options.onKeyDown
    extensions.push(
      EditorView.domEventHandlers({
        keydown(event) {
          onKeyDown(event)
          return event.defaultPrevented
        },
      })
    )
  }

  if (options.lineWrapping) {
    extensions.push(EditorView.lineWrapping)
  }

  if (options.placeholder) {
    extensions.push(placeholderExtension(options.placeholder))
  }

  return extensions
}

export type CodeMirrorReadOnlyProps = {
  value: string
  language?: CodeBlockLanguage
  className?: string
}

/** Shared read-only CodeMirror viewer reusing the single unified highlight theme. */
export function CodeMirrorReadOnlyView(props: CodeMirrorReadOnlyProps) {
  const hostRef = useRef<HTMLDivElement>(null)
  const viewRef = useRef<EditorView | null>(null)
  const initialValueRef = useRef(props.value)
  const language = props.language ?? 'javascript'

  const extensions = useMemo(
    () =>
      getCodeMirrorExtensions({
        language,
        readOnly: true,
        lineWrapping: true,
      }),
    [language]
  )

  useEffect(() => {
    const host = hostRef.current
    if (!host) return
    const view = new EditorView({
      parent: host,
      state: EditorState.create({
        doc: initialValueRef.current,
        extensions,
      }),
    })
    viewRef.current = view
    return () => {
      view.destroy()
      viewRef.current = null
    }
  }, [extensions])

  useEffect(() => {
    initialValueRef.current = props.value
    const view = viewRef.current
    if (!view) return
    const current = view.state.doc.toString()
    if (current === props.value) return
    view.dispatch({
      changes: {
        from: 0,
        to: view.state.doc.length,
        insert: props.value,
      },
    })
  }, [props.value])

  return <div ref={hostRef} className={props.className} />
}

export default function CodeBlockEditorImpl({
  actions,
  ariaLabel,
  autoFocus = true,
  className,
  language,
  onChange,
  onKeyDown,
  placeholder,
  rows = 8,
  title,
  value,
  ...props
}: CodeBlockEditorProps) {
  const editorHostRef = useRef<HTMLDivElement>(null)
  const editorViewRef = useRef<EditorView | null>(null)
  const initialValueRef = useRef(value)
  const onChangeRef = useRef(onChange)
  const onKeyDownRef = useRef(onKeyDown)
  const editorMinHeight = `${Math.max(4, rows) * 1.5 + 2}rem`

  const editorExtensions = useMemo(
    () =>
      getCodeMirrorExtensions({
        language,
        onKeyDown: (event) => onKeyDownRef.current?.(event),
        placeholder,
      }),
    [language, placeholder]
  )

  useEffect(() => {
    onChangeRef.current = onChange
    onKeyDownRef.current = onKeyDown
  }, [onChange, onKeyDown])

  useEffect(() => {
    const editorHost = editorHostRef.current
    if (!editorHost) return

    const editorView = new EditorView({
      doc: initialValueRef.current,
      extensions: [
        ...editorExtensions,
        EditorView.updateListener.of((update) => {
          if (update.docChanged) {
            onChangeRef.current?.(update.state.doc.toString())
          }
        }),
      ],
      parent: editorHost,
    })
    editorViewRef.current = editorView
    if (autoFocus) {
      editorView.focus()
    }

    return () => {
      editorView.destroy()
      editorViewRef.current = null
    }
  }, [autoFocus, editorExtensions])

  useEffect(() => {
    initialValueRef.current = value
    const editorView = editorViewRef.current
    if (!editorView) return
    const currentValue = editorView.state.doc.toString()
    if (currentValue === value) return

    editorView.dispatch({
      changes: {
        from: 0,
        to: editorView.state.doc.length,
        insert: value,
      },
    })
  }, [value])

  return (
    <CodeBlockFrame
      bodyClassName='p-0'
      className={className}
      endActions={actions}
      showToolbar
      title={title}
      {...props}
    >
      <div
        aria-label={ariaLabel}
        className='min-h-(--code-editor-min-height)'
        ref={editorHostRef}
        role='textbox'
        style={
          {
            '--code-editor-min-height': editorMinHeight,
          } as CSSProperties
        }
      />
    </CodeBlockFrame>
  )
}
