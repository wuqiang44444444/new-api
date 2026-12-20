export type StatementColumns = {
  summary_columns: string[]
  detail_columns: string[]
  summary_only?: boolean
  coverage?: 'complete' | 'published'
}

export const defaultStatementColumns: StatementColumns = {
  summary_columns: [],
  detail_columns: ['price_expression'],
}

export const statementColumnGroups = {
  summary: {
    Period: [
      ['timezone', 'Timezone'],
      ['included_days', 'Included days'],
    ],
    'Amounts and status': [
      ['original_amount', 'Before discount'],
      ['storage_amount', 'Storage included'],
      ['pending_rows', 'Rows awaiting billing results'],
      ['missing_original_rows', 'Missing original rows'],
      ['missing_usage_calls', 'No-usage calls'],
    ],
    'Recorded usage (Token)': [
      ['input_tokens', 'Input tokens'],
      ['output_tokens', 'Output tokens'],
      ['cache_read', 'Cache read'],
      ['cache_write', 'Cache write'],
    ],
    'Cache storage': [['storage_token_hours', 'Storage token-hours']],
  },
  detail: {
    'Recorded usage (Token)': [
      ['input_tokens', 'Input tokens'],
      ['output_tokens', 'Output tokens'],
      ['cache_read', 'Cache read'],
      ['cache_write', 'Cache write'],
    ],
    'Cache write duration (Token)': [
      ['cache_write_5m', 'Cache write 5m'],
      ['cache_write_30m', 'Cache write 30m'],
      ['cache_write_1h', 'Cache write 1h'],
      ['cache_write_12h', 'Cache write 12h'],
    ],
    'Cache storage': [['storage_token_hours', 'Storage token-hours']],
    'Customer and request': [
      ['customer_id', 'Customer ID'],
      ['customer_name', 'Customer'],
      ['key_id', 'Key ID'],
      ['request_type', 'Request type'],
    ],
    'Contract and status': [
      ['original_amount', 'Before discount'],
      ['pending_settlement', 'Awaiting billing results'],
      ['contract_id', 'Contract ID'],
      ['contract_version', 'Contract ver'],
      ['contract_ratio', 'Contract ratio'],
      ['group_ratio', 'Group ratio'],
    ],
    'Media and duration': [
      ['image_input_tokens', 'Image in tokens'],
      ['image_output_tokens', 'Image out tokens'],
      ['audio_input_tokens', 'Audio in tokens'],
      ['audio_output_tokens', 'Audio out tokens'],
      ['delivered_images', 'Images delivered'],
      ['charged_images', 'Images billed'],
      ['duration_micros', 'Duration μs'],
      ['video_tokens', 'Video tokens'],
    ],
    'Billed usage (Token)': [
      ['billed_input', 'Billed input'],
      ['billed_output', 'Billed output'],
      ['billed_cache_read', 'Billed cache read'],
      ['billed_cache_write', 'Billed cache write'],
      ['billed_cache_write_1h', 'Billed cache write 1h'],
      ['billed_cache_write_12h', 'Billed cache write 12h'],
      ['billed_image_input', 'Billed image in'],
      ['billed_image_cache_read', 'Billed image cache read'],
      ['billed_image_output', 'Billed image out'],
      ['billed_audio_input', 'Billed audio in'],
      ['billed_audio_cache_read', 'Billed audio cache read'],
      ['billed_audio_output', 'Billed audio out'],
    ],
    Pricing: [['price_expression', 'Price expression']],
  },
}
