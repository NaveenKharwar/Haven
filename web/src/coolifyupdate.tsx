import { useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { hostingApi, type CoolifyUpdateStatus } from './api'
import { ErrorLine, Led } from './components'
import { useHaven } from './context'

function ago(iso?: string): string {
  if (!iso || iso.startsWith('0001')) return 'never'
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  return `${Math.round(s / 86400)} d ago`
}

export default function CoolifyUpdateCard({
  status,
  onRefresh,
}: {
  status: CoolifyUpdateStatus | null
  onRefresh: () => void | Promise<unknown>
}) {
  const { openJob } = useHaven()
  const [checking, setChecking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  if (!status || !status.installed) return null

  const check = async () => {
    setChecking(true)
    setErr('')
    try {
      await hostingApi.checkUpdate()
      await onRefresh()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setChecking(false)
    }
  }

  const apply = async (target: string) => {
    setBusy(true)
    setErr('')
    try {
      const { jobId } = await hostingApi.applyUpdate(target)
      openJob(jobId, `Coolify ${target}`)
      setTimeout(onRefresh, 3000)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const current = status.current || status.approved || ''
  const isUpToDate = !status.updateAvailable && !status.approvalNeeded && !status.unsupported && !status.error && !err

  if (isUpToDate) {
    return (
      <section className="plate flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3" aria-label="Coolify">
        <Led s="ok" />
        <span className="text-sm">
          Coolify <span className="font-mono text-xs">{current}</span> is up to date
        </span>
        <span className="text-xs text-muted">Checked {ago(status.checked)}</span>
        <button className="key key-sm ml-auto" onClick={check} disabled={checking}>
          <RefreshCw size={13} className={checking ? 'animate-spin' : ''} /> Check Coolify
        </button>
      </section>
    )
  }

  return (
    <section className="plate overflow-hidden" aria-label="Coolify">
      <div className="plate-head">
        <h2 className="etch">Coolify</h2>
        <span className="flex items-center gap-2">
          <Led s={status.unsupported ? 'warn' : status.approvalNeeded || status.updateAvailable || status.error ? 'warn' : 'ok'} />
          <span className="etch text-[0.625rem]">
            {status.unsupported
              ? 'New major version'
              : status.approvalNeeded
                ? 'Approval needed'
                : status.updateAvailable
                  ? 'Update available'
                  : status.error
                    ? 'Can’t check'
                    : 'Up to date'}
          </span>
        </span>
      </div>
      <div className="space-y-3 p-4 sm:p-5">
        <p className="text-sm">
          Running version <span className="font-mono text-xs">{current}</span>
          {status.updateAvailable && status.latest && (
            <>
              {' '}→ new version <span className="font-mono text-xs">{status.latest}</span>
            </>
          )}
          {status.approvalNeeded && status.approved && status.current && (
            <span className="text-muted"> (Haven is approved for {status.approved})</span>
          )}
        </p>

        {status.unsupported && (
          <p className="text-sm text-ink-2">
            Coolify has a new major release ({status.latest}). A future Haven release is required before upgrading to new major releases.
          </p>
        )}

        {status.approvalNeeded && !status.unsupported && (
          <p className="text-sm text-ink-2">
            Coolify was updated on the server. Approve version {status.current} so Haven can deploy and manage websites with it.
          </p>
        )}

        {status.updateAvailable && !status.unsupported && (
          <p className="text-xs text-muted">
            Haven runs the pinned Coolify updater with automatic updates disabled. Your websites keep running while Coolify updates.
          </p>
        )}

        {(status.error || err) && <ErrorLine>{err || status.error}</ErrorLine>}

        <div className="flex flex-wrap items-center gap-2">
          {status.approvalNeeded && status.current && (
            <button className="key key-sm key-primary" onClick={() => apply(status.current!)} disabled={busy || checking}>
              Approve {status.current}
            </button>
          )}
          {status.updateAvailable && status.latest && !status.unsupported && (
            <button className="key key-sm key-primary" onClick={() => apply(status.latest!)} disabled={busy || checking}>
              Update Coolify to {status.latest}
            </button>
          )}
          <button className="key key-sm" onClick={check} disabled={checking || busy}>
            <RefreshCw size={13} className={checking ? 'animate-spin' : ''} /> Check now
          </button>
        </div>
      </div>
    </section>
  )
}
