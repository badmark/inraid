<script setup>
import { onMounted, ref } from 'vue'
import { del, get, post, put } from '../api.js'

const users = ref([])
const error = ref('')
const notice = ref('')
const loading = ref(true)

const emptyForm = () => ({ username: '', password: '', uid: '', groups: 'users', smb: true, shell: '/bin/bash', comment: '' })
const form = ref(emptyForm())
const editing = ref(false)

async function load() {
  loading.value = true
  try {
    users.value = (await get('/users')) || []
    error.value = ''
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}

onMounted(load)

function startEdit(u) {
  editing.value = true
  form.value = {
    username: u.username,
    password: '',
    uid: u.uid ?? '',
    groups: (u.groups || []).join(','),
    smb: !!u.smb,
    shell: u.shell || '/bin/bash',
    comment: u.comment || '',
  }
}

function resetForm() {
  editing.value = false
  form.value = emptyForm()
}

async function submit() {
  error.value = ''
  const groups = String(form.value.groups || '').split(',').map((s) => s.trim()).filter(Boolean)
  const body = {
    username: form.value.username,
    groups,
    smb: form.value.smb,
    shell: form.value.shell,
    comment: form.value.comment,
  }
  if (form.value.uid !== '' && form.value.uid != null) body.uid = parseInt(form.value.uid, 10)
  if (form.value.password) body.password = form.value.password
  try {
    if (editing.value) {
      await put('/users/' + encodeURIComponent(form.value.username), body)
      notice.value = `User "${form.value.username}" updated`
    } else {
      if (!form.value.password) { error.value = 'Password is required'; return }
      await post('/users', body)
      notice.value = `User "${form.value.username}" created`
    }
    resetForm()
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function remove(u) {
  if (!confirm(`Delete user "${u.username}"?`)) return
  try {
    await del('/users/' + encodeURIComponent(u.username))
    notice.value = `User "${u.username}" deleted`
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
      <div class="row" style="margin-bottom:12px">
        <h2 style="margin:0">Users</h2>
        <div style="flex:1"></div>
        <button class="btn sm" v-if="editing" @click="resetForm">Cancel edit</button>
      </div>
      <div class="table-scroll">
        <table class="data">
          <thead>
            <tr>
              <th>Username</th>
              <th>UID</th>
              <th>GID</th>
              <th>Groups</th>
              <th>SMB</th>
              <th>Home</th>
              <th>Shell</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading"><td colspan="8" class="muted">Loading users…</td></tr>
            <tr v-else-if="!users.length"><td colspan="8" class="muted">No users.</td></tr>
            <tr v-for="u in users" :key="u.username">
              <td><strong>{{ u.username }}</strong><span class="muted" v-if="u.comment"> — {{ u.comment }}</span></td>
              <td class="mono">{{ u.uid ?? '—' }}</td>
              <td class="mono">{{ u.gid ?? '—' }}</td>
              <td>{{ (u.groups || []).join(', ') || '—' }}</td>
              <td>
                <span class="badge" :class="u.smb ? 'green' : 'gray'">{{ u.smb ? 'yes' : 'no' }}</span>
              </td>
              <td class="mono" style="font-size:12px">{{ u.home || '—' }}</td>
              <td class="mono" style="font-size:12px">{{ u.shell || '—' }}</td>
              <td>
                <button class="btn sm" @click="startEdit(u)">Edit</button>
                <button class="btn sm danger" @click="remove(u)">Delete</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <div class="panel">
      <h2>{{ editing ? `Edit user "${form.username}"` : 'Add User' }}</h2>
      <form @submit.prevent="submit">
        <div class="grid-3">
          <div class="field">
            <label>Username *</label>
            <input v-model="form.username" :disabled="editing" required placeholder="mark" />
          </div>
          <div class="field">
            <label>{{ editing ? 'New password (leave blank to keep)' : 'Password *' }}</label>
            <input v-model="form.password" type="password" :required="!editing" placeholder="••••••••" />
          </div>
          <div class="field">
            <label>Groups <span class="muted">(comma-sep)</span></label>
            <input v-model="form.groups" placeholder="users,dockers" />
          </div>
          <div class="field">
            <label>UID <span class="muted">(optional)</span></label>
            <input v-model="form.uid" type="number" placeholder="auto" />
          </div>
          <div class="field">
            <label>Shell</label>
            <input v-model="form.shell" placeholder="/bin/bash" />
          </div>
          <div class="field">
            <label>Comment</label>
            <input v-model="form.comment" placeholder="optional" />
          </div>
        </div>
        <div class="row" style="margin-bottom:12px">
          <span class="checkbox-row"><input type="checkbox" id="f-smb2" v-model="form.smb" /><label for="f-smb2">SMB access</label></span>
        </div>
        <button class="btn primary" type="submit">{{ editing ? 'Save changes' : 'Add user' }}</button>
      </form>
    </div>
  </div>
</template>