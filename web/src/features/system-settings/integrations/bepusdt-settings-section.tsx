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
import { Save } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { CHAIN_NAMES } from '@/features/wallet/adty/lib/methods'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { useBatchUpdateOptions } from '../hooks/use-update-option'

// Ported from the previous fork (adty task 4.3): keys moved to adty_bepusdt.*,
// chains are the payment method IDs that BEpusdt also uses as trade_type.
const BEPUSDT_CHAINS = Object.entries(CHAIN_NAMES).map(([id, label]) => ({
  id,
  label,
}))

const MIN_USDT_ORDER_MINUTES = 3
const MAX_USDT_ORDER_MINUTES = 60

export type BEpusdtSettingsDefaults = {
  enabled: boolean
  baseUrl: string
  tradeTypes: string
  orderMinutes: number
  secretConfigured?: boolean
}

type BEpusdtSettingsSectionProps = {
  defaultValues: BEpusdtSettingsDefaults
  inlineActions?: boolean
}

function parseTradeTypes(raw: string): string[] {
  try {
    const parsed: unknown = JSON.parse(raw)
    return Array.isArray(parsed)
      ? parsed.filter((v): v is string => typeof v === 'string')
      : []
  } catch {
    return []
  }
}

const INVALID_GATEWAY_URL =
  'BEpusdt gateway URL must be a valid https:// URL without credentials, query, or fragment'
const PRIVATE_GATEWAY_URL =
  'BEpusdt gateway URL cannot target a local, private, or metadata network address'

function isPrivateGatewayIPv4(octets: number[]): boolean {
  const [first, second, third] = octets
  return (
    first === 0 ||
    first === 10 ||
    first === 127 ||
    (first === 100 && second >= 64 && second <= 127) ||
    (first === 169 && second === 254) ||
    (first === 172 && second >= 16 && second <= 31) ||
    (first === 192 &&
      ((second === 0 && (third === 0 || third === 2)) || second === 168)) ||
    (first === 198 &&
      (second === 18 || second === 19 || (second === 51 && third === 100))) ||
    (first === 203 && second === 0 && third === 113) ||
    first >= 224
  )
}

function isPrivateGatewayIPv6(host: string): boolean {
  // URL.hostname has already validated and canonicalized this address.
  const [head, tail] = host.slice(1, -1).split('::')
  const leading = head
    ? head.split(':').map((part) => Number.parseInt(part, 16))
    : []
  const trailing = tail
    ? tail.split(':').map((part) => Number.parseInt(part, 16))
    : []
  const groups = [
    ...leading,
    ...Array<number>(8 - leading.length - trailing.length).fill(0),
    ...trailing,
  ]
  const [first, second, third, fourth, fifth, sixth, seventh, eighth] = groups
  const zeroPrefix = groups.slice(0, 5).every((group) => group === 0)
  if (zeroPrefix && sixth === 0xffff) {
    return isPrivateGatewayIPv4([
      seventh >> 8,
      seventh & 0xff,
      eighth >> 8,
      eighth & 0xff,
    ])
  }
  return (
    (zeroPrefix && sixth === 0) ||
    (groups.slice(0, 4).every((group) => group === 0) &&
      fifth === 0xffff &&
      sixth === 0) ||
    (first === 0x64 &&
      second === 0xff9b &&
      (third === 1 ||
        (third === 0 && fourth === 0 && fifth === 0 && sixth === 0))) ||
    (first === 0x100 && second === 0 && third === 0 && fourth === 0) ||
    (first === 0x2001 && (second < 0x200 || second === 0xdb8)) ||
    first === 0x2002 ||
    (first >= 0xfc00 && (first <= 0xfdff || first >= 0xfe80))
  )
}

function validateBEpusdtBaseUrl(value: string) {
  // Check raw delimiters before URL normalizes empty query/fragment or userinfo.
  const authority = /^https:\/\/([^/?#]+)/i.exec(value)?.[1]
  if (!authority || /[ \t\r\n?#]/.test(value) || /[@\\]/.test(authority)) {
    return INVALID_GATEWAY_URL
  }
  let parsed: URL
  try {
    parsed = new URL(value)
  } catch {
    return INVALID_GATEWAY_URL
  }
  if (!parsed.hostname || parsed.port === '0') {
    return INVALID_GATEWAY_URL
  }

  const host = parsed.hostname.replace(/\.+$/, '')
  if (
    !host ||
    host === 'localhost' ||
    host.endsWith('.localhost') ||
    host === 'metadata.google.internal' ||
    host.endsWith('.metadata.google.internal') ||
    host === 'metadata.goog' ||
    host === 'instance-data'
  ) {
    return PRIVATE_GATEWAY_URL
  }
  if (host.startsWith('[')) {
    return isPrivateGatewayIPv6(host) ? PRIVATE_GATEWAY_URL : undefined
  }
  if (/^\d+(?:\.\d+){3}$/.test(host)) {
    const rawHost = authority.split(':', 1)[0]
    if (rawHost !== host || isPrivateGatewayIPv4(host.split('.').map(Number))) {
      return PRIVATE_GATEWAY_URL
    }
  }
  return undefined
}

export function BEpusdtSettingsSection(props: BEpusdtSettingsSectionProps) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const savedRef = useRef(props.defaultValues)
  const initialChains = useMemo(
    () => parseTradeTypes(props.defaultValues.tradeTypes),
    [props.defaultValues.tradeTypes]
  )
  const [enabled, setEnabled] = useState(props.defaultValues.enabled)
  const [baseUrl, setBaseUrl] = useState(props.defaultValues.baseUrl)
  const [secret, setSecret] = useState('')
  const [secretConfigured, setSecretConfigured] = useState(
    Boolean(props.defaultValues.secretConfigured)
  )
  const [chains, setChains] = useState<string[]>(initialChains)
  const [minutes, setMinutes] = useState(
    String(props.defaultValues.orderMinutes)
  )
  const [validationSubmitted, setValidationSubmitted] = useState(false)

  // Reset drafts when the server-provided saved values change.
  const savedEnabled = props.defaultValues.enabled
  const savedBaseUrl = props.defaultValues.baseUrl
  const savedTradeTypes = props.defaultValues.tradeTypes
  const savedMinutes = props.defaultValues.orderMinutes
  const savedSecretConfigured = Boolean(props.defaultValues.secretConfigured)
  useEffect(() => {
    const prev = savedRef.current
    savedRef.current = {
      enabled: savedEnabled,
      baseUrl: savedBaseUrl,
      tradeTypes: savedTradeTypes,
      orderMinutes: savedMinutes,
      secretConfigured: savedSecretConfigured,
    }
    if (savedEnabled !== prev.enabled) {
      setEnabled((current) =>
        current === prev.enabled ? savedEnabled : current
      )
    }
    if (savedBaseUrl !== prev.baseUrl) {
      setBaseUrl((current) =>
        current === prev.baseUrl ? savedBaseUrl : current
      )
    }
    if (savedTradeTypes !== prev.tradeTypes) {
      const prevSerialized = JSON.stringify(parseTradeTypes(prev.tradeTypes))
      setChains((current) =>
        JSON.stringify(current) === prevSerialized ? initialChains : current
      )
    }
    if (savedMinutes !== prev.orderMinutes) {
      setMinutes((current) =>
        current === String(prev.orderMinutes) ? String(savedMinutes) : current
      )
    }
    if (savedSecretConfigured !== Boolean(prev.secretConfigured)) {
      setSecretConfigured(savedSecretConfigured)
    }
  }, [
    savedEnabled,
    savedBaseUrl,
    savedTradeTypes,
    savedMinutes,
    savedSecretConfigured,
    initialChains,
  ])

  const trimmedMinutes = minutes.trim()
  const minutesValue = /^\d+$/.test(trimmedMinutes)
    ? Number(trimmedMinutes)
    : Number.NaN
  const trimmedBaseUrl = baseUrl.trim()
  const invalidBaseUrl = trimmedBaseUrl
    ? validateBEpusdtBaseUrl(trimmedBaseUrl)
    : undefined
  let baseUrlError = ''
  if (invalidBaseUrl) {
    baseUrlError = t(invalidBaseUrl)
  } else if (enabled && !trimmedBaseUrl) {
    baseUrlError = t(
      'Enter a valid https:// gateway address before enabling USDT payments'
    )
  }
  const secretError =
    enabled && secret.trim() === '' && !secretConfigured
      ? t('Enter an API token before enabling USDT payments')
      : ''
  const chainError =
    enabled && chains.length === 0 ? t('Choose at least one chain') : ''
  const minutesError =
    !Number.isSafeInteger(minutesValue) ||
    minutesValue < MIN_USDT_ORDER_MINUTES ||
    minutesValue > MAX_USDT_ORDER_MINUTES
      ? t('Enter a whole number between 3 and 60 minutes')
      : ''

  const save = async () => {
    setValidationSubmitted(true)
    const firstError = baseUrlError || secretError || chainError || minutesError
    if (firstError) {
      toast.error(firstError)
      return
    }
    const saved = savedRef.current
    const savedChains = parseTradeTypes(saved.tradeTypes)
    const updates: Array<{ key: string; value: string | boolean | number }> = []
    if (enabled !== saved.enabled) {
      updates.push({ key: 'adty_bepusdt.enabled', value: enabled })
    }
    if (trimmedBaseUrl !== saved.baseUrl) {
      updates.push({ key: 'adty_bepusdt.base_url', value: trimmedBaseUrl })
    }
    // The secret is write-only: an empty field keeps the stored one.
    if (secret.trim() !== '') {
      updates.push({ key: 'adty_bepusdt.secret', value: secret.trim() })
    }
    const serializedChains = JSON.stringify(chains)
    if (serializedChains !== JSON.stringify(savedChains)) {
      updates.push({ key: 'adty_bepusdt.trade_types', value: serializedChains })
    }
    if (minutesValue !== saved.orderMinutes) {
      updates.push({
        key: 'adty_topup_setting.usdt_order_minutes',
        value: minutesValue,
      })
    }
    updates.sort((a, b) => {
      const order = (key: string) => {
        if (key !== 'adty_bepusdt.enabled') return 1
        return enabled ? 2 : 0
      }
      return order(a.key) - order(b.key)
    })

    const { succeeded } = await updateBatch(updates, {
      notifyNoChanges: true,
      onItemSaved: (update) => {
        if (update.key === 'adty_bepusdt.secret') {
          setSecret('')
          setSecretConfigured(true)
          savedRef.current = {
            ...savedRef.current,
            secretConfigured: true,
          }
        } else if (update.key === 'adty_bepusdt.enabled') {
          savedRef.current = {
            ...savedRef.current,
            enabled: update.value as boolean,
          }
        } else if (update.key === 'adty_bepusdt.base_url') {
          savedRef.current = {
            ...savedRef.current,
            baseUrl: update.value as string,
          }
        } else if (update.key === 'adty_bepusdt.trade_types') {
          savedRef.current = {
            ...savedRef.current,
            tradeTypes: update.value as string,
          }
        } else if (update.key === 'adty_topup_setting.usdt_order_minutes') {
          savedRef.current = {
            ...savedRef.current,
            orderMinutes: update.value as number,
          }
        }
      },
    })
    if (succeeded) {
      setSecret('')
    }
  }

  return (
    <SettingsSection title={t('USDT (BEpusdt)')}>
      {!props.inlineActions && (
        <SettingsPageFormActions onSave={save} isSaving={isPending} />
      )}
      <div className='flex max-w-2xl flex-col gap-5'>
        <Alert>
          <AlertDescription>
            {t(
              'In BEpusdt set the amount match mode to has_prefix, ensure the USDT/USD rate is available (fixed 1:1 USD billing), set the order timeout to the same minutes as here, configure required confirmations, and allow callbacks to this site.'
            )}
          </AlertDescription>
        </Alert>
        <SettingsSwitchField
          controlId='bepusdt-enabled'
          checked={enabled}
          onCheckedChange={setEnabled}
          label={t('Enable USDT payments')}
          className='py-1'
        />
        <div className='max-w-xl space-y-2'>
          <Label htmlFor='bepusdt-base-url'>{t('Gateway address')}</Label>
          <Input
            id='bepusdt-base-url'
            value={baseUrl}
            placeholder='https://pay.example.com'
            aria-invalid={Boolean(validationSubmitted && baseUrlError)}
            onChange={(event) => setBaseUrl(event.target.value)}
          />
          {validationSubmitted && baseUrlError && (
            <p className='text-destructive text-xs' role='alert'>
              {baseUrlError}
            </p>
          )}
        </div>
        <div className='max-w-xl space-y-2'>
          <div className='flex items-center gap-2'>
            <Label htmlFor='bepusdt-secret'>{t('API token')}</Label>
            <StatusBadge
              label={secretConfigured ? t('Configured') : t('Not configured')}
              variant={secretConfigured ? 'success' : 'neutral'}
              copyable={false}
            />
          </div>
          <Input
            id='bepusdt-secret'
            type='password'
            autoComplete='new-password'
            value={secret}
            aria-invalid={Boolean(validationSubmitted && secretError)}
            placeholder={
              secretConfigured
                ? t('Leave empty to keep the current token')
                : t('Enter your BEpusdt API token')
            }
            onChange={(event) => setSecret(event.target.value)}
          />
          {validationSubmitted && secretError && (
            <p className='text-destructive text-xs' role='alert'>
              {secretError}
            </p>
          )}
        </div>
        <fieldset className='space-y-2'>
          <legend className='text-sm font-medium'>{t('Enabled chains')}</legend>
          <div className='flex flex-wrap gap-4'>
            {BEPUSDT_CHAINS.map((chain) => (
              <label key={chain.id} className='flex items-center gap-2 text-sm'>
                <Checkbox
                  checked={chains.includes(chain.id)}
                  onCheckedChange={(checked) =>
                    setChains((prev) =>
                      checked === true
                        ? [...prev, chain.id]
                        : prev.filter((id) => id !== chain.id)
                    )
                  }
                />
                {chain.label}
              </label>
            ))}
          </div>
          {chainError && (
            <p className='text-destructive text-xs' role='alert'>
              {chainError}
            </p>
          )}
        </fieldset>
        <div className='space-y-2'>
          <Label htmlFor='bepusdt-minutes'>
            {t('Order validity (minutes)')}
          </Label>
          <Input
            id='bepusdt-minutes'
            type='number'
            min={MIN_USDT_ORDER_MINUTES}
            max={MAX_USDT_ORDER_MINUTES}
            step={1}
            className='w-32'
            value={minutes}
            onChange={(event) => setMinutes(event.target.value)}
            aria-invalid={Boolean(minutesError)}
          />
          {minutesError && (
            <p className='text-destructive text-xs' role='alert'>
              {minutesError}
            </p>
          )}
        </div>
      </div>
      {props.inlineActions && (
        <div className='mt-5 flex justify-start'>
          <Button
            variant='brand'
            type='button'
            size='sm'
            onClick={save}
            disabled={isPending}
          >
            <Save data-icon='inline-start' />
            <span>{t('Save Changes')}</span>
          </Button>
        </div>
      )}
    </SettingsSection>
  )
}
