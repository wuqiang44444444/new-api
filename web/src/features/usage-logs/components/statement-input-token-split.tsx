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
import { useTranslation } from 'react-i18next'

type StatementInputTokenSplitProps = {
  facts?: {
    input_token_usage?: boolean
    input_tokens_unavailable?: boolean
    input_text_tokens?: number | null
    input_image_tokens?: number | null
  }
}

export function StatementInputTokenSplit(props: StatementInputTokenSplitProps) {
  const { t } = useTranslation()
  const facts = props.facts
  if (!facts?.input_token_usage) return null
  const missing =
    facts.input_text_tokens == null || facts.input_image_tokens == null
  let explanation: string | undefined
  if (missing) {
    explanation = facts.input_tokens_unavailable
      ? t('Input breakdown cannot be verified')
      : t('Input total is recorded but the breakdown cannot be verified')
  }

  return (
    <span
      className='text-muted-foreground block text-xs tabular-nums'
      title={explanation}
    >
      {t('Text Input Tokens')}{' '}
      {facts.input_text_tokens?.toLocaleString() ?? '—'}
      {' · '}
      {t('Image Input Tokens')}{' '}
      {facts.input_image_tokens?.toLocaleString() ?? '—'}
      {explanation && <span className='sr-only'>. {explanation}</span>}
    </span>
  )
}
