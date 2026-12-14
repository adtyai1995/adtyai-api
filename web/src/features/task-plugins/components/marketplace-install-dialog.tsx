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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Download } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { PluginIcon } from '@/components/plugin-icon'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Spinner } from '@/components/ui/spinner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { MODEL_PRICING_ISSUES_QUERY_KEY } from '@/lib/pricing-issues'

import {
  activateTaskPlugin,
  getTaskPlugin,
  installMarketplacePlugin,
} from '../api'
import {
  findMarketplaceVersion,
  resolvePluginSourceUrl,
  type InstallState,
} from '../lib/marketplace'
import { toastPluginChange } from '../lib/plugin-change-toast'
import { fetchPluginIconDataUri } from '../lib/plugin-icon-file'
import {
  computeSourceSha256,
  fetchPluginSourceText,
  PluginSourceFetchError,
} from '../lib/plugin-url'
import { sha256Hex } from '../lib/sha256'
import type { MarketplacePlugin, MarketplaceSource } from '../types'
import { JavaScriptViewer } from './javascript-viewer'
import { MarketplaceCapabilities } from './marketplace-capabilities'
import { PluginChangelogPanel } from './plugin-changelog-panel'
import { PluginIntegrityCheck } from './plugin-integrity-check'
import { SourceDiff } from './source-diff'

export type MarketplaceInstallTarget = {
  source: MarketplaceSource
  plugin: MarketplacePlugin
  version: string
  installState: InstallState
}

type MarketplaceInstallDialogProps = {
  target: MarketplaceInstallTarget | null
  onOpenChange: (open: boolean) => void
}

export function MarketplaceInstallDialog(props: MarketplaceInstallDialogProps) {
  if (!props.target) return null
  return (
    <MarketplaceInstallContent
      key={`${props.target.source.index_url}-${props.target.plugin.key}-${props.target.version}`}
      target={props.target}
      onOpenChange={props.onOpenChange}
    />
  )
}

function MarketplaceInstallContent(
  props: MarketplaceInstallDialogProps & { target: MarketplaceInstallTarget }
) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const target = props.target
  const [selectedVersion, setSelectedVersion] = useState(target.version)
  const pluginKey = target.plugin.key
  const entry = findMarketplaceVersion(target.plugin, selectedVersion)
  const hasInstalledPlugin = target.installState.status !== 'not_installed'
  const [reviewTab, setReviewTab] = useState('details')

  const sourceQuery = useAuthQuery({
    queryKey: [
      'task-plugin-marketplace-source',
      target.source.index_url,
      pluginKey,
      selectedVersion,
      entry?.path,
      entry?.sha256,
    ],
    enabled: Boolean(entry),
    retry: false,
    meta: { errorToast: false },
    queryFn: async ({ signal }) => {
      if (!entry) throw new Error('missing marketplace entry')
      const url = resolvePluginSourceUrl(target.source.index_url, entry.path)
      if (!url) {
        throw new Error(
          t('This plugin path does not resolve within the source repository.')
        )
      }
      const text = await fetchPluginSourceText(url, globalThis.fetch, {
        signal,
      })
      // Computed client-side before install (fail-closed when a digest is
      // declared and WebCrypto is unavailable) and also verified server-side.
      const digest = await computeSourceSha256(text)
      // The logo is cosmetic: a missing or malformed icon file must never block
      // the install, so a failed fetch simply yields no icon.
      const iconUrl = target.plugin.iconFile
        ? resolvePluginSourceUrl(
            target.source.index_url,
            target.plugin.iconFile.path
          )
        : null
      const icon = iconUrl
        ? await fetchPluginIconDataUri(iconUrl, {
            sha256: target.plugin.iconFile?.sha256,
            signal,
          })
        : null
      return { url, text, digest, icon }
    },
  })

  // The installed source is the diff baseline for an upgrade.
  const installedQuery = useAuthQuery({
    queryKey: ['task-plugin', pluginKey],
    queryFn: () => getTaskPlugin(pluginKey),
    enabled: hasInstalledPlugin,
  })

  const digestMismatch = Boolean(
    entry?.sha256 &&
    sourceQuery.data?.digest &&
    sourceQuery.data.digest.toLowerCase() !== entry.sha256.toLowerCase()
  )
  const digestUnavailable = Boolean(
    entry?.sha256 && sourceQuery.data && sourceQuery.data.digest === null
  )

  const invalidatePluginQueries = () => {
    queryClient.invalidateQueries({ queryKey: ['task-plugins'] })
    queryClient.invalidateQueries({ queryKey: ['task-plugin', pluginKey] })
    queryClient.invalidateQueries({
      queryKey: ['task-plugin-versions', pluginKey],
    })
    queryClient.invalidateQueries({
      queryKey: MODEL_PRICING_ISSUES_QUERY_KEY,
    })
  }

  const installMutation = useMutation({
    mutationFn: async () => {
      if (digestUnavailable) {
        throw new Error(
          t(
            'HTTPS is required to verify the plugin SHA-256 checksum before installing.'
          )
        )
      }
      if (
        !entry ||
        !sourceQuery.data ||
        sourceQuery.isFetching ||
        sourceQuery.isError ||
        digestMismatch
      ) {
        throw new Error('source not fetched')
      }
      const sourceSha256 = await sha256Hex(sourceQuery.data.text)
      const createProof = await verification.requestVerification({
        scope: 'task_plugin.write',
        context: { action: 'create', source_sha256: sourceSha256 },
        title: t('Confirm it is you'),
        description: t(
          'Uploading a task plugin requires a fresh verification.'
        ),
      })
      if (!createProof?.proof_token) {
        return { status: 'cancelled' as const }
      }
      const detail = await installMarketplacePlugin(
        {
          source: sourceQuery.data.text,
          sourceSha256: entry.sha256,
          remark: `${target.source.name} v${selectedVersion}`,
          icon: sourceQuery.data.icon ?? undefined,
        },
        createProof.proof_token
      )
      if (!('meta' in detail) || detail.recovery_required) {
        return { status: 'installed' as const, detail }
      }
      if (detail.plugin && !detail.plugin.active) {
        const activateProof = await verification.requestVerification({
          scope: 'task_plugin.write',
          context: {
            action: 'activate',
            key: detail.meta.key,
            version: detail.meta.version,
          },
          title: t('Confirm it is you'),
          description: t(
            'Activating a task plugin version requires a fresh verification.'
          ),
        })
        if (!activateProof?.proof_token) {
          return { status: 'saved_inactive' as const, detail }
        }
        const notice = await activateTaskPlugin(
          detail.meta.key,
          detail.meta.version,
          activateProof.proof_token
        )
        return {
          status: 'installed' as const,
          detail: {
            ...detail,
            ...notice,
            pricing_issues: notice.pricing_issues ?? [],
          },
        }
      }
      return { status: 'installed' as const, detail }
    },
    onSuccess: (outcome) => {
      if (outcome.status === 'cancelled') return
      invalidatePluginQueries()
      if (outcome.status === 'saved_inactive') {
        toast.success(t('Plugin saved, activation required'))
        return
      }
      const detail = outcome.detail
      if (detail.recovery_required) {
        const message = t(
          'Plugin changes were saved, but runtime synchronization is pending. Refresh again shortly.'
        )
        if ('meta' in detail && detail.pricing_issues?.length) {
          toastPluginChange(message, detail.pricing_issues)
        } else {
          toast.warning(message)
        }
      } else if ('meta' in detail) {
        toastPluginChange(
          t('Installed {{name}} v{{version}}', {
            name: detail.meta.name,
            version: detail.meta.version,
          }),
          detail.pricing_issues
        )
      }
      props.onOpenChange(false)
    },
    onError: () => {
      invalidatePluginQueries()
    },
  })

  const fetchError = sourceQuery.error
  let fetchErrorMessage = ''
  if (fetchError instanceof PluginSourceFetchError) {
    fetchErrorMessage =
      fetchError.reason === 'too_large'
        ? t('Plugin source exceeds the 8 MiB limit.')
        : t(
            'Could not fetch the plugin source from this browser. The host may block cross-origin requests or be unreachable.'
          )
  } else if (fetchError) {
    fetchErrorMessage = fetchError.message
  }

  let confirmLabel = t('Install and enable')
  if (installMutation.isPending) confirmLabel = t('Installing...')

  const sourcePreview = sourceQuery.data ? (
    <JavaScriptViewer
      value={sourceQuery.data.text}
      className='bg-muted/30 h-[min(22rem,35vh)] min-w-0 overflow-hidden rounded-lg border text-xs'
    />
  ) : null

  const sourceStatus = (
    <>
      {sourceQuery.isFetching && (
        <div className='flex items-center gap-2 text-sm'>
          <Spinner />
          {t('Fetching plugin source...')}
        </div>
      )}
      {fetchErrorMessage && (
        <p role='alert' className='text-destructive text-sm'>
          {fetchErrorMessage}
        </p>
      )}
    </>
  )

  return (
    <>
      <Dialog
        open={!verification.isActive}
        initialFocus={false}
        onOpenChange={(nextOpen) => {
          if (installMutation.isPending || verification.isActive) return
          props.onOpenChange(nextOpen)
        }}
        contentClassName='sm:max-w-3xl'
        headerClassName='gap-1.5 pr-6'
        bodyClassName='space-y-3'
        descriptionClassName='pl-12 text-xs break-words'
        title={
          <span className='flex min-w-0 items-center gap-3'>
            <PluginIcon
              plugin={{
                ...target.plugin,
                iconSrc: sourceQuery.data?.icon ?? undefined,
              }}
              size={36}
            />
            <span className='min-w-0 text-lg font-semibold break-words'>
              {t('Install {{name}}', { name: target.plugin.name })}
            </span>
          </span>
        }
        description={t('{{key}} · from {{source}}', {
          key: pluginKey,
          source: target.source.name,
        })}
        footer={
          <>
            <Button
              variant='outline'
              disabled={installMutation.isPending || verification.isActive}
              onClick={() => props.onOpenChange(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              disabled={
                !entry ||
                !sourceQuery.data ||
                sourceQuery.isFetching ||
                sourceQuery.isError ||
                digestMismatch ||
                digestUnavailable ||
                installMutation.isPending
              }
              onClick={() => installMutation.mutate()}
            >
              <Download />
              {confirmLabel}
            </Button>
          </>
        }
      >
        <div className='space-y-2'>
          <Combobox
            aria-label={t('Select version')}
            value={selectedVersion}
            disabled={
              target.plugin.versions.length <= 1 || installMutation.isPending
            }
            options={target.plugin.versions.map((version) => {
              const labels = [version.version]
              if (version.version === target.plugin.latest) {
                labels.push(t('Latest version'))
              }
              if (
                target.installState.status !== 'not_installed' &&
                version.version === target.installState.installedVersion
              ) {
                labels.push(t('Active version'))
              }
              return { value: version.version, label: labels.join(' · ') }
            })}
            onValueChange={(version) => {
              if (
                !version ||
                version === selectedVersion ||
                installMutation.isPending
              ) {
                return
              }
              installMutation.reset()
              setSelectedVersion(version)
              if (
                target.installState.status !== 'not_installed' &&
                reviewTab !== 'changelog'
              ) {
                setReviewTab(
                  version === target.installState.installedVersion
                    ? 'details'
                    : 'diff'
                )
              }
            }}
          />
          {target.installState.status !== 'not_installed' && (
            <p className='text-muted-foreground text-xs'>
              {t('Current v{{from}} → install v{{to}}', {
                from: target.installState.installedVersion,
                to: selectedVersion,
              })}
            </p>
          )}
        </div>
        <Tabs
          value={reviewTab}
          onValueChange={setReviewTab}
          className='min-w-0 gap-3'
        >
          <div className='min-w-0 overflow-x-auto'>
            <TabsList
              className='w-full min-w-max'
              aria-label={t('Plugin details')}
            >
              <TabsTrigger value='details'>{t('Plugin details')}</TabsTrigger>
              {hasInstalledPlugin && (
                <TabsTrigger value='diff'>
                  {t('Version differences')}
                </TabsTrigger>
              )}
              <TabsTrigger value='source'>{t('Full source')}</TabsTrigger>
              <TabsTrigger value='changelog'>{t('Changelog')}</TabsTrigger>
            </TabsList>
          </div>
          {hasInstalledPlugin && (
            <TabsContent value='diff' className='min-w-0 space-y-2'>
              {sourceStatus}
              {installedQuery.isLoading && (
                <div className='flex items-center gap-2 text-sm'>
                  <Spinner />
                  {t('Loading installed source...')}
                </div>
              )}
              {installedQuery.error && (
                <p role='alert' className='text-destructive text-sm'>
                  {installedQuery.error.message}
                </p>
              )}
              {sourceQuery.data &&
                !sourceQuery.isError &&
                installedQuery.data &&
                !installedQuery.isError && (
                  <SourceDiff
                    before={installedQuery.data.source}
                    after={sourceQuery.data.text}
                    className='bg-muted/30 max-h-[min(22rem,35vh)]'
                  />
                )}
            </TabsContent>
          )}
          <TabsContent value='details' className='min-w-0 space-y-2'>
            {sourceStatus}
            <MarketplaceCapabilities
              plugin={target.plugin}
              version={entry}
              source={sourceQuery.data?.text}
              onRetry={() => {
                void sourceQuery.refetch()
              }}
            />
          </TabsContent>
          <TabsContent value='changelog' className='min-w-0 space-y-2'>
            {reviewTab === 'changelog' && (
              <PluginChangelogPanel
                indexUrl={target.source.index_url}
                plugin={target.plugin}
                version={selectedVersion}
              />
            )}
          </TabsContent>
          <TabsContent value='source' className='min-w-0 space-y-2'>
            {sourceStatus}
            {!sourceQuery.isError && sourcePreview}
          </TabsContent>
        </Tabs>

        <Alert className='bg-warning/5 border-amber-500/20 py-2 [&>svg]:text-amber-600 dark:[&>svg]:text-amber-400'>
          <AlertTriangle />
          <AlertDescription className='text-foreground/80 text-xs leading-relaxed'>
            {t(
              'Plugins can access channel credentials. Review the source and differences before installing.'
            )}
          </AlertDescription>
        </Alert>
        <PluginIntegrityCheck
          compact
          sourceAvailable={Boolean(sourceQuery.data)}
          expected={entry?.sha256}
          digest={sourceQuery.data?.digest}
          isLoading={sourceQuery.isFetching}
        />

        {target.installState.status === 'diverged' && (
          <Alert>
            <AlertTitle>
              {t('Installed version is not in this index')}
            </AlertTitle>
            <AlertDescription>
              {t(
                'v{{installed}} is installed but this source does not list it. Installing replaces it with v{{target}}.',
                {
                  installed: target.installState.installedVersion,
                  target: selectedVersion,
                }
              )}
            </AlertDescription>
          </Alert>
        )}

        {installMutation.error && (
          <div className='space-y-1'>
            <p className='text-destructive text-sm font-medium'>
              {t('Plugin installation failed')}
            </p>
            {/* Verbatim: preflight rejections name the conflicting plugin. */}
            <p className='text-destructive text-sm whitespace-pre-wrap'>
              {installMutation.error.message}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Marketplace installs never force past a conflict. Resolve it on the task plugins page, then install again.'
              )}
            </p>
          </div>
        )}
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
