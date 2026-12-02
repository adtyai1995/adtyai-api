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
import { useQuery } from '@tanstack/react-query'
import { ExternalLink } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { RichContent } from '@/components/rich-content'
import { buttonVariants } from '@/components/ui/button'
import { useDocsLink } from '@/hooks/use-docs-link'
import { useStatus } from '@/hooks/use-status'
import { useApiBaseUrl } from '@/lib/adty-site'
import { api } from '@/lib/api'
import { subsiteDocument } from '@/lib/subsite-document'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { AffiliateBanner } from './components/affiliate-banner'
import { BillingSection } from './components/billing-section'
import { CapabilityBento } from './components/capability-bento'
import { FaqSection } from './components/faq-section'
import { FeatureCards } from './components/feature-cards'
import { Hero } from './components/hero'
import { ModelWall } from './components/model-wall'
import { QuickStart } from './components/quick-start'
import { useLandingData, type LandingData } from './hooks/use-landing-data'

type CustomHomePageTarget =
  | { kind: 'default' }
  | { kind: 'iframe'; url: string }
  | { kind: 'html'; content: string }
  | { kind: 'markdown'; content: string }

const DANGEROUS_URI_PREFIXES = [
  'javascript:',
  'vbscript:',
  'data:',
  'file:',
  'blob:',
]

const SCHEME_LIKE_RE = /^[a-zA-Z][a-zA-Z0-9+.-]*:/

const HTML_TAG_RE =
  /<(?:!doctype|html|head|body|style|section|article|main|header|footer|nav|aside|div|p|h[1-6]|ul|ol|li|table|thead|tbody|tr|td|th|dl|dt|dd|figure|figcaption|blockquote|pre|hr|br|img|a|span|strong|em|b|i|u|small|mark|video|audio|picture|iframe|svg)\b[^>]*>/i

async function fetchHomePageContent(): Promise<string> {
  const res = await api.get<{
    success?: boolean
    data?: string
  }>('/api/home_page_content', {
    headers: { 'Cache-Control': null },
    skipErrorHandler: true,
  })
  if (!res.data?.success || typeof res.data.data !== 'string') {
    return ''
  }
  return res.data.data.trim()
}

function extractNormalizedHost(rawUrl?: string): string {
  const trimmed = (rawUrl ?? '').trim()
  if (!trimmed) return ''
  try {
    const withScheme = /^https?:\/\//i.test(trimmed)
      ? trimmed
      : `https://${trimmed}`
    return new URL(withScheme).hostname.trim().toLowerCase().replace(/\.+$/, '')
  } catch {
    return ''
  }
}

function isBlockedHomeIframeHost(
  targetHost: string,
  blockedHosts: readonly string[]
): boolean {
  const host = targetHost.trim().toLowerCase().replace(/\.+$/, '')
  if (!host) return true
  for (const rawBlocked of blockedHosts) {
    const blocked = rawBlocked.trim().toLowerCase().replace(/\.+$/, '')
    if (!blocked) continue
    if (host === blocked || host.endsWith(`.${blocked}`)) {
      return true
    }
    const labels = blocked.split('.')
    if (labels.length >= 3) {
      const parentDomain = labels.slice(1).join('.')
      if (host === parentDomain || host.endsWith(`.${parentDomain}`)) {
        return true
      }
    }
  }
  return false
}

function classifyCustomHomePageContent(
  raw: string,
  currentHostname: string,
  extraBlockedHosts: readonly string[] = []
): CustomHomePageTarget {
  const trimmed = raw.trim()
  if (!trimmed) {
    return { kind: 'default' }
  }

  const compactLower = trimmed
    .replaceAll(/[\s\p{Cc}\p{Cf}]+/gu, '')
    .toLowerCase()
  if (
    compactLower.startsWith('//') ||
    DANGEROUS_URI_PREFIXES.some((prefix) => compactLower.startsWith(prefix))
  ) {
    return { kind: 'default' }
  }

  if (
    !trimmed.startsWith('<') &&
    !/\s/.test(trimmed) &&
    SCHEME_LIKE_RE.test(trimmed)
  ) {
    try {
      const parsed = new URL(trimmed)
      const targetHost = parsed.hostname.trim().toLowerCase()
      const currentHost = currentHostname.trim().toLowerCase()
      if (
        parsed.protocol === 'https:' &&
        targetHost !== '' &&
        currentHost !== '' &&
        !isBlockedHomeIframeHost(targetHost, [
          currentHost,
          ...extraBlockedHosts,
        ])
      ) {
        return { kind: 'iframe', url: parsed.href }
      }
    } catch {
      // Malformed URI falls back to the default landing page.
    }
    return { kind: 'default' }
  }

  if (HTML_TAG_RE.test(trimmed)) {
    return { kind: 'html', content: trimmed }
  }

  return { kind: 'markdown', content: trimmed }
}

/**
 * The landing page blocks from the hero down, built only from props. The
 * build-time prerender (task 9.3) renders this same component without data,
 * so nothing here may touch window, document or localStorage, and links are
 * plain anchors.
 */
export function LandingSections(props: {
  signedIn: boolean
  baseUrl: string
  data: LandingData
  docsHref?: string
  docsExternal?: boolean
}) {
  // Before the site address loads (or when it cannot), show the same
  // placeholder the build-time render uses instead of a bare "/v1".
  const baseUrl = props.baseUrl.trim() || '<BASE_URL>'
  return (
    <>
      <Hero
        signedIn={props.signedIn}
        docsHref={props.docsHref}
        docsExternal={props.docsExternal}
      />
      <ModelWall />
      <FeatureCards baseUrl={baseUrl} />
      <BillingSection />
      <CapabilityBento />
      <FaqSection />
      <AffiliateBanner
        open={props.data.affiliate.open}
        rate={props.data.affiliate.rate}
        freezeDays={props.data.affiliate.freezeDays}
      />
      <QuickStart
        signedIn={props.signedIn}
        baseUrl={baseUrl}
        docsHref={props.docsHref}
        docsExternal={props.docsExternal}
      />
    </>
  )
}

/**
 * Default home page (adty task 8.3); the public layout adds header and
 * footer.
 */
export function AdtyLanding() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const { status } = useStatus()
  const baseUrl = useApiBaseUrl()
  const docsLink = useDocsLink()
  const data = useLandingData()
  const isClient = typeof window !== 'undefined'
  const homeContentQuery = useQuery({
    queryKey: ['home-page-content'],
    queryFn: fetchHomePageContent,
    enabled: isClient,
    staleTime: 60_000,
    meta: { errorToast: false },
  })

  const currentHostname = isClient ? window.location.hostname : ''
  const extraBlockedHosts = [
    extractNormalizedHost(baseUrl),
    extractNormalizedHost(
      typeof status?.server_address === 'string' ? status.server_address : ''
    ),
  ].filter(Boolean)
  const resolvedHome = isClient
    ? classifyCustomHomePageContent(
        homeContentQuery.data ?? '',
        currentHostname,
        extraBlockedHosts
      )
    : { kind: 'default' as const }

  if (resolvedHome.kind === 'iframe') {
    return (
      <main className='flex flex-1 flex-col pt-16'>
        <div className='border-border bg-muted/30 flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 text-xs'>
          <span className='text-muted-foreground'>
            {t(
              'If the embedded page does not load, open it directly in a new tab.'
            )}
          </span>
          <a
            href={resolvedHome.url}
            target='_blank'
            rel='noopener noreferrer'
            className={cn(
              buttonVariants({ variant: 'outline', size: 'sm' }),
              'h-7 gap-1.5 text-xs'
            )}
          >
            <ExternalLink className='size-3.5' aria-hidden='true' />
            {t('Open external page')}
          </a>
        </div>
        <iframe
          src={resolvedHome.url}
          title={t('Custom homepage')}
          sandbox='allow-scripts allow-forms allow-popups'
          referrerPolicy='no-referrer'
          className='min-h-[calc(100svh-8rem)] w-full flex-1 border-0'
        />
      </main>
    )
  }

  if (resolvedHome.kind === 'html') {
    const isSubsite = Boolean(
      subsiteDocument() || status?.adty_site || status?.data?.adty_site
    )
    return (
      <main className='w-full flex-1 pt-20 pb-16'>
        <RichContent
          mode='html'
          content={resolvedHome.content}
          htmlVariant={isSubsite ? 'subsite-isolated' : 'isolated'}
        />
      </main>
    )
  }

  if (resolvedHome.kind === 'markdown') {
    return (
      <main className='mx-auto w-full max-w-[1180px] flex-1 px-5 pt-[104px] pb-20 sm:px-10'>
        <RichContent mode='markdown' breaks content={resolvedHome.content} />
      </main>
    )
  }

  return (
    <LandingSections
      signedIn={!!user}
      baseUrl={baseUrl}
      data={data}
      docsHref={docsLink.href}
      docsExternal={docsLink.external}
    />
  )
}
