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
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'

import { getSite, siteAdminKeys } from '@/features/reseller/admin/api'
import { SiteBasicBrandForm } from '@/features/reseller/admin/components/site-basic-brand-form'
import { SiteSupplyDiscountCard } from '@/features/reseller/admin/components/site-detail-pricing-cards'
import type { AdminSite } from '@/features/reseller/admin/types'
import { getOwnerSite, siteOwnerKeys } from '@/features/reseller/owner/api'
import { OwnerVerificationContext } from '@/features/reseller/owner/components/owner-verification-context'
import { SiteBrandCard } from '@/features/reseller/owner/components/site-settings-brand-card'
import { SiteSettingsPanel } from '@/features/reseller/owner/components/site-settings-panel'
import type { OwnerSite } from '@/features/reseller/owner/types'
import { setAuthQueryData, useAuthQuery } from '@/hooks/use-auth-query'
import { adtySiteQueryKey } from '@/lib/adty-site'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { TawkChatLink } from '@/lib/tawk/tawk-widget'
import { useAuthStore } from '@/stores/auth-store'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'en' } }),
}))

const requestVerification = vi.hoisted(() =>
  vi.fn<() => Promise<{ proof_token: string } | null>>(async () => ({
    proof_token: 'test-proof',
  }))
)

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({ requestVerification }),
  SecureVerificationDialog: () => null,
}))

const owner: OwnerSite = {
  id: 7,
  status: 'active',
  subdomain: 'shop',
  root_domain: 'example.com',
  host: 'shop.example.com',
  base_url: 'https://shop.example.com',
  cost_factor: '1',
  custom_domain_enabled: false,
  sender_domain_enabled: false,
  bonus_methods: [],
  seo_index: true,
  close_execute_at: 0,
  prices: [],
  pricing_version: 1,
  domains: [],
  visibility: {},
  brand: {
    name: 'Shop',
    logo_url: '',
    notice: '',
    support_contact: '',
    tawk_property_id: 'property',
    tawk_widget_id: 'widget',
  },
}

function OwnerSettings() {
  const { data } = useAuthQuery({
    queryKey: siteOwnerKeys.site,
    queryFn: getOwnerSite,
    staleTime: Infinity,
  })
  return data && <SiteSettingsPanel site={data} />
}

function AdminSettings() {
  const { data } = useAuthQuery({
    queryKey: siteAdminKeys.site(7),
    queryFn: ({ signal }) => getSite(7, signal),
    staleTime: Infinity,
  })
  return (
    data && (
      <>
        <SiteBasicBrandForm site={data.site} />
        <SiteSupplyDiscountCard site={data.site} />
      </>
    )
  )
}

function pendingSave<T = OwnerSite>() {
  let finish!: (site: T) => void
  const pending = new Promise<T>((resolve) => {
    finish = resolve
  })
  return {
    finish,
    response: async () => ({ data: { success: true, data: await pending } }),
  }
}

function adminSite(
  status: AdminSite['status'] = 'active',
  role: number = ROLE.SUPER_ADMIN
) {
  useAuthStore.setState((state) => ({
    auth: {
      ...state.auth,
      user: {
        id: 1,
        username: 'operator',
        role,
        permissions: { admin_permissions: { adty_site: { adjust: true } } },
      } as never,
    },
  }))
  return {
    id: 7,
    status,
    owner_user_id: 21,
    owner_username: 'shop-owner',
    customers: 42,
    visibility: '{}',
    brand: JSON.stringify(owner.brand),
  } as AdminSite
}

function renderBrand(site: OwnerSite | AdminSite) {
  const client = new QueryClient()
  onTestFinished(() => client.clear())
  client.setQueryData(adtySiteQueryKey, {})
  const view = (data: OwnerSite | AdminSite) => (
    <QueryClientProvider client={client}>
      {'owner_user_id' in data ? (
        <SiteBasicBrandForm site={data} />
      ) : (
        <SiteBrandCard site={data} />
      )}
    </QueryClientProvider>
  )
  const { rerender } = render(view(site))
  return {
    client,
    refresh: (data: OwnerSite | AdminSite) => rerender(view(data)),
  }
}

describe('subsite live chat brand updates', () => {
  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    requestVerification.mockClear()
    useAuthStore.setState(useAuthStore.getInitialState(), true)
  })

  it.each(['home', 'legal', 'brand'] as const)(
    'keeps other confirmed settings when the %s response arrives last and refresh fails',
    async (last) => {
      const client = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      onTestFinished(() => client.clear())
      setAuthQueryData(client, siteOwnerKeys.site, owner)
      const get = vi
        .spyOn(api, 'get')
        .mockRejectedValue({ response: { status: 503 } })
      const saves = {
        home: pendingSave(),
        legal: pendingSave(),
        brand: pendingSave(),
        seo: pendingSave(),
      }
      const put = vi
        .spyOn(api, 'put')
        .mockImplementationOnce(saves.home.response)
        .mockImplementationOnce(saves.legal.response)
        .mockImplementationOnce(saves.brand.response)
        .mockImplementationOnce(saves.seo.response)
      render(
        <QueryClientProvider client={client}>
          <OwnerVerificationContext
            value={{ verifying: false, verify: async () => null }}
          >
            <OwnerSettings />
          </OwnerVerificationContext>
        </QueryClientProvider>
      )
      const home = screen.getByLabelText('Home page content')
      const agreement = screen.getAllByLabelText(/Markdown/)[0]
      const seo = screen.getByRole('switch', {
        name: 'Let search engines index my site',
      })
      fireEvent.change(home, { target: { value: 'New home' } })
      fireEvent.click(screen.getByRole('button', { name: 'Save home page' }))
      fireEvent.change(agreement, { target: { value: 'New terms' } })
      fireEvent.click(screen.getByRole('button', { name: 'Save legal pages' }))
      fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
      fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
      fireEvent.click(seo)
      await waitFor(() => expect(put).toHaveBeenCalledTimes(4))
      const updates = {
        home: { home_page_content: 'New home' },
        legal: {
          legal_docs: {
            user_agreement: { en: 'New terms' },
            privacy_policy: {},
          },
        },
        brand: { brand: { ...owner.brand, chat_provider: 'off' } },
        seo: { seo_index: false },
      }
      const order = (['brand', 'home', 'legal', 'seo'] as const).filter(
        (key) => key !== last
      )
      order.push(last)
      for (const [index, key] of order.entries()) {
        await act(async () => {
          saves[key].finish({ ...owner, ...updates[key] })
        })
        await waitFor(() => expect(get).toHaveBeenCalledTimes(index + 1))
      }
      const query = client
        .getQueryCache()
        .find({ queryKey: siteOwnerKeys.site, exact: false })
      await waitFor(() => expect(query?.state.status).toBe('error'))
      expect(query?.state.data).toEqual({
        ...owner,
        ...updates.brand,
        ...updates.home,
        ...updates.legal,
        ...updates.seo,
      })
      await waitFor(() =>
        expect(screen.getByRole('radio', { name: 'Off' })).toHaveAttribute(
          'aria-checked',
          'true'
        )
      )
      expect(home).toHaveValue('New home')
      expect(agreement).toHaveValue('New terms')
      expect(seo).toHaveAttribute('aria-checked', 'false')
    }
  )

  it.each(['discount', 'brand'] as const)(
    'merges only the submitted admin fields when %s finishes last and the detail refresh fails',
    async (last) => {
      const client = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      onTestFinished(() => client.clear())
      const site = {
        ...adminSite(),
        cost_factor: '0.8',
        effective_cost_factor: '0.8',
      }
      const key = siteAdminKeys.site(site.id)
      setAuthQueryData(client, key, { site, audits: [{ id: 8 }] })
      const get = vi
        .spyOn(api, 'get')
        .mockRejectedValue({ response: { status: 503 } })
      const discount = pendingSave<AdminSite>()
      const brand = pendingSave<AdminSite>()
      const put = vi
        .spyOn(api, 'put')
        .mockImplementationOnce(discount.response)
        .mockImplementationOnce(brand.response)
      render(
        <QueryClientProvider client={client}>
          <AdminSettings />
        </QueryClientProvider>
      )
      fireEvent.change(screen.getByLabelText('Cost factor'), {
        target: { value: '' },
      })
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(put).toHaveBeenCalledOnce())
      expect(put.mock.calls[0][1]).toMatchObject({ clear: ['cost_factor'] })
      fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
        target: { value: 'confirmed' },
      })
      fireEvent.click(
        screen.getByRole('button', { name: 'Save site settings' })
      )
      await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
      const saved = {
        ...owner.brand,
        chat_provider: 'tawk',
        tawk_widget_id: 'confirmed',
      }
      const saveBrand = () =>
        brand.finish({
          ...site,
          brand: JSON.stringify({ ...saved, name: 'Stale shop' }),
          home_page_content: 'Stale home',
        })
      const saveDiscount = () => discount.finish({ ...site, cost_factor: null })
      await act(async () => {
        if (last === 'discount') saveBrand()
        else saveDiscount()
      })
      await waitFor(() => expect(get).toHaveBeenCalledOnce())
      if (last === 'discount') {
        await waitFor(() =>
          expect(screen.getByLabelText('Tawk.to widget ID')).toBeEnabled()
        )
        fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
          target: { value: 'next-draft' },
        })
        fireEvent.change(screen.getByLabelText('Site name'), {
          target: { value: 'Draft name' },
        })
      }
      await act(async () => {
        if (last === 'discount') saveDiscount()
        else saveBrand()
      })
      await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
      const query = client.getQueryCache().find({ queryKey: key, exact: false })
      await waitFor(() => expect(query?.state.status).toBe('error'))
      expect(query?.state.data).toMatchObject({
        site: {
          cost_factor: null,
          brand: JSON.stringify(saved),
          customers: 42,
        },
        audits: [{ id: 8 }],
      })
      expect(screen.getByLabelText('Home page content')).toHaveValue('')
      expect(screen.getByLabelText('Site name')).toHaveValue(
        last === 'discount' ? 'Draft name' : 'Shop'
      )
      expect(screen.getByLabelText('Tawk.to widget ID')).toHaveValue(
        last === 'discount' ? 'next-draft' : 'confirmed'
      )
      expect(
        screen.queryByText('Live chat settings changed elsewhere.')
      ).toBeNull()
    }
  )

  it('releases settlement holds without rolling back a concurrent chat update or discarding a draft', async () => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    onTestFinished(() => client.clear())
    const site = {
      ...adminSite(),
      settle_holds: { operating_shortfall: 'operating_shortfall' },
    }
    const key = siteAdminKeys.site(7)
    setAuthQueryData(client, key, { site })
    vi.spyOn(api, 'get').mockRejectedValue({ response: { status: 503 } })
    const release = pendingSave<AdminSite>()
    const post = vi.spyOn(api, 'post').mockImplementationOnce(release.response)
    render(
      <QueryClientProvider client={client}>
        <AdminSettings />
      </QueryClientProvider>
    )
    fireEvent.change(screen.getByLabelText('Support contact'), {
      target: { value: 'draft' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Resume settlement' }))
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    const brand = JSON.stringify({ ...owner.brand, chat_provider: 'off' })
    act(() => {
      setAuthQueryData(client, key, { site: { ...site, brand } })
    })
    await act(async () => {
      release.finish({ ...site, settle_holds: {} })
    })
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: 'Resume settlement' })
      ).toBeNull()
    )
    expect(screen.getByRole('radio', { name: 'Off' })).toBeChecked()
    expect(screen.getByLabelText('Support contact')).toHaveValue('draft')
    expect(client.getQueriesData({ queryKey: key })[0][1]).toEqual({
      site: { ...site, brand, settle_holds: {} },
    })
  })

  it.each(['owner', 'admin'] as const)(
    'cancels a pending public GET and removes the old Tawk link after the %s switches provider even if the refresh fails',
    async (actor) => {
      const site = actor === 'owner' ? owner : adminSite()
      const { client } = renderBrand(site)
      const current = {
        site_id: 7,
        chat_provider: 'tawk',
        tawk_property_id: 'property',
        tawk_widget_id: 'widget',
        chat_origin: 'https://chat.example.org',
        api_base_url: 'https://api.shop.example.org',
      }
      client.setQueryData(adtySiteQueryKey, current)
      const get = vi
        .spyOn(api, 'get')
        .mockReturnValueOnce(new Promise(() => {}))
        .mockRejectedValue({ response: { status: 503 } })
      render(
        <QueryClientProvider client={client}>
          <TawkChatLink inline />
        </QueryClientProvider>
      )
      expect(screen.getByRole('link')).toHaveAttribute(
        'href',
        'https://tawk.to/chat/property/widget'
      )
      act(() => {
        void client.invalidateQueries({ queryKey: adtySiteQueryKey })
      })
      const pending = get.mock.calls[0][1]?.signal
      expect(pending?.aborted).toBe(false)
      const provider = actor === 'owner' ? 'off' : 'salesmartly'
      const chat = {
        chat_provider: provider,
        salesmartly_project: 'project_4_5_6',
      }
      const saved = { ...owner.brand, ...chat }
      vi.spyOn(api, 'put').mockResolvedValue({
        data: {
          success: true,
          data: {
            ...site,
            brand: actor === 'owner' ? saved : JSON.stringify(saved),
          },
        },
      })
      fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
      fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
        target: { value: chat.salesmartly_project },
      })
      if (actor === 'owner') {
        fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
      }
      fireEvent.click(
        screen.getByRole('button', {
          name: actor === 'owner' ? 'Save brand' : 'Save site settings',
        })
      )
      await waitFor(() =>
        expect(client.getQueryState(adtySiteQueryKey)?.status).toBe('error')
      )
      expect(pending?.aborted).toBe(true)
      expect(client.getQueryData(adtySiteQueryKey)).toEqual({
        ...current,
        ...chat,
        tawk_property_id: '',
        tawk_widget_id: '',
      })
      await waitFor(() => expect(screen.queryByRole('link')).toBeNull())
    }
  )

  it('publishes the saved Tawk pair and contact without copying private brand fields', async () => {
    const brand = {
      ...owner.brand,
      chat_provider: 'tawk',
      tawk_property_id: ' property ',
      tawk_widget_id: 'new-widget',
      support_contact: 'shop@example.org',
    }
    const { client } = renderBrand({
      ...owner,
      brand: { ...owner.brand, chat_provider: 'tawk' },
    })
    client.setQueryData(adtySiteQueryKey, {
      site_id: 7,
      tawk_widget_id: 'widget',
    })
    vi.spyOn(api, 'put').mockResolvedValue({
      data: { success: true, data: { ...owner, brand } },
    })
    fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
      target: { value: 'new-widget' },
    })
    fireEvent.change(screen.getByLabelText('Support contact'), {
      target: { value: 'shop@example.org' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
    await waitFor(() =>
      expect(client.getQueryData(adtySiteQueryKey)).toEqual({
        site_id: 7,
        chat_provider: 'tawk',
        tawk_property_id: 'property',
        tawk_widget_id: 'new-widget',
        salesmartly_project: '',
        support_contact: 'shop@example.org',
        support_email: 'shop@example.org',
      })
    )
  })

  it.each([null, {}, { site_id: 0 }, { site_id: 8 }])(
    'does not publish subsite chat to a different or unidentified public host (%j)',
    async (host) => {
      const { client } = renderBrand(owner)
      client.setQueryData(adtySiteQueryKey, host)
      vi.spyOn(api, 'put').mockResolvedValue({
        data: {
          success: true,
          data: { ...owner, brand: { ...owner.brand, chat_provider: 'off' } },
        },
      })
      fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
      fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
      await waitFor(() =>
        expect(client.getQueryState(adtySiteQueryKey)?.isInvalidated).toBe(true)
      )
      expect(client.getQueryData(adtySiteQueryKey)).toEqual(host)
    }
  )

  it('sends the owner patch and a complete raw chat snapshot alongside other changed fields', async () => {
    const patch = {
      name: 'New shop',
      chat_provider: 'salesmartly',
      salesmartly_project: 'project_1_2_3',
    }
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: { ...owner, brand: { ...owner.brand, ...patch } },
      },
    })
    const { client } = renderBrand(owner)
    const save = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Save brand',
    })
    expect(save.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Site name'), {
      target: { value: 'New shop' },
    })
    fireEvent.click(screen.getByRole('radio', { name: 'SaleSmartly' }))
    expect(save.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
      target: { value: 'project_1_2_3' },
    })
    fireEvent.click(save)
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith('/api/adty/site/self', {
        brand: patch,
        expected_brand: {
          name: 'Shop',
          chat_provider: '',
          salesmartly_project: '',
          tawk_property_id: 'property',
          tawk_widget_id: 'widget',
        },
      })
    )
    await waitFor(() =>
      expect(client.getQueryState(adtySiteQueryKey)?.isInvalidated).toBe(true)
    )
    expect(save.disabled).toBe(true)
    expect(screen.getByDisplayValue('project_1_2_3')).toBeTruthy()
  })

  it('does not patch an inferred provider or check chat when only other owner fields change', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: { ...owner, brand: { ...owner.brand, title: 'New title' } },
      },
    })
    renderBrand(owner)
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Tawk.to' }))
    fireEvent.change(screen.getByLabelText('Website title'), {
      target: { value: 'New title' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith('/api/adty/site/self', {
        brand: { title: 'New title' },
        expected_brand: { title: '' },
      })
    )
  })

  it.each(['owner', 'admin'])(
    'lets the %s turn chat off without submitting invalid historical links',
    async (actor) => {
      const brand = {
        ...owner.brand,
        docs_url: 'old docs',
        voucher_purchase_url: 'retired link',
      }
      const site =
        actor === 'owner'
          ? { ...owner, brand }
          : { ...adminSite(), brand: JSON.stringify(brand) }
      const updated = { ...brand, chat_provider: 'off' }
      const put = vi.spyOn(api, 'put').mockResolvedValue({
        data: {
          success: true,
          data: {
            ...site,
            brand: actor === 'owner' ? updated : JSON.stringify(updated),
          },
        },
      })
      renderBrand(site)
      const save = screen.getByRole('button', {
        name: actor === 'owner' ? 'Save brand' : 'Save site settings',
      })
      fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
      const docs = screen.getByLabelText('Documentation link')
      fireEvent.change(docs, { target: { value: 'new invalid link' } })
      expect(save).toBeDisabled()
      fireEvent.change(docs, { target: { value: brand.docs_url } })
      expect(save).toBeEnabled()
      fireEvent.click(save)
      await waitFor(() => expect(put).toHaveBeenCalledOnce())
      expect(put.mock.calls[0][1]).toMatchObject({
        brand: { chat_provider: 'off' },
      })
      expect(put.mock.calls[0][1]).not.toHaveProperty('brand.docs_url')
      expect(put.mock.calls[0][1]).not.toHaveProperty(
        'brand.voucher_purchase_url'
      )
    }
  )

  it('keeps a legacy site off when both Tawk IDs are completed before turning chat back off', async () => {
    const site = { ...owner, brand: { ...owner.brand, tawk_widget_id: '' } }
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: { ...owner, brand: { ...owner.brand, chat_provider: 'off' } },
      },
    })
    renderBrand(site)
    fireEvent.click(screen.getByRole('radio', { name: 'Tawk.to' }))
    fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
      target: { value: 'widget' },
    })
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put).toHaveBeenCalledWith('/api/adty/site/self', {
      brand: { chat_provider: 'off', tawk_widget_id: 'widget' },
      expected_brand: {
        chat_provider: '',
        salesmartly_project: '',
        tawk_property_id: 'property',
        tawk_widget_id: '',
      },
    })
  })

  it('requires conflict acknowledgement when the other provider changes during an owner edit', async () => {
    const { refresh } = renderBrand(owner)
    fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
      target: { value: 'new-widget' },
    })
    const latest = {
      ...owner,
      brand: { ...owner.brand, salesmartly_project: 'project_3_2_1' },
    }
    refresh(latest)
    const save = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Save brand',
    })
    expect(save.disabled).toBe(true)
    expect(screen.getByRole('alert').textContent).toContain('project_3_2_1')
    fireEvent.click(screen.getByRole('button', { name: 'Keep my changes' }))
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: {
          ...latest,
          brand: {
            ...latest.brand,
            chat_provider: 'tawk',
            tawk_widget_id: 'new-widget',
          },
        },
      },
    })
    fireEvent.click(save)
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/adty/site/self', {
        brand: { chat_provider: 'tawk', tawk_widget_id: 'new-widget' },
        expected_brand: {
          chat_provider: '',
          salesmartly_project: 'project_3_2_1',
          tawk_property_id: 'property',
          tawk_widget_id: 'widget',
        },
      })
    )
  })

  it('disables chat controls when an owner site is closing', () => {
    renderBrand({ ...owner, status: 'closing' })
    fireEvent.click(screen.getByRole('radio', { name: 'Off' }))
    expect(
      screen.getByRole('radio', { name: 'Tawk.to', checked: true })
    ).toBeTruthy()
    expect(
      screen.getByLabelText<HTMLInputElement>('Tawk.to property ID').disabled
    ).toBe(true)
  })

  it('aborts both site requests when superseded and fetches fresh data', async () => {
    const client = new QueryClient()
    const site = adminSite()
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url.endsWith('/self') ? owner : { site },
      },
    }))
    const ownerQuery = { queryKey: siteOwnerKeys.site, queryFn: getOwnerSite }
    const adminQuery = {
      queryKey: siteAdminKeys.site(7),
      queryFn: ({ signal }: { signal: AbortSignal }) => getSite(7, signal),
    }
    const stale = Promise.allSettled([
      client.fetchQuery(ownerQuery),
      client.fetchQuery(adminQuery),
    ])
    await client.cancelQueries()
    await stale
    await Promise.all([
      client.fetchQuery(ownerQuery),
      client.fetchQuery(adminQuery),
    ])
    expect(
      get.mock.calls.map(([url, config]) => [url, config?.signal?.aborted])
    ).toEqual([
      ['/api/adty/site/self', true],
      ['/api/adty/admin/sites/7', true],
      ['/api/adty/site/self', false],
      ['/api/adty/admin/sites/7', false],
    ])
    client.clear()
  })

  it('freezes the owner support contact at first edit even when another brand field is dirty', async () => {
    const { refresh } = renderBrand(owner)
    fireEvent.change(screen.getByLabelText('Site name'), {
      target: { value: 'Renamed' },
    })
    const latest = {
      ...owner,
      brand: { ...owner.brand, support_contact: 'support-a' },
    }
    refresh(latest)
    const contact = screen.getByLabelText<HTMLInputElement>('Support contact')
    expect(contact.value).toBe('support-a')
    fireEvent.change(contact, { target: { value: 'support-b' } })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true, data: latest } })
    fireEvent.click(screen.getByRole('button', { name: 'Save brand' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/adty/site/self', {
        brand: { name: 'Renamed', support_contact: 'support-b' },
        expected_brand: { name: 'Shop', support_contact: 'support-a' },
      })
    )
  })

  it('refreshes on an admin contact conflict and explicitly reapplies the draft alongside chat', async () => {
    const site = adminSite('active', ROLE.ADMIN)
    const { client, refresh } = renderBrand(site)
    const key = siteAdminKeys.site(7)
    setAuthQueryData(client, key, { site })
    const contact = screen.getByLabelText<HTMLInputElement>('Support contact')
    fireEvent.change(contact, { target: { value: 'mine' } })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValueOnce({ data: { success: false, message: 'Conflict' } })
    const save = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Save site settings',
    })
    fireEvent.click(save)
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/adty/admin/sites/7',
        {
          reason: '',
          brand: { support_contact: 'mine' },
          expected_brand: { support_contact: '' },
        },
        expect.anything()
      )
    )
    await waitFor(() =>
      expect(
        client.getQueryState([...key, { authUserId: 1 }])?.isInvalidated
      ).toBe(true)
    )
    const updated = {
      ...site,
      brand: JSON.stringify({ ...owner.brand, support_contact: 'theirs' }),
    }
    refresh(updated)
    expect(contact.value).toBe('mine')
    expect(save.disabled).toBe(true)
    expect(screen.getByRole('alert').textContent).toContain('theirs')
    fireEvent.change(contact, { target: { value: 'mine-again' } })
    expect(save.disabled).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Keep my changes' }))
    expect(put).toHaveBeenCalledTimes(1)
    fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
      target: { value: 'widget2' },
    })
    put.mockResolvedValueOnce({ data: { success: true, data: updated } })
    fireEvent.click(save)
    await waitFor(() =>
      expect(put).toHaveBeenLastCalledWith(
        '/api/adty/admin/sites/7',
        {
          reason: '',
          brand: {
            support_contact: 'mine-again',
            chat_provider: 'tawk',
            tawk_widget_id: 'widget2',
          },
          expected_brand: {
            support_contact: 'theirs',
            chat_provider: '',
            salesmartly_project: '',
            tawk_property_id: 'property',
            tawk_widget_id: 'widget',
          },
        },
        expect.anything()
      )
    )
  })

  it('only offers emergency shutdown to Root while the saved chat is live and the site is closing', () => {
    const { refresh } = renderBrand(adminSite('closing', ROLE.ADMIN))
    const action = () =>
      screen.queryByRole('button', { name: 'Emergency disable live chat' })
    expect(action()).toBeNull()
    expect(
      screen.getByLabelText<HTMLInputElement>('Support contact').disabled
    ).toBe(true)
    expect(
      screen.getByLabelText<HTMLInputElement>('Tawk.to widget ID').disabled
    ).toBe(true)
    for (const status of ['active', 'pending', 'closed', 'deleting'] as const) {
      refresh(adminSite(status))
      expect(action()).toBeNull()
      expect(
        screen.getByLabelText<HTMLInputElement>('Support contact').disabled
      ).toBe(status !== 'active')
    }
    refresh({
      ...adminSite('closing'),
      brand: JSON.stringify({ ...owner.brand, chat_provider: 'off' }),
    })
    expect(action()).toBeNull()
  })

  it('blocks emergency confirmation when a saved chat ID changes while entering the reason', () => {
    const site = adminSite('closing')
    const { refresh } = renderBrand(site)
    fireEvent.click(
      screen.getByRole('button', { name: 'Emergency disable live chat' })
    )
    fireEvent.change(screen.getByLabelText('Reason (required)'), {
      target: { value: 'incident' },
    })
    const confirm = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Continue',
    })
    expect(confirm.disabled).toBe(false)
    refresh({
      ...site,
      brand: JSON.stringify({
        ...owner.brand,
        salesmartly_project: 'project_1_2_3',
      }),
    })
    expect(screen.getByRole('alert').textContent).toContain(
      'Live chat settings changed elsewhere.'
    )
    expect(confirm.disabled).toBe(true)
    fireEvent.click(confirm)
    expect(requestVerification).not.toHaveBeenCalled()
  })

  it('requires a reason and a fresh proof to disable the saved closing-site chat without sending other drafts', async () => {
    const site = adminSite()
    const { client, refresh } = renderBrand(site)
    client.setQueryData(adtySiteQueryKey, {
      site_id: 7,
      tawk_property_id: 'property',
      tawk_widget_id: 'widget',
    })
    fireEvent.change(screen.getByLabelText('Site name'), {
      target: { value: 'Draft' },
    })
    fireEvent.change(screen.getByLabelText('Support contact'), {
      target: { value: 'unsaved' },
    })
    fireEvent.change(screen.getByLabelText('Tawk.to widget ID'), {
      target: { value: 'unsaved-id' },
    })
    refresh({ ...site, status: 'closing' })
    const put = vi.spyOn(api, 'put').mockResolvedValue({
      data: {
        success: true,
        data: {
          ...site,
          status: 'closing',
          brand: JSON.stringify({ ...owner.brand, chat_provider: 'off' }),
        },
      },
    })
    fireEvent.click(
      screen.getByRole('button', { name: 'Emergency disable live chat' })
    )
    const reason = screen.getByLabelText('Reason (required)')
    const confirm = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Continue',
    })
    fireEvent.change(reason, { target: { value: '   ' } })
    expect(confirm.disabled).toBe(true)
    fireEvent.change(reason, { target: { value: '  incident  ' } })
    requestVerification.mockResolvedValueOnce(null)
    fireEvent.click(confirm)
    await waitFor(() =>
      expect(requestVerification).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'adty.admin.site.adjust',
          context: { site_id: 7, action: 'adjust' },
        })
      )
    )
    await waitFor(() => expect(confirm.disabled).toBe(false))
    expect(put).not.toHaveBeenCalled()
    fireEvent.click(confirm)
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/adty/admin/sites/7',
        {
          reason: 'incident',
          brand: { chat_provider: 'off' },
          expected_brand: {
            chat_provider: '',
            salesmartly_project: '',
            tawk_property_id: 'property',
            tawk_widget_id: 'widget',
          },
        },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'test-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    await waitFor(() =>
      expect(client.getQueryState(adtySiteQueryKey)?.isInvalidated).toBe(true)
    )
    expect(client.getQueryData(adtySiteQueryKey)).toEqual({
      site_id: 7,
      chat_provider: 'off',
      salesmartly_project: '',
      tawk_property_id: '',
      tawk_widget_id: '',
    })
    expect(
      screen.getByRole('radio', { name: 'Off', checked: true })
    ).toBeTruthy()
    expect(
      screen.queryByRole('button', { name: 'Emergency disable live chat' })
    ).toBeNull()
  })

  it('keeps the admin provider and untouched empty IDs in expected_brand for a project-only edit', async () => {
    const brand = {
      chat_provider: 'salesmartly',
      salesmartly_project: 'project_12_34_56',
    }
    const site = { ...adminSite(), brand: JSON.stringify(brand) }
    const updated = {
      id: site.id,
      status: site.status,
      visibility: site.visibility,
      brand: JSON.stringify({ ...brand, salesmartly_project: 'project_1_2_3' }),
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true, data: updated } })
    const { client } = renderBrand(site)
    const queryKey = siteAdminKeys.site(site.id)
    setAuthQueryData(client, queryKey, {
      site: { ...site, effective_cost_factor: '0.8' },
      audits: [{ id: 4 }],
    })
    const save = screen.getByRole<HTMLButtonElement>('button', {
      name: 'Save site settings',
    })
    expect(save.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
      target: { value: 'project_1_2_3.js' },
    })
    expect(save.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('SaleSmartly project ID'), {
      target: { value: 'project_1_2_3' },
    })
    fireEvent.click(save)
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/adty/admin/sites/7',
        {
          reason: '',
          brand: { salesmartly_project: 'project_1_2_3' },
          expected_brand: {
            ...brand,
            tawk_property_id: '',
            tawk_widget_id: '',
          },
        },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'test-proof' },
        })
      )
    )
    await waitFor(() =>
      expect(client.getQueryState(adtySiteQueryKey)?.isInvalidated).toBe(true)
    )
    expect(client.getQueriesData({ queryKey })[0][1]).toEqual({
      site: { ...site, ...updated, effective_cost_factor: '0.8' },
      audits: [{ id: 4 }],
    })
    // The PUT may finish before the detail query publishes its refreshed props.
    await waitFor(() => expect(save.disabled).toBe(true))
    expect(
      screen.getByLabelText<HTMLInputElement>('SaleSmartly project ID').value
    ).toBe('project_1_2_3')
  })
})
