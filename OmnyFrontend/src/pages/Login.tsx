import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router-dom'
import { api, setToken } from '../api/client'

export default function Login() {
  const { t } = useTranslation()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const navigate = useNavigate()

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    try {
      const res = await api.login(username, password)
      setToken(res.token)
      navigate('/overview', { replace: true })
    } catch (err) {
      setError((err as Error).message || t('login.error'))
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-[#14161a]">
      <form onSubmit={submit} className="w-80 rounded-lg border border-[#2e3238] bg-[#1a1d21] p-6">
        <h1 className="mb-4 text-center text-xl font-semibold text-[#24bd6b]">Omny</h1>
        <p className="mb-4 text-center text-sm text-[#8b949e]">{t('login.title')}</p>
        {error && (
          <div className="mb-4 rounded bg-red-900/40 px-3 py-2 text-sm text-red-300">{error}</div>
        )}
        <div className="mb-3">
          <input
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder={t('login.username')}
            autoComplete="username"
            className="w-full rounded border border-[#2e3238] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#8b949e] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <div className="mb-4">
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder={t('login.password')}
            autoComplete="current-password"
            className="w-full rounded border border-[#2e3238] bg-[#14161a] px-3 py-2 text-sm text-[#edf0ee] placeholder-[#8b949e] focus:border-[#24bd6b] focus:outline-none"
          />
        </div>
        <button
          type="submit"
          className="w-full rounded bg-[#24bd6b] py-2 text-sm font-medium text-[#14161a] hover:bg-[#1fa35c]"
        >
          {t('login.submit')}
        </button>
      </form>
    </div>
  )
}
