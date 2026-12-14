import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes } from '@/lib/format'

import type { CustomerExportArtifactFileDto } from '../export-api'
import {
  statementFilePickers,
  saveStatementRanges,
  StatementIntegrityError,
} from '../statement-range-download'

export function StatementRangeDownload(props: {
  jobId: string
  index: number
  file: CustomerExportArtifactFileDto
}) {
  const { t, i18n } = useTranslation()
  const [bytes, setBytes] = useState<number>()
  const [notice, setNotice] = useState<
    'paused' | 'verified' | 'invalid' | 'interrupted'
  >()
  const current = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => current.current?.abort(), [])
  const pickers = statementFilePickers()
  if (!pickers) return null
  const { openFile, saveFile } = pickers
  const start = async (resume: boolean) => {
    if (current.current) return
    const controller = new AbortController()
    current.current = controller
    setNotice(undefined)
    try {
      const handle = resume
        ? (await openFile())[0]
        : await saveFile({
            suggestedName: props.file.file_name,
          })
      if (!handle) return
      setBytes(0)
      await saveStatementRanges(
        props.jobId,
        props.index,
        props.file,
        handle,
        resume,
        controller.signal,
        setBytes
      )
      setNotice('verified')
    } catch (error) {
      if (controller.signal.aborted) setNotice('paused')
      else if (error instanceof StatementIntegrityError) {
        setNotice('invalid')
      } else if (
        !(error instanceof DOMException && error.name === 'AbortError')
      ) {
        setNotice('interrupted')
      }
    } finally {
      current.current = undefined
      setBytes(undefined)
    }
  }
  const locale = toIntlLocale(i18n.language)
  return (
    <div className='flex flex-wrap items-center gap-1 text-xs'>
      {bytes === undefined ? (
        <>
          <Button size='sm' variant='ghost' onClick={() => void start(false)}>
            {t('Segmented download')}
          </Button>
          <Button size='sm' variant='ghost' onClick={() => void start(true)}>
            {t('Resume from file')}
          </Button>
        </>
      ) : (
        <>
          <span>
            {formatBytes(bytes, locale)} /{' '}
            {formatBytes(props.file.size_bytes, locale)}
          </span>
          <Button
            size='sm'
            variant='outline'
            onClick={() => current.current?.abort()}
          >
            {t('Pause')}
          </Button>
        </>
      )}
      {notice && (
        <span className='w-full' role='status'>
          {notice === 'verified' && t('Download verified')}
          {notice === 'paused' && t('Download paused')}
          {notice === 'invalid' &&
            t(
              'File or range verification failed. The original file was preserved.'
            )}
          {notice === 'interrupted' &&
            t(
              'Segmented download interrupted. Resume the partial file or use the standard download.'
            )}
        </span>
      )}
    </div>
  )
}
