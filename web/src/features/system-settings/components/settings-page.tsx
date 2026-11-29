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
import { useParams } from '@tanstack/react-router'
import { Suspense, useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'

import { useSystemOptions, getOptionValue } from '../hooks/use-system-options'
import type { SystemOption } from '../types'
import { DraftNavigationProvider } from '@/components/settings/draft-navigation-provider'
import { SystemOptionVerificationProvider } from './option-verification-provider'
import { SettingsPageProvider } from './settings-page-context'
import { SettingsPageSkeleton } from './settings-page-skeleton'

type SettingsPageProps<
  TSettings extends Record<string, string | number | boolean | unknown[]>,
  TSectionId extends string,
  TExtraArgs extends unknown[] = [],
> = {
  routePath: string
  defaultSettings: TSettings
  defaultSection: TSectionId
  getSectionContent: (
    sectionId: TSectionId,
    settings: TSettings,
    ...extraArgs: TExtraArgs
  ) => ReactNode
  getSectionMeta: (sectionId: TSectionId) => {
    titleKey: string
  }
  extraArgs?: TExtraArgs
  loadingMessage?: string
  resolveSettings?: (
    settings: TSettings,
    raw: SystemOption[] | undefined
  ) => TSettings
}

type SettingsPageFrameProps = {
  title: ReactNode
  /** Plain-text version of `title`, used to avoid repeating it on cards. */
  pageTitle?: string
  fillViewport?: boolean
  children: ReactNode
}

function SettingsPageFrame(props: SettingsPageFrameProps) {
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  const [titleStatusContainer, setTitleStatusContainer] =
    useState<HTMLSpanElement | null>(null)

  return (
    <SystemOptionVerificationProvider>
      <SettingsPageProvider
        actionsContainer={actionsContainer}
        titleStatusContainer={titleStatusContainer}
        pageTitle={props.pageTitle}
      >
        <SectionPageLayout>
          <SectionPageLayout.Title>
            <span className='inline-flex max-w-full min-w-0 items-center gap-2 align-middle'>
              <span className='truncate'>{props.title}</span>
              <span
                ref={setTitleStatusContainer}
                className='inline-flex min-w-0 shrink-0 items-center'
              />
            </span>
          </SectionPageLayout.Title>
          <SectionPageLayout.Actions>
            <div
              ref={setActionsContainer}
              className='flex flex-wrap items-center justify-end gap-2'
            />
          </SectionPageLayout.Actions>
          <SectionPageLayout.Content>
            <div
              className={
                props.fillViewport
                  ? 'flex h-full min-h-0 w-full flex-col gap-4'
                  : 'flex min-h-full w-full flex-col gap-4 pb-6'
              }
            >
              <DraftNavigationProvider>
                {props.children}
              </DraftNavigationProvider>
            </div>
          </SectionPageLayout.Content>
        </SectionPageLayout>
      </SettingsPageProvider>
    </SystemOptionVerificationProvider>
  )
}

/**
 * Generic settings page component
 * Handles loading state, data fetching, and section rendering
 */
export function SettingsPage<
  TSettings extends Record<string, string | number | boolean | unknown[]>,
  TSectionId extends string,
  TExtraArgs extends unknown[] = [],
>({
  routePath: _routePath,
  defaultSettings,
  defaultSection,
  getSectionContent,
  getSectionMeta,
  extraArgs,
  loadingMessage = 'Loading settings...',
  resolveSettings,
}: SettingsPageProps<TSettings, TSectionId, TExtraArgs>) {
  const { t } = useTranslation()
  const { data, isLoading, isError, refetch } = useSystemOptions()
  const params = useParams({ strict: false }) as { section?: string }
  const activeSection = (params?.section ?? defaultSection) as TSectionId
  const sectionMeta = getSectionMeta(activeSection)
  const sectionTitle = t(sectionMeta.titleKey)

  const settings = useMemo(() => {
    const baseSettings = getOptionValue(
      data?.data,
      defaultSettings
    ) as TSettings
    return resolveSettings
      ? resolveSettings(baseSettings, data?.data)
      : baseSettings
  }, [data?.data, defaultSettings, resolveSettings])

  if (isLoading) {
    return (
      <SettingsPageFrame title={sectionTitle} pageTitle={sectionTitle}>
        <SettingsPageSkeleton label={t(loadingMessage)} />
      </SettingsPageFrame>
    )
  }

  if (isError && !data) {
    return (
      <SettingsPageFrame title={sectionTitle} pageTitle={sectionTitle}>
        <ErrorState
          title={t('Failed to load settings')}
          onRetry={() => void refetch()}
        />
      </SettingsPageFrame>
    )
  }

  const sectionContent = getSectionContent(
    activeSection,
    settings,
    ...((extraArgs ?? []) as TExtraArgs)
  )

  return (
    <SettingsPageFrame
      title={sectionTitle}
      pageTitle={sectionTitle}
      fillViewport={activeSection === 'model-pricing'}
    >
      <Suspense fallback={<SettingsPageSkeleton label={t(loadingMessage)} />}>
        {sectionContent}
      </Suspense>
    </SettingsPageFrame>
  )
}
