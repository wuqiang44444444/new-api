import { fireEvent, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { expect, it } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { CoverageNote } from '../report-controls'

it('shows queued and calculating days as wrapping chips that expand independently of published days', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'zh', resources: { zh } })
  const start = Date.parse('2026-11-18T00:00:00+08:00') / 1000
  render(
    <I18nextProvider i18n={i18n}>
      <CoverageNote
        overview
        view='self'
        data={{
          calendar: [
            { day: start, status: 'published' },
            { day: start + 86400, status: 'building' },
            { day: start + 172800, status: 'not_started' },
          ],
          published: 1,
          rows: [],
          more: false,
        }}
      />
    </I18nextProvider>
  )
  const waiting = screen.getByText('2 天待汇总')
  const queued = screen.getByText('2026-11-20 · 排队中')
  expect(queued).not.toBeVisible()
  fireEvent.click(screen.getByText(/已发布 1 \/ 3/))
  fireEvent.click(waiting)
  const published = screen.getByText('2026-11-18 · 已发布')
  const calculating = screen.getByText('2026-11-19 · 计算中')
  for (const day of [published, calculating, queued]) {
    expect(day).toBeVisible()
    expect(day).toHaveClass('bg-muted', 'rounded')
    expect(day.parentElement).toHaveClass('flex', 'flex-wrap')
  }
  fireEvent.click(waiting)
  expect(queued).not.toBeVisible()
  expect(published).toBeVisible()
})

it('keeps an unpublished month with incomplete sources collapsed and wraps its dates when opened', async () => {
  const i18n = createInstance().use(initReactI18next)
  await i18n.init({ lng: 'zh', resources: { zh } })
  const start = Date.parse('2026-10-01T00:00:00+08:00') / 1000
  render(
    <I18nextProvider i18n={i18n}>
      <CoverageNote
        overview
        view='self'
        data={{
          calendar: Array.from({ length: 31 }, (_, index) => ({
            day: start + 86400 * index,
            status: 'not_started',
            gap: true,
            source_gap: 'partial',
          })),
          published: 0,
          rows: [],
          more: false,
        }}
      />
    </I18nextProvider>
  )
  const disclosure = screen.getByText(/范围不完整.*31.*仅统计已有记录/)
  const first = screen.getByText('2026-10-01 · 等待计算')
  const last = screen.getByText('2026-10-31 · 等待计算')
  expect(disclosure).toBeVisible()
  expect(screen.getByText(/无法确定具体缺失日期/)).toBeVisible()
  expect(first).not.toBeVisible()
  expect(last).not.toBeVisible()

  fireEvent.click(disclosure)
  for (const day of [first, last]) {
    expect(day).toBeVisible()
    expect(day).toHaveClass('bg-muted', 'rounded')
    expect(day.parentElement).toHaveClass('flex', 'flex-wrap')
  }

  fireEvent.click(disclosure)
  expect(last).not.toBeVisible()
})
