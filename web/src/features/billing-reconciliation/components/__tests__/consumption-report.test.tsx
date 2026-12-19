import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import {
  loadConsumption,
  type ReportLoader,
  type ReportView,
} from '../../consumption'
import { ConsumptionReport } from '../consumption-report'

const day = 1798646400
const scope = {
  start: day,
  end: day + 86400 * 3,
  model: 'm',
  token_id: 9,
  app_id: 3,
}
async function mount(language: string, view: ReportView, load: ReportLoader) {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: language, resources: { en, zh } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionReport actor={7} view={view} scope={scope} load={load} />
      </I18nextProvider>
    </QueryClientProvider>
  )
  return i18n
}
it.each(['en', 'zh'])(
  'keeps self-service details within scope and displays stored amounts in %s',
  async (language) => {
    const load = vi.fn<ReportLoader>(async (_, p) => ({
      published: 1,
      calendar: [
        { day, status: 'published', unassigned: 2 },
        { day: day + 86400, status: 'building' },
        { day: day + 2 * 86400, status: 'not_started' },
      ],
      more: false,
      rows: [
        {
          usage: {
            calls: 1,
            rows: 1,
            pending: 0,
            values: { write_1h: 0, write: 1.6 },
          },
          charge: {
            final: 0,
            original: null,
            missing_amount: 0,
            missing_original: 1,
            expression: p.group === 'detail' ? 'p * 7' : undefined,
          },
        },
      ],
    }))
    const i = await mount(language, 'self', load)
    expect(await screen.findByText(/1\/3/)).toBeTruthy()
    expect(screen.getByText(`${i.t('Amount paid')} $0.00`)).toBeTruthy()
    expect(screen.getByText(`${i.t('Write · 1h')} 0`)).toBeTruthy()
    expect(screen.getByText(`${i.t('Cache write')} 1.6`)).toBeTruthy()
    expect(
      screen.getByText(i.t('Pending settlement: {{count}}', { count: 2 }))
    ).toBeTruthy()
    expect(screen.queryByText('p * 7')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /2026-12-31/ }))
    expect(await screen.findByText('p * 7')).toBeTruthy()
    expect(load).toHaveBeenLastCalledWith(
      'self',
      { ...scope, end: day + 86400, group: 'detail', page: 1, page_size: 25 },
      expect.anything()
    )
  }
)

it('loads the daily summary on a Strict Mode remount even when the first request was cancelled', async () => {
  const adapter = api.defaults.adapter
  const start = 1797523200
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  try {
    api.defaults.adapter = async (config) => ({
      config,
      status: 200,
      statusText: 'OK',
      headers: {},
      data: {
        success: true,
        data: {
          calendar: [{ day: start, status: 'published' }],
          published: 1,
          rows: [],
          more: false,
        },
      },
    })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <I18nextProvider i18n={i18n}>
          <ConsumptionReport
            actor={7}
            view='admin'
            scope={{ start, end: start + 86400 }}
            load={loadConsumption}
          />
        </I18nextProvider>
      </QueryClientProvider>,
      { reactStrictMode: true }
    )
    expect(
      await screen.findByRole('button', { name: '2026-12-18 Published' })
    ).toBeVisible()
  } finally {
    api.defaults.adapter = adapter
  }
})

it('distinguishes queued days, interrupted builds and gaps without a synthetic amount', async () => {
  await mount('en', 'self', async () => ({
    published: 0,
    more: false,
    calendar: [
      { day, status: 'not_started' },
      { day: day + 86400, status: 'building', failed: true },
      { day: day + 2 * 86400, status: 'not_started', gap: true },
    ],
    rows: [],
  }))
  expect(await screen.findByText(/0\/3/)).toBeVisible()
  expect(screen.queryByText(/Amount paid/)).toBeNull()
  expect(screen.getByRole('button', { name: /Queued/ })).toBeDisabled()
  expect(screen.getByText(/Waiting to retry/)).toBeVisible()
  expect(screen.getByText(/Not started.*Incomplete coverage/)).toBeVisible()
})

it('tracks a not-yet-due period through calculation and stops refreshing after publication', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  try {
    const empty = { published: 0, more: false, rows: [] }
    const load = vi
      .fn<ReportLoader>()
      .mockResolvedValueOnce({ ...empty, calendar: [] })
      .mockResolvedValueOnce({
        ...empty,
        calendar: [{ day, status: 'building' }],
      })
      .mockResolvedValue({
        ...empty,
        published: 1,
        calendar: [{ day, status: 'published' }],
      })
    await mount('zh', 'admin', load)
    expect(await screen.findByText('等待计算')).toBeVisible()
    expect(screen.queryByText(/0\/0/)).toBeNull()
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(await screen.findByText(/计算中/)).toBeVisible()
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(await screen.findByText(/2026-12-31 已发布/)).toBeVisible()
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(load).toHaveBeenCalledTimes(3)
  } finally {
    vi.useRealTimers()
  }
})

it('keeps checking unpublished days when the month has a source gap', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  try {
    const partial = { day, gap: true, source_gap: 'partial' as const }
    const load = vi
      .fn<ReportLoader>()
      .mockResolvedValueOnce({
        published: 0,
        rows: [],
        more: false,
        calendar: [{ ...partial, status: 'not_started' }],
      })
      .mockResolvedValue({
        published: 1,
        rows: [],
        more: false,
        calendar: [{ ...partial, status: 'published' }],
      })
    await mount('en', 'admin', load)
    expect(
      await screen.findByText(/Source records for the affected month/)
    ).toBeVisible()
    expect(
      screen.getByText(/Waiting for calculation.*Incomplete coverage/)
    ).toBeVisible()
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(
      await screen.findByText(/Published.*Incomplete coverage/)
    ).toBeVisible()
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(load).toHaveBeenCalledTimes(2)
  } finally {
    vi.useRealTimers()
  }
})

it.each([503, 403])(
  'only retries temporary report errors after HTTP %i',
  async (status) => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    try {
      const load = vi
        .fn<ReportLoader>()
        .mockRejectedValueOnce({ isAxiosError: true, response: { status } })
        .mockResolvedValue({
          published: 0,
          more: false,
          rows: [],
          calendar: [{ day, status: 'not_started' }],
        })
      await mount('en', 'admin', load)
      expect(
        await screen.findByText('Unable to load consumption')
      ).toBeVisible()
      const permissions = screen.queryByText(/access permissions/)
      await act(() => vi.advanceTimersByTimeAsync(60_000))
      if (status === 403) {
        expect(permissions).toBeVisible()
        expect(load).toHaveBeenCalledTimes(1)
      } else {
        expect(permissions).toBeNull()
        expect(await screen.findByText(/Queued/)).toBeVisible()
      }
    } finally {
      vi.useRealTimers()
    }
  }
)

it('returns to the latest first page when the published version changes during pagination', async () => {
  const published = {
    published: 1,
    calendar: [{ day, status: 'published' as const }],
    rows: [],
  }
  const load = vi
    .fn<ReportLoader>()
    .mockResolvedValueOnce({ ...published, version: 'old', more: true })
    .mockRejectedValueOnce({ isAxiosError: true, response: { status: 409 } })
    .mockResolvedValue({ ...published, more: false, active: 2 })
  await mount('en', 'admin', load)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Go to next page' })
  )
  expect(await screen.findByText('Active customers 2')).toBeVisible()
  expect(load).toHaveBeenLastCalledWith(
    'admin',
    expect.objectContaining({ page: 1, version: undefined }),
    expect.anything()
  )
})

it('keeps test traffic without a customer out of unfiltered drilldowns', async () => {
  await mount('en', 'upstream', async () => ({
    published: 1,
    calendar: [{ day, status: 'published' }],
    more: false,
    rows: [
      {
        upstream: {
          test: true,
          present: true,
          paired: 0,
          usage: { rows: 1, calls: 1, pending: 0, values: {} },
        },
      },
    ],
  }))
  fireEvent.click(await screen.findByRole('button', { name: 'Customers' }))
  const table = within(await screen.findByRole('table'))
  expect(
    table.getByRole('button', { name: 'Consumption details' })
  ).toBeDisabled()
})
it('shows an interrupted upstream receipt and monthly source warning', async () => {
  await mount('en', 'upstream', async () => ({
    published: 1,
    calendar: [{ day, status: 'published', gap: true, source_gap: 'partial' }],
    more: false,
    rows: [
      {
        day,
        upstream: {
          channel_id: 2,
          address_id: 12,
          receipt_status: 'pending',
          present: true,
          paired: 1,
          usage: { rows: 1, calls: 1, pending: 1, values: {} },
        },
      },
    ],
  }))
  expect(
    await screen.findByText(/Source records for the affected month/)
  ).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Consumption details' }))
  expect(await screen.findByText('Receipt pending')).toBeVisible()
})

it('shows monetary charges and preserves small amounts without exposing ledger integers', async () => {
  await mount('en', 'self', async () => ({
    published: 1,
    calendar: [{ day, status: 'published' }],
    more: false,
    rows: [
      {
        day,
        charge: {
          final: 160000,
          original: 160001,
          missing_amount: 0,
          missing_original: 0,
        },
      },
    ],
  }))
  expect(await screen.findByText('Amount paid $0.32')).toBeTruthy()
  expect(screen.getByText('Amount before discount $0.320002')).toBeTruthy()
})
