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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useState, useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { useApiBaseUrl } from '@/lib/adty-site'
import { useStatus } from '@/hooks/use-status'
import { getUserModels } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { subsiteDocument } from '@/lib/subsite-document'
import { useAuthStore } from '@/stores/auth-store'

const APP_CONFIGS = {
  claude: {
    label: 'Claude',
    defaultName: 'My Claude',
    modelFields: [
      { key: 'model', labelKey: 'Primary Model', required: true },
      { key: 'haikuModel', labelKey: 'Haiku Model', required: false },
      { key: 'sonnetModel', labelKey: 'Sonnet Model', required: false },
      { key: 'opusModel', labelKey: 'Opus Model', required: false },
    ],
  },
  codex: {
    label: 'Codex',
    defaultName: 'My Codex',
    modelFields: [{ key: 'model', labelKey: 'Primary Model', required: true }],
  },
  gemini: {
    label: 'Gemini',
    defaultName: 'My Gemini',
    modelFields: [{ key: 'model', labelKey: 'Primary Model', required: true }],
  },
} as const

type AppType = keyof typeof APP_CONFIGS

function normalizeBaseUrl(raw: unknown): string {
  return typeof raw === 'string' ? raw.trim().replace(/\/+$/, '') : ''
}

function buildCCSwitchURL(
  app: string,
  name: string,
  models: Record<string, string>,
  apiKey: string,
  serverAddress: string
): string {
  const normalized = normalizeBaseUrl(serverAddress)
  const endpoint = app === 'codex' ? `${normalized}/v1` : normalized
  const params = new URLSearchParams()
  params.set('resource', 'provider')
  params.set('app', app)
  params.set('name', name)
  params.set('endpoint', endpoint)
  params.set('apiKey', apiKey)
  for (const [k, v] of Object.entries(models)) {
    if (v) params.set(k, v)
  }
  params.set('homepage', normalized)
  params.set('enabled', 'true')
  return `ccswitch://v1/import?${params.toString()}`
}

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  tokenKey: string
  /** Base URL to import; defaults to the configured site API base URL. */
  endpoint?: string
}

export function CCSwitchDialog(props: Props) {
  const { t } = useTranslation()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const apiBaseUrl = useApiBaseUrl()
  const { status } = useStatus()
  const [app, setApp] = useState<AppType>('claude')
  const [name, setName] = useState<string>(APP_CONFIGS.claude.defaultName)
  const [models, setModels] = useState<Record<string, string>>({})

  const resolvedEndpoint = useMemo(() => {
    const statusRecord = status as Record<string, unknown> | null
    const dataRecord = status?.data as Record<string, unknown> | undefined
    const explicit = [
      props.endpoint,
      apiBaseUrl,
      statusRecord?.api_base_url,
      dataRecord?.api_base_url,
    ]
    for (const candidate of explicit) {
      const normalized = normalizeBaseUrl(candidate)
      if (normalized) return normalized
    }
    const tenant = subsiteDocument()
    if (tenant) return normalizeBaseUrl(tenant.api)
    return ''
  }, [props.endpoint, apiBaseUrl, status])

  const {
    data: modelsData,
    isError,
    refetch,
  } = useAuthQuery({
    queryKey: ['user-models-ccswitch', userId],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled: props.open && Boolean(userId),
    staleTime: 5 * 60 * 1000,
  })

  const modelOptions = useMemo(() => {
    const items = modelsData?.data ?? []
    return items.map((m) => ({ value: m, label: m }))
  }, [modelsData?.data])

  useEffect(() => {
    if (props.open) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setModels({})

      setApp('claude')

      setName(APP_CONFIGS.claude.defaultName)
    }
  }, [props.open])

  const currentConfig = APP_CONFIGS[app]

  const handleAppChange = (val: string) => {
    const appVal = val as AppType
    setApp(appVal)
    setName(APP_CONFIGS[appVal].defaultName)
    setModels({})
  }

  const handleSubmit = () => {
    if (!props.tokenKey || !props.tokenKey.trim()) {
      toast.error(t('API key is unavailable'))
      return
    }
    if (!models.model) {
      toast.warning(t('Please select a primary model'))
      return
    }
    if (!resolvedEndpoint) {
      toast.error(t('API base URL is not configured'))
      return
    }
    const trimmedKey = props.tokenKey.trim()
    const key = trimmedKey.startsWith('sk-') ? trimmedKey : `sk-${trimmedKey}`
    const url = buildCCSwitchURL(app, name, models, key, resolvedEndpoint)
    window.open(url, '_blank', 'noopener,noreferrer')
    props.onOpenChange(false)
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Import to CC Switch')}
      contentClassName='sm:max-w-md'
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button variant='outline' onClick={() => props.onOpenChange(false)}>
            {t('Cancel')}
          </Button>
          <Button onClick={handleSubmit}>{t('Open CC Switch')}</Button>
        </>
      }
    >
      <div className='space-y-4'>
        <div className='space-y-2'>
          <Label>{t('Application')}</Label>
          <RadioGroup
            value={app}
            onValueChange={handleAppChange}
            className='flex gap-4'
          >
            {(
              Object.entries(APP_CONFIGS) as [
                AppType,
                (typeof APP_CONFIGS)[AppType],
              ][]
            ).map(([key, cfg]) => (
              <div key={key} className='flex items-center gap-2'>
                <RadioGroupItem value={key} id={`app-${key}`} />
                <Label htmlFor={`app-${key}`} className='cursor-pointer'>
                  {cfg.label}
                </Label>
              </div>
            ))}
          </RadioGroup>
        </div>

        <div className='space-y-2'>
          <Label htmlFor='cc-switch-name'>{t('Name')}</Label>
          <Input
            id='cc-switch-name'
            value={name}
            onChange={(event) => setName(event.target.value)}
            placeholder={currentConfig.defaultName}
          />
        </div>

        {isError ? (
          <ErrorState className='min-h-40' onRetry={() => void refetch()} />
        ) : (
          currentConfig.modelFields.map((field) => (
            <div key={field.key} className='space-y-2'>
              <Label
                htmlFor={`cc-switch-${field.key}`}
                required={field.required}
              >
                {t(field.labelKey)}
              </Label>
              <Combobox
                id={`cc-switch-${field.key}`}
                aria-label={t(field.labelKey)}
                options={modelOptions}
                value={models[field.key] || ''}
                onValueChange={(v) =>
                  setModels((prev) => ({ ...prev, [field.key]: v ?? '' }))
                }
                placeholder={t('Select or enter model name')}
                emptyText={t('No models found')}
              />
            </div>
          ))
        )}
      </div>
    </Dialog>
  )
}
