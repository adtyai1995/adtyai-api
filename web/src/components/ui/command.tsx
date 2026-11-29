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

import { Check, Search } from 'lucide-react'
import * as React from 'react'

import { InputGroup, InputGroupAddon } from '@/components/ui/input-group'
import { cn } from '@/lib/utils'

type CommandContextValue = {
  search: string
  setSearch: (value: string) => void
  shouldFilter: boolean
  activeValue: string | null
  setActiveValue: (value: string | null) => void
  listRef: React.RefObject<HTMLDivElement | null>
  visibleItemCount: number
  setVisibleItemCount: (count: number) => void
  moveActive: (direction: 1 | -1 | 'first' | 'last') => void
  selectActive: () => void
  itemCallbacksRef: React.RefObject<Map<string, () => void>>
}

const CommandContext = React.createContext<CommandContextValue | null>(null)

function useCommandContext() {
  const ctx = React.useContext(CommandContext)
  if (!ctx) {
    throw new Error('Command components must be rendered within <Command>')
  }
  return ctx
}

function extractNodeText(node: React.ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') {
    return String(node)
  }
  if (Array.isArray(node)) {
    return node.map(extractNodeText).join(' ')
  }
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    return extractNodeText(node.props.children)
  }
  return ''
}

type CommandProps = React.ComponentProps<'div'> & {
  label?: string
  defaultValue?: string
  shouldFilter?: boolean
}

function Command({
  className,
  label,
  defaultValue,
  shouldFilter = true,
  onKeyDown,
  ...props
}: CommandProps) {
  const [search, setSearch] = React.useState('')
  const [activeValue, setActiveValue] = React.useState<string | null>(
    defaultValue ?? null
  )
  const [visibleItemCount, setVisibleItemCount] = React.useState(0)
  const listRef = React.useRef<HTMLDivElement | null>(null)
  const itemCallbacksRef = React.useRef<Map<string, () => void>>(new Map())

  const getEnabledItems = React.useCallback((): HTMLElement[] => {
    const list = listRef.current
    if (!list) return []
    return Array.from(
      list.querySelectorAll<HTMLElement>(
        '[data-slot="command-item"]:not([data-disabled="true"])'
      )
    )
  }, [])

  const moveActive = React.useCallback(
    (direction: 1 | -1 | 'first' | 'last') => {
      const items = getEnabledItems()
      if (items.length === 0) {
        setActiveValue(null)
        return
      }
      let nextIndex = 0
      if (direction === 'first') {
        nextIndex = 0
      } else if (direction === 'last') {
        nextIndex = items.length - 1
      } else {
        const currentIndex = items.findIndex(
          (item) => item.dataset.commandValue === activeValue
        )
        if (currentIndex === -1) {
          nextIndex = direction === 1 ? 0 : items.length - 1
        } else {
          nextIndex = (currentIndex + direction + items.length) % items.length
        }
      }
      const nextItem = items[nextIndex]
      const nextVal = nextItem?.dataset.commandValue ?? null
      setActiveValue(nextVal)
      if (nextItem && typeof nextItem.scrollIntoView === 'function') {
        nextItem.scrollIntoView({ block: 'nearest' })
      }
    },
    [activeValue, getEnabledItems]
  )

  const selectActive = React.useCallback(() => {
    const items = getEnabledItems()
    const target =
      items.find((item) => item.dataset.commandValue === activeValue) ??
      items[0]
    const key = target?.dataset.commandValue
    if (key) {
      itemCallbacksRef.current.get(key)?.()
    }
  }, [activeValue, getEnabledItems])

  const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    onKeyDown?.(event)
    if (event.defaultPrevented) return
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      moveActive(1)
    } else if (event.key === 'ArrowUp') {
      event.preventDefault()
      moveActive(-1)
    } else if (event.key === 'Home') {
      event.preventDefault()
      moveActive('first')
    } else if (event.key === 'End') {
      event.preventDefault()
      moveActive('last')
    } else if (event.key === 'Enter') {
      event.preventDefault()
      selectActive()
    }
  }

  const contextValue = React.useMemo<CommandContextValue>(
    () => ({
      search,
      setSearch,
      shouldFilter,
      activeValue,
      setActiveValue,
      listRef,
      visibleItemCount,
      setVisibleItemCount,
      moveActive,
      selectActive,
      itemCallbacksRef,
    }),
    [
      search,
      shouldFilter,
      activeValue,
      visibleItemCount,
      moveActive,
      selectActive,
    ]
  )

  return (
    <CommandContext.Provider value={contextValue}>
      <div
        data-slot='command'
        aria-label={label}
        className={cn(
          'bg-popover text-popover-foreground flex size-full flex-col overflow-hidden rounded-xl! p-1',
          className
        )}
        onKeyDown={handleKeyDown}
        {...props}
      />
    </CommandContext.Provider>
  )
}

type CommandInputProps = Omit<React.ComponentProps<'input'>, 'onChange'> & {
  value?: string
  onValueChange?: (value: string) => void
}

function CommandInput({
  className,
  value,
  onValueChange,
  ...props
}: CommandInputProps) {
  const ctx = useCommandContext()
  const inputValue = value !== undefined ? value : ctx.search

  React.useEffect(() => {
    if (value !== undefined && value !== ctx.search) {
      ctx.setSearch(value)
    }
  }, [value, ctx])

  return (
    <div data-slot='command-input-wrapper' className='p-1 pb-0'>
      <InputGroup className='border-input/30 bg-input/30 h-8! rounded-lg! shadow-none! *:data-[slot=input-group-addon]:pl-2!'>
        <input
          type='text'
          data-slot='command-input'
          role='combobox'
          aria-expanded='true'
          aria-autocomplete='list'
          autoComplete='off'
          autoCorrect='off'
          spellCheck={false}
          value={inputValue}
          onChange={(event) => {
            const next = event.target.value
            ctx.setSearch(next)
            onValueChange?.(next)
          }}
          className={cn(
            'w-full bg-transparent text-sm outline-hidden disabled:cursor-not-allowed disabled:opacity-50',
            className
          )}
          {...props}
        />
        <InputGroupAddon>
          <Search strokeWidth={2} className='size-4 shrink-0 opacity-50' />
        </InputGroupAddon>
      </InputGroup>
    </div>
  )
}

function CommandList({
  className,
  children,
  ...props
}: React.ComponentProps<'div'>) {
  const ctx = useCommandContext()

  React.useLayoutEffect(() => {
    const list = ctx.listRef.current
    if (!list) return
    const items = Array.from(
      list.querySelectorAll<HTMLElement>('[data-slot="command-item"]')
    )
    ctx.setVisibleItemCount(items.length)
    if (
      items.length > 0 &&
      !items.some((item) => item.dataset.commandValue === ctx.activeValue)
    ) {
      const firstEnabled = items.find(
        (item) => item.dataset.disabled !== 'true'
      )
      ctx.setActiveValue(firstEnabled?.dataset.commandValue ?? null)
    }
  })

  return (
    <div
      ref={ctx.listRef}
      role='listbox'
      data-slot='command-list'
      className={cn(
        'no-scrollbar max-h-72 scroll-py-1 overflow-x-hidden overflow-y-auto outline-none',
        className
      )}
      {...props}
    >
      {children}
    </div>
  )
}

function CommandEmpty({
  className,
  children,
  ...props
}: React.ComponentProps<'div'>) {
  const ctx = useCommandContext()
  if (ctx.visibleItemCount > 0) return null
  return (
    <div
      role='presentation'
      data-slot='command-empty'
      className={cn('py-6 text-center text-sm', className)}
      {...props}
    >
      {children}
    </div>
  )
}

type CommandGroupProps = React.ComponentProps<'div'> & {
  heading?: React.ReactNode
}

function CommandGroup({
  className,
  heading,
  children,
  ...props
}: CommandGroupProps) {
  const itemsRef = React.useRef<HTMLDivElement | null>(null)
  const [hasVisibleItems, setHasVisibleItems] = React.useState(true)

  React.useLayoutEffect(() => {
    const container = itemsRef.current
    if (!container) return
    const next = container.querySelector('[data-slot="command-item"]') !== null
    setHasVisibleItems((prev) => (prev === next ? prev : next))
  })

  return (
    <div
      role='group'
      data-slot='command-group'
      hidden={!hasVisibleItems}
      className={cn('text-foreground overflow-hidden p-1', className)}
      {...props}
    >
      {heading && (
        <div
          data-slot='command-group-heading'
          className='text-muted-foreground px-2 py-1.5 text-xs font-medium'
        >
          {heading}
        </div>
      )}
      <div ref={itemsRef} data-slot='command-group-items'>
        {children}
      </div>
    </div>
  )
}

function CommandSeparator({
  className,
  ...props
}: React.ComponentProps<'div'>) {
  return (
    <div
      role='separator'
      data-slot='command-separator'
      className={cn('bg-border -mx-1 h-px', className)}
      {...props}
    />
  )
}

type CommandItemProps = Omit<React.ComponentProps<'div'>, 'onSelect'> & {
  value?: string
  disabled?: boolean
  onSelect?: (value: string) => void
}

function CommandItem({
  className,
  children,
  value,
  disabled = false,
  onSelect,
  onClick,
  onPointerMove,
  ...props
}: CommandItemProps) {
  const ctx = useCommandContext()
  const fallbackId = React.useId()
  const textValue = React.useMemo(
    () => (value ?? extractNodeText(children)).trim(),
    [value, children]
  )
  const itemKey = textValue || fallbackId
  const keyword = ctx.search.trim().toLowerCase()
  const visible =
    !ctx.shouldFilter ||
    keyword === '' ||
    textValue.toLowerCase().includes(keyword)

  React.useEffect(() => {
    const map = ctx.itemCallbacksRef.current
    if (!visible || disabled) {
      map.delete(itemKey)
      return
    }
    const trigger = () => onSelect?.(itemKey)
    map.set(itemKey, trigger)
    return () => {
      if (map.get(itemKey) === trigger) {
        map.delete(itemKey)
      }
    }
  }, [ctx.itemCallbacksRef, disabled, itemKey, onSelect, visible])

  if (!visible) return null

  const selected = ctx.activeValue === itemKey

  return (
    <div
      role='option'
      aria-selected={selected}
      aria-disabled={disabled || undefined}
      data-slot='command-item'
      data-command-value={itemKey}
      data-selected={selected ? 'true' : undefined}
      data-disabled={disabled ? 'true' : undefined}
      className={cn(
        "group/command-item data-[selected=true]:bg-muted data-[selected=true]:text-foreground data-[selected=true]:*:[svg]:text-foreground relative flex cursor-default items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-hidden select-none in-data-[slot=dialog-content]:rounded-lg! data-[disabled=true]:pointer-events-none data-[disabled=true]:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
        className
      )}
      onPointerMove={(event) => {
        if (!disabled && ctx.activeValue !== itemKey) {
          ctx.setActiveValue(itemKey)
        }
        onPointerMove?.(event)
      }}
      onClick={(event) => {
        onClick?.(event)
        if (!disabled) {
          onSelect?.(itemKey)
        }
      }}
      {...props}
    >
      {children}
      <Check
        strokeWidth={2}
        className='ml-auto opacity-0 group-data-[checked=true]/command-item:opacity-100'
      />
    </div>
  )
}

export {
  Command,
  CommandInput,
  CommandList,
  CommandEmpty,
  CommandGroup,
  CommandItem,
  CommandSeparator,
}
