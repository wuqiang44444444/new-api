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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { I18nextProvider } from 'react-i18next'
import { beforeAll, describe, expect, test, vi } from 'vitest'

import { Form } from '@/components/ui/form'

import {
  createOrReuseChannelDefaultAssetGroup,
  getChannelDefaultAssetGroup,
  testChannelAssetAction,
} from '../../../api'
import { publishedSeedanceConfiguration } from '../../../lib/__tests__/seedance-plugin-fixture'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  type ChannelFormValues,
} from '../../../lib/channel-form'
import { OfficialChannelConnectivityPanel } from '../official-channel-connectivity-panel'

vi.mock('../../../api', async (importOriginal) => {
  const original = await importOriginal<typeof import('../../../api')>()
  return {
    ...original,
    createOrReuseChannelDefaultAssetGroup: vi.fn(),
    getChannelDefaultAssetGroup: vi.fn(),
    testChannelAssetAction: vi.fn(),
  }
})

vi.mock('sonner', () => ({
  toast: { error: vi.fn(), success: vi.fn() },
}))

beforeAll(async () => {
  await i18next.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} } },
  })
})

function ConnectivityPanelHarness(props: {
  jdHosted?: boolean
  tokenSave?: boolean
  hosted?: boolean
}) {
  let assetProtocol: ChannelFormValues['asset_upstream_protocol'] =
    props.tokenSave
      ? 'tokensave_assets_v1'
      : 'volcengine_assets_action_v2024_01_01'
  let videoProtocol: ChannelFormValues['video_upstream_protocol'] =
    props.tokenSave ? 'tokensave_media_task_v1' : 'modelark_v3_volcengine'
  if (props.jdHosted) {
    assetProtocol = 'none'
    videoProtocol = 'jdcloud_modelark_v3'
  }
  if (props.hosted) {
    assetProtocol = 'funcloud_material_hosted'
    videoProtocol = 'funcloud_modelark_v3'
  }
  const form = useForm<ChannelFormValues>({
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type: 67,
      seedance_plugin_configuration: publishedSeedanceConfiguration,
      video_upstream_protocol: videoProtocol,
      asset_upstream_protocol: assetProtocol,
    },
  })
  const [queryClient] = useState(
    () =>
      new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
  )

  return (
    <I18nextProvider i18n={i18next}>
      <QueryClientProvider client={queryClient}>
        <Form {...form}>
          <OfficialChannelConnectivityPanel
            channelId={27}
            control={form.control}
            credentialConfigured={!props.jdHosted}
            savedAssetProtocol={assetProtocol}
            savedVideoProtocol={videoProtocol}
            sensitiveLocked={false}
            onCredentialCleared={vi.fn()}
          />
        </Form>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

describe('Official channel default asset group', () => {
  test('offers the video default group even when the public library is hosted', async () => {
    vi.mocked(getChannelDefaultAssetGroup).mockResolvedValue({
      success: true,
      data: { supported: true, configured: false, name: 'aigctokenaigeneral' },
    })
    render(<ConnectivityPanelHarness jdHosted />)
    expect(await screen.findByText('Not configured')).toBeTruthy()
    expect(
      screen
        .getByRole('button', { name: 'Create or reuse default asset group' })
        .hasAttribute('disabled')
    ).toBe(false)
  })

  test('shows that no system asset group is required when the saved protocol does not support one', async () => {
    vi.mocked(getChannelDefaultAssetGroup).mockResolvedValue({
      success: true,
      data: { supported: false, configured: false, name: 'aigctokenaigeneral' },
    })
    render(<ConnectivityPanelHarness hosted />)

    expect(
      await screen.findByText('No system asset group required')
    ).toBeTruthy()
    expect(
      screen.queryByText('Unable to load default asset group status.')
    ).toBeNull()
    expect(
      screen.queryByRole('button', {
        name: 'Create or reuse default asset group',
      })
    ).toBeNull()
    expect(
      screen.queryByText(
        'Creates or reuses the system group {{name}} for this channel.'
      )
    ).toBeNull()
  })

  test('keeps a failed status request distinct from a protocol that needs no system group', async () => {
    vi.mocked(getChannelDefaultAssetGroup).mockRejectedValue(
      new Error('network unavailable')
    )
    render(<ConnectivityPanelHarness />)

    expect(
      await screen.findByText('Unable to load default asset group status.')
    ).toBeTruthy()
    expect(screen.queryByText('No system asset group required')).toBeNull()
    expect(
      screen
        .getByRole('button', { name: 'Create or reuse default asset group' })
        .hasAttribute('disabled')
    ).toBe(true)
  })

  test('shows the action below connectivity tests and refreshes configured status', async () => {
    vi.mocked(getChannelDefaultAssetGroup).mockResolvedValue({
      success: true,
      data: {
        supported: true,
        configured: false,
        name: 'aigctokenaigeneral',
      },
    })
    vi.mocked(createOrReuseChannelDefaultAssetGroup).mockResolvedValue({
      success: true,
      data: {
        supported: true,
        configured: true,
        name: 'aigctokenaigeneral',
        action: 'created',
      },
    })
    const user = userEvent.setup()

    render(<ConnectivityPanelHarness />)

    const testButton = screen.getByRole('button', { name: 'Test Asset Action' })
    const groupButton = await screen.findByRole('button', {
      name: 'Create or reuse default asset group',
    })
    expect(await screen.findByText('Not configured')).toBeTruthy()
    expect(
      testButton.compareDocumentPosition(groupButton) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()

    await user.click(groupButton)

    await waitFor(() => {
      expect(createOrReuseChannelDefaultAssetGroup).toHaveBeenCalledWith(27)
      expect(screen.getByText('Configured')).toBeTruthy()
    })
  })
})

test('TokenSave shows why its read-only test is disabled and sends no test request', async () => {
  vi.mocked(getChannelDefaultAssetGroup).mockResolvedValue({
    success: true,
    data: { supported: true, configured: true, name: 'aigctokenaigeneral' },
  })
  vi.mocked(testChannelAssetAction).mockClear()
  render(<ConnectivityPanelHarness tokenSave />)
  const button = screen.getByRole('button', { name: 'Test Asset Library' })
  expect(button.hasAttribute('disabled')).toBe(true)
  expect(
    screen.getByText(
      'Read-only connectivity testing is not supported for this asset protocol.'
    )
  ).toBeTruthy()
  expect(
    screen.queryByText(
      'Lists at most one asset and never creates or deletes an upstream resource.'
    )
  ).toBeNull()
  expect(
    screen.queryByText(
      'The saved asset channel is tested with a read-only list request.'
    )
  ).toBeNull()
  await userEvent.setup().click(button)
  expect(testChannelAssetAction).not.toHaveBeenCalled()
})
