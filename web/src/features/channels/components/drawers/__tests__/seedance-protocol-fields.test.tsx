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
  // No translation resources: unregistered keys pass through, so option text
  // equals the declared label from the repository artifact.
  await i18next.init({ lng: 'en', fallbackLng: 'en' })
})

// Selector labels are asserted against the published repository artifact, not
// a hand-copied provider list: a declaration change that drops a protocol or
// renames a label must fail here.
function declaredVideoLabel(protocol: string): string {
  const video = publishedSeedanceConfiguration.videos.find(
    (video) => video.protocol === protocol
  )
  if (!video) throw new Error(`missing declared video protocol: ${protocol}`)
  return video.label
}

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
    expect(
      screen.queryByText(/gateway creates upstream image assets/)
    ).toBeNull()
  })

  test('keeps JD video image processing and routing independent of the selected library', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)
    await user.click(
      screen.getByRole('combobox', { name: 'Seedance Video Protocol' })
    )
    await user.click(
      await screen.findByRole('option', { name: 'JD Cloud ModelArk V3' })
    )
    const assets = screen.getByRole('combobox', {
      name: 'Upstream asset library',
    })
    expect(
      screen.getByText(/gateway creates upstream image assets/)
    ).toBeTruthy()
    expect(screen.getByRole('textbox', { name: /Asset Provider/ })).toBeTruthy()
    expect(screen.getByText(/always use the platform library/)).toBeTruthy()
    await user.click(assets)
    await user.click(
      await screen.findByRole('option', { name: 'JD Cloud Asset Library' })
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
    expect(
      screen.getByRole('textbox', { name: 'Provider Project' })
    ).toBeTruthy()
    await user.click(assets)
    await user.click(await screen.findByRole('option', { name: 'Disabled' }))
    expect(
      screen.getByText(/gateway creates upstream image assets/)
    ).toBeTruthy()
    expect(
      screen.queryByRole('combobox', { name: 'Real-person verification' })
    ).toBeNull()
    expect(screen.getByDisplayValue('tdapi')).toBeTruthy()
    expect(
      screen.getByRole('textbox', { name: 'Provider Project' })
    ).toBeTruthy()
  })

  test('uses wide selectors and links the selected video provider to its asset library', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)

    const volcengineAssetLabel = declaredAsset(
      'volcengine_assets_action_v2024_01_01'
    ).label
    const videoTrigger = screen.getByRole('combobox', {
      name: 'Seedance Video Protocol',
    })
    const assetTrigger = screen.getByRole('combobox', {
      name: 'Upstream asset library',
    })
    expect(videoTrigger.className).toContain('max-w-2xl')
    expect(assetTrigger.className).toContain('max-w-2xl')
    expect(assetTrigger.textContent).toContain(volcengineAssetLabel)

    await user.click(assetTrigger)
    const initialListbox = await screen.findByRole('listbox')
    const assetPopup = document.querySelector<HTMLElement>(
      '[data-slot="select-content"]'
    )
    expect(assetPopup?.className).toContain('sm:min-w-[36rem]')
    expect(
      within(initialListbox).getByRole('option', {
        name: volcengineAssetLabel,
      })
    ).toBeTruthy()
    expect(
      within(initialListbox).queryByRole('option', {
        name: declaredAsset('byteplus_assets_action_v2024_01_01').label,
      })
    ).toBeNull()
    await user.keyboard('{Escape}')

    await user.click(videoTrigger)
    await user.click(
      await screen.findByRole('option', {
        name: declaredVideoLabel('moxing_modelark_media_v1'),
      })
    )

    expect(assetTrigger.textContent).toContain(
      declaredAsset('moxing_volc_assets_v1').label
    )
  })

  test('labels the URL-only protocol and selects no asset library', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)

    const feicaiLabel = declaredVideoLabel('feicai_videos_v1')
    const videoTrigger = screen.getByRole('combobox', {
      name: 'Seedance Video Protocol',
    })
    const assetTrigger = screen.getByRole('combobox', {
      name: 'Upstream asset library',
    })

    await user.click(videoTrigger)
    await user.click(await screen.findByRole('option', { name: feicaiLabel }))

    expect(videoTrigger.textContent).toContain(feicaiLabel)
    expect(assetTrigger.textContent).toContain('Disabled')
  })

  test('pairs FunCloud ModelArk V3 with the FunCloud material library', async () => {
    const user = userEvent.setup()
    render(<SeedanceProtocolFieldsHarness />)

    const videoTrigger = screen.getByRole('combobox', {
      name: 'Seedance Video Protocol',
    })
    const assetTrigger = screen.getByRole('combobox', {
      name: 'Upstream asset library',
    })
    await user.click(videoTrigger)
    await user.click(
      await screen.findByRole('option', {
        name: declaredVideoLabel('funcloud_modelark_v3'),
      })
    )

    expect(assetTrigger.textContent).toContain(
      declaredAsset('funcloud_material').label
    )
    await user.click(assetTrigger)
    const listbox = await screen.findByRole('listbox')
    expect(
      within(listbox).getByRole('option', {
        name: declaredAsset('funcloud_material').label,
      })
    ).toBeTruthy()
  })
})
