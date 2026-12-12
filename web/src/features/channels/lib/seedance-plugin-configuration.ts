import { api } from '@/lib/api'

import type {
  SeedanceAssetProtocol,
  SeedanceVideoProtocol,
} from './seedance-protocol-pairing'

export type SeedanceConfigurationText = {
  required: boolean
  fixed?: string
  default?: string
  format?: 'region_id'
}

type PendingImageConfiguration = {
  pendingVersion?: string
  pendingImageAssets?: Record<
    string,
    SeedancePluginConfiguration['assets'][number]
  >
}
export type SeedancePluginConfiguration = PendingImageConfiguration & {
  videos: {
    protocol: SeedanceVideoProtocol
    label: string
    models: string[]
    modelPolicy?: 'listed' | 'configured'
    assetProtocols: SeedanceAssetProtocol[]
    defaultAssetProtocol: SeedanceAssetProtocol
    videoImageAssetProtocol?: SeedanceAssetProtocol
  }[]
  assets: {
    protocol: SeedanceAssetProtocol
    label: string
    groupPolicy: 'none' | 'default_fallback' | 'hosted'
    credential: 'none' | 'channel' | 'asset_key_pair'
    verification?: {
      modes?: ('h5_redirect' | 'h5_no_redirect')[]
      excludedProviders?: string[]
      redirectRequiredProviders?: string[]
      redirect?: 'required' | 'unsupported'
    }
    connectivity?: boolean
    project?: SeedanceConfigurationText
    region?: SeedanceConfigurationText
    defaultURLTTLSeconds?: number
  }[]
}

export type SeedanceConfigurationSnapshot = PendingImageConfiguration & {
  version: string
  configuration: SeedancePluginConfiguration | null
}

export async function getSeedancePluginConfiguration(): Promise<SeedanceConfigurationSnapshot> {
  const response = await api.get<{
    success: boolean
    data: SeedanceConfigurationSnapshot
  }>('/api/channel/seedance/configuration')
  if (!response.data.success) {
    throw new Error('Seedance plugin configuration is unavailable')
  }
  const snapshot = response.data.data
  if (snapshot.configuration && snapshot.pendingImageAssets) {
    snapshot.configuration = {
      ...snapshot.configuration,
      pendingVersion: snapshot.pendingVersion,
      pendingImageAssets: snapshot.pendingImageAssets,
    }
  }
  return snapshot
}
