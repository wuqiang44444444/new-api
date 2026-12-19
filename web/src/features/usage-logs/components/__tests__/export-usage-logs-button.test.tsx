import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { ExportUsageLogsButton } from '../export-usage-logs-button'

const state = vi.hoisted(() => ({
  search: {} as Record<string, unknown>,
  admin: false,
  submit: vi.fn().mockResolvedValue({}),
  error: vi.fn(),
}))
vi.mock('@tanstack/react-router', () => ({
  getRouteApi: () => ({ useSearch: () => state.search }),
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { log_export_enabled: true } }),
}))
vi.mock('../usage-logs-provider', () => ({
  useLogsViewScope: () => ({ isAdminView: state.admin }),
}))
vi.mock('@/features/billing-reconciliation/export-api', () => ({
  submitUsageLogs: state.submit,
}))
vi.mock('@/features/billing-reconciliation/export-jobs-drawer', () => ({
  ExportJobsDrawer: () => null,
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: state.error } }))

beforeEach(() => {
  vi.clearAllMocks()
  state.admin = false
  state.search = { startTime: 1234000, endTime: 1567000 }
})
afterEach(cleanup)

it('requires an explicit customer when viewing all users', () => {
  state.admin = true
  render(<ExportUsageLogsButton window={{ start: 1000, end: 2000 }} />)
  fireEvent.click(screen.getByRole('button', { name: 'Export usage records' }))
  expect(state.error).toHaveBeenCalledWith('Select customer')
  expect(state.submit).not.toHaveBeenCalled()
})

it('submits the explicit administrator username to resolve a stable customer ID', async () => {
  state.admin = true
  state.search = {
    ...state.search,
    username: 'customer',
    model: 'model%',
    type: ['6'],
  }
  render(<ExportUsageLogsButton window={{ start: 1000, end: 2000 }} />)
  fireEvent.click(screen.getByRole('button', { name: 'Export usage records' }))
  await waitFor(() =>
    expect(state.submit).toHaveBeenCalledWith(
      expect.objectContaining({
        username: 'customer',
        model_name: 'model%',
        log_types: [6],
        start_timestamp: 1000,
        end_timestamp: 2001,
      }),
      { username: 'customer' }
    )
  )
})

it('uses self scope after an administrator switches to only mine', async () => {
  state.search = {
    ...state.search,
    username: 'another',
    channel: '3',
    group: 'vip',
    token: 'key',
    requestId: 'req',
  }
  render(<ExportUsageLogsButton window={{ start: 1000, end: 2000 }} />)
  fireEvent.click(screen.getByRole('button', { name: 'Export usage records' }))
  await waitFor(() =>
    expect(state.submit).toHaveBeenCalledWith(
      expect.objectContaining({
        group: 'vip',
        token_name: 'key',
        request_id: 'req',
        username: undefined,
        channel_id: undefined,
      }),
      undefined
    )
  )
})
