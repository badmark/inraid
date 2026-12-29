<script setup>
import { onMounted, ref } from 'vue'
import { del, get, post, put } from '../api.js'
import { fmtBytes } from '../format.js'

const shares = ref([])
const error = ref('')
const notice = ref('')
const loading = ref(true)

const emptyForm = () => ({
  name: '',
  disk: 'auto',
  smb: true,
  nfs: true,
  export: '*',
  comment: '',
  cache: false,
})
const form = ref(emptyForm())
const editing = ref(false)
const originalName = ref('')

async function load() {
  loading.value = true
  try {
    shares.value = (await get('/shares')) || []
    error.value = ''
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

onMounted(load)

function startEdit(s) {
  editing.value = true
  originalName.value = s.name
  form.value = {
    name: s.name,
    disk: s.disk || 'auto',
    smb: !!s.smb,
    nfs: !!s.nfs,
    export: s.export || '*',
    comment: s.comment || '',
    cache: !!s.cache,
  }
}

function resetForm() {
  editing.value = false
  originalName.value = ''
  form.value = emptyForm()
}

async function submit() {
  error.value = ''
  try {
    if (editing.value) {
      await put('/shares/' + encodeURIComponent(originalName.value), form.value)
      notice.value = `Share "${form.value.name}" updated`
    } else {
      await post('/shares', form.value)
      notice.value = `Share "${form.value.name}" created`
    }
    resetForm()
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function remove(s) {
  if (!confirm(`Delete share "${s.name}"? This does not delete the data.`)) return
  try {
    await del('/shares/' + encodeURIComponent(s.name))
    notice.value = `Share "${s.name}" deleted`
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function toggle(s, field) {
  try {
    await put('/shares/' + encodeURIComponent(s.name), { ...s, [field]: !s[field] })
    await load()
  } catch (e) {
    error.value = e.message
  }
}

function usedPct(s) {
  if (!s.size) return 0
  return Math.min(100, (s.used / s.size) * 100)
}
</script>

<template>
  <div>
    <div class="error-box" v-if="error">{{ error }}</div>
    <div class="ok-box" v-if="notice">{{ notice }}</div>

    <div class="panel">
      <div class="row" style="margin-bottom:12px">
        <h2 style="margin:0">Shares</h2>
        <div style="flex:1"></div>
        <button class="btn sm" v-if="editing" @click="resetForm">Cancel edit</button>
      </div>
      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Name</th>
              <th>Disk</th>
              <th>SMB</th>
              <th>NFS</th>
              <th style="min-width:160px">Usage</th>
              <th>Comment</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading"><td colspan="7" class="muted">Loading shares…</td></tr>
            <tr v-else-if="!shares.length"><td colspan="7" class="muted">No shares defined.</td></tr>
            <tr v-for="s in shares" :key="s.name">
              <td><strong>{{ s.name }}</strong></td>
              <td class="mono">{{ s.disk || 'auto' }}</td>
              <td>
                <label class="checkbox-row" style="margin:0">
                  <input type="checkbox" :checked="s.smb" @change="toggle(s, 'smb')" />
                </label>
              </td>
              <td>
                <label class="checkbox-row" style="margin:0">
                  <input type="checkbox" :checked="s.nfs" @change="toggle(s, 'nfs')" />
                </label>
              </td>
              <td>
                <div class="bar-track">
                  <div class="bar-fill" :style="{ width: usedPct(s) + '%' }"></div>
                </div>
                <span class="muted" style="font-size:11px">{{ fmtBytes(s.used) }} / {{ fmtBytes(s.size) }}</span>
              </td>
              <td class="muted">{{ s.comment || '—' }}</td>
              <td>
                <button class="btn sm" @click="startEdit(s)">Edit</button>
                <button class="btn sm danger" @click="remove(s)">Delete</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="panel">
      <h2>{{ editing ? `Edit share "${originalName}"` : 'Add Share' }}</h2>
      <form @submit.prevent="submit">
        <div class="grid-3">
          <div class="field">
            <label>Name *</label>
            <input v-model="form.name" :disabled="editing" required placeholder="data" />
          </div>
          <div class="field">
            <label>Disk</label>
            <select v-model="form.disk">
              <option value="auto">auto</option>
              <option value="cache">cache</option>
              <option value="unassigned">unassigned</option>
            </select>
          </div>
          <div class="field">
            <label>Export path</label>
            <input v-model="form.export" placeholder="*" />
          </div>
          <div class="field">
            <label>Comment</label>
            <input v-model="form.comment" placeholder="optional" />
          </div>
          <div class="field">
            <label style="display:inline">Options</label>
            <div class="row" style="margin-top:4px">
              <span class="checkbox-row"><input type="checkbox" id="f-smb" v-model="form.smb" /><label for="f-smb">SMB</label></span>
              <span class="checkbox-row"><input type="checkbox" id="f-nfs" v-model="form.nfs" /><label for="f-nfs">NFS</label></span>
              <span class="checkbox-row"><input type="checkbox" id="f-cache" v-model="form.cache" /><label for="f-cache">Cache</label></span>
            </div>
          </div>
        </div>
        <button class="btn primary" type="submit">{{ editing ? 'Save changes' : 'Add share' }}</button>
      </form>
    </div>
  </div>
</template>