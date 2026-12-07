import { getApps, initializeApp, type FirebaseApp } from 'firebase/app'
import { deleteToken, getMessaging, getToken, isSupported, onMessage } from 'firebase/messaging'

export type PushStatus = {
  enabled: boolean
  configured: boolean
  project_id: string
  vapid_public_key: string
  error: string | null
  token_count: number
  user_token_count: number
}

const emptyStatus = (): PushStatus => ({
  enabled: false,
  configured: false,
  project_id: '',
  vapid_public_key: '',
  error: null,
  token_count: 0,
  user_token_count: 0,
})

function truthy(value: unknown): boolean {
  return ['1', 'true', 'yes', 'on'].includes(String(value || '').toLowerCase())
}

function errorMessage(error: any): string {
  const detail = error?.data?.detail ?? error?.data?.statusMessage
  if (typeof detail === 'string') return detail
  return error?.statusMessage || error?.message || 'Push notification request failed'
}

/**
 * Browser push registration for ListSync.
 *
 * The FCM web config and VAPID key come from public runtime config, so the
 * same image works for every deployment. Tokens are registered with the
 * backend through a Nuxt route that attaches the signed-in identity.
 */
export function usePushNotifications() {
  const config = useRuntimeConfig().public
  const status = ref<PushStatus>(emptyStatus())
  const supported = ref(false)
  const busy = ref(false)
  const error = ref('')
  const permission = ref<NotificationPermission>('default')
  let app: FirebaseApp | null = null
  let foregroundBound = false

  const webConfig = computed(() => ({
    apiKey: String(config.fcmApiKey || ''),
    authDomain: String(config.fcmAuthDomain || ''),
    projectId: String(config.fcmProjectId || ''),
    storageBucket: String(config.fcmStorageBucket || ''),
    messagingSenderId: String(config.fcmMessagingSenderId || ''),
    appId: String(config.fcmAppId || ''),
    measurementId: String(config.fcmMeasurementId || ''),
  }))

  const clientConfigured = computed(
    () =>
      truthy(config.fcmEnabled) &&
      Boolean(webConfig.value.apiKey) &&
      Boolean(webConfig.value.projectId) &&
      Boolean(webConfig.value.messagingSenderId) &&
      Boolean(webConfig.value.appId) &&
      Boolean(config.fcmVapidKey),
  )

  const registered = computed(() => status.value.user_token_count > 0)

  function ensureApp(): FirebaseApp {
    if (app) return app
    app = getApps()[0] || initializeApp(webConfig.value)
    return app
  }

  function bindForegroundMessages() {
    if (foregroundBound || !import.meta.client) return
    foregroundBound = true
    const toast = useToast()
    onMessage(getMessaging(ensureApp()), (payload) => {
      const title = payload.notification?.title || 'ListSync'
      const body = payload.notification?.body || ''
      toast.showInfo(title, body)
    })
  }

  async function refreshStatus() {
    try {
      status.value = await $fetch<PushStatus>('/api/notifications/push/status')
    } catch (err) {
      status.value = emptyStatus()
    }
    return status.value
  }

  async function init() {
    if (!import.meta.client) return
    supported.value =
      'Notification' in window && 'serviceWorker' in navigator && (await isSupported().catch(() => false))
    permission.value = 'Notification' in window ? Notification.permission : 'denied'
    await refreshStatus()
    if (supported.value && clientConfigured.value) {
      try {
        bindForegroundMessages()
      } catch (err) {
        console.warn('Could not bind foreground push messages:', err)
      }
    }
  }

  async function enable() {
    error.value = ''
    if (!supported.value) {
      error.value = 'This browser does not support web push notifications.'
      return false
    }
    if (!clientConfigured.value) {
      error.value = 'Push is not configured for this deployment (missing Firebase web config or VAPID key).'
      return false
    }
    if (!status.value.configured) {
      error.value = status.value.error || 'The server cannot send push notifications yet.'
      return false
    }

    busy.value = true
    try {
      permission.value = await Notification.requestPermission()
      if (permission.value !== 'granted') {
        error.value = 'Notification permission was not granted. Enable it in your browser site settings.'
        return false
      }

      const registration = await navigator.serviceWorker.register('/firebase-messaging-sw.js', { scope: '/' })
      await navigator.serviceWorker.ready
      const token = await getToken(getMessaging(ensureApp()), {
        vapidKey: String(config.fcmVapidKey),
        serviceWorkerRegistration: registration,
      })
      if (!token) {
        error.value = 'Firebase did not return a registration token.'
        return false
      }

      await $fetch('/api/notifications/push/register', {
        method: 'POST',
        body: { token, user_agent: navigator.userAgent },
      })
      bindForegroundMessages()
      await refreshStatus()
      return true
    } catch (err: any) {
      console.error('Could not enable push notifications:', err)
      error.value = errorMessage(err)
      return false
    } finally {
      busy.value = false
    }
  }

  async function disable() {
    error.value = ''
    busy.value = true
    try {
      if (clientConfigured.value) {
        const token = await getToken(getMessaging(ensureApp()), {
          vapidKey: String(config.fcmVapidKey),
        }).catch(() => '')
        if (token) {
          await $fetch('/api/notifications/push/unregister', {
            method: 'POST',
            body: { token },
          })
        }
        await deleteToken(getMessaging(ensureApp())).catch(() => false)
      }
      await refreshStatus()
      return true
    } catch (err: any) {
      error.value = errorMessage(err)
      return false
    } finally {
      busy.value = false
    }
  }

  async function sendTest() {
    error.value = ''
    busy.value = true
    try {
      const result = await $fetch<{ sent: number }>('/api/notifications/push/test', { method: 'POST' })
      return result
    } catch (err: any) {
      error.value = errorMessage(err)
      return null
    } finally {
      busy.value = false
    }
  }

  return {
    status,
    supported,
    clientConfigured,
    registered,
    busy,
    error,
    permission,
    init,
    refreshStatus,
    enable,
    disable,
    sendTest,
  }
}
