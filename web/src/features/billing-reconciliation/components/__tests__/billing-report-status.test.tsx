import { render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { expect, it } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { BillingReportStatus } from '../billing-report-status'

it('lists dates awaiting publication and removes them once a refreshed report covers them', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'zh', resources: { zh } })
  const report = {
    version: 'published-days',
    published_days: 1,
    expected_days: 2,
    as_of: 0,
  }
  const view = render(
    <I18nextProvider i18n={i18n}>
      <BillingReportStatus
        report={{ ...report, missing_days: ['2026-11-08'] }}
      />
    </I18nextProvider>
  )

  expect(screen.getByText('日报未发布 · 2026-11-08')).toBeVisible()

  view.rerender(
    <I18nextProvider i18n={i18n}>
      <BillingReportStatus
        report={{ ...report, version: 'complete', published_days: 2 }}
      />
    </I18nextProvider>
  )

  expect(screen.queryByText('日报未发布 · 2026-11-08')).toBeNull()
})

it('distinguishes days awaiting the current version from days with no published report', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'zh', resources: { zh } })
  const report = {
    version: '-',
    published_days: 0,
    expected_days: 2,
    as_of: 0,
    missing_days: ['2026-11-17'],
  }
  const view = render(
    <I18nextProvider i18n={i18n}>
      <BillingReportStatus
        report={{ ...report, rebuilding_days: ['2026-11-26'] }}
      />
    </I18nextProvider>
  )

  expect(
    screen.getByText('等待当前版本发布 · 已发布 0 天，共 2 天')
  ).toBeVisible()
  expect(screen.getByText('等待当前版本发布 · 2026-11-26')).toBeVisible()
  expect(screen.getByText('日报未发布 · 2026-11-17')).toBeVisible()

  view.rerender(
    <I18nextProvider i18n={i18n}>
      <BillingReportStatus
        report={{ ...report, version: 'current', published_days: 1 }}
      />
    </I18nextProvider>
  )

  expect(screen.queryByText('等待当前版本发布 · 2026-11-26')).toBeNull()
  expect(screen.getByText('日报未发布 · 2026-11-17')).toBeVisible()
})

it('shows the last published day alongside missing days during maintenance', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'zh', resources: { zh } })
  render(
    <I18nextProvider i18n={i18n}>
      <BillingReportStatus
        report={{
          version: 'published-days',
          published_days: 1,
          expected_days: 2,
          as_of: 0,
          paused: true,
          last_published_day: '2026-11-09',
          missing_days: ['2026-11-10'],
        }}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('status')).toHaveTextContent('账单记录正在维护')
  expect(screen.getByRole('status')).toHaveTextContent('数据截至 2026-11-09')
  expect(screen.getByText('日报未发布 · 2026-11-10')).toBeVisible()
})
