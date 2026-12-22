import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { toast } from 'sonner'
import { expect, it, vi } from 'vitest'

import { shanghaiToday } from '@/features/usage-analytics/utils'
import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'

import type { ReportRow } from '../consumption'
import { ConsumptionPage } from '../consumption-page'
import { daily } from '../measures'

const user = vi.hoisted(() => ({ id: 7, role: 10 }))
const api = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('@/lib/api', () => ({ api }))
vi.mock('@/stores/auth-store', () => ({
  useAuthStore: (select: (state: unknown) => unknown) =>
    select({ auth: { user } }),
}))
vi.mock('../export-jobs-drawer', () => ({ ExportJobsDrawer: () => null }))
vi.mock('@tanstack/react-router', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  Link: (props: {
    to: string
    search?: Record<string, string | number>
    children: React.ReactNode
  }) => {
    const url = new URL(props.to, 'https://audit.example')
    for (const [key, value] of Object.entries(props.search ?? {})) {
      url.searchParams.set(key, String(value))
    }
    return <a href={`${url.pathname}${url.search}`}>{props.children}</a>
  },
}))

it('keeps recorded cache durations optional in the upstream overview', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  api.get.mockResolvedValue({
    data: {
      success: true,
      data: {
        calendar: Array.from({ length: 18 }, (_, i) => ({
          day: 1796054400 + i * 86400,
          status: i === 17 ? 'published' : 'not_started',
        })),
        published: 1,
        more: false,
        rows: [
          {
            upstream: {
              host: 'example.org',
              channel_id: 2,
              present: true,
              usage: {
                rows: 1,
                calls: 613,
                pending: 2,
                values: {
                  input: 10,
                  output: 23,
                  read: 1,
                  write_5m: 0,
                  write_1h: 0,
                },
              },
            },
          },
        ],
      },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view='upstream'
          period='month'
          date='2026-12-18'
          onChange={vi.fn()}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  expect(await screen.findByText('example.org')).toBeVisible()
  expect(screen.queryByText(/Incomplete coverage/)).toBeNull()
  expect(screen.getByText(/Only 2026-12-18 included/)).toBeVisible()
  expect(screen.getByText(/17 days awaiting aggregation/)).toBeVisible()
  expect(screen.queryByRole('region', { name: 'Reported usage' })).toBeNull()
  const summary = within(
    screen.getByRole('region', { name: 'Upstream summary' })
  )
  expect(summary.getByText('Reported records').parentElement).toHaveTextContent(
    /Reported records\s*1$/
  )
  expect(
    summary.getAllByRole('columnheader').map((h) => h.textContent?.trim())
  ).toEqual([
    'Upstream name / domain',
    'Reported calls',
    'Input tokens',
    'Output tokens',
    'Other reported usage',
    'Upstream receipts not returned',
    'Actions',
  ])
  const row = summary.getByRole('row', { name: /example\.org/ })
  expect(row).toHaveTextContent(/613.*10.*23.*1 Cache read/)
  expect(row).not.toHaveTextContent('Write ·')
  fireEvent.click(screen.getByRole('button', { name: 'Visible columns' }))
  const columns = screen.getByRole('dialog', { name: 'Visible columns' })
  await userEvent.click(
    within(columns).getByRole('checkbox', { name: 'Write · 5m' })
  )
  await userEvent.click(within(columns).getByRole('button', { name: 'Close' }))
  expect(
    within(summary.getByRole('row', { name: /example\.org/ })).getByRole(
      'cell',
      { name: '0' }
    )
  ).toBeVisible()
  expect(
    summary.getByRole('columnheader', { name: 'Write · 5m' })
  ).toBeVisible()
  fireEvent.click(
    within(row).getByRole('button', {
      name: 'Upstream receipts not returned: 2',
    })
  )
  expect(api.get).toHaveBeenLastCalledWith(
    '/api/billing/admin/upstream',
    expect.objectContaining({
      params: expect.objectContaining({
        host: 'example.org',
        pending_only: true,
      }),
    })
  )
  fireEvent.click(
    screen.getByRole('button', { name: 'Download upstream usage' })
  )
  const preview = await screen.findByRole('alertdialog', {
    name: 'Download upstream usage',
  })
  expect(
    await within(preview).findByText(
      'Exports include reported upstream usage and pending receipts. Dates use Beijing time.'
    )
  ).toBeVisible()
})

it('narrows the upstream overview from the upstream selector and clears it again', async () => {
  const user = userEvent.setup()
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  api.get.mockReset()
  api.get.mockImplementation(async (url: string) => ({
    data: {
      success: true,
      data:
        url === '/api/billing/admin/host-names'
          ? { 'example.org': 'Example' }
          : {
              calendar: [{ day: 1796054400, status: 'published' }],
              published: 1,
              more: false,
              rows: [
                {
                  upstream: {
                    host: 'example.org',
                    channel_id: 2,
                    present: true,
                    usage: { rows: 1, calls: 3, pending: 0, values: {} },
                  },
                },
              ],
            },
    },
  }))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view='upstream'
          period='month'
          date='2026-12-18'
          onChange={vi.fn()}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('combobox', { name: 'All upstreams' })
  )
  await user.click(
    await screen.findByRole('option', { name: 'Example · example.org' })
  )
  const selected = await screen.findByRole('combobox', {
    name: 'Example · example.org',
  })
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/upstream',
    expect.objectContaining({
      params: expect.objectContaining({
        host: 'example.org',
        group: 'channel',
      }),
    })
  )
  await user.click(selected)
  await user.click(await screen.findByRole('option', { name: 'All upstreams' }))
  expect(
    await screen.findByRole('region', { name: 'Upstream summary' })
  ).toBeVisible()
  expect(screen.queryByText('Upstream receipts not returned')).toBeNull()
})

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
        snapshot: 'pin',
        rows: [
          {
            upstream: {
              host: 'api.example',
              address: 'https://api.example/v1',
              channel_id: 1,
              address_id: 1,
              present: true,
              usage: { rows: 1, calls: 1, pending: 0, values: {} },
            },
          },
        ],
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
  const button = await screen.findByRole('button', {
    name: 'Export details',
  })
  await waitFor(() => expect(button.hasAttribute('disabled')).toBe(false))
  fireEvent.click(button)
  const confirm = await screen.findByRole('button', { name: 'Confirm export' })
  await waitFor(() => expect(confirm).toBeEnabled())
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/upstream',
    expect.objectContaining({ params })
  )
  await userEvent.click(await screen.findByText(/Choose columns/))
  expect(screen.getByText('Reported upstream usage')).toBeVisible()
  await userEvent.click(screen.getByText('Request', { selector: 'summary' }))
  const dispatch = screen.getByRole('checkbox', { name: 'Request type' })
  expect(dispatch).toBeChecked()
  await userEvent.click(dispatch)
  fireEvent.click(confirm)
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/billing/admin/upstream/exports',
      { detail_columns: [] },
      {
        params: {
          ...params,
          group: 'detail',
          snapshot: 'pin',
          format: 'detail',
        },
        headers: { 'Accept-Language': 'en' },
      }
    )
  )
  fireEvent.click(screen.getByRole('button', { name: 'Previous period' }))
  expect(navigate).toHaveBeenCalledWith('month', '2026-12-01', 'upstream')
})

it('shows channel names and recorded request models when opening upstream details', async () => {
  const user = userEvent.setup()
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  const day = 1796054400
  const upstream = {
    host: 'example.org',
    channel_id: 7,
    address_id: 21,
    channel_name: 'Production channel',
    present: true,
    paired: 0,
    usage: { rows: 1, calls: 1, pending: 0, values: { input: 8 } },
  }
  api.get.mockReset()
  api.get.mockImplementation(async (url: string, { params } = {}) => {
    let rows: ReportRow[] = []
    if (params?.group === 'channel') {
      rows = [
        { upstream },
        { upstream: { ...upstream, channel_id: 9, channel_name: undefined } },
      ]
    }
    if (params?.group === 'detail') {
      rows = [
        {
          reference: 'mapped-record',
          model: 'customer-model',
          dispatch: 'regular',
          upstream: {
            ...upstream,
            finished_at: day + 3600,
            provider: 'mapped-upstream',
            protocol: 'anthropic',
          },
        },
        {
          reference: 'unmapped-record',
          model: 'same-model',
          upstream: { ...upstream, provider: 'same-model' },
        },
        {
          reference: 'legacy-record',
          model: 'test-model',
          upstream: { ...upstream, test: true, protocol: 'anthropic' },
        },
      ]
    }
    return {
      data: {
        success: true,
        data: url.endsWith('/host-names')
          ? {}
          : {
              calendar: [{ day, status: 'published' }],
              published: 1,
              rows,
              more: false,
            },
      },
    }
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view='upstream'
          period='month'
          date='2026-12-01'
          onChange={vi.fn()}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await user.click(await screen.findByRole('button', { name: 'View usage' }))
  const channel = await screen.findByRole('row', {
    name: /Production channel.*#7/,
  })
  expect(screen.getByRole('row', { name: /#9/ })).toBeVisible()
  await user.click(
    within(channel).getByRole('button', { name: 'View details' })
  )
  const dialog = await screen.findByRole('dialog', {
    name: 'Consumption details',
  })
  const mapped = within(
    await within(dialog).findByRole('row', { name: /\bmapped-record\b/ })
  )
  expect(mapped.getByText('customer-model')).toBeVisible()
  expect(mapped.getByText('Provider model · mapped-upstream')).toBeVisible()
  expect(mapped.getByText('2026-12-01 01:00:00 +08:00')).toBeVisible()
  expect(mapped.getByText('Input tokens 8')).toBeVisible()
  const unmapped = within(dialog).getByRole('row', { name: /unmapped-record/ })
  expect(within(unmapped).getByText('same-model')).toBeVisible()
  expect(unmapped).not.toHaveTextContent('Provider model')
  const legacy = within(dialog).getByRole('row', { name: /legacy-record/ })
  expect(within(legacy).getByText('test-model')).toBeVisible()
  expect(within(legacy).getByText('Test traffic')).toBeVisible()
  expect(dialog).not.toHaveTextContent('anthropic')
})

it('uses the channel host for drilldown and refuses to mix changed groupings', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  api.get.mockImplementation(async (_url: string, { params: p }) => ({
    data: {
      success: true,
      data: {
        calendar: [],
        published: 1,
        snapshot: p?.group === 'day' ? 'moved' : 'original',
        rows: [
          {
            upstream: {
              host: 'current.example',
              address: 'channel:7',
              channel_id: 7,
              address_id: 7,
              present: true,
              usage: { rows: 1, calls: 2, pending: 0, values: {} },
            },
          },
        ],
        more: false,
      },
    },
  }))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view='upstream'
          period='month'
          date='2026-12-01'
          onChange={vi.fn()}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  expect(await screen.findByText('current.example')).toBeVisible()
  fireEvent.click(await screen.findByRole('button', { name: 'View usage' }))
  expect(
    await screen.findByRole('button', { name: 'Report updated. Reload' })
  ).toBeVisible()
  expect(screen.queryByText('Usage trend')).toBeNull()
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/upstream',
    expect.objectContaining({
      params: expect.objectContaining({
        host: 'current.example',
        group: 'day',
      }),
    })
  )
})
async function mountCustomerPage(
  usage: boolean,
  overrides: Partial<ReportRow> = {},
  view: 'self' | 'admin' = 'admin',
  previousCalls?: number,
  lng = 'en'
) {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng, resources: { en, zh } })
  api.get.mockReset()
  api.get.mockImplementation(async (_url: string, { params: p }) => ({
    data: {
      success: true,
      data: {
        snapshot: 'same',
        published: 1,
        active: 1,
        calendar: [{ status: 'published', day: p.start }],
        more: false,
        dispatches: { batch: 2, batches: 2, regular: 3 },
        rows: [
          {
            day: p.start,
            customer: 'Example',
            user_id: 12,
            model: 'image-model',
            app_id: 5,
            token_id: 7,
            token_name: 'design',
            usage: {
              rows: 5,
              calls:
                p.end === Date.parse('2026-12-18T00:00:00+08:00') / 1000
                  ? (previousCalls ?? 5)
                  : 5,
              pending: 0,
              values: {
                prompt_tokens: 1547,
                ...(!usage && { token_hours: 48 }),
                input: 779,
                image_output_tokens: 5200,
                audio_input_tokens: 48,
                cache_read_tokens: 0,
              },
            },
            charge: {
              amounts: [
                {
                  currency: 'USD',
                  final: '0.1',
                  storage: '0.028',
                  original: '0.12',
                },
              ],
              missing_original: 0,
              missing_amount: 0,
              charged_images: 1,
              discounts: { count: 2, min: 0.8, max: 0.85, missing: 1 },
            },
            previous: p.compare_from ? previousCalls : undefined,
            ...overrides,
          },
        ],
      },
    },
  }))
  const client = new QueryClient()
  const page = (period: 'day' | 'month') => (
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view={view}
          usage={usage}
          period={period}
          date='2026-12-18'
          onChange={vi.fn()}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(page('day'))
  return () => rerender(page('month'))
}
it.each(['admin', 'self'] as const)(
  'shows %s billing metrics with an explicit currency and keeps the coverage calendar expandable',
  async (view) => {
    await mountCustomerPage(
      false,
      { usage: { rows: 6, calls: 5, pending: 0, values: { token_hours: 48 } } },
      view
    )
    const coverage = await screen.findByText(
      /Published 1 \/ 1 Days.*2026-12-18/
    )
    fireEvent.click(coverage)
    expect(screen.getByText('2026-12-18 · Published')).toBeVisible()
    expect(screen.queryByTitle('Rebuild daily reports')).toBeNull()
    const summary = screen.getByRole('region', { name: 'Billing summary' })
    expect(summary).toHaveTextContent(
      /Consumption amount \(after discount\)\s*USD\s*0\.10.*Amount before discount\s*USD\s*0\.12.*Calls\s*5/
    )
    if (view === 'admin') {
      expect(summary).toHaveTextContent(/Active customers\s*1/)
      expect(summary).not.toHaveTextContent('Statement line items')
    } else {
      expect(summary).not.toHaveTextContent('Active customers')
      expect(summary).toHaveTextContent(/Statement line items\s*6/)
    }
    expect(screen.queryByText(/Awaiting billing results/)).toBeNull()
    expect(summary).not.toHaveTextContent('Known subtotal')
    expect(summary).toHaveTextContent(/Includes cache storage USD\s*0\.028/)
    expect(summary).toHaveTextContent('Token hours 48')
    const breakdown = screen.getByRole('region', { name: 'Charge breakdown' })
    expect(breakdown).toHaveTextContent('Selected period · 1 items')
    expect(
      within(breakdown).getByRole('button', { name: 'Line items' })
    ).toBeVisible()
    expect(
      within(breakdown).getByRole('columnheader', {
        name: 'Share of consumption amount',
      })
    ).toBeVisible()
    expect(within(breakdown).getByText('100%')).toBeVisible()
    if (view === 'admin') {
      expect(breakdown).not.toHaveTextContent('Active customers')
    }
    if (view === 'self') {
      const logs = screen.getByRole('link', { name: /Today's usage logs/ })
      const params = new URL(
        logs.getAttribute('href') ?? '',
        'https://audit.example'
      ).searchParams
      const today = Date.parse(`${shanghaiToday()}T00:00:00+08:00`)
      expect(params.get('scope')).toBe('self')
      expect(params.get('startTime')).toBe(String(today))
      expect(params.get('endTime')).toBe(String(today + 86_399_000))
      fireEvent.click(screen.getByRole('button', { name: 'Billing help' }))
      const help = within(
        await screen.findByRole('dialog', {
          name: 'Why does the balance change differ?',
        })
      )
      expect(help.getByRole('link', { name: /Order History/ })).toHaveAttribute(
        'href',
        '/wallet?show_history=true'
      )
      expect(help.getByRole('link', { name: /Usage logs/ })).toHaveAttribute(
        'href',
        '/usage-logs/$section?scope=self'
      )
    } else {
      expect(
        screen.queryByRole('link', { name: /Today's usage logs/ })
      ).toBeNull()
    }
  }
)
it.each(['admin', 'self'] as const)(
  'keeps %s usage totals and the peak with the date when switching metrics',
  async (view) => {
    await mountCustomerPage(true, {}, view)
    await screen.findByRole('button', { name: 'Meter breakdown' })
    expect(screen.getByRole('status')).toHaveTextContent('2026-12-18')
    const status = screen.getByRole('region', { name: 'Usage trend' })
    const calls = within(status).getByRole('button', { name: 'Calls 5' })
    expect(calls).toHaveAttribute('aria-pressed', 'true')
    expect(status).toHaveTextContent(/Peak published day\s*12-18\s*5/)
    expect(status).not.toHaveTextContent('Daily average')
    fireEvent.click(
      screen.getByRole('button', { name: 'Image output tokens 5,200' })
    )
    expect(
      screen.getByRole('button', { name: 'Image output tokens 5,200' })
    ).toHaveAttribute('aria-pressed', 'true')
    expect(calls).toHaveAttribute('aria-pressed', 'false')
    expect(
      await screen.findByRole('button', { name: 'Image output tokens ↓' })
    ).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Usage notes' }))
    expect(
      await screen.findByText(/Media and cache counts can overlap/)
    ).toBeVisible()
  }
)
it('marks growth as new in the header and ranking for a recorded zero previous period', async () => {
  await mountCustomerPage(true, {}, 'admin', 0)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Compare previous period' })
  )
  const ranking = await screen.findByRole('row', { name: /Example #12.*New/ })
  expect(ranking).toBeVisible()
  expect(screen.getByRole('region', { name: 'Usage trend' })).toHaveTextContent(
    'vs. previous period New'
  )
})
it('retries a failed ranking independently of the current summary and trend', async () => {
  await mountCustomerPage(true)
  await screen.findByRole('button', { name: 'Example #12' })
  api.get.mockRejectedValueOnce({
    isAxiosError: true,
    response: { status: 400 },
  })
  fireEvent.click(screen.getByRole('button', { name: /Calls ↓/ }))
  expect(await screen.findByText('Unable to load ranking')).toBeVisible()
  expect(screen.getByText('Usage trend')).toBeVisible()
  api.get.mockClear()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  await screen.findByRole('button', { name: 'Example #12' })
  expect(api.get).toHaveBeenCalledTimes(1)
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/consumption',
    expect.objectContaining({
      params: expect.objectContaining({
        group: 'customer',
        metric: 'calls',
        asc: true,
      }),
    })
  )
})
it('limits per-call usage to calls without a warning about missing token quantities', async () => {
  await mountCustomerPage(
    true,
    {
      mode: 'per_call',
      charge: undefined,
      usage: { rows: 1, calls: 1, pending: 0, missing_usage: 1, values: {} },
    },
    'self'
  )
  expect(
    await screen.findByText('Only calls are counted for per-call billing.')
  ).toBeVisible()
  expect(screen.queryByText(/Only call counts/)).toBeNull()
  expect(screen.queryByLabelText('Usage metric')).toBeNull()
})
it('starts the monthly ranking with the new calendar range and default sort', async () => {
  const switchMonth = await mountCustomerPage(true)
  await screen.findByRole('button', { name: 'Example #12' })
  fireEvent.click(
    screen.getByRole('button', { name: 'Image output tokens 5,200' })
  )
  await screen.findByLabelText('Usage metric')
  api.get.mockClear()
  switchMonth()
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/billing/admin/consumption',
      expect.objectContaining({
        params: expect.objectContaining({
          group: 'customer',
          page: 1,
          metric: 'calls',
          asc: false,
          start: Date.parse('2026-12-01T00:00:00+08:00') / 1000,
          end: Date.parse('2027-01-01T00:00:00+08:00') / 1000,
        }),
      })
    )
  )
})
it('shows the Chinese customer summary with every recorded digit and puts billing gaps near coverage', async () => {
  await mountCustomerPage(
    false,
    {
      usage: { rows: 257510, calls: 257510, pending: 1, values: {} },
      charge: {
        amounts: [
          { currency: 'USD', original: '17025.121168', final: '14715.382842' },
        ],
        missing_original: 4,
        missing_amount: 4,
      },
    },
    'admin',
    undefined,
    'zh'
  )
  const summary = await screen.findByRole('region', { name: '账单汇总' })
  expect(summary).toHaveTextContent(
    /消费金额（折后）.*USD\s*14,715\.382842.*折前金额.*USD\s*17,025\.121168.*调用次数.*257,510/
  )
  expect(
    within(summary).getAllByText('有 4 笔未记录该金额，未计入合计')
  ).toHaveLength(2)
  expect(summary).toHaveTextContent(
    '原件未记录折前金额时，按已记录的消费金额展示。'
  )
  expect(summary).toHaveTextContent(/消费客户数\s*1/)
  expect(summary).not.toHaveTextContent('等待计费结果')
  expect(screen.getAllByText('等待计费结果 1 笔').length).toBeGreaterThan(0)
})
it('identifies the excluded records for each customer amount separately', async () => {
  await mountCustomerPage(false, {
    charge: {
      amounts: [{ currency: 'USD', original: '0.12', final: '0.1' }],
      missing_original: 2,
      missing_amount: 4,
    },
  })
  const summary = await screen.findByRole('region', { name: 'Billing summary' })
  expect(summary).toHaveTextContent(
    /Consumption amount \(after discount\).*Excluded 4 records with no amount.*Amount before discount.*Excluded 2 records with no amount/
  )
  expect(summary).not.toHaveTextContent('Known subtotal')
})

it('shows the same scoped line item count on the single customer statement and export preview', async () => {
  await mountCustomerPage(false, {
    usage: { rows: 6, calls: 5, pending: 0, values: { token_hours: 48 } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'View statement' }))
  const coverage = await screen.findByRole('status')
  expect(coverage).toHaveTextContent(/Calls\s*5.*Statement line items\s*6/)
  expect(coverage).not.toHaveTextContent('Active customers')
  fireEvent.click(
    screen.getByRole('button', { name: 'Export customer statement' })
  )
  const preview = within(await screen.findByRole('alertdialog'))
  expect(await preview.findByText('Statement line items · 6')).toBeVisible()
  expect(preview.getByText(/Customer #12/)).toBeVisible()
})

it('only flags existing records waiting for billing when the selected usage quantity may change', async () => {
  await mountCustomerPage(
    true,
    {
      usage: { rows: 5, calls: 5, pending: 1, values: { prompt_tokens: 1547 } },
    },
    'self'
  )
  const trend = within(
    await screen.findByRole('region', { name: 'Usage trend' })
  )
  expect(screen.queryByText('Awaiting billing results: 1')).toBeNull()
  expect(trend.getByText('Peak published day')).toBeVisible()
  fireEvent.click(trend.getByRole('button', { name: 'Input tokens 1,547' }))
  expect(screen.getByText('Awaiting billing results: 1')).toBeVisible()
  expect(trend.queryByText('Peak published day')).toBeNull()
})

it('keeps the summary-only export preview free of line item claims', async () => {
  await mountCustomerPage(false, {}, 'self')
  fireEvent.click(screen.getByRole('button', { name: 'Download summary only' }))
  const preview = await screen.findByRole('alertdialog', {
    name: 'Download statement summary',
  })
  expect(
    await within(preview).findByText('Statement line items · 5')
  ).toBeVisible()
  expect(preview).toHaveTextContent(
    'If the before-discount amount was not recorded, the recorded consumption amount is shown in its place.'
  )
  expect(preview).not.toHaveTextContent(
    'The CSV includes all matching records across pages.'
  )
})

it('tells the user how to resolve an active export conflict', async () => {
  const showError = vi.spyOn(toast, 'error').mockImplementation(() => '')
  try {
    await mountCustomerPage(false, {}, 'self')
    api.post.mockRejectedValueOnce({
      isAxiosError: true,
      response: { status: 409, data: { code: 'export_user_busy' } },
    })
    fireEvent.click(
      screen.getByRole('button', { name: 'Download summary only' })
    )
    const preview = await screen.findByRole('alertdialog', {
      name: 'Download statement summary',
    })
    const submit = within(preview).getByRole('button', {
      name: 'Confirm export',
    })
    await waitFor(() => expect(submit).toBeEnabled())
    fireEvent.click(submit)
    await waitFor(() =>
      expect(showError).toHaveBeenCalledWith(
        'You already have an active export job. Wait for it to finish or cancel it.'
      )
    )
    expect(preview).toBeVisible()
  } finally {
    showError.mockRestore()
  }
})

it('shows mixed contract discounts only after entering the customer, retaining the selected model and request type', async () => {
  await mountCustomerPage(false)
  const customer = await screen.findByRole('button', { name: 'Example #12' })
  expect(screen.getAllByText(/Token hours 48/).length).toBeGreaterThan(0)
  expect(screen.getAllByText(/Includes cache storage/).length).toBeGreaterThan(
    0
  )
  expect(screen.queryByText(/Contract discount/)).toBeNull()
  expect(screen.queryByText(/Pre-discount amounts exclude/)).toBeNull()
  fireEvent.click(customer)
  expect(await screen.findByText('80% of price / 85% of price')).toBeVisible()
  expect(screen.queryByRole('region', { name: 'Billing summary' })).toBeNull()
  expect(screen.getByText('Partially recorded')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'image-model' }))
  fireEvent.click(await screen.findByRole('button', { name: /Batch requests/ }))
  expect(await screen.findByText('2 batches · 2 requests')).toBeVisible()
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/consumption',
    expect.objectContaining({
      params: expect.objectContaining({
        user_id: 12,
        model: 'image-model',
        group: 'key',
        dispatch: 'batch',
        order: 'amount',
      }),
    })
  )
})
it('shows separate recorded and billed inputs, keeping zeroes in details only', async () => {
  await mountCustomerPage(true)
  const details = await screen.findByRole('button', { name: 'Meter breakdown' })
  expect(screen.queryByRole('option', { name: 'Cache read' })).toBeNull()
  fireEvent.click(details)
  const panel = within(await screen.findByRole('dialog'))
  expect(await panel.findByText(/Input tokens 1,547/)).toBeVisible()
  expect(panel.getByText(/Billed input tokens 779/)).not.toBeVisible()
  fireEvent.click(panel.getByText('Billing components'))
  expect(panel.getByText(/Billed input tokens 779/)).toBeVisible()
  expect(screen.getByText(/Cache read 0/)).toBeVisible()
})
it('ranks by calls across resources and defaults to image tokens before billed images without a download action', async () => {
  await mountCustomerPage(true)
  await screen.findByRole('button', { name: 'Example #12' })
  expect(screen.queryByRole('button', { name: /Export/ })).toBeNull()
  expect(screen.getByLabelText('Usage metric')).toHaveValue('calls')
  fireEvent.click(
    screen.getByRole('button', { name: 'Image output tokens 5,200' })
  )
  const metric = screen.getByLabelText('Usage metric')
  expect(metric).toHaveValue('image_output_tokens')
  expect(screen.getByRole('option', { name: /Audio input/ })).toBeVisible()
  fireEvent.change(metric, { target: { value: 'charged_images' } })
  await waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/billing/admin/consumption',
      expect.objectContaining({
        params: expect.objectContaining({
          group: 'customer',
          metric: 'charged_images',
        }),
      })
    )
  )
  const ranking = within(
    await screen.findByRole('region', { name: 'Usage ranking' })
  )
  expect(ranking.getByRole('columnheader', { name: 'Calls' })).toBeVisible()
  fireEvent.click(await screen.findByRole('button', { name: 'Example #12' }))
  expect(
    await screen.findByRole('button', { name: 'image-model' })
  ).toBeVisible()
  expect(screen.queryByText(/Contract discount/)).toBeNull()
})

it('keeps the selected image metric when drilling from a customer to models', async () => {
  await mountCustomerPage(true)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Image output tokens 5,200' })
  )
  fireEvent.change(screen.getByLabelText('Usage metric'), {
    target: { value: 'charged_images' },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Example #12' }))
  await screen.findByRole('button', { name: 'image-model' })
  expect(screen.getByLabelText('Usage metric')).toHaveValue('charged_images')
  fireEvent.click(screen.getByRole('button', { name: 'Usage details' }))
  const panel = within(await screen.findByRole('dialog'))
  expect(panel.getByText(/2026-12-18.*#12.*image-model/)).toBeVisible()
  expect(panel.getByText(/Billed images 1/)).toBeVisible()
  expect(panel.queryByText(/tokens|Calls|Billing components/i)).toBeNull()
})

it('shows recorded totals for a model with no billed breakdown in my usage', async () => {
  await mountCustomerPage(
    true,
    {
      charge: undefined,
      mode: 'token',
      usage: {
        rows: 35,
        calls: 35,
        pending: 0,
        values: {
          prompt_tokens: 13433,
          completion_tokens: 16256,
          cache_read_tokens: 5120,
          cache_write_tokens: 2048,
        },
      },
    },
    'self'
  )
  const ranking = within(
    await screen.findByRole('region', { name: 'Usage ranking' })
  )
  expect(await ranking.findByText('13,433')).toBeVisible()
  expect(ranking.getByText('16,256')).toBeVisible()
  expect(ranking.queryByText('Other usage')).toBeNull()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Meter breakdown' })
  )
  const panel = within(await screen.findByRole('dialog'))
  expect(await panel.findByText('Input tokens 13,433')).toBeVisible()
  expect(panel.getByText(/2026-12-18.*image-model/)).toBeVisible()
  expect(panel.getByText('Output tokens 16,256')).toBeVisible()
  expect(panel.getByText('Cache read 5,120')).toBeVisible()
  expect(panel.getByText('Cache write 2,048')).toBeVisible()
  expect(panel.queryByText('Billing components')).toBeNull()
  expect(screen.queryByText(/Only call counts/)).toBeNull()
})

it('keeps billed-only history out of resource choices and flags missing consumption quantities', async () => {
  await mountCustomerPage(true, {
    charge: undefined,
    usage: {
      rows: 1,
      calls: 1,
      pending: 0,
      values: { input: 779, image_input: 768, write: 1.6 },
    },
  })
  await screen.findByRole('button', { name: 'Meter breakdown' })
  expect(screen.getByText('Consumption quantities not recorded')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /Image|Cache and storage/ })
  ).toBeNull()
  expect(screen.queryByText(/779|768/)).toBeNull()
})
it('opens storage quantities directly when a published period has no calls', async () => {
  await mountCustomerPage(true, {
    usage: { rows: 2, calls: 0, pending: 0, values: { token_hours: 40 } },
  })
  await screen.findByRole('button', { name: 'Meter breakdown' })
  expect(
    screen.getByRole('button', { name: 'Token hours 40' })
  ).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByRole('button', { name: /Token hours ↓/ })).toBeVisible()
  expect(screen.queryByText(/Includes cache storage|Amount due/)).toBeNull()
})
it('retains sub-centisecond precision for duration details without mixing request quantities', async () => {
  await mountCustomerPage(true, {
    charge: undefined,
    usage: { rows: 1, calls: 1, pending: 0, values: { seconds_micros: 123 } },
  })
  fireEvent.click(
    await screen.findByRole('button', { name: 'Duration (seconds) 0.000123' })
  )
  fireEvent.click(
    await screen.findByRole('button', { name: 'Meter breakdown' })
  )
  const panel = within(await screen.findByRole('dialog'))
  expect(panel.getByText('Duration (seconds) 0.000123')).toBeVisible()
})
it('plots only recorded values, distinguishing partial zero totals from unavailable days and missing upstream reports', () => {
  const usage = { calls: 0, rows: 1, pending: 0, values: {} }
  const days = [1, 2, 3, 4]
  const report = {
    rows: days.map((day) => ({ day, usage })),
    more: false,
    published: 3,
    calendar: days.map((day) => ({
      day,
      status: day === 3 ? ('building' as const) : ('published' as const),
      gap: day === 1,
      restricted: day === 2,
    })),
  }
  expect(daily(report, 'calls')).toEqual([
    { day: 1, partial: true, value: 0 },
    { day: 2, partial: false, value: undefined },
    { day: 3, partial: false, value: undefined },
    { day: 4, partial: false, value: 0 },
  ])
  expect(
    daily(
      {
        ...report,
        rows: [{ day: 4, upstream: { usage, present: false, paired: 0 } }],
      },
      'calls',
      true
    ).at(-1)?.value
  ).toBeUndefined()
})

it.each([false, true])(
  'selects a customer by ID and searches models within that customer (usage=%s)',
  async (usage) => {
    const user = userEvent.setup()
    await mountCustomerPage(usage)
    await screen.findByRole('button', { name: 'Example #12' })
    const customers = screen.getByRole('combobox', { name: 'All customers' })
    await user.click(customers)
    expect(customers).toHaveAttribute('aria-expanded', 'true')
    expect(
      await screen.findByRole('option', { name: 'Example #12' })
    ).toBeVisible()
    api.get.mockResolvedValueOnce({
      data: {
        success: true,
        data: { items: [{ id: 19, username: 'Dana' }], total: 1 },
      },
    })
    await user.type(screen.getByPlaceholderText('Customer name or ID'), '#19')
    await user.click(await screen.findByRole('option', { name: 'Dana #19' }))
    expect(api.get).toHaveBeenCalledWith(
      expect.stringContaining('/api/user/search?keyword=19&')
    )
    await user.click(screen.getByRole('combobox', { name: 'All models' }))
    const input = await screen.findByPlaceholderText('Search models')
    await user.type(input, 'missing')
    expect(await screen.findByText('No results')).toBeVisible()
    await user.clear(input)
    await user.type(input, 'IMAGE')
    expect(
      await screen.findByRole('option', { name: 'image-model' })
    ).toBeVisible()
    await user.keyboard('{ArrowDown}{Enter}')
    const model = await screen.findByRole('combobox', { name: 'image-model' })
    expect(model).toHaveAttribute('aria-expanded', 'false')
    expect(api.get).toHaveBeenCalledWith(
      '/api/billing/admin/consumption',
      expect.objectContaining({
        params: expect.objectContaining({
          user_id: 19,
          model: 'image-model',
          group: 'total',
        }),
      })
    )
    await user.click(screen.getByRole('combobox', { name: 'Dana #19' }))
    await user.click(
      await screen.findByRole('option', { name: 'All customers' })
    )
    expect(screen.getByRole('combobox', { name: 'image-model' })).toBeVisible()
    expect(api.get).toHaveBeenCalledWith(
      '/api/billing/admin/consumption',
      expect.objectContaining({
        params: expect.objectContaining({
          user_id: undefined,
          model: 'image-model',
          group: 'total',
        }),
      })
    )
  }
)

it('finds a model past the first page of my usage without requesting customer data', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(true, {}, 'self')
  await screen.findByRole('button', { name: 'Meter breakdown' })
  expect(screen.queryByRole('combobox', { name: 'All customers' })).toBeNull()
  api.get
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { version: 'v1', rows: [{ model: 'first' }], more: true },
      },
    })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { version: 'v1', rows: [{ model: 'second' }], more: false },
      },
    })
  await user.click(screen.getByRole('combobox', { name: 'All models' }))
  await user.type(await screen.findByPlaceholderText('Search models'), 'econd')
  await user.click(await screen.findByRole('option', { name: 'second' }))
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/consumption',
    expect.objectContaining({
      params: expect.objectContaining({
        group: 'model',
        version: 'v1',
        page: 2,
      }),
    })
  )
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/consumption',
    expect.objectContaining({
      params: expect.objectContaining({ group: 'total', model: 'second' }),
    })
  )
})

it('restarts the model list after a report revision without mixing pages', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(false, {}, 'self')
  await screen.findByRole('region', { name: 'Billing summary' })
  api.get
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { version: 'v1', rows: [{ model: 'outdated' }], more: true },
      },
    })
    .mockRejectedValueOnce({ isAxiosError: true, response: { status: 409 } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { version: 'v2', rows: [{ model: 'current' }], more: false },
      },
    })
  await user.click(screen.getByRole('combobox', { name: 'All models' }))
  expect(await screen.findByRole('option', { name: 'outdated' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Show more' }))
  expect(await screen.findByRole('option', { name: 'current' })).toBeVisible()
  expect(screen.queryByRole('option', { name: 'outdated' })).toBeNull()
})

it('drops the previous customer’s key and app when switching customers from a statement', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(false)
  await user.click(await screen.findByRole('button', { name: 'Example #12' }))
  await user.click(screen.getByRole('combobox', { name: 'All API Keys' }))
  await user.click(await screen.findByRole('option', { name: 'design #7' }))
  const customer = screen.getByRole('combobox', { name: 'Example #12' })
  await user.click(customer)
  expect(
    await screen.findByRole('option', { name: 'Example #12' })
  ).toHaveAttribute('aria-selected', 'true')
  api.get.mockResolvedValueOnce({
    data: {
      success: true,
      data: { items: [{ id: 33, display_name: 'Studio' }], total: 1 },
    },
  })
  await user.type(screen.getByPlaceholderText('Customer name or ID'), 'Studio')
  await user.click(await screen.findByRole('option', { name: 'Studio #33' }))
  expect(screen.getByRole('combobox', { name: 'All API Keys' })).toBeVisible()
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/admin/consumption',
    expect.objectContaining({
      params: expect.objectContaining({
        user_id: 33,
        group: 'total',
        app_id: undefined,
        token_id: undefined,
        token_name: undefined,
      }),
    })
  )
})

it('retries a failed model list and discards the search on Escape without changing my bill', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(false, {}, 'self')
  await screen.findByRole('region', { name: 'Billing summary' })
  api.get.mockRejectedValueOnce(new Error())
  const trigger = screen.getByRole('combobox', { name: 'All models' })
  await user.click(trigger)
  expect(await screen.findByText('Unable to load consumption')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByRole('option', { name: 'image-model' })
  ).toBeVisible()
  await user.type(screen.getByPlaceholderText('Search models'), 'missing')
  await user.keyboard('{Escape}')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  await user.click(trigger)
  expect(await screen.findByPlaceholderText('Search models')).toHaveValue('')
  expect(
    await screen.findByRole('option', { name: 'image-model' })
  ).toBeVisible()
})

it('loads the API key filter on demand and opens the existing scoped statement with the selected key identity', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(false, {}, 'self')
  await screen.findByRole('region', { name: 'Billing summary' })
  expect(api.get).not.toHaveBeenCalledWith(
    expect.anything(),
    expect.objectContaining({
      params: expect.objectContaining({ group: 'key' }),
    })
  )
  await user.click(screen.getByRole('combobox', { name: 'All API Keys' }))
  await user.type(await screen.findByPlaceholderText('Search...'), '#7')
  await user.click(await screen.findByRole('option', { name: 'design #7' }))
  const selected = await screen.findByRole('combobox', { name: 'design #7' })
  expect(selected).toHaveAttribute('aria-expanded', 'false')
  expect(screen.queryByRole('region', { name: 'Billing summary' })).toBeNull()
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/consumption',
    expect.objectContaining({
      params: expect.objectContaining({
        app_id: 5,
        token_id: 7,
        token_name: 'design',
        group: 'total',
      }),
    })
  )
  await user.click(selected)
  await user.click(await screen.findByRole('option', { name: 'All API Keys' }))
  expect(
    await screen.findByRole('region', { name: 'Billing summary' })
  ).toBeVisible()
})

it('switches the customer bill to a model breakdown without selecting a customer or enabling key grouping', async () => {
  await mountCustomerPage(false)
  const overview = within(
    await screen.findByRole('region', { name: 'Charge breakdown' })
  )
  fireEvent.click(overview.getByRole('button', { name: 'By model' }))
  expect(
    await overview.findByRole('button', { name: 'image-model' })
  ).toBeVisible()
  expect(overview.queryByRole('button', { name: 'By API key' })).toBeNull()
  expect(overview.getByRole('button', { name: 'By model' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(overview.queryByRole('button', { name: 'View statement' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Export details' })).toBeVisible()
})

it('lets keyboard users select a day in the overview chart and clear it from the ranking', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(true)
  const trend = within(
    await screen.findByRole('region', { name: 'Usage trend' })
  )
  const day = await trend.findByRole('button', { name: '2026-12-18 · 5' })
  day.focus()
  await user.keyboard('{Enter}')
  expect(day).toHaveAttribute('aria-pressed', 'true')
  const ranking = within(
    await screen.findByRole('region', { name: 'Usage ranking' })
  )
  await user.click(
    ranking.getByRole('button', { name: /2026-12-18.*Calls.*5.*×/ })
  )
  expect(day).toHaveAttribute('aria-pressed', 'false')
})

it('shows long model names with labeled values and actions instead of a wide table on mobile', async () => {
  vi.stubGlobal('innerWidth', 390)
  try {
    const model =
      'long-model-name-without-a-space-that-needs-to-wrap-on-a-phone'
    await mountCustomerPage(false, { model }, 'self')
    const breakdown = within(
      await screen.findByRole('region', { name: 'Charge breakdown' })
    )
    expect(await breakdown.findByRole('button', { name: model })).toBeVisible()
    expect(breakdown.queryByRole('table')).toBeNull()
    expect(
      breakdown.getByText('Share of consumption amount', { selector: 'dt' })
    ).toBeVisible()
    expect(breakdown.getByRole('button', { name: 'Line items' })).toBeVisible()
  } finally {
    vi.unstubAllGlobals()
  }
})

it.each([false, true])(
  'requires Root confirmation before rebuilding a single published day (usage %s)',
  async (usage) => {
    user.role = 100
    try {
      api.post.mockReset().mockResolvedValue({
        data: { success: true, data: { rebuild_id: 22 } },
      })
      await mountCustomerPage(usage)
      fireEvent.click(await screen.findByText(/Published 1 \/ 1 Days/))
      const button = screen.getByRole('button', {
        name: '2026-12-18 · Published',
      })
      fireEvent.click(button)
      const confirm = await screen.findByRole('alertdialog')
      expect(confirm).toHaveTextContent(
        'Rebuild reports for 2026-12-18 (Beijing time)?'
      )
      expect(confirm).toHaveTextContent('all customer bills')
      fireEvent.click(within(confirm).getByRole('button', { name: 'Cancel' }))
      expect(api.post).not.toHaveBeenCalled()
      fireEvent.click(button)
      const date = Date.parse('2026-12-18T00:00:00+08:00') / 1000
      api.get.mockResolvedValue({
        data: {
          success: true,
          data: {
            calendar: [
              { day: date, status: 'building', rebuild_status: 'queued' },
            ],
            published: 0,
            more: false,
            rows: [],
          },
        },
      })
      fireEvent.click(
        within(await screen.findByRole('alertdialog')).getByRole('button', {
          name: 'Confirm rebuild',
        })
      )
      expect(
        await screen.findByText('2026-12-18 · Rebuild queued')
      ).toBeVisible()
      expect(api.post).toHaveBeenCalledTimes(1)
      expect(api.post).toHaveBeenCalledWith(
        '/api/billing/admin/reports/rebuild',
        { date: '2026-12-18' }
      )
      expect(screen.queryByTitle('Rebuild daily reports')).toBeNull()
    } finally {
      user.role = 10
    }
  }
)

it('keeps a Root account’s personal coverage read-only', async () => {
  user.role = 100
  try {
    await mountCustomerPage(false, {}, 'self')
    fireEvent.click(await screen.findByText(/Published 1 \/ 1 Days/))
    expect(screen.getByText('2026-12-18 · Published')).toBeVisible()
    expect(screen.queryByTitle('Rebuild daily reports')).toBeNull()
  } finally {
    user.role = 10
  }
})

it('confirms a partial customer statement and saves the selected columns', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en } })
  const day = Date.parse('2026-11-04T00:00:00+08:00') / 1000
  api.get.mockResolvedValue({
    data: {
      success: true,
      data: {
        calendar: [{ day, status: 'published' }],
        published: 1,
        snapshot: 'statement-pin',
        rows: [{ usage: { rows: 1, calls: 1, pending: 0, values: {} } }],
        more: false,
      },
    },
  })
  api.post.mockClear().mockResolvedValue({
    data: { success: true, data: { job_id: 'statement-job' } },
  })
  const u = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <ConsumptionPage
          view='self'
          period='month'
          date='2026-11-04'
          onChange={vi.fn()}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await u.click(
    await screen.findByRole('button', { name: 'Export customer statement' })
  )
  const dialog = screen.getByRole('alertdialog')
  await u.click(await within(dialog).findByText(/Choose columns/))
  const expression = within(dialog).getByRole('checkbox', {
    name: 'Price expression',
  })
  expect(expression).toBeChecked()
  await u.click(expression)
  await u.click(
    within(dialog).getByRole('button', { name: 'Export 2026-11-04' })
  )
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/billing/consumption/exports',
      { summary_columns: [], detail_columns: [], coverage: 'published' },
      expect.objectContaining({
        params: expect.objectContaining({
          snapshot: 'statement-pin',
          format: 'statement',
        }),
      })
    )
  )
})

it('always includes customer identity when exporting all customers and submits the chosen details', async () => {
  const user = userEvent.setup()
  await mountCustomerPage(false)
  api.post.mockClear().mockResolvedValue({
    data: { success: true, data: { job_id: 'all-customers' } },
  })
  await user.click(
    await screen.findByRole('button', { name: 'Export details' })
  )
  const dialog = within(screen.getByRole('alertdialog'))
  await user.click(await dialog.findByText(/Choose columns/))
  expect(dialog.getByText('Customer ID')).toBeVisible()
  expect(dialog.queryByRole('checkbox', { name: 'Customer ID' })).toBeNull()
  await user.click(
    dialog.getByRole('button', { name: 'Essential columns only' })
  )
  await user.click(
    dialog.getByText('Recorded usage (Token)', { selector: 'summary' })
  )
  await user.click(dialog.getByRole('checkbox', { name: 'Cache read' }))
  await user.click(dialog.getByRole('button', { name: 'Confirm export' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/billing/admin/consumption/exports',
      { detail_columns: ['cache_read'] },
      expect.objectContaining({
        params: expect.objectContaining({ format: 'detail', group: 'detail' }),
      })
    )
  )
})
