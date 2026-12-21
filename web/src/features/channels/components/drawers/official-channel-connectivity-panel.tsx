import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { type Control, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'

import {
  deleteChannelAssetCredential,
  getChannelDefaultAssetGroup,
  testChannelAssetAction,
  testChannelVideoAPI,
} from '../../api'
import { channelsQueryKeys } from '../../lib/channel-actions'
import type { ChannelFormValues } from '../../lib/channel-form'
import {
  getOfficialConnectivityAvailability,
  getOfficialConnectivityMessage,
} from '../../lib/official-channel-connectivity'
import { seedanceAssetSettings } from '../../lib/seedance-protocol-pairing'

type TestStatus = 'idle' | 'testing' | 'success' | 'error'

type ConnectivityResult = {
  status: TestStatus
  message?: string
  seconds?: number
}

interface OfficialChannelConnectivityPanelProps {
  channelId: number
  control: Control<ChannelFormValues>
  credentialConfigured: boolean
  savedAssetProtocol?: string
  savedVideoProtocol?: string
  pendingBoundary?: boolean
  sensitiveLocked: boolean
  onCredentialCleared: () => void
}

function ConnectivityStatusBadge({ status }: { status: TestStatus }) {
  const { t } = useTranslation()
  if (status === 'testing') {
    return (
      <StatusBadge label={t('Testing...')} variant='info' copyable={false} />
    )
  }
  if (status === 'success') {
    return (
      <StatusBadge label={t('Available')} variant='success' copyable={false} />
    )
  }
  if (status === 'error') {
    return <StatusBadge label={t('Failed')} variant='danger' copyable={false} />
  }
  return (
    <StatusBadge label={t('Not tested')} variant='neutral' copyable={false} />
  )
}

function DefaultAssetGroupStatusBadge(props: {
  loading: boolean
  error: boolean
  configured: boolean
}) {
  const { t } = useTranslation()
  if (props.loading) {
    return (
      <StatusBadge label={t('Loading...')} variant='info' copyable={false} />
    )
  }
  if (props.error) {
    return (
      <StatusBadge label={t('Unavailable')} variant='danger' copyable={false} />
    )
  }
  if (props.configured) {
    return <StatusBadge label={t('Ready')} variant='success' copyable={false} />
  }
  return (
    <StatusBadge
      label={t('Not configured')}
      variant='neutral'
      copyable={false}
    />
  )
}

function ConnectivityTestCard(props: {
  title: string
  description: string
  buttonLabel: string
  pendingLabel: string
  disabled: boolean
  result: ConnectivityResult
  onTest: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className='border-border/60 bg-background space-y-3 rounded-md border p-3'>
      <div className='flex items-center justify-between gap-3'>
        <span className='text-sm font-medium'>{props.title}</span>
        <ConnectivityStatusBadge status={props.result.status} />
      </div>
      <p className='text-muted-foreground text-xs'>{props.description}</p>
      {props.result.message ? (
        <p
          className={
            props.result.status === 'error'
              ? 'text-destructive text-xs'
              : 'text-muted-foreground text-xs'
          }
        >
          {t(props.result.message)}
        </p>
      ) : null}
      {props.result.status !== 'idle' &&
      props.result.status !== 'testing' &&
      typeof props.result.seconds === 'number' ? (
        <p className='text-muted-foreground text-xs'>
          {t('{{seconds}} s', {
            seconds: props.result.seconds.toFixed(2),
          })}
        </p>
      ) : null}
      <Button
        type='button'
        size='sm'
        variant='outline'
        disabled={props.disabled || props.result.status === 'testing'}
        onClick={props.onTest}
      >
        {props.result.status === 'testing'
          ? props.pendingLabel
          : props.buttonLabel}
      </Button>
    </div>
  )
}

export function OfficialChannelConnectivityPanel(
  props: OfficialChannelConnectivityPanelProps
) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [videoResult, setVideoResult] = useState<ConnectivityResult>({
    status: 'idle',
  })
  const [assetResult, setAssetResult] = useState<ConnectivityResult>({
    status: 'idle',
  })
  const [clearConfirmOpen, setClearConfirmOpen] = useState(false)
  const [isClearing, setIsClearing] = useState(false)
  const [clearedChannelId, setClearedChannelId] = useState<number | null>(null)
  const [
    assetProtocol,
    videoProtocol,
    pendingVideoKey,
    pendingAccessKeyID,
    pendingSecretAccessKey,
    configuration,
  ] = useWatch({
    control: props.control,
    name: [
      'asset_upstream_protocol',
      'video_upstream_protocol',
      'key',
      'asset_access_key_id',
      'asset_secret_access_key',
      'seedance_plugin_configuration',
    ],
  })

  const credentialConfigured =
    props.credentialConfigured && clearedChannelId !== props.channelId
  const needsGroup =
    seedanceAssetSettings(configuration, videoProtocol, assetProtocol)
      ?.groupPolicy === 'default_fallback'
  const hasSavedGroupDependency =
    seedanceAssetSettings(
      configuration,
      props.savedVideoProtocol,
      props.savedAssetProtocol
    )?.groupPolicy === 'default_fallback'
  const defaultGroupQuery = useQuery({
    queryKey: channelsQueryKeys.defaultAssetGroup(props.channelId),
    queryFn: async () => {
      const response = await getChannelDefaultAssetGroup(props.channelId)
      if (!response.success || !response.data) {
        throw new Error(
          response.message || 'Unable to load default asset group status.'
        )
      }
      return response.data
    },
    enabled: needsGroup && hasSavedGroupDependency && props.channelId > 0,
    refetchOnMount: 'always',
  })
  const hasPendingVideoKey = Boolean(pendingVideoKey?.trim())
  const hasPendingAssetCredential = Boolean(
    pendingAccessKeyID?.trim() || pendingSecretAccessKey?.trim()
  )
  const availability = getOfficialConnectivityAvailability({
    configuration,
    assetProtocol,
    savedAssetProtocol: props.savedAssetProtocol,
    videoProtocol,
    savedVideoProtocol: props.savedVideoProtocol,
    credentialConfigured,
    hasPendingVideoKey,
    hasPendingAssetCredential,
    sensitiveLocked: props.sensitiveLocked,
  })
  const pendingGroupChanges =
    props.pendingBoundary || availability.hasUnsavedTestChanges
  const showVideoTest =
    videoProtocol === 'modelark_v3_volcengine' ||
    videoProtocol === 'modelark_v3_byteplus' ||
    videoProtocol === 'modelark_v3_cmcc' ||
    props.savedVideoProtocol === 'modelark_v3_volcengine' ||
    props.savedVideoProtocol === 'modelark_v3_byteplus' ||
    props.savedVideoProtocol === 'modelark_v3_cmcc'
  const officialAssetAction =
    assetProtocol === 'volcengine_assets_action_v2024_01_01' ||
    assetProtocol === 'byteplus_assets_action_v2024_01_01' ||
    props.savedAssetProtocol === 'volcengine_assets_action_v2024_01_01' ||
    props.savedAssetProtocol === 'byteplus_assets_action_v2024_01_01'

  const showAssetTest = availability.assetProtocolSupportsTest
  const showConnectivityTests = showVideoTest || showAssetTest
  const showUnsupportedAssetNote =
    needsGroup && !showAssetTest && assetProtocol !== 'none'
  if (!needsGroup && !credentialConfigured && !showConnectivityTests) {
    return null
  }

  const testVideo = async () => {
    setVideoResult({ status: 'testing' })
    try {
      const response = await testChannelVideoAPI(props.channelId)
      if (response.success) {
        setVideoResult({ status: 'success', seconds: response.time })
        return
      }
      setVideoResult({
        status: 'error',
        message: getOfficialConnectivityMessage(
          response,
          'Video API test failed.'
        ),
        seconds: response.time,
      })
    } catch {
      setVideoResult({ status: 'error', message: 'Video API test failed.' })
    }
  }

  const testAsset = async () => {
    setAssetResult({ status: 'testing' })
    try {
      const response = await testChannelAssetAction(props.channelId)
      if (response.success) {
        setAssetResult({ status: 'success', seconds: response.time })
        return
      }
      setAssetResult({
        status: 'error',
        message: getOfficialConnectivityMessage(
          response,
          officialAssetAction
            ? 'Asset Action test failed.'
            : 'Asset library test failed.'
        ),
        seconds: response.time,
      })
    } catch {
      setAssetResult({
        status: 'error',
        message: officialAssetAction
          ? 'Asset Action test failed.'
          : 'Asset library test failed.',
      })
    }
  }

  const clearCredential = async () => {
    setIsClearing(true)
    try {
      const response = await deleteChannelAssetCredential(props.channelId)
      if (!response.success) {
        toast.error(t('Failed to clear asset credentials'), {
          description: response.message
            ? t(response.message)
            : t('Try again after checking the channel configuration.'),
        })
        return
      }
      setClearedChannelId(props.channelId)
      setAssetResult({ status: 'idle' })
      props.onCredentialCleared()
      await queryClient.invalidateQueries({
        queryKey: channelsQueryKeys.detail(props.channelId),
      })
      toast.success(t('Asset credentials cleared'))
      setClearConfirmOpen(false)
    } catch (error) {
      let description = t('Try again after checking the channel configuration.')
      if (error && typeof error === 'object' && 'response' in error) {
        const response = (
          error as {
            response?: {
              data?: { error_code?: unknown; message?: unknown }
            }
          }
        ).response?.data
        if (response) {
          description = t(
            getOfficialConnectivityMessage(
              {
                success: false,
                error_code:
                  typeof response.error_code === 'string'
                    ? response.error_code
                    : undefined,
                message:
                  typeof response.message === 'string'
                    ? response.message
                    : undefined,
              },
              'Try again after checking the channel configuration.'
            )
          )
        }
      }
      toast.error(t('Failed to clear asset credentials'), { description })
    } finally {
      setIsClearing(false)
    }
  }

  return (
    <>
      <div className='border-border/60 bg-muted/10 space-y-3 rounded-lg border p-4'>
        {showConnectivityTests && (
          <>
            <div>
              <h4 className='text-sm font-medium'>{t('Connectivity tests')}</h4>
              <p className='text-muted-foreground mt-1 text-xs'>
                {showVideoTest && showAssetTest
                  ? t(
                      'Video and asset credentials are tested separately with read-only requests.'
                    )
                  : t('Connectivity tests use read-only requests.')}
              </p>
            </div>
            {pendingGroupChanges && (
              <p className='text-warning text-xs'>
                {t('Save the pending channel changes before testing.')}
              </p>
            )}
            <div className='grid gap-3 sm:grid-cols-2'>
              {showVideoTest && (
                <ConnectivityTestCard
                  title={t('Video API')}
                  description={t(
                    'Lists at most one existing video task and never creates or deletes a task.'
                  )}
                  buttonLabel={t('Test Video API')}
                  pendingLabel={t('Testing Video API...')}
                  disabled={
                    !availability.videoCanTest ||
                    pendingGroupChanges ||
                    props.sensitiveLocked
                  }
                  result={videoResult}
                  onTest={testVideo}
                />
              )}
              {showAssetTest && (
                <ConnectivityTestCard
                  title={
                    officialAssetAction ? t('Asset Action') : t('Asset Library')
                  }
                  description={t(
                    'Lists at most one asset and never creates or deletes an upstream resource.'
                  )}
                  buttonLabel={
                    officialAssetAction
                      ? t('Test Asset Action')
                      : t('Test Asset Library')
                  }
                  pendingLabel={
                    officialAssetAction
                      ? t('Testing Asset Action...')
                      : t('Testing Asset Library...')
                  }
                  disabled={
                    !availability.assetCanTest ||
                    pendingGroupChanges ||
                    props.sensitiveLocked
                  }
                  result={assetResult}
                  onTest={testAsset}
                />
              )}
            </div>
          </>
        )}
        {needsGroup && (
          <div>
            <div className='flex flex-wrap items-center gap-2'>
              <p className='text-sm font-medium'>{t('Default asset group')}</p>
              {pendingGroupChanges || !hasSavedGroupDependency ? (
                <StatusBadge
                  label={t('Prepared on save')}
                  variant='info'
                  copyable={false}
                />
              ) : (
                <DefaultAssetGroupStatusBadge
                  loading={defaultGroupQuery.isLoading}
                  error={defaultGroupQuery.isError}
                  configured={defaultGroupQuery.data?.configured === true}
                />
              )}
            </div>
            {!pendingGroupChanges && defaultGroupQuery.isError && (
              <p className='text-destructive mt-1 text-xs'>
                {t('Unable to load default asset group status.')}
              </p>
            )}
          </div>
        )}
        {showUnsupportedAssetNote && (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Read-only connectivity testing is not supported for this asset protocol.'
            )}
          </p>
        )}
        {credentialConfigured ? (
          <div className='border-border/60 flex flex-col gap-2 border-t pt-3 sm:flex-row sm:items-center sm:justify-between'>
            <div>
              <p className='text-sm font-medium'>
                {t('Stored asset credentials')}
              </p>
              {!availability.canClearCredential ? (
                <p className='text-muted-foreground mt-1 text-xs'>
                  {t(
                    'Disable the asset protocol that uses separate credentials and save the channel before clearing its stored credentials.'
                  )}
                </p>
              ) : null}
            </div>
            <Button
              type='button'
              size='sm'
              variant='destructive'
              disabled={!availability.canClearCredential}
              onClick={() => setClearConfirmOpen(true)}
            >
              {t('Clear Asset Credentials')}
            </Button>
          </div>
        ) : null}
      </div>

      <ConfirmDialog
        open={clearConfirmOpen}
        onOpenChange={setClearConfirmOpen}
        title={t('Clear Asset Credentials')}
        desc={t(
          'Clear the stored Access Key ID and Secret Access Key? This action cannot be undone.'
        )}
        confirmText={t('Clear credentials')}
        destructive
        isLoading={isClearing}
        handleConfirm={clearCredential}
      />
    </>
  )
}
