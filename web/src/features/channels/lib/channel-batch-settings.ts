import {
  CHANNEL_TYPE_OLLAMA,
  CLAUDE_FIELD_PASSTHROUGH_TYPES,
  FIELD_PASSTHROUGH_TYPES,
  OPENAI_FIELD_PASSTHROUGH_TYPES,
} from '../constants'
import { channelFormSchema, parseResponseFilterLines } from './channel-form'
import { supportsResponsesWebSocket } from './responses-websocket'
import { collectInvalidStatusCodeEntries } from './status-code-risk-guard'

export type BatchField = {
  key: keyof typeof channelFormSchema.shape
  label: string
  kind: 'json' | 'lines' | 'prompt' | 'plugins' | 'flag'
  supports?: (type: number) => boolean
}

export const batchFields: BatchField[] = [
  { key: 'status_code_mapping', label: 'Status Code Mapping', kind: 'json' },
  { key: 'param_override', label: 'Parameter Override', kind: 'json' },
  {
    key: 'request_plugins',
    label: 'Request processing plugins',
    kind: 'plugins',
  },
  { key: 'header_override', label: 'Request Header Override', kind: 'json' },
  {
    key: 'upstream_response_header_filters',
    label: 'Upstream Response Header Filters',
    kind: 'lines',
  },
  {
    key: 'response_usage_filters',
    label: 'Response Usage Field Filters',
    kind: 'lines',
  },
  { key: 'system_prompt', label: 'System Prompt', kind: 'prompt' },
  {
    key: 'system_prompt_override',
    label: 'System Prompt Concatenation',
    kind: 'flag',
  },
  {
    key: 'pass_through_body_enabled',
    label: 'Pass Through Body',
    kind: 'flag',
  },
  { key: 'thinking_to_content', label: 'Thinking to Content', kind: 'flag' },
  {
    key: 'responses_websocket_enabled',
    label: 'Enable Responses WebSocket',
    kind: 'flag',
    supports: supportsResponsesWebSocket,
  },
  {
    key: 'force_format',
    label: 'Force Format',
    kind: 'flag',
    supports: (type) => type === 1,
  },
  {
    key: 'ollama_openai_chat',
    label: 'Use OpenAI-compatible Ollama chat API',
    kind: 'flag',
    supports: (type) => type === CHANNEL_TYPE_OLLAMA,
  },
  {
    key: 'allow_service_tier',
    label: 'Allow service_tier passthrough',
    kind: 'flag',
    supports: (type) => FIELD_PASSTHROUGH_TYPES.has(type),
  },
  {
    key: 'allow_inference_geo',
    label: 'Allow inference_geo passthrough',
    kind: 'flag',
    supports: (type) => FIELD_PASSTHROUGH_TYPES.has(type),
  },
  {
    key: 'disable_store',
    label: 'Disable store passthrough',
    kind: 'flag',
    supports: (type) => OPENAI_FIELD_PASSTHROUGH_TYPES.has(type),
  },
  {
    key: 'allow_safety_identifier',
    label: 'Allow safety_identifier passthrough',
    kind: 'flag',
    supports: (type) => OPENAI_FIELD_PASSTHROUGH_TYPES.has(type),
  },
  {
    key: 'allow_include_obfuscation',
    label: 'Allow include usage obfuscation passthrough',
    kind: 'flag',
    supports: (type) => OPENAI_FIELD_PASSTHROUGH_TYPES.has(type),
  },
  {
    key: 'allow_speed',
    label: 'Allow speed passthrough',
    kind: 'flag',
    supports: (type) => CLAUDE_FIELD_PASSTHROUGH_TYPES.has(type),
  },
  {
    key: 'claude_beta_query',
    label: 'Allow Claude beta query passthrough',
    kind: 'flag',
    supports: (type) => type === 14,
  },
]

export type BatchDraft = {
  modes: Record<string, string>
  values: Record<string, string>
  plugins: string[]
  proxy: string
  clear: boolean
}

export function requestPatch(fields: BatchField[], draft: BatchDraft) {
  const patch: Record<string, unknown> = {}
  for (const field of fields) {
    const { key, kind } = field
    const mode = draft.modes[key]
    if (!mode || mode === 'keep') continue
    if (kind === 'flag') {
      patch[key] = mode === 'enable'
      continue
    }
    if (mode === 'clear') {
      const empty = { json: {}, lines: [], prompt: '', plugins: [] }
      patch[key] = empty[kind]
      continue
    }
    const text = draft.values[key] ?? ''
    const input = kind === 'plugins' ? draft.plugins : text
    if (typeof input === 'string' ? !input.trim() : !input.length) {
      return { field, error: 'Enter a value or select Clear.' }
    }
    const result = channelFormSchema.shape[key].safeParse(input)
    if (!result.success) return { field, error: result.error.issues[0].message }
    if (kind === 'json') {
      const value: unknown = JSON.parse(text)
      if (!value || typeof value !== 'object' || Array.isArray(value)) {
        return { field, error: 'Invalid JSON format' }
      }
      if (!Object.keys(value).length) {
        return { field, error: 'Enter a value or select Clear.' }
      }
      if (
        key === 'status_code_mapping' &&
        collectInvalidStatusCodeEntries(text).length
      ) {
        return { field, error: 'Use status codes from 100 to 599.' }
      }
      patch[key] = value
    } else {
      patch[key] = kind === 'lines' ? parseResponseFilterLines(text) : input
    }
  }
  return { patch }
}
