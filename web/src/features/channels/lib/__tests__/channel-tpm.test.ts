import { expect, test } from 'vitest'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToCreatePayload,
} from '../channel-form'

const form = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'fixture',
  type: 1,
  key: 'fixture',
  models: 'test-model',
  group: ['default'],
}

test('batch creation preserves a shared input TPM limit per channel', () => {
  const data = channelFormSchema.parse({
    ...form,
    multi_key_mode: 'batch',
    tpm_limit: 5_000_000,
  })
  const payload = transformFormDataToCreatePayload(data)
  expect(payload.mode).toBe('batch')
  expect(payload.channel.tpm_limit).toBe(5_000_000)
})

test.each([-1, 1.5, Number.MAX_SAFE_INTEGER + 1])(
  'rejects invalid input TPM limit %s at the field',
  (limit) => {
    const result = channelFormSchema.safeParse({ ...form, tpm_limit: limit })
    expect(result.error?.issues).toContainEqual(
      expect.objectContaining({ path: ['tpm_limit'] })
    )
  }
)
