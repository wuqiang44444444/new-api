import type { ChannelFormValues } from './channel-form'
import type { SeedancePluginConfiguration } from './seedance-plugin-configuration'

export type SeedanceVideoProtocol = NonNullable<
  ChannelFormValues['video_upstream_protocol']
>
export type SeedanceAssetProtocol = NonNullable<
  ChannelFormValues['asset_upstream_protocol']
>

// A pending plugin can request hosted-channel settings for staging, but
// cannot change the active protocol pairing or the processing description.
export function seedanceAssetSettings(
  configuration: SeedancePluginConfiguration | undefined,
  videoProtocol: string | undefined,
  assetProtocol: string | undefined
) {
  const imageProtocol = configuration?.videos.find(
    (v) => v.protocol === videoProtocol
  )?.videoImageAssetProtocol
  if (
    !imageProtocol &&
    videoProtocol &&
    (!assetProtocol || assetProtocol === 'none')
  ) {
    const pending = configuration?.pendingImageAssets?.[videoProtocol]
    if (pending) return pending
  }
  return configuration?.assets.find(
    (a) => a.protocol === (imageProtocol ?? assetProtocol)
  )
}

// Video preparation can use a remote protocol even for a hosted library.
// Only the actual asset library can offer verification.
export function seedanceVerificationOptions(
  configuration: SeedancePluginConfiguration | undefined,
  protocol: string | undefined,
  provider: string | undefined
) {
  const rule = configuration?.assets.find(
    (a) => a.protocol === protocol
  )?.verification
  const selected = provider?.trim().toLowerCase()
  const matches = (name: string) => name.toLowerCase() === selected
  const modes = rule?.modes ?? []
  return {
    modes: rule?.redirectRequiredProviders?.some(matches)
      ? modes.filter((mode) => mode === 'h5_redirect')
      : modes,
    excluded: Boolean(rule?.excludedProviders?.some(matches)),
  }
}

// The editor retains a draft across tentative changes. Only a selectable
// mode for the final library can leave the form.
export function seedanceVerificationMode(data: ChannelFormValues) {
  const mode = data.asset_verification_mode
  if (!mode || mode === 'none' || data.confirm_asset_tenant_replacement) return
  const { modes, excluded } = seedanceVerificationOptions(
    data.seedance_plugin_configuration,
    data.asset_upstream_protocol,
    data.asset_provider
  )
  if (!excluded && modes.includes(mode)) return mode
}

export function getDefaultSeedanceAssetProtocol(
  videoProtocol: SeedanceVideoProtocol,
  configuration: SeedancePluginConfiguration
): SeedanceAssetProtocol {
  return (
    configuration.videos.find((video) => video.protocol === videoProtocol)
      ?.defaultAssetProtocol ?? 'none'
  )
}
export function getCompatibleSeedanceAssetProtocols(
  videoProtocol: SeedanceVideoProtocol | undefined,
  configuration: SeedancePluginConfiguration
): SeedanceAssetProtocol[] {
  return (
    configuration.videos.find((video) => video.protocol === videoProtocol)
      ?.assetProtocols ?? []
  )
}
export function isOfficialSeedanceAssetProtocol(
  assetProtocol: string | undefined,
  configuration?: SeedancePluginConfiguration
): boolean {
  return (
    configuration?.assets.find((asset) => asset.protocol === assetProtocol)
      ?.credential === 'asset_key_pair'
  )
}
