<script setup>
import { computed, onMounted, ref } from 'vue'
import { get, post } from '../api.js'

const plugins = ref([])
const error = ref('')
const notice = ref('')
const loading = ref(true)
const installUrl = ref('')
const busy = ref('') // plugin file currently acting on

const installed = computed(() => plugins.value.filter((p) => p.installed && !p.inError))
const failed = computed(() => plugins.value.filter((p) => p.inError))
const unregistered = computed(() => plugins.value.filter((p) => !p.installed && !p.inError))

async function load() {
  loading.value = true
  try {
    const res = await get('/plugins')
    plugins.value = res?.plugins || []
    error.value = ''
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

onMounted(load)

async function install() {
  const url = installUrl.value.trim()
  if (!url) return
  busy.value = '__install'
  error.value = ''
  notice.value = ''
  try {
    const info = await post('/plugins/install', { url, force: true })
    notice.value = `Plugin "${info.name || info.file}" v${info.version} installed`
    installUrl.value = ''
    await load()
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = ''
  }
}

async function remove(p) {
  if (!confirm(`Remove plugin "${p.name || p.file}"?`)) return
  busy.value = p.file
  error.value = ''
  try {
    await post('/plugins/remove', { file: p.file })
    notice.value = `Plugin "${p.name || p.file}" removed`
    await load()
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = ''
  }
}

async function check(p) {
  busy.value = p.file
  error.value = ''
  try {
    const res = await post('/plugins/check', { file: p.file })
    if (res.update) {
      notice.value = `Update available for "${p.name || p.file}": ${res.installed} → ${res.latest}`
    } else {
      notice.value = `"${p.name || p.file}" is up to date (v${res.latest})`
    }
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = ''
  }
}

async function update(p) {
  busy.value = p.file
  error.value = ''
  try {
    const info = await post('/plugins/update', { file: p.file })
    notice.value = `Plugin "${info.name || info.file}" updated to v${info.version}`
    await load()
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = ''
  }
}

// Launch link for emhttp-style plugin pages: launch="Settings/Foo" maps to
// /plugins/<name>/Foo.page served by the emhttp-compatible static handler.
function launchUrl(p) {
  if (!p.launch) return ''
  const name = p.file.replace(/\.plg$/, '')
  const parts = p.launch.split('/')
  const page = parts[parts.length - 1]
  return `/plugins/${name}/${page}.page`
}
</script>

<template>
  <div>
    <div class="error-box" v-if="error">{{ error }}</div>
    <div class="ok-box" v-if="notice">{{ notice }}</div>

    <div class="panel">
      <div class="row" style="margin-bottom:12px">
        <h2 style="margin:0">Plugins</h2>
        <div style="flex:1"></div>
        <button class="btn sm" @click="load" :disabled="loading">Refresh</button>
      </div>
      <p class="muted" style="margin-top:0">
        Unraid-compatible plugin engine. Install from a .plg URL; plugins in
        <span class="mono">/boot/config/plugins</span> are installed automatically at boot,
        like Unraid's rc.local.
      </p>

      <form class="row" style="gap:8px;margin-bottom:16px" @submit.prevent="install">
        <input
          v-model="installUrl"
          style="flex:1"
          placeholder="https://example.com/mypkg.plg"
          :disabled="busy === '__install'"
        />
        <button class="btn" type="submit" :disabled="!installUrl.trim() || busy === '__install'">
          {{ busy === '__install' ? 'Installing…' : 'Install' }}
        </button>
      </form>

      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Plugin</th>
              <th>Author</th>
              <th>Version</th>
              <th>Status</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading"><td colspan="5" class="muted">Loading plugins…</td></tr>
            <tr v-else-if="!plugins.length"><td colspan="5" class="muted">No plugins installed.</td></tr>
            <tr v-for="p in plugins" :key="p.file">
              <td>
                <strong>{{ p.name || p.file.replace(/\.plg$/, '') }}</strong>
                <div class="muted mono" style="font-size:11px">{{ p.file }}</div>
              </td>
              <td>{{ p.author || '—' }}</td>
              <td class="mono">{{ p.version || '—' }}</td>
              <td>
                <span class="badge green" v-if="p.installed && !p.inError">installed</span>
                <span class="badge red" v-else-if="p.inError">install error</span>
                <span class="badge gray" v-else>not installed</span>
              </td>
              <td>
                <a
                  v-if="p.launch && launchUrl(p)"
                  class="btn sm"
                  :href="launchUrl(p)"
                  target="_blank"
                  rel="noopener"
                >Open</a>
                <template v-if="p.installed">
                  <button class="btn sm" @click="check(p)" :disabled="busy === p.file">Check</button>
                  <button class="btn sm" @click="update(p)" :disabled="busy === p.file">Update</button>
                  <button class="btn sm danger" @click="remove(p)" :disabled="busy === p.file">Remove</button>
                </template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="panel" v-if="failed.length">
      <h2>Install errors</h2>
      <p class="muted">These .plg files failed to install and were moved to <span class="mono">/boot/config/plugins-error</span>.</p>
      <ul>
        <li v-for="p in failed" :key="p.file">
          <span class="mono">{{ p.file }}</span>
          <span class="muted" v-if="p.version"> v{{ p.version }}</span>
          <button class="btn sm danger" style="margin-left:8px" @click="remove(p)" :disabled="busy === p.file">Discard</button>
        </li>
      </ul>
    </div>
  </div>
</template>