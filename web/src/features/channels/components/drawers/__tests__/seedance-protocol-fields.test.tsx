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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { useForm } from 'react-hook-form'
import { I18nextProvider } from 'react-i18next'
import { beforeAll, describe, expect, test } from 'vitest'

import { Form } from '@/components/ui/form'

import { publishedSeedanceConfiguration } from '../../../lib/__tests__/seedance-plugin-fixture'
import type { AssetTenantBoundaryChange } from '../../../lib/asset-tenant-boundary'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  type ChannelFormValues,
} from '../../../lib/channel-form'
import { SeedanceProtocolFields } from '../seedance-protocol-fields'

beforeAll(async () => {
  await i18next.init({ lng: 'en', fallbackLng: 'en' })
})

function declaredAsset(protocol: string) {
  const asset = publishedSeedanceConfiguration.assets.find(
    (asset) => asset.protocol === protocol
  )
  if (!asset) throw new Error(`missing declared asset protocol: ${protocol}`)
  return asset
}

function SeedanceProtocolFieldsHarness(
  props: {
    pendingUpgrade?: boolean
    verifiedJD?: boolean
    existingFeicai?: boolean
    models?: string
    modelMapping?: string
    boundaryChanges?: AssetTenantBoundaryChange[]
  } = {}
) {
  const configuration = props.pendingUpgrade
    ? {
        ...publishedSeedanceConfiguration,
        videos: publishedSeedanceConfiguration.videos.map((v) => ({
          ...v,
          videoImageAssetProtocol: undefined,
        })),
        pendingVersion: '1.10.1',
        pendingImageAssets: {
          jdcloud_modelark_v3: declaredAsset('jdcloud_assets_v1'),
        },
      }
    : publishedSeedanceConfiguration
  const form = useForm<ChannelFormValues>({
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type: 67,
      models: props.models || '',
      model_mapping: props.modelMapping || '',
      video_upstream_protocol: props.pendingUpgrade
        ? 'jdcloud_modelark_v3'
        : 'modelark_v3_volcengine',
      asset_upstream_protocol: props.pendingUpgrade
        ? 'none'
        : 'volcengine_assets_action_v2024_01_01',
      ...(props.existingFeicai && {
        video_upstream_protocol: 'feicai_videos_v1',
        asset_upstream_protocol: 'none',
      }),
      ...(props.verifiedJD && {
        video_upstream_protocol: 'jdcloud_modelark_v3',
        asset_upstream_protocol: 'jdcloud_assets_v1',
        asset_provider: 'ry',
        asset_verification_mode: 'h5_redirect',
      }),
    },
  })

  return (
    <I18nextProvider i18n={i18next}>
      <Form {...form}>
        <SeedanceProtocolFields
          control={form.control}
          sensitiveLocked={false}
          boundaryChanges={props.boundaryChanges}
          configuration={configuration}
        />
      </Form>
    </I18nextProvider>
  )
}

describe('Seedance protocol fields', () => {
  test('undoing a tenant change restores the draft verification choice, including an explicit disable', async () => {
    const user = userEvent.setup()
    const { rerender } = render(<SeedanceProtocolFieldsHarness verifiedJD />)
    const mode = () =>
      screen.getByRole('combobox', { name: 'Real-person verification' })
    const changed = (
      <SeedanceProtocolFieldsHarness
        verifiedJD
        boundaryChanges={[
          { field: 'asset_provider', previous: 'ry', next: 'hs' },
        ]}
      />
    )
    const original = <SeedanceProtocolFieldsHarness verifiedJD />
    expect(mode().textContent).toContain(
      'H5 verification with required redirect'
    )
    const provider = screen.getByRole('textbox', { name: /Asset Provider/ })
    await user.clear(provider)
    await user.type(provider, 'hs')
    rerender(changed)
    expect(mode().hasAttribute('disabled')).toBe(true)
    expect(mode().textContent).toContain('No real-person verification')
    await user.clear(provider)
    await user.type(provider, 'ry')
    rerender(original)
    expect(mode().hasAttribute('disabled')).toBe(false)
    expect(mode().textContent).toContain(
      'H5 verification with required redirect'
    )
    await user.click(mode())
    await user.click(
      await screen.findByRole('option', { name: 'No real-person verification' })
    )
    rerender(changed)
    rerender(original)
    expect(mode().textContent).toContain('No real-person verification')
  })

  test('explains the channel asset boundary and lists the sharing models', () => {
    render(<SeedanceProtocolFieldsHarness models='seedance-a, seedance-b' />)

    expect(
      screen.getByText('Asset library boundary: this channel')
    ).toBeTruthy()
    expect(
      screen.getByText(
        'Models sharing this asset library: seedance-a, seedance-b'
      )
    ).toBeTruthy()
  })

  test('shows the exact in-form warning when a boundary field changes', () => {
    render(
      <SeedanceProtocolFieldsHarness
        boundaryChanges={[
          {
            field: 'asset_provider_project',
            previous: 'default',
            next: 'lumen-test',
          },
        ]}
      />
    )

    expect(
      screen.getByText('This save will replace the asset tenant')
    ).toBeTruthy()
    expect(screen.getByText(/default.*lumen-test/)).toBeTruthy()
  })

  test('previews the upgrade fields without advertising active JD image preparation', () => {
    render(<SeedanceProtocolFieldsHarness pendingUpgrade />)
    expect(screen.getByText(/Before activating version 1\.10\.1/)).toBeTruthy()
    expect(screen.getByRole('textbox', { name: /Asset Provider/ })).toBeTruthy()
    expect(screen.getByText(/receives image URLs directly/)).toBeTruthy()
    expect(screen.queryByText(/verified image inputs/)).toBeNull()
  })

  test('keeps JD video image processing and routing independent of the selected library', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)
    await user.click(screen.getByRole('combobox', { name: 'Channel provider' }))
    await user.click(
      await screen.findByRole('option', { name: 'JD Cloud' })
    )
    const assets = screen.getByRole('radiogroup', {
      name: 'Asset library management',
    })
    expect(screen.getByText(/verified image inputs/)).toBeTruthy()
    expect(screen.getByRole('textbox', { name: /Asset Provider/ })).toBeTruthy()
    await user.click(
      within(assets).getByRole('radio', { name: 'Upstream Asset Library' })
    )
    const provider = screen.getByRole('textbox', { name: /Asset Provider/ })
    expect(provider.getAttribute('aria-required')).toBe('true')
    await user.type(provider, 'tdapi')
    const verification = screen.getByRole('combobox', {
      name: 'Real-person verification',
    })
    await user.click(verification)
    await user.click(
      await screen.findByRole('option', {
        name: 'H5 verification without redirect',
      })
    )
    expect(verification.textContent).toContain(
      'H5 verification without redirect'
    )
    await user.clear(provider)
    await user.type(provider, 'hs')
    expect(verification.textContent).toContain('No real-person verification')
    expect(verification.hasAttribute('disabled')).toBe(true)
    await user.clear(provider)
    await user.type(provider, 'tdapi')
    await user.click(screen.getByRole('button', { name: 'Advanced Settings' }))
    expect(
      screen.getByRole('textbox', { name: 'Provider Project' })
    ).toBeTruthy()
    await user.click(
      within(assets).getByRole('radio', {
        name: 'Platform Hosted Asset Library',
      })
    )
    expect(screen.getByText(/verified image inputs/)).toBeTruthy()
    expect(
      screen.queryByRole('combobox', { name: 'Real-person verification' })
    ).toBeNull()
    expect(screen.getByDisplayValue('tdapi')).toBeTruthy()
    expect(
      screen.getByRole('textbox', { name: 'Provider Project' })
    ).toBeTruthy()
  })

  test('offers the same two management modes when the video provider changes', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)

    const videoTrigger = screen.getByRole('combobox', {
      name: 'Channel provider',
    })
    const assets = screen.getByRole('radiogroup', {
      name: 'Asset library management',
    })
    const hosted = within(assets).getByRole('radio', {
      name: 'Platform Hosted Asset Library',
    })
    const upstream = within(assets).getByRole('radio', {
      name: 'Upstream Asset Library',
    })
    expect(within(assets).getAllByRole('radio')).toHaveLength(2)
    expect(upstream).toBeChecked()

    await user.click(videoTrigger)
    await user.click(
      await screen.findByRole('option', { name: 'Moxing' })
    )

    expect(hosted).toBeChecked()
    expect(upstream).not.toBeChecked()
    await user.click(hosted)
    await user.keyboard('{ArrowDown}')
    expect(upstream).toBeChecked()
  })

  test('excludes Feicai and Ark Proxy from provider selection', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)

    await user.click(screen.getByRole('combobox', { name: 'Channel provider' }))
    await screen.findByRole('option', { name: 'JD Cloud' })
    expect(
      screen.queryByRole('option', { name: /Feicai|Ark (Media|Proxy)/ })
    ).toBeNull()
  })

  test('shows the saved Feicai provider and hosted library on existing channels', () => {
    render(<SeedanceProtocolFieldsHarness existingFeicai />)

    const videoTrigger = screen.getByRole('combobox', {
      name: 'Channel provider',
    })
    const assets = screen.getByRole('radiogroup', {
      name: 'Asset library management',
    })

    expect(videoTrigger).toHaveTextContent('Feicai')
    expect(within(assets).getAllByRole('radio')).toHaveLength(1)
    expect(
      within(assets).getByRole('radio', {
        name: 'Platform Hosted Asset Library',
      })
    ).toBeChecked()
  })

  test('pairs FunCloud with the FunCloud material library', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)

    const videoTrigger = screen.getByRole('combobox', {
      name: 'Channel provider',
    })
    const assets = screen.getByRole('radiogroup', {
      name: 'Asset library management',
    })
    await user.click(videoTrigger)
    await user.click(
      await screen.findByRole('option', { name: 'FunCloud' })
    )

    expect(within(assets).getAllByRole('radio')).toHaveLength(2)
    expect(
      within(assets).getByRole('radio', {
        name: 'Platform Hosted Asset Library',
      })
    ).toBeChecked()
    await user.click(
      within(assets).getByRole('radio', { name: 'Upstream Asset Library' })
    )
    expect(
      screen.getByText(
        'Saving creates or reuses the default group. If preparation fails, no changes are saved.'
      )
    ).toBeTruthy()
  })
})
