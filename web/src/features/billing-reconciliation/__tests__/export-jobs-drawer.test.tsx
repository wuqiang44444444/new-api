import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { copyToClipboard } from '@/lib/copy-to-clipboard'

import type { CustomerExportJobView } from '../export-api'
import { ExportJobsDrawer } from '../export-jobs-drawer'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn(), post: vi.fn() } }))
vi.mock('@/lib/copy-to-clipboard', () => ({ copyToClipboard: vi.fn() }))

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
    job_type: 'statement_details',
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

async function mountDrawer(mode: boolean | 'upstream' = false) {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const view = render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <ExportJobsDrawer
          open
          onOpenChange={vi.fn()}
          billingStatement={mode === true}
          upstreamBilling={mode === 'upstream'}
        />
      </I18nextProvider>
    </QueryClientProvider>
  )
  return { view, client, i18n }
}

it.each([
  ['statement_summary', true],
  ['upstream_details', 'upstream'],
] as const)('downloads a %s CSV on the first click', async (jobType, mode) => {
  const job = jobView({
    job_type: jobType,
    ...(mode === 'upstream' ? { target_user_id: 0 } : {}),
  })
  const url = 'https://downloads.example/export.csv'
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.href).toBe(url)
    })
  vi.mocked(api.get)
    .mockResolvedValueOnce({ data: { success: true, data: { items: [job] } } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { files: [{ file_name: 'export.csv', url }] },
      },
    })

  await mountDrawer(mode)
  const download = await screen.findByRole('button', { name: 'Download CSV' })
  expect(
    screen.queryByRole('button', { name: 'Download all (ZIP)' })
  ).toBeNull()
  expect(screen.queryByText('Customer #7')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Filters' })).toBeNull()
  expect(screen.queryByText(/Historical export/)).toBeNull()
  fireEvent.click(download)
  await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
  expect(api.get).toHaveBeenLastCalledWith(
    '/api/billing/exports/cex_a/download'
  )
  click.mockRestore()
})

it('shows the day and incomplete coverage on an all-customer export in history', async () => {
  const job = jobView({
    job_type: 'customer_statements',
    target_user_id: 0,
    filters: {
      billing_date: '2026-09-01',
      billing_report_coverage: { incomplete_days: 1 },
      field_version: 26,
      start_timestamp: 1788192000,
      end_timestamp: 1788278400,
      timezone: 'Asia/Shanghai',
    },
  })
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { items: [job] } },
  })

  await mountDrawer(true)
  expect(
    await screen.findByRole('article', {
      name: 'September 1, 2026 Customer statements',
    })
  ).toHaveTextContent('Partial data')
})

it('expands multipart statements and downloads the selected part under its customer-facing name', async () => {
  const job = jobView({})
  const artifact = job.artifact
  if (!artifact) throw new Error('Missing export artifact fixture')
  artifact.files.push({ ...artifact.files[0], file_name: 'export.part2.csv' })
  const files = artifact.files.map((file, index) => ({
    ...file,
    file_name: `statement-customer-2026-09-part${index + 1}.csv`,
    url: `https://downloads.example/statement-part${index + 1}.csv`,
  }))
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.href).toBe(files[1].url)
    })
  vi.mocked(api.get)
    .mockResolvedValueOnce({ data: { success: true, data: { items: [job] } } })
    .mockResolvedValueOnce({ data: { success: true, data: { files } } })

  await mountDrawer(true)
  const showFiles = await screen.findByRole('button', {
    name: 'View files (2)',
  })
  expect(
    screen.queryByRole('button', { name: 'Download export.part2.csv' })
  ).toBeNull()
  showFiles.focus()
  await userEvent.keyboard('{Enter}')
  expect(showFiles.getAttribute('aria-expanded')).toBe('true')
  expect(api.get).toHaveBeenCalledTimes(1)
  fireEvent.click(
    screen.getByRole('button', { name: 'Download export.part2.csv' })
  )
  await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
  expect(api.get).toHaveBeenCalledTimes(2)
  click.mockRestore()
})

it('downloads an existing multipart statement as a single ZIP before expanding the files', async () => {
  const job = jobView({})
  const artifact = job.artifact
  if (!artifact) throw new Error('Missing export artifact fixture')
  artifact.files.push({ ...artifact.files[0], file_name: 'export.part2.csv' })
  const path = '/api/billing/exports/cex_a/archive.zip'
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(function (this: HTMLAnchorElement) {
      expect(this.getAttribute('href')).toBe(path)
      expect(this.hasAttribute('download')).toBe(true)
    })
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: { items: [job] } },
  })
  vi.mocked(api.post).mockResolvedValueOnce({ status: 204 })

  await mountDrawer(true)
  const archive = await screen.findByRole('button', {
    name: 'Download all (ZIP)',
  })
  expect(
    screen
      .getByRole('button', { name: 'View files (2)' })
      .getAttribute('aria-expanded')
  ).toBe('false')
  await userEvent.click(archive)
  await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
  expect(api.post).toHaveBeenCalledWith(path, undefined, {
    skipErrorHandler: true,
  })
  expect(api.get).toHaveBeenCalledTimes(1)
})

it('queues an archive for existing statement files and copies its link when ready', async () => {
  const source = jobView({})
  const sourceArtifact = source.artifact
  if (!sourceArtifact) throw new Error('Missing source artifact fixture')
  sourceArtifact.files.push({
    ...sourceArtifact.files[0],
    file_name: 'export.part2.csv',
  })
  const archive = jobView({
    job_id: 'cex_share',
    job_type: 'statement_archive',
    artifact: {
      ...sourceArtifact,
      files: [
        { ...sourceArtifact.files[0], file_name: 'statement-details.zip' },
      ],
    },
  })
  const shareLink =
    'https://downloads.example/statement-details.zip?sig=fixture'
  vi.mocked(api.get).mockImplementation(async (path) => {
    if (path === '/api/billing/exports/cex_share') {
      return { data: { success: true, data: archive } }
    }
    if (path === '/api/billing/exports/cex_share/share-link') {
      return { data: { success: true, data: { url: shareLink } } }
    }
    return { data: { success: true, data: { items: [source] } } }
  })
  vi.mocked(api.post).mockResolvedValueOnce({
    data: {
      success: true,
      data: { ...archive, status: 'queued', artifact: undefined },
    },
  })
  vi.mocked(copyToClipboard).mockResolvedValueOnce(true)

  await mountDrawer(true)
  await userEvent.click(
    await screen.findByRole('button', { name: 'Create 7-day download link' })
  )
  expect(api.post).toHaveBeenCalledWith(
    '/api/billing/exports/cex_a/share-archive',
    undefined,
    { skipErrorHandler: true, skipBusinessError: true }
  )
  await userEvent.click(
    await screen.findByRole('button', { name: 'Copy download link' })
  )
  await waitFor(() => expect(copyToClipboard).toHaveBeenCalledWith(shareLink))
  expect(screen.queryByText(shareLink)).toBeNull()
})

it('shows ZIP packaging without reporting ledger scan progress', async () => {
  const archive = jobView({
    job_id: 'cex_share',
    job_type: 'statement_archive',
    status: 'running',
    progress: { scanned: 0, matched: 0, written: 0, files: 0 },
    artifact: undefined,
  })
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { items: [archive] } },
  })

  await mountDrawer(true)

  expect(await screen.findAllByText('Packaging ZIP')).not.toHaveLength(0)
  expect(screen.getAllByText('Reusing existing CSV files')).not.toHaveLength(0)
  expect(screen.queryByText('Scanned 0 records · 0 matched')).toBeNull()
})

it.each([
  [45, false, 'Packaging ZIP'],
  [111, true, 'Uploading ZIP'],
])(
  'shows archive progress after %i CSV files',
  async (completed, uploading, label) => {
    const archive = jobView({
      job_type: 'statement_archive',
      status: 'running',
      progress: {
        scanned: 0,
        matched: 0,
        written: 0,
        files: 0,
        archive: { packaged_files: completed, total_files: 111, uploading },
      },
      artifact: undefined,
    })
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { items: [archive] } },
    })

    await mountDrawer(true)

    expect(await screen.findAllByText(label)).not.toHaveLength(0)
    expect(
      screen.getAllByText(`${completed} of 111 CSV files packaged`)
    ).not.toHaveLength(0)
  }
)

it('offers regeneration when the personal statement file expires before its status refreshes', async () => {
  const job = jobView({ expires_at: Math.floor(Date.now() / 1000) - 1 })
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: { items: [job] } },
  })

  await mountDrawer(true)
  expect(await screen.findByText('Expired')).toBeTruthy()
  expect(
    screen.getByRole('button', { name: 'Export again with the same filters' })
  ).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Download CSV' })).toBeNull()
})

it('lists jobs with their status and keeps succeeded jobs downloadable', async () => {
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, message: '', data: { items: [jobView({})] } },
  })
  await mountDrawer()
  expect(await screen.findByText('Statement details')).toBeTruthy()
  expect(screen.getByText('Ready to download')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Download' })).toBeTruthy()
})

it('shows dates excluded from the frozen export when it has no files', async () => {
  const job = jobView({
    artifact: {
      files: [],
      line_count: 0,
      size_bytes: 0,
      generated_at: 1789000000,
      expires_at: Math.floor(Date.now() / 1000) + 600,
      missing_report_dates: ['2026-11-08', '2026-11-09', '2026-11-10'],
    },
  })
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: { items: [job] } },
  })

  await mountDrawer(true)

  expect(
    await screen.findByText(
      'Days missing when requested · 2026-11-08, 2026-11-09, 2026-11-10'
    )
  ).toBeTruthy()
  expect(screen.getByText('Partial data')).toBeTruthy()
  expect(screen.queryByText('No records matched this export scope.')).toBeNull()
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

it('offers separate direct links for every file and refreshes expired links', async () => {
  const popup = vi.spyOn(window, 'open')
  const files = ['export.csv', 'export.part2.csv'].map((file_name) => ({
    file_name,
    url: `https://downloads.example/${file_name}`,
    expires_at: Math.floor(Date.now() / 1000) + 600,
    size_bytes: 2048,
    line_count: 100,
    sha256: 'a'.repeat(64),
  }))
  vi.mocked(api.get)
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [jobView({})] } },
    })
    .mockResolvedValueOnce({ data: { success: true, data: { files } } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          files: files.map((f) => ({ ...f, url: `${f.url}?refreshed` })),
        },
      },
    })
  await mountDrawer()
  fireEvent.click(await screen.findByRole('button', { name: 'Download' }))
  for (const file of files) {
    const link = await screen.findByRole('link', {
      name: `Download ${file.file_name}`,
    })
    expect(link.getAttribute('href')).toBe(file.url)
    expect(link.getAttribute('rel')).toContain('noopener')
  }
  expect(popup).not.toHaveBeenCalled()
  fireEvent.click(
    screen.getByRole('button', { name: 'Refresh download links' })
  )
  await waitFor(() =>
    expect(
      screen
        .getByRole('link', { name: 'Download export.csv' })
        .getAttribute('href')
    ).toContain('?refreshed')
  )
  popup.mockRestore()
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
            job_type: 'statement_details',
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

it('does not offer expired signed URLs and lets users renew them', async () => {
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
          files: [
            {
              ...file,
              url: 'https://downloads.example/new',
              expires_at: Math.floor(Date.now() / 1000) + 600,
            },
          ],
        },
      },
    })
  await mountDrawer()
  fireEvent.click(await screen.findByRole('button', { name: 'Download' }))
  expect(
    await screen.findByText('Download links expired. Refresh them to continue.')
  ).toBeTruthy()
  expect(screen.queryByRole('link')).toBeNull()
  fireEvent.click(
    screen.getByRole('button', { name: 'Refresh download links' })
  )
  expect(
    (
      await screen.findByRole('link', { name: 'Download export.csv' })
    ).getAttribute('href')
  ).toBe('https://downloads.example/new')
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
      screen.getByRole('button', { name: 'Regenerate with original filters' })
    ).toBeEnabled()
  }
)

it('freezes only paused work and retains existing downloads', async () => {
  vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          jobView({
            job_id: 'frozen',
            status: 'running',
            paused: true,
            artifact: undefined,
          }),
          jobView({ job_id: 'done', paused: true }),
          jobView({
            job_id: 'ordinary',
            job_type: 'usage_logs',
            status: 'queued',
            artifact: undefined,
          }),
        ],
      },
    },
  })
  await mountDrawer()
  expect(await screen.findByText('Maintenance')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Download' })).toBeEnabled()
  expect(screen.getAllByRole('button', { name: 'Cancel' })).toHaveLength(1)
  expect(screen.getByText('Queued')).toBeVisible()
})

it.each([86400, 30 * 86400])(
  'downloads a prepared ZIP with a short link for a %s second statement',
  async (duration) => {
    const source = jobView({ prepared_archive: true })
    source.filters.end_timestamp = source.filters.start_timestamp + duration
    if (!source.artifact) throw new Error('Missing source artifact')
    const part = source.artifact.files[0]
    source.artifact.files.push({ ...part, file_name: 'part2.csv' })
    const ready = jobView({
      job_id: 'cex_ready',
      job_type: 'statement_archive',
      artifact: {
        ...source.artifact,
        files: [{ ...part, file_name: 'details.zip' }],
      },
    })
    const url = 'https://downloads.example/details.zip'
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(function (this: HTMLAnchorElement) {
        expect(this.href).toBe(url)
      })
    vi.mocked(api.get).mockImplementation(async (path) => {
      if (path === '/api/billing/exports/cex_ready/download') {
        return { data: { success: true, data: { files: [{ ...part, url }] } } }
      }
      if (path === '/api/billing/exports/cex_ready') {
        return { data: { success: true, data: ready } }
      }
      return { data: { success: true, data: { items: [source] } } }
    })
    vi.mocked(api.post).mockResolvedValue({
      data: {
        success: true,
        data: { ...ready, status: 'queued', artifact: undefined },
      },
    })
    await mountDrawer(true)
    await userEvent.click(
      await screen.findByRole('button', { name: 'Download all (ZIP)' })
    )
    await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.post).mock.calls[0][0]).toBe(
      '/api/billing/exports/cex_a/share-archive'
    )
    expect(api.get).not.toHaveBeenCalledWith(
      '/api/billing/exports/cex_ready/share-link',
      expect.anything()
    )
  }
)

it('prepares a resumable ZIP without starting a parallel native download', async () => {
  vi.stubGlobal('showSaveFilePicker', vi.fn())
  vi.stubGlobal('showOpenFilePicker', vi.fn())
  try {
    const source = jobView({ prepared_archive: true })
    if (!source.artifact) throw new Error('Missing source artifact')
    const part = source.artifact.files[0]
    source.artifact.files.push({ ...part, file_name: 'part2.csv' })
    const ready = jobView({
      job_id: 'cex_ready',
      job_type: 'statement_archive',
      artifact: {
        ...source.artifact,
        files: [{ ...part, file_name: 'details.zip' }],
      },
    })
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => {})
    vi.mocked(api.get).mockImplementation(async (path) => ({
      data: {
        success: true,
        data:
          path === '/api/billing/exports/cex_ready'
            ? ready
            : { items: [source] },
      },
    }))
    vi.mocked(api.post).mockResolvedValue({
      data: { success: true, data: ready },
    })
    await mountDrawer(true)
    await userEvent.click(
      await screen.findByRole('button', {
        name: 'Prepare ZIP for resumable download',
      })
    )
    expect(
      await screen.findByRole('button', { name: 'Segmented download' })
    ).toBeEnabled()
    expect(
      screen.getByRole('button', { name: 'Resume from file' })
    ).toBeEnabled()
    expect(click).not.toHaveBeenCalled()
    expect(api.get).not.toHaveBeenCalledWith(
      '/api/billing/exports/cex_ready/download'
    )
  } finally {
    vi.unstubAllGlobals()
  }
})
