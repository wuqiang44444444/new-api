import { ArrowDown01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useMutation } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'

import {
  downloadExportArchive,
  downloadExportFile,
  requestExportDownload,
  type CustomerExportArtifactFileDto,
} from '../export-api'
import { statementFilePickers } from '../statement-range-download'
import { StatementRangeDownload } from './statement-range-download'

export function ExportArtifactFiles(props: {
  jobId: string
  files: CustomerExportArtifactFileDto[]
  coverageFile?: boolean
  statement?: boolean
  zip?: boolean
  prepareArchive?: (download: boolean) => void
  busy?: boolean
}) {
  const { t } = useTranslation()
  const download = useMutation({
    mutationFn: async (index: number) => {
      const result = await requestExportDownload(props.jobId)
      const file = result.files[index]
      if (!file) throw new Error('Export file unavailable')
      downloadExportFile(file.url)
    },
  })
  const singleFile = props.files.length === 1 && !props.coverageFile
  const fileButton = (file: CustomerExportArtifactFileDto, index: number) => {
    let label = singleFile
      ? t('Download CSV')
      : t('Download {{file}}', { file: file.file_name })
    if (props.zip) label = t('Download ZIP')
    if (download.isPending && download.variables === index) {
      label = t('Loading...')
    }
    return (
      <div className='flex flex-wrap items-center gap-2'>
        <Button
          size='sm'
          variant={singleFile ? 'default' : 'outline'}
          className='h-auto min-h-9 max-w-full break-all whitespace-normal'
          disabled={download.isPending}
          onClick={() => download.mutate(index)}
        >
          {label}
        </Button>
        {props.statement && (
          <StatementRangeDownload
            jobId={props.jobId}
            index={index}
            file={file}
          />
        )}
      </div>
    )
  }

  return (
    <div className='mt-2 space-y-2'>
      {singleFile ? (
        fileButton(props.files[0], 0)
      ) : (
        <Collapsible>
          <div className='flex flex-wrap items-start gap-2'>
            {props.prepareArchive ? (
              <Button
                size='sm'
                disabled={props.busy}
                onClick={() => props.prepareArchive?.(true)}
              >
                {t('Download all (ZIP)')}
              </Button>
            ) : (
              <ExportArchiveDownload jobId={props.jobId} />
            )}
            {props.prepareArchive && statementFilePickers() && (
              <Button
                size='sm'
                variant='outline'
                disabled={props.busy}
                onClick={() => props.prepareArchive?.(false)}
              >
                {t('Prepare ZIP for resumable download')}
              </Button>
            )}
            <CollapsibleTrigger
              render={
                <Button size='sm' variant='outline' className='group min-h-9' />
              }
            >
              {t('View files ({{count}})', { count: props.files.length })}
              <HugeiconsIcon
                icon={ArrowDown01Icon}
                aria-hidden='true'
                className='transition-transform group-aria-expanded:rotate-180'
              />
            </CollapsibleTrigger>
          </div>
          <CollapsibleContent>
            <ul className='mt-2 space-y-2'>
              {props.files.map((file, index) => (
                <li key={file.file_name}>{fileButton(file, index)}</li>
              ))}
            </ul>
          </CollapsibleContent>
        </Collapsible>
      )}
      {download.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Unable to download export.')}
        </p>
      )}
    </div>
  )
}

export function ExportArchiveDownload(props: { jobId: string }) {
  const { t } = useTranslation()
  const archive = useMutation({
    mutationFn: () => downloadExportArchive(props.jobId),
  })
  return (
    <div className='space-y-1'>
      <Button
        size='sm'
        className='min-h-9'
        disabled={archive.isPending}
        aria-busy={archive.isPending}
        onClick={() => archive.mutate()}
      >
        {archive.isPending ? t('Loading...') : t('Download all (ZIP)')}
      </Button>
      {archive.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Unable to download export.')}
        </p>
      )}
    </div>
  )
}
