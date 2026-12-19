import {
  loadConsumption,
  type ReportLoader,
  type ReportRow,
  type ReportScope,
} from '../billing-reconciliation/consumption'
import type { BalanceRow } from './key-table'

// Use only published channel aggregates, never fetch individual requests to
// build a domain total. A revision change rejects the entire result.
export const channelSummaries: ReportLoader = async (view, params, signal) => {
  const first = await loadConsumption(view, params, signal)
  const rows = [...first.rows]
  let next = first
  for (let page = 2; next.more; page++) {
    if (!first.version || !next.rows.length) throw new Error()
    next = await loadConsumption(
      view,
      { ...params, page, version: first.version },
      signal
    )
    if (first.version !== next.version) throw new Error()
    rows.push(...next.rows)
  }
  return { ...first, rows, more: false }
}
export type Domain = {
  key: string
  host: string
  name: string
  links: BalanceRow[]
  sources: ReportRow[]
  pending: number
  metrics: Record<string, number>
}
export function domains(
  rows: ReportRow[],
  links: BalanceRow[],
  names: Record<string, string>,
  scope?: ReportScope
) {
  const map = new Map<string, Domain>()
  function get(host: string, key: string) {
    const id = host || key
    let item = map.get(id)
    if (!item) {
      item = {
        key: id,
        host,
        name: host && Object.hasOwn(names, host) ? names[host] : '',
        links: [],
        sources: [],
        pending: 0,
        metrics: {},
      }
      map.set(id, item)
    }
    return item
  }
  for (const r of rows) {
    const u = r.upstream
    if (!u) continue
    const item = get(u.host ?? '', `channel:${u.channel_id ?? 0}`)
    item.sources.push(r)
    item.pending += u.usage.pending
    if (!u.present) continue
    for (const [key, value] of Object.entries({
      ...u.usage.values,
      calls: u.usage.calls,
    })) {
      const n = (item.metrics[key] ?? 0) + value
      if (!Number.isSafeInteger(n)) throw new RangeError()
      item.metrics[key] = n
    }
  }
  for (const link of links) {
    get(link.host, `channel:${link.channel_id}`).links.push(link)
  }
  const result = [...map.values()]
  for (const item of result) {
    const aliases = new Set(
      item.links.map((l) => l.group_name).filter((n) => n && !n.includes('://'))
    )
    if (!item.name && aliases.size === 1) item.name = [...aliases][0]
  }
  return result.filter(
    (g) =>
      (!scope?.host || scope.host === g.host) &&
      (!scope?.pending_only || g.pending > 0)
  )
}
