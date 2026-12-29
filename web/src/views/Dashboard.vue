<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api, get, post } from '../api.js'
import { onEvent } from '../events.js'
import { fmtBytes, fmtPct, fmtSpeed, fmtTemp, fmtUptime, tempClass } from '../format.js'

const array = ref(null)
const operation = ref(null)
const stats = ref(null)
const info = ref(null)
const error = ref('')
const busy = ref(false)

let statsTimer = null
let arrayTimer = null
let opTimer = null
let unsubEvents = null

async function loadArray() {
  try {
    array.value = await get('/array')
    error.value = ''
  } catch (e) {
    error.value = e.message
  }
}

async function loadStats() {
  try {
    stats.value = await get('/system/stats')
  } catch (_) { /* transient */ }
}

async function loadOperation() {
  try {
    operation.value = await api('/array/operation')
  } catch (_) { /* transient */ }
}

async function loadInfo() {
  try {
    info.value = await get('/system/info')
  } catch (_) { /* transient */ }
}

onMounted(async () => {
  await Promise.all([loadArray(), loadStats(), loadOperation(), loadInfo()])
  statsTimer = setInterval(loadStats, 5000)
  arrayTimer = setInterval(loadArray, 15000)
  opTimer = setInterval(loadOperation, 2000)
  unsubEvents = onEvent((msg) => {
    if (msg.event && msg.event.startsWith('array')) loadArray()
    if (msg.event && msg.event.startsWith('operation')) loadOperation()
    if (msg.event === 'system.stats') loadStats()
  })
})

onUnmounted(() => {
  clearInterval(statsTimer)
  clearInterval(arrayTimer)
  clearInterval(opTimer)
  if (unsubEvents) unsubEvents()
})

const arrayState = computed(() => array.value?.state || 'UNKNOWN')
const isStarted = computed(() => arrayState.value === 'STARTED')
const totals = computed(() => array.value?.totals || { used: 0, free: 0, size: 0 })
const usedPct = computed(() => {
  const t = totals.value
  if (!t.size) return 0
  return Math.min(100, (t.used / t.size) * 100)
})
const parityCount = computed(() => (array.value?.parity ? 1 : 0))
const dataDisks = computed(() => (array.value?.disks || []).filter((d) => !d.parity))

function diskClass(d) {
  if (d.parity) return 'badge blue'
  if (d.cache) return 'badge yellow'
  return 'badge gray'
}

function statusBadgeClass(status) {
  switch (status) {
    case 'MOUNTED': return 'green'
    case 'UNMOUNTED': case 'NEW': return 'gray'
    case 'SPINDOWN': return 'gray'
    case 'FORMATTING': case 'REBUILDING': return 'orange'
    default: return 'red'
  }
}

async function toggleArray() {
  const stopping = isStarted.value
  const msg = stopping
    ? 'Stop the array? All shares will be unavailable.'
    : 'Start the array?'
  if (!confirm(msg)) return
  busy.value = true
  try {
    await post(stopping ? '/array/stop' : '/array/start')
    await loadArray()
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

async function spindown(slot) {
  if (!confirm(`Spin down disk in slot ${slot}?`)) return
  try {
    await post('/array/spindown', { slot })
    await loadArray()
  } catch (e) {
    error.value = e.message
  }
}

async function identify(slot) {
  try {
    await post('/array/identify', { slot })
  } catch (e) {
    error.value = e.message
  }
}

async function cancelOperation() {
  if (!confirm('Cancel the current array operation?')) return
  try {
    await post('/array/operation/cancel')
    operation.value = null
    await loadArray()
  } catch (e) {
    error.value = e.message
  }
}

function gaugeRing(pct) {
  const p = Math.max(0, Math.min(100, pct || 0))
  const color = p > 85 ? 'var(--red)' : p > 60 ? 'var(--orange)' : 'var(--accent)'
  return `conic-gradient(${color} ${p * 3.6}deg, #3d434d ${p * 3.6}deg)`
}
</script>

<template>
  <div>
    <div class="error-box" v-if="error">{{ error }}</div>

    <!-- Array banner -->
    <div class="array-banner" :class="isStarted ? 'started' : 'stopped'">
      <span class="state-dot"></span>
      <div>
        <div class="state-text">Array {{ arrayState }}</div>
        <div class="muted" style="font-size:12px">
          {{ parityCount }} parity · {{ dataDisks.length }} data disk{{ dataDisks.length === 1 ? '' : 's' }}
          <span v-if="array?.lastSync"> · last sync {{ new Date(array.lastSync * 1000).toLocaleString() }}</span>
        </div>
      </div>
      <div class="banner-spacer"></div>
      <button class="btn" :class="isStarted ? 'danger' : 'success'" @click="toggleArray" :disabled="busy">
        {{ isStarted ? 'Stop Array' : 'Start Array' }}
      </button>
    </div>

    <!-- Gauges -->
    <div class="gauge-row" style="margin-bottom:16px">
      <div class="gauge">
        <div class="g-label">CPU Load</div>
        <div class="ring" :style="{ background: gaugeRing(stats?.cpu) }">
          <div class="ring-inner">{{ stats ? fmtPct(stats.cpu, 0) : '—' }}</div>
        </div>
        <div class="g-sub" v-if="info?.cpu">{{ info.cpu.model }}</div>
      </div>
      <div class="gauge">
        <div class="g-label">Memory</div>
        <div class="ring" :style="{ background: gaugeRing(stats ? (stats.mem) : null) }">
          <div class="ring-inner">{{ stats ? fmtPct(stats.mem, 0) : '—' }}</div>
        </div>
        <div class="g-sub" v-if="info?.memory">{{ fmtBytes(info.memory.used) }} / {{ fmtBytes(info.memory.total) }}</div>
      </div>
      <div class="gauge">
        <div class="g-label">Network</div>
        <div class="g-value" style="color:var(--green)">↓ {{ stats ? fmtSpeed(stats.netRx) : '—' }}</div>
        <div class="g-value" style="color:var(--accent)">↑ {{ stats ? fmtSpeed(stats.netTx) : '—' }}</div>
        <div class="g-sub">rx / tx</div>
      </div>
      <div class="gauge">
        <div class="g-label">Disk I/O</div>
        <div class="g-value" style="color:var(--orange)">R {{ stats ? fmtSpeed(stats.diskRead) : '—' }}</div>
        <div class="g-value" style="color:var(--yellow)">W {{ stats ? fmtSpeed(stats.diskWrite) : '—' }}</div>
        <div class="g-sub">read / write</div>
      </div>
      <div class="gauge">
        <div class="g-label">Uptime</div>
        <div class="g-value">{{ fmtUptime(stats?.uptime ?? info?.uptime) }}</div>
        <div class="g-sub" v-if="info?.kernel">{{ info.kernel }}</div>
      </div>
    </div>

    <!-- Active operation -->
    <div class="panel" v-if="operation">
      <h2>Array Operation — {{ operation.type }}</h2>
      <div class="row" style="margin-bottom:10px">
        <span class="badge" :class="operation.state === 'RUNNING' ? 'blue' : operation.state === 'DONE' ? 'green' : operation.state === 'FAILED' ? 'red' : 'gray'">
          {{ operation.state }}
        </span>
        <span class="muted">Speed: <strong style="color:var(--text)">{{ operation.speedMBs ? operation.speedMBs.toFixed(1) + ' MB/s' : '—' }}</strong></span>
        <span class="muted">Mismatches: <strong :style="{ color: operation.mismatches ? 'var(--red)' : 'var(--text)' }">{{ operation.mismatches }}</strong></span>
        <span class="muted" v-if="operation.elapsed">Elapsed: {{ fmtUptime(operation.elapsed) }}</span>
        <span class="muted" v-if="operation.slot !== undefined && operation.slot !== null && operation.slot !== 0">Slot: {{ operation.slot }}</span>
        <span class="muted" v-if="operation.error" style="color:var(--red)">{{ operation.error }}</span>
      </div>
      <div class="bar-track" style="height:16px">
        <div class="bar-fill" :style="{ width: (operation.progress || 0) + '%', background: 'var(--accent)' }"></div>
      </div>
      <div class="row" style="margin-top:8px">
        <span class="muted">{{ (operation.progress || 0).toFixed(1) }}% complete</span>
        <div class="banner-spacer" style="flex:1"></div>
        <button class="btn danger" @click="cancelOperation" v-if="operation.state === 'RUNNING' || operation.state === 'PAUSED'">Cancel</button>
      </div>
    </div>

    <!-- Capacity -->
    <div class="panel">
      <h2>Capacity</h2>
      <div class="cap-bar">
        <div class="cap-used" :style="{ width: usedPct + '%' }"></div>
        <div class="cap-free" style="flex:1"></div>
      </div>
      <div class="row" style="margin-top:8px">
        <span><strong style="color:var(--accent)">{{ fmtBytes(totals.used) }}</strong> <span class="muted">used</span></span>
        <span><strong>{{ fmtBytes(totals.free) }}</strong> <span class="muted">free</span></span>
        <span><strong>{{ fmtBytes(totals.size) }}</strong> <span class="muted">total</span></span>
      </div>
    </div>

    <!-- Disks -->
    <div class="panel">
      <h2>Disks</h2>
      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Slot</th>
              <th>Device</th>
              <th>Model</th>
              <th>Temp</th>
              <th>Size</th>
              <th style="min-width:160px">Used</th>
              <th>FS</th>
              <th>Status</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!array">
              <td colspan="9" class="muted">Loading array…</td>
            </tr>
            <template v-else>
              <tr v-if="array.parity">
                <td><span class="badge blue">Parity</span></td>
                <td class="mono">{{ array.parity.device }}</td>
                <td>{{ array.parity.model || '—' }}</td>
                <td :class="tempClass(array.parity.temp)">{{ fmtTemp(array.parity.temp) }}</td>
                <td>{{ fmtBytes(array.parity.size) }}</td>
                <td>
                  <div class="bar-track">
                    <div class="bar-fill" :style="{ width: (array.parity.size ? (array.parity.used / array.parity.size) * 100 : 0) + '%' }"></div>
                  </div>
                  <span class="muted" style="font-size:11px">{{ fmtBytes(array.parity.used) }} used</span>
                </td>
                <td class="mono">{{ array.parity.fsType || '—' }}</td>
                <td><span class="badge" :class="statusBadgeClass(array.parity.status)">{{ array.parity.status }}</span></td>
                <td><button class="btn sm" @click="identify(array.parity.slot)">ID</button></td>
              </tr>
              <tr v-for="d in dataDisks" :key="d.slot">
                <td>{{ d.slot }}</td>
                <td class="mono">{{ d.device }} <button class="btn sm" style="margin-left:6px" @click="identify(d.slot)" title="Identify">ID</button></td>
                <td>{{ d.model || '—' }}<div class="muted" style="font-size:11px" v-if="d.comment">{{ d.comment }}</div></td>
                <td :class="tempClass(d.temp)">{{ fmtTemp(d.temp) }}</td>
                <td>{{ fmtBytes(d.size) }}</td>
                <td>
                  <div class="bar-track">
                    <div class="bar-fill" :class="d.size && d.used / d.size > 0.9 ? 'orange' : ''" :style="{ width: (d.size ? (d.used / d.size) * 100 : 0) + '%' }"></div>
                  </div>
                  <span class="muted" style="font-size:11px">{{ fmtBytes(d.used) }} used · {{ fmtBytes(d.free) }} free</span>
                </td>
                <td class="mono">{{ d.fsType || '—' }}</td>
                <td><span class="badge" :class="statusBadgeClass(d.status)">{{ d.status }}</span></td>
                <td><button class="btn sm" @click="spindown(d.slot)" :disabled="d.spunDown">Spin down</button></td>
              </tr>
            </template>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>