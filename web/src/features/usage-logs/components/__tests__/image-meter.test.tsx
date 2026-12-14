import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { expect, test } from 'vitest'

import { usageLogSchema } from '../../data/schema'
import { getLogCsvHeader, getLogCsvRow } from '../../lib/export'
import { DetailsDialog } from '../dialogs/details-dialog'

test('per-image logs show delivered images separately and omit token usage', () => {
  const log = usageLogSchema.parse({
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 2,
    content: '',
    prompt_tokens: 1,
    other: JSON.stringify({
      billing_facts: { billing_mode: 'per_image', billable_image_count: 1 },
      completed_image_count: 2,
      model_price: 0.04,
    }),
  })
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <DetailsDialog
        log={log}
        isAdmin={false}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    </QueryClientProvider>
  )
  expect(screen.queryByText('Token Breakdown')).toBeNull()
  expect(screen.getByText('Images generated')).toBeVisible()
  const t = (key: string) => key
  const header = getLogCsvHeader(false, t)
  const row = getLogCsvRow(log, false, t)
  expect(row[header.indexOf('Images generated')]).toBe('2')
  expect(row[header.indexOf('Input Tokens')]).toBe('')
  expect(row[header.indexOf('Output Tokens')]).toBe('')
  client.clear()
})
