import {
  useQueries,
  useQuery,
  useMutation,
  useQueryClient,
  type UseQueryResult,
} from '@tanstack/react-query'
import { useState, useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { BillingPagination } from '../billing-reconciliation/components/billing-pagination'
import {
  CoverageNote,
  ReportState,
  SummaryValue,
} from '../billing-reconciliation/components/report-controls'
import {
  ReportGrid,
  type ReportColumn,
} from '../billing-reconciliation/components/report-grid'
import {
  OverviewMetrics,
  OverviewPanel,
} from '../billing-reconciliation/components/report-overview'
import { UpstreamDiscountDialog } from '../billing-reconciliation/components/upstream-discount-dialog'
import type { ReportPage } from '../billing-reconciliation/consumption'
import type { PanelProps } from '../billing-reconciliation/consumption-page'
import { meterLabels, arrow } from '../billing-reconciliation/measures'
import { reportPeriod } from '../billing-reconciliation/report-scope'
import { formatShanghaiTimestamp } from '../billing-reconciliation/upstream-reconciliation-utils'
import { useReport } from '../billing-reconciliation/use-report'
import { getBalance, getBalanceConnections, type BalanceResult } from './api'
import { channelSummaries, domains, type Domain } from './domain'
import { useBalancePermission, useHostNames } from './hooks'
import {
  BalanceKeyTable,
  type BalanceQueryState,
  type BalanceRow,
} from './key-table'
import { UpstreamBreakdown } from './upstream-breakdown'

export function UpstreamReport(props: PanelProps & { date: string }) {
  const { t } = useTranslation()
  const user = useAuthStore((s) => s.auth.user)
  const result = useReport(
    props.actor,
    'upstream',
    { ...props.scope, group: 'channel', page: 1, page_size: 1000 },
    channelSummaries
  )
  const [discount, setDiscount] = useState(false)
  const names = useHostNames(props.actor)
  const operate = useBalancePermission()
  return (
    <>
      <ReportState result={result} />
      <UpstreamBalances
        panel={props}
        data={result.data}
        names={names.data}
        permitted={operate}
        canName={
          hasPermission(user, 'channel', 'write') &&
          !names.isError &&
          !!names.data
        }
      />
      <div>
        <Button variant='ghost' size='sm' onClick={() => setDiscount(true)}>
          {t('Set discount')}
        </Button>
      </div>
      {discount && (
        <UpstreamDiscountDialog
          channelId={0}
          month={props.date.slice(0, 7)}
          periodStart={reportPeriod('month', props.date).start}
          onClose={() => setDiscount(false)}
          onSaved={async () => {}}
        />
      )}
    </>
  )
}

function BalanceStatus({ link }: { link: BalanceRow }) {
  const { t } = useTranslation()
  const result = link.query?.data
  if (link.query?.fetching) return t('Querying balance...')
  if (link.query?.error || result?.status === 'error') {
    return t('Balance query failed')
  }
  if (result?.status === 'unlimited') return t('Unlimited key quota')
  if (link.reason === 'missing_key') return t('No channel key is configured')
  if (link.reason === 'invalid_connection') {
    return t('Invalid connection settings')
  }
  if (!link.queryable || result?.status === 'unsupported') {
    return t('Balance queries unsupported')
  }
  if (!result) return t('Balance not queried')
  return t('Balance not returned')
}

function combineBalances(
  queries: UseQueryResult<BalanceResult>[]
): BalanceQueryState[] {
  return queries.map((query) => ({
    data: query.data,
    fetching: query.isFetching,
    error: query.isError,
  }))
}

export function UpstreamBalances(props: {
  panel?: PanelProps
  data?: ReportPage
  names?: Record<string, string>
  permitted?: boolean
  canName?: boolean
}) {
  const { panel, data, permitted = true } = props
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.language)
  const [filter, setFilter] = useState('')
  const [expanded, setExpanded] = useState<string[]>([])
  const [rename, setRename] = useState<Domain>()
  const [name, setName] = useState('')
  const [columns, setVisible] = useState<string[]>()
  const [sort, setSort] = useState({ key: 'calls', desc: true })
  const client = useQueryClient()
  const save = useMutation({
    mutationFn: async (value: string) => {
      const result = await api.put('/api/billing/admin/host-names', {
        host: rename?.host,
        name: value.trim(),
      })
      if (!result.data.success) throw new Error()
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['billing-hosts'] })
      setRename(undefined)
    },
    onError: () => toast.error(t('Unable to save name')),
  })
  const inventory = useQuery({
    queryKey: ['upstream-balance-connections', panel?.actor],
    enabled: permitted,
    gcTime: 0,
    queryFn: ({ signal }) => getBalanceConnections(signal),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnMount: 'always',
  })
  const connections =
    permitted && !inventory.isError ? inventory.data : undefined
  const [paging, setPaging] = useState({ number: 1, size: 25 })
  const scope = panel?.scope
  const overview = panel?.overview
  const design = overview && !scope?.pending_only
  const grouped = useMemo(() => {
    try {
      return domains(
        data?.rows ?? [],
        connections ?? [],
        props.names ?? {},
        scope
      )
    } catch (error) {
      if (error instanceof RangeError) return undefined
      throw error
    }
  }, [data, connections, props.names, scope])
  const groups = grouped ?? []
  const q = filter.trim().toLowerCase()
  const list = groups.filter(
    (g) =>
      !q ||
      panel?.scope.host ||
      [
        g.key,
        g.name,
        ...g.sources.map((r) => r.upstream?.address ?? ''),
        ...g.links.map((l) => l.url_key),
        ...g.links.flatMap((l) => [
          l.key_label,
          ...l.channels.map((c) => c.name),
        ]),
      ].some((s) => s.toLowerCase().includes(q))
  )
  const labels = meterLabels(t)
  const choices = Object.keys(labels).filter(
    (k) => k !== 'calls' && groups.some((g) => g.metrics[k] != null)
  )
  const durations = choices.filter((key) => key.startsWith('write_'))
  const standard = choices.filter((key) => !durations.includes(key))
  const preferred = [
    'input',
    'output',
    'image_output',
    'task_tokens',
    'audio_input',
    'audio_output',
    'seconds_micros',
  ]
  const defaults = overview
    ? ['input', 'output']
    : [...new Set([...preferred, ...standard])]
  const visible =
    columns ?? defaults.filter((k) => standard.includes(k)).slice(0, 4)
  const keys = ['calls', ...visible.filter((k) => choices.includes(k))]
  const columnOption = (k: string) => (
    <label className='flex gap-2 py-2' key={k}>
      <Checkbox
        checked={visible.includes(k)}
        onCheckedChange={(v) =>
          setVisible(v ? [...visible, k] : visible.filter((c) => c !== k))
        }
      />
      {labels[k]}
    </label>
  )
  const order = keys.includes(sort.key) ? sort.key : 'calls'
  list.sort((a, b) => {
    const x = a.metrics[order],
      y = b.metrics[order]
    if (x == null || y == null) return Number(x == null) - Number(y == null)
    return sort.desc ? y - x : x - y
  })
  const page = Math.min(
    paging.number,
    Math.max(1, Math.ceil(list.length / paging.size))
  )
  const pageGroups = list.slice((page - 1) * paging.size, page * paging.size)
  const visibleConnections = pageGroups.flatMap((g) =>
    panel && (!data || (g.links.length > 1 && !expanded.includes(g.key)))
      ? []
      : g.links
  )
  const balanceQueries = useQueries({
    queries: visibleConnections.map((connection) => ({
      queryKey: [
        'upstream-balance',
        connection.id,
        panel?.actor,
        inventory.dataUpdatedAt,
      ],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        getBalance(connection, signal),
      enabled:
        connection.queryable && !inventory.isFetching && !inventory.isError,
      staleTime: Infinity,
      gcTime: 60_000,
      retry: false,
      refetchOnWindowFocus: false,
      refetchOnMount: false,
    })),
    combine: combineBalances,
  })
  const busy =
    inventory.isFetching || balanceQueries.some((query) => query.fetching)

  if (!grouped) {
    return (
      <ErrorState
        title={t('This bill exceeds the precise amount display range.')}
        description={t('Try a shorter time range.')}
      />
    )
  }

  const states = new Map(
    visibleConnections.map((c, i) => [c.id, balanceQueries[i]])
  )
  const displayed = pageGroups.map((g) => ({
    ...g,
    links: g.links.map((l) => ({ ...l, query: states.get(l.id) })),
  }))
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 6 })
  const reported = list.reduce(
    (sum, g) =>
      g.sources.reduce(
        (count, row) => count + (row.upstream?.usage.rows ?? 0),
        sum
      ),
    0
  )
  const reportedMetric = {
    label: t('Reported records'),
    value:
      Number.isSafeInteger(reported) &&
      (reported > 0 ||
        (!!data?.calendar.length &&
          data.calendar.every(
            (d) => d.status === 'published' && d.source_complete
          )))
        ? formatNumber(reported, locale)
        : '—',
  }
  const activeHosts = groups.filter((g) => g.host && g.sources.length > 0)
  const ipCount = activeHosts.filter(
    (g) => g.host.includes(':') || /^\d+\.\d+\.\d+\.\d+$/.test(g.host)
  ).length
  const noHost = groups.reduce(
    (sum, g) => (g.host ? sum : sum + (g.metrics.calls ?? 0)),
    0
  )
  const pending = list.reduce((a, g) => a + g.pending, 0)
  const refreshLabel =
    panel || list.length > paging.size || q
      ? t('Refresh visible balances')
      : t('Refresh all balances')
  const cols: ReportColumn<Domain>[] = [
    {
      id: 'host',
      header: design ? t('Upstream name / domain') : t('Upstream'),
      cell: (g) => (
        <div>
          <strong>
            {g.name ||
              (g.key.startsWith('channel:')
                ? `${t('Channel')} #${g.key.slice(8)}`
                : g.key)}
          </strong>
          {g.name && (
            <div className='text-muted-foreground text-xs'>{g.key}</div>
          )}
          {!!g.pending &&
            panel &&
            (overview
              ? panel.scope.pending_only
              : !panel.scope.pending_only) && (
              <Button
                size='sm'
                variant='link'
                disabled={!g.host}
                onClick={() =>
                  panel.change({
                    ...panel.scope,
                    host: g.host,
                    pending_only: true,
                  })
                }
              >
                {t('Upstream receipts not returned: {{count}}', {
                  count: formatNumber(g.pending, locale),
                })}
              </Button>
            )}
        </div>
      ),
    },
  ]
  const formatMetric = (g: Domain, k: string) =>
    number.format(g.metrics[k] / (k === 'seconds_micros' ? 1e6 : 1))
  if (data && design && panel) {
    for (const k of ['calls', 'input', 'output']) {
      cols.push({
        id: k,
        header: k === 'calls' ? t('Reported calls') : labels[k],
        cell: (g) => (g.metrics[k] == null ? '—' : formatMetric(g, k)),
      })
    }
    for (const k of durations.filter((key) => visible.includes(key))) {
      cols.push({
        id: k,
        header: labels[k],
        cell: (g) => (g.metrics[k] == null ? '—' : formatMetric(g, k)),
      })
    }
    const others = standard.filter((k) => k !== 'input' && k !== 'output')
    cols.push({
      id: 'other',
      header: t('Other reported usage'),
      cell: (g) => {
        const lines = others.filter((k) => g.metrics[k] != null)
        if (!lines.length) return '—'
        return lines.map((k) => (
          <div key={k}>
            {formatMetric(g, k)} {labels[k]}
          </div>
        ))
      },
    })
    if (pending > 0) {
      cols.push({
        id: 'pending',
        header: t('Upstream receipts not returned'),
        cell: (g) => {
          const count = formatNumber(g.pending, locale)
          if (!g.pending) return '—'
          if (!g.host) return count
          return (
            <Button
              size='sm'
              variant='link'
              aria-label={t('Upstream receipts not returned: {{count}}', {
                count,
              })}
              onClick={() =>
                panel.change({
                  ...panel.scope,
                  host: g.host,
                  pending_only: true,
                })
              }
            >
              {count}
            </Button>
          )
        },
      })
    }
  }
  if (data && !design && !panel?.scope.pending_only) {
    for (const k of keys) {
      cols.push({
        id: k,
        header: (
          <Button
            variant='ghost'
            size='sm'
            onClick={() => {
              setPaging({ ...paging, number: 1 })
              setSort({ key: k, desc: k !== order || !sort.desc })
            }}
          >
            {labels[k]} {arrow(k === order, sort.desc)}
          </Button>
        ),
        cell: (g) =>
          g.metrics[k] == null
            ? '—'
            : number.format(g.metrics[k] / (k === 'seconds_micros' ? 1e6 : 1)),
      })
    }
  }
  if (!overview && panel?.scope.pending_only) {
    cols.push({
      id: 'pending',
      header: t('Upstream receipts not returned'),
      cell: (g) => g.pending,
    })
  }
  if (permitted) {
    cols.push({
      id: 'balance',
      header: t('Current balance'),
      cell: (g) => {
        const one = g.links.length === 1 ? g.links[0] : undefined
        if (!g.links.length) {
          if (inventory.isPending) return t('Loading...')
          if (inventory.isError) return t('Unable to load upstream connections')
          return t('No linked key')
        }
        const balance = one?.query?.data
        const hasAmount =
          balance?.status === 'ok' &&
          !!balance.amounts?.length &&
          !one?.query?.error &&
          !one?.query?.fetching
        const checkedAt = hasAmount
          ? formatShanghaiTimestamp(balance.checked_at)
          : ''
        const count = t('{{count}} keys', { count: g.links.length })
        let label = one ? count : `${t('View by key')} · ${count}`
        if (design) {
          label = t('View {{count}} connections', { count: g.links.length })
        }
        return (
          <div>
            {one && !hasAmount && (
              <span className='text-muted-foreground text-xs'>
                <BalanceStatus link={one} />
              </span>
            )}
            {hasAmount && (
              <>
                {balance.amounts?.map((a) => (
                  <div
                    key={`${a.unit}:${a.category}`}
                    className={design ? 'font-semibold' : undefined}
                  >
                    {a.amount}{' '}
                    {a.unit === 'credits'
                      ? t('Credits')
                      : a.unit || t('Unit unconfirmed')}
                    {a.category ? ` · ${a.category}` : ''}
                  </div>
                ))}
                {balance.scope === 'unconfirmed' &&
                  !expanded.includes(g.key) && (
                    <small className='block'>
                      {t('Account or key scope unconfirmed')}
                    </small>
                  )}
                <time
                  className='text-muted-foreground text-xs tabular-nums'
                  dateTime={new Date(balance.checked_at * 1000).toISOString()}
                  title={checkedAt}
                  aria-label={checkedAt}
                >
                  {checkedAt.slice(5, 16)}
                </time>
              </>
            )}
            {(!design || !one) && (
              <Button
                variant='link'
                size='sm'
                aria-label={`${g.name || g.key} ${label}`}
                aria-expanded={expanded.includes(g.key)}
                onClick={() =>
                  setExpanded(
                    expanded.includes(g.key)
                      ? expanded.filter((k) => k !== g.key)
                      : [...expanded, g.key]
                  )
                }
              >
                {label}
              </Button>
            )}
          </div>
        )
      },
    })
  }
  if (panel) {
    cols.push({
      id: 'action',
      header: t('Actions'),
      cell: (g) => (
        <div className='flex flex-wrap justify-end'>
          {g.host && !panel.scope.host && g.sources.length > 0 && (
            <Button
              size='sm'
              variant='link'
              onClick={() => {
                setFilter('')
                setPaging({ ...paging, number: 1 })
                panel.change({ ...panel.scope, host: g.host })
              }}
            >
              {t('View usage')}
            </Button>
          )}
          {!g.host &&
            g.sources.map((r) =>
              r.upstream?.address_id && r.upstream.channel_id ? (
                <Button
                  key={`${r.upstream.channel_id}/${r.upstream.address_id}`}
                  size='sm'
                  variant='link'
                  onClick={() =>
                    panel.details({
                      ...panel.scope,
                      address_id: r.upstream?.address_id,
                      channel_id: r.upstream?.channel_id,
                    })
                  }
                >
                  {t('Channel')} #{r.upstream.channel_id}
                </Button>
              ) : null
            )}
          {props.canName && g.host && (
            <Button
              size='sm'
              variant={design ? 'link' : 'ghost'}
              onClick={() => {
                setRename(g)
                setName(g.name)
              }}
            >
              {design && !g.name ? t('Set name') : t('Rename')}
            </Button>
          )}
        </div>
      ),
    })
  }
  const columnPicker = (!overview || !scope?.pending_only) &&
    (design ? durations.length > 0 : choices.length > 0) && (
      <Dialog
        title={t('Visible columns')}
        trigger={<Button variant='outline'>{t('Visible columns')}</Button>}
      >
        {!design && standard.map(columnOption)}
        {!!durations.length && (
          <fieldset className='border-t pt-2'>
            <legend className='pe-2 text-sm font-medium'>
              {t('Cache writes by duration')}
            </legend>
            <p className='text-muted-foreground text-xs'>
              {t('Cache writes by duration may be included in total writes.')}
            </p>
            {durations.map(columnOption)}
          </fieldset>
        )}
      </Dialog>
    )
  const controls = (
    <div className='flex flex-wrap items-center gap-2'>
      {!panel?.scope.host && (
        <Input
          className={overview ? 'sm:w-72' : 'max-w-xs'}
          value={filter}
          onChange={(e) => {
            setPaging({ ...paging, number: 1 })
            setFilter(e.target.value)
          }}
          aria-label={t('Search upstream connections')}
          placeholder={t('Search by upstream name, URL, channel or key...')}
        />
      )}
      {permitted && (
        <Button
          variant='outline'
          disabled={busy}
          onClick={() => void inventory.refetch()}
        >
          {busy ? t('Querying balance...') : refreshLabel}
        </Button>
      )}
      {!overview && !!pending && panel && !panel.scope.pending_only && (
        <Button
          variant='secondary'
          onClick={() => panel.change({ ...panel.scope, pending_only: true })}
        >
          {t('Upstream receipts not returned: {{count}}', {
            count: formatNumber(pending, locale),
          })}
        </Button>
      )}
      {columnPicker}
    </div>
  )
  const table = (
    <>
      {permitted && inventory.isError && (
        <ErrorState
          title={t('Unable to load upstream connections')}
          description={t(
            'Channel read and operate permissions are required. Check your connection and try again.'
          )}
          onRetry={() => inventory.refetch()}
        />
      )}
      {permitted && inventory.isPending && <LoadingState />}
      {list.length ? (
        <>
          <ReportGrid overview={overview} rows={displayed} columns={cols} />
          {list.length > 10 && (
            <BillingPagination
              label={t('Upstream billing')}
              page={page}
              pageSize={paging.size}
              pageSizes={[10, 25, 50]}
              total={list.length}
              onChange={(number, size) => setPaging({ number, size })}
            />
          )}
        </>
      ) : (
        (!panel || !!data) &&
        !busy &&
        !inventory.isError && (
          <EmptyState
            title={
              filter
                ? t('No matching upstream connections')
                : t('No upstream connections')
            }
            description={t(
              'Try a different upstream name, URL, channel or key.'
            )}
          />
        )
      )}
    </>
  )
  return (
    <>
      {overview && panel ? (
        <>
          {data && (
            <CoverageNote
              overview
              rebuildActor={panel.rebuildActor}
              data={data}
              view='upstream'
            />
          )}
          {data && !!noHost && !panel.scope.pending_only && (
            <p className='text-muted-foreground text-xs'>
              {t(
                '{{calls}} calls could not be grouped and are shown by channel.',
                { calls: formatNumber(noHost, locale) }
              )}
            </p>
          )}
          <OverviewPanel
            title={t('Upstream summary')}
            metrics={
              design &&
              !!data?.published && <OverviewMetrics items={[reportedMetric]} />
            }
            controls={
              design ? (
                <div className='flex flex-wrap items-center gap-2'>
                  {permitted && (
                    <span className='text-muted-foreground text-[13px]'>
                      {t('Balances are current query results in Beijing time.')}
                    </span>
                  )}
                  {columnPicker}
                </div>
              ) : (
                controls
              )
            }
          >
            {table}
          </OverviewPanel>
        </>
      ) : (
        <>
          {panel && data && (
            <CoverageNote data={data} view='upstream'>
              {!panel.scope.pending_only && !!data.published && (
                <SummaryValue {...reportedMetric} />
              )}
              {!panel.scope.pending_only &&
                (activeHosts.length > 0 || noHost > 0) && (
                  <span className='text-foreground font-medium tabular-nums'>
                    <span
                      title={t(
                        'Grouped by current channel settings. Historical addresses are shown in details when available.'
                      )}
                    >
                      {t('Domains: {{count}}', {
                        count: activeHosts.length - ipCount,
                      })}
                    </span>
                    {ipCount > 0 && (
                      <>
                        {' '}
                        {' · '}
                        {t('IP addresses: {{count}}', { count: ipCount })}
                      </>
                    )}
                    {!!noHost && (
                      <span className='text-muted-foreground'>
                        {' '}
                        ·{' '}
                        {t(
                          '{{calls}} calls could not be grouped and are shown by channel.',
                          { calls: formatNumber(noHost, locale) }
                        )}
                      </span>
                    )}
                  </span>
                )}
            </CoverageNote>
          )}
          {controls}
          {table}
        </>
      )}
      {displayed
        .filter((g) => expanded.includes(g.key))
        .map((g) =>
          panel ? (
            <Dialog
              key={g.key}
              title={g.name || g.key}
              description={t(
                'Connections may share an account. Balances are not added together.'
              )}
              open
              onOpenChange={(open) => {
                if (!open) setExpanded([])
              }}
              contentClassName='sm:max-w-6xl'
            >
              <BalanceKeyTable rows={g.links} />
            </Dialog>
          ) : (
            <section key={g.key}>
              <h2>
                {g.name} · {g.key}
              </h2>
              <p>
                {t(
                  'Connections may share an account. Balances are not added together.'
                )}
              </p>
              <BalanceKeyTable rows={g.links} />
            </section>
          )
        )}
      {panel && panel.scope.host && data && (
        <UpstreamBreakdown
          key={JSON.stringify(panel.scope)}
          {...panel}
          metrics={keys}
          data={data}
        />
      )}
      {rename && (
        <Dialog
          title={t('Rename')}
          description={rename.host}
          open
          onOpenChange={(o) => {
            if (!o) setRename(undefined)
          }}
        >
          <Input
            aria-label={t('Upstream name')}
            value={name}
            maxLength={255}
            onChange={(e) => setName(e.target.value)}
          />
          <div className='mt-3 flex justify-end gap-2'>
            <Button
              variant='outline'
              disabled={save.isPending}
              onClick={() => save.mutate('')}
            >
              {t('Clear name')}
            </Button>
            <Button
              disabled={!name.trim() || save.isPending}
              onClick={() => save.mutate(name)}
            >
              {t('Save')}
            </Button>
          </div>
        </Dialog>
      )}
    </>
  )
}
