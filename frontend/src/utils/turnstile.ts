interface TurnstileRenderOptions {
  sitekey: string
  callback: (token: string) => void
  'expired-callback'?: () => void
  'error-callback'?: () => void
  theme?: 'light' | 'dark' | 'auto'
  size?: 'normal' | 'compact' | 'flexible'
}

interface TurnstileAPI {
  render: (container: HTMLElement, options: TurnstileRenderOptions) => string
  reset: (widgetId?: string) => void
  remove: (widgetId?: string) => void
}

declare global {
  interface Window {
    turnstile?: TurnstileAPI
    onTurnstileLoad?: () => void
  }
}

// Preloading and every live widget share one pending SDK request. Only a
// failed request is discarded, so the next attempt can create a fresh script.
let pending: Promise<void> | null = null

export function loadTurnstile(): Promise<void> {
  if (window.turnstile?.render) return Promise.resolve()
  if (pending) return pending

  const script = document.createElement('script')
  script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?onload=onTurnstileLoad&render=explicit'
  script.async = true
  pending = new Promise<void>((resolve, reject) => {
    const finish = (ok: boolean) => {
      if (window.onTurnstileLoad !== ready) return
      clearTimeout(timer)
      delete window.onTurnstileLoad
      script.onerror = null
      pending = null
      if (ok) {
        resolve()
      } else {
        script.remove()
        reject(new Error('Verification service unavailable'))
      }
    }
    const ready = () => finish(Boolean(window.turnstile?.render))
    const timer = setTimeout(() => finish(false), 15000)
    window.onTurnstileLoad = ready
    script.onerror = () => finish(false)
  })
  const request = pending
  document.head.appendChild(script)
  return request
}
