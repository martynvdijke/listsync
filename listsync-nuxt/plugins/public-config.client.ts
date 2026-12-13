/**
 * Runtime configuration overlay.
 *
 * The production build is a static export embedded in the Go binary, so the
 * browser cannot receive its configuration from build-time env alone. Go serves
 * it at `/api/config/public` and this plugin merges it into
 * `useRuntimeConfig().public` before any consumer reads the values.
 *
 * Failure is non-fatal: the build-time defaults in nuxt.config.ts stay in place
 * (push simply reports itself as unavailable) and rendering is never blocked.
 */

type PublicConfigPayload = {
  apiBase?: unknown
  api_base?: unknown
  authMode?: unknown
  auth_mode?: unknown
  oidcEnabled?: unknown
  oidc_enabled?: unknown
  fcm?: Record<string, unknown> | null
}

type PublicConfig = Record<string, unknown>

/** First usable (non-empty) value from the payload for any of the given keys. */
function pick(source: Record<string, unknown>, keys: string[]): unknown {
  for (const key of keys) {
    const value = source[key]
    if (value === undefined || value === null) continue
    if (typeof value === 'string' && value.trim() === '') continue
    return value
  }
  return undefined
}

function asText(value: unknown): string | undefined {
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  return undefined
}

/**
 * `fcmEnabled` is compared with a truthy string check downstream
 * ('1' | 'true' | 'yes' | 'on'), so booleans are normalised to that shape.
 */
function asFlag(value: unknown): string | undefined {
  if (typeof value === 'boolean') return value ? '1' : '0'
  if (typeof value === 'string') return value
  return undefined
}

export function applyPublicConfig(target: PublicConfig, payload: PublicConfigPayload | null | undefined): void {
  if (!payload || typeof payload !== 'object') return

  const textTargets: Array<[string, string[]]> = [
    ['apiBase', ['apiBase', 'api_base']],
    ['authMode', ['authMode', 'auth_mode']],
  ]

  for (const [targetKey, sourceKeys] of textTargets) {
    const value = asText(pick(payload as Record<string, unknown>, sourceKeys))
    if (value !== undefined) target[targetKey] = value
  }

  const oidc = pick(payload as Record<string, unknown>, ['oidcEnabled', 'oidc_enabled'])
  if (typeof oidc === 'boolean') target.oidcEnabled = oidc
  else if (typeof oidc === 'string' && oidc.trim() !== '') {
    target.oidcEnabled = ['1', 'true', 'yes', 'on'].includes(oidc.trim().toLowerCase())
  }

  const fcm = payload.fcm
  if (!fcm || typeof fcm !== 'object') return

  // fcm.* -> the fcm* names used in nuxt.config.ts
  const flag = asFlag(pick(fcm, ['enabled', 'fcmEnabled', 'fcm_enabled']))
  if (flag !== undefined) target.fcmEnabled = flag

  const textFields: Array<[string, string[]]> = [
    ['fcmApiKey', ['apiKey', 'api_key']],
    ['fcmAppId', ['appId', 'app_id']],
    ['fcmProjectId', ['projectId', 'project_id']],
    ['fcmStorageBucket', ['storageBucket', 'storage_bucket']],
    ['fcmAuthDomain', ['authDomain', 'auth_domain']],
    ['fcmMessagingSenderId', ['messagingSenderId', 'messaging_sender_id']],
    ['fcmMeasurementId', ['measurementId', 'measurement_id']],
    ['fcmVapidKey', ['vapidKey', 'vapid_key', 'vapidPublicKey', 'vapid_public_key']],
  ]

  for (const [targetKey, sourceKeys] of textFields) {
    const value = asText(pick(fcm, sourceKeys))
    if (value !== undefined) target[targetKey] = value
  }
}

export default defineNuxtPlugin(() => {
  const config = useRuntimeConfig()
  const nuxtApp = useNuxtApp()
  // Bumped once the overlay settles. `useRuntimeConfig()` is not reliably deep
  // reactive on the client (payload is shallowReactive), so consumers watch this
  // ref instead of depending on config mutations to invalidate their computeds.
  const revision = useState<number>('listsync-public-config-rev', () => 0)

  // Never rejects: consumers can await it unconditionally.
  const ready = (async () => {
    try {
      const payload = await $fetch<PublicConfigPayload>('/api/config/public')
      applyPublicConfig(config.public as unknown as PublicConfig, payload)
    } catch (error) {
      console.warn(
        '[listsync] Runtime config endpoint unavailable; keeping build-time defaults:',
        error instanceof Error ? error.message : error,
      )
    } finally {
      revision.value += 1
    }
  })()

  nuxtApp.provide('publicConfigReady', ready)
})
