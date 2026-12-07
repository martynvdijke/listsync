import { createError, readBody, type H3Event } from 'h3'
import { resolveAuth } from './auth'

function backendBase(): string {
  return (process.env.LISTS_SYNC_API_URL || 'http://127.0.0.1:4222').replace(/\/+$/, '')
}

/**
 * Forward a push-registration request to the FastAPI backend with the
 * signed-in identity attached. The browser never sets these headers itself;
 * they are derived from the OIDC session or trusted forward-auth headers.
 */
export async function proxyPush(event: H3Event, path: string, method: 'GET' | 'POST' = 'POST') {
  const auth = await resolveAuth(event)
  if (!auth.authenticated) {
    throw createError({ statusCode: 401, statusMessage: 'Authentication required' })
  }

  let body: Record<string, unknown> = {}
  try {
    const parsed = await readBody(event)
    if (parsed && typeof parsed === 'object') body = parsed as Record<string, unknown>
  } catch {
    body = {}
  }

  const headers: Record<string, string> = { 'content-type': 'application/json' }
  const token = (process.env.LISTS_SYNC_API_TOKEN || '').trim()
  if (token) headers.authorization = `Bearer ${token}`
  if (auth.identity?.email) headers['x-listsync-user'] = auth.identity.email
  if (auth.identity?.name) headers['x-listsync-user-name'] = auth.identity.name
  const userAgent = event.node.req.headers['user-agent']
  if (userAgent) headers['x-listsync-user-agent'] = userAgent

  try {
    return await $fetch(`${backendBase()}${path}`, {
      method,
      body: method === 'POST' ? body : undefined,
      headers,
    })
  } catch (error: any) {
    throw createError({
      statusCode: error?.statusCode || error?.status || 502,
      statusMessage: error?.data?.detail || error?.message || 'Push service unavailable',
      data: error?.data,
    })
  }
}
