import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api/client'
import { EmptyState, ErrorState, LoadingState } from '../components/States'
import type { EffectiveConfig, Template, TemplateVersion } from '../types'
import { toast } from '../utils/toast'

export default function Templates() {
  const { t } = useTranslation()
  const [templates, setTemplates] = useState<Template[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')

  const [selected, setSelected] = useState<Template | null>(null)
  const [effective, setEffective] = useState<EffectiveConfig | null>(null)
  const [versions, setVersions] = useState<TemplateVersion[]>([])
  const [macroName, setMacroName] = useState('')
  const [macroValue, setMacroValue] = useState('')
  const [parentId, setParentId] = useState('')

  const load = () => {
    setError('')
    api
      .listTemplates()
      .then(setTemplates)
      .catch((e) => setError((e as Error).message))
      .finally(() => setLoading(false))
  }

  useEffect(() => {
    load()
  }, [])

  const loadDetail = (tmpl: Template) => {
    setSelected(tmpl)
    setEffective(null)
    setVersions([])
    Promise.all([api.getTemplateEffective(tmpl.templateid), api.listTemplateVersions(tmpl.templateid)])
      .then(([eff, vers]) => {
        setEffective(eff)
        setVersions(vers)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const create = () => {
    if (!name) return
    api
      .createTemplate({ name, description })
      .then(() => {
        toast.success(t('templates.created'))
        setName('')
        setDescription('')
        load()
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const setMacro = () => {
    if (!selected || !macroName) return
    api
      .setTemplateMacro(selected.templateid, macroName, macroValue)
      .then(() => {
        toast.success(t('templates.macroSet'))
        setMacroName('')
        setMacroValue('')
        loadDetail(selected)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const createVersion = () => {
    if (!selected) return
    api
      .createTemplateVersion(selected.templateid)
      .then(() => {
        toast.success(t('templates.versionCreated'))
        loadDetail(selected)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const publish = (version: number) => {
    if (!selected) return
    api
      .publishTemplateVersion(selected.templateid, version)
      .then(() => {
        toast.success(t('templates.versionPublished'))
        loadDetail(selected)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  const linkParent = () => {
    if (!selected || !parentId) return
    api
      .linkParentTemplate(selected.templateid, Number(parentId))
      .then(() => {
        toast.success(t('templates.parentLinked'))
        setParentId('')
        loadDetail(selected)
      })
      .catch((e) => toast.error((e as Error).message))
  }

  return (
    <div>
      <h1 className="mb-1 text-2xl font-bold text-[#edf0ee]">{t('templates.title')}</h1>
      <div className="mb-4 text-sm text-[#77827e]">{t('templates.subtitle')}</div>

      <div className="mb-4 flex flex-wrap items-end gap-2 rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('templates.name')}</div>
          <input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t('templates.namePlaceholder')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div>
          <div className="mb-1 text-xs text-[#68736f]">{t('templates.description')}</div>
          <input
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder={t('templates.optional')}
            className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <button
          onClick={create}
          className="rounded-lg bg-[#24bd6b] px-4 py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('templates.create')}
        </button>
      </div>

      {loading ? (
        <LoadingState label={t('templates.loading')} />
      ) : error ? (
        <ErrorState message={error} onRetry={load} />
      ) : templates.length === 0 ? (
        <EmptyState title={t('templates.noTemplates')} description={t('templates.noTemplatesDescription')} />
      ) : (
        <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
          {/* Template list */}
          <div className="overflow-hidden rounded-xl border border-[#2a3235] bg-[#1b2024]">
            <div className="border-b border-[#2a3235] px-4 py-3 text-xs text-[#68736f]">{t('templates.listHeader')}</div>
            <div className="divide-y divide-[#252c2f]">
              {templates.map((tmpl) => (
                <button
                  key={tmpl.templateid}
                  onClick={() => loadDetail(tmpl)}
                  className={`block w-full px-4 py-3 text-left text-sm hover:bg-[#1a1d21] ${
                    selected?.templateid === tmpl.templateid ? 'bg-[#1a1d21] text-[#24bd6b]' : 'text-[#edf0ee]'
                  }`}
                >
                  {tmpl.name}
                </button>
              ))}
            </div>
          </div>

          {/* Detail */}
          <div className="xl:col-span-2 space-y-4">
            {!selected ? (
              <EmptyState title={t('templates.selectTemplate')} description={t('templates.selectTemplateDescription')} />
            ) : (
              <>
                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="text-base font-bold text-[#edf0ee]">{selected.name}</div>
                  {effective && (effective.parents?.length ?? 0) > 0 && (
                    <div className="mt-1 text-xs text-[#68736f]">
                      {t('templates.inherits')} {(effective.parents ?? []).join(' → ')}
                    </div>
                  )}
                </div>

                {/* Effective macros */}
                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('templates.effectiveMacros')}</div>
                  {effective && (effective.macros?.length ?? 0) === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('templates.noMacros')}</div>
                  ) : (
                    <table className="w-full text-sm">
                      <thead>
                        <tr className="text-left text-[11px] text-[#68736f]">
                          <th className="py-1 font-medium">{t('templates.colMacro')}</th>
                          <th className="py-1 font-medium">{t('templates.colValue')}</th>
                          <th className="py-1 font-medium">{t('templates.colOrigin')}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {(effective?.macros ?? []).map((m) => (
                          <tr key={m.macro} className="border-t border-[#252c2f]">
                            <td className="py-2 text-[#edf0ee]">{m.macro}</td>
                            <td className="py-2 text-[#a8b4af]">{m.value}</td>
                            <td className="py-2 text-[#68736f]">{m.origin}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  )}
                </div>

                {/* Items */}
                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('templates.items')}</div>
                  {(effective?.items ?? []).length === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('templates.noItems')}</div>
                  ) : (
                    <div className="divide-y divide-[#252c2f]">
                      {(effective?.items ?? []).map((it) => (
                        <div key={it.itemid} className="flex items-center justify-between py-2">
                          <span className="text-sm text-[#edf0ee]">{it.name}</span>
                          <span className="text-xs text-[#68736f]">{it.key}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {/* Triggers */}
                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('templates.triggers')}</div>
                  {(effective?.triggers ?? []).length === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('templates.noTriggers')}</div>
                  ) : (
                    <div className="divide-y divide-[#252c2f]">
                      {(effective?.triggers ?? []).map((tr) => (
                        <div key={tr.triggerid} className="flex items-center justify-between py-2">
                          <span className="text-sm text-[#edf0ee]">{tr.description}</span>
                          <span className="text-xs text-[#68736f]">{tr.expression}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {/* Versions */}
                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 flex items-center justify-between">
                    <div className="text-sm font-semibold text-[#edf0ee]">{t('templates.versions')}</div>
                    <button onClick={createVersion} className="rounded bg-[#24bd6b] px-3 py-1 text-xs font-medium text-[#14161a] hover:bg-[#1fa35c]">
                      {t('templates.newVersion')}
                    </button>
                  </div>
                  {versions.length === 0 ? (
                    <div className="text-sm text-[#68736f]">{t('templates.noVersions')}</div>
                  ) : (
                    <div className="divide-y divide-[#252c2f]">
                      {versions.map((v) => (
                        <div key={v.versionid} className="flex items-center justify-between py-2">
                          <span className="text-sm text-[#edf0ee]">v{v.version}</span>
                          <span className={`text-xs ${v.status === 'published' ? 'text-[#24bd6b]' : 'text-[#68736f]'}`}>
                            {v.status}
                          </span>
                          {v.status !== 'published' && (
                            <button onClick={() => publish(v.version)} className="text-xs text-[#24bd6b] hover:underline">
                              {t('templates.publish')}
                            </button>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {/* Controls */}
                <div className="rounded-xl border border-[#2a3235] bg-[#1b2024] p-4">
                  <div className="mb-2 text-sm font-semibold text-[#edf0ee]">{t('templates.configure')}</div>
                  <div className="flex flex-wrap items-end gap-2">
                    <div>
                      <div className="mb-1 text-xs text-[#68736f]">{t('templates.macro')}</div>
                      <input
                        value={macroName}
                        onChange={(e) => setMacroName(e.target.value)}
                        placeholder="{$NAME}"
                        className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
                      />
                    </div>
                    <div>
                      <div className="mb-1 text-xs text-[#68736f]">{t('templates.value')}</div>
                      <input
                        value={macroValue}
                        onChange={(e) => setMacroValue(e.target.value)}
                        placeholder="value"
                        className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
                      />
                    </div>
                    <button onClick={setMacro} className="rounded bg-[#24bd6b] px-3 py-2 text-xs font-medium text-[#14161a] hover:bg-[#1fa35c]">
                      {t('templates.setMacro')}
                    </button>
                    <div className="ml-4">
                      <div className="mb-1 text-xs text-[#68736f]">{t('templates.parentTemplateId')}</div>
                      <input
                        value={parentId}
                        onChange={(e) => setParentId(e.target.value)}
                        placeholder="templateid"
                        className="rounded-lg border border-[#30383a] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#68736f] focus:border-[#24bd6b] focus:outline-none"
                      />
                    </div>
                    <button onClick={linkParent} className="rounded bg-[#24bd6b] px-3 py-2 text-xs font-medium text-[#14161a] hover:bg-[#1fa35c]">
                      {t('templates.linkParent')}
                    </button>
                  </div>
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
