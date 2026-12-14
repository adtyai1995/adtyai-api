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
import { AlertTriangle, CircleCheck, Power, Upload } from 'lucide-react'
import { useDeferredValue, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { CodeBlockEditor } from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { PluginIcon } from '@/components/plugin-icon'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { MODEL_PRICING_ISSUES_QUERY_KEY } from '@/lib/pricing-issues'

import { activateTaskPlugin, uploadTaskPlugin } from '../api'
import {
  encodePluginIconFile,
  PluginIconFileError,
} from '../lib/plugin-icon-file'
import {
  MAX_PLUGIN_SOURCE_BYTES,
  pluginSourceByteLength,
} from '../lib/plugin-url'
import { sha256Hex } from '../lib/sha256'
import type { TaskPluginDetail, TaskPluginPricingNotice } from '../types'
import { MarketplaceCapabilities } from './marketplace-capabilities'
import { PluginSourcePicker } from './plugin-source-picker'
import { PluginUrlImportField } from './plugin-url-import-field'
import { PricingIssueList } from './pricing-issue-list'

type UploadDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  initialKey?: string
}

export function UploadDialog(props: UploadDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [source, setSource] = useState('')
  const [fileName, setFileName] = useState('')
  const [remark, setRemark] = useState('')
  const [icon, setIcon] = useState('')
  const [iconFileName, setIconFileName] = useState('')
  const [iconError, setIconError] = useState('')
  const [result, setResult] = useState<TaskPluginDetail | null>(null)
  const [activated, setActivated] = useState(false)
  const [activatedNotice, setActivatedNotice] = useState<
    TaskPluginPricingNotice | undefined
  >(undefined)
  const [importUrl, setImportUrl] = useState('')
  const [importError, setImportError] = useState('')
  // The declaration preview re-parses the whole source; let typing go first.
  const deferredSource = useDeferredValue(source)
  const sourceBytes = pluginSourceByteLength(source)
  const sourceTooLarge = sourceBytes > MAX_PLUGIN_SOURCE_BYTES
  const primaryActionRef = useRef<HTMLButtonElement>(null)
  const mutation = useMutation({
    mutationFn: async () => {
      if (sourceTooLarge) {
        throw new Error(t('Plugin source exceeds the 8 MiB limit.'))
      }
      const sourceSha256 = await sha256Hex(source)
      const proof = await verification.requestVerification({
        scope: 'task_plugin.write',
        context: { action: 'create', source_sha256: sourceSha256 },
        title: t('Confirm it is you'),
        description: t(
          'Uploading a task plugin requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return uploadTaskPlugin(source, remark, icon, proof.proof_token)
    },
    onSuccess: (data) => {
      if (!data) return
      setActivated(false)
      setActivatedNotice(undefined)
      if ('meta' in data) {
        setResult(data)
        queryClient.invalidateQueries({
          queryKey: ['task-plugin', data.meta.key],
        })
        queryClient.invalidateQueries({
          queryKey: ['task-plugin-versions', data.meta.key],
        })
      }
      queryClient.invalidateQueries({ queryKey: ['task-plugins'] })
      queryClient.invalidateQueries({
        queryKey: MODEL_PRICING_ISSUES_QUERY_KEY,
      })
      if (data.recovery_required) {
        toast.warning(
          t(
            'Plugin changes were saved, but runtime synchronization is pending. Refresh again shortly.'
          )
        )
        return
      }
      toast.success(
        'meta' in data && data.plugin?.active === false
          ? t('Plugin saved, activation required')
          : t('Plugin uploaded successfully')
      )
    },
  })
  const activateMutation = useMutation({
    mutationFn: async (detail: TaskPluginDetail) => {
      const proof = await verification.requestVerification({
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
      if (!proof?.proof_token) return { cancelled: true as const }
      const notice = await activateTaskPlugin(
        detail.meta.key,
        detail.meta.version,
        proof.proof_token
      )
      return { cancelled: false as const, notice }
    },
    onSuccess: (outcome, detail) => {
      if (outcome.cancelled) return
      setActivated(true)
      setActivatedNotice(outcome.notice)
      queryClient.invalidateQueries({ queryKey: ['task-plugins'] })
      queryClient.invalidateQueries({
        queryKey: ['task-plugin', detail.meta.key],
      })
      queryClient.invalidateQueries({
        queryKey: ['task-plugin-versions', detail.meta.key],
      })
      queryClient.invalidateQueries({
        queryKey: MODEL_PRICING_ISSUES_QUERY_KEY,
      })
      if (outcome.notice?.recovery_required) {
        toast.warning(
          t(
            'Plugin changes were saved, but runtime synchronization is pending. Refresh again shortly.'
          )
        )
      } else {
        toast.success(t('Plugin version activated'))
      }
    },
  })

  useEffect(() => {
    if (result) primaryActionRef.current?.focus()
  }, [result, activated])

  const handleFile = async (file: File) => {
    if (file.size > MAX_PLUGIN_SOURCE_BYTES) {
      setImportError(t('Plugin source exceeds the 8 MiB limit.'))
      return
    }
    setImportError('')
    setFileName(file.name)
    setSource(await file.text())
    setResult(null)
    setActivated(false)
    setActivatedNotice(undefined)
  }

  const handleIconFile = async (file: File | undefined) => {
    if (!file) return
    try {
      setIcon(await encodePluginIconFile(file))
      setIconFileName(file.name)
      setIconError('')
    } catch (error) {
      setIcon('')
      setIconFileName('')
      if (
        error instanceof PluginIconFileError &&
        error.reason === 'too_large'
      ) {
        setIconError(t('Plugin icon exceeds the 512 KiB limit.'))
      } else {
        setIconError(t('Plugin icon must be an .svg or .png file.'))
      }
    }
    setResult(null)
    setActivated(false)
    setActivatedNotice(undefined)
  }

  const close = (open: boolean) => {
    if (
      !open &&
      (mutation.isPending ||
        activateMutation.isPending ||
        verification.isActive)
    ) {
      return
    }
    props.onOpenChange(open)
    if (!open) {
      setSource('')
      setFileName('')
      setRemark('')
      setIcon('')
      setIconFileName('')
      setIconError('')
      setResult(null)
      setActivated(false)
      setActivatedNotice(undefined)
      setImportUrl('')
      setImportError('')
      mutation.reset()
      activateMutation.reset()
    }
  }

  const needsActivation = result?.plugin?.active === false && !activated
  const runtimeSyncPending = activated
    ? activatedNotice?.recovery_required
    : result?.recovery_required
  let resultTitle = t('Plugin version activated')
  if (runtimeSyncPending) {
    resultTitle = t(
      'Plugin changes were saved, but runtime synchronization is pending. Refresh again shortly.'
    )
  } else if (needsActivation) {
    resultTitle = t('Plugin saved, activation required')
  }
  const pricingIssues = activated
    ? activatedNotice?.pricing_issues
    : result?.pricing_issues

  const dialogNode = result ? (
    <Dialog
      open={props.open && !verification.isActive}
      onOpenChange={close}
      showCloseButton={!activateMutation.isPending}
      bodyClassName='space-y-4'
      title={t('Plugin uploaded successfully')}
      description={`${result.meta.name} (${result.meta.key}) · v${result.meta.version}`}
      descriptionClassName='break-all'
      footer={
        <>
          <Button
            ref={needsActivation ? undefined : primaryActionRef}
            variant={needsActivation ? 'outline' : 'default'}
            disabled={activateMutation.isPending}
            onClick={() => close(false)}
          >
            {needsActivation ? t('Later') : t('Close')}
          </Button>
          {needsActivation && (
            <Button
              ref={primaryActionRef}
              disabled={activateMutation.isPending}
              onClick={() => activateMutation.mutate(result)}
            >
              {activateMutation.isPending ? (
                <Spinner aria-hidden='true' />
              ) : (
                <Power aria-hidden='true' />
              )}
              {activateMutation.isPending
                ? t('Activating...')
                : t('Activate now')}
            </Button>
          )}
        </>
      }
    >
      <Alert role='status'>
        {needsActivation || runtimeSyncPending ? (
          <AlertTriangle aria-hidden='true' />
        ) : (
          <CircleCheck aria-hidden='true' />
        )}
        <AlertTitle>{resultTitle}</AlertTitle>
        {needsActivation && (
          <AlertDescription>
            {t(
              'This version is saved but not active. Activate it to replace the current version, or activate it later from the Versions tab.'
            )}
          </AlertDescription>
        )}
      </Alert>
      {pricingIssues?.length ? (
        <div className='text-muted-foreground text-sm'>
          <PricingIssueList issues={pricingIssues} />
        </div>
      ) : null}
      {activateMutation.error && (
        <Alert variant='destructive'>
          <AlertTriangle aria-hidden='true' />
          <AlertTitle>{t('Plugin activation failed')}</AlertTitle>
          <AlertDescription className='break-words whitespace-pre-wrap'>
            {activateMutation.error.message}
          </AlertDescription>
        </Alert>
      )}
    </Dialog>
  ) : (
    <Dialog
      open={props.open && !verification.isActive}
      onOpenChange={close}
      showCloseButton={!mutation.isPending}
      contentClassName='sm:max-w-3xl'
      bodyClassName='space-y-4'
      title={
        props.initialKey
          ? t('Upload new plugin version')
          : t('Upload task plugin')
      }
      description={
        props.initialKey
          ? `${t('Plugin key')}: ${props.initialKey}`
          : t('Upload a JavaScript task platform plugin.')
      }
      footer={
        <>
          <Button
            variant='outline'
            disabled={mutation.isPending}
            onClick={() => close(false)}
          >
            {t('Close')}
          </Button>
          <Button
            disabled={!source.trim() || sourceTooLarge || mutation.isPending}
            onClick={() => mutation.mutate()}
          >
            {mutation.isPending ? (
              <Spinner aria-hidden='true' />
            ) : (
              <Upload aria-hidden='true' />
            )}
            {mutation.isPending ? t('Uploading...') : t('Upload')}
          </Button>
        </>
      }
    >
      <Alert variant='destructive'>
        <AlertTriangle />
        <AlertTitle>{t('Third-party plugin risk')}</AlertTitle>
        <AlertDescription>
          {t(
            'Uploading a plugin is an administrator-level trust decision. A plugin can access channel credentials and shape upstream requests. Review its source and diff before activation.'
          )}
        </AlertDescription>
      </Alert>

      <FieldGroup>
        <PluginSourcePicker fileName={fileName} onSelect={handleFile} />

        <PluginUrlImportField
          value={importUrl}
          onChange={setImportUrl}
          error={importError}
          onError={setImportError}
          onFetched={(text) => {
            setFileName('')
            setSource(text)
            setResult(null)
          }}
        />

        <CodeBlockEditor
          actions={
            <span className='text-muted-foreground font-mono text-[11px]'>
              {t('{{bytes}} bytes', { bytes: sourceBytes })}
            </span>
          }
          ariaLabel={t('Plugin source')}
          // The editor is mid-dialog; focusing it on open would scroll the
          // risk warning and the file picker out of view.
          autoFocus={false}
          className='my-0'
          language='javascript'
          onChange={(value) => {
            setSource(value)
            setResult(null)
          }}
          placeholder={t('Paste JavaScript source here...')}
          rows={14}
          title={t('Plugin source')}
          value={source}
        />
        {sourceTooLarge ? (
          <FieldError>{t('Plugin source exceeds the 8 MiB limit.')}</FieldError>
        ) : null}

        {deferredSource.trim() ? (
          <MarketplaceCapabilities source={deferredSource} />
        ) : null}

        <Field>
          <FieldLabel htmlFor='task-plugin-icon'>{t('Plugin icon')}</FieldLabel>
          <div className='flex items-center gap-3'>
            {icon ? (
              <PluginIcon plugin={{ key: 'upload', iconSrc: icon }} size={32} />
            ) : null}
            <Input
              id='task-plugin-icon'
              type='file'
              accept='.svg,.png,image/svg+xml,image/png'
              aria-invalid={iconError ? true : undefined}
              onChange={(event) => {
                void handleIconFile(event.target.files?.[0])
                event.target.value = ''
              }}
            />
            {icon ? (
              <Button
                type='button'
                variant='ghost'
                size='sm'
                onClick={() => {
                  setIcon('')
                  setIconFileName('')
                  setIconError('')
                }}
              >
                {t('Remove')}
              </Button>
            ) : null}
          </div>
          <FieldDescription>
            {iconFileName ||
              t(
                'Optional icon.svg or icon.png shipped next to plugin.js, up to 512 KiB. Stored separately from the source.'
              )}
          </FieldDescription>
          {iconError ? <FieldError>{iconError}</FieldError> : null}
        </Field>

        <Field>
          <FieldLabel htmlFor='task-plugin-remark'>{t('Remark')}</FieldLabel>
          <Input
            id='task-plugin-remark'
            value={remark}
            placeholder={t('Optional note describing this version')}
            onChange={(event) => setRemark(event.target.value)}
          />
        </Field>
      </FieldGroup>

      {mutation.error ? (
        <Alert variant='destructive'>
          <AlertTriangle />
          <AlertTitle>{t('The gateway rejected this plugin')}</AlertTitle>
          {/* Verbatim: preflight rejections name the conflicting plugin. */}
          <AlertDescription className='whitespace-pre-wrap'>
            {mutation.error.message}
          </AlertDescription>
        </Alert>
      ) : null}
    </Dialog>
  )

  return (
    <>
      {dialogNode}
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
