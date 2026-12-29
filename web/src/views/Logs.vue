<script setup>
import { onMounted, ref } from 'vue'
import { get } from '../api.js'

const tab = ref('syslog')
const lines = ref([])
const error = ref('')
const loading = ref(false)
const lastLoaded = ref(null)

const LINES = 500

async function fetchLogs() {
  loading.value = true
  error.value = ''
  try {
    const path = tab.value === 'syslog'
      ? `/logs/syslog?lines=${LINES}`
      : `/logs/dmesg?lines=${LINES}`
    const res = await get(path)
    lines.value = (res && res.lines) || []
    lastLoaded.value = new Date()
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

onMounted(fetchLogs)

function switchTab(t) {
  if (tab.value === t) return
  tab.value = t
  fetchLogs()
}
</script>

<template>
  <div>
    <div class="error-box" v-if="error">{{ error }}</div>

    <div class="panel">
      <div class="row" style="margin-bottom:12px">
        <div class="tabs" style="margin:0;border:none">
          <button class="tab" :class="{ active: tab === 'syslog' }" @click="switchTab('syslog')">Syslog</button>
          <button class="tab" :class="{ active: tab === 'dmesg' }" @click="switchTab('dmesg')">Dmesg</button>
        </div>
        <div style="flex:1"></div>
        <span class="muted" style="font-size:12px" v-if="lastLoaded">Last updated {{ lastLoaded.toLocaleTimeString() }}</span>
        <button class="btn sm primary" @click="fetchLogs" :disabled="loading">{{ loading ? 'Loading…' : 'Refresh' }}</button>
      </div>
      <pre class="log-block">{{ lines.length ? lines.join('\n') : (loading ? 'Loading…' : 'No log lines.') }}</pre>
    </div>
  </div>
</template>

<style scoped>
.log-block {
  background: #14161a;
  border: 1px solid var(--panel-border);
  border-radius: var(--radius);
  padding: 12px;
  margin: 0;
  font-family: "SF Mono", Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.5;
  color: #c9ced6;
  white-space: pre-wrap;
  word-break: break-all;
  max-height: calc(100vh - 260px);
  overflow: auto;
}
</style>