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

import type { BillingUnitPrice } from '../types'

export function BillingUnitPriceValues(props: {
  prices?: BillingUnitPrice[] | null
  summary?: boolean
}) {
  const { t } = useTranslation()
  if (!props.prices?.length) {
    if (props.summary) return <>{t('See statement details')}</>
    return (
      <span aria-label={`${t('Unit price')} · ${t('Not recorded')}`}>—</span>
    )
  }
  return (
    <div className='space-y-0.5 text-xs tabular-nums'>
      {props.prices.map((price) => (
        <div
          key={`${price.label}:${price.unit}:${price.unit_price_quantity}:${price.unit_price_usd}`}
        >
          {t(price.label)} {price.unit_price_usd} USD /{' '}
          {price.unit_price_quantity.toLocaleString()}{' '}
          {price.unit === 'token' ? t('token (unit)') : t(price.unit)}
        </div>
      ))}
    </div>
  )
}
