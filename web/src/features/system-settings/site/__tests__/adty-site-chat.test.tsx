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
// @vitest-environment jsdom
import '@testing-library/jest-dom/vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'

import { setAuthQueryData } from '@/hooks/use-auth-query'
import { adtySiteQueryKey } from '@/lib/adty-site'
import { api } from '@/lib/api'
import { SiteChat } from '@/lib/chat/site-chat'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { OptionVerificationContext } from '../../hooks/option-verification-context'
import {
  getOptionValue,
  useSystemOptions,
} from '../../hooks/use-system-options'
import type { SystemOptionsResponse } from '../../types'
import {
  ADTY_SITE_OPTION_DEFAULTS,
  toAdtySiteDefaults,
} from '../adty-site-defaults'
import { AdtySiteSection } from '../adty-site-section'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

function options(settings: Record<string, string>): SystemOptionsResponse {
  return {
    success: true,
    message: '',
    data: Object.entries(settings).map(([key, value]) => ({ key, value })),
  }
}

function SiteFromOptions() {
  const { data } = useSystemOptions()
  const values = toAdtySiteDefaults(
    getOptionValue(data?.data, ADTY_SITE_OPTION_DEFAULTS)
  )
  return <AdtySiteSection defaultValues={values} />
}

function renderSite(settings: Record<string, string>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  onTestFinished(() => client.clear())
  setAuthQueryData(client, ['system-options'], options(settings))
  client.setQueryData(adtySiteQueryKey, {
    chat_origin: 'https://chat.example.org',
  })
  const actions = document.body.appendChild(document.createElement('div'))
  const requestOptionVerification = vi
    .fn()
    .mockResolvedValue({ proof_token: 'test-proof' })
  render(
    <QueryClientProvider client={client}>
      <OptionVerificationContext.Provider value={{ requestOptionVerification }}>
        <SettingsPageProvider actionsContainer={actions}>
          <SiteFromOptions />
        </SettingsPageProvider>
      </OptionVerificationContext.Provider>
    </QueryClientProvider>
  )
  const save = screen.getByRole<HTMLButtonElement>('button', {
    name: 'Save Changes',
  })
  return { client, save, requestOptionVerification }
}

afterEach(() => {
  cleanup()
  document.body.replaceChildren()
  delete document.documentElement.dataset.adtySiteId
  vi.restoreAllMocks()
})

describe('main site live chat settings', () => {
  it('infers legacy Tawk IDs without a change and keeps drafts when switching by keyboard', async () => {
    const user = userEvent.setup()
    const { save } = renderSite({
      'adty_site_setting.tawk_property_id': 'old-prop',
      'adty_site_setting.tawk_widget_id': 'widget',
      'adty_site_setting.salesmartly_project': 'project_123_45_6',
    })
    const tawk = screen.getByRole('radio', { name: 'Tawk.to', checked: true })
    expect(save.disabled).toBe(true)
    tawk.focus()
    await user.keyboard('{ArrowRight}')
    expect(screen.queryByLabelText('Tawk.to property ID')).toBeNull()
    expect(screen.getByDisplayValue('project_123_45_6')).toBeTruthy()
    expect(save.disabled).toBe(false)
    await user.keyboard('{ArrowLeft}')
    expect(screen.getByDisplayValue('old-prop')).toBeTruthy()
    expect(save.disabled).toBe(true)
  })

  it('rejects missing or malformed IDs and keeps invalid hidden drafts editable', () => {
    const { save } = renderSite({
      'adty_site_setting.tawk_property_id': 'only-one',
      'adty_site_setting.tawk_widget_id': '',
    })
    expect(
      screen.getByRole('radio', { name: 'Off', checked: true })
    ).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: 'Tawk.to' }))
    const widget = screen.getByLabelText('Tawk.to widget ID')
    expect(widget.getAttribute('aria-invalid')).toBe('true')
    fireEvent.change(widget, { target: { value: 'bad/path' } })
    expect(save.disabled).toBe(true)
    fireEvent.change(widget, { target: { value: 'widget-ok' } })
    expect(save.disabled).toBe(false)
    fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
    const project = screen.getByLabelText('SaleSmartly project ID')
    expect(save.disabled).toBe(true)
    for (const value of ['project_1_2_3.js', `project_1_2_${'8'.repeat(85)}`]) {
      fireEvent.change(project, { target: { value } })
      expect(project.getAttribute('aria-invalid')).toBe('true')
      expect(save.disabled).toBe(true)
    }
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    expect(screen.queryByLabelText('SaleSmartly project ID')).toBeNull()
    expect(screen.getByRole('alert').textContent).toContain('SaleSmartly')
    expect(save.disabled).toBe(true)
    fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
    fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
      target: { value: `project_1_2_${'8'.repeat(84)}` },
    })
    expect(save.disabled).toBe(false)
  })

  it.each([
    ['SaleSmartly', 'SaleSmartly project ID', `project_1_2_${'8'.repeat(84)}`],
    ['Tawk.to', 'Tawk.to property ID', 'p'.repeat(64)],
    ['Tawk.to', 'Tawk.to widget ID', 'w'.repeat(64)],
  ])(
    'rejects rather than truncating an overlong paste into %s: %s',
    async (provider, label, valid) => {
      const user = userEvent.setup()
      const { save, requestOptionVerification } = renderSite({
        ...initial,
        'adty_site_setting.chat_provider': 'off',
      })
      await user.click(screen.getByRole('radio', { name: provider }))
      const input = screen.getByLabelText(label)
      await user.clear(input)
      await user.paste(`${valid}1`)
      expect(input).toHaveValue(`${valid}1`)
      expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(screen.getByRole('alert')).toHaveTextContent(
        `up to ${valid.length} characters`
      )
      expect(save).toBeDisabled()
      await user.click(save)
      expect(requestOptionVerification).not.toHaveBeenCalled()
      await user.click(input)
      await user.keyboard('{End}{Backspace}')
      expect(input).toHaveValue(valid)
      expect(save).toBeEnabled()
    }
  )

  it('can turn off chat without revalidating or rewriting legacy text settings', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, version: 'v2' },
    })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: {} },
    })
    const { save, requestOptionVerification } = renderSite({
      ...initial,
      'adty_site_setting.telegram_url': 't.me/legacy',
      'adty_site_setting.voucher_purchase_url': 'shop.example.test',
      'adty_site_setting.support_hours': ' 09:00-17:00 ',
    })
    expect(save).toBeDisabled()
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledOnce())
    expect(requestOptionVerification).toHaveBeenCalledExactlyOnceWith(
      'adty_site_setting.chat'
    )
    expect(put.mock.calls[0][1]).toMatchObject({
      key: 'adty_site_setting.chat',
      value: expect.stringContaining('"chat_provider":"off"'),
    })
  })

  it('still validates a newly edited site link', () => {
    const { save, requestOptionVerification } = renderSite(initial)
    fireEvent.change(screen.getByLabelText('Telegram link'), {
      target: { value: 't.me/new' },
    })
    fireEvent.click(save)
    expect(screen.getByLabelText('Telegram link')).toHaveAttribute(
      'aria-invalid',
      'true'
    )
    expect(requestOptionVerification).not.toHaveBeenCalled()
  })

  it('removes the Tawk link after a confirmed shutdown even when the public refresh fails', async () => {
    const { client, save } = renderSite(initial)
    const site = {
      site_id: 0,
      support_hours: '9-5',
      chat_origin: 'https://chat.example.org',
      chat_provider: 'tawk',
      tawk_property_id: 'old-property',
      tawk_widget_id: 'old-widget',
      salesmartly_project: 'project_1_2_3',
    }
    client.setQueryData(adtySiteQueryKey, site)
    const get = vi
      .spyOn(api, 'get')
      .mockReturnValueOnce(new Promise(() => {}))
      .mockRejectedValue({ response: { status: 503 } })
    vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, version: 'v2' },
    })
    render(
      <QueryClientProvider client={client}>
        <SiteChat pathname='/wallet'>{null}</SiteChat>
      </QueryClientProvider>
    )
    const link = screen.getByRole('link', { name: 'Support' })
    expect(link).toHaveAttribute(
      'href',
      'https://tawk.to/chat/old-property/old-widget'
    )
    act(() => {
      void client.invalidateQueries({ queryKey: adtySiteQueryKey })
    })
    const pending = get.mock.calls[0][1]?.signal
    expect(pending?.aborted).toBe(false)
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    fireEvent.click(save)
    await waitFor(() =>
      expect(client.getQueryState(adtySiteQueryKey)?.status).toBe('error')
    )
    expect(pending?.aborted).toBe(true)
    expect(client.getQueryData(adtySiteQueryKey)).toEqual({
      ...site,
      chat_provider: 'off',
    })
    await waitFor(() => expect(link).not.toBeInTheDocument())
    expect(screen.queryByRole('link', { name: 'Support' })).toBeNull()
  })

  it.each([
    ['closed host', null],
    ['subsite', { site_id: 7, chat_provider: 'tawk' }],
    ['legacy subsite', { chat_provider: 'tawk' }],
  ] as const)('does not publish main-site chat to a %s', async (host, site) => {
    if (host === 'legacy subsite') {
      document.documentElement.dataset.adtySiteId = '7'
    }
    const { client, save } = renderSite(initial)
    client.setQueryData(adtySiteQueryKey, site)
    vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, version: 'v2' },
    })
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    fireEvent.click(save)
    await waitFor(() =>
      expect(client.getQueryState(adtySiteQueryKey)?.isInvalidated).toBe(true)
    )
    expect(client.getQueryData(adtySiteQueryKey)).toEqual(site)
  })

  it('trims legacy Tawk IDs in the combined request, form and both caches', async () => {
    const { client, save } = renderSite({
      ...initial,
      'adty_site_setting.chat_provider': 'off',
      'adty_site_setting.tawk_property_id': ' old-property ',
      'adty_site_setting.tawk_widget_id': ' old-widget ',
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true, version: 'v2' } })
    fireEvent.click(screen.getByRole('radio', { name: 'Tawk.to' }))
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledOnce())
    const expected = {
      chat_provider: 'tawk',
      salesmartly_project: 'project_1_2_3',
      tawk_property_id: 'old-property',
      tawk_widget_id: 'old-widget',
    }
    expect(put.mock.calls[0][1]).toMatchObject({
      value: JSON.stringify(expected),
    })
    await waitFor(() =>
      expect(screen.getByLabelText('Tawk.to property ID')).toHaveValue(
        'old-property'
      )
    )
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('old-widget')
    expect(client.getQueryData(adtySiteQueryKey)).toMatchObject(expected)
    const cached = client.getQueriesData<SystemOptionsResponse>({
      queryKey: ['system-options'],
    })[0][1]
    expect(cached?.data).toEqual(
      expect.arrayContaining([
        { key: 'adty_site_setting.tawk_property_id', value: 'old-property' },
        { key: 'adty_site_setting.tawk_widget_id', value: 'old-widget' },
      ])
    )
  })

  it('saves one verified chat option with all four values and updates the flat read cache', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: { chat_origin: 'https://chat.example.org' },
      },
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValueOnce({ data: { success: true, version: 'v2' } })
      .mockResolvedValueOnce({ data: { success: true, version: 'v3' } })
    const { client, save, requestOptionVerification } = renderSite({
      SiteChatVersion: '0001-A',
      'adty_site_setting.chat_provider': 'off',
      'adty_site_setting.tawk_property_id': 'prop',
      'adty_site_setting.tawk_widget_id': 'widget',
    })
    expect(screen.queryByLabelText('Tawk.to property ID')).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
    fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
      target: { value: 'project_1_2_3' },
    })
    fireEvent.click(save)
    const chat = {
      chat_provider: 'salesmartly',
      salesmartly_project: 'project_1_2_3',
      tawk_property_id: 'prop',
      tawk_widget_id: 'widget',
    }
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/option/',
        {
          key: 'adty_site_setting.chat',
          expected_version: '0001-A',
          value: JSON.stringify(chat),
        },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'test-proof' },
        })
      )
    )
    expect(requestOptionVerification).toHaveBeenCalledWith(
      'adty_site_setting.chat'
    )
    await waitFor(() =>
      expect(
        screen.getByRole<HTMLButtonElement>('button', { name: 'Save Changes' })
          .disabled
      ).toBe(true)
    )
    const cached = client.getQueriesData<SystemOptionsResponse>({
      queryKey: ['system-options'],
    })[0][1]
    expect(cached?.data).toHaveLength(5)
    expect(cached?.data).toEqual(
      expect.arrayContaining([
        { key: 'SiteChatVersion', value: 'v2' },
        { key: 'adty_site_setting.chat_provider', value: 'salesmartly' },
        {
          key: 'adty_site_setting.salesmartly_project',
          value: 'project_1_2_3',
        },
      ])
    )
    expect(get).toHaveBeenCalledWith('/api/adty/site', expect.anything())

    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(put.mock.calls[1][1]).toEqual({
      key: 'adty_site_setting.chat',
      expected_version: 'v2',
      value: JSON.stringify({ ...chat, chat_provider: 'off' }),
    })
  })
})

const initial = {
  SiteChatVersion: 'v1',
  'adty_site_setting.chat_provider': 'tawk',
  'adty_site_setting.tawk_property_id': 'old-property',
  'adty_site_setting.tawk_widget_id': 'old-widget',
  'adty_site_setting.salesmartly_project': 'project_1_2_3',
}
const latest = {
  ...initial,
  SiteChatVersion: 'v2',
  'adty_site_setting.tawk_property_id': 'new-property',
  'adty_site_setting.tawk_widget_id': 'new-widget',
  'adty_site_setting.salesmartly_project': 'project_3_2_1',
}

function editWidget() {
  fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
    target: { value: 'my-widget' },
  })
}

describe('live chat version conflicts', () => {
  it('freezes the full draft on background refresh and adopts server chat without discarding other edits', async () => {
    const { client, save } = renderSite(initial)
    editWidget()
    fireEvent.change(screen.getByLabelText('Support hours'), {
      target: { value: '09:00-17:00' },
    })
    setAuthQueryData(client, ['system-options'], options(latest))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('project_3_2_1')
    expect(screen.getByLabelText('Tawk.to property ID')).toHaveValue(
      'old-property'
    )
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('my-widget')
    expect(save).toBeDisabled()
    fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
    expect(screen.getByLabelText('SaleSmartly project ID')).toHaveValue(
      'project_1_2_3'
    )
    fireEvent.click(screen.getByRole('button', { name: 'Use server values' }))
    expect(screen.getByLabelText('Tawk.to property ID')).toHaveValue(
      'new-property'
    )
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('new-widget')
    expect(screen.getByLabelText('Support hours')).toHaveValue('09:00-17:00')
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0][1]).toEqual({
      key: 'adty_site_setting.support_hours',
      value: '09:00-17:00',
    })
  })

  it('requires confirmation when a refresh only changes the version', async () => {
    const { client, save, requestOptionVerification } = renderSite(initial)
    editWidget()
    setAuthQueryData(
      client,
      ['system-options'],
      options({
        ...initial,
        SiteChatVersion: 'v2',
      })
    )
    const keep = await screen.findByRole('button', { name: 'Keep my changes' })
    expect(save).toBeDisabled()
    keep.focus()
    await userEvent.setup().keyboard('{Enter}')
    expect(requestOptionVerification).not.toHaveBeenCalled()
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('my-widget')
    expect(save).toBeEnabled()
  })

  it('refreshes on 409 and only rebases local changes after confirmation and a separate save', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: options(latest) })
    const put = vi
      .spyOn(api, 'put')
      .mockRejectedValueOnce({
        response: {
          status: 409,
          data: {
            success: false,
            message_key:
              'Live chat settings changed. Review the latest settings and try again.',
          },
        },
      })
      .mockResolvedValueOnce({ data: { success: true, version: 'v3' } })
    const { save, requestOptionVerification } = renderSite(initial)
    editWidget()
    fireEvent.click(save)
    const keep = await screen.findByRole('button', { name: 'Keep my changes' })
    expect(get).toHaveBeenCalledWith('/api/option/', expect.anything())
    expect(put.mock.calls[0][1]).toMatchObject({ expected_version: 'v1' })
    expect(screen.getByLabelText('Tawk.to property ID')).toHaveValue(
      'old-property'
    )
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('my-widget')
    expect(save).toBeDisabled()
    fireEvent.click(keep)
    expect(put).toHaveBeenCalledTimes(1)
    expect(save).toBeEnabled()
    expect(screen.getByLabelText('Tawk.to property ID')).toHaveValue(
      'new-property'
    )
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(requestOptionVerification).toHaveBeenCalledTimes(2)
    expect(put.mock.calls[1][1]).toEqual({
      key: 'adty_site_setting.chat',
      expected_version: 'v2',
      value: JSON.stringify({
        chat_provider: 'tawk',
        salesmartly_project: 'project_3_2_1',
        tawk_property_id: 'new-property',
        tawk_widget_id: 'my-widget',
      }),
    })
  })

  it('keeps save blocked after a failed conflict refresh and retries only the GET', async () => {
    const get = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('Offline'))
      .mockResolvedValueOnce({ data: options(latest) })
    const put = vi
      .spyOn(api, 'put')
      .mockRejectedValue({ response: { status: 409 } })
    const { save } = renderSite(initial)
    editWidget()
    fireEvent.click(save)
    const retry = await screen.findByRole('button', { name: 'Retry' })
    expect(save).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Keep my changes' })).toBeNull()
    fireEvent.click(retry)
    const useServer = await screen.findByRole('button', {
      name: 'Use server values',
    })
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('my-widget')
    fireEvent.click(useServer)
    expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue('new-widget')
    expect(get).toHaveBeenCalledTimes(2)
    expect(put).toHaveBeenCalledTimes(1)
    expect(save).toBeDisabled()
  })
})
