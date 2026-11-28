import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { DiscoveredObject, ItemPrototype, LLDRule, LLDRun } from '../types'
import { toast } from '../utils/toast'

export default function LLD() {
  const { t } = useTranslation()
  const [rules, setRules] = useState<LLDRule[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [hostid, setHostid] = useState('')
  const [key, setKey] = useState('')

  const [selected, setSelected] = useState<LLDRule | null>(null)
  const [prototypes, setPrototypes] = useState<ItemPrototype[]>([])
  const [objects, setObjects] = useState<DiscoveredObject[]>([])
  const [runs, setRuns] = useState<LLDRun[]>([])
  const [protoName, setProtoName] = useState('')
  const [protoKey, setProtoKey] = useState('')

  const load = () => {
    setError('')
    api
      .listLLDRules()
      .then(setRules)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const create = () => {
    if (!name || !hostid || !key) return
    api
      .createLLDRule({ name, hostid: Number(hostid), key, type: 0, delay: '1h', status: 0, grace_period: 1800 })
      .then(() => {
        toast.success(t('lld.created'))
        setName('')
        setHostid('')
        setKey('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const select = (r: LLDRule) => {
    setSelected(r)
    setPrototypes([])
    setObjects([])
    setRuns([])
    Promise.all([
      api.listItemPrototypes(r.lld_ruleid),
      api.listDiscoveredObjects(r.lld_ruleid),
      api.listLLDRuns(r.lld_ruleid),
    ])
      .then(([p, o, ru]) => {
        setPrototypes(p)
        setObjects(o)
        setRuns(ru)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const run = () => {
    if (!selected) return
    api
      .runLLDRule(selected.lld_ruleid)
      .then((res) => {
        toast.success(t('lld.runToast', { created: res.created, updated: res.updated, stale: res.stale, removed: res.removed }))
        select(selected)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const addPrototype = () => {
    if (!selected || !protoName || !protoKey) return
    api
      .createItemPrototype(selected.lld_ruleid, { name: protoName, key: protoKey, value_type: 3, delay: '60' })
      .then(() => {
        toast.success(t('lld.prototypeAdded'))
        setProtoName('')
        setProtoKey('')
        select(selected)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('lld.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('lld.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('lld.name')}</div>
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder={t('lld.namePlaceholder')} className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none" />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('lld.hostId')}</div>
          <input value={hostid} onChange={(e) => setHostid(e.target.value)} placeholder="hostid" className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none" />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('lld.discoveryKey')}</div>
          <input value={key} onChange={(e) => setKey(e.target.value)} placeholder="vfs.fs.discovery" className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none" />
        </div>
        <button onClick={create} className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]">{t('lld.create')}</button>
      </div>

      {loading ? (
        <LoadingState label={t('lld.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : rules.length === 0 ? (
        <EmptyState title={t('lld.noRules')} description={t('lld.noRulesDescription')} />
      ) : (
        <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
          <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
            <div className="border-b border-[#2a3235] px-4 py-3 text-xs text-[#68736f]">{t('lld.rulesHeader')}</div>
            <div className="divide-y divide-[#252c2f]">
              {rules.map((r) => (
                <button key={r.lld_ruleid} onClick={() => select(r)} className={`block w-full px-4 py-3 text-left text-sm hover:bg-[#1a1d21] ${selected?.lld_ruleid === r.lld_ruleid ? 'bg-[#1a1d21] text-[#24bd6b]' : 'text-[#edf0ee]'}`}>
                  {r.name}
                </button>
              ))}
            </div>
          </div>

          <div className="xl:col-span-2 space-y-4">
            {!selected ? (
              <EmptyState title={t('lld.selectRule')} description={t('lld.selectRuleDescription')} />
            ) : (
              <>
                <div className="flex items-center justify-between rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div>
                    <div className="text-base font-bold text-[#edf0ee]">{selected.name}</div>
                    <div className="text-xs text-[#68736f]">{t('lld.key')} {selected.key} · {t('lld.host')} {selected.hostid}</div>
                  </div>
                  <button onClick={run} className="rounded bg-[#24bd6b] px-3 py-1.5 text-xs font-medium text-[#14161a] hover:bg-[#1fa35c]">{t('lld.run')}</button>
                </div>

                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('lld.itemPrototypes')}</div>
                  {prototypes.length === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('lld.noPrototypes')}</div>
                  ) : (
                    <div className="divide-y divide-[#252c2f]">
                      {prototypes.map((p) => (
                        <div key={p.prototypeid} className="flex items-center justify-between py-2">
                          <span className="text-sm text-[#edf0ee]">{p.name}</span>
                          <span className="text-xs text-[#68736f]">{p.key}</span>
                        </div>
                      ))}
                    </div>
                  )}
                  <div className="mt-3 flex items-end gap-2">
                    <input value={protoName} onChange={(e) => setProtoName(e.target.value)} placeholder={t('lld.nameWithMacro')} className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none" />
                    <input value={protoKey} onChange={(e) => setProtoKey(e.target.value)} placeholder={t('lld.keyWithMacro')} className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none" />
                    <button onClick={addPrototype} className="rounded bg-[#24bd6b] px-3 py-2 text-xs font-medium text-[#14161a] hover:bg-[#1fa35c]">{t('lld.add')}</button>
                  </div>
                </div>

                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('lld.discoveredObjects')}</div>
                  {objects.length === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('lld.noObjects')}</div>
                  ) : (
                    <div className="divide-y divide-[#252c2f]">
                      {objects.map((o) => (
                        <div key={o.id} className="flex items-center justify-between py-2">
                          <span className="text-sm text-[#edf0ee]">{JSON.stringify(o.macro_values)}</span>
                          <span className={`text-xs ${o.state === 'active' ? 'text-[#24bd6b]' : o.state === 'stale' ? 'text-[#ffbd69]' : 'text-[#ff6b6b]'}`}>{o.state}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('lld.runs')}</div>
                  {runs.length === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('lld.noRuns')}</div>
                  ) : (
                    <div className="divide-y divide-[#252c2f]">
                      {runs.slice(0, 10).map((r) => (
                        <div key={r.runid} className="flex items-center justify-between py-2 text-xs">
                          <span className="text-[#68736f]">#{r.runid}</span>
                          <span className="text-[#a8b4af]">{t('lld.runStats', { created: r.created, updated: r.updated, stale: r.stale, removed: r.removed })}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
