import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  fireEvent,
  render,
  screen,
  cleanup,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'

import { AdminBillingReconciliation } from '../../admin-billing-reconciliation'
import type { CustomerExportJobView } from '../../export-api'
import { MyBilling } from '../../my-billing'
import type {
  AdminBillingSearch,
  BillingEnvelope,
  CustomerStatement,
} from '../../types'
import { CustomerStatementView } from '../customer-statement'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn(), post: vi.fn() } }))
vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

const period = { start_timestamp: 1788192000, end_timestamp: 1790783999 }
const exportDays = [
  {
    date: '2026-09-05',
    start_timestamp: period.start_timestamp + 4 * 86400,
    end_timestamp: period.start_timestamp + 5 * 86400,
    incomplete: true,
  },
  {
    date: '2026-09-03',
    start_timestamp: period.start_timestamp + 2 * 86400,
    end_timestamp: period.start_timestamp + 3 * 86400,
  },
]
const usage = {
  requests: 2,
  billable_calls: 0,
  refunded_calls: 0,
  input_tokens: 1000,
  cache_read_tokens: 900,
  cache_write_tokens: 0,
  output_tokens: 20,
  gross_quota: 100,
  refund_quota: 180,
  net_quota: -80,
}
function statementEnvelope(): BillingEnvelope<CustomerStatement> {
  return {
    period: {
      ...period,
      period_start: period.start_timestamp,
      timezone: 'Asia/Shanghai',
    },
    generated_at: 1789488000,
    data_version: period.end_timestamp,
    data_source: 'main_database+log_database',
    filters: {},
    result: {
      recorded_original_amounts: true,
      user_id: 7,
      username: 'customer',
      display_name: '',
      dimension: 'api_key',
      current_balance: 123,
      summary: { ...usage },
      original_quota: -100,
      discount_quota: -20,
      data_quality: { status: 'partial', input_tokens_unavailable_requests: 1 },
      groups: [
        {
          id: 4,
          name: 'key-a',
          usage,
          original_quota: -100,
          discount_quota: -20,
          models: [
            {
              model_name: 'public-a',
              billing_mode: 'token',
              usage,
              original_quota: -100,
              discount_ratio: 1,
              contract_discount_ratio: 0.8,
              price_versions: 1,
              detail_filter: { ...period, token_id: 4 },
            },
          ],
        },
      ],
    },
  }
}
const clients: QueryClient[] = []
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  vi.clearAllMocks()
  vi.mocked(api.get).mockReset()
})

function MyBillingWithFilter() {
  const [modelKeyId, setModelKeyId] = useState<number>()
  return (
    <MyBilling
      month='2026-09'
      onMonthChange={vi.fn()}
      modelKeyId={modelKeyId}
      onModelKeyChange={setModelKeyId}
    />
  )
}

function AdminBillingWithSnapshot(props: {
  userId: number
  reportVersion: string
}) {
  const [search, setSearch] = useState<AdminBillingSearch>({
    userId: props.userId,
    month: '2026-09',
    reportVersion: props.reportVersion,
  })
  return (
    <AdminBillingReconciliation
      search={search}
      onSearchChange={(patch) =>
        setSearch((current) => ({ ...current, ...patch }))
      }
    />
  )
}

async function mount(
  options: {
    client?: QueryClient
    envelope?: BillingEnvelope<CustomerStatement>
    isAdmin?: boolean
    userId?: number
    selfPage?: boolean
    language?: string
    reportVersion?: string
  } = {}
) {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({
    lng: options.language ?? 'en',
    nsSeparator: false,
    resources: { en: { translation: {} }, zh },
  })
  const client =
    options.client ??
    new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
  clients.push(client)
  if (options.envelope) {
    client.setQueryData(
      [
        'billing-customer-reconciliation',
        options.isAdmin === true,
        options.userId,
        'api_key',
        period.start_timestamp,
        period.end_timestamp,
        null, // No selected statement version.
      ],
      options.envelope
    )
  }
  const queuedExport: CustomerExportJobView = {
    job_id: 'cex_test',
    user_id: options.isAdmin ? 1 : 7,
    target_user_id: options.userId ?? 7,
    job_type: 'statement_summary',
    status: 'queued',
    filters: { ...period, timezone: 'Asia/Shanghai', field_version: 21 },
    progress: { scanned: 0, matched: 0, written: 0, files: 0 },
    cancel_requested: false,
    created_at: period.start_timestamp,
  }
  vi.mocked(api.post).mockResolvedValue({
    data: { success: true, data: queuedExport },
  })
  let page = (
    <CustomerStatementView
      isAdmin={options.isAdmin === true}
      userId={options.userId}
      dimension='api_key'
      period={period}
      onDimensionChange={vi.fn()}
    />
  )
  if (options.selfPage) page = <MyBillingWithFilter />
  if (options.reportVersion && options.userId != null) {
    page = (
      <AdminBillingWithSnapshot
        userId={options.userId}
        reportVersion={options.reportVersion}
      />
    )
  }
  const view = render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>{page}</QueryClientProvider>
    </I18nextProvider>
  )
  return { view, i18n, client, queuedExport }
}

async function selectExportContent(drawer: HTMLElement, label: string) {
  await userEvent.click(
    within(drawer).getByRole('combobox', { name: 'Export content' })
  )
  await userEvent.click(await screen.findByRole('option', { name: label }))
}

async function openExportDrawer(content?: string) {
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export and download' }))
  const drawer = await screen.findByRole('dialog', {
    name: 'Export and download',
  })
  if (content) await selectExportContent(drawer, content)
  return drawer
}

const reportChanged = {
  success: false,
  message: 'This billing report has changed. Refresh the report and try again.',
  message_key:
    'This billing report has changed. Refresh the report and try again.',
}

type SummaryRequest = { report_version?: string; dimension: string }
function mockSummary(
  respond: (
    params: SummaryRequest
  ) =>
    | { success: boolean; message: string; message_key?: string }
    | BillingEnvelope<CustomerStatement>
) {
  const requests: SummaryRequest[] = []
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url !== '/api/billing/admin/customer-summary') {
      return { data: { success: true, data: { versions: [], items: [] } } }
    }
    const params = config?.params as SummaryRequest
    requests.push(params)
    const result = respond(params)
    return {
      data: 'success' in result ? result : { success: true, data: result },
    }
  })
  return requests
}

it('recovers an expired list snapshot once and exports only the newly loaded report', async () => {
  const latest = statementEnvelope()
  latest.billing_report = {
    version: 'current',
    published_days: 30,
    expected_days: 30,
    as_of: period.end_timestamp,
  }
  const requests = mockSummary((params) =>
    params.report_version ? reportChanged : latest
  )
  await mount({
    envelope: statementEnvelope(),
    isAdmin: true,
    userId: 7,
    reportVersion: 'expired',
  })
  expect(await screen.findByText(/30 of 30 days published/)).toBeVisible()
  const scope = { ...period, user_id: 7, dimension: 'api_key' }
  expect(requests).toEqual([
    expect.objectContaining({ ...scope, report_version: 'expired' }),
    expect.objectContaining(scope),
  ])
  expect(requests[1]).not.toHaveProperty('report_version')
  expect(toast.info).toHaveBeenCalledTimes(1)
  expect(screen.queryByRole('button', { name: 'View latest bill' })).toBeNull()
  expect(api.post).not.toHaveBeenCalled()
  const drawer = await openExportDrawer('Statement summary')
  await userEvent.click(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/billing/admin/customer-exports',
    expect.objectContaining({ report_version: 'current' }),
    { params: { user_id: 7 } }
  )
})

it('asks before replacing a bill already displayed when a background refresh finds a new report', async () => {
  let expired = false
  const requests = mockSummary((params) =>
    expired && params.report_version ? reportChanged : statementEnvelope()
  )
  const { client } = await mount({
    isAdmin: true,
    userId: 7,
    reportVersion: 'original',
    language: 'zh',
  })
  expect(await screen.findByText('public-a')).toBeVisible()
  expired = true
  await act(async () => {
    await client.refetchQueries({
      queryKey: ['billing-customer-reconciliation'],
    })
  })
  expect(
    await screen.findByText('这份账单日报已更新，请刷新报表后重试。')
  ).toBeVisible()
  expect(requests.map((r) => r.report_version)).toEqual([
    'original',
    'original',
  ])
  expect(screen.queryByRole('button', { name: '重试' })).toBeNull()
  await userEvent.click(screen.getByRole('button', { name: '查看最新账单' }))
  expect(await screen.findByText('public-a')).toBeVisible()
  expect(requests.map((r) => r.report_version)).toEqual([
    'original',
    'original',
    undefined,
  ])
})

it('keeps the reviewed snapshot across dimension changes until the administrator selects the latest bill', async () => {
  const requests = mockSummary((params) =>
    params.dimension === 'channel' && params.report_version
      ? reportChanged
      : statementEnvelope()
  )
  const { client } = await mount({
    isAdmin: true,
    userId: 7,
    reportVersion: 'original',
  })
  await screen.findByText('public-a')
  client.setQueryData(
    [
      'billing-customer-reconciliation',
      true,
      7,
      'api_key',
      period.start_timestamp,
      period.end_timestamp,
      null,
    ],
    statementEnvelope()
  )
  const switchTo = async (name: string) => {
    await userEvent.click(
      screen.getByRole('combobox', { name: 'Aggregation dimension' })
    )
    await userEvent.click(await screen.findByRole('option', { name }))
  }
  await switchTo('Channel')
  expect(await screen.findByText(reportChanged.message)).toBeVisible()
  expect(requests.map((r) => r.report_version)).toEqual([
    'original',
    'original',
  ])
  await userEvent.click(
    screen.getByRole('button', { name: 'View latest bill' })
  )
  await screen.findByText('Billing by channel')
  await switchTo('API Key')
  await screen.findByText('Billing by API Key')
  expect(requests.slice(2).map((r) => [r.dimension, r.report_version])).toEqual(
    [
      ['channel', undefined],
      ['api_key', undefined],
    ]
  )
})

it('keeps the selected snapshot on unrelated errors and retries it explicitly', async () => {
  const requests = mockSummary(() => ({
    success: false,
    message: 'Report unavailable',
  }))
  await mount({ isAdmin: true, userId: 7, reportVersion: 'original' })
  expect(await screen.findByText('Report unavailable')).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(requests.map((r) => r.report_version)).toEqual([
    'original',
    'original',
  ])
  expect(toast.info).not.toHaveBeenCalled()
})

it('switches a pinned customer bill to fresh coverage, totals, detail links, and exports', async () => {
  const old = statementEnvelope()
  old.billing_report = {
    version: 'report-before-rebuild',
    published_days: 29,
    expected_days: 30,
    missing_days: ['2026-09-10'],
    as_of: period.end_timestamp,
  }
  const latest = statementEnvelope()
  latest.billing_report = {
    version: 'report-after-rebuild',
    published_days: 30,
    expected_days: 30,
    as_of: period.end_timestamp,
  }
  latest.result.summary = {
    ...usage,
    gross_quota: 1_000_000,
    refund_quota: 0,
    net_quota: 1_000_000,
  }
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/billing/admin/customer-summary') {
      const params = config?.params as { report_version?: string } | undefined
      return {
        data: {
          success: true,
          data: params?.report_version ? old : latest,
        },
      }
    }
    return { data: { success: true, data: { versions: [], items: [] } } }
  })
  await mount({
    envelope: old,
    isAdmin: true,
    userId: 7,
    reportVersion: old.billing_report.version,
  })

  expect(
    await screen.findByText('Current snapshot does not cover · 2026-09-10')
  ).toBeVisible()
  expect(screen.getAllByText('-$0.00016').length).toBeGreaterThan(0)
  const detailVersion = () => {
    const modelBill = screen.getByRole('region', { name: 'Model billing' })
    const href = within(modelBill)
      .getByRole('button', { name: 'View details' })
      .getAttribute('href')
    return new URL(href ?? '', 'http://localhost').searchParams.get(
      'billingReportVersion'
    )
  }
  expect(detailVersion()).toBe(old.billing_report.version)

  await userEvent.click(
    screen.getByRole('button', { name: 'View latest bill' })
  )

  expect(await screen.findByText(/30 of 30 days published/)).toBeVisible()
  expect(screen.getAllByText('$2').length).toBeGreaterThan(0)
  expect(
    screen.queryByText('Current snapshot does not cover · 2026-09-10')
  ).toBeNull()
  expect(detailVersion()).toBe(latest.billing_report.version)
  expect(api.get).toHaveBeenCalledWith('/api/billing/admin/customer-summary', {
    params: {
      ...period,
      user_id: 7,
      dimension: 'api_key',
      include_pending_refunds: true,
      version: undefined,
    },
  })

  const drawer = await openExportDrawer('Statement summary')
  await userEvent.click(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/billing/admin/customer-exports',
    expect.objectContaining({ report_version: latest.billing_report.version }),
    { params: { user_id: 7 } }
  )
})

it('submits a server-side statement export with the frozen month and language', async () => {
  await mount({ envelope: statementEnvelope() })
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export and download' }))
  expect(api.post).not.toHaveBeenCalled()
  await selectExportContent(
    screen.getByRole('dialog', { name: 'Export and download' }),
    'Statement summary'
  )
  const exportCSV = await screen.findByRole('button', { name: 'Export CSV' })
  await user.click(exportCSV)
  await vi.waitFor(() => expect(api.post).toHaveBeenCalled())
  expect(api.post).toHaveBeenCalledWith('/api/billing/exports', {
    job_type: 'statement_summary',
    start_timestamp: period.start_timestamp,
    end_timestamp: period.end_timestamp + 1,
    language: 'zh',
  })
  expect(
    screen.getByRole('dialog', { name: 'Export and download' })
  ).toBeVisible()
})

it('keeps a billing date HTTP 500 inside the drawer and retries without submitting an export', async () => {
  const navigate = vi.fn()
  const envelope = statementEnvelope()
  envelope.billing_report = {
    version: 'selected-month',
    published_days: 2,
    expected_days: 30,
    as_of: period.end_timestamp,
  }
  let unavailable = true
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url.endsWith('detail-export-days')) {
      if (unavailable) {
        throw Object.assign(new Error('Timeout'), { status: 500 })
      }
      return { data: { success: true, data: { days: exportDays } } }
    }
    return { data: { success: true, data: { versions: [], items: [] } } }
  })
  await mount({
    client: createAppQueryClient(navigate),
    envelope,
    isAdmin: true,
    userId: 7,
  })
  const content = within(await openExportDrawer())
  expect(
    await content.findByText('Unable to load billing dates.')
  ).toBeVisible()
  expect(navigate).not.toHaveBeenCalled()
  expect(toast.error).not.toHaveBeenCalled()
  const submit = content.getByRole('button', { name: 'Export CSV' })
  expect(submit).toBeDisabled()
  unavailable = false
  await userEvent.click(content.getByRole('button', { name: 'Retry' }))
  await vi.waitFor(() => expect(submit).toBeEnabled())
  expect(content.getByRole('combobox', { name: 'Billing date' })).toHaveValue(
    '2026-09-05'
  )
  expect(api.post).not.toHaveBeenCalled()
})

it.each([false, true])(
  'submits one whole-month detail export for admin=%s',
  async (isAdmin) => {
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url.endsWith('detail-export-days')) {
        throw new Error('Daily date picker is unavailable')
      }
      const data = url.endsWith('version-month-status')
        ? { versions: [] }
        : { items: [], total: 0 }
      return { data: { success: true, data } }
    })
    const envelope = statementEnvelope()
    envelope.billing_report = {
      version: 'frozen-month',
      published_days: 29,
      expected_days: 30,
      missing_days: ['2026-09-10'],
      as_of: period.end_timestamp,
    }
    await mount({ envelope, isAdmin, userId: isAdmin ? 7 : undefined })
    const drawer = await openExportDrawer()
    const content = within(drawer)
    await userEvent.click(content.getByRole('tab', { name: 'Entire month' }))
    expect(content.queryByRole('combobox', { name: 'Billing date' })).toBeNull()
    expect(content.getByText(/29 of 30 days published/)).toBeVisible()
    const submit = content.getByRole('button', { name: 'Export CSV' })
    expect(submit).toBeEnabled()
    await userEvent.click(submit)
    const payload = {
      job_type: 'statement_details',
      start_timestamp: period.start_timestamp,
      end_timestamp: period.end_timestamp + 1,
      report_version: 'frozen-month',
      confirm_existing: true,
      language: 'zh',
    }
    await vi.waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    if (isAdmin) {
      expect(api.post).toHaveBeenCalledWith(
        '/api/billing/admin/customer-exports',
        payload,
        { params: { user_id: 7 } }
      )
    } else {
      expect(api.post).toHaveBeenCalledWith('/api/billing/exports', payload)
    }
  }
)

it('uses the shared drawer and submits admin exports for the selected customer', async () => {
  await mount({ envelope: statementEnvelope(), isAdmin: true, userId: 7 })
  const drawer = await openExportDrawer('Statement summary')
  expect(within(drawer).getByText('customer · #7')).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
  fireEvent.click(within(drawer).getByRole('button', { name: 'Export CSV' }))
  await vi.waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/billing/admin/customer-exports',
      {
        job_type: 'statement_summary',
        start_timestamp: period.start_timestamp,
        end_timestamp: period.end_timestamp + 1,
        language: 'zh',
      },
      { params: { user_id: 7 } }
    )
  )
  expect(
    await within(drawer).findByRole('heading', { name: 'This export' })
  ).toBeVisible()
  const user = userEvent.setup()
  await user.click(
    within(drawer).getByRole('combobox', { name: 'Export content' })
  )
  await user.click(await screen.findByRole('option', { name: 'Usage records' }))
  await user.click(within(drawer).getByRole('button', { name: 'Export CSV' }))
  await vi.waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/billing/admin/customer-exports',
      expect.objectContaining({ job_type: 'usage_logs' }),
      { params: { user_id: 7 } }
    )
  )
})

it('does not offer usage-record export for the customer view', async () => {
  await mount({ envelope: statementEnvelope() })
  const drawer = await openExportDrawer()
  await userEvent.click(
    within(drawer).getByRole('combobox', { name: 'Export content' })
  )
  expect(
    await screen.findByRole('option', { name: 'Statement summary' })
  ).toBeVisible()
  expect(screen.queryByRole('option', { name: 'Usage records' })).toBeNull()
})

it('groups month and export controls with the My billing heading and status above the totals', async () => {
  vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      data: { versions: [] },
    },
  })
  const envelope = {
    ...statementEnvelope(),
    billing_report: {
      version: 'report-september',
      published_days: 29,
      incomplete_days: 1,
      expected_days: 30,
      estimated: true,
      as_of: period.end_timestamp,
    },
  }
  await mount({ envelope, selfPage: true })

  const heading = screen.getByRole('heading', {
    name: /^My billing$/,
  })
  const header = heading.closest('header')
  if (!header) throw new Error('Missing billing header')
  const pageHeader = within(header)
  expect(pageHeader.getByLabelText('Billing month')).toBeTruthy()
  expect(
    pageHeader.getByRole('button', { name: 'Export and download' })
  ).toBeTruthy()
  expect(pageHeader.queryByRole('button', { name: 'Export jobs' })).toBeNull()
  expect(
    await pageHeader.findByRole('button', { name: /Version history/ })
  ).toBeTruthy()
  expect(pageHeader.getByText('Database authoritative')).toBeTruthy()
  expect(
    pageHeader.getByText(
      /Partial data.*29 of 30 days published.*Days with incomplete data · 1/
    )
  ).toBeTruthy()
  expect(pageHeader.getByText('Incomplete usage details')).toBeTruthy()
  expect(pageHeader.getByText(/^Data as of/)).toBeTruthy()
  expect(pageHeader.queryByText(/Estimated usage or pricing/)).toBeNull()
  expect(pageHeader.queryByText('Current balance')).toBeNull()

  const historyButton = await pageHeader.findByRole('button', {
    name: 'Version history (0)',
  })
  const user = userEvent.setup()
  await user.click(historyButton)
  const history = screen.getByRole('dialog', { name: 'Version history' })
  expect(within(history).getByText('No version history')).toBeVisible()
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog', { name: 'Version history' })).toBeNull()
  expect(historyButton).toHaveFocus()
})

it('keeps the net charge visible when an older server supplies reverse-calculated amounts', async () => {
  const envelope = statementEnvelope()
  Object.assign(envelope.result, { recorded_original_amounts: undefined })
  await mount({ envelope, selfPage: true })

  expect(screen.getAllByText('Not recorded').length).toBeGreaterThanOrEqual(2)
  expect(screen.queryByText('-$0.0002')).toBeNull()
  expect(screen.getAllByText('-$0.00016').length).toBeGreaterThan(0)
  const modelBill = screen.getByRole('region', { name: 'Model billing' })
  expect(
    within(modelBill).queryByRole('columnheader', { name: 'List price' })
  ).toBeNull()
  expect(
    within(modelBill).getByRole('columnheader', { name: 'Net settled amount' })
  ).toBeVisible()
  const summary = within(
    screen.getByRole('table', { name: 'Billing by API Key' })
  )
  const total = within(summary.getByRole('row', { name: /^Total/ }))
  expect(total.getAllByRole('cell', { name: 'Not recorded' })).toHaveLength(2)
  expect(total.getByRole('cell', { name: '-$0.00016' })).toBeVisible()
})

it('shows historical contract and group discounts per model even without recorded prices', async () => {
  const envelope = statementEnvelope()
  envelope.result.recorded_original_amounts = undefined
  const models = envelope.result.groups[0].models
  models[0].discount_ratio = 0.5
  models.push({
    ...models[0],
    model_name: 'public-b',
    multiple_contract_discounts: true,
    discount_ratio: undefined,
  })
  await mount({ envelope, selfPage: true, language: 'zh' })

  const modelBill = within(screen.getByRole('region', { name: '模型账单' }))
  expect(
    modelBill.getByRole('columnheader', { name: '合同折扣' })
  ).toBeVisible()
  expect(
    modelBill.getByRole('columnheader', { name: '分组折扣/倍率' })
  ).toBeVisible()
  const single = within(modelBill.getByRole('row', { name: /public-a/ }))
  expect(single.getByRole('cell', { name: /8折.*×0.8/ })).toBeVisible()
  expect(single.getByRole('cell', { name: /5折.*×0.5/ })).toBeVisible()
  const mixed = within(modelBill.getByRole('row', { name: /public-b/ }))
  expect(mixed.getByRole('cell', { name: '多种折扣' })).toBeVisible()
  expect(mixed.getByRole('cell', { name: '未记录' })).toBeVisible()
})

it('switches model billing from the API key name or any cell in its row', async () => {
  const envelope = statementEnvelope()
  const group = envelope.result.groups[0]
  envelope.result.groups.push({
    ...group,
    id: 5,
    name: 'key-b',
    models: [{ ...group.models[0], model_name: 'public-b' }],
  })
  await mount({ envelope, selfPage: true })
  const user = userEvent.setup()
  const modelBill = screen.getByRole('region', { name: 'Model billing' })
  expect(within(modelBill).getByText('public-a')).toBeVisible()
  expect(within(modelBill).getByText('public-b')).toBeVisible()

  const summary = within(
    screen.getByRole('table', { name: 'Billing by API Key' })
  )
  expect(summary.queryByRole('columnheader', { name: 'Actions' })).toBeNull()
  const trigger = summary.getByRole('button', { name: 'key-a #4' })
  expect(trigger).toHaveAttribute('aria-pressed', 'false')
  trigger.focus()
  await user.keyboard('{Enter}')

  expect(screen.queryByRole('dialog')).toBeNull()
  expect(trigger).toHaveAttribute('aria-pressed', 'true')
  const modelHeading = within(modelBill).getByRole('heading')
  expect(modelHeading).toHaveFocus()
  const headingRow = modelHeading.parentElement
  if (!headingRow) throw new Error('Missing model billing heading row')
  expect(headingRow).toHaveClass('flex', 'flex-wrap', 'items-center')
  expect(within(headingRow).getByText(/key-a #4/)).toBeVisible()
  expect(
    within(headingRow).getByRole('button', { name: 'Clear filters' })
  ).toBeVisible()
  expect(within(modelBill).queryByText('public-b')).toBeNull()
  const detailHref = within(modelBill)
    .getByRole('button', { name: 'View details' })
    .getAttribute('href')
  const detailSearch = new URL(detailHref ?? '', 'http://localhost')
    .searchParams
  expect(detailSearch.get('billingModelKeyId')).toBe('4')

  const otherSummaryRow = summary.getByRole('row', { name: /key-b/ })
  await user.click(within(otherSummaryRow).getByRole('cell', { name: '2' }))
  expect(within(modelBill).getByText(/key-b #5/)).toBeVisible()
  expect(within(modelBill).getByText('public-b')).toBeVisible()
  expect(within(modelBill).queryByText('public-a')).toBeNull()
  expect(
    within(otherSummaryRow).getByRole('button', { name: 'key-b #5' })
  ).toHaveAttribute('aria-pressed', 'true')

  await user.click(
    within(modelBill).getByRole('button', { name: 'Clear filters' })
  )
  expect(within(modelBill).getByRole('heading')).toHaveFocus()
  expect(within(modelBill).getByText('public-a')).toBeVisible()
  expect(within(modelBill).getByText('public-b')).toBeVisible()
})

it('keeps the API key summary total for the full bill when model billing is filtered', async () => {
  const envelope = statementEnvelope()
  const group = envelope.result.groups[0]
  envelope.result.groups.push({
    ...group,
    id: 5,
    name: 'key-b',
    unit_prices: [
      {
        label: 'Model Price',
        unit: 'request',
        unit_price_usd: 2,
        unit_price_quantity: 1,
      },
    ],
    models: [{ ...group.models[0], model_name: 'public-b' }],
  })
  envelope.result.summary = { ...usage, requests: 4, net_quota: -160 }
  envelope.result.original_quota = -200
  envelope.result.discount_quota = -40
  await mount({ envelope, selfPage: true })

  const summary = within(
    screen.getByRole('table', { name: 'Billing by API Key' })
  )
  const row = summary.getByRole('row', { name: /key-b/ })
  expect(within(row).getByText('Model Price 2 USD / 1 request')).toBeVisible()
  await userEvent.click(within(row).getByRole('cell', { name: '2' }))

  const total = within(summary.getByRole('row', { name: /^Total/ }))
  expect(total.getByRole('rowheader', { name: 'Total' })).toBeVisible()
  expect(total.getAllByRole('cell').map((cell) => cell.textContent)).toEqual([
    '4',
    '',
    '-$0.0004',
    '-$0.00008',
    '-$0.00032',
  ])
})

it('shows model totals and details directly on the bill for a single API key', async () => {
  const envelope = statementEnvelope()
  const model = envelope.result.groups[0].models[0]
  model.original_quota = model.usage.net_quota
  model.discount_quota = 0
  envelope.billing_report = {
    version: 'published-report',
    as_of: period.end_timestamp,
    published_days: 30,
    expected_days: 30,
  }
  await mount({ envelope, selfPage: true })

  const modelBill = screen.getByRole('region', { name: 'Model billing' })
  const row = within(modelBill).getByRole('row', { name: /public-a/ })
  expect(within(row).getByText('$0', { exact: true })).toBeVisible()
  expect(within(row).getAllByText('-$0.00016')).toHaveLength(2)
  const action = within(row).getByRole('button', { name: 'View details' })
  const params = new URL(action.getAttribute('href') ?? '', 'http://localhost')
    .searchParams
  expect(params.get('model')).toBe('public-a')
  expect(params.get('tokenId')).toBe('4')
  expect(params.get('billingReportVersion')).toBe('published-report')
  expect(params.get('billingView')).toBe('events')
  expect(params.has('billingModelKeyId')).toBe(false)
  expect(screen.queryByRole('button', { name: 'View models' })).toBeNull()
  const summary = within(
    screen.getByRole('table', { name: 'Billing by API Key' })
  )
  const keyRow = within(summary.getByRole('row', { name: /key-a/ }))
  await userEvent.click(keyRow.getByRole('cell', { name: '2' }))
  expect(within(modelBill).getByText(/key-a #4/)).toBeVisible()
  expect(within(modelBill).getByRole('heading')).toHaveFocus()
  expect(screen.queryByText('Discount breakdown')).toBeNull()
})

it.each([false, true])(
  'exports a single day from the displayed version and downloads its stored summary (admin: %s)',
  async (isAdmin) => {
    const versionPath = isAdmin
      ? '/api/billing/admin/customer-statement-versions'
      : '/api/billing/statement/self/versions'
    const envelope = {
      ...statementEnvelope(),
      billing_version: {
        id: 3,
        draft_public_id: 'frozen-version',
        status: 'confirmed',
        version_number: 1,
        user_id: 7,
        period_start: period.start_timestamp,
        period_end_exclusive: period.end_timestamp + 1,
        confirmed_at: 1791000000,
        created_at: 1791000000,
        updated_at: 1791000000,
        public_reason: '',
        corrects_version_id: null,
        quota_per_unit: 500000,
        currency: 'USD',
        currency_rate: 1,
      },
    }
    vi.mocked(api.get).mockImplementation(async (url) => {
      let data: unknown = { url: 'https://example.test/file' }
      if (url.endsWith('version-month-status')) {
        data = {
          current_version: envelope.billing_version,
          versions: [envelope.billing_version],
        }
      }
      if (url.endsWith('detail-export-days')) data = { days: exportDays }
      if (url === '/api/billing/exports') data = { items: [], total: 0 }
      return { data: { success: true, data } }
    })
    await mount({
      envelope,
      isAdmin,
      userId: isAdmin ? 7 : undefined,
      selfPage: !isAdmin,
    })
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => {})
    const buttons = screen.getAllByRole('button', {
      name: 'Export and download',
    })
    expect(buttons).toHaveLength(1)
    expect(
      screen.queryByRole('button', { name: 'Download confirmed version' })
    ).toBeNull()
    fireEvent.click(buttons[0])
    expect(api.post).not.toHaveBeenCalled()
    const drawer = screen.getByRole('dialog', { name: 'Export and download' })
    expect(
      within(drawer).getByRole('heading', {
        name: 'September 2026 statement · v1',
      })
    ).toBeTruthy()
    const date = within(drawer).getByRole('combobox', { name: 'Billing date' })
    await vi.waitFor(() => expect(date).toHaveValue('2026-09-05'))
    expect(api.get).toHaveBeenCalledWith(
      isAdmin
        ? '/api/billing/admin/customer-detail-export-days'
        : '/api/billing/statement/self/detail-export-days',
      expect.objectContaining({
        params: expect.objectContaining({
          statement_version: 'frozen-version',
        }),
      })
    )
    await userEvent.click(
      within(drawer).getByRole('button', { name: 'Export CSV' })
    )
    await vi.waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.post).mock.calls[0][1]).toEqual({
      job_type: 'statement_details',
      start_timestamp: exportDays[0].start_timestamp,
      end_timestamp: exportDays[0].end_timestamp,
      statement_version: 'frozen-version',
      confirm_existing: true,
      language: 'zh',
    })
    await selectExportContent(drawer, 'Statement summary')
    await userEvent.click(
      within(drawer).getByRole('button', { name: 'Download CSV' })
    )
    await vi.waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        `${versionPath}/frozen-version/download`,
        { params: {} }
      )
    )
    await vi.waitFor(() => expect(click).toHaveBeenCalledTimes(1))
    expect(api.post).toHaveBeenCalledTimes(1)
    await userEvent.keyboard('{Escape}')
    await userEvent.click(
      screen.getByRole('button', { name: /Version history/ })
    )
    const versions = screen.getByRole('dialog', { name: 'Version history' })
    expect(
      within(versions).getByRole('button', {
        name: 'Download confirmation note',
      })
    ).toBeTruthy()
  }
)

it('opens and closes the export drawer without submitting a task', async () => {
  await mount({ envelope: statementEnvelope(), selfPage: true })
  fireEvent.click(screen.getByRole('button', { name: 'Export and download' }))
  expect(
    screen.getByRole('dialog', { name: 'Export and download' })
  ).toBeTruthy()
  await userEvent.keyboard('{Escape}')
  expect(api.post).not.toHaveBeenCalled()
  expect(
    screen.queryByRole('dialog', { name: 'Export and download' })
  ).toBeNull()
})

it.each(['loading', 'failed'])(
  'keeps export history downloadable while the statement is %s',
  async (status) => {
    const expiresAt = Math.floor(Date.now() / 1000) + 600
    const file = {
      file_name: 'statement-summary.csv',
      url: 'https://example.test/statement-summary.csv',
      object_key: '',
      size_bytes: 100,
      line_count: 1,
      sha256: '',
      expires_at: expiresAt,
    }
    const job: CustomerExportJobView = {
      job_id: 'cex_existing',
      user_id: 7,
      target_user_id: 7,
      job_type: 'statement_summary',
      status: 'succeeded',
      filters: { ...period, timezone: 'Asia/Shanghai', field_version: 21 },
      progress: { scanned: 1, matched: 1, written: 1, files: 1 },
      cancel_requested: false,
      artifact: {
        files: [file],
        line_count: 1,
        size_bytes: 100,
        generated_at: period.start_timestamp,
        expires_at: expiresAt,
      },
      created_at: period.start_timestamp,
    }
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/billing/statement/self') {
        if (status === 'loading') return new Promise(() => {})
        throw new Error('Statement request failed')
      }
      let data: unknown = { versions: [] }
      if (url === '/api/billing/exports') data = { items: [job], total: 1 }
      if (url === '/api/billing/exports/cex_existing/download') {
        data = { files: [file] }
      }
      return { data: { success: true, data } }
    })
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => {})
    await mount({ selfPage: true })
    if (status === 'failed') await screen.findByText('Statement request failed')
    fireEvent.click(screen.getByRole('button', { name: 'Export and download' }))
    const drawer = screen.getByRole('dialog', { name: 'Export and download' })
    expect(
      within(drawer).getByRole('button', { name: 'Export CSV' })
    ).toBeDisabled()
    fireEvent.click(
      await within(drawer).findByRole('button', { name: 'Download CSV' })
    )
    await vi.waitFor(() => expect(click).toHaveBeenCalledTimes(1))
    expect(api.post).not.toHaveBeenCalled()
  }
)

it('pins the submitted export above history and clears the pin when history is reopened', async () => {
  const job: CustomerExportJobView = {
    job_id: 'cex_current',
    user_id: 7,
    target_user_id: 7,
    job_type: 'statement_summary',
    status: 'queued',
    filters: {
      ...period,
      end_timestamp: period.end_timestamp + 1,
      timezone: 'Asia/Shanghai',
      field_version: 21,
    },
    progress: { scanned: 0, matched: 0, written: 0, files: 0 },
    cancel_requested: false,
    created_at: period.start_timestamp,
  }
  vi.mocked(api.get).mockImplementation(async (url) => {
    let data: unknown = { versions: [] }
    if (url === '/api/billing/exports') data = { items: [job], total: 1 }
    if (url === '/api/billing/exports/cex_current') data = job
    return { data: { success: true, data } }
  })
  await mount({ envelope: statementEnvelope(), selfPage: true })
  vi.mocked(api.post).mockResolvedValueOnce({
    data: { success: true, data: job },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Export and download' }))
  const drawer = screen.getByRole('dialog', { name: 'Export and download' })
  await selectExportContent(drawer, 'Statement summary')
  expect(
    within(drawer).getByRole('heading', { name: 'September 2026 statement' })
  ).toBeTruthy()
  fireEvent.click(
    within(drawer).getByRole('button', {
      name: 'Export CSV',
    })
  )

  const current = await screen.findByRole('heading', { name: 'This export' })
  const section = current.closest('section')
  if (!section) throw new Error('Missing current export section')
  expect(within(section).getByRole('article')).toBeTruthy()
  expect(screen.getAllByRole('article')).toHaveLength(1)

  await userEvent.keyboard('{Escape}')
  fireEvent.click(screen.getByRole('button', { name: 'Export and download' }))
  expect(await screen.findByRole('article')).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'This export' })).toBeNull()
})

it('downloads a reusable single file from My billing and keeps the drawer open', async () => {
  const url = 'https://example.test/bill.csv'
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.href).toBe(url)
    })
  vi.mocked(api.get).mockImplementation(async (endpoint) => {
    let data: unknown = { versions: [] }
    if (endpoint === '/api/billing/exports') data = { items: [], total: 0 }
    if (endpoint === '/api/billing/exports/cex_ready/download') {
      data = { files: [{ url }] }
    }
    return { data: { success: true, data } }
  })
  await mount({ envelope: statementEnvelope(), selfPage: true })
  vi.mocked(api.post).mockResolvedValue({
    data: { success: true, data: { job_id: 'cex_ready', status: 'succeeded' } },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Export and download' }))
  const drawer = screen.getByRole('dialog', { name: 'Export and download' })
  await selectExportContent(drawer, 'Statement summary')
  fireEvent.click(within(drawer).getByRole('button', { name: 'Export CSV' }))
  await vi.waitFor(() => expect(click).toHaveBeenCalledTimes(1))
  expect(drawer).toBeVisible()
  expect(api.post).toHaveBeenCalledTimes(1)
  expect(api.get).toHaveBeenCalledWith(
    '/api/billing/exports/cex_ready/download'
  )
})

it('defaults to the latest available date and submits only the selected day', async () => {
  const envelope = statementEnvelope()
  envelope.billing_report = {
    version: 'frozen-report',
    published_days: 2,
    expected_days: 30,
    as_of: period.end_timestamp,
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('detail-export-days')
        ? { days: exportDays }
        : { items: [], total: 0, versions: [] },
    },
  }))
  const { queuedExport, client } = await mount({ envelope })
  vi.mocked(api.post).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        ...queuedExport,
        job_type: 'statement_details',
        filters: {
          ...queuedExport.filters,
          start_timestamp: exportDays[1].start_timestamp,
          end_timestamp: exportDays[1].end_timestamp,
          billing_report_coverage: { estimated_at: period.end_timestamp },
        },
      },
    },
  })
  const drawer = await openExportDrawer()
  const date = within(drawer).getByRole('combobox', { name: 'Billing date' })
  await vi.waitFor(() => expect(date).toHaveValue('2026-09-05'))
  expect(within(date).getAllByRole('option')).toHaveLength(2)
  expect(
    within(date).getByRole('option', { name: /Partial data/ })
  ).toBeVisible()
  for (const label of ['Start', 'End', 'Token name', 'Model', 'Request ID']) {
    expect(within(drawer).queryByLabelText(label)).toBeNull()
  }
  await userEvent.selectOptions(date, '2026-09-03')
  act(() => {
    client.setQueriesData(
      { queryKey: ['billing-customer-reconciliation'] },
      {
        ...envelope,
        billing_report: {
          ...envelope.billing_report,
          version: 'refreshed-report',
        },
      }
    )
  })
  await vi.waitFor(() =>
    expect(api.get).toHaveBeenCalledWith(
      '/api/billing/statement/self/detail-export-days',
      expect.objectContaining({
        params: expect.objectContaining({ report_version: 'refreshed-report' }),
      })
    )
  )
  await vi.waitFor(() => expect(date).toHaveValue('2026-09-03'))
  await userEvent.click(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  )
  await vi.waitFor(() =>
    expect(api.post).toHaveBeenCalledWith('/api/billing/exports', {
      job_type: 'statement_details',
      language: 'zh',
      report_version: 'refreshed-report',
      confirm_existing: true,
      start_timestamp: exportDays[1].start_timestamp,
      end_timestamp: exportDays[1].end_timestamp,
    })
  )
  expect(
    await within(drawer).findByRole('heading', {
      name: 'September 3, 2026 Statement details',
    })
  ).toBeVisible()
  expect(await within(drawer).findByText('Partial data')).toBeVisible()
  await userEvent.keyboard('{Escape}')
  const reopened = await openExportDrawer()
  await vi.waitFor(() =>
    expect(within(reopened).getByLabelText('Billing date')).toHaveValue(
      '2026-09-05'
    )
  )
})

it.each([
  ['Single day', 'Download existing export'],
  ['Single day', 'Generate new export'],
  ['Entire month', 'Download existing export'],
  ['Entire month', 'Generate new export'],
])(
  'asks before reusing an Azure export for %s and handles %s',
  async (range, choice) => {
    const envelope = statementEnvelope()
    envelope.billing_report = {
      version: 'frozen-report',
      published_days: 1,
      expected_days: 30,
      as_of: period.end_timestamp,
    }
    const file = {
      file_name: 'daily-details.csv',
      url: 'https://example.test/daily-details.csv',
    }
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => {})
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url.endsWith('/download')) {
        return { data: { success: true, data: { files: [file] } } }
      }
      if (url.endsWith('detail-export-days')) {
        return { data: { success: true, data: { days: exportDays } } }
      }
      return {
        data: { success: true, data: { items: [], total: 0, versions: [] } },
      }
    })
    const { queuedExport } = await mount({ envelope })
    vi.mocked(api.post).mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          ...queuedExport,
          job_id: 'old-export',
          job_type: 'statement_details',
          status: 'succeeded',
          confirm_existing: true,
        },
      },
    })
    const drawer = await openExportDrawer()
    await userEvent.click(within(drawer).getByRole('tab', { name: range }))
    const exportRange =
      range === 'Entire month'
        ? {
            start_timestamp: period.start_timestamp,
            end_timestamp: period.end_timestamp + 1,
          }
        : {
            start_timestamp: exportDays[0].start_timestamp,
            end_timestamp: exportDays[0].end_timestamp,
          }
    const button = within(drawer).getByRole('button', { name: 'Export CSV' })
    await vi.waitFor(() => expect(button).toBeEnabled())
    await userEvent.click(button)
    const confirmation = await screen.findByRole('alertdialog', {
      name: 'An export is already available',
    })
    expect(click).not.toHaveBeenCalled()
    expect(api.post).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.post).mock.calls[0][1]).toMatchObject({
      ...exportRange,
      confirm_existing: true,
      report_version: 'frozen-report',
    })
    await userEvent.click(
      within(confirmation).getByRole('button', { name: choice })
    )
    if (choice === 'Download existing export') {
      await vi.waitFor(() => expect(click).toHaveBeenCalledTimes(1))
      expect(api.get).toHaveBeenCalledWith(
        '/api/billing/exports/old-export/download',
        expect.objectContaining({ params: { verify_existing: true } })
      )
      expect(api.post).toHaveBeenCalledTimes(1)
    } else {
      await vi.waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
      expect(vi.mocked(api.post).mock.calls[1][1]).toMatchObject({
        force_new: true,
        report_version: 'frozen-report',
        ...exportRange,
      })
      expect(click).not.toHaveBeenCalled()
    }
  }
)

it('keeps the date export disabled when the period has no available detail', async () => {
  const envelope = statementEnvelope()
  envelope.billing_report = {
    version: '-',
    published_days: 0,
    expected_days: 30,
    as_of: period.end_timestamp,
  }
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('detail-export-days')
        ? { days: [] }
        : { items: [], total: 0, versions: [] },
    },
  }))
  await mount({ envelope })
  const drawer = await openExportDrawer()
  expect(await within(drawer).findByText('No records to export.')).toBeVisible()
  expect(
    within(drawer).getByRole('combobox', { name: 'Billing date' })
  ).toBeDisabled()
  expect(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  ).toBeDisabled()
  await selectExportContent(drawer, 'Statement summary')
  expect(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  ).toBeEnabled()
  expect(api.post).not.toHaveBeenCalled()
})

it('keeps the drawer available for retry after a submission failure', async () => {
  await mount({ envelope: statementEnvelope(), isAdmin: true, userId: 7 })
  vi.mocked(api.post).mockRejectedValueOnce(
    new Error('Export service is busy.')
  )
  const drawer = await openExportDrawer('Statement summary')
  fireEvent.click(within(drawer).getByRole('button', { name: 'Export CSV' }))
  await vi.waitFor(() =>
    expect(toast.error).toHaveBeenCalledWith('Export service is busy.')
  )
  expect(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  ).toBeEnabled()
})

it('disables export while the export submission is pending', async () => {
  const { queuedExport } = await mount({
    envelope: statementEnvelope(),
    isAdmin: true,
    userId: 7,
  })
  let complete: (value: unknown) => void = () => undefined
  vi.mocked(api.post).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        complete = resolve
      })
  )
  const drawer = await openExportDrawer('Statement summary')
  const submit = within(drawer).getByRole('button', { name: 'Export CSV' })
  fireEvent.click(submit)
  await vi.waitFor(() => expect(submit).toBeDisabled())
  fireEvent.click(submit)
  expect(api.post).toHaveBeenCalledTimes(1)
  complete({
    data: { success: true, data: queuedExport },
  })
  expect(
    await within(drawer).findByRole('heading', { name: 'This export' })
  ).toBeVisible()
})

it('shows recorded savings amounts for model bill rows instead of discount factors', async () => {
  const envelope = statementEnvelope()
  const model = envelope.result.groups[0].models[0]
  Object.assign(model, { discount_quota: 0 })
  model.original_quota = model.usage.net_quota
  await mount({ envelope })
  const row = screen.getByText('public-a').closest('tr')
  if (!row) throw new Error('Model row missing')
  const cells = within(row).getAllByRole('cell')
  expect(cells[7]).toHaveTextContent('$0')
  expect(cells[7]).not.toHaveTextContent('×')
  expect(
    within(screen.getByRole('region', { name: 'Model billing' })).getByRole(
      'columnheader',
      { name: 'Savings' }
    )
  ).toBeTruthy()
})

it('keeps admin model discounts, net amounts and detail links without standalone breakdowns', async () => {
  const envelope = statementEnvelope()
  const knownUsage = {
    ...usage,
    gross_quota: 500000,
    refund_quota: 0,
    net_quota: 500000,
  }
  Object.assign(envelope.result, {
    summary: knownUsage,
    original_quota: 500000,
    discount_quota: 0,
    data_quality: { status: 'complete' },
    estimate_reasons: [],
  })
  const group = envelope.result.groups[0]
  Object.assign(group, {
    usage: knownUsage,
    original_quota: 500000,
    discount_quota: 0,
    estimate_reasons: [],
  })
  Object.assign(group.models[0], {
    usage: knownUsage,
    original_quota: 500000,
    discount_quota: 0,
    discount_ratio: 1,
    contract_discount_ratio: undefined,
    estimate_reasons: [],
  })
  envelope.result.discount_combinations = [
    {
      group_id: 4,
      model_name: 'public-a',
      billing_mode: 'token',
      group_ratio: 1,
      contract_applicable: 'unrecorded',
      usage: knownUsage,
      original_known: true,
      original_quota: 500000,
      discount_quota: 0,
    },
  ]
  await mount({ envelope, isAdmin: true, userId: 7 })
  expect(screen.queryByRole('button', { name: 'Fund movements' })).toBeNull()
  expect(
    screen.queryByRole('button', { name: 'Discount breakdown' })
  ).toBeNull()
  expect(
    within(
      screen.getByRole('table', { name: 'Billing by API Key' })
    ).getAllByText('$0', { exact: true })
  ).toHaveLength(2)
  const modelBill = within(
    screen.getByRole('region', { name: 'Model billing' })
  )
  expect(modelBill.getAllByText('$0', { exact: true })).toHaveLength(2)
  const row = within(modelBill.getByRole('row', { name: /public-a/ }))
  expect(row.getByText('×1')).toBeVisible()
  const netColumn = modelBill
    .getAllByRole('columnheader')
    .indexOf(
      modelBill.getByRole('columnheader', { name: 'Net settled amount' })
    )
  expect(row.getAllByRole('cell')[netColumn]).toHaveTextContent('$1')
  const href = row
    .getByRole('button', { name: 'View details' })
    .getAttribute('href')
  const details = new URL(href ?? '', 'http://localhost').searchParams
  expect(details.get('billingUserId')).toBe('7')
  expect(details.get('model')).toBe('public-a')
  expect(details.get('tokenId')).toBe('4')
})

it('shows the billing date only for statement details', async () => {
  await mount({ envelope: statementEnvelope(), isAdmin: true, userId: 7 })
  const drawer = await openExportDrawer()
  expect(within(drawer).getByLabelText('Billing date')).toBeVisible()
  await selectExportContent(drawer, 'Statement summary')
  expect(within(drawer).queryByLabelText('Billing date')).toBeNull()
  expect(
    within(drawer).getByText(
      'Totals grouped by API Key, model, and billing mode.'
    )
  ).toBeVisible()
})

it.each([0, 2, 30])(
  'keeps the balance and distinguishes missing reports from zero usage (%s published days)',
  async (published) => {
    const envelope = statementEnvelope()
    envelope.billing_report = {
      version: published ? 'published' : '-',
      paused: true,
      published_days: published,
      expected_days: 30,
      as_of: period.end_timestamp,
      last_published_day: published
        ? `2026-09-${String(published).padStart(2, '0')}`
        : undefined,
    }
    envelope.result.groups = []
    envelope.result.summary = {
      ...usage,
      requests: 0,
      gross_quota: 0,
      refund_quota: 0,
      net_quota: 0,
      input_tokens: 0,
      cache_read_tokens: 0,
      output_tokens: 0,
    }
    envelope.result.original_quota = 0
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { items: [], versions: [] } },
    })
    await mount({ envelope, isAdmin: true, userId: 7 })
    expect(screen.getByText('Current balance')).toBeVisible()
    if (published) {
      expect(screen.getByText('List price')).toBeVisible()
      expect(
        screen.getByText(
          published === 30 ? /Data as of 2026-09-30/ : /Data as of 2026-09-02/
        )
      ).toBeVisible()
    } else {
      expect(
        screen.getByText('Some usage data is still being prepared')
      ).toBeVisible()
      expect(screen.queryByText('List price')).toBeNull()
      expect(screen.queryByText('Requests')).toBeNull()
      expect(screen.queryByRole('table')).toBeNull()
    }
    if (published) return
    const drawer = await openExportDrawer('Statement summary')
    expect(
      within(drawer).getByRole('button', { name: 'Export CSV' })
    ).toBeDisabled()
    await selectExportContent(drawer, 'Usage records')
    expect(
      within(drawer).getByRole('button', { name: 'Export CSV' })
    ).toBeEnabled()
  }
)

it('keeps confirmed summaries downloadable while new detail exports are paused', async () => {
  const envelope = {
    ...statementEnvelope(),
    billing_paused: true,
    billing_version: {
      draft_public_id: 'confirmed',
      version_number: 1,
      status: 'confirmed',
      quota_per_unit: 500000,
      currency: 'USD',
      currency_rate: 1,
    },
  }
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { items: [], versions: [] } },
  })
  await mount({ envelope })
  expect(screen.getByText('Current balance')).toBeVisible()
  const drawer = await openExportDrawer()
  expect(
    within(drawer).getByRole('button', { name: 'Export CSV' })
  ).toBeDisabled()
  await selectExportContent(drawer, 'Statement summary')
  expect(
    within(drawer).getByRole('button', { name: 'Download CSV' })
  ).toBeEnabled()
})
