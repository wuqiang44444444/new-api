import {
  Activity01Icon,
  ArrowLeft01Icon,
  ArrowDown01Icon,
  ArrowRight01Icon,
  Discount01Icon,
  Invoice01Icon,
  LinkSquare02Icon,
  Download01Icon,
  ReceiptDollarIcon,
  Wallet01Icon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  useEffect,
  useEffectEvent,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { ReportCard, ReportMetricCard } from '@/components/report-card'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Field, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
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
import { BillingUnitPriceValues } from '@/features/usage-logs/components/billing-unit-price-values'
import { useResultPage } from '@/hooks/use-result-page'
import { toIntlLocale } from '@/i18n/languages'
import { cn } from '@/lib/utils'

import { getAdminCustomerStatement, getSelfCustomerStatement } from '../api'
import {
  createAdminExport,
  createSelfExport,
  downloadExportFile,
  getCustomerStatementDetailExportDays,
  type CustomerExportSubmitPayload,
} from '../export-api'
import { ExportJobsDrawer } from '../export-jobs-drawer'
import {
  billingModeLabel,
  formatBillingDate,
  formatBillingMonth,
  formatCustomerStatementQuota as formatCurrentBalance,
  formatInteger,
} from '../lib'
import { statementWithRecordedAmounts } from '../recorded-amounts'
import type { BillingDimension, CustomerModelSummary } from '../types'
import { useBillingExportJob } from '../use-billing-export-job'
import {
  getAdminVersionDownload,
  getSelfVersionDownload,
  type BillingStatementVersionInfo,
} from '../version-api'
import { formatVersionQuota } from '../version-money'
import { BillingExportSection } from './billing-export-section'
import { BillingPagination } from './billing-pagination'
import { BillingQualityNotice } from './billing-quality-notice'
import { BillingReportStatus } from './billing-report-status'
import { CustomerBillingTable } from './customer-billing-table'
import { CustomerKeyBillingTotal } from './customer-key-billing-total'
import { CustomerModelBilling } from './customer-model-billing'
import { CustomerModelDiscounts } from './customer-model-discounts'
import { MyBillingHeader } from './my-billing-header'
import { StatementVersionPanel } from './statement-version-panel'
import { VersionLinesDrawer } from './version-lines-drawer'

type CustomerStatementProps = {
  reportVersion?: string
  onViewLatest?: () => void
  isAdmin: boolean
  period: { start_timestamp: number; end_timestamp: number }
  userId?: number
  dimension: BillingDimension
  toolbar?: ReactNode
  heading?: string
  modelKeyId?: number
  onModelKeyChange?: (id?: number) => void
  onBack?: () => void
  onDimensionChange: (dimension: BillingDimension) => void
}

// 版本绑定的汇总响应（方案 13）：data_source=billing_statement_version 时携带。
type VersionBoundEnvelope = {
  billing_paused?: boolean
  billing_version?: BillingStatementVersionInfo
  pending_refund_count?: number
}

const reportChangedKey =
  'This billing report has changed. Refresh the report and try again.'

export function CustomerStatementView(props: CustomerStatementProps) {
  return (
    <CustomerStatementBody
      key={`${props.userId}-${props.period.start_timestamp}-${props.period.end_timestamp}-${props.reportVersion ?? ''}`}
      {...props}
    />
  )
}

function CustomerStatementBody(props: CustomerStatementProps) {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const byApiKey = props.dimension === 'api_key'
  const [adminModelKeyId, setAdminModelKeyId] = useState<number>()
  const exportContentId = useId()
  const modelBillId = useId()
  const keySummaryHeadingId = useId()
  const modelBillHeadingRef = useRef<HTMLHeadingElement>(null)
  const showModelBilling = (keyId?: number) => {
    if (props.isAdmin) setAdminModelKeyId(keyId)
    else props.onModelKeyChange?.(keyId)
    modelBillHeadingRef.current?.focus({ preventScroll: true })
    modelBillHeadingRef.current?.scrollIntoView?.({ block: 'start' })
  }
  const [expanded, setExpanded] = useState<Set<number>>(() => new Set())
  const [expandScrollTarget, setExpandScrollTarget] = useState<number | null>(
    null
  )
  const firstModelRowRef = useRef<HTMLTableRowElement | null>(null)
  // 分组展开后模型行可能落在封顶滚动容器的折叠区内，把首行滚入视野。
  useEffect(() => {
    if (expandScrollTarget == null) return
    firstModelRowRef.current?.scrollIntoView({ block: 'nearest' })
    setExpandScrollTarget(null)
  }, [expandScrollTarget])
  const [exportDrawerOpen, setExportDrawerOpen] = useState(false)
  const [exportType, setExportType] = useState<
    'statement_summary' | 'statement_details' | 'usage_logs'
  >('statement_details')
  const [detailPeriod, setDetailPeriod] = useState<'day' | 'month'>('day')
  const [selectedDate, setSelectedDate] = useState<string>()
  const billingDateId = useId()
  const [previewVersionId, setPreviewVersionId] = useState<string | null>(null)
  const [linesDrawerOpen, setLinesDrawerOpen] = useState(false)
  const [linesFilter, setLinesFilter] = useState<
    | {
        channel_id?: number
        token_id?: number
        model_name?: string
        billing_mode?: string
      }
    | undefined
  >(undefined)
  const selectedUserId = props.userId

  const scopeStart = props.period.start_timestamp
  const scopeEnd = props.period.end_timestamp
  const statementQueryKey = (dimension: BillingDimension) => [
    'billing-customer-reconciliation',
    props.isAdmin,
    selectedUserId,
    dimension,
    props.period.start_timestamp,
    props.period.end_timestamp,
    previewVersionId,
  ]
  const statementQuery = useQuery({
    queryKey: props.reportVersion
      ? [...statementQueryKey(props.dimension), props.reportVersion]
      : statementQueryKey(props.dimension),
    queryFn: async () => {
      if (props.isAdmin && selectedUserId == null) {
        throw new Error(t('Select customer'))
      }
      const statementParams = {
        ...props.period,
        version: previewVersionId ?? undefined,
        include_pending_refunds: true,
        ...(props.reportVersion ? { report_version: props.reportVersion } : {}),
      }
      const response = props.isAdmin
        ? await getAdminCustomerStatement({
            ...statementParams,
            user_id: selectedUserId as number,
            dimension: props.dimension,
          })
        : await getSelfCustomerStatement(statementParams)
      if (!response.success || !response.data) {
        if (!response.success && response.message_key === reportChangedKey) {
          throw new Error(t(reportChangedKey), { cause: reportChangedKey })
        }
        throw new Error(
          response.message || t('Unable to load customer billing.')
        )
      }
      return response.data as typeof response.data & VersionBoundEnvelope
    },
    enabled: !props.isAdmin || selectedUserId != null,
    meta: { errorToast: !props.reportVersion },
    staleTime: 30_000,
    retry: false,
  })

  const report = statementQuery.data?.billing_report
  const billingPaused = statementQuery.data?.billing_paused || report?.paused
  const statement = useMemo(
    () => statementWithRecordedAmounts(statementQuery.data?.result),
    [statementQuery.data?.result]
  )
  const groups = statement?.groups ?? []
  const boundVersion = statementQuery.data?.billing_version ?? null
  const statementVersion = boundVersion?.draft_public_id
  const reportVersion = statementVersion ? undefined : report?.version
  const detailVersion = statementVersion ?? reportVersion ?? ''
  const detailsExport = exportType === 'statement_details'
  const dailyDetails = detailsExport && detailPeriod === 'day'
  const monthlyDetailsUnavailable =
    detailsExport &&
    detailPeriod === 'month' &&
    (!detailVersion || reportVersion === '-')
  const detailDates = useQuery({
    meta: { errorToast: false, redirectOnInternalServerError: false },
    queryKey: [
      'customer-statement-detail-export-days',
      props.isAdmin,
      selectedUserId,
      scopeStart,
      scopeEnd,
      statementVersion,
      reportVersion,
    ],
    enabled:
      exportDrawerOpen &&
      !billingPaused &&
      dailyDetails &&
      !!detailVersion &&
      (!props.isAdmin || selectedUserId != null),
    queryFn: ({ signal }) =>
      getCustomerStatementDetailExportDays(
        {
          start_timestamp: scopeStart,
          end_timestamp: scopeEnd,
          statement_version: statementVersion,
          report_version: reportVersion,
          user_id: props.isAdmin ? selectedUserId : undefined,
        },
        signal
      ),
    retry: false,
  })
  const days = detailDates.data ?? []
  const selectedDay = selectedDate
    ? days.find((day) => day.date === selectedDate)
    : days[0]
  const statementExport = useBillingExportJob(
    (request: CustomerExportSubmitPayload) => {
      if (!props.isAdmin) return createSelfExport(request)
      if (selectedUserId == null) throw new Error(t('Select customer'))
      return createAdminExport(selectedUserId, request)
    }
  )
  const formatCustomerStatementQuota = (value: number | null | undefined) =>
    formatVersionQuota(value, boundVersion)
  const versionBound = boundVersion != null
  const reportSnapshot = Boolean(
    props.reportVersion && !previewVersionId && !versionBound
  )
  const expiredSnapshot =
    props.isAdmin &&
    reportSnapshot &&
    !!props.onViewLatest &&
    statementQuery.error?.cause === reportChangedKey
  const viewLatest = () => {
    for (const dimension of ['api_key', 'channel'] as const) {
      queryClient.removeQueries({
        queryKey: statementQueryKey(dimension),
        exact: true,
        type: 'inactive',
      })
    }
    if (expiredSnapshot) {
      queryClient.removeQueries({
        queryKey: ['billing-customer-statements', scopeStart, scopeEnd],
        type: 'inactive',
      })
    }
    props.onViewLatest?.()
  }
  // A dimension change starts a new query but keeps the same bill under review.
  const [hasDisplayedBill, setHasDisplayedBill] = useState(false)
  useEffect(() => {
    if (props.reportVersion && statement) setHasDisplayedBill(true)
  }, [props.reportVersion, statement])
  const recovering =
    expiredSnapshot && statementQuery.isLoadingError && !hasDisplayedBill
  const recoverSnapshot = useEffectEvent(() => {
    toast.info(t('The billing report has changed. Loading the latest bill.'))
    viewLatest()
  })
  useEffect(() => {
    if (recovering) recoverSnapshot()
  }, [recovering])
  const versionDownload = useMutation({
    mutationFn: async (draftPublicId: string) => {
      const response = props.isAdmin
        ? await getAdminVersionDownload(draftPublicId)
        : await getSelfVersionDownload(draftPublicId)
      if (!response.success || !response.data) {
        throw new Error(response.message || t('Download is not ready.'))
      }
      return response.data
    },
    onSuccess: (data) => downloadExportFile(data.url),
    onError: (error: Error) => toast.error(error.message),
  })

  const downloadBoundVersion =
    versionBound && exportType === 'statement_summary'
  const exportBusy = statementExport.isPending || versionDownload.isPending
  const statementUnavailable = statementQuery.isError || !statement
  const exportContentDisabled =
    statementQuery.isFetching || statementUnavailable || exportBusy
  const submissionPaused =
    billingPaused && !downloadBoundVersion && exportType !== 'usage_logs'
  const exportDisabled =
    submissionPaused ||
    exportContentDisabled ||
    monthlyDetailsUnavailable ||
    (dailyDetails &&
      (!selectedDay || detailDates.isFetching || detailDates.isError))
  const handleStatementExport = () => {
    if (exportDisabled) return
    if (boundVersion && downloadBoundVersion) {
      versionDownload.mutate(boundVersion.draft_public_id)
      return
    }
    statementExport.mutate({
      job_type: exportType,
      start_timestamp:
        dailyDetails && selectedDay ? selectedDay.start_timestamp : scopeStart,
      end_timestamp:
        dailyDetails && selectedDay ? selectedDay.end_timestamp : scopeEnd + 1,
      ...(exportType !== 'usage_logs' && reportVersion
        ? { report_version: reportVersion }
        : {}),
      ...(detailsExport && { confirm_existing: true }),
      ...(detailsExport &&
        statementVersion && { statement_version: statementVersion }),
    })
  }
  const existingExport = statementExport.confirmation
  const exportOptions = [
    { value: 'statement_summary', label: t('Statement summary') },
    { value: 'statement_details', label: t('Statement details') },
    ...(props.isAdmin
      ? [{ value: 'usage_logs', label: t('Usage records') }]
      : []),
  ] as const
  const exportHelp = {
    statement_summary: t('Totals grouped by API Key, model, and billing mode.'),
    statement_details: undefined,
    usage_logs: t('Export usage records for the selected billing month.'),
  }
  const exportContent = (
    <Field>
      <FieldLabel htmlFor={exportContentId}>{t('Export content')}</FieldLabel>
      <Select
        items={exportOptions}
        value={exportType}
        disabled={exportContentDisabled}
        onValueChange={(value) => {
          if (value) setExportType(value)
        }}
      >
        <SelectTrigger
          id={exportContentId}
          className='w-full'
          aria-label={t('Export content')}
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectGroup>
            {exportOptions.map(({ value, label }) => (
              <SelectItem key={value} value={value}>
                {label}
              </SelectItem>
            ))}
          </SelectGroup>
        </SelectContent>
      </Select>
      {exportHelp[exportType] && (
        <p className='text-muted-foreground text-sm' aria-live='polite'>
          {exportHelp[exportType]}
        </p>
      )}
    </Field>
  )
  let exportLabel = downloadBoundVersion ? t('Download CSV') : t('Export CSV')
  if (exportBusy) exportLabel = t('Loading...')
  let exportNotice: string | undefined
  if (statementQuery.isFetching) {
    exportNotice = t('Loading statement...')
  } else if (submissionPaused) {
    exportNotice = t(
      'Billing records are under maintenance. Try again when maintenance ends.'
    )
  } else if (statementUnavailable || monthlyDetailsUnavailable) {
    exportNotice = t('The current statement is unavailable.')
  } else if (!downloadBoundVersion && exportType === 'statement_summary') {
    exportNotice = t(
      'A matching export is reused when its file is still available.'
    )
  }

  let heading = props.heading ?? t('My billing')
  if (props.isAdmin) {
    heading = statement
      ? customerStatementLabel(statement)
      : t('Customer billing')
  }
  const actions = (
    <>
      {props.toolbar}
      {reportSnapshot && props.onViewLatest && !expiredSnapshot && (
        <Button variant='outline' size='sm' onClick={viewLatest}>
          {t('View latest bill')}
        </Button>
      )}
      <Button
        variant={props.isAdmin ? 'outline' : 'default'}
        size={props.isAdmin ? 'sm' : 'default'}
        aria-haspopup='dialog'
        onClick={() => {
          setExportType('statement_details')
          setSelectedDate(undefined)
          statementExport.clearFocus()
          statementExport.dismissConfirmation()
          setExportDrawerOpen(true)
        }}
      >
        <HugeiconsIcon
          icon={Download01Icon}
          strokeWidth={2}
          data-icon='inline-start'
        />
        {t('Export and download')}
      </Button>
    </>
  )
  const statementReady =
    !statementQuery.isError && !statementQuery.isPending && !!statement
  const awaitingReport = !versionBound && report?.published_days === 0
  const balanceCard = statement && (
    <SummaryCard
      icon={Wallet01Icon}
      title={t('Current balance')}
      value={formatCurrentBalance(statement.current_balance)}
      description={
        statement.current_balance === null
          ? t('Customer record unavailable; current balance cannot be read.')
          : undefined
      }
    />
  )
  const reportStatus = (
    <BillingReportStatus report={report} snapshot={reportSnapshot} />
  )
  const pendingRefund = statementQuery.data?.pending_refund_count ? (
    <p className='text-sm font-medium'>
      {t('Pending refund')} · {statementQuery.data.pending_refund_count}
    </p>
  ) : null
  const versionNotice =
    versionBound && boundVersion ? (
      <div role='note' className='text-sm font-medium'>
        {boundVersion.status === 'confirmed'
          ? t(
              'You are viewing confirmed version v{{version}}. Amounts are frozen at confirmation time.',
              { version: boundVersion.version_number ?? '?' }
            )
          : t(
              'You are previewing a pending statement version. It is not published to the customer yet.'
            )}
      </div>
    ) : null
  const qualityNotice =
    !statementQuery.isError && statement ? (
      <BillingQualityNotice inline quality={statement.data_quality} />
    ) : null

  const modelKeyId = props.isAdmin ? adminModelKeyId : props.modelKeyId
  const selectedModelKey = groups.find((group) => group.id === modelKeyId)
  const modelGroups = selectedModelKey ? [selectedModelKey] : groups
  const modelRows = byApiKey
    ? modelGroups.flatMap((group) =>
        group.models.map((model) => ({ group, model }))
      )
    : []
  const groupPaging = useResultPage(groups.length, props.dimension)
  const modelPaging = useResultPage(modelRows.length, selectedModelKey?.id)
  const visibleGroups = groups.slice(
    groupPaging.offset,
    groupPaging.offset + groupPaging.pageSize
  )
  const visibleModelRows = modelRows.slice(
    modelPaging.offset,
    modelPaging.offset + modelPaging.pageSize
  )
  const hasModelRows = Boolean(
    byApiKey && groups.some((group) => group.models.length > 0)
  )
  const showModelPrices = modelGroups.some((group) =>
    group.models.some(
      (model) => model.original_quota != null || model.discount_quota != null
    )
  )
  const modelTotals = selectedModelKey ?? statement
  const modelTotalUsage = selectedModelKey?.usage ?? statement?.summary
  const openVersionLines = (filter: NonNullable<typeof linesFilter>) => {
    setLinesFilter(filter)
    setLinesDrawerOpen(true)
  }

  return (
    <div className='flex h-full min-h-0 flex-col'>
      <div className='@container min-h-0 flex-1 space-y-3 overflow-y-auto px-2 pb-4 sm:px-3'>
        <StatementVersionPanel
          isAdmin={props.isAdmin}
          userId={selectedUserId}
          period={props.period}
          statementDataCutoff={
            report?.published_days
              ? (report.estimated_at ?? report.as_of)
              : undefined
          }
          previewVersionId={previewVersionId}
          onPreviewChange={setPreviewVersionId}
          onChanged={() => void statementQuery.refetch()}
          renderHeader={(versionStatus, versionActions) => (
            <MyBillingHeader
              heading={heading}
              backAction={
                props.onBack && (
                  <Button variant='ghost' size='sm' onClick={props.onBack}>
                    <HugeiconsIcon
                      icon={ArrowLeft01Icon}
                      strokeWidth={2}
                      data-icon='inline-start'
                    />
                    {t('Back to customer statements')}
                  </Button>
                )
              }
              customerDetails={
                props.isAdmin &&
                selectedUserId != null && (
                  <span className='text-muted-foreground text-xs'>
                    #{selectedUserId}
                    {statement?.deleted && ` · ${t('Deleted')}`}
                  </span>
                )
              }
              actions={actions}
              versionActions={versionActions}
              reportStatus={reportStatus}
              versionStatus={versionStatus}
              pendingRefund={pendingRefund}
              versionNotice={versionNotice}
              qualityNotice={qualityNotice}
            />
          )}
        />

        {recovering && <StatementSkeleton />}
        {statementQuery.isError && !recovering && (
          <ErrorState
            title={t('Unable to load customer billing')}
            description={
              statementQuery.error instanceof Error
                ? statementQuery.error.message
                : t('Please try again later.')
            }
            onRetry={
              expiredSnapshot ? undefined : () => statementQuery.refetch()
            }
            action={
              expiredSnapshot && (
                <Button variant='outline' size='sm' onClick={viewLatest}>
                  {t('View latest bill')}
                </Button>
              )
            }
          />
        )}
        {!statementQuery.isError &&
          (statementQuery.isPending || !statement) && <StatementSkeleton />}
        {statementReady && awaitingReport && (
          <div className={summaryGridClassName}>
            {balanceCard}
            <p
              className='text-muted-foreground self-center text-sm'
              role='status'
            >
              {t('Some usage data is still being prepared')}
            </p>
          </div>
        )}
        {statementReady && !awaitingReport && (
          <>
            <div className={summaryGridClassName}>
              {balanceCard}
              <SummaryCard
                icon={Activity01Icon}
                title={t('Requests')}
                value={formatInteger(statement.summary.requests)}
              />
              <SummaryCard
                icon={Invoice01Icon}
                title={t('List price')}
                value={
                  statement.original_quota != null
                    ? formatCustomerStatementQuota(statement.original_quota)
                    : t('Not recorded')
                }
              />
              <SummaryCard
                icon={Discount01Icon}
                title={t('Savings')}
                value={
                  statement.discount_quota != null
                    ? formatCustomerStatementQuota(statement.discount_quota)
                    : t('Not recorded')
                }
              />
              <SummaryCard
                emphasized
                icon={ReceiptDollarIcon}
                title={t('Net settled amount')}
                value={formatCustomerStatementQuota(
                  statement.summary.net_quota
                )}
              />
            </div>
            <p className='text-muted-foreground text-xs'>
              {t('Net amounts include task holds and adjustments.')}
            </p>

            <ReportCard className='gap-0 p-0'>
              <CardHeader className='flex flex-wrap items-center justify-between gap-2 px-3 py-2'>
                <CardTitle id={keySummaryHeadingId} className='text-sm'>
                  {byApiKey ? t('Billing by API Key') : t('Billing by channel')}
                </CardTitle>
                {props.isAdmin && (
                  <Select
                    items={[
                      { value: 'api_key', label: t('API Key') },
                      { value: 'channel', label: t('Channel') },
                    ]}
                    value={props.dimension}
                    onValueChange={(value) => {
                      if (value == null) return
                      setAdminModelKeyId(undefined)
                      setExpanded(new Set())
                      props.onDimensionChange(value as BillingDimension)
                    }}
                  >
                    <SelectTrigger aria-label={t('Aggregation dimension')}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent align='end'>
                      <SelectGroup>
                        <SelectItem value='api_key'>{t('API Key')}</SelectItem>
                        <SelectItem value='channel'>{t('Channel')}</SelectItem>
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                )}
              </CardHeader>
              <CardContent className='flex min-h-0 flex-col px-0'>
                {groups.length === 0 ? (
                  <div className='text-muted-foreground px-4 py-12 text-center'>
                    {t('No settled usage in this billing period.')}
                  </div>
                ) : (
                  <div
                    className={cn(
                      'min-h-0 overflow-auto',
                      props.isAdmin && byApiKey
                        ? 'max-h-[30vh]'
                        : 'max-h-[45vh]'
                    )}
                  >
                    <CustomerBillingTable
                      withContainer={false}
                      aria-labelledby={keySummaryHeadingId}
                    >
                      <TableHeader className='sticky top-0 z-10 bg-(--table-header)'>
                        <TableRow>
                          {!byApiKey && <TableHead className='w-10' />}
                          <TableHead>
                            {props.dimension === 'api_key'
                              ? t('API Key')
                              : t('Channel')}
                          </TableHead>
                          <TableHead className='text-right'>
                            {t('Requests')}
                          </TableHead>
                          <TableHead>{t('Unit price')}</TableHead>
                          <TableHead className='text-right'>
                            {t('List price')}
                          </TableHead>
                          <TableHead className='text-right'>
                            {t('Savings')}
                          </TableHead>
                          <TableHead className='text-right'>
                            {t('Net settled amount')}
                          </TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {visibleGroups.map((group) => {
                          const isExpanded = expanded.has(group.id)
                          const canFilter =
                            hasModelRows && group.models.length > 0
                          const isSelected =
                            canFilter && selectedModelKey?.id === group.id
                          const fallbackName =
                            props.dimension === 'channel'
                              ? t('Channel #{{id}}', { id: group.id })
                              : t('API Key #{{id}}', { id: group.id })
                          const groupName = group.deleted
                            ? fallbackName
                            : group.name
                          const modelRows =
                            !byApiKey && isExpanded
                              ? [
                                  <PagedChannelModels
                                    key={`models-${group.id}`}
                                    label={groupName}
                                    models={group.models}
                                    renderRow={(model, modelIndex) => (
                                      <CustomerModelRow
                                        version={boundVersion}
                                        reportVersion={report?.version}
                                        key={`model-${group.id}-${model.model_name}-${model.billing_mode}`}
                                        model={model}
                                        firstModelRef={
                                          modelIndex === 0 &&
                                          expandScrollTarget === group.id
                                            ? firstModelRowRef
                                            : undefined
                                        }
                                        dimension={props.dimension}
                                        userId={statement.user_id}
                                        versionBound={versionBound}
                                        onViewDetails={openVersionLines}
                                      />
                                    )}
                                  />,
                                ]
                              : []
                          return [
                            <TableRow
                              key={`group-${group.id}`}
                              className={cn(
                                canFilter && 'cursor-pointer',
                                isSelected && 'bg-muted!'
                              )}
                              onClick={
                                canFilter
                                  ? () => showModelBilling(group.id)
                                  : undefined
                              }
                            >
                              {!byApiKey && (
                                <TableCell>
                                  <Button
                                    variant='ghost'
                                    size='icon-sm'
                                    aria-label={
                                      isExpanded
                                        ? t('Collapse models')
                                        : t('Expand models')
                                    }
                                    aria-expanded={isExpanded}
                                    onClick={() => {
                                      if (!isExpanded) {
                                        setExpandScrollTarget(group.id)
                                      }
                                      setExpanded((current) =>
                                        toggleSet(current, group.id)
                                      )
                                    }}
                                  >
                                    <HugeiconsIcon
                                      icon={
                                        isExpanded
                                          ? ArrowDown01Icon
                                          : ArrowRight01Icon
                                      }
                                      strokeWidth={2}
                                    />
                                  </Button>
                                </TableCell>
                              )}
                              <TableCell>
                                {canFilter ? (
                                  <Button
                                    variant='link'
                                    className='h-auto max-w-sm justify-start px-0 text-left wrap-anywhere whitespace-normal'
                                    aria-label={
                                      group.deleted
                                        ? groupName
                                        : `${groupName} #${group.id}`
                                    }
                                    aria-controls={modelBillId}
                                    aria-pressed={isSelected}
                                  >
                                    {groupName}
                                  </Button>
                                ) : (
                                  <div className='font-medium'>{groupName}</div>
                                )}
                                <div
                                  data-table-text='secondary'
                                  className='text-muted-foreground max-w-sm text-xs whitespace-normal'
                                >
                                  {group.deleted
                                    ? t(
                                        'Record unavailable; historical charges are retained.'
                                      )
                                    : `#${group.id}`}
                                </div>
                              </TableCell>
                              <TableCell className='text-right'>
                                {formatInteger(group.usage.requests)}
                              </TableCell>
                              <TableCell>
                                <BillingUnitPriceValues
                                  prices={group.unit_prices}
                                  summary
                                />
                              </TableCell>
                              <TableCell className='text-right'>
                                {statementAmountCell(
                                  group.original_quota,
                                  t,
                                  boundVersion
                                )}
                              </TableCell>
                              <TableCell className='text-right'>
                                {statementAmountCell(
                                  group.discount_quota,
                                  t,
                                  boundVersion
                                )}
                              </TableCell>
                              <TableCell className='bg-muted/20 text-right font-semibold!'>
                                {formatCustomerStatementQuota(
                                  group.usage.net_quota
                                )}
                              </TableCell>
                            </TableRow>,
                            ...modelRows,
                          ]
                        })}
                      </TableBody>
                      {byApiKey && (
                        <CustomerKeyBillingTotal
                          requests={formatInteger(statement.summary.requests)}
                          original={statementAmountCell(
                            statement.original_quota,
                            t,
                            boundVersion
                          )}
                          savings={statementAmountCell(
                            statement.discount_quota,
                            t,
                            boundVersion
                          )}
                          net={formatCustomerStatementQuota(
                            statement.summary.net_quota
                          )}
                        />
                      )}
                    </CustomerBillingTable>
                  </div>
                )}
                {groups.length > 0 && (
                  <div className='px-3 py-2'>
                    <BillingPagination
                      {...groupPaging}
                      label={
                        byApiKey
                          ? t('Billing by API Key')
                          : t('Billing by channel')
                      }
                    />
                  </div>
                )}
              </CardContent>
            </ReportCard>
            {hasModelRows && modelTotalUsage && (
              <CustomerModelBilling
                id={modelBillId}
                headingRef={modelBillHeadingRef}
                filterLabel={
                  selectedModelKey &&
                  `${selectedModelKey.name} #${selectedModelKey.id}`
                }
                onClearFilter={() => showModelBilling()}
                showPriceColumns={showModelPrices}
                original={statementAmountCell(
                  modelTotals?.original_quota,
                  t,
                  boundVersion
                )}
                savings={statementAmountCell(
                  modelTotals?.discount_quota,
                  t,
                  boundVersion
                )}
                net={formatCustomerStatementQuota(modelTotalUsage.net_quota)}
                requests={formatInteger(modelTotalUsage.requests)}
                pagination={
                  <BillingPagination
                    {...modelPaging}
                    label={t('Model billing')}
                  />
                }
              >
                {visibleModelRows.map(({ group, model }) => (
                  <CustomerModelRow
                    key={JSON.stringify([
                      group.id,
                      model.model_name,
                      model.billing_mode,
                    ])}
                    version={boundVersion}
                    reportVersion={report?.version}
                    model={model}
                    apiKey={{ id: group.id, name: group.name }}
                    billingModelKeyId={selectedModelKey?.id}
                    showPriceColumns={showModelPrices}
                    isAdmin={props.isAdmin}
                    dimension='api_key'
                    userId={statement.user_id}
                    versionBound={versionBound}
                    onViewDetails={openVersionLines}
                  />
                ))}
              </CustomerModelBilling>
            )}
          </>
        )}
      </div>
      <ExportJobsDrawer
        open={exportDrawerOpen}
        onOpenChange={(open) => {
          setExportDrawerOpen(open)
          if (!open) {
            statementExport.clearFocus()
            statementExport.dismissConfirmation()
          }
        }}
        billingStatement
        showCustomer={props.isAdmin}
        focusedJobId={statementExport.focusedJobId}
      >
        <BillingExportSection
          title={
            <>
              {t('{{month}} statement', {
                month: formatBillingMonth(
                  props.period.start_timestamp,
                  toIntlLocale(i18n.language)
                ),
              })}
              {exportType !== 'usage_logs' &&
                boundVersion?.version_number != null &&
                ` · v${boundVersion.version_number}`}
            </>
          }
          notice={exportNotice}
          actionLabel={exportLabel}
          disabled={exportDisabled}
          onSubmit={handleStatementExport}
        >
          {props.isAdmin && selectedUserId != null && (
            <p className='text-muted-foreground text-sm'>
              {statement
                ? `${heading} · #${selectedUserId}`
                : t('Customer #{{id}}', { id: selectedUserId })}
            </p>
          )}
          {exportContent}
          {detailsExport && (
            <Tabs
              value={detailPeriod}
              onValueChange={(value) => {
                if (value === 'day' || value === 'month') setDetailPeriod(value)
              }}
            >
              <TabsList className='w-full' aria-label={t('Export period')}>
                <TabsTrigger value='month' disabled={exportContentDisabled}>
                  {t('Entire month')}
                </TabsTrigger>
                <TabsTrigger value='day' disabled={exportContentDisabled}>
                  {t('Single day')}
                </TabsTrigger>
              </TabsList>
              <TabsContent value='month'>
                <BillingReportStatus
                  report={report}
                  snapshot={reportSnapshot}
                />
              </TabsContent>
              <TabsContent value='day'>
                <Field>
                  <FieldLabel htmlFor={billingDateId}>
                    {t('Billing date')}
                  </FieldLabel>
                  <NativeSelect
                    id={billingDateId}
                    className='w-full'
                    value={selectedDay?.date ?? ''}
                    disabled={
                      exportContentDisabled ||
                      days.length === 0 ||
                      detailDates.isFetching ||
                      detailDates.isError
                    }
                    onChange={(event) => setSelectedDate(event.target.value)}
                  >
                    {!selectedDay && (
                      <NativeSelectOption value='' disabled>
                        {detailDates.isFetching
                          ? t('Loading...')
                          : t('Select a billing date')}
                      </NativeSelectOption>
                    )}
                    {days.map((day) => (
                      <NativeSelectOption key={day.date} value={day.date}>
                        {formatBillingDate(
                          day.start_timestamp,
                          toIntlLocale(i18n.language)
                        )}
                        {day.incomplete ? ` · ${t('Partial data')}` : ''}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                  {detailDates.isError && (
                    <div
                      className='flex flex-wrap items-center gap-2 text-sm'
                      role='alert'
                    >
                      {t('Unable to load billing dates.')}
                      <Button
                        variant='outline'
                        size='xs'
                        onClick={() => void detailDates.refetch()}
                      >
                        {t('Retry')}
                      </Button>
                    </div>
                  )}
                  {!detailDates.isError &&
                    !detailDates.isFetching &&
                    !selectedDay &&
                    !statementUnavailable &&
                    !statementQuery.isFetching && (
                      <p
                        className='text-muted-foreground text-sm'
                        role='status'
                      >
                        {days.length
                          ? t('The selected billing date is unavailable.')
                          : t('No records to export.')}
                      </p>
                    )}
                </Field>
              </TabsContent>
            </Tabs>
          )}
        </BillingExportSection>
        <AlertDialog
          open={exportDrawerOpen && !!existingExport}
          onOpenChange={(open) => {
            if (!open && !statementExport.downloadingExisting) {
              statementExport.dismissConfirmation()
            }
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>
                {t('An export is already available')}
              </AlertDialogTitle>
              <AlertDialogDescription>
                {t('Download the existing export or generate a new one.')}
                {existingExport?.job.artifact && (
                  <span className='mt-1 block'>
                    {t('{{rows}} exported rows · {{parts}} CSV files', {
                      rows: formatInteger(
                        existingExport.job.artifact.line_count
                      ),
                      parts: formatInteger(
                        existingExport.job.artifact.files.length
                      ),
                    })}
                  </span>
                )}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter className='sm:flex-wrap'>
              <AlertDialogCancel disabled={statementExport.downloadingExisting}>
                {t('Cancel')}
              </AlertDialogCancel>
              <Button
                variant='outline'
                disabled={
                  !existingExport || statementExport.downloadingExisting
                }
                onClick={() => {
                  if (!existingExport) return
                  statementExport.dismissConfirmation()
                  statementExport.mutate({
                    ...existingExport.input,
                    confirm_existing: undefined,
                    force_new: true,
                  })
                }}
              >
                {t('Generate new export')}
              </Button>
              <Button
                disabled={
                  !existingExport || statementExport.downloadingExisting
                }
                onClick={() => {
                  if (existingExport) {
                    statementExport.downloadExisting(existingExport.job)
                  }
                }}
              >
                {t('Download existing export')}
              </Button>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </ExportJobsDrawer>
      <VersionLinesDrawer
        key={JSON.stringify([boundVersion?.draft_public_id, linesFilter])}
        open={linesDrawerOpen}
        onOpenChange={(open) => {
          if (!open) {
            setLinesFilter(undefined)
          }
          setLinesDrawerOpen(open)
        }}
        version={boundVersion}
        isAdmin={props.isAdmin}
        initialFilter={linesFilter}
      />
    </div>
  )
}

function PagedChannelModels(props: {
  label: string
  models: CustomerModelSummary[]
  renderRow: (model: CustomerModelSummary, index: number) => ReactNode
}) {
  const { t } = useTranslation()
  const paging = useResultPage(props.models.length)
  return (
    <>
      {props.models
        .slice(paging.offset, paging.offset + paging.pageSize)
        .map(props.renderRow)}
      {paging.total > 0 && (
        <TableRow>
          <TableCell colSpan={7}>
            <BillingPagination
              {...paging}
              label={`${t('Model billing')} · ${props.label}`}
            />
          </TableCell>
        </TableRow>
      )}
    </>
  )
}

function CustomerModelRow(props: {
  version?: BillingStatementVersionInfo | null
  reportVersion?: string
  model: CustomerModelSummary
  firstModelRef?: React.Ref<HTMLTableRowElement>
  apiKey?: { id: number; name: string }
  billingModelKeyId?: number
  showPriceColumns?: boolean
  isAdmin?: boolean
  dimension: BillingDimension
  userId: number
  versionBound?: boolean
  onViewDetails?: (filter: {
    channel_id?: number
    token_id?: number
    model_name?: string
    billing_mode?: string
  }) => void
}) {
  const formatCustomerStatementQuota = (value: number | null | undefined) =>
    formatVersionQuota(value, props.version)
  const { t } = useTranslation()
  const filter = props.model.detail_filter
  const tokenId = props.apiKey?.id ?? filter.token_id
  const params = new URLSearchParams({
    billing: 'true',
    billingUserId: String(props.userId),
    billingMode: props.model.billing_mode,
    model: props.model.model_name,
    startTime: String(filter.start_timestamp * 1000),
    endTime: String(filter.end_timestamp * 1000),
  })
  if (props.apiKey && !props.isAdmin) {
    params.set('billingView', 'events')
    if (props.billingModelKeyId != null) {
      params.set('billingModelKeyId', String(props.billingModelKeyId))
    }
  }
  if (props.dimension === 'channel') {
    params.set('channel', String(filter.channel_id ?? ''))
  }
  if (props.dimension === 'api_key' && tokenId != null) {
    params.set('tokenId', String(tokenId))
  }
  if (props.reportVersion) {
    params.set('billingReportVersion', props.reportVersion)
  }
  const detailHref = `/usage-logs/common?${params.toString()}`
  const usage = props.model.usage
  const versionDetailFilter = {
    ...(props.dimension === 'channel' ? { channel_id: filter.channel_id } : {}),
    ...(props.dimension === 'api_key' && tokenId != null
      ? { token_id: tokenId }
      : {}),
    model_name: props.model.model_name,
    billing_mode: props.model.billing_mode,
  }
  const detailsAction =
    props.versionBound && props.onViewDetails ? (
      <Button
        variant={props.apiKey ? 'ghost' : 'link'}
        className={props.apiKey ? 'text-primary' : undefined}
        size={props.apiKey ? 'sm' : 'xs'}
        onClick={() => props.onViewDetails?.(versionDetailFilter)}
      >
        {t('View details')}
        <HugeiconsIcon
          icon={LinkSquare02Icon}
          strokeWidth={2}
          data-icon='inline-end'
        />
      </Button>
    ) : (
      <Button
        variant={props.apiKey ? 'ghost' : 'link'}
        className={props.apiKey ? 'text-primary' : undefined}
        size={props.apiKey ? 'sm' : 'xs'}
        nativeButton={false}
        render={<a href={detailHref} />}
      >
        {t('View details')}
        <HugeiconsIcon
          icon={LinkSquare02Icon}
          strokeWidth={2}
          data-icon='inline-end'
        />
      </Button>
    )

  return (
    <TableRow
      ref={props.firstModelRef}
      className={props.apiKey ? undefined : 'bg-muted/20'}
    >
      {!props.apiKey && <TableCell />}
      <TableCell>
        <div className={props.apiKey ? undefined : 'pl-4'}>
          <div
            className={cn(
              'flex items-center gap-2',
              props.apiKey && 'flex-wrap'
            )}
          >
            <span
              className={
                props.apiKey
                  ? 'max-w-64 font-medium wrap-anywhere whitespace-normal'
                  : undefined
              }
            >
              {props.model.model_name || t('Unknown model')}
            </span>
            <Badge variant='secondary'>
              {t(billingModeLabel(props.model.billing_mode))}
            </Badge>
          </div>
          {props.model.billing_mode === 'per_image' && (
            <div className='text-muted-foreground mt-1 text-xs'>
              {t('Billable image count')} ·{' '}
              {usage.billable_images == null
                ? t('Not recorded')
                : formatInteger(usage.billable_images)}
            </div>
          )}
          {(!props.apiKey || props.isAdmin) &&
            (props.model.billing_mode === 'token' ||
              props.model.billing_mode === 'per_call') && (
              <div
                data-table-text='secondary'
                className='text-muted-foreground mt-1 text-xs'
              >
                {props.model.billing_mode === 'token'
                  ? t(
                      'Input {{input}} · Cache read {{cacheRead}} · Cache write {{cacheWrite}} · Output {{output}}',
                      {
                        input: props.model.data_quality
                          ?.input_tokens_unavailable_requests
                          ? t('Unknown')
                          : formatInteger(usage.input_tokens),
                        cacheRead: formatInteger(usage.cache_read_tokens),
                        cacheWrite: formatInteger(usage.cache_write_tokens),
                        output: formatInteger(usage.output_tokens),
                      }
                    )
                  : t('Billable {{billable}} · Refunded {{refunded}}', {
                      billable: formatInteger(usage.billable_calls),
                      refunded: formatInteger(usage.refunded_calls),
                    })}
              </div>
            )}
        </div>
      </TableCell>
      {props.apiKey && (
        <TableCell>
          <div className='max-w-56 wrap-anywhere whitespace-normal'>
            {props.apiKey.name}
          </div>
          <div className='text-muted-foreground text-xs'>
            #{props.apiKey.id}
          </div>
        </TableCell>
      )}
      <TableCell className='text-right'>
        {formatInteger(usage.requests)}
      </TableCell>
      <TableCell>
        <BillingUnitPriceValues prices={props.model.unit_prices} summary />
      </TableCell>
      {props.apiKey && <CustomerModelDiscounts model={props.model} />}
      {props.showPriceColumns !== false && (
        <>
          <TableCell className='text-right'>
            {statementAmountCell(props.model.original_quota, t, props.version)}
          </TableCell>
          <TableCell className='text-right'>
            {statementAmountCell(props.model.discount_quota, t, props.version)}
          </TableCell>
        </>
      )}
      <TableCell
        className={cn(
          'text-right',
          props.apiKey && 'bg-muted/20 font-semibold!'
        )}
      >
        <div className='font-medium'>
          {formatCustomerStatementQuota(usage.net_quota)}
        </div>
        {!props.apiKey && detailsAction}
      </TableCell>
      {props.apiKey && (
        <TableCell data-column='actions' className='w-px text-right'>
          {detailsAction}
        </TableCell>
      )}
    </TableRow>
  )
}

const summaryGridClassName =
  'grid gap-2 @min-[22rem]:grid-cols-2 @min-[58rem]:grid-cols-5'
const summaryLastCardClassName =
  '@min-[22rem]:col-span-2 @min-[58rem]:col-span-1'

function SummaryCard(props: {
  icon: typeof Wallet01Icon
  title: string
  value: string
  description?: string
  emphasized?: boolean
}) {
  return (
    <ReportMetricCard
      className={props.emphasized ? summaryLastCardClassName : undefined}
      emphasized={props.emphasized}
      icon={<HugeiconsIcon icon={props.icon} size={14} strokeWidth={1.75} />}
      label={props.title}
      value={props.value}
      caption={props.description}
    />
  )
}

function StatementSkeleton() {
  return (
    <div className='space-y-3'>
      <div className={summaryGridClassName}>
        {[0, 1, 2, 3].map((item) => (
          <Skeleton key={item} className='h-9 rounded-lg' />
        ))}
        <Skeleton className={cn('h-9 rounded-lg', summaryLastCardClassName)} />
      </div>
      <Skeleton className='h-40 rounded-lg' />
    </div>
  )
}

function statementAmountCell(
  value: number | undefined,
  translate: (key: string) => string,
  version?: BillingStatementVersionInfo | null
) {
  return value == null
    ? translate('Not recorded')
    : formatVersionQuota(value, version)
}

function customerStatementLabel(statement: {
  username: string
  display_name: string
}) {
  const displayName = statement.display_name?.trim()
  return displayName
    ? `${displayName} (${statement.username})`
    : statement.username
}

function toggleSet(current: Set<number>, value: number) {
  const next = new Set(current)
  if (next.has(value)) next.delete(value)
  else next.add(value)
  return next
}
