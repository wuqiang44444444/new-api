import { useQuery } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import {
  Copy,
  Check,
  Route,
  Settings2,
  AlertTriangle,
  Headphones,
  Monitor,
  Cloud,
  Globe,
  ShieldCheck,
  UserCog,
  Info,
  LogIn,
  Workflow,
} from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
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
import { amountUnavailableReasonText } from '@/features/billing-reconciliation/estimate-display'
import { billingModeLabel } from '@/features/billing-reconciliation/lib'
import { DynamicPricingBreakdown } from '@/features/pricing/components/dynamic-pricing-breakdown'
import { TokenPricingNote } from '@/features/pricing/components/token-pricing-note'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { BILLING_PRICING_VARS } from '@/features/pricing/lib/billing-expr'
import { compileBillingExpression } from '@/features/pricing/lib/billing-expression/parser'
import {
  getCachePriceLabels,
  getCachePricingMode,
} from '@/features/pricing/lib/cache-pricing'
import { pluginUsageSchema } from '@/features/pricing/lib/plugin-pricing'
import { PolicyDecisionRecord } from '@/features/system-settings/request-policies/decision-record'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import {
  getCurrencyDisplay,
  formatBillingCurrencyFromUSD,
} from '@/lib/currency'
import {
  formatDateTimeStr,
  formatLogQuota,
  formatTokens,
  formatUseTime,
} from '@/lib/format'
import { cn } from '@/lib/utils'

import { getUsageLogDetail } from '../../api'
import { AuditDetailFields } from '../../audit/components/audit-detail-fields'
import type { UsageLog } from '../../data/schema'
import { getContractDiscountFact } from '../../lib/discount-display'
import {
  parseLogOther,
  getParamOverrideActionLabel,
  parseAuditLine,
  decodeBillingExprB64,
  getTieredBillingSummary,
  hasAnyCacheTokens,
  isViolationFeeLog,
  getFirstResponseTimeColor,
  getResponseTimeColor,
  getReasoningEffortVariant,
  logTokenName,
  renderAuditContent,
  renderLogContent,
} from '../../lib/format'
import { buildQuotaAuditOperation } from '../../lib/quota-audit-operation'
import { buildTaskCostSummary } from '../../lib/task-cost'
import {
  getLogTypeConfig,
  isPerCallBilling,
  isTimingLogType,
} from '../../lib/utils'
import { USAGE_BILLING_PATH, type LogOtherData } from '../../types'
import { BillingEquation } from '../billing-equation'
import { LogDiscountCell } from '../log-discount-cell'
import { ResponseModelDetails } from '../model-badge'
import { PluginAuthorLink } from '../plugin-author-link'
import {
  RequestPluginAdminSteps,
  RequestPluginRecord,
} from '../request-plugin-record'
import { TaskCostDisplay } from '../task-cost-display'
import { TaskEvidence } from '../task-evidence'
import { DetailRow, DetailSection } from './log-detail-layout'

// Maps a channel-update changed-field token (as recorded by the backend audit)
// to its i18n label key for display in the audit details.
const CHANNEL_FIELD_LABELS: Record<string, string> = {
  status: 'Status',
  models: 'Models',
  group: 'Group',
  type: 'Type',
  base_url: 'Base URL',
  key: 'Key',
}

function timingTextColorClass(
  variant: 'success' | 'warning' | 'danger'
): string {
  if (variant === 'success') return 'text-emerald-600'
  if (variant === 'warning') return 'text-amber-600'
  return 'text-rose-600'
}

function formatRatio(ratio: number | undefined): string {
  if (ratio == null) return '-'
  return ratio.toFixed(4)
}

function getUsageBillingPathLabel(
  t: TFunction,
  adminInfo: LogOtherData['admin_info']
): string {
  switch (adminInfo?.usage_billing_path) {
    case USAGE_BILLING_PATH.LOCAL:
      return t('Local Billing')
    case USAGE_BILLING_PATH.OPENAI:
      return t('Upstream Response (billing-usage-openai)')
    case USAGE_BILLING_PATH.OPENAI_ESTIMATED:
      return t('Upstream Response (billing-usage-openai-estimated)')
    case USAGE_BILLING_PATH.ANTHROPIC:
      return t('Upstream Response (billing-usage-anthropic)')
    case USAGE_BILLING_PATH.ANTHROPIC_ESTIMATED:
      return t('Upstream Response (billing-usage-anthropic-estimated)')
    case USAGE_BILLING_PATH.GEMINI:
      return t('Upstream Response (billing-usage-gemini)')
    case USAGE_BILLING_PATH.GEMINI_ESTIMATED:
      return t('Upstream Response (billing-usage-gemini-estimated)')
    case USAGE_BILLING_PATH.UPSTREAM:
      return t('Upstream Response')
    default:
      return adminInfo?.local_count_tokens
        ? t('Local Billing')
        : t('Upstream Response')
  }
}

function isUsageBillingPathLocal(
  adminInfo: LogOtherData['admin_info']
): boolean {
  if (adminInfo?.usage_billing_path) {
    return adminInfo.usage_billing_path === USAGE_BILLING_PATH.LOCAL
  }
  return adminInfo?.local_count_tokens === true
}

function quotaSaturationKindLabel(
  kind: 'overflow' | 'underflow' | 'nan',
  t: (key: string) => string
): string {
  if (kind === 'overflow') return t('Overflow')
  if (kind === 'underflow') return t('Underflow')
  return t('Invalid (NaN)')
}

function BillingBreakdown(props: {
  log: UsageLog
  other: LogOtherData
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const { log, other, isAdmin } = props
  const facts = other.billing_facts
  if (facts?.image_task_fully_refunded) {
    const precharge = facts.image_precharge
    return (
      <>
        <DetailSection label={t('Billing Details')}>
          <DetailRow
            label={t('Settlement')}
            value={t('Customer-refunded task hold')}
          />
          <DetailRow
            label={t('Billing Mode')}
            value={t(billingModeLabel(facts.billing_mode))}
          />
          {facts.billing_mode === 'per_image' && (
            <DetailRow
              label={t('Billable image count')}
              value={facts.billable_image_count ?? t('Not recorded')}
            />
          )}
          <OriginalAmountRows log={log} facts={facts} />
          <DetailRow
            label={t('Total Cost')}
            value={formatLogQuota(log.quota)}
            mono
          />
        </DetailSection>
        {precharge && (
          <DetailSection label={t('Precharge calculation')}>
            {precharge.unit_price_usd != null && (
              <DetailRow
                label={t(
                  facts.billing_mode === 'per_image'
                    ? 'Price per image'
                    : 'Price per request'
                )}
                value={formatBillingCurrencyFromUSD(precharge.unit_price_usd, {
                  digitsLarge: 4,
                  digitsSmall: 6,
                  abbreviate: false,
                })}
                mono
              />
            )}
            {precharge.image_count != null && (
              <DetailRow
                label={t('Estimated image count')}
                value={precharge.image_count}
              />
            )}
            <DetailRow
              label={t('Precharged amount')}
              value={formatLogQuota(precharge.quota)}
              mono
            />
          </DetailSection>
        )}
      </>
    )
  }
  const taskCost = buildTaskCostSummary(log.type, log.quota, other)
  const isPerCall = isPerCallBilling(other.model_price)
  const isClaude = other.claude === true
  // OpenAI 12-hour cache writes have their own price, listed like Claude's.
  const hasCacheWrite12h = (other.cache_creation_tokens_12h || 0) > 0
  const isTieredExpr = other.billing_mode === 'tiered_expr'
  const tieredSummary = getTieredBillingSummary(other, log.model_name)

  const rows: Array<{ label: string; value: ReactNode }> = []
  const priceOpts = { digitsLarge: 4, digitsSmall: 6, abbreviate: false }
  const fmtPrice = (usd: number) => formatBillingCurrencyFromUSD(usd, priceOpts)
  const baseInputUSD =
    other.model_ratio != null
      ? (other.model_ratio * 1000000) / getCurrencyDisplay().config.quotaPerUnit
      : 0
  const explanation = other.billing_explanation
  const storage =
    other.billing_event === 'cache_storage' ||
    other.billing_facts?.billing_mode === 'cache_storage'
  if (explanation?.lines.length || storage) {
    let billingMode = isPerCall ? 'Per-call' : 'Per-token'
    if (isTieredExpr) {
      billingMode = 'Dynamic Pricing'
    } else if (other.billing_facts?.billing_mode === 'per_image') {
      billingMode = 'Per image'
    } else if (storage) {
      billingMode = 'Cache storage fee'
    }
    rows.push({
      label: t('Billing Mode'),
      value: t(billingMode),
    })
    if (storage) {
      const start = other.hour_start ?? log.created_at
      const end = other.hour_end ?? start + 3600
      rows.push({
        label: t('Billing Period'),
        value: `${formatDateTimeStr(new Date(start * 1000))} – ${formatDateTimeStr(new Date(end * 1000))}`,
      })
    }
    for (const line of explanation?.lines ?? []) {
      if (line.label === 'Text Input' && line.unit === 'token') {
        rows.push({
          label: t('Text input price'),
          value: `${fmtPrice(line.unit_price_usd)}/M`,
        })
      }
      const unit = line.unit === 'token' ? 'M token' : t(line.unit)
      const priceUnit = line.unit === 'token-hour' ? `M ${unit}` : unit
      rows.push({
        label: t(line.label),
        value: (
          <BillingEquation
            quantity={`${line.quantity.toLocaleString()} ${t(line.unit)}`}
            price={`${fmtPrice(line.unit_price_usd)}/${priceUnit}`}
            subtotal={fmtPrice(line.subtotal_usd)}
          />
        ),
      })
    }
    if (explanation?.current_quota_conversion) {
      rows.push({
        label: t('Amount'),
        value: t('Amounts use the current quota conversion rate.'),
      })
    }
  } else if (other.billing_usage_status === 'unverified') {
    rows.push({
      label: t('Billing Mode'),
      value: t('Model usage unverified'),
    })
  } else if (isTieredExpr) {
    rows.push({
      label: t('Billing Mode'),
      value: t('Dynamic Pricing'),
    })
    // 命中档位来自当次结算运行痕迹（matched_tier），是日志事实，与单价
    // 投影是否可展开无关；单价条目只在后端投影可用时展示。
    rows.push({
      label: t('Matched Tier'),
      value: other.matched_tier || t('No matching results'),
    })
    if (other.service_tier) {
      rows.push({
        label: t('Service tier'),
        value: other.service_tier,
      })
    }
    if (tieredSummary?.conditionResultsUnavailable) {
      rows.push({
        label: t('Dynamic Pricing'),
        value: t('Historical condition results are unavailable.'),
      })
    } else if (tieredSummary) {
      for (const entry of tieredSummary.priceEntries) {
        rows.push({
          label: t(entry.shortLabel),
          value: `${fmtPrice(entry.price)}/${entry.unit === 'token' ? 'M' : t(entry.unit)}`,
        })
      }
    }
  } else if (facts?.billing_mode === 'per_image') {
    rows.push({ label: t('Billing Mode'), value: t('Per image') })
    if (other.model_price != null) {
      rows.push({
        label: t('Price per image'),
        value: fmtPrice(other.model_price),
      })
    }
  } else if (isPerCall) {
    rows.push({ label: t('Billing Mode'), value: t('Per-call') })
    if (other.model_price != null) {
      rows.push({
        label: t('Model Price'),
        value: fmtPrice(other.model_price),
      })
    }
  } else {
    rows.push({ label: t('Billing Mode'), value: t('Per-token') })
    if (other.model_ratio != null) {
      rows.push({
        label: t('Input'),
        value: `${fmtPrice(baseInputUSD)}/M`,
      })
    }
    if (other.completion_ratio != null && other.model_ratio != null) {
      rows.push({
        label: t('Output'),
        value: `${fmtPrice(baseInputUSD * other.completion_ratio)}/M`,
      })
    }
  }

  const userGR = other.user_group_ratio
  const isUserGR = userGR != null && Number.isFinite(userGR) && userGR !== -1
  const effectiveGR = isUserGR ? userGR : other.group_ratio
  if (effectiveGR != null && Number.isFinite(effectiveGR)) {
    rows.push({
      label: isUserGR ? t('User Exclusive Ratio') : t('Group Ratio'),
      value: `${formatRatio(effectiveGR)}x`,
    })
  }

  // 与列表共用合同判定：普通日志无合同字段按无合同展示；
  // 明确未知或存在不完整/冲突合同事实时不推算合同因子。
  const contractFact = getContractDiscountFact(other)
  const contractDiscount = contractFact.ratio ?? 0
  const hasContractDiscount = contractFact.state === 'applied'
  if (hasContractDiscount) {
    rows.push({
      label: t('Contract discount'),
      value: other.contract_name
        ? `${other.contract_name} · ${formatRatio(contractDiscount)}x`
        : `${formatRatio(contractDiscount)}x`,
    })
  } else if (contractFact.state === 'not_applied') {
    rows.push({
      label: t('Contract discount'),
      value: t('No contract'),
    })
  } else {
    rows.push({
      label: t('Contract discount'),
      value: t('Not recorded'),
    })
  }

  const groupRatioKnown =
    effectiveGR != null && Number.isFinite(effectiveGR) && effectiveGR > 0
  let contractFactor: number | null = null
  if (hasContractDiscount) {
    contractFactor = contractDiscount
  } else if (contractFact.state === 'not_applied') {
    contractFactor = 1
  }
  if (groupRatioKnown && contractFactor != null) {
    const finalFactor = effectiveGR * contractFactor
    const factorText =
      contractFactor === 1
        ? `${formatRatio(effectiveGR)}x`
        : `${formatRatio(effectiveGR)} × ${formatRatio(contractFactor)} = ${formatRatio(finalFactor)}x`
    rows.push({ label: t('Final discount'), value: factorText })
  }
  if (
    other.tool_surcharges != null ||
    other.fee_quota != null ||
    other.web_search_price != null ||
    other.file_search_price != null ||
    other.image_generation_call_price != null
  ) {
    rows.push({
      label: t('Auxiliary charges'),
      value: t(
        'Contract discounts apply to the model subtotal only; auxiliary charges follow their own rules.'
      ),
    })
  }

  if (
    !explanation?.lines.length &&
    !isTieredExpr &&
    facts?.billing_mode !== 'per_image' &&
    (isClaude || hasCacheWrite12h) &&
    hasAnyCacheTokens(other)
  ) {
    if (other.cache_ratio != null && other.cache_ratio !== 1) {
      rows.push({
        label: t('Cache Read'),
        value: `${fmtPrice(baseInputUSD * other.cache_ratio)}/M`,
      })
    }
    if (
      other.cache_creation_ratio != null &&
      other.cache_creation_ratio !== 1
    ) {
      rows.push({
        label: hasCacheWrite12h ? t('Cache Write (30m)') : t('Cache Write'),
        value: `${fmtPrice(baseInputUSD * other.cache_creation_ratio)}/M`,
      })
    }
    if (
      other.cache_creation_ratio_5m != null &&
      other.cache_creation_ratio_5m !== 0
    ) {
      rows.push({
        label: t('Cache Write (5m)'),
        value: `${fmtPrice(baseInputUSD * other.cache_creation_ratio_5m)}/M`,
      })
    }
    if (
      other.cache_creation_ratio_1h != null &&
      other.cache_creation_ratio_1h !== 0
    ) {
      rows.push({
        label: t('Cache Write (1h)'),
        value: `${fmtPrice(baseInputUSD * other.cache_creation_ratio_1h)}/M`,
      })
    }
    if (
      other.cache_creation_ratio_12h != null &&
      other.cache_creation_ratio_12h !== 0
    ) {
      rows.push({
        label: t('Cache Write (12h)'),
        value: `${fmtPrice(baseInputUSD * other.cache_creation_ratio_12h)}/M`,
      })
    }
  }

  if (!isTieredExpr) {
    if (other.audio_ratio != null && other.audio_ratio !== 1) {
      rows.push({
        label: t('Audio input'),
        value: `${fmtPrice(baseInputUSD * other.audio_ratio)}/M`,
      })
    }

    if (
      other.audio_completion_ratio != null &&
      other.audio_completion_ratio !== 1
    ) {
      rows.push({
        label: t('Audio output'),
        value: `${fmtPrice(baseInputUSD * other.audio_completion_ratio)}/M`,
      })
    }

    if (other.image_ratio != null && other.image_ratio !== 1) {
      rows.push({
        label: t('Image input'),
        value: `${fmtPrice(baseInputUSD * other.image_ratio)}/M`,
      })
    }
  }

  if (other.web_search && other.web_search_call_count) {
    rows.push({
      label: t('Web Search'),
      value: `${other.web_search_call_count}x${other.web_search_price ? ` (${fmtPrice(other.web_search_price)})` : ''}`,
    })
  }

  if (other.file_search && other.file_search_call_count) {
    rows.push({
      label: t('File Search'),
      value: `${other.file_search_call_count}x${other.file_search_price ? ` (${fmtPrice(other.file_search_price)})` : ''}`,
    })
  }

  if (other.image_generation_call && other.image_generation_call_price) {
    rows.push({
      label: t('Image Generation'),
      value: fmtPrice(other.image_generation_call_price),
    })
  }

  if (other.audio_input_seperate_price && other.audio_input_price) {
    rows.push({
      label: t('Audio Input Price'),
      value: fmtPrice(other.audio_input_price),
    })
  }

  if (facts?.billing_mode === 'per_image') {
    rows.push({
      label: t('Images generated'),
      value: other.completed_image_count ?? t('Not recorded'),
    })
    rows.push({
      label: t('Billable image count'),
      value: facts.billable_image_count ?? t('Not recorded'),
    })
  }

  if (isAdmin && other.admin_info) {
    rows.push({
      label: t('Billing Path'),
      value: getUsageBillingPathLabel(t, other.admin_info),
    })
  }

  const usageFacts =
    other.usage_facts != null &&
    typeof other.usage_facts === 'object' &&
    !Array.isArray(other.usage_facts)
      ? Object.entries(other.usage_facts)
      : []

  return (
    <DetailSection label={t('Billing Details')}>
      {isTieredExpr &&
        other.billing_facts?.billing_mode !== 'per_image' &&
        !other.usage_facts &&
        !taskCost &&
        other.billing_unit !== 'request' && (
          <TokenPricingNote
            imageGeneration={
              other.request_path === '/v1/images/generations' ||
              other.request_path === '/v1/images/edits'
            }
          />
        )}
      {isTieredExpr && explanation && explanation.lines.length === 0 && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Itemized costs cannot be verified from the recorded billing evidence. The recorded charge is unchanged.'
          )}
        </p>
      )}
      {!!explanation?.lines.length && (
        <p className='text-muted-foreground text-xs'>
          {t('Final charges are rounded to the smallest billing unit.')}
        </p>
      )}
      {rows.map((row) => (
        <DetailRow key={row.label} label={row.label} value={row.value} mono />
      ))}
      <OriginalAmountRows log={log} facts={other.billing_facts} />
      {usageFacts.length > 0 && (
        <>
          <Label className='text-xs font-semibold'>
            {t('Usage parameters')}
          </Label>
          {usageFacts.map(([key, value]) => (
            <DetailRow
              key={`usage-fact-${key}`}
              label={key}
              value={String(value)}
              mono
            />
          ))}
        </>
      )}
      {taskCost ? (
        <TaskCostDisplay
          summary={taskCost}
          subscription={other.billing_source === 'subscription'}
        />
      ) : (
        <DetailRow
          label={t('Total Cost')}
          value={formatLogQuota(log.quota)}
          mono
        />
      )}
    </DetailSection>
  )
}

function OriginalAmountRows(props: {
  log: UsageLog
  facts?: LogOtherData['billing_facts']
}) {
  const { t } = useTranslation()
  const { facts, log } = props
  if (facts?.counts_toward_bill === false) return null

  const original = facts?.recorded_original
  const quota = original && /^\d+$/.test(original) ? Number(original) : null
  const known =
    quota != null &&
    Number.isSafeInteger(quota) &&
    Number.isSafeInteger(log.quota) &&
    Number.isSafeInteger(quota - log.quota)
  return (
    <>
      <DetailRow
        label={t('List price')}
        value={
          known ? (
            formatLogQuota(quota)
          ) : (
            <>
              {t('Cannot calculate')}
              <span className='text-muted-foreground block text-xs'>
                {amountUnavailableReasonText(facts?.estimate_reasons, t)}
              </span>
            </>
          )
        }
        mono
      />
      <DetailRow
        label={t('Savings')}
        value={
          known ? formatLogQuota(quota - log.quota) : t('Cannot calculate')
        }
        mono
      />
      {facts?.original_source === 'unique_settlement_replay' && (
        <>
          <DetailRow
            label={t('List price source')}
            value={t('Unique solution verified against the actual charge')}
          />
          {facts.derived_output_image_tokens != null && (
            <DetailRow
              label={t('Derived output image tokens')}
              value={facts.derived_output_image_tokens.toLocaleString()}
              mono
            />
          )}
        </>
      )}
      <ContractSettlementRows settlement={facts?.contract_settlement} />
    </>
  )
}

function ContractSettlementRows(props: {
  settlement?: NonNullable<LogOtherData['billing_facts']>['contract_settlement']
}) {
  const { t } = useTranslation()
  const { settlement } = props
  if (!settlement) return null
  return (
    <>
      <DetailRow
        label={t('Expected task charge under frozen contract')}
        value={formatLogQuota(settlement.expected_quota)}
        mono
      />
      <DetailRow
        label={t('Actual task charge')}
        value={formatLogQuota(settlement.actual_quota)}
        mono
      />
      <DetailRow
        label={t('Task charge difference (actual minus expected)')}
        value={formatLogQuota(settlement.delta_quota)}
        mono
      />
    </>
  )
}

function TokenBreakdown(props: { log: UsageLog; other: LogOtherData }) {
  const { t } = useTranslation()
  const { log, other } = props

  const promptTokens =
    other.billing_facts?.input_tokens ?? (log.prompt_tokens || 0)
  const completionTokens =
    other.billing_facts?.output_tokens ?? (log.completion_tokens || 0)
  const cacheRead =
    other.billing_facts?.cache_read_tokens ?? (other.cache_tokens || 0)
  const cacheWrite =
    other.billing_facts?.cache_write_tokens ??
    (other.cache_creation_tokens || 0)
  const cacheWrite5m = other.cache_creation_tokens_5m || 0
  const cacheWrite1h = other.cache_creation_tokens_1h || 0
  const cacheWrite12h = other.cache_creation_tokens_12h || 0
  // cache_creation_tokens counts OpenAI 30-minute and 12-hour writes together.
  const cacheWrite30m =
    cacheWrite12h > 0 ? Math.max(cacheWrite - cacheWrite12h, 0) : 0
  const hasTokens = promptTokens > 0 || completionTokens > 0

  if (
    !hasTokens &&
    !other.cache_write_unavailable &&
    !other.billing_facts?.input_tokens_unavailable
  ) {
    return null
  }

  const compiled = compileBillingExpression(
    decodeBillingExprB64(other.expr_b64)
  )
  const cacheMode = getCachePricingMode(
    compiled.status === 'ready' ? compiled.variables : [],
    log.model_name
  )

  const rows: Array<{ label: string; value: string }> = []

  rows.push({
    label: t('Input Tokens'),
    value: other.billing_facts?.input_tokens_unavailable
      ? t('Not recorded')
      : promptTokens.toLocaleString(),
  })
  if (other.cache_write_unavailable) {
    rows.push({ label: t('Cache Write'), value: t('Not recorded') })
  }
  rows.push({
    label: t('Output Tokens'),
    value: completionTokens.toLocaleString(),
  })

  const imageUsage = other.image_token_usage
  if (imageUsage) {
    for (const [label, count] of [
      [t('Text Input'), imageUsage.text_input],
      [t('Image In'), imageUsage.image_input],
      [t('Text Output'), imageUsage.text_output],
      [t('Image Out'), imageUsage.image_output],
    ] as const) {
      if (count !== undefined && Number.isFinite(count)) {
        rows.push({ label, value: count.toLocaleString() })
      }
    }
  }

  if (cacheRead > 0) {
    rows.push({
      label: t('Cache Read'),
      value: cacheRead.toLocaleString(),
    })
  }

  if (other.cache_read_tokens_reported !== undefined || other.billing_tokens) {
    let cacheEvidence = t('Not recorded')
    if (other.cache_read_tokens_reported === true) {
      cacheEvidence = t('Reported by upstream')
    }
    if (other.cache_read_tokens_reported === false) {
      cacheEvidence = t('Upstream did not report cache usage')
    }
    rows.push({ label: t('Cache usage evidence'), value: cacheEvidence })
  }

  if (other.image_cache_tokens !== undefined) {
    rows.push({
      label: t('Image Cache'),
      value: other.image_cache_tokens.toLocaleString(),
    })
  }

  if (
    cacheWrite > 0 &&
    cacheWrite5m === 0 &&
    cacheWrite1h === 0 &&
    cacheWrite12h === 0
  ) {
    rows.push({
      label: t('Cache Write'),
      value: cacheWrite.toLocaleString(),
    })
  }

  if (cacheWrite5m > 0) {
    rows.push({
      label: t('Cache Write (5m)'),
      value: cacheWrite5m.toLocaleString(),
    })
  }

  if (cacheWrite1h > 0) {
    rows.push({
      label: t('Cache Write (1h)'),
      value: cacheWrite1h.toLocaleString(),
    })
  }

  if (cacheWrite30m > 0) {
    rows.push({
      label: t('Cache Write (30m)'),
      value: cacheWrite30m.toLocaleString(),
    })
  }

  if (cacheWrite12h > 0) {
    rows.push({
      label: t('Cache Write (12h)'),
      value: cacheWrite12h.toLocaleString(),
    })
  }

  const billableImageInput =
    other.admin_info?.image_billing_input_tokens ?? other.image_output
  if (
    other.image &&
    billableImageInput != null &&
    imageUsage?.image_input == null
  ) {
    rows.push({
      label: t('Image In'),
      value: billableImageInput.toLocaleString(),
    })
  }

  return (
    <DetailSection label={t('Token Breakdown')}>
      {rows.map((row) => (
        <DetailRow key={row.label} label={row.label} value={row.value} mono />
      ))}
      {other.billing_tokens && (
        <div
          role='group'
          aria-label={t('Billable token breakdown')}
          className='space-y-2'
        >
          <Label className='text-xs font-semibold'>
            {t('Billable token breakdown')}
          </Label>
          {BILLING_PRICING_VARS.map((variable) => {
            const count = other.billing_tokens?.[variable.key]
            if (count === undefined || !Number.isFinite(count)) return null
            return (
              <DetailRow
                key={variable.key}
                label={t(getCachePriceLabels(variable, cacheMode).shortLabel)}
                value={count.toLocaleString()}
                mono
              />
            )
          })}
        </div>
      )}
    </DetailSection>
  )
}

interface DetailsDialogProps {
  log: UsageLog
  isAdmin: boolean
  isRoot: boolean
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function DetailsDialog(props: DetailsDialogProps) {
  if (props.open && props.log.detail_ref) {
    return <LogDetailLoader {...props} detailRef={props.log.detail_ref} />
  }
  return <FullLogDetailsDialog {...props} />
}

function LogDetailLoader(props: DetailsDialogProps & { detailRef: string }) {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: [
      'usage-log-detail',
      props.isAdmin,
      props.isRoot,
      props.detailRef,
    ],
    queryFn: ({ signal }) =>
      getUsageLogDetail(
        props.detailRef,
        props.isAdmin,
        signal,
        props.log.created_at
      ),
    retry: false,
  })
  if (query.data) {
    return (
      <FullLogDetailsDialog
        {...props}
        log={{ ...query.data, channel_name: props.log.channel_name }}
      />
    )
  }
  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('View details')}
    >
      {query.isError ? (
        <ErrorState onRetry={() => void query.refetch()} />
      ) : (
        <LoadingState />
      )}
    </Dialog>
  )
}

function FullLogDetailsDialog(props: DetailsDialogProps) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({ notify: false })
  const other = parseLogOther(props.log.other)
  const evidenceTaskId = props.log.request_id?.startsWith('task-billing:')
    ? other?.task_id
    : undefined
  const typeConfig = getLogTypeConfig(props.log.type, other)

  const isViolation = isViolationFeeLog(other)
  const isRefund = props.log.type === 6
  const isConsume = props.log.type === 2
  const isTopup = props.log.type === 1
  const isManage = props.log.type === 3
  const isSubscription = other?.billing_source === 'subscription'
  const taskCost = buildTaskCostSummary(props.log.type, props.log.quota, other)
  const isTieredBilling =
    isConsume &&
    !isViolation &&
    !other?.billing_facts?.image_task_fully_refunded &&
    other?.billing_mode === 'tiered_expr' &&
    !!other?.expr_b64
  const pricingData = usePricingData(props.open && isTieredBilling)
  const billingUsageSchema = pluginUsageSchema(
    pricingData.models.find(
      (model) => model.model_name === props.log.model_name
    ),
    other?.admin_info?.task_plugin?.key
  )
  const hasAudioTokens = other?.ws || other?.audio
  const showTiming = isTimingLogType(props.log.type)
  const showAdminIp =
    !!props.log.ip && (showTiming || (props.isAdmin && isTopup))
  const adminInfo = other?.admin_info
  const topupAuditFields =
    isTopup && props.isAdmin && adminInfo
      ? ([
          adminInfo.payment_method && {
            label: t('Order Payment Method'),
            value: adminInfo.payment_method,
          },
          adminInfo.callback_payment_method && {
            label: t('Callback Payment Method'),
            value: adminInfo.callback_payment_method,
          },
          adminInfo.caller_ip && {
            label: t('Callback Caller IP'),
            value: adminInfo.caller_ip,
          },
          adminInfo.server_ip && {
            label: t('Server IP'),
            value: adminInfo.server_ip,
          },
          adminInfo.node_name && {
            label: t('Node Name'),
            value: adminInfo.node_name,
          },
          adminInfo.version && {
            label: t('System Version'),
            value: adminInfo.version,
          },
        ].filter(Boolean) as Array<{ label: string; value: string }>)
      : []
  const showLegacyTopupWarning = isTopup && props.isAdmin && !adminInfo
  const showTopupAuditSection =
    isTopup &&
    props.isAdmin &&
    (topupAuditFields.length > 0 || showLegacyTopupWarning)
  const manageOperator = (() => {
    if (!isManage || !props.isAdmin || !adminInfo) return null
    const username = adminInfo.admin_username
    const id = adminInfo.admin_id
    const hasUsername = username != null && String(username).trim() !== ''
    const hasId = id != null && String(id).trim() !== ''
    if (!hasUsername && !hasId) return null
    if (hasUsername && hasId) return `${username} (ID: ${id})`
    if (hasUsername) return String(username)
    return `ID: ${id}`
  })()
  const authMethodLabel = (() => {
    if (!isManage || !props.isAdmin || !adminInfo?.auth_method) return ''
    if (adminInfo.auth_method === 'access_token') return t('Access Token')
    if (adminInfo.auth_method === 'session') return t('Session')
    return String(adminInfo.auth_method)
  })()

  // Top-up, audit, and login logs share the language-independent descriptor.
  const quotaOperation = isTopup
    ? buildQuotaAuditOperation(
        other?.op?.action ?? '',
        other?.op?.params ?? {},
        true,
        t
      )
    : null
  const operationText = renderAuditContent(other, t)
  const details =
    (isTopup ? operationText : null) ??
    renderLogContent(other, t) ??
    props.log.content ??
    ''
  const auditRoute = isManage && props.isAdmin ? other?.audit_info : undefined
  // Channel update records which fields changed (stable field tokens); render
  // them with their localized labels for admins.
  const changedFieldTokens =
    isManage &&
    props.isAdmin &&
    Array.isArray(other?.op?.params?.changed_fields)
      ? (other.op.params.changed_fields as string[])
      : []
  const changedFieldsText = changedFieldTokens
    .map((field) => t(CHANNEL_FIELD_LABELS[field] ?? field))
    .join(', ')
  const showManageAuditSection =
    isManage && props.isAdmin && (operationText != null || auditRoute != null)

  // Login audit (type=7); visible to the log owner, not admin-only.
  const isLogin = props.log.type === 7
  const loginAuditFields = isLogin
    ? ([
        other?.login_method && {
          label: t('Login Method'),
          value: String(other.login_method),
        },
        props.log.ip && {
          label: t('IP Address'),
          value: props.log.ip,
        },
        other?.user_agent && {
          label: t('User Agent'),
          value: String(other.user_agent),
        },
      ].filter(Boolean) as Array<{ label: string; value: string }>)
    : []

  const conversionChain =
    other && Array.isArray(other.request_conversion)
      ? other.request_conversion.filter(Boolean)
      : []
  const conversionLabel =
    conversionChain.length <= 1
      ? t('Native format')
      : conversionChain.join(' -> ')
  const showConversion =
    props.isAdmin &&
    props.log.type !== 6 &&
    (other?.request_path || conversionChain.length > 0)

  const useChannel = other?.admin_info?.use_channel
  const channelChain =
    useChannel && useChannel.length > 0 ? useChannel.join(' → ') : undefined
  const reasoningEffortVariant = getReasoningEffortVariant(
    other?.reasoning_effort
  )

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={
        <>
          {t('Log Details')}
          <StatusBadge
            label={t(typeConfig.label)}
            variant={typeConfig.color as StatusBadgeProps['variant']}
            size='sm'
            copyable={false}
          />
        </>
      }
      description={t('View the complete details for this log entry')}
      contentClassName={cn(
        'min-w-0 overflow-hidden',
        'max-sm:max-h-(--dialog-available-height) max-sm:w-[calc(100vw-1.5rem)] max-sm:max-w-[calc(100vw-1.5rem)] max-sm:p-4',
        isTieredBilling ? 'sm:max-w-4xl lg:max-w-5xl' : 'sm:max-w-lg'
      )}
      headerClassName='max-sm:gap-1'
      titleClassName='flex items-center gap-2 text-base'
      descriptionClassName='sr-only'
      contentHeight='min(72dvh, 720px)'
      bodyClassName='pr-2 sm:pr-4'
    >
      <div className='w-full max-w-full min-w-0 space-y-2.5 overflow-x-hidden py-1 sm:space-y-3'>
        {props.isAdmin && (
          <TaskEvidence
            key={props.log.request_id}
            taskId={evidenceTaskId}
            requestId={props.log.request_id}
            isRoot={props.isRoot}
          />
        )}

        {/* Overview section - key identifiers */}
        <div className='min-w-0 space-y-1'>
          {props.log.request_id && (
            <DetailRow
              label={t('Request ID')}
              value={props.log.request_id}
              mono
            />
          )}
          {props.log.upstream_request_id && (
            <DetailRow
              label={t('Upstream Request ID')}
              value={props.log.upstream_request_id}
              mono
            />
          )}

          {props.isAdmin && props.log.channel > 0 && (
            <DetailRow
              label={t('Channel')}
              value={
                <span>
                  {props.log.channel}
                  {props.log.channel_name && (
                    <span className='text-muted-foreground'>
                      {' '}
                      ({props.log.channel_name})
                    </span>
                  )}
                </span>
              }
              mono
            />
          )}

          {channelChain && props.isAdmin && (
            <DetailRow label={t('Retry Chain')} value={channelChain} mono />
          )}

          {props.log.token_name && (
            <DetailRow
              label={t('Token')}
              value={logTokenName(props.log, t)}
              mono
            />
          )}

          {(props.log.group || other?.group) && (
            <DetailRow
              label={t('Group')}
              value={props.log.group || other?.group || ''}
              mono
            />
          )}

          {showAdminIp && (
            <DetailRow
              label={t('IP Address')}
              value={
                <span className='flex items-center gap-1'>
                  <Globe className='size-3 text-amber-500' aria-hidden='true' />
                  {props.log.ip}
                </span>
              }
              mono
            />
          )}

          {showTiming && props.log.use_time > 0 && (
            <DetailRow
              label={t('Response Time')}
              value={
                <span
                  className={cn(
                    'font-medium',
                    timingTextColorClass(
                      getResponseTimeColor(
                        props.log.use_time,
                        props.log.completion_tokens
                      )
                    )
                  )}
                >
                  {formatUseTime(props.log.use_time)}
                  {props.log.is_stream &&
                    other?.frt != null &&
                    other.frt > 0 && (
                      <span
                        className={cn(
                          'font-normal',
                          timingTextColorClass(
                            getFirstResponseTimeColor(other.frt / 1000)
                          )
                        )}
                      >
                        {' '}
                        (FRT: {formatUseTime(other.frt / 1000)})
                      </span>
                    )}
                </span>
              }
            />
          )}
        </div>

        {/* Request conversion (admin only, not for refund) */}
        {showConversion && (
          <DetailSection label={t('Request Conversion')}>
            <div className='relative min-w-0'>
              <Button
                variant='ghost'
                size='sm'
                className='absolute top-0 right-0 h-5 w-5 p-0'
                onClick={() => copyToClipboard(conversionLabel)}
                title={t('Copy to clipboard')}
                aria-label={t('Copy to clipboard')}
              >
                {copiedText === conversionLabel ? (
                  <Check className='size-3 text-green-600' />
                ) : (
                  <Copy className='size-3' />
                )}
              </Button>
              <div className='min-w-0 space-y-1 pr-6'>
                {other?.request_path && (
                  <DetailRow
                    label={t('Path')}
                    value={other.request_path}
                    mono
                  />
                )}
                <div className='flex min-w-0 items-center gap-1.5 text-xs'>
                  <Route
                    className='text-muted-foreground size-3'
                    aria-hidden='true'
                  />
                  <span className='min-w-0 break-all sm:wrap-break-word'>
                    {conversionLabel}
                  </span>
                </div>
              </div>
            </div>
          </DetailSection>
        )}

        {/* Quota saturation marker (admin only) */}
        {props.isAdmin && adminInfo?.request_policy?.length ? (
          <DetailSection
            label={t('Request policy decisions')}
            icon={<Route className='size-4' />}
          >
            <PolicyDecisionRecord events={adminInfo.request_policy} />
          </DetailSection>
        ) : null}
        {props.isAdmin && other?.admin_info?.quota_saturation && (
          <DetailSection
            icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
            label={t('Quota clamped')}
            variant='danger'
          >
            <p className='mb-1 text-xs wrap-break-word'>
              {t('Quota saturation protection triggered')}
            </p>
            <DetailRow
              label={t('Kind')}
              value={quotaSaturationKindLabel(
                other.admin_info.quota_saturation.kind,
                t
              )}
            />
            <DetailRow
              label={t('Original value')}
              value={String(other.admin_info.quota_saturation.original)}
              mono
            />
            <DetailRow
              label={t('Clamped to')}
              value={String(other.admin_info.quota_saturation.clamped)}
              mono
            />
            <DetailRow
              label={t('Operation')}
              value={other.admin_info.quota_saturation.op}
              mono
            />
          </DetailSection>
        )}

        {/* Reject reason (admin only) */}
        {props.isAdmin && adminInfo?.reject_reason && (
          <DetailSection
            icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
            label={t('Reject Reason')}
            variant='danger'
          >
            <p className='text-xs wrap-break-word'>{adminInfo.reject_reason}</p>
          </DetailSection>
        )}

        {/* Violation fee info */}
        {isViolation && other && (
          <DetailSection
            icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
            label={t('Violation Fee')}
            variant='danger'
          >
            {other.violation_fee_code && (
              <DetailRow
                label={t('Violation Code')}
                value={other.violation_fee_code}
                mono
              />
            )}
            {other.violation_fee_marker && (
              <DetailRow
                label={t('Violation Marker')}
                value={other.violation_fee_marker}
              />
            )}
            <DetailRow
              label={t('Fee Amount')}
              value={formatLogQuota(other.fee_quota ?? props.log.quota)}
              mono
            />
            {isConsume && (
              <OriginalAmountRows log={props.log} facts={other.billing_facts} />
            )}
          </DetailSection>
        )}

        {/* Refund details (type=6) */}
        {isRefund &&
          other &&
          (other.task_id || other.reason || other.billing_facts) && (
            <DetailSection label={t('Refund Details')}>
              {taskCost ? (
                <TaskCostDisplay
                  summary={taskCost}
                  subscription={isSubscription}
                />
              ) : null}
              {other.billing_facts && (
                <>
                  <DetailRow
                    label={t('Billing Mode')}
                    value={t(
                      billingModeLabel(other.billing_facts.billing_mode)
                    )}
                  />
                  {other.billing_facts.billing_mode === 'per_image' && (
                    <DetailRow
                      label={t('Billable image count')}
                      value={
                        other.billing_facts.billable_image_count ??
                        t('Not recorded')
                      }
                    />
                  )}
                  <LogDiscountCell other={other} t={t} />
                  <ContractSettlementRows
                    settlement={other.billing_facts.contract_settlement}
                  />
                </>
              )}
              {other.task_id && (
                <DetailRow label={t('Task ID')} value={other.task_id} mono />
              )}
              {other.reason && (
                <DetailRow label={t('Reason')} value={other.reason} />
              )}
            </DetailSection>
          )}

        {props.isAdmin && adminInfo?.task_plugin ? (
          <DetailSection label={t('Task Plugin')}>
            <DetailRow
              label={t('Plugin key')}
              value={adminInfo.task_plugin.key}
              mono
            />
            <DetailRow label={t('Name')} value={adminInfo.task_plugin.name} />
            {adminInfo.task_plugin.version ? (
              <DetailRow
                label={t('Version')}
                value={adminInfo.task_plugin.version}
                mono
              />
            ) : null}
            {adminInfo.task_plugin.author ? (
              <DetailRow
                label={t('Plugin author')}
                value={
                  <PluginAuthorLink
                    author={adminInfo.task_plugin.author}
                    showUrl
                  />
                }
              />
            ) : null}
          </DetailSection>
        ) : null}

        {props.isAdmin && adminInfo?.request_plugins?.length ? (
          <DetailSection label={t('Request processing steps')}>
            <RequestPluginAdminSteps steps={adminInfo.request_plugins} />
          </DetailSection>
        ) : null}

        {props.isRoot && other?.root_info ? (
          <DetailSection label={t('Root Diagnostics')}>
            {other.root_info.task_plugin ? (
              <>
                <DetailRow
                  label={t('API Version')}
                  value={String(other.root_info.task_plugin.api_version)}
                  mono
                />
                <DetailRow
                  label={t('Plugin Generation')}
                  value={String(other.root_info.task_plugin.generation)}
                  mono
                />
              </>
            ) : null}
            {other.root_info.upstream_task_id ? (
              <DetailRow
                label={t('Upstream Task ID')}
                value={other.root_info.upstream_task_id}
                mono
              />
            ) : null}
            {other.root_info.node_name ? (
              <DetailRow
                label={t('Node Name')}
                value={other.root_info.node_name}
                mono
              />
            ) : null}
          </DetailSection>
        ) : null}

        {/* Top-up audit info (type=1, admin only) */}
        {showTopupAuditSection && (
          <DetailSection
            icon={<ShieldCheck className='size-3.5' aria-hidden='true' />}
            iconTone='success'
            label={t('Top-up Audit Info')}
          >
            {topupAuditFields.map((field) => (
              <DetailRow
                key={field.label}
                label={field.label}
                value={field.value}
                mono
              />
            ))}
            {showLegacyTopupWarning && (
              <div className='flex items-start gap-1.5 text-xs text-amber-600 dark:text-amber-400'>
                <Info className='mt-0.5 size-3.5 shrink-0' aria-hidden='true' />
                <span>
                  {t(
                    'This historical record predates audit-info tracking and cannot be backfilled. The current instance already records server IP, callback IP, payment method, and system version for new top-ups going forward.'
                  )}
                </span>
              </div>
            )}
          </DetailSection>
        )}

        {quotaOperation && (
          <DetailSection label={t('Quota adjustment details')}>
            <AuditDetailFields fields={quotaOperation.fields} />
          </DetailSection>
        )}

        {/* Manage operator (type=3, admin only) */}
        {manageOperator && (
          <DetailRow
            label={
              <span className='flex items-center gap-1.5'>
                <UserCog
                  className='text-muted-foreground size-3.5'
                  aria-hidden='true'
                />
                {t('Operator Admin')}
              </span>
            }
            value={manageOperator}
            mono
          />
        )}

        {/* Operation audit info (type=3, admin only) */}
        {showManageAuditSection && (
          <DetailSection
            icon={<ShieldCheck className='size-3.5' aria-hidden='true' />}
            iconTone='info'
            label={t('Operation Audit Info')}
          >
            {operationText != null && (
              <DetailRow label={t('Operation')} value={operationText} />
            )}
            {authMethodLabel !== '' && (
              <DetailRow
                label={t('Authentication Method')}
                value={authMethodLabel}
              />
            )}
            {changedFieldsText !== '' && (
              <DetailRow
                label={t('Changed Fields')}
                value={changedFieldsText}
              />
            )}
            {auditRoute?.method && auditRoute?.route && (
              <DetailRow
                label={t('Request')}
                value={`${auditRoute.method} ${auditRoute.route}`}
                mono
              />
            )}
            {auditRoute?.status != null && (
              <DetailRow
                label={t('Result')}
                value={
                  auditRoute.success
                    ? `${t('Success')} (${auditRoute.status})`
                    : `${t('Failed')} (${auditRoute.status})`
                }
                mono
              />
            )}
          </DetailSection>
        )}

        {/* Login audit info (type=7) */}
        {isLogin && loginAuditFields.length > 0 && (
          <DetailSection
            icon={<LogIn className='size-3.5' aria-hidden='true' />}
            iconTone='info'
            label={t('Login Info')}
          >
            {operationText != null && (
              <DetailRow label={t('Operation')} value={operationText} />
            )}
            {loginAuditFields.map((field) => (
              <DetailRow
                key={field.label}
                label={field.label}
                value={field.value}
                mono
              />
            ))}
          </DetailSection>
        )}

        {/* Audio/WebSocket token breakdown */}
        {hasAudioTokens && other && (
          <DetailSection
            icon={<Headphones className='size-3.5' aria-hidden='true' />}
            iconTone='chart-4'
            label={t('Audio Tokens')}
          >
            {other.audio_input != null && other.audio_input > 0 && (
              <DetailRow
                label={t('Audio Input')}
                value={formatTokens(other.audio_input)}
                mono
              />
            )}
            {other.audio_output != null && other.audio_output > 0 && (
              <DetailRow
                label={t('Audio Output')}
                value={formatTokens(other.audio_output)}
                mono
              />
            )}
            {other.text_input != null && other.text_input > 0 && (
              <DetailRow
                label={t('Text Input')}
                value={formatTokens(other.text_input)}
                mono
              />
            )}
            {other.text_output != null && other.text_output > 0 && (
              <DetailRow
                label={t('Text Output')}
                value={formatTokens(other.text_output)}
                mono
              />
            )}
          </DetailSection>
        )}

        {/* Reasoning effort */}
        {other?.reasoning_effort && (
          <DetailRow
            label={t('Reasoning Effort')}
            value={
              <StatusBadge
                label={other.reasoning_effort}
                variant={reasoningEffortVariant}
                size='sm'
                copyable={false}
              />
            }
          />
        )}

        {/* System prompt override */}
        {other?.is_system_prompt_overwritten && (
          <DetailRow
            label={t('System Prompt')}
            value={
              <StatusBadge
                label={t('Overwritten')}
                variant='orange'
                size='sm'
                copyable={false}
              />
            }
          />
        )}

        {other?.response_model && (
          <DetailSection label={t('Response Model')}>
            <ResponseModelDetails observation={other.response_model} />
          </DetailSection>
        )}
        {/* Model mapping for logs without response observations */}
        {!other?.response_model &&
          other?.is_model_mapped &&
          other?.upstream_model_name && (
            <DetailSection label={t('Model Mapping')}>
              <DetailRow
                label={t('Request Model')}
                value={props.log.model_name}
                mono
              />
              <DetailRow
                label={t('Actual Model')}
                value={other.upstream_model_name}
                mono
              />
            </DetailSection>
          )}

        {/* Token breakdown (for consume/error types with token data) */}
        {isDisplayableType(props.log.type) &&
          other &&
          other.billing_facts?.billing_mode !== 'per_image' && (
            <TokenBreakdown log={props.log} other={other} />
          )}

        {/* Billing breakdown (consume type) */}
        {isConsume && !isViolation && (
          <BillingBreakdown
            log={props.log}
            other={other ?? {}}
            isAdmin={props.isAdmin}
          />
        )}

        {/* Tiered pricing breakdown (when billing_mode is tiered_expr) */}
        {isTieredBilling && other?.expr_b64 && (
          <DetailSection label={t('Dynamic Pricing')}>
            {other.billing_facts?.billing_mode !== 'per_image' &&
              other.image_count !== undefined && (
                <DetailRow
                  label={t('Billable image count')}
                  value={other.image_count}
                />
              )}
            <DynamicPricingBreakdown
              imageGeneration={
                other.request_path === '/v1/images/generations' ||
                other.request_path === '/v1/images/edits'
              }
              billingDisplay={other.billing_display}
              priceMultiplier={getContractDiscountFact(other)?.ratio ?? 1}
              modelName={props.log.model_name}
              compact
              billingExpr={decodeBillingExprB64(other.expr_b64)}
              matchedTierLabel={other.matched_tier}
              matchedBillingUnit={other.billing_unit}
              matchedFixedPrice={other.fixed_price}
              requestRules={other.request_rules}
              usageSchema={billingUsageSchema}
              usageFacts={other.usage_facts}
            />
          </DetailSection>
        )}

        {/* Admin billing mode indicator for non-consume */}
        {props.isAdmin &&
          !isConsume &&
          props.log.type !== 6 &&
          other?.admin_info && (
            <DetailRow
              label={t('Billing Path')}
              value={
                <span className='flex items-center gap-1'>
                  {isUsageBillingPathLocal(other.admin_info) ? (
                    <Monitor className='size-3 text-blue-500' />
                  ) : (
                    <Cloud className='size-3 text-emerald-500' />
                  )}
                  <span className='text-xs'>
                    {getUsageBillingPathLabel(t, other.admin_info)}
                  </span>
                </span>
              }
            />
          )}

        {/* Stream status details */}
        {other?.stream_status && other.stream_status.status !== 'ok' && (
          <DetailSection label={t('Stream Status')}>
            <DetailRow
              label={t('Status')}
              value={
                <StatusBadge
                  label={other.stream_status.status || t('Error')}
                  variant='red'
                  size='sm'
                  copyable={false}
                />
              }
            />
            {other.stream_status.end_reason && (
              <DetailRow
                label={t('End Reason')}
                value={other.stream_status.end_reason}
              />
            )}
            {(other.stream_status.error_count ?? 0) > 0 && (
              <DetailRow
                label={t('Soft Errors')}
                value={String(other.stream_status.error_count)}
              />
            )}
            {other.stream_status.end_error && (
              <DetailRow
                label={t('End Error')}
                value={other.stream_status.end_error}
              />
            )}
            {Array.isArray(other.stream_status.errors) &&
              other.stream_status.errors.length > 0 && (
                <pre className='bg-background/60 mt-1 max-h-32 overflow-y-auto rounded border p-2 font-mono text-[11px] leading-relaxed wrap-break-word whitespace-pre-wrap'>
                  {other.stream_status.errors.join('\n')}
                </pre>
              )}
          </DetailSection>
        )}

        {/* Subscription billing details */}
        {isSubscription && other && (
          <DetailSection label={t('Subscription Billing')}>
            {other.subscription_plan_id && (
              <DetailRow
                label={t('Plan')}
                value={`#${other.subscription_plan_id} ${other.subscription_plan_title || ''}`.trim()}
              />
            )}
            {other.subscription_id && (
              <DetailRow
                label={t('Instance')}
                value={`#${other.subscription_id}`}
                mono
              />
            )}
            {other.subscription_pre_consumed != null && (
              <DetailRow
                label={t('Pre-consumed')}
                value={formatLogQuota(other.subscription_pre_consumed)}
                mono
              />
            )}
            {other.subscription_post_delta != null &&
              other.subscription_post_delta !== 0 && (
                <DetailRow
                  label={t('Post Delta')}
                  value={formatLogQuota(other.subscription_post_delta)}
                  mono
                />
              )}
            {other.subscription_consumed != null && (
              <DetailRow
                label={t('Final Consumed')}
                value={formatLogQuota(other.subscription_consumed)}
                mono
              />
            )}
            {other.subscription_remain != null && (
              <DetailRow
                label={t('Remaining')}
                value={`${formatLogQuota(other.subscription_remain)}${other.subscription_total != null ? ` / ${formatLogQuota(other.subscription_total)}` : ''}`}
                mono
              />
            )}
          </DetailSection>
        )}

        {other?.request_plugins?.length ? (
          <DetailSection
            icon={<Workflow className='size-3.5' aria-hidden='true' />}
            iconTone='chart-3'
            label={t('Request processing')}
          >
            <RequestPluginRecord
              items={other.request_plugins}
              loadIcons={props.isRoot}
            />
          </DetailSection>
        ) : null}

        {/* Param override */}
        {other?.po && Array.isArray(other.po) && other.po.length > 0 && (
          <DetailSection
            icon={<Settings2 className='size-3.5' aria-hidden='true' />}
            iconTone='chart-3'
            label={`${t('Param Override')} (${other.po.length})`}
          >
            {other.po.filter(Boolean).map((line) => {
              const parsed = parseAuditLine(line)
              if (!parsed) return null
              return (
                <div
                  key={`${parsed.action}-${parsed.content}`}
                  className='bg-background/60 flex min-w-0 flex-col gap-1.5 rounded border p-2 sm:flex-row sm:items-start sm:gap-2'
                >
                  <StatusBadge
                    variant='neutral'
                    label={getParamOverrideActionLabel(parsed.action, t)}
                    className='shrink-0 font-medium'
                    copyable={false}
                  />
                  <span className='min-w-0 font-mono text-[11px] leading-relaxed break-all sm:wrap-break-word'>
                    {parsed.content}
                  </span>
                </div>
              )
            })}
          </DetailSection>
        )}

        {/* Content */}
        {details && (
          <div className='space-y-1.5'>
            <Label className='text-xs font-semibold'>{t('Content')}</Label>
            <div className='bg-muted/30 relative min-w-0 overflow-hidden rounded-md border p-2.5'>
              <Button
                variant='ghost'
                size='sm'
                className='absolute top-1.5 right-1.5 h-5 w-5 p-0'
                onClick={() => copyToClipboard(details)}
                title={t('Copy to clipboard')}
                aria-label={t('Copy to clipboard')}
              >
                {copiedText === details ? (
                  <Check className='size-3 text-green-600' />
                ) : (
                  <Copy className='size-3' />
                )}
              </Button>
              <p className='min-w-0 pr-6 text-xs leading-relaxed break-all whitespace-pre-wrap sm:wrap-break-word'>
                {details}
              </p>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}

function isDisplayableType(type: number): boolean {
  return [0, 2, 5, 6].includes(type)
}
