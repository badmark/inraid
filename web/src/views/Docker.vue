<script setup>
import { onMounted, onUnmounted, ref } from 'vue'
import { del, get, post } from '../api.js'
import { onEvent } from '../events.js'
import { fmtBytes, fmtPct, fmtPorts } from '../format.js'

const containers = ref([])
const error = ref('')
const notice = ref('')
const loading = ref(true)
const busyIds = ref({}) // container id -> action in flight

let pollTimer = null
let unsubEvents = null

async function load() {
  try {
    containers.value = (await get('/docker/containers')) || []
    error.value = ''
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  await load()
  pollTimer = setInterval(load, 10000)
  unsubEvents = onEvent((msg) => {
    if (msg.event === 'docker.container') load()
  })
})

onUnmounted(() => {
  clearInterval(pollTimer)
  if (unsubEvents) unsubEvents()
})

async function action(c, verb) {
  busyIds.value = { ...busyIds.value, [c.id]: verb }
  try {
    await post(`/docker/containers/${encodeURIComponent(c.id)}/${verb}`)
    notice.value = `${verb} sent to ${c.name}`
    setTimeout(load, 500)
  } catch (e) {
    error.value = e.message
  } finally {
    const next = { ...busyIds.value }
    delete next[c.id]
    busyIds.value = next
  }
}

async function remove(c) {
  if (!confirm(`Remove container "${c.name}"?`)) return
  try {
    await del('/docker/containers/' + encodeURIComponent(c.id))
    notice.value = `Container "${c.name}" removed`
    await load()
  } catch (e) {
    error.value = e.message
  }
}

// --- Add container form ---
const form = ref(emptyForm())
function emptyForm() {
  return { name: '', image: '', portsText: '', volumesText: '', envText: '', network: 'bridge', privileged: false, restartPolicy: 'always' }
}

function parsePorts(text) {
  // "8080:80, 443:443/udp" or "8080:80"
  return text.split(',').map((s) => s.trim()).filter(Boolean).map((s) => {
    const [hostPart, contPart] = s.split(':')
    let proto = 'tcp'
    let container = contPart
    if (contPart && contPart.includes('/')) {
      const [c, p] = contPart.split('/')
      container = c
      proto = p
    }
    return { host: parseInt(hostPart, 10) || 0, container: parseInt(container, 10) || 0, proto }
  })
}

function parseVolumes(text) {
  return text.split(',').map((s) => s.trim()).filter(Boolean).map((s) => {
    const [host, container] = s.split(':')
    return { host: host.trim(), container: (container || '').trim() }
  })
}

function parseEnv(text) {
  const env = {}
  text.split(',').map((s) => s.trim()).filter(Boolean).forEach((kv) => {
    const i = kv.indexOf('=')
    if (i > 0) env[kv.slice(0, i).trim()] = kv.slice(i + 1).trim()
  })
  return env
}

async function submit() {
  error.value = ''
  try {
    await post('/docker/containers', {
      name: form.value.name,
      image: form.value.image,
      cmd: '',
      env: parseEnv(form.value.envText),
      ports: parsePorts(form.value.portsText),
      volumes: parseVolumes(form.value.volumesText),
      network: form.value.network,
      privileged: form.value.privileged,
      restartPolicy: form.value.restartPolicy,
    })
    notice.value = `Container "${form.value.name}" created`
    form.value = emptyForm()
    await load()
  } catch (e) {
    error.value = e.message
  }
}
</script>

<template>
  <div>
    <div class="error-box" v-if="error">{{ error }}</div>
    <div class="ok-box" v-if="notice">{{ notice }}</div>

    <div class="panel">
      <h2>Containers</h2>
      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Name</th>
              <th>Image</th>
              <th>State</th>
              <th>Status</th>
              <th>Ports</th>
              <th>CPU</th>
              <th>Memory</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading"><td colspan="8" class="muted">Loading containers…</td></tr>
            <tr v-else-if="!containers.length"><td colspan="8" class="muted">No containers.</td></tr>
            <tr v-for="c in containers" :key="c.id">
              <td><strong>{{ c.name }}</strong></td>
              <td class="mono" style="font-size:12px">{{ c.image }}</td>
              <td>
                <span class="badge" :class="c.state === 'running' ? 'green' : 'gray'">{{ c.state }}</span>
              </td>
              <td class="muted" style="font-size:12px">{{ c.status || '—' }}</td>
              <td class="mono" style="font-size:12px">{{ fmtPorts(c.ports) }}</td>
              <td>{{ c.stats ? fmtPct(c.stats.cpuPct) : '—' }}</td>
              <td>
                <span v-if="c.stats">{{ fmtBytes(c.stats.memUsed) }} <span class="muted">({{ fmtPct(c.stats.memPct, 0) }})</span></span>
                <span v-else class="muted">—</span>
              </td>
              <td style="white-space:nowrap">
                <template v-if="c.state === 'running'">
                  <button class="btn sm" @click="action(c, 'restart')" :disabled="busyIds[c.id]">Restart</button>
                  <button class="btn sm danger" @click="action(c, 'stop')" :disabled="busyIds[c.id]">Stop</button>
                </template>
                <template v-else>
                  <button class="btn sm success" @click="action(c, 'start')" :disabled="busyIds[c.id]">Start</button>
                </template>
                <button class="btn sm" @click="remove(c)">Remove</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="panel">
      <h2>Add Container</h2>
      <form @submit.prevent="submit">
        <div class="grid-3">
          <div class="field">
            <label>Name *</label>
            <input v-model="form.name" required placeholder="jellyfin" />
          </div>
          <div class="field">
            <label>Image *</label>
            <input v-model="form.image" required placeholder="linuxserver/jellyfin:latest" />
          </div>
          <div class="field">
            <label>Network</label>
            <input v-model="form.network" placeholder="bridge" />
          </div>
          <div class="field">
            <label>Ports <span class="muted">(host:container[/proto], comma-sep)</span></label>
            <input v-model="form.portsText" placeholder="8096:8096, 8920:8920" />
          </div>
          <div class="field">
            <label>Volumes <span class="muted">(host:container, comma-sep)</span></label>
            <input v-model="form.volumesText" placeholder="/mnt/user/appdata/jellyfin:/config" />
          </div>
          <div class="field">
            <label>Environment <span class="muted">(K=V, comma-sep)</span></label>
            <input v-model="form.envText" placeholder="PGID=1000,TZ=UTC" />
          </div>
        </div>
        <div class="row" style="margin-bottom:12px">
          <span class="checkbox-row"><input type="checkbox" id="f-priv" v-model="form.privileged" /><label for="f-priv">Privileged</label></span>
          <div class="field" style="margin:0">
            <label style="display:inline;margin-right:6px">Restart policy</label>
            <select v-model="form.restartPolicy">
              <option value="always">always</option>
              <option value="unless-stopped">unless-stopped</option>
              <option value="no">no</option>
            </select>
          </div>
        </div>
        <button class="btn primary" type="submit">Add container</button>
      </form>
    </div>
  </div>
</template>