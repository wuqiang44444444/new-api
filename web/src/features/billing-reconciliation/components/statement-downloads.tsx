import { useMutation } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes } from '@/lib/format'

import {
  requestExportDownload,
  startExportDownload,
  type CustomerExportJobView,
} from '../export-api'

export function StatementDownloads({
  job,
  adminExports,
  onReview,
}: {
  job: CustomerExportJobView
  adminExports?: boolean
  onReview?: () => void
}) {
  const { t, i18n } = useTranslation()
  const files = job.artifact?.files ?? []
  const stop = useRef(false)
  useEffect(
    () => () => {
      stop.current = true
    },
    []
  )
  const [requested, setRequested] = useState<number[]>([])
  const [failed, setFailed] = useState<number>()
  const download = useMutation({
    mutationFn: async (parts: number[]) => {
      stop.current = false
      for (const part of parts) {
        if (stop.current) return
        try {
          const { files: links } = await requestExportDownload(
            job.job_id,
            adminExports,
            part
          )
          if (stop.current) return
          startExportDownload(links[0])
          setRequested((previous) =>
            previous.includes(part) ? previous : [...previous, part]
          )
          setFailed((previous) => (previous === part ? undefined : previous))
        } catch {
          if (!stop.current) setFailed(part)
          return
        }
      }
    },
  })
  const parts = files.slice(1).map((_, i) => i + 1)
  const remaining = parts.filter((part) => !requested.includes(part))
  return (
    <div className='mt-3 space-y-2 text-sm'>
      <div className='flex flex-wrap gap-2'>
        <Button
          size='sm'
          disabled={download.isPending}
          onClick={() => download.mutate([0])}
        >
          {t('Download summary')}
        </Button>
        {parts.length > 0 && (
          <Button
            size='sm'
            variant='outline'
            disabled={download.isPending}
            onClick={() =>
              download.mutate(remaining.length ? remaining : parts)
            }
          >
            {t('Download details in batches')}
          </Button>
        )}
        {download.isPending && (
          <Button
            size='sm'
            variant='ghost'
            onClick={() => {
              stop.current = true
            }}
          >
            {t('Stop requesting downloads')}
          </Button>
        )}
      </div>
      {parts.length > 0 && requested.some((part) => part > 0) && (
        <p className='text-muted-foreground' aria-live='polite'>
          {t('Requested {{count}} of {{total}} detail downloads', {
            count: requested.filter((part) => part > 0).length,
            total: parts.length,
          })}
        </p>
      )}
      {failed === 0 && <p role='alert'>{t('Unable to download export.')}</p>}
      {failed != null && failed > 0 && (
        <p role='alert'>
          {t('A detail download could not start. Retry that part below.')}
        </p>
      )}
      {failed != null && onReview && (
        <Button size='sm' variant='ghost' onClick={onReview}>
          {t('Review and export again')}
        </Button>
      )}
      {parts.length > 0 && (
        <details open={failed != null && failed > 0 ? true : undefined}>
          <summary className='cursor-pointer'>
            {t('View statement parts')}
          </summary>
          <ul className='space-y-2 pt-2'>
            {files.slice(1).map((file, i) => (
              <li
                key={file.file_name}
                className='flex flex-wrap items-center gap-2'
              >
                <Button
                  variant='outline'
                  size='sm'
                  disabled={download.isPending}
                  onClick={() => download.mutate([i + 1])}
                >
                  {t('Download {{file}}', { file: file.file_name })}
                </Button>
                <span className='text-muted-foreground'>
                  {formatBytes(file.size_bytes, toIntlLocale(i18n.language))}
                </span>
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  )
}
