// WebSocket event bus for /api/v1/events.
// Connects on first subscribe, reconnects with a 3s backoff after any drop.

const listeners = new Set()
let ws = null
let retryTimer = null
let connected = false

function wsUrl() {
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
  return proto + '//' + location.host + '/api/v1/events'
}

function open() {
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return
  try {
    ws = new WebSocket(wsUrl())
  } catch (_) {
    scheduleRetry()
    return
  }
  ws.onopen = () => {
    connected = true
  }
  ws.onmessage = (e) => {
    let msg
    try {
      msg = JSON.parse(e.data)
    } catch (_) {
      return
    }
    for (const fn of listeners) {
      try { fn(msg) } catch (_) { /* listener errors must not kill the bus */ }
    }
  }
  ws.onclose = () => {
    connected = false
    ws = null
    scheduleRetry()
  }
  ws.onerror = () => {
    if (ws) ws.close()
  }
}

function scheduleRetry() {
  if (retryTimer) return
  retryTimer = setTimeout(() => {
    retryTimer = null
    open()
  }, 3000)
}

/** Subscribe to events. Returns an unsubscribe function. */
export function onEvent(fn) {
  listeners.add(fn)
  open()
  return () => {
    listeners.delete(fn)
    if (listeners.size === 0 && ws) {
      ws.close()
      ws = null
    }
  }
}

export function isConnected() {
  return connected
}