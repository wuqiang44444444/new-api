import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  getCoreRowModel,
  useReactTable,
  type RowSelectionState,
} from '@tanstack/react-table'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  ChannelBatchDialog,
  type BatchSelection,
} from '../channel-batch-dialog'
import { DataTableBulkActions } from '../data-table-bulk-actions'

const originalAuth = useAuthStore.getState().auth

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

const channels = [
  { id: 1, type: 26 },
  { id: 2, type: 3, review_status: 'pending', review_version: 'rev2' },
  { id: 3, type: 3, review_status: 'pending', review_version: 'rev3' },
]

const tagged = [{ id: 99, type: 0, children: channels }]

function SelectedTagChildren() {
  const table = useReactTable<
    (typeof channels)[number] & { children?: typeof channels }
  >({
    data: tagged,
    columns: [{ accessorKey: 'id' }],
    getSubRows: (row) => row.children,
    enableRowSelection: (row) => !row.original.children,
    initialState: { rowSelection: { '0.1': true, '0.2': true } },
    getCoreRowModel: getCoreRowModel(),
  })
  return <DataTableBulkActions table={table} />
}

test('tag mode counts selected child channels and applies the proxy only to those IDs', async () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'batch', role: ROLE.SUPER_ADMIN },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, count: 2 } })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SelectedTagChildren />
    </QueryClientProvider>
  )
  expect(
    screen.getByRole('toolbar', { name: /2 selected records/ })
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Review selected' })).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Enable selected channels' })
  ).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Proxy settings' }))
  await user.type(
    await screen.findByLabelText('Proxy Address'),
    'http://localhost:8080'
  )
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/proxy',
    { ids: [2, 3], proxy: 'http://localhost:8080' },
    expect.anything()
  )
})

function SelectedChannels() {
  const [rowSelection, onRowSelectionChange] = useState<RowSelectionState>({
    1: true,
    2: true,
  })
  const table = useReactTable({
    columns: [{ accessorKey: 'id' }],
    data: channels,
    state: { rowSelection },
    onRowSelectionChange,
    getCoreRowModel: getCoreRowModel(),
  })
  return <DataTableBulkActions table={table} />
}

test('the toolbar edits the selected channels only and clears the selection after success', async () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'batch', role: ROLE.SUPER_ADMIN },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, count: 2 } })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SelectedChannels />
    </QueryClientProvider>
  )
  const review = screen.getByRole('button', { name: 'Review selected' })
  expect(review).toHaveTextContent('Review selected')
  expect(review.querySelector('svg')).toBeNull()
  expect(screen.getByRole('button', { name: 'Proxy settings' })).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Request & Response' }))
  await user.click(
    await screen.findByRole('combobox', { name: 'Parameter Override' })
  )
  await user.click(await screen.findByRole('option', { name: 'Replace' }))
  await user.click(screen.getByRole('button', { name: 'New Format Template' }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(screen.queryByRole('toolbar')).not.toBeInTheDocument()
  )
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/request-settings',
    {
      ids: [2, 3],
      fields: {
        param_override: {
          operations: [
            {
              mode: 'move',
              from: 'max_tokens',
              to: 'max_completion_tokens',
              conditions: [{ path: 'max_tokens', mode: 'gt', value: 0 }],
            },
          ],
        },
      },
    },
    expect.anything()
  )
})

test('an administrator without channel write permissions cannot open either editor', () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 2, username: 'reader', role: ROLE.ADMIN },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SelectedChannels />
    </QueryClientProvider>
  )
  expect(screen.getByRole('toolbar')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Proxy settings' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Request & Response' })
  ).not.toBeInTheDocument()
})

function setup(kind: BatchSelection['kind'], types = [3, 14], canBind = false) {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, count: types.length } })
  const user = userEvent.setup()
  const onSuccess = vi.fn()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelBatchDialog
        kind={kind}
        canBind={canBind}
        channels={types.map((type, i) => ({
          id: i + 2,
          type,
          setting: type === 61 ? '{"task_plugin_key":"batch-ws"}' : undefined,
        }))}
        onSuccess={onSuccess}
        onClose={() => {}}
      />
    </QueryClientProvider>
  )
  const select = async (name: string, option: string) => {
    await user.click(screen.getByRole('combobox', { name }))
    await user.click(await screen.findByRole('option', { name: option }))
  }
  return {
    post,
    user,
    onSuccess,
    select,
    save: () =>
      user.click(screen.getByRole('button', { name: 'Save changes' })),
  }
}

test('provider plugins expose only the capabilities shared with the selected OpenAI channel', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: [{ key: 'batch-ws', provider: true, responsesWebsocket: true }],
    },
  })
  const { select, save, post } = setup('request', [1, 61], true)
  await screen.findByText('Enable Responses WebSocket')
  expect(screen.queryByText('Allow speed passthrough')).not.toBeInTheDocument()
  await select('Enable Responses WebSocket', 'Enable')
  await select('Allow service_tier passthrough', 'Enable')
  await save()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/request-settings',
    {
      ids: [2, 3],
      fields: { allow_service_tier: true, responses_websocket_enabled: true },
    },
    expect.anything()
  )
})

test('the JSON editor sends an object for parameter overrides and never submits malformed JSON', async () => {
  const { select, save, post, user } = setup('request', [3])
  await select('Parameter Override', 'Replace')
  const editor = screen.getByRole('textbox', { name: 'Parameter Override' })
  await user.click(editor)
  await user.paste('invalid')
  await save()
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid JSON format'
  )
  expect(post).not.toHaveBeenCalled()
  await user.clear(editor)
  await user.paste(
    '{"operations":[{"mode":"move","from":"max_tokens","to":"max_completion_tokens"}]}'
  )
  await save()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/request-settings',
    {
      ids: [2],
      fields: {
        param_override: {
          operations: [
            { mode: 'move', from: 'max_tokens', to: 'max_completion_tokens' },
          ],
        },
      },
    },
    expect.anything()
  )
})

test('an invalid proxy never clears the existing proxy and a corrected address is sent once for both channels', async () => {
  const { post, user, save } = setup('proxy')
  const input = screen.getByLabelText('Proxy Address')
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  await user.type(input, 'bad')
  await save()
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.clear(input)
  await user.type(input, 'socks5h://localhost:9000')
  await save()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/proxy',
    { ids: [2, 3], proxy: 'socks5h://localhost:9000' },
    expect.anything()
  )
})

test('explicit clearing never submits an address', async () => {
  const { post, user } = setup('proxy', [3])
  await user.click(screen.getByRole('checkbox'))
  expect(screen.getByLabelText('Proxy Address')).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Clear proxy' }))
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/proxy',
    { ids: [2], clear: true },
    expect.anything()
  )
})

test('mixed channel types submit only common fields explicitly changed, including false and clear', async () => {
  const { select, user, post, save } = setup('request')
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  expect(
    screen.queryByText('Enable Responses WebSocket')
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText('Request processing plugins')
  ).not.toBeInTheDocument()
  await select('Response Usage Field Filters', 'Replace')
  await user.type(
    screen.getByRole('textbox', { name: 'Response Usage Field Filters' }),
    'usage.cost{Enter}usage.cost_nano_usd'
  )
  await select('Thinking to Content', 'Disable')
  await select('Parameter Override', 'Clear')
  await select('System Prompt', 'Clear')
  await select('System Prompt', 'Keep unchanged')
  await save()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/batch/request-settings',
    {
      ids: [2, 3],
      fields: {
        response_usage_filters: ['usage.cost', 'usage.cost_nano_usd'],
        thinking_to_content: false,
        param_override: {},
      },
    },
    expect.anything()
  )
})

test('empty replacements and invalid filters cannot overwrite a field, and a server rejection preserves the draft', async () => {
  const { select, user, post, save, onSuccess } = setup('request', [3, 3])
  expect(screen.getByText('Enable Responses WebSocket')).toBeVisible()
  await select('Upstream Response Header Filters', 'Replace')
  await save()
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Enter a value or select Clear.'
  )
  const input = screen.getByRole('textbox', {
    name: 'Upstream Response Header Filters',
  })
  await user.type(input, '*')
  await save()
  expect(post).not.toHaveBeenCalled()
  await user.clear(input)
  await user.type(input, 'X-Gm-*')
  post.mockResolvedValueOnce({ data: { success: false, error: 'commit' } })
  await save()
  await waitFor(() =>
    expect(screen.getByRole('alert')).toHaveTextContent('Batch update failed')
  )
  expect(input).toHaveValue('X-Gm-*')
  expect(onSuccess).not.toHaveBeenCalled()
})

test('request body passthrough requires acknowledgment before the batch is sent', async () => {
  const { select, user, post, save } = setup('request')
  await select('Pass Through Body', 'Enable')
  await save()
  expect(post).not.toHaveBeenCalled()
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(post).toHaveBeenCalledOnce()
})
