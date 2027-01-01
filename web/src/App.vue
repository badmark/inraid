<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { auth, checkAuth, get, logout } from './api.js'
import { onEvent } from './events.js'

const route = useRoute()
const router = useRouter()

const isLogin = computed(() => route.name === 'login')
const systemInfo = ref(null)
const menuOpen = ref(false)

const navItems = [
  { to: '/', label: 'Main', icon: 'M10 20v-6h4v6h5v-8h3L12 3 2 12h3v8z' },
  { to: '/settings', label: 'Settings', icon: 'M19.14 12.94c.04-.3.06-.61.06-.94 0-.32-.02-.64-.07-.94l2.03-1.58a.49.49 0 0 0 .12-.61l-1.92-3.32a.488.488 0 0 0-.59-.22l-2.39.96c-.5-.38-1.03-.7-1.62-.94l-.36-2.54a.484.484 0 0 0-.48-.41h-3.84c-.24 0-.43.17-.47.41l-.36 2.54c-.59.24-1.13.57-1.62.94l-2.39-.96c-.22-.08-.47 0-.59.22L2.74 8.87c-.12.21-.08.47.12.61l2.03 1.58c-.05.3-.09.63-.09.94s.02.64.07.94l-2.03 1.58a.49.49 0 0 0-.12.61l1.92 3.32c.12.22.37.29.59.22l2.39-.96c.5.38 1.03.7 1.62.94l.36 2.54c.05.24.24.41.48.41h3.84c.24 0 .44-.17.47-.41l.36-2.54c.59-.24 1.13-.56 1.62-.94l2.39.96c.22.08.47 0 .59-.22l1.92-3.32c.12-.22.07-.47-.12-.61l-2.01-1.58zM12 15.6A3.61 3.61 0 0 1 8.4 12c0-1.98 1.62-3.6 3.6-3.6s3.6 1.62 3.6 3.6-1.62 3.6-3.6 3.6z' },
  { to: '/shares', label: 'Shares', icon: 'M20 6h-8l-2-2H4c-1.1 0-1.99.9-1.99 2L2 18c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V8c0-1.1-.9-2-2-2z' },
  { to: '/docker', label: 'Docker', icon: 'M22 12c0-1.1-.9-2-2-2h-1V7c0-1.1-.9-2-2-2h-3V3h-2v2H9V3H7v2H4c-1.1 0-2 .9-2 2v3H1v2h1v3c0 1.1.9 2 2 2h3v2h2v-2h3v2h2v-2h3c1.1 0 2-.9 2-2v-3h1c1.1 0 2-.9 2-2zM5 10h2v3H5v-3zm4 0h2v3H9v-3zm4 0h2v3h-2v-3zm4 0h2v3h-2v-3z' },
  { to: '/users', label: 'Users', icon: 'M16 11c1.66 0 2.99-1.34 2.99-3S17.66 5 16 5c-1.66 0-3 1.34-3 3s1.34 3 3 3zm-8 0c1.66 0 2.99-1.34 2.99-3S9.66 5 8 5C6.34 5 5 6.34 5 8s1.34 3 3 3zm0 2c-2.33 0-7 1.17-7 3.5V19h14v-2.5c0-2.33-4.67-3.5-7-3.5zm8 0c-.29 0-.62.02-.97.05 1.16.84 1.97 1.97 1.97 3.45V19h6v-2.5c0-2.33-4.67-3.5-7-3.5z' },
  { to: '/plugins', label: 'Plugins', icon: 'M20.5 11H19V7c0-1.1-.9-2-2-2h-4V3.5C13 2.12 11.88 1 10.5 1S8 2.12 8 3.5V5H4c-1.1 0-1.99.9-1.99 2v3.8H3.5c1.49 0 2.7 1.21 2.7 2.7s-1.21 2.7-2.7 2.7H2V20c0 1.1.9 2 2 2h3.8v-1.5c0-1.49 1.21-2.7 2.7-2.7 1.49 0 2.7 1.21 2.7 2.7V22H17c1.1 0 2-.9 2-2v-4h1.5c1.38 0 2.5-1.12 2.5-2.5S21.88 11 20.5 11z' },
  { to: '/logs', label: 'Logs', icon: 'M20 2H4c-1.1 0-2 .9-2 2v16c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V4c0-1.1-.9-2-2-2zm-2 14H6v-2h12v2zm0-4H6v-2h12v2zm0-4H6V6h12v2z' },
  { to: '/terminal', label: 'Terminal', icon: 'M20 4H4c-1.1 0-2 .9-2 2v12c0 1.1.9 2 2 2h16c1.1 0 2-.9 2-2V6c0-1.1-.9-2-2-2zm0 14H4V8h16v10zM6.5 9.5l3 3-3 3 1 1 4-4-4-4-1 1zm5 6.5h5v1.5h-5V16z' },
]

async function loadInfo() {
  try {
    systemInfo.value = await get('/system/info')
  } catch (_) { /* not fatal */ }
}

onMounted(async () => {
  if (!isLogin.value && auth.loggedIn !== true) {
    const ok = await checkAuth()
    if (!ok && auth.loggedIn !== false) auth.loggedIn = false
    if (!isLogin.value && auth.loggedIn !== true) router.replace('/login')
  }
  loadInfo()
})

// Keep auth state fresh enough for the ws bus.
watch(auth, (a) => {
  if (a.loggedIn === true && !systemInfo.value) loadInfo()
})

// Close the menu on route change.
watch(() => route.path, () => { menuOpen.value = false })

function onLogout() {
  menuOpen.value = false
  logout()
}
</script>

<template>
  <div v-if="isLogin" class="login-page">
    <router-view />
  </div>
  <div v-else class="shell">
    <header class="topbar">
      <div class="logo" @click="router.push('/')">
        <span class="dot"></span>Inraid
      </div>
      <span class="host" v-if="systemInfo">{{ systemInfo.hostname || systemInfo.name || 'inraid' }}</span>
      <div class="spacer"></div>
      <span class="host" v-if="systemInfo">v{{ systemInfo.version }}</span>
      <div class="menu-wrap">
        <button class="menu-btn" @click="menuOpen = !menuOpen">☰ Menu</button>
        <div class="menu-dropdown" v-if="menuOpen">
          <button @click="router.push('/settings')">Settings</button>
          <button @click="router.push('/logs')">View Logs</button>
          <button @click="onLogout">Log out</button>
        </div>
      </div>
    </header>
    <div class="body-row">
      <nav class="nav-rail">
        <router-link
          v-for="item in navItems"
          :key="item.to"
          :to="item.to"
          class="rail-item"
          :class="{ active: route.path === item.to }"
        >
          <svg viewBox="0 0 24 24"><path :d="item.icon" /></svg>
          <span>{{ item.label }}</span>
        </router-link>
      </nav>
      <main class="page">
        <router-view />
      </main>
    </div>
  </div>
</template>