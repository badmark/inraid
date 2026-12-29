<script setup>
import { nextTick, onMounted, onUnmounted, ref } from 'vue'

const output = ref('')
const connected = ref(false)
const termEl = ref(null)
const scrollEl = ref(null)

let ws = null
let retryTimer = null
const MAX_BYTES = 512 * 1024 // cap the in-memory buffer

function wsUrl() {
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
  return proto + '//' + location.host + '/api/v1/terminal'
}

function connect() {
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return
  try {
    ws = new WebSocket(wsUrl())
  } catch (_) {
    scheduleRetry()
    return
  }
  ws.binaryType = 'arraybuffer'
  ws.onopen = () => { connected.value = true }
  ws.onmessage = (e) => {
    let text
    if (e.data instanceof ArrayBuffer) {
      text = new TextDecoder().decode(e.data)
    } else {
      text = String(e.data)
    }
    append(text)
  }
  ws.onclose = () => {
    connected.value = false
    ws = null
    scheduleRetry()
  }
  ws.onerror = () => { if (ws) ws.close() }
}

function scheduleRetry() {
  if (retryTimer) return
  retryTimer = setTimeout(() => { retryTimer = null; connect() }, 3000)
}

function append(text) {
  output.value += text
  // Trim from the front if the buffer grows too large.
  if (output.value.length > MAX_BYTES) {
    output.value = output.value.slice(-MAX_BYTES)
  }
  nextTick(() => {
    const el = scrollEl.value
    if (el) el.scrollTop = el.scrollHeight
  })
}

function send(bytes) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(bytes)
}

function onKeydown(e) {
  // Modifier-only presses (ctrl/meta/alt alone) pass through.
  if (e.ctrlKey || e.metaKey || e.altKey) return
  e.preventDefault()

  if (e.key === 'Enter') { send('\r'); return }
  if (e.key === 'Backspace') { send('\x7f'); return }
  if (e.key === 'Tab') { send('\t'); return }
  if (e.key === 'Escape') { send('\x1b'); return }

  const arrows = { ArrowUp: '\x1b[A', ArrowDown: '\x1b[B', ArrowRight: '\x1b[C', ArrowLeft: '\x1b[D' }
  if (arrows[e.key]) { send(arrows[e.key]); return }

  // Anything else that produces a character: send it.
  if (e.key && e.key.length === 1) send(e.key)
}

function clear() {
  output.value = ''
}

onMounted(() => {
  connect()
  nextTick(() => termEl.value && termEl.value.focus())
})

onUnmounted(() => {
  if (retryTimer) clearTimeout(retryTimer)
  if (ws) { ws.onclose = null; ws.close(); ws = null }
})
</script>

<template>
  <div>
    <div class="panel" style="padding:0;overflow:hidden">
      <div class="row" style="padding:10px 14px;border-bottom:1px solid var(--panel-border)">
        <strong>Terminal</strong>
        <span class="badge" :class="connected ? 'green' : 'red'">{{ connected ? 'connected' : 'disconnected' }}</span>
        <div style="flex:1"></div>
        <span class="muted" style="font-size:12px">root shell — click the window and type</span>
        <button class="btn sm" @click="clear">Clear</button>
      </div>
      <div
        class="term"
        ref="scrollEl"
        tabindex="0"
        @keydown="onKeydown"
        @click="termEl && termEl.focus()"
      >
        <pre ref="termEl" class="term-out">{{ output }}</pre>
      </div>
    </div>
  </div>
</template>

<style scoped>
.term {
  height: calc(100vh - 220px);
  min-height: 320px;
  overflow: auto;
  background: #101216;
  outline: none;
  cursor: text;
}

.term:focus {
  box-shadow: inset 0 0 0 1px var(--accent);
}

.term-out {
  margin: 0;
  padding: 12px;
  font-family: "SF Mono", Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.4;
  color: #d5e0d5;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>