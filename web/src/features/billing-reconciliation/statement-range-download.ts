import { isAxiosError } from 'axios'

import {
  requestExportDownload,
  type CustomerExportArtifactFileDto,
  type CustomerExportDownloadFile,
} from './export-api'

const blockSize = 8 * 1024 * 1024

type FilePickers = Window & {
  showSaveFilePicker?: (options: {
    suggestedName: string
  }) => Promise<FileSystemFileHandle>
  showOpenFilePicker?: () => Promise<FileSystemFileHandle[]>
}

export function statementFilePickers() {
  const picker = window as FilePickers
  if (
    !picker.showOpenFilePicker ||
    !picker.showSaveFilePicker ||
    !AbortSignal.any ||
    !AbortSignal.timeout
  ) {
    return null
  }
  const openFile = picker.showOpenFilePicker.bind(window)
  const saveFile = picker.showSaveFilePicker.bind(window)
  return { openFile, saveFile }
}

export class StatementIntegrityError extends Error {}

// Read exactly one range. A 200 response to a resumed GET would append the
// entire file twice. Never forward dashboard credentials to object storage.
async function readRange(
  file: CustomerExportDownloadFile,
  start: number,
  end: number,
  signal: AbortSignal
) {
  const response = await fetch(file.url, {
    headers: { Range: `bytes=${start}-${end}` },
    credentials: 'omit',
    cache: 'no-store',
    redirect: 'error',
    referrerPolicy: 'no-referrer',
    signal: AbortSignal.any([signal, AbortSignal.timeout(120_000)]),
  })
  if (
    response.status !== 206 ||
    !response.body ||
    response.headers.get('Content-Range') !==
      `bytes ${start}-${end}/${file.size_bytes}`
  ) {
    await response.body?.cancel()
    if (response.ok || response.status === 416) {
      throw new StatementIntegrityError()
    }
    throw new Error('Range unavailable')
  }
  const data = new Uint8Array(end - start + 1)
  const reader = response.body.getReader()
  let offset = 0
  try {
    while (true) {
      const { done, value } = await reader.read()
      if (done) break
      if (offset + value.length > data.length) {
        throw new StatementIntegrityError()
      }
      data.set(value, offset)
      offset += value.length
    }
  } finally {
    await reader.cancel().catch(() => undefined)
  }
  if (offset !== data.length) throw new Error('Incomplete range')
  return data
}

export async function saveStatementRanges(
  jobId: string,
  index: number,
  expected: CustomerExportArtifactFileDto,
  handle: FileSystemFileHandle,
  resume: boolean,
  signal: AbortSignal,
  progress: (bytes: number) => void
) {
  if (resume) {
    const writable = handle as FileSystemFileHandle & {
      requestPermission?: (options: {
        mode: 'readwrite'
      }) => Promise<PermissionState>
    }
    if (
      writable.requestPermission &&
      (await writable.requestPermission({ mode: 'readwrite' })) !== 'granted'
    ) {
      throw new Error('Write permission required')
    }
  }
  const { sha256 } = await import('@noble/hashes/sha2.js')
  const { bytesToHex } = await import('@noble/hashes/utils.js')
  const hash = sha256.create()
  const total = expected.size_bytes
  if (
    !Number.isSafeInteger(total) ||
    total <= 0 ||
    !/^[a-f0-9]{64}$/.test(expected.sha256)
  ) {
    throw new StatementIntegrityError()
  }
  const existing = await handle.getFile()
  let offset = resume ? existing.size : 0
  if (offset > total) throw new StatementIntegrityError()
  for (let i = 0; i < offset; i += blockSize) {
    signal.throwIfAborted()
    hash.update(
      new Uint8Array(
        await existing.slice(i, Math.min(i + blockSize, offset)).arrayBuffer()
      )
    )
  }
  // Only previously saved prefixes may be extended before final verification.
  // Never persist the URL, filename, file handle or contents.
  const checkpoint = `statement-prefix:${expected.sha256}`
  const prefix = () => `${offset}-${bytesToHex(hash.clone().digest())}`
  let canCheckpoint = existing.size === 0
  if (resume && offset > 0) {
    try {
      canCheckpoint = localStorage.getItem(checkpoint) === prefix()
    } catch {
      /* Storage may be disabled. */
    }
  }
  // Closing publishes the browser's temporary file. Exponentially spaced
  // checkpoints bound copying when a browser clones the existing file on open.
  let lastModified = existing.lastModified
  let saved = offset
  let nextCheckpoint = Math.max(blockSize, offset * 2)
  const commitPrefix = async (stream: FileSystemWritableFileStream) => {
    await stream.close()
    saved = offset
    lastModified = (await handle.getFile()).lastModified
    try {
      localStorage.setItem(checkpoint, prefix())
    } catch {
      /* Full verification is still required on resume. */
    }
  }
  progress(offset)
  let signed: CustomerExportDownloadFile | undefined
  let output: FileSystemWritableFileStream | undefined
  try {
    while (offset < total) {
      const end = Math.min(total, offset + blockSize) - 1
      let block: Uint8Array<ArrayBuffer> | undefined
      for (let attempt = 0; !block; attempt++) {
        signal.throwIfAborted()
        if (signed && signed.expires_at * 1000 <= Date.now() + 5000) {
          signed = undefined
        }
        try {
          if (!signed) {
            signed = (await requestExportDownload(jobId)).files[index]
            if (
              !signed ||
              signed.size_bytes !== total ||
              signed.sha256 !== expected.sha256
            ) {
              throw new StatementIntegrityError()
            }
          }
          signal.throwIfAborted()
          block = await readRange(signed, offset, end, signal)
        } catch (error) {
          if (
            signal.aborted ||
            (!signed &&
              (!isAxiosError(error) ||
                (error.response && error.response.status < 500))) ||
            error instanceof StatementIntegrityError ||
            attempt >= 3
          ) {
            throw error
          }
          signed = undefined
          await new Promise((resolve) =>
            setTimeout(resolve, 500 * 2 ** attempt)
          )
        }
      }
      signal.throwIfAborted()
      if (!output) {
        output = await handle.createWritable({ keepExistingData: offset > 0 })
        if (offset > 0) {
          const current = await handle.getFile()
          if (
            current.size !== offset ||
            current.lastModified !== lastModified
          ) {
            throw new StatementIntegrityError()
          }
          await output.seek(offset)
        }
      }
      await output.write(block)
      hash.update(block)
      offset += block.length
      if (canCheckpoint && offset >= nextCheckpoint && offset < total) {
        const stream = output
        output = undefined
        await commitPrefix(stream)
        nextCheckpoint = Math.max(8 * blockSize, offset * 2)
      }
      progress(offset)
    }
    if (bytesToHex(hash.digest()) !== expected.sha256) {
      throw new StatementIntegrityError()
    }
    await output?.close()
    try {
      localStorage.removeItem(checkpoint)
    } catch {
      /* Storage may be disabled. */
    }
  } catch (error) {
    // Never replace an unrelated local file or publish a corrupt download.
    // A newly created partial can be selected again after a pause or outage.
    if (
      output &&
      canCheckpoint &&
      offset > saved &&
      offset < total &&
      !(error instanceof StatementIntegrityError)
    ) {
      await commitPrefix(output)
    } else {
      await output?.abort().catch(() => undefined)
    }
    throw error
  }
}
