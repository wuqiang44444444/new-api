import assert from 'node:assert/strict'

import { describe, test } from 'vitest'

import {
  CHANNEL_TYPE_OPTIONS,
  CHANNEL_TYPE_SEEDANCE_LINK,
} from '../../constants'
import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'
import {
  getCompatibleSeedanceAssetProtocols,
  getDefaultSeedanceAssetProtocol,
  isOfficialSeedanceAssetProtocol,
  seedanceVerificationOptions,
  type SeedanceVideoProtocol,
} from '../seedance-protocol-pairing'
import { publishedSeedanceConfiguration } from './seedance-plugin-fixture'

const seedanceForm = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  seedance_plugin_configuration: publishedSeedanceConfiguration,
  seedance_plugin_version: '1.2.0',
  name: 'seedance',
  type: 67,
  key: 'one-key',
  models: 'seedance-customer-model',
  group: ['default'],
  base_url: 'https://provider.example.com',
  video_upstream_protocol: 'tokensave_media_task_v1' as const,
  asset_upstream_protocol: 'none' as const,
}

describe('Seedance protocol validation', () => {
  test('accepts every published video protocol with hosted assets', () => {
    for (const video of publishedSeedanceConfiguration.videos) {
      const result = channelFormSchema.safeParse({
        ...seedanceForm,
        video_upstream_protocol: video.protocol,
        asset_provider: video.videoImageAssetProtocol ? 'ry' : undefined,
        asset_upstream_protocol: 'none',
      })
      assert.equal(result.success, true, video.protocol)
    }
  })

  test('Vidu requires the published declaration and supports hosted images or no asset library', () => {
    const values = {
      ...seedanceForm,
      video_upstream_protocol: 'vidu_modelark_v3',
    }
    for (const asset of publishedSeedanceConfiguration.assets) {
      const result = channelFormSchema.safeParse({
        ...values,
        asset_upstream_protocol: asset.protocol,
      })
      assert.equal(
        result.success,
        asset.protocol === 'none' ||
          asset.protocol === 'funcloud_material_hosted',
        asset.protocol
      )
    }
    assert.equal(
      channelFormSchema.safeParse({
        ...values,
        seedance_plugin_configuration: undefined,
      }).success,
      false
    )
    assert.equal(
      channelFormSchema.safeParse({
        ...values,
        seedance_plugin_configuration: {
          ...publishedSeedanceConfiguration,
          videos: publishedSeedanceConfiguration.videos.filter(
            (video) => video.protocol !== 'vidu_modelark_v3'
          ),
        },
      }).success,
      false
    )
    assert.equal(
      channelFormSchema.safeParse({
        ...values,
        video_upstream_protocol: 'unknown_protocol',
      }).success,
      false
    )
  })

  test('allows Synlink with shared hosted images and rejects Provider material libraries', () => {
    for (const assetProtocol of [
      'funcloud_material_hosted',
      'none',
      'funcloud_material',
    ] as const) {
      const result = channelFormSchema.safeParse({
        ...seedanceForm,
        video_upstream_protocol: 'synlink_video_v1',
        asset_upstream_protocol: assetProtocol,
      })
      assert.equal(result.success, assetProtocol !== 'funcloud_material')
    }
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'synlink_video_v1',
        publishedSeedanceConfiguration
      ),
      ['funcloud_material_hosted', 'none']
    )
  })
  test('links every video protocol to its default asset library', () => {
    const cases: Array<[SeedanceVideoProtocol, string]> = [
      ['vidu_modelark_v3', 'funcloud_material_hosted'],
      ['modelark_v3_volcengine', 'volcengine_assets_action_v2024_01_01'],
      ['modelark_v3_byteplus', 'byteplus_assets_action_v2024_01_01'],
      ['modelark_v3_cmcc', 'cmcc_aicc_assets_v2'],
      ['tokensave_media_task_v1', 'tokensave_assets_v1'],
      ['moxing_modelark_media_v1', 'moxing_volc_assets_v1'],
      ['ark_media_v1', 'ark_assets_v1'],
      ['feicai_videos_v1', 'none'],
      ['funcloud_modelark_v3', 'funcloud_material'],
      ['funcloud_modelark_v3', 'funcloud_material'],
    ]

    for (const [videoProtocol, assetProtocol] of cases) {
      assert.equal(
        getDefaultSeedanceAssetProtocol(
          videoProtocol,
          publishedSeedanceConfiguration
        ),
        assetProtocol
      )
    }
  })

  test('allows manual disable but never offers an incompatible library', () => {
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'modelark_v3_volcengine',
        publishedSeedanceConfiguration
      ),
      ['volcengine_assets_action_v2024_01_01', 'none']
    )
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'tokensave_media_task_v1',
        publishedSeedanceConfiguration
      ),
      ['tokensave_assets_v1', 'none']
    )
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'moxing_modelark_media_v1',
        publishedSeedanceConfiguration
      ),
      ['moxing_volc_assets_v1', 'none']
    )
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'feicai_videos_v1',
        publishedSeedanceConfiguration
      ),
      ['none']
    )
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'funcloud_modelark_v3',
        publishedSeedanceConfiguration
      ),
      ['funcloud_material', 'funcloud_material_hosted', 'none']
    )
    assert.equal(
      getDefaultSeedanceAssetProtocol(
        'funcloud_modelark_v3',
        publishedSeedanceConfiguration
      ),
      'funcloud_material'
    )
  })

  test('treats domestic and overseas official libraries as credentialed', () => {
    assert.equal(
      isOfficialSeedanceAssetProtocol(
        'volcengine_assets_action_v2024_01_01',
        publishedSeedanceConfiguration
      ),
      true
    )
    assert.equal(
      isOfficialSeedanceAssetProtocol(
        'byteplus_assets_action_v2024_01_01',
        publishedSeedanceConfiguration
      ),
      true
    )
    assert.equal(
      isOfficialSeedanceAssetProtocol(
        'cmcc_aicc_assets_v2',
        publishedSeedanceConfiguration
      ),
      true
    )
    assert.equal(
      isOfficialSeedanceAssetProtocol(
        'tokensave_assets_v1',
        publishedSeedanceConfiguration
      ),
      false
    )
  })

  test('uses the dedicated channel name in the localized type selector', () => {
    assert.deepEqual(
      CHANNEL_TYPE_OPTIONS.find(
        (option) => option.value === CHANNEL_TYPE_SEEDANCE_LINK
      ),
      {
        value: CHANNEL_TYPE_SEEDANCE_LINK,
        label: 'Seedance Dedicated Channel',
      }
    )
  })

  test('accepts a single credential with a code-backed protocol', () => {
    assert.equal(channelFormSchema.safeParse(seedanceForm).success, true)
  })

  test('rejects removed generic protocol identifiers', () => {
    assert.equal(
      channelFormSchema.safeParse({
        ...seedanceForm,
        video_upstream_protocol: 'media_task_v1',
        asset_upstream_protocol: 'relay_assets_v1',
      }).success,
      false
    )
    assert.equal(
      channelFormSchema.safeParse({
        ...seedanceForm,
        video_upstream_protocol: 'funcloud_seedance_v2',
        asset_upstream_protocol: 'funcloud_material_v2',
      }).success,
      false
    )
  })

  test('rejects multi-key and mismatched asset protocols', () => {
    const multiKey = channelFormSchema.safeParse({
      ...seedanceForm,
      multi_key_mode: 'batch',
    })
    assert.equal(multiKey.success, false)

    const mismatchedAsset = channelFormSchema.safeParse({
      ...seedanceForm,
      asset_upstream_protocol: 'ark_assets_v1',
      asset_min_url_ttl_seconds: 3600,
    })
    assert.equal(mismatchedAsset.success, false)
  })

  test('allows the V3 quartet to share the existing material library', () => {
    const mapping =
      '{"v3-standard":"seedance-2-0","v3-fast":"seedance-2-0-fast","v3-mini":"seedance-2-0-mini","v3-next":"seedance-2-5"}'
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      models: 'v3-standard,v3-fast,v3-mini,v3-next',
      model_mapping: mapping,
      video_upstream_protocol: 'funcloud_modelark_v3',
      asset_upstream_protocol: 'funcloud_material',
      asset_min_url_ttl_seconds: 3600,
    })
    assert.equal(result.success, true)
    assert.deepEqual(
      getCompatibleSeedanceAssetProtocols(
        'funcloud_modelark_v3',
        publishedSeedanceConfiguration
      ),
      ['funcloud_material', 'funcloud_material_hosted', 'none']
    )
  })

  test('allows the V3 hosted material library without a Provider fetch window', () => {
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      models: 'v3-hosted',
      model_mapping: '{"v3-hosted":"seedance-2-0"}',
      video_upstream_protocol: 'funcloud_modelark_v3',
      asset_upstream_protocol: 'funcloud_material_hosted',
    })
    assert.equal(result.success, true)
  })

  test('rejects the hosted material library with a non-V3 video protocol', () => {
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      models: 'v3-hosted',
      model_mapping: '{"v3-hosted":"seedance-2"}',
      video_upstream_protocol: 'funcloud_seedance',
      asset_upstream_protocol: 'funcloud_material_hosted',
      asset_min_url_ttl_seconds: 3600,
    })
    assert.equal(result.success, false)
  })

  test('rejects retired FunCloud V2 even with a valid material library', () => {
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      models: 'customer-next',
      model_mapping: '{"customer-next":"seedance-2-5"}',
      video_upstream_protocol: 'funcloud_seedance',
      asset_upstream_protocol: 'funcloud_material',
      asset_min_url_ttl_seconds: 3600,
    })
    assert.equal(result.success, false)
  })

  test('rejects retired FunCloud V2 with multiple mappings', () => {
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      models: 'customer-standard,customer-next',
      model_mapping:
        '{"customer-standard":"seedance-2","customer-next":"seedance-2-5"}',
      video_upstream_protocol: 'funcloud_seedance',
      asset_upstream_protocol: 'funcloud_material',
      asset_min_url_ttl_seconds: 3600,
    })
    assert.equal(result.success, false)
  })

  test('stages hosted JD settings before activation without changing the active pairing', () => {
    const target = publishedSeedanceConfiguration.assets.find(
      (a) => a.protocol === 'jdcloud_assets_v1'
    )
    assert.ok(target)
    const form = {
      ...seedanceForm,
      video_upstream_protocol: 'jdcloud_modelark_v3' as const,
      seedance_plugin_configuration: {
        videos: publishedSeedanceConfiguration.videos.map((v) => ({
          ...v,
          videoImageAssetProtocol: undefined,
        })),
        assets: publishedSeedanceConfiguration.assets.filter(
          (a) => a !== target
        ),
        pendingImageAssets: { jdcloud_modelark_v3: target },
        pendingVersion: '1.10.1',
      },
    }
    assert.equal(channelFormSchema.safeParse(form).success, false)
    const ready = channelFormSchema.parse({
      ...form,
      asset_provider: ' confirmed ',
      asset_provider_project: 'studio',
      asset_min_url_ttl_seconds: 7200,
    })
    const { channel } = transformFormDataToCreatePayload(ready)
    assert.ok(channel.settings)
    const settings = JSON.parse(channel.settings)
    assert.equal(settings.asset_provider, 'confirmed')
    assert.equal(settings.asset_provider_project, 'studio')
    assert.equal(settings.asset_min_url_ttl_seconds, 7200)
    assert.equal(settings.asset_upstream_protocol, 'none')
    assert.equal(channel.seedance_plugin_version, form.seedance_plugin_version)
  })

  test('confirmed tenant replacement drops verification while credential rotation keeps it', () => {
    const input = {
      ...seedanceForm,
      settings: '{"asset_verification_mode":"h5_redirect"}',
      video_upstream_protocol: 'jdcloud_modelark_v3' as const,
      asset_upstream_protocol: 'jdcloud_assets_v1' as const,
      asset_provider: 'ry',
      asset_min_url_ttl_seconds: 3600,
      asset_verification_mode: 'h5_redirect' as const,
    }
    for (const replacement of [false, true]) {
      const payload = transformFormDataToUpdatePayload(
        {
          ...input,
          confirm_asset_tenant_replacement: replacement,
          confirm_asset_tenant_unchanged: !replacement,
        },
        7
      )
      assert.equal(
        JSON.parse(payload.settings || '{}').asset_verification_mode,
        replacement ? undefined : 'h5_redirect'
      )
    }
  })

  test('verification follows the selected library and active declaration', () => {
    const form = {
      ...seedanceForm,
      video_upstream_protocol: 'jdcloud_modelark_v3' as const,
      asset_upstream_protocol: 'jdcloud_assets_v1' as const,
      asset_min_url_ttl_seconds: 3600,
      asset_provider: 'future_route',
      asset_verification_mode: 'h5_redirect' as const,
    }
    for (const change of [
      { asset_provider: ' HS ' },
      { asset_upstream_protocol: 'none' },
    ]) {
      const draft = channelFormSchema.parse({ ...form, ...change })
      const { channel } = transformFormDataToCreatePayload(draft)
      assert.equal(
        JSON.parse(channel.settings || '{}').asset_verification_mode,
        undefined
      )
    }
    for (const change of [
      { asset_verification_mode: 'other' },
      { asset_provider: ' RY ', asset_verification_mode: 'h5_no_redirect' },
      {
        seedance_plugin_configuration: {
          ...publishedSeedanceConfiguration,
          assets: publishedSeedanceConfiguration.assets.map((asset) => ({
            ...asset,
            verification: undefined,
          })),
        },
      },
    ]) {
      const result = channelFormSchema.safeParse({ ...form, ...change })
      assert.equal(result.success, false)
      assert.ok(
        result.error.issues.some(
          (issue) => issue.path[0] === 'asset_verification_mode'
        )
      )
    }
    assert.deepEqual(
      seedanceVerificationOptions(
        publishedSeedanceConfiguration,
        form.asset_upstream_protocol,
        ' RY '
      ).modes,
      ['h5_redirect']
    )
    for (const mode of ['h5_redirect', 'h5_no_redirect', 'none'] as const) {
      const input = { ...form, asset_verification_mode: mode }
      assert.equal(channelFormSchema.safeParse(input).success, true)
      const { channel } = transformFormDataToCreatePayload(input)
      assert.equal(
        JSON.parse(channel.settings || '{}').asset_verification_mode,
        mode === 'none' ? undefined : mode
      )
    }
  })

  test('JD requires an explicit provider for both libraries', () => {
    const form = {
      ...seedanceForm,
      video_upstream_protocol: 'jdcloud_modelark_v3' as const,
      asset_upstream_protocol: 'jdcloud_assets_v1' as const,
      asset_min_url_ttl_seconds: 3600,
    }
    for (const provider of [undefined, '', ' 　']) {
      const result = channelFormSchema.safeParse({
        ...form,
        asset_provider: provider,
      })
      assert.equal(result.success, false)
      assert.ok(
        result.error.issues.some((issue) => issue.path[0] === 'asset_provider')
      )
    }
    for (const project of ['', 'studio']) {
      const input = {
        ...form,
        asset_provider: ' future_route ',
        asset_verification_mode: 'h5_no_redirect' as const,
        asset_provider_project: project,
      }
      assert.equal(channelFormSchema.safeParse(input).success, true)
      const { channel } = transformFormDataToCreatePayload(input)
      const settings = JSON.parse(channel.settings || '{}')
      assert.equal(settings.asset_upstream_protocol, 'jdcloud_assets_v1')
      assert.equal(settings.asset_provider, 'future_route')
      assert.equal(settings.asset_provider_project, project)
      const reopened = transformChannelToFormDefaults(
        channelSchema.parse({
          type: 67,
          name: input.name,
          key: '',
          settings: channel.settings,
          id: 1,
          status: 1,
          created_time: 0,
          test_time: 0,
          response_time: 0,
          balance_updated_time: 0,
        })
      )
      assert.equal(reopened.asset_verification_mode, 'h5_no_redirect')
      assert.equal(reopened.asset_provider, 'future_route')
      assert.equal(reopened.asset_provider_project, project)
      const hosted = transformFormDataToCreatePayload({
        ...input,
        settings: channel.settings,
        asset_upstream_protocol: 'none',
      })
      const saved = JSON.parse(hosted.channel.settings || '{}')
      assert.equal(saved.asset_verification_mode, undefined)
      assert.equal(saved.asset_provider, 'future_route')
      assert.equal(saved.asset_provider_project, project)
      assert.equal(saved.asset_upstream_protocol, 'none')
      assert.equal(saved.asset_min_url_ttl_seconds, 3600)
      assert.equal(
        channelFormSchema.safeParse({
          ...form,
          asset_upstream_protocol: 'none',
        }).success,
        false
      )
    }
  })

  test('accepts BytePlus official video and asset credentials together', () => {
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      video_upstream_protocol: 'modelark_v3_byteplus',
      asset_upstream_protocol: 'byteplus_assets_action_v2024_01_01',
      asset_min_url_ttl_seconds: 3600,
      asset_provider_project: 'project-a',
      asset_region: 'ap-southeast-1',
      asset_access_key_id: 'access-key',
      asset_secret_access_key: 'secret-key',
    })
    assert.equal(result.success, true)
  })

  test('accepts Volcengine official video with its domestic asset library', () => {
    const result = channelFormSchema.safeParse({
      ...seedanceForm,
      video_upstream_protocol: 'modelark_v3_volcengine',
      asset_upstream_protocol: 'volcengine_assets_action_v2024_01_01',
      asset_min_url_ttl_seconds: 3600,
      asset_provider_project: 'default',
      asset_region: 'cn-beijing',
      asset_access_key_id: 'access-key',
      asset_secret_access_key: 'secret-key',
    })
    assert.equal(result.success, true)

    const wrongRegion = channelFormSchema.safeParse({
      ...seedanceForm,
      video_upstream_protocol: 'modelark_v3_volcengine',
      asset_upstream_protocol: 'volcengine_assets_action_v2024_01_01',
      asset_min_url_ttl_seconds: 3600,
      asset_provider_project: 'default',
      asset_region: 'ap-southeast-1',
      asset_access_key_id: 'access-key',
      asset_secret_access_key: 'secret-key',
    })
    assert.equal(wrongRegion.success, false)
  })

  test('accepts CMCC video and separate asset credentials without project fields', () => {
    const form = {
      ...seedanceForm,
      models: 'seedance-2.0-cmcc',
      model_mapping: '{"seedance-2.0-cmcc":"doubao-seedance-2.0"}',
      base_url: 'https://zhenze-huhehaote.cmecloud.cn',
      video_upstream_protocol: 'modelark_v3_cmcc' as const,
      asset_upstream_protocol: 'cmcc_aicc_assets_v2' as const,
      asset_min_url_ttl_seconds: 3600,
      asset_access_key_id: 'access-key',
      asset_secret_access_key: 'secret-key',
    }
    assert.equal(channelFormSchema.safeParse(form).success, true)
    const payload = transformFormDataToCreatePayload(form)
    assert.deepEqual(payload.asset_credential, {
      access_key_id: 'access-key',
      secret_access_key: 'secret-key',
    })
    const settings = JSON.parse(payload.channel.settings || '{}')
    assert.equal(settings.video_upstream_protocol, 'modelark_v3_cmcc')
    assert.equal(settings.asset_upstream_protocol, 'cmcc_aicc_assets_v2')
    assert.equal('asset_provider_project' in settings, false)
    assert.equal('asset_region' in settings, false)
  })

  test('removes Seedance protocol fields when saving a native DoubaoVideo channel', () => {
    const payload = transformFormDataToCreatePayload({
      ...CHANNEL_FORM_DEFAULT_VALUES,
      name: 'native-doubao',
      type: 54,
      key: 'video-key',
      models: 'doubao-video-model',
      settings: JSON.stringify({
        video_upstream_protocol: 'tokensave_media_task_v1',
        asset_upstream_protocol: 'tokensave_assets_v1',
      }),
    })
    const settings = JSON.parse(payload.channel.settings || '{}')
    assert.equal('video_upstream_protocol' in settings, false)
    assert.equal('asset_upstream_protocol' in settings, false)
  })
})

describe('Published Seedance configuration', () => {
  const declaration = {
    videos: [
      {
        protocol: 'modelark_v3_volcengine' as const,
        label: 'Official',
        models: ['provider-model'],
        assetProtocols: [
          'none' as const,
          'volcengine_assets_action_v2024_01_01' as const,
        ],
        defaultAssetProtocol: 'none' as const,
      },
    ],
    assets: [
      {
        protocol: 'none' as const,
        label: 'None',
        groupPolicy: 'none' as const,
        credential: 'none' as const,
      },
      {
        protocol: 'volcengine_assets_action_v2024_01_01' as const,
        label: 'Official',
        groupPolicy: 'default_fallback' as const,
        credential: 'asset_key_pair' as const,
        defaultURLTTLSeconds: 3600,
        project: { required: true },
        region: { required: true, fixed: 'cn-beijing' },
      },
    ],
  }
  const form = {
    ...seedanceForm,
    video_upstream_protocol: 'modelark_v3_volcengine' as const,
    asset_upstream_protocol: 'volcengine_assets_action_v2024_01_01' as const,
    asset_min_url_ttl_seconds: 5,
    asset_provider_project: 'a-project',
    asset_region: 'cn-beijing',
    asset_credential_configured: true,
    seedance_plugin_version: '2.0.0',
    seedance_plugin_configuration: declaration,
  }
  test('uses declaration constraints without converting suggested TTL into a minimum', () => {
    assert.equal(channelFormSchema.safeParse(form).success, true)
    for (const change of [
      { asset_min_url_ttl_seconds: 0 },
      { asset_provider_project: '' },
      { asset_region: 'ap-southeast-1' },
      { asset_credential_configured: false },
      { asset_upstream_protocol: 'ark_assets_v1' },
    ]) {
      assert.equal(
        channelFormSchema.safeParse({ ...form, ...change }).success,
        false
      )
    }
  })
  test('submits the revision without persisting the declaration or its Provider model list', () => {
    const result = channelFormSchema.parse(form)
    const payload = transformFormDataToCreatePayload(result)
    assert.equal(payload.channel.seedance_plugin_version, '2.0.0')
    assert.equal(
      JSON.stringify(payload).includes('seedance_plugin_configuration'),
      false
    )
    assert.equal(JSON.stringify(payload).includes('provider-model'), false)
  })
})
