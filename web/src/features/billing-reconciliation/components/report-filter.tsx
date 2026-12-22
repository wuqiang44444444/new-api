import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useEffect, useEffectEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Combobox,
  ComboboxContent,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  ComboboxTrigger,
} from '@/components/ui/combobox'
import { searchUsers } from '@/features/users/api'
import { useDebounce } from '@/hooks/use-debounce'

import {
  loadConsumption,
  type ReportRow,
  type ReportScope,
} from '../consumption'
import type { PanelProps } from '../consumption-page'
import { narrowScope } from '../report-scope'

type FilterGroup = 'customer' | 'model' | 'key'
type FilterProps = Pick<PanelProps, 'actor' | 'view' | 'scope' | 'change'> & {
  group: FilterGroup
  customerName?: string
}

function withoutFilter(scope: ReportScope, group: FilterGroup): ReportScope {
  const next = { ...scope }
  if (group === 'model') {
    next.model = undefined
  } else {
    if (group === 'customer') next.user_id = undefined
    next.app_id = undefined
    next.token_id = undefined
    next.token_name = undefined
    next.unnamed_key = undefined
  }
  if (!next.model && !next.token_id) next.dispatch = undefined
  return next
}

function filterOption(group: FilterGroup, row: ReportRow) {
  if (group === 'customer' && row.user_id) {
    return {
      id: String(row.user_id),
      label: [row.customer, `#${row.user_id}`].filter(Boolean).join(' '),
    }
  }
  if (group === 'key' && row.token_id) {
    return {
      id: JSON.stringify([row.app_id, row.token_id, row.token_name || null]),
      label: `${row.token_name || 'API Key'} #${row.token_id}`,
    }
  }
  if (group === 'model' && row.model) return { id: row.model, label: row.model }
}

function useReportOptions(
  props: FilterProps,
  base: ReportScope,
  keyword: string,
  enabled: boolean
) {
  const { actor, view, group } = props
  const client = useQueryClient()
  const queryKey = [
    'report-options',
    actor,
    view,
    group,
    base,
    keyword,
    enabled,
  ]
  const query = useInfiniteQuery({
    queryKey,
    enabled,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false, redirectOnInternalServerError: false },
    initialPageParam: { page: 1, version: undefined as string | undefined },
    queryFn: async ({ pageParam, signal }) => {
      // Start with customers in this report. A name or ID can also find an
      // account without activity in the chosen period.
      if (keyword) {
        const result = await searchUsers({
          keyword,
          p: pageParam.page,
          page_size: 20,
        })
        if (!result.success || !result.data) throw new Error()
        return {
          rows: result.data.items.map((u): ReportRow => ({
            user_id: u.id,
            customer: u.display_name || u.username,
          })),
          more: pageParam.page * 20 < result.data.total,
          version: undefined,
        }
      }
      return loadConsumption(
        view,
        {
          ...base,
          group: group === 'customer' ? 'rank' : group,
          ...pageParam,
          page_size: 100,
        },
        signal
      )
    },
    getNextPageParam: (last, pages) =>
      last.more && last.rows.length
        ? { page: pages.length + 1, version: last.version }
        : undefined,
  })
  const restart = () => client.resetQueries({ queryKey, exact: true })
  return { query, restart }
}

export function ReportFilter(props: FilterProps) {
  const { t } = useTranslation()
  const { group, view, scope } = props
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const term =
    group === 'customer'
      ? text.trim().replace(/^#/, '').trim()
      : text.trim().toLowerCase()
  const debounced = useDebounce(term, 300)
  const keyword = group === 'customer' ? term : ''
  const waiting = !!keyword && keyword !== debounced
  const base = withoutFilter(scope, group)
  const { query, restart } = useReportOptions(
    props,
    base,
    keyword,
    open && !waiting
  )
  const changed =
    query.isFetchNextPageError &&
    isAxiosError(query.error) &&
    query.error.response?.status === 409
  if (changed && text) setText('')
  const restartSearch = useEffectEvent(() => {
    toast.info(t('Report updated. Check the range again.'))
    void restart()
  })
  useEffect(() => {
    if (changed) restartSearch()
  }, [changed])
  const all = {
    customer: t('All customers'),
    model: t('All models'),
    key: t('All API Keys'),
  }[group]
  const placeholder = {
    customer: t('Customer name or ID'),
    model: t('Search models'),
    key: t('Search...'),
  }[group]
  const selected = filterOption(group, {
    ...scope,
    customer: props.customerName,
  })
  const options = new Map<
    string,
    { label: string; target: ReportScope; customer?: string }
  >()
  if (selected && !term) options.set('', { label: all, target: base })
  if (!waiting && !query.isError) {
    for (const page of query.data?.pages ?? []) {
      for (const row of page.rows) {
        const item = filterOption(group, row)
        if (!item || (!keyword && !item.label.toLowerCase().includes(term))) {
          continue
        }
        const target = narrowScope(
          view,
          group === 'customer' ? base : scope,
          group,
          row
        )
        if (target) {
          options.set(item.id, {
            label: item.label,
            target,
            customer: row.customer,
          })
        }
      }
    }
  }
  // Only continue a local search when the loaded groups contain no match.
  const more = query.hasNextPage && !query.isError
  const searching = more && !keyword && !!term && !options.size
  const { fetchNextPage, isFetching } = query
  useEffect(() => {
    if (open && searching && !isFetching && term === debounced) {
      void fetchNextPage()
    }
  }, [open, searching, isFetching, term, debounced, fetchNextPage])

  let status = ''
  if (waiting || isFetching || searching) status = t('Loading...')
  else if (query.isError) {
    status =
      group === 'customer'
        ? t('Unable to load customers')
        : t('Unable to load consumption')
  } else if (!options.size) {
    status = term ? t('No results') : t('No published values')
  }

  return (
    <Combobox
      items={[...options.keys()]}
      value={selected?.id ?? null}
      itemToStringLabel={(id) => options.get(id)?.label ?? ''}
      filter={null}
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        if (!next) setText('')
      }}
      inputValue={text}
      onInputValueChange={setText}
      onValueChange={(id) => {
        if (id == null || id === selected?.id) return
        const option = options.get(id)
        if (option) props.change(option.target, option.customer)
      }}
    >
      <ComboboxTrigger
        aria-label={selected?.label ?? all}
        render={<Button variant={selected ? 'secondary' : 'outline'} />}
      >
        <span className='max-w-56 truncate' title={selected?.label}>
          {selected?.label ?? all}
        </span>
      </ComboboxTrigger>
      <ComboboxContent className='flex w-72 min-w-0 flex-col'>
        <ComboboxInput
          showTrigger={false}
          aria-label={placeholder}
          placeholder={placeholder}
        />
        <ComboboxList className='min-h-0'>
          {(id: string) => (
            <ComboboxItem key={id} value={id}>
              <span className='min-w-0 wrap-anywhere'>
                {options.get(id)?.label}
              </span>
            </ComboboxItem>
          )}
        </ComboboxList>
        {status && (
          <p
            className='text-muted-foreground p-2 text-center text-sm'
            role='status'
          >
            {status}
          </p>
        )}
        {query.isError && (
          <Button
            variant='ghost'
            className='w-full'
            onClick={() => void restart()}
          >
            {t('Retry')}
          </Button>
        )}
        {more && !status && (
          <Button
            variant='ghost'
            className='w-full'
            onClick={() => void fetchNextPage()}
          >
            {t('Show more')}
          </Button>
        )}
      </ComboboxContent>
    </Combobox>
  )
}
