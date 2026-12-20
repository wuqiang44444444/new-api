import { useIsFetching, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Combobox,
  ComboboxContent,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  ComboboxTrigger,
} from '@/components/ui/combobox'

import type { PanelProps } from '../billing-reconciliation/consumption-page'
import { useReport } from '../billing-reconciliation/use-report'
import { channelSummaries, domains } from './domain'
import { useBalancePermission, useHostNames } from './hooks'

// The upstream table owns the balance queries. Refetching the connection
// inventory starts a new balance round for every visible connection.
export function RefreshBalances(props: { actor: number }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const permitted = useBalancePermission()
  const busy =
    useIsFetching({
      predicate: (query) =>
        query.queryKey[0] === 'upstream-balance-connections' ||
        query.queryKey[0] === 'upstream-balance',
    }) > 0
  if (!permitted) return null
  return (
    <Button
      variant='outline'
      size='lg'
      disabled={busy}
      onClick={() =>
        void client.refetchQueries({
          queryKey: ['upstream-balance-connections', props.actor],
        })
      }
    >
      {busy ? t('Querying balance...') : t('Refresh visible balances')}
    </Button>
  )
}

export function UpstreamFilter(props: PanelProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const base = {
    ...props.scope,
    host: undefined,
    dispatch: undefined,
    pending_only: undefined,
  }
  const names = useHostNames(props.actor)
  const report = useReport(
    props.actor,
    'upstream',
    { ...base, group: 'channel', page: 1, page_size: 1000 },
    channelSummaries,
    open
  )
  const label = (host: string) => {
    const name = names.data?.[host]
    return name ? `${name} · ${host}` : host
  }
  const all = t('All upstreams')
  const term = text.trim().toLowerCase()
  const hosts = domains(report.data?.rows ?? [], [], names.data ?? {})
    .filter((g) => g.host)
    .map((g) => g.host)
    .filter((host) => !term || label(host).toLowerCase().includes(term))
  const items = props.scope.host && !term ? ['', ...hosts] : hosts
  const selected = props.scope.host
  let status = ''
  if (report.query.isFetching) status = t('Loading...')
  else if (report.query.isError) status = t('Unable to load consumption')
  else if (!items.length) status = t('No results')
  return (
    <Combobox
      items={items}
      value={selected ?? null}
      itemToStringLabel={(host) => (host ? label(host) : all)}
      filter={null}
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        if (!next) setText('')
      }}
      inputValue={text}
      onInputValueChange={setText}
      onValueChange={(host) => {
        if (host == null || host === (selected ?? '')) return
        props.change(
          host
            ? { ...props.scope, host }
            : { ...props.scope, host: undefined, dispatch: undefined }
        )
      }}
    >
      <ComboboxTrigger
        aria-label={selected ? label(selected) : all}
        render={<Button variant={selected ? 'secondary' : 'outline'} />}
      >
        <span className='max-w-64 truncate' title={selected}>
          {selected ? label(selected) : all}
        </span>
      </ComboboxTrigger>
      <ComboboxContent className='flex w-80 min-w-0 flex-col'>
        <ComboboxInput
          showTrigger={false}
          aria-label={t('Upstream name or domain')}
          placeholder={t('Upstream name or domain')}
        />
        <ComboboxList className='min-h-0'>
          {(host: string) => (
            <ComboboxItem key={host} value={host}>
              <span className='min-w-0 wrap-anywhere'>
                {host ? label(host) : all}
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
      </ComboboxContent>
    </Combobox>
  )
}
