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
/**
 * LobeHub Icon Loader
 * Lazily loads the curated static SVG icon URL map from @lobehub/icons-static-svg
 * in a single async chunk (zero per-icon chunk fragmentation, zero -text/-brand dead assets).
 *
 * Supports:
 * - Basic: "OpenAI", "OpenAI.Color"
 * - Size parameter: getLobeIcon("OpenAI", 20)
 */
import {
  lazy,
  Suspense,
  type ComponentType,
  type LazyExoticComponent,
  type ReactNode,
} from 'react'

import sglangLogo from '@/assets/brand-icons/sglang.svg'
import { IconSub2api } from '@/assets/custom/icon-sub2api'
import { IconWan } from '@/assets/custom/icon-wan'

import { LOBE_ICON_MANIFEST, type LobeIconEntry } from './lobe-icon-manifest'

const ALLOWED_ICON_PROPS = new Set([
  'aria-hidden',
  'aria-label',
  'className',
  'color',
  'role',
  'size',
  'title',
])

const COLOR_VARIANTS = new Set(['Color', 'BrandColor', 'TextColor'])

const CUSTOM_ICONS: Record<string, ComponentType<{ size?: number }>> = {
  SGLang: (props) => (
    <img
      src={sglangLogo}
      alt=''
      aria-hidden='true'
      loading='lazy'
      decoding='async'
      width={props.size ?? 20}
      height={props.size ?? 20}
      className='object-contain'
    />
  ),
  Sub2API: IconSub2api,
  Wan: IconWan,
}

let iconUrlsPromise: Promise<Record<string, string>> | null = null

function loadIconUrls(): Promise<Record<string, string>> {
  if (!iconUrlsPromise) {
    iconUrlsPromise = import('./lobe-icon-assets')
      .then((mod) => mod.LOBE_ICON_URLS)
      .catch((error: unknown) => {
        iconUrlsPromise = null
        throw error
      })
  }
  return iconUrlsPromise
}

const LAZY_ICONS = new Map<
  string,
  LazyExoticComponent<ComponentType<Record<string, unknown>>>
>()

function renderLobeIconFallback(
  name: string,
  size: number | string,
  identity?: { role?: string; label?: string }
): ReactNode {
  const hasIdentity = Boolean(identity?.role || identity?.label)
  return (
    <span
      role={identity?.role}
      aria-label={identity?.label}
      aria-hidden={hasIdentity ? undefined : true}
      className='bg-muted text-muted-foreground inline-flex shrink-0 items-center justify-center rounded-full text-xs font-medium'
      style={{ width: size, height: size }}
    >
      {name.charAt(0).toUpperCase() || '?'}
    </span>
  )
}

function resolveAriaHidden(
  explicit: unknown,
  role: string | undefined,
  ariaLabel: string | undefined
): boolean | undefined {
  if (typeof explicit === 'boolean') return explicit
  if (explicit === 'true') return true
  if (explicit === 'false') return false
  if (role || ariaLabel) return undefined
  return true
}

function renderStaticSvgIcon(
  url: string,
  isColor: boolean,
  iconProps: Record<string, unknown>
): ReactNode {
  const iconSize =
    typeof iconProps.size === 'number' || typeof iconProps.size === 'string'
      ? iconProps.size
      : 20
  const role = typeof iconProps.role === 'string' ? iconProps.role : undefined
  const ariaLabel =
    typeof iconProps['aria-label'] === 'string'
      ? iconProps['aria-label']
      : undefined
  const title =
    typeof iconProps.title === 'string' ? iconProps.title : undefined
  const className =
    typeof iconProps.className === 'string' ? iconProps.className : undefined
  const color =
    typeof iconProps.color === 'string' ? iconProps.color : undefined
  const ariaHidden = resolveAriaHidden(
    iconProps['aria-hidden'],
    role,
    ariaLabel
  )

  if (isColor) {
    const imgClassName = className
      ? `object-contain ${className}`
      : 'object-contain'
    return (
      <img
        src={url}
        alt=''
        aria-hidden={ariaHidden}
        role={role}
        aria-label={ariaLabel}
        title={title}
        loading='lazy'
        decoding='async'
        width={iconSize}
        height={iconSize}
        className={imgClassName}
        style={{ flex: 'none' }}
      />
    )
  }

  return (
    <span
      role={role}
      aria-label={ariaLabel}
      title={title}
      aria-hidden={ariaHidden}
      className={className}
      style={{
        display: 'inline-block',
        flex: 'none',
        width: iconSize,
        height: iconSize,
        backgroundColor: color || 'currentColor',
        WebkitMaskImage: `url("${url}")`,
        maskImage: `url("${url}")`,
        WebkitMaskRepeat: 'no-repeat',
        maskRepeat: 'no-repeat',
        WebkitMaskPosition: 'center',
        maskPosition: 'center',
        WebkitMaskSize: 'contain',
        maskSize: 'contain',
      }}
    />
  )
}

/**
 * Parse a property value from string to appropriate type
 */
function parseValue(raw: string | undefined | null): string | number | boolean {
  if (raw == null) return true

  let v = String(raw).trim()

  if (v.startsWith('{') && v.endsWith('}')) {
    v = v.slice(1, -1).trim()
  }

  if (
    (v.startsWith('"') && v.endsWith('"')) ||
    (v.startsWith("'") && v.endsWith("'"))
  ) {
    return v.slice(1, -1)
  }

  if (v === 'true') return true
  if (v === 'false') return false
  if (/^-?\d+(?:\.\d+)?$/.test(v)) return Number(v)

  return v
}

/**
 * Get LobeHub icon component by name
 */
export function getLobeIcon(
  iconName: string | undefined | null,
  size: number = 20
): ReactNode {
  const trimmedName = typeof iconName === 'string' ? iconName.trim() : ''
  const fallback = renderLobeIconFallback(trimmedName, size)
  if (!trimmedName) return fallback

  const segments = trimmedName.split('.')
  const baseKey = segments[0]
  if (Object.hasOwn(CUSTOM_ICONS, baseKey)) {
    const CustomIcon = CUSTOM_ICONS[baseKey]
    return <CustomIcon size={size} />
  }

  const entry: LobeIconEntry | undefined = Object.hasOwn(
    LOBE_ICON_MANIFEST,
    baseKey
  )
    ? LOBE_ICON_MANIFEST[baseKey]
    : undefined
  if (!entry) return fallback

  const wantsColor =
    segments.length > 1 &&
    COLOR_VARIANTS.has(segments[1]) &&
    Boolean(entry.color)
  const isColor = wantsColor || (!entry.mono && Boolean(entry.color))
  const fileName = isColor ? `${entry.slug}-color` : entry.slug
  const propStartIndex =
    segments.length > 1 && /^[A-Z]/.test(segments[1]) ? 2 : 1
  const cacheKey = `${baseKey}.${isColor ? 'Color' : 'Mono'}`

  const props: Record<string, string | number | boolean> = {}

  for (let i = propStartIndex; i < segments.length; i++) {
    const seg = segments[i]
    if (!seg) continue

    const eqIdx = seg.indexOf('=')
    if (eqIdx === -1) {
      const key = seg.trim()
      if (ALLOWED_ICON_PROPS.has(key)) {
        props[key] = true
      }
      continue
    }

    const key = seg.slice(0, eqIdx).trim()
    if (!ALLOWED_ICON_PROPS.has(key)) continue
    const valRaw = seg.slice(eqIdx + 1).trim()
    props[key] = parseValue(valRaw)
  }

  if (props.size == null && size != null) {
    props.size = size
  }

  const shownSize =
    typeof props.size === 'number' || typeof props.size === 'string'
      ? props.size
      : size
  const fallbackElement = renderLobeIconFallback(baseKey, shownSize, {
    role: typeof props.role === 'string' ? props.role : undefined,
    label:
      typeof props['aria-label'] === 'string' ? props['aria-label'] : undefined,
  })

  // Skip React.lazy + Suspense during SSR (e.g. build-time prerendering) so
  // renderToString never emits Suspense fallback templates or host stack paths.
  if (typeof window === 'undefined') {
    return fallbackElement
  }

  let IconComponent = LAZY_ICONS.get(cacheKey)
  if (!IconComponent) {
    IconComponent = lazy(() =>
      loadIconUrls()
        .then((urls) => {
          const url = Object.hasOwn(urls, fileName) ? urls[fileName] : undefined
          if (!url) {
            throw new Error(`Missing icon asset: ${fileName}`)
          }
          return {
            default: (iconProps: Record<string, unknown>) =>
              renderStaticSvgIcon(url, isColor, iconProps),
          }
        })
        .catch(() => {
          LAZY_ICONS.delete(cacheKey)
          return {
            default: (iconProps: Record<string, unknown>) =>
              renderLobeIconFallback(
                baseKey,
                typeof iconProps.size === 'number' ||
                  typeof iconProps.size === 'string'
                  ? iconProps.size
                  : 20,
                {
                  role:
                    typeof iconProps.role === 'string'
                      ? iconProps.role
                      : undefined,
                  label:
                    typeof iconProps['aria-label'] === 'string'
                      ? iconProps['aria-label']
                      : undefined,
                }
              ),
          }
        })
    )
    LAZY_ICONS.set(cacheKey, IconComponent)
  }

  return (
    <Suspense key={cacheKey} fallback={fallbackElement}>
      <IconComponent {...props} />
    </Suspense>
  )
}

export function getLobeIconNames(): string[] {
  const names = Object.entries(LOBE_ICON_MANIFEST).flatMap(([id, icon]) =>
    icon.color ? [id, `${id}.Color`] : [id]
  )
  return [...new Set([...names, ...Object.keys(CUSTOM_ICONS)])].sort()
}
