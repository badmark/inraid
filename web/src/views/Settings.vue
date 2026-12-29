<script setup>
import { onMounted, ref } from 'vue'
import { api, get, post, put } from '../api.js'
import { fmtBytes } from '../format.js'

const tab = ref('disks')
const error = ref('')
const notice = ref('')

// Disk settings
const array = ref(null)
const fsOptions = ['xfs', 'btrfs', 'ext4', 'zfs', 'unassigned']
const diskEdits = ref({}) // slot -> {device, fsType, comment}

// Identification
const settings = ref(null)
const idForm = ref({ hostname: '', domain: '', workgroup: '', description: '' })

// Flash
const flashInfo = ref(null)

async function loadAll() {
  error.value = ''
  try {
    const [a, s, f] = await Promise.all([
      get('/array').catch(() => null),
      get('/settings').catch(() => null),
      get('/flash/info').catch(() => null),
    ])
    array.value = a
    settings.value = s
    flashInfo.value = f
    // Seed per-slot edit state from current array data.
    const edits = {}
    for (const d of a?.disks || []) {
      edits[d.slot] = {
        device: d.device || '',
        fsType: d.fsType || 'xfs',
        comment: d.comment || '',
      }
    }
    diskEdits.value = edits
    if (s) {
      idForm.value = {
        hostname: s.hostname || s.HOSTNAME || '',
        domain: s.domain || '',
        workgroup: s.workgroup || s.WORKGROUP || '',
        description: s.description || '',
      }
    }
  } catch (e) {
    error.value = e.message
  }
}

onMounted(loadAll)

function editFor(slot) {
  if (!diskEdits.value[slot]) diskEdits.value[slot] = { device: '', fsType: 'xfs', comment: '' }
  return diskEdits.value[slot]
}

async function assignDevice(slot) {
  const e = editFor(slot)
  if (!e.device) { error.value = 'Device path is required'; return }
  try {
    await post('/array/assign', { slot, device: e.device, comment: e.comment })
    notice.value = `Assigned ${e.device} to slot ${slot}`
    await loadAll()
  } catch (err) { error.value = err.message }
}

async function formatDisk(slot) {
  const e = editFor(slot)
  if (!confirm(`Format slot ${slot} as ${e.fsType}? All data on the disk will be destroyed.`)) return
  try {
    await post('/array/format', { slot, fsType: e.fsType })
    notice.value = `Format of slot ${slot} started`
    await loadAll()
  } catch (err) { error.value = err.message }
}

async function saveComment(slot) {
  const e = editFor(slot)
  try {
    await post('/array/assign', { slot, device: e.device, comment: e.comment })
    notice.value = `Comment saved for slot ${slot}`
  } catch (err) { error.value = err.message }
}

async function saveIdentification() {
  try {
    const merged = { ...(settings.value || {}) }
    merged.hostname = idForm.value.hostname
    merged.domain = idForm.value.domain
    merged.workgroup = idForm.value.workgroup
    merged.description = idForm.value.description
    await put('/settings', merged)
    notice.value = 'Identification saved'
  } catch (err) { error.value = err.message }
}

function downloadBackup() {
  // Streamed tar.gz with the session cookie; let the browser handle the download.
  window.location.href = '/api/v1/flash/backup'
}
</script>

<template>
  <div>
    <div class="error-box" v-if="error">{{ error }}</div>
    <div class="ok-box" v-if="notice">{{ notice }}</div>

    <div class="tabs">
      <button class="tab" :class="{ active: tab === 'disks' }" @click="tab = 'disks'">Disk Settings</button>
      <button class="tab" :class="{ active: tab === 'id' }" @click="tab = 'id'">Identification</button>
      <button class="tab" :class="{ active: tab === 'flash' }" @click="tab = 'flash'">Flash</button>
    </div>

    <!-- Disk Settings -->
    <div class="panel" v-if="tab === 'disks'">
      <h2>Disk Settings</h2>
      <p class="muted" style="margin-top:0">Assign devices to slots, choose a filesystem, and format disks. Unassigned disks appear in the array as NEW until assigned.</p>
      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Slot</th>
              <th>Current device</th>
              <th>Assign device</th>
              <th>Filesystem</th>
              <th>Comment</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!array">
              <td colspan="6" class="muted">Loading…</td>
            </tr>
            <template v-else>
              <tr v-if="array.parity">
                <td><span class="badge blue">P{{ array.parity.slot }}</span> parity</td>
                <td class="mono">{{ array.parity.device }}</td>
                <td><input v-model="editFor(array.parity.slot).device" placeholder="/dev/sdX" style="width:130px" /></td>
                <td>
                  <select v-model="editFor(array.parity.slot).fsType">
                    <option v-for="fs in fsOptions" :key="fs" :value="fs">{{ fs }}</option>
                  </select>
                </td>
                <td><input v-model="editFor(array.parity.slot).comment" style="width:140px" /></td>
                <td>
                  <button class="btn sm primary" @click="assignDevice(array.parity.slot)">Assign</button>
                  <button class="btn sm danger" @click="formatDisk(array.parity.slot)">Format</button>
                  <button class="btn sm" @click="saveComment(array.parity.slot)">Save comment</button>
                </td>
              </tr>
              <tr v-for="d in array.disks" :key="d.slot">
                <td>
                  <span class="badge" :class="d.parity ? 'blue' : d.cache ? 'yellow' : 'gray'">Slot {{ d.slot }}</span>
                  <span class="muted" v-if="d.parity"> parity</span>
                  <span class="muted" v-if="d.cache"> cache</span>
                </td>
                <td class="mono">{{ d.device || '—' }}</td>
                <td><input v-model="editFor(d.slot).device" :placeholder="d.device || '/dev/sdX'" style="width:130px" /></td>
                <td>
                  <select v-model="editFor(d.slot).fsType">
                    <option v-for="fs in fsOptions" :key="fs" :value="fs">{{ fs }}</option>
                  </select>
                </td>
                <td><input v-model="editFor(d.slot).comment" placeholder="optional" style="width:140px" /></td>
                <td>
                  <button class="btn sm primary" @click="assignDevice(d.slot)">Assign</button>
                  <button class="btn sm danger" @click="formatDisk(d.slot)">Format</button>
                  <button class="btn sm" @click="saveComment(d.slot)">Save comment</button>
                </td>
              </tr>
            </template>
          </tbody>
        </table>
      </div>
    </div>

    <!-- Identification -->
    <div class="panel" v-if="tab === 'id'">
      <h2>Identification</h2>
      <div class="grid-2" style="max-width:640px">
        <div class="field">
          <label>Hostname</label>
          <input v-model="idForm.hostname" placeholder="Tower" />
        </div>
        <div class="field">
          <label>Domain</label>
          <input v-model="idForm.domain" placeholder="local" />
        </div>
        <div class="field">
          <label>Workgroup</label>
          <input v-model="idForm.workgroup" placeholder="WORKGROUP" />
        </div>
        <div class="field">
          <label>Description</label>
          <input v-model="idForm.description" placeholder="My Inraid server" />
        </div>
      </div>
      <button class="btn primary" @click="saveIdentification">Save</button>
    </div>

    <!-- Flash -->
    <div class="panel" v-if="tab === 'flash'">
      <h2>Flash Device</h2>
      <div v-if="!flashInfo" class="muted">Loading flash info…</div>
      <div v-else>
        <table class="data" style="max-width:520px">
          <tbody>
            <tr><td class="muted">Device</td><td class="mono">{{ flashInfo.device }}</td></tr>
            <tr><td class="muted">Label</td><td>{{ flashInfo.label || '—' }}</td></tr>
            <tr><td class="muted">Version</td><td>{{ flashInfo.version || '—' }}</td></tr>
            <tr><td class="muted">Size</td><td>{{ fmtBytes(flashInfo.size) }}</td></tr>
            <tr><td class="muted">Used</td><td>{{ fmtBytes(flashInfo.used) }}</td></tr>
            <tr><td class="muted">Free</td><td>{{ fmtBytes(flashInfo.free) }}</td></tr>
          </tbody>
        </table>
        <div style="margin-top:14px">
          <button class="btn primary" @click="downloadBackup">Download flash backup</button>
          <span class="muted" style="margin-left:10px">Downloads /boot/config as a tar.gz archive.</span>
        </div>
      </div>
    </div>
  </div>
</template>