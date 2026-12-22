import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { TaskVideoParameters } from '../task-video-parameters'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

afterEach(cleanup)

it.each([
  ['pending', 'Precharged quota'],
  ['awaiting_usage', 'Precharged quota'],
  ['settled', 'Settled quota'],
  [undefined, 'Settled quota'],
])('describes the quota for billing state %s', (billingState, label) => {
  render(
    <TaskVideoParameters
      details={{ settlement: { billing_state: billingState, quota: 50 } }}
    />
  )

  expect(screen.getByText(label)).toBeTruthy()
})
