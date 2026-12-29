<script setup>
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { login } from '../api.js'

const router = useRouter()
const username = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)

async function submit() {
  error.value = ''
  busy.value = true
  try {
    await login(username.value, password.value)
    const next = new URLSearchParams(location.search).get('next') || '/'
    router.replace(next)
  } catch (e) {
    error.value = e.message || 'Login failed'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="login-wrap">
    <form class="login-card" @submit.prevent="submit">
      <h1>Inraid</h1>
      <p>Sign in to continue</p>
      <div class="error-box" v-if="error">{{ error }}</div>
      <div class="field">
        <label for="u">Username</label>
        <input id="u" v-model="username" autocomplete="username" autofocus />
      </div>
      <div class="field">
        <label for="p">Password</label>
        <input id="p" v-model="password" type="password" autocomplete="current-password" />
      </div>
      <button class="btn primary" style="width:100%" type="submit" :disabled="busy">
        {{ busy ? 'Signing in…' : 'Sign in' }}
      </button>
    </form>
  </div>
</template>