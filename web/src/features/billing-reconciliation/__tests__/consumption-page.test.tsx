import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'

import { ConsumptionPage } from '../consumption-page'

const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('@/lib/api', () => ({ api }))
vi.mock('@/stores/auth-store', () => ({
  useAuthStore: (select: (state: unknown) => unknown) =>
    select({ auth: { user: { id: 7 } } }),
}))
vi.mock('../export-jobs-drawer', () => ({ ExportJobsDrawer: () => null }))

it('keeps the customer and Shanghai calendar month when exporting the upstream view', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  const params = {
    start: Date.parse('2026-12-31T16:00:00Z') / 1000,
    end: Date.parse('2027-01-31T16:00:00Z') / 1000,
    user_id: 12,
    group: 'total',
    page: 1,
    page_size: 25,
  }
  api.get.mockResolvedValue({
    data: {
      success: true,
      data: {
        calendar: [{ day: params.start, status: 'published' }],
        published: 1,
        rows: [],
        more: false,
      },
    },
  })
  api.post.mockResolvedValue({
    data: { success: true, data: { job_id: 'one' } },
  })
  const navigate = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view='upstream'
          customer={12}
          period='month'
          date='2027-01-27'
          onChange={navigate}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  const button = await screen.findByRole('button', { name: 'Export CSV' })
  await waitFor(() => expect(button.hasAttribute('disabled')).toBe(false))
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/upstream',
    expect.objectContaining({ params })
  )
  fireEvent.click(button)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/billing/admin/upstream/exports',
      null,
      { params, headers: { 'Accept-Language': 'en' } }
    )
  )
  fireEvent.click(screen.getByRole('button', { name: 'Previous period' }))
  expect(navigate).toHaveBeenCalledWith('month', '2026-12-01', 'upstream')
})
