import {
  MutationCache,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, AxiosHeaders } from 'axios'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'

import type { CustomerExportJobView } from '../export-api'
import { ExportJobsDrawer } from '../export-jobs-drawer'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn(), post: vi.fn() } }))

const clients: QueryClient[] = []
afterEach(async () => {
  cleanup()
  for (const client of clients.splice(0)) {
    await client.cancelQueries()
    client.clear()
  }
  vi.restoreAllMocks()
  vi.resetAllMocks()
})

function jobView(
  overrides: Partial<CustomerExportJobView>
): CustomerExportJobView {
  return {
    job_id: 'cex_a',
    user_id: 7,
    target_user_id: 7,
    job_type: 'consumption_v2',
    status: 'succeeded',
    filters: {
      field_version: 1,
      start_timestamp: 1788192000,
      end_timestamp: 1790784000,
      timezone: 'Asia/Shanghai',
    },
    progress: { scanned: 120, matched: 100, written: 100, files: 1 },
    cancel_requested: false,
    artifact: {
      files: [
        {
          object_key: 'exports/jobs/cex_a/export.csv',
          file_name: 'export.csv',
          size_bytes: 1024,
          line_count: 100,
          sha256: 'a'.repeat(64),
        },
      ],
      line_count: 100,
      size_bytes: 1024,
      generated_at: 1789000000,
      expires_at: Math.floor(Date.now() / 1000) + 600,
    },
    created_at: 1789000000,
    ...overrides,
  }
}

async function mountDrawer(
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
) {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <ExportJobsDrawer open onOpenChange={vi.fn()} />
      </I18nextProvider>
    </QueryClientProvider>
  )
  return { view, client, i18n }
}

it('lists jobs with their status and keeps succeeded jobs downloadable', async () => {
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, message: '', data: { items: [jobView({})] } },
  })
  await mountDrawer()
  expect(await screen.findByText('Consumption details')).toBeTruthy()
  expect(screen.getByText('Ready to download')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Download' })).toBeTruthy()
})

it('discloses unconfirmed source coverage on the dates included in a statement', async () => {
  const job = jobView({
    report: {
      view: 'self',
      statement_scope: {
        calendar: [{ day: 1788192000, status: 'published' }],
      },
    },
  })
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: { items: [job] } },
  })
  await mountDrawer()
  fireEvent.click(await screen.findByText('Included dates: 1'))
  expect(screen.getByText(/Source coverage is unconfirmed/)).toBeVisible()
})

it('lets users cancel queued jobs but shows no download before completion', async () => {
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      message: '',
      data: {
        items: [
          jobView({
            job_id: 'cex_b',
            status: 'queued',
            artifact: undefined,
            progress: { scanned: 0, matched: 0, written: 0, files: 0 },
          }),
        ],
      },
    },
  })
  vi.mocked(api.post).mockResolvedValueOnce({
    data: { success: true, message: '', data: {} },
  })
  await mountDrawer()
  expect(await screen.findByText('Queued')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Download' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith('/api/billing/exports/cex_b/cancel')
  )
})

it('surfaces failed jobs without exposing internal error details', async () => {
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      message: '',
      data: {
        items: [
          jobView({ job_id: 'cex_c', status: 'failed', artifact: undefined }),
        ],
      },
    },
  })
  await mountDrawer()
  expect(await screen.findByText('Failed')).toBeTruthy()
  expect(
    screen.getByText('Export failed. You can submit it again later.')
  ).toBeTruthy()
  expect(screen.queryByText(/storage_unavailable/)).toBeNull()
})

it('signs individual files when clicked and starts the download with the signed filename', async () => {
  const received: string[] = []
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    received.push(this.download)
  })
  const job = jobView({})
  if (!job.artifact) throw new Error('Expected test artifact')
  const part = {
    ...job.artifact.files[0],
    file_name: 'export.part2.csv',
  }
  job.artifact.files.push(part)
  const file = {
    ...part,
    file_name: 'upstream-usage-2026-09-20261220-141521-part02.csv',
    url: 'https://downloads.example/part2',
    expires_at: Math.floor(Date.now() / 1000) + 300,
  }
  vi.mocked(api.get)
    .mockResolvedValueOnce({ data: { success: true, data: { items: [job] } } })
    .mockResolvedValueOnce({ data: { success: true, data: { files: [file] } } })
  await mountDrawer()
  expect(api.get).toHaveBeenCalledTimes(1)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Download export.part2.csv' })
  )
  await waitFor(() => expect(received).toEqual([file.file_name]))
  expect(api.get).toHaveBeenLastCalledWith(
    '/api/billing/exports/cex_a/download',
    { params: { part: 1 } }
  )
})

it('identifies the frozen customer and scope including zero IDs with keyboard access', async () => {
  const job = jobView({ target_user_id: 42 })
  job.filters = {
    ...job.filters,
    token_id: 0,
    channel_id: 9,
    token_name: 'frozen-key',
    group: 'vip',
    model_name: 'frozen-model',
    billing_mode: 'per_second',
    request_id: 'req-frozen',
    upstream_request_id: 'upstream-frozen',
    log_types: [2, 5],
  }
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: { items: [job] } },
  })
  await mountDrawer()
  expect(await screen.findByText('Customer #42')).toBeTruthy()
  const trigger = screen.getByRole('button', { name: 'Export scope' })
  trigger.focus()
  await userEvent.keyboard('{Enter}')
  expect(await screen.findByText('API Key ID: 0')).toBeTruthy()
  expect(screen.getByText('frozen-key')).toBeTruthy()
  expect(screen.getByText('req-frozen')).toBeTruthy()
  expect(screen.getByText('upstream-frozen')).toBeTruthy()
})

it('shows cancellation immediately when requested and prevents duplicate cancellation', async () => {
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        items: [
          jobView({
            status: 'running',
            cancel_requested: true,
            artifact: undefined,
          }),
        ],
      },
    },
  })
  await mountDrawer()
  const button = await screen.findByRole('button', { name: 'Cancelling' })
  expect(button.hasAttribute('disabled')).toBe(true)
  expect(screen.queryByText('Generating')).toBeNull()
})

it('shows committed progress while statement details are queued for resources', async () => {
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        items: [
          jobView({
            status: 'queued',
            job_type: 'consumption_v2',
            progress: {
              scanned: 10,
              matched: 5,
              written: 5,
              files: 1,
              waiting_for_resources: true,
            },
          }),
        ],
      },
    },
  })
  await mountDrawer()
  expect(await screen.findByText('Waiting for resources')).toBeTruthy()
  expect(screen.getByText('5 exported rows · 1 CSV files')).toBeTruthy()
})

it('requests a fresh link on retry after an expired signed response', async () => {
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => {})
  const file = {
    file_name: 'export.csv',
    url: 'https://downloads.example/old',
    expires_at: Math.floor(Date.now() / 1000) - 1,
    size_bytes: 100,
    line_count: 1,
    sha256: 'a'.repeat(64),
  }
  vi.mocked(api.get)
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [jobView({})] } },
    })
    .mockResolvedValueOnce({ data: { success: true, data: { files: [file] } } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          files: [{ ...file, expires_at: Math.floor(Date.now() / 1000) + 300 }],
        },
      },
    })
  await mountDrawer()
  fireEvent.click(await screen.findByRole('button', { name: 'Download' }))
  expect(await screen.findByText('Unable to download export.')).toBeVisible()
  expect(click).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Download' }))
  await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
})

it('shows an ordinary download 503 only in the export card', async () => {
  const notify = vi.spyOn(toast, 'error').mockReturnValue('download-error')
  const config = { headers: new AxiosHeaders() }
  vi.mocked(api.get)
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [jobView({})] } },
    })
    .mockRejectedValueOnce(
      new AxiosError(
        'Request failed with status code 503',
        undefined,
        config,
        undefined,
        {
          status: 503,
          statusText: 'Service Unavailable',
          data: {},
          headers: {},
          config,
        }
      )
    )
  await mountDrawer(createAppQueryClient())
  fireEvent.click(await screen.findByRole('button', { name: 'Download' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Unable to download export.'
  )
  expect(notify).not.toHaveBeenCalled()
})

it('distinguishes loading and errors from an empty export history', async () => {
  let reject: (error: Error) => void = () => {}
  vi.mocked(api.get).mockReturnValueOnce(
    new Promise((_resolve, rejectPromise) => {
      reject = rejectPromise
    })
  )
  await mountDrawer()
  expect(screen.getByText('Loading...')).toBeTruthy()
  expect(screen.queryByText('No export jobs yet.')).toBeNull()
  reject(new Error('private network error'))
  expect(await screen.findByText('Unable to load export jobs.')).toBeTruthy()
  expect(screen.queryByText('No export jobs yet.')).toBeNull()
  expect(screen.queryByText('private network error')).toBeNull()
})

it.each([
  [
    'format_changed',
    'Export format changed. Generate a new file using the current format.',
  ],
  [
    'budget_exceeded',
    'Export exceeded the processing limit. Try a smaller scope.',
  ],
  [
    'storage_unavailable',
    'Export storage is unavailable. Contact an administrator before retrying.',
  ],
  [
    'authorization_or_lease',
    'Export access or execution expired. Check your permissions before retrying.',
  ],
])(
  'explains %s failures without rendering private diagnostics',
  async (error_code, message) => {
    vi.mocked(api.get).mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          items: [
            jobView({
              status: 'failed',
              error_code,
              error: 'private-diagnostic',
              artifact: undefined,
            }),
          ],
        },
      },
    })
    await mountDrawer()
    expect(await screen.findByText(message)).toBeVisible()
    expect(screen.queryByText('private-diagnostic')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Regenerate with original filters' })
    ).toBeNull()
  }
)

it.each([
  {
    scenario: 'reports a failed download request and retries just that part',
    stopped: false,
  },
  {
    scenario:
      'ignores a failure after stopping and resumes the remaining parts',
    stopped: true,
  },
])('$scenario', async ({ stopped }) => {
  const linkClick = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => {})
  const base = jobView({})
  const artifact = base.artifact
  if (!artifact) throw new Error('Expected test artifact')
  const entry = artifact.files[0]
  const files = [
    'summary.csv',
    'details-part-001.csv.gz',
    'details-part-002.csv.gz',
  ].map((file_name) => ({
    ...entry,
    file_name,
  }))
  const statement = jobView({
    artifact: { ...artifact, files },
    filters: {
      ...base.filters,
      statement: { summary_columns: [], detail_columns: [] },
    },
  })
  const download = (name: string) => ({
    data: {
      success: true,
      data: {
        files: [
          {
            file_name: name,
            url: 'https://objects.example/test',
            expires_at: Math.floor(Date.now() / 1000) + 300,
          },
        ],
      },
    },
  })
  let rejectPart: (error: Error) => void = () => {
    throw new Error('Expected a pending download request')
  }
  const pendingPart = new Promise<never>((_, reject) => {
    rejectPart = reject
  })
  const partFailure =
    'A detail download could not start. Retry that part below.'
  vi.mocked(api.get)
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [statement] } },
    })
    .mockResolvedValueOnce(download(files[1].file_name))
    .mockReturnValueOnce(pendingPart)
    .mockResolvedValueOnce(download(files[2].file_name))
  const globalError = vi.fn()
  await mountDrawer(
    new QueryClient({
      mutationCache: new MutationCache({ onError: globalError }),
    })
  )
  const batch = await screen.findByRole('button', {
    name: 'Download details in batches',
  })
  fireEvent.click(batch)
  await waitFor(() =>
    expect(api.get).toHaveBeenLastCalledWith(
      '/api/billing/exports/cex_a/download',
      { params: { part: 2 } }
    )
  )
  if (stopped) {
    fireEvent.click(
      screen.getByRole('button', { name: 'Stop requesting downloads' })
    )
  }
  rejectPart(new Error('network'))
  await waitFor(() => expect(batch).toBeEnabled())
  expect(linkClick).toHaveBeenCalledTimes(1)
  expect(globalError).not.toHaveBeenCalled()
  if (stopped) {
    expect(screen.queryByText(partFailure)).toBeNull()
    fireEvent.click(batch)
  } else {
    expect(screen.getByText(partFailure)).toBeVisible()
    fireEvent.click(
      screen.getByRole('button', { name: 'Download details-part-002.csv.gz' })
    )
  }
  expect(
    await screen.findByText('Requested 2 of 2 detail downloads')
  ).toBeVisible()
  expect(screen.queryByText(partFailure)).toBeNull()
  expect(linkClick).toHaveBeenCalledTimes(2)
  expect(vi.mocked(api.get).mock.calls.slice(1)).toEqual(
    [1, 2, 2].map((part) => [
      '/api/billing/exports/cex_a/download',
      { params: { part } },
    ])
  )
})
