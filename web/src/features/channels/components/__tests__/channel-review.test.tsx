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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelSchema, type Channel } from '../../types'
import { ChannelReviewAction } from '../channel-review-action'
import { ChannelsProvider } from '../channels-provider'

const originalAuth = useAuthStore.getState().auth

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

function setup(
  channels: Channel[],
  role: number = ROLE.SUPER_ADMIN,
  grants: Record<string, boolean> = {}
) {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 1,
        username: 'reviewer',
        role,
        permissions: { admin_permissions: { channel: grants } },
      },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: channels.length } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <ChannelReviewAction channels={channels} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  return { user: userEvent.setup(), post }
}

const first = channelSchema.parse({
  id: 5,
  type: 1,
  name: 'First',
  models: 'alpha',
  tpm_limit: 5000000,
  group: 'default',
  key: '',
  status: 2,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  review_status: 'pending',
  review_version: 'rev1',
})
const second = { ...first, id: 6, name: 'Second', review_version: 'rev2' }

test('confirming approval submits both displayed versions and enables the channels', async () => {
  const { user, post } = setup([first, second])
  await user.click(screen.getByRole('button', { name: 'Review channels' }))
  expect(screen.getByText(/#5 · First/)).toBeVisible()
  expect(screen.getAllByText(/Input TPM limit.*5.000.000/)).toHaveLength(2)
  expect(screen.getByText(/#6 · Second/)).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Approve and enable' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/bulk/review',
      {
        ids: [5, 6],
        versions: { 5: 'rev1', 6: 'rev2' },
        decision: 'approve',
      },
      expect.anything()
    )
  )
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
})

test('cancelling review leaves the channel pending without sending a request', async () => {
  const { user, post } = setup([first])
  await user.click(screen.getByRole('button', { name: 'Review channels' }))
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'Review channels' })).toBeEnabled()
})

test.each(['read', 'sensitive_write', 'operate'])(
  'an administrator missing %s has no review action',
  (missing) => {
    setup([first], ROLE.ADMIN, {
      read: true,
      sensitive_write: true,
      operate: true,
      [missing]: false,
    })
    expect(
      screen.queryByRole('button', { name: 'Review channels' })
    ).not.toBeInTheDocument()
  }
)

test('a mixed selection cannot silently approve only the pending subset', () => {
  setup([first, { ...second, review_status: 'approved' }])
  expect(
    screen.queryByRole('button', { name: 'Review channels' })
  ).not.toBeInTheDocument()
})
