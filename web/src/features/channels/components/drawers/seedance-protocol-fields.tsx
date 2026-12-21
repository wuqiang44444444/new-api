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
import { AlertTriangle, ChevronDown } from 'lucide-react'
import { type ReactNode, useId, useState } from 'react'
import {
  type Control,
  useFormContext,
  useFormState,
  useWatch,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import {
  ASSET_TENANT_BOUNDARY_FIELD_LABELS,
  type AssetTenantBoundaryChange,
} from '../../lib/asset-tenant-boundary'
import type { ChannelFormValues } from '../../lib/channel-form'
import { maskAssetCredentialHint } from '../../lib/official-channel-connectivity'
import type { SeedancePluginConfiguration } from '../../lib/seedance-plugin-configuration'
import {
  type SeedanceAssetProtocol,
  type SeedanceVideoProtocol,
  seedanceAssetSettings,
  seedanceVerificationOptions,
} from '../../lib/seedance-protocol-pairing'

export type SeedanceProtocolFieldsProps = {
  control: Control<ChannelFormValues>
  connection?: ReactNode
  sensitiveLocked: boolean
  editing?: boolean
  credentialStatus?: {
    configured: boolean
    access_key_id_hint?: string
  }
  boundaryChanges?: AssetTenantBoundaryChange[]
  // Required: every selector and default here is derived from the published
  // plugin declaration. Callers must gate on a loaded snapshot (the configured
  // wrapper owns loading and failure states).
  configuration: SeedancePluginConfiguration
}

const HIDDEN_PROVIDER_OPTIONS = new Set<SeedanceVideoProtocol>([
  'feicai_videos_v1',
  'ark_media_v1',
])

export function SeedanceProtocolFields(props: SeedanceProtocolFieldsProps) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const libraryLabelId = useId()
  const [advancedOpen, setAdvancedOpen] = useState<boolean>()
  const { errors, defaultValues } = useFormState({
    control: props.control,
    name: [
      'asset_min_url_ttl_seconds',
      'asset_provider_project',
      'asset_region',
    ],
  })
  const videoProtocol = useWatch({
    control: props.control,
    name: 'video_upstream_protocol',
  })
  const assetProtocol = useWatch({
    control: props.control,
    name: 'asset_upstream_protocol',
  })
  const models = useWatch({ control: props.control, name: 'models' })
  const videoConfiguration = props.configuration.videos.find(
    (video) => video.protocol === videoProtocol
  )
  const imageProtocol = videoConfiguration?.videoImageAssetProtocol
  const assetConfiguration = seedanceAssetSettings(
    props.configuration,
    videoProtocol,
    assetProtocol
  )
  const provider = useWatch({ control: props.control, name: 'asset_provider' })
  const verification = seedanceVerificationOptions(
    props.configuration,
    assetProtocol,
    provider
  )
  const replacingTenant = Boolean(props.boundaryChanges?.length)
  // A tentative tenant change must not overwrite the administrator's draft.
  const verificationDisabled = replacingTenant || verification.excluded
  let verificationHelp = t(
    'Disabling verification stops new sessions and result queries. Existing authorizations remain in effect.'
  )
  if (replacingTenant) {
    verificationHelp = t(
      'Save the tenant change first, then configure verification for the new tenant.'
    )
  } else if (verification.excluded) {
    verificationHelp = t(
      'This provider does not support real-person verification.'
    )
  }
  const modeLabels = {
    none: t('No real-person verification'),
    h5_redirect: t('H5 verification with required redirect'),
    h5_no_redirect: t('H5 verification without redirect'),
  }
  const remoteProtocol = assetConfiguration?.protocol
  const staging =
    !imageProtocol &&
    assetProtocol === 'none' &&
    videoProtocol &&
    props.configuration.pendingImageAssets?.[videoProtocol]
  const providerNames: Partial<Record<SeedanceVideoProtocol, string>> = {
    jdcloud_modelark_v3: t('JD Cloud'),
    vidu_modelark_v3: t('Vidu'),
    funcloud_modelark_v3: t('FunCloud'),
    synlink_video_v1: t('Synlink'),
    modelark_v3_cmcc: t('CMCC Mobile Cloud'),
    tokensave_media_task_v1: t('TokenSave'),
    moxing_modelark_media_v1: t('Moxing'),
    ark_media_v1: t('Ark Proxy'),
    modelark_v3_byteplus: t('BytePlus'),
    nexhina_modelark_v3: t('Nexhina'),
    modelark_v3_compatible: t('Third-party compatible'),
    modelark_v3_volcengine: t('Volcengine'),
    feicai_videos_v1: t('Feicai'),
  }
  const videoOptions = props.configuration.videos
    .filter((video) => !HIDDEN_PROVIDER_OPTIONS.has(video.protocol))
    .map((video) => ({
      value: video.protocol,
      label: providerNames[video.protocol] ?? t(video.label),
    }))
  const compatibleAssets = props.configuration.assets.filter((asset) =>
    videoConfiguration?.assetProtocols.includes(asset.protocol)
  )
  const hostedAssets = compatibleAssets.filter(
    (asset) => asset.protocol === 'none' || asset.groupPolicy === 'hosted'
  )
  const upstreamAssets = compatibleAssets.filter(
    (asset) => !hostedAssets.includes(asset)
  )
  const currentAsset = assetProtocol || 'none'
  const isHosted = hostedAssets.some((asset) => asset.protocol === currentAsset)
  // Both encodings represent the same hosted choice. Restore the saved
  // encoding when returning to that choice so an edit doesn't rotate its domain.
  const savedHosted =
    defaultValues?.video_upstream_protocol === videoProtocol
      ? hostedAssets.find(
          (asset) => asset.protocol === defaultValues?.asset_upstream_protocol
        )
      : undefined
  const hosted =
    hostedAssets.find((asset) => asset.protocol === currentAsset) ??
    savedHosted ??
    hostedAssets.find((asset) => asset.protocol === 'none') ??
    hostedAssets[0]
  const selectedUpstream = upstreamAssets.find(
    (asset) => asset.protocol === currentAsset
  )
  const upstream =
    selectedUpstream ??
    upstreamAssets.find(
      (asset) => asset.protocol === videoConfiguration?.defaultAssetProtocol
    ) ??
    upstreamAssets[0]
  const groupRequired = assetConfiguration?.groupPolicy === 'default_fallback'
  const advancedHasError = Boolean(
    errors.asset_min_url_ttl_seconds ||
    errors.asset_provider_project ||
    errors.asset_region
  )
  const usesOfficialAssets = assetConfiguration?.credential === 'asset_key_pair'
  const usesVolcengineAssets =
    assetProtocol === 'volcengine_assets_action_v2024_01_01'
  const usesCMCCAssets = assetProtocol === 'cmcc_aicc_assets_v2'
  let newOfficialCredentialDescription = t(
    'Used only for BytePlus official asset operations.'
  )
  if (usesCMCCAssets) {
    newOfficialCredentialDescription = t(
      'Used only for CMCC Mobile Cloud AICC asset operations.'
    )
  } else if (usesVolcengineAssets) {
    newOfficialCredentialDescription = t(
      'Used only for Volcengine official asset operations.'
    )
  }

  return (
    <>
      {props.boundaryChanges?.length ? (
        <Alert className='border-warning/40 bg-warning/5'>
          <AlertTriangle className='text-warning size-4' aria-hidden='true' />
          <AlertTitle>
            {t('This save will replace the asset tenant')}
          </AlertTitle>
          <AlertDescription className='space-y-2'>
            <p>
              {t(
                'Existing asset IDs and asset references may become unavailable. The customer models and channel ID will remain unchanged.'
              )}
            </p>
            <ul className='space-y-1'>
              {props.boundaryChanges.map((change) => (
                <li key={change.field} className='break-words'>
                  <span className='font-medium'>
                    {t(ASSET_TENANT_BOUNDARY_FIELD_LABELS[change.field])}:
                  </span>{' '}
                  <span className='font-mono text-xs'>
                    {change.previous || t('Not set')} →{' '}
                    {change.next || t('Not set')}
                  </span>
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      ) : null}

      <FormField
        control={props.control}
        name='video_upstream_protocol'
        render={({ field }) => {
          const selectedProvider = videoConfiguration
            ? (providerNames[videoConfiguration.protocol] ??
              t(videoConfiguration.label))
            : undefined

          return (
            <FormItem>
              <FormLabel>{t('Channel provider')}</FormLabel>
              <Select
                value={field.value}
                onValueChange={(value) => {
                  const nextVideoProtocol = value as SeedanceVideoProtocol
                  const nextVideo = props.configuration.videos.find(
                    (video) => video.protocol === nextVideoProtocol
                  )
                  const nextAssetProtocol = nextVideo?.assetProtocols.includes(
                    'none'
                  )
                    ? 'none'
                    : (nextVideo?.defaultAssetProtocol ?? 'none')
                  const nextAssetConfiguration = seedanceAssetSettings(
                    props.configuration,
                    nextVideoProtocol,
                    nextAssetProtocol
                  )
                  if (field.value === nextVideoProtocol) return
                  field.onChange(nextVideoProtocol)
                  form.setValue('key', '')
                  form.setValue('asset_credential_configured', false)
                  form.setValue('asset_provider', '')
                  form.setValue('asset_upstream_protocol', nextAssetProtocol, {
                    shouldDirty: true,
                    shouldValidate: true,
                  })
                  form.setValue(
                    'asset_min_url_ttl_seconds',
                    nextAssetConfiguration?.defaultURLTTLSeconds ?? 0,
                    { shouldDirty: true, shouldValidate: true }
                  )
                  form.setValue(
                    'asset_provider_project',
                    nextAssetConfiguration?.project?.fixed ??
                      nextAssetConfiguration?.project?.default ??
                      '',
                    {
                      shouldDirty: true,
                      shouldValidate: true,
                    }
                  )
                  form.setValue(
                    'asset_region',
                    nextAssetConfiguration?.region?.fixed ??
                      nextAssetConfiguration?.region?.default ??
                      '',
                    { shouldDirty: true, shouldValidate: true }
                  )
                  form.setValue('asset_access_key_id', '', {
                    shouldDirty: true,
                    shouldValidate: true,
                  })
                  form.setValue('asset_secret_access_key', '', {
                    shouldDirty: true,
                    shouldValidate: true,
                  })
                }}
                disabled={props.sensitiveLocked}
              >
                <FormControl>
                  <SelectTrigger className='w-full max-w-2xl'>
                    <SelectValue placeholder={t('Select a provider')}>
                      {selectedProvider}
                    </SelectValue>
                  </SelectTrigger>
                </FormControl>
                <SelectContent
                  alignItemWithTrigger={false}
                  className='max-w-[calc(100vw-2rem)] min-w-80 sm:min-w-[36rem]'
                >
                  <SelectGroup>
                    {videoOptions.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <FormDescription>
                {t(
                  'Choose the code-backed protocol approved by technical staff. Request paths and field conversion are built in.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )
        }}
      />

      {staging && (
        <Alert>
          <AlertDescription>
            {t(
              'Before activating version {{version}}, save the asset provider, project if needed, and minimum URL TTL. Saving these settings does not activate the new plugin.',
              { version: props.configuration.pendingVersion }
            )}
          </AlertDescription>
        </Alert>
      )}
      {remoteProtocol === 'jdcloud_assets_v1' ? (
        <FormField
          control={props.control}
          name='asset_provider'
          render={({ field }) => (
            <FormItem>
              <FormLabel>
                {t('Asset Provider')}{' '}
                <span className='text-destructive'>*</span>
              </FormLabel>
              <FormControl>
                <Input
                  {...field}
                  value={field.value ?? ''}
                  aria-required='true'
                  disabled={props.sensitiveLocked}
                  autoComplete='off'
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Use the asset provider ID supplied by JD Cloud, such as ry or hz_std.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      ) : null}
      {props.connection}

      <FormField
        control={props.control}
        name='asset_upstream_protocol'
        render={({ field }) => {
          const changeLibrary = (value: string) => {
            const nextAssetProtocol = value as SeedanceAssetProtocol
            if (currentAsset === nextAssetProtocol) return
            const declared = compatibleAssets.find(
              (asset) => asset.protocol === nextAssetProtocol
            )
            if (!declared) return
            field.onChange(nextAssetProtocol)
            if (imageProtocol) return
            form.setValue('asset_provider', '')
            if (!declared.defaultURLTTLSeconds) {
              form.setValue('asset_min_url_ttl_seconds', 0)
            } else if (!form.getValues('asset_min_url_ttl_seconds')) {
              form.setValue(
                'asset_min_url_ttl_seconds',
                declared.defaultURLTTLSeconds
              )
            }
            form.setValue(
              'asset_provider_project',
              declared.project?.fixed ?? declared.project?.default ?? ''
            )
            form.setValue(
              'asset_region',
              declared.region?.fixed ?? declared.region?.default ?? ''
            )
            if (declared.credential !== 'asset_key_pair') {
              form.setValue('asset_access_key_id', '')
              form.setValue('asset_secret_access_key', '')
            }
          }

          return (
            <FormItem className='space-y-3 border-t pt-4'>
              <FormLabel id={libraryLabelId}>
                {t('Asset library management')}
                <span className='text-destructive' aria-hidden='true'>
                  *
                </span>
              </FormLabel>
              <FormControl>
                <RadioGroup
                  aria-labelledby={libraryLabelId}
                  aria-required='true'
                  value={currentAsset}
                  onBlur={field.onBlur}
                  onValueChange={changeLibrary}
                  disabled={props.sensitiveLocked}
                  className='grid gap-2 sm:grid-cols-2'
                >
                  {hosted && (
                    <Label
                      htmlFor={`${libraryLabelId}-hosted`}
                      className='border-border has-aria-checked:border-primary has-aria-checked:bg-primary/5 min-h-11 gap-3 rounded-md border px-3 py-2'
                    >
                      <RadioGroupItem
                        id={`${libraryLabelId}-hosted`}
                        value={hosted.protocol}
                      />
                      {t('Platform Hosted Asset Library')}
                    </Label>
                  )}
                  {upstream && (
                    <Label
                      htmlFor={`${libraryLabelId}-upstream`}
                      className='border-border has-aria-checked:border-primary has-aria-checked:bg-primary/5 min-h-11 gap-3 rounded-md border px-3 py-2'
                    >
                      <RadioGroupItem
                        id={`${libraryLabelId}-upstream`}
                        value={upstream.protocol}
                      />
                      {t('Upstream Asset Library')}
                    </Label>
                  )}
                </RadioGroup>
              </FormControl>
              {selectedUpstream && upstreamAssets.length > 1 && (
                <Select
                  value={currentAsset}
                  onValueChange={(value) => value && changeLibrary(value)}
                  disabled={props.sensitiveLocked}
                >
                  <SelectTrigger aria-label={t('Seedance Asset Protocol')}>
                    <SelectValue>{t(selectedUpstream.label)}</SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {upstreamAssets.map((asset) => (
                        <SelectItem key={asset.protocol} value={asset.protocol}>
                          {t(asset.label)}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              )}
              {(isHosted || selectedUpstream) && (
                <FormDescription>
                  {isHosted
                    ? t(
                        'This account shares hosted assets. Lists show only records created with the current API key.'
                      )
                    : t(
                        'Upstream lists show recorded creations for this API key. Keep your IDs and references.'
                      )}
                </FormDescription>
              )}
              <FormMessage />
            </FormItem>
          )
        }}
      />

      {selectedUpstream ? (
        <Alert>
          <AlertTitle>{t('Asset library boundary: this channel')}</AlertTitle>
          <AlertDescription className='space-y-1'>
            <p>
              {t(
                "One Seedance channel represents one upstream asset tenant. Put every model that must share assets in this channel; a confirmed boundary change replaces this channel's tenant."
              )}
            </p>
            <p>
              {t('Models sharing this asset library: {{models}}', {
                models:
                  models
                    ?.split(',')
                    .map((model) => model.trim())
                    .filter(Boolean)
                    .join(', ') || t('None selected'),
              })}
            </p>
          </AlertDescription>
        </Alert>
      ) : null}

      {groupRequired && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'Saving creates or reuses the default group. If preparation fails, no changes are saved.'
          )}
        </p>
      )}
      {props.editing &&
        !replacingTenant &&
        (selectedUpstream || imageProtocol) && (
          <FormField
            control={props.control}
            name='confirm_asset_tenant_replacement'
            render={({ field }) => (
              <FormItem className='flex items-center gap-2'>
                <FormControl>
                  <Checkbox
                    checked={Boolean(field.value)}
                    disabled={props.sensitiveLocked}
                    onCheckedChange={(value) => field.onChange(value === true)}
                  />
                </FormControl>
                <FormLabel>
                  {t(
                    'The new credentials belong to a different upstream account'
                  )}
                </FormLabel>
              </FormItem>
            )}
          />
        )}
      <dl className='space-y-1 text-sm'>
        <dt className='font-medium'>{t('Video image processing')}</dt>
        <dd className='text-muted-foreground'>
          {imageProtocol
            ? t(
                'Only verified image inputs use direct URLs. Other images are prepared before submission.'
              )
            : t('The upstream video service receives image URLs directly.')}
        </dd>
      </dl>

      {usesOfficialAssets ? (
        <>
          <FormField
            control={props.control}
            name='asset_access_key_id'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Asset Access Key ID')}</FormLabel>
                <FormControl>
                  <Input
                    type='password'
                    autoComplete='new-password'
                    disabled={props.sensitiveLocked}
                    value={field.value || ''}
                    onChange={field.onChange}
                  />
                </FormControl>
                <FormDescription>
                  {props.credentialStatus?.configured
                    ? t(
                        'Configured as {{hint}}. Leave both asset credential fields blank to keep the current credentials.',
                        {
                          hint:
                            maskAssetCredentialHint(
                              props.credentialStatus.access_key_id_hint
                            ) || t('hidden'),
                        }
                      )
                    : newOfficialCredentialDescription}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={props.control}
            name='asset_secret_access_key'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Asset Secret Access Key')}</FormLabel>
                <FormControl>
                  <Input
                    type='password'
                    autoComplete='new-password'
                    disabled={props.sensitiveLocked}
                    value={field.value || ''}
                    onChange={field.onChange}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        </>
      ) : null}
      {verification.modes.length > 0 ? (
        <FormField
          control={props.control}
          name='asset_verification_mode'
          render={({ field }) => {
            const displayedMode = verificationDisabled
              ? 'none'
              : field.value || 'none'
            return (
              <FormItem>
                <FormLabel>{t('Real-person verification')}</FormLabel>
                <Select
                  value={displayedMode}
                  onValueChange={field.onChange}
                  disabled={props.sensitiveLocked || verificationDisabled}
                >
                  <FormControl>
                    <SelectTrigger className='w-full max-w-2xl'>
                      <SelectValue>{modeLabels[displayedMode]}</SelectValue>
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent>
                    <SelectGroup>
                      <SelectItem value='none'>{modeLabels.none}</SelectItem>
                      {verification.modes.map((mode) => (
                        <SelectItem key={mode} value={mode}>
                          {modeLabels[mode]}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormDescription>{verificationHelp}</FormDescription>
                <FormMessage />
              </FormItem>
            )
          }}
        />
      ) : null}
      {(assetConfiguration?.defaultURLTTLSeconds ||
        assetConfiguration?.project ||
        assetConfiguration?.region) && (
        <Collapsible
          open={Boolean((advancedOpen ?? staging) || advancedHasError)}
          onOpenChange={setAdvancedOpen}
          className='border-border rounded-md border'
        >
          <CollapsibleTrigger className='group flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-sm font-medium'>
            {t('Advanced Settings')}
            <ChevronDown
              className='size-4 group-aria-expanded:rotate-180'
              aria-hidden='true'
            />
          </CollapsibleTrigger>
          <CollapsibleContent keepMounted className='space-y-4 border-t p-3'>
            {assetConfiguration?.defaultURLTTLSeconds ? (
              <FormField
                control={props.control}
                name='asset_min_url_ttl_seconds'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {t('Minimum Asset URL TTL (seconds)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={1}
                        step={1}
                        disabled={props.sensitiveLocked}
                        value={field.value || ''}
                        onChange={(event) =>
                          field.onChange(Number(event.target.value))
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            ) : null}

            {assetConfiguration?.project ? (
              <FormField
                control={props.control}
                name='asset_provider_project'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Provider Project')}</FormLabel>
                    <FormControl>
                      <Input
                        disabled={
                          props.sensitiveLocked ||
                          Boolean(assetConfiguration?.project?.fixed)
                        }
                        value={field.value || ''}
                        onChange={field.onChange}
                      />
                    </FormControl>
                    {remoteProtocol === 'jdcloud_assets_v1' ? (
                      <FormDescription>
                        {t(
                          'Leave blank to omit ProjectName from JD Cloud requests.'
                        )}
                      </FormDescription>
                    ) : null}
                    <FormMessage />
                  </FormItem>
                )}
              />
            ) : null}
            {assetConfiguration?.region ? (
              <FormField
                control={props.control}
                name='asset_region'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Provider Region')}</FormLabel>
                    <FormControl>
                      <Input
                        placeholder={
                          assetConfiguration?.region?.fixed ??
                          assetConfiguration?.region?.default ??
                          ''
                        }
                        disabled={
                          props.sensitiveLocked ||
                          Boolean(assetConfiguration?.region?.fixed)
                        }
                        value={field.value || ''}
                        onChange={field.onChange}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            ) : null}
          </CollapsibleContent>
        </Collapsible>
      )}
    </>
  )
}
