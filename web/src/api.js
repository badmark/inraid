import { reactive } from 'vue'

const BASE = '/api/v1'

// Global auth state. null = not yet checked, true = session valid, false = logged out.
export const auth = reactive({ loggedIn: null })

export class ApiError extends Error {
  constructor(message, status) {
    super(message)
    this.status = status
  }
}

function redirectToLogin() {
  auth.loggedIn = false
  const here = location.pathname + location.search + location.hash
  if (location.pathname !== '/login') {
    location.replace('/login?next=' + encodeURIComponent(here))
  }
}

/**
 * Fetch wrapper for the Inraid REST API.
 * Sends the session cookie, expects JSON, and bounces to /login on 401.
 */
export async function api(path, { method = 'GET', body, headers = {} } = {}) {
  const opts = { method, credentials: 'same-origin', headers: { ...headers } }
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json'
    opts.body = JSON.stringify(body)
  }
  let res
  try {
    res = await fetch(BASE + path, opts)
  } catch (e) {
    throw new ApiError('Network error: ' + e.message, 0)
  }
  if (res.status === 401) {
    redirectToLogin()
    throw new ApiError('Unauthorized', 401)
  }
  if (!res.ok) {
    let msg = res.statusText || ('HTTP ' + res.status)
    try {
      const j = await res.json()
      if (j && (j.error || j.message)) msg = j.error || j.message
    } catch (_) { /* non-JSON error body */ }
    throw new ApiError(msg, res.status)
  }
  if (res.status === 204) return null
  const ct = res.headers.get('content-type') || ''
  if (ct.includes('json')) return res.json()
  return res.text()
}

export const get = (p) => api(p)
export const post = (p, body) => api(p, { method: 'POST', body })
export const put = (p, body) => api(p, { method: 'PUT', body })
export const del = (p) => api(p, { method: 'DELETE' })

export async function login(username, password) {
  await api('/login', { method: 'POST', body: { username, password } })
  auth.loggedIn = true
}

export async function logout() {
  try { await post('/logout') } catch (_) { /* best effort */ }
  auth.loggedIn = false
  location.replace('/login')
}

/** Probe a cheap authenticated endpoint; returns true when the session cookie works. */
export async function checkAuth() {
  try {
    await api('/system/info')
    auth.loggedIn = true
    return true
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) {
      auth.loggedIn = false
    }
    return false
  }
}