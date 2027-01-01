import { createRouter, createWebHistory } from 'vue-router'
import { auth } from './api.js'
import Login from './views/Login.vue'
import Dashboard from './views/Dashboard.vue'
import Settings from './views/Settings.vue'
import Shares from './views/Shares.vue'
import Docker from './views/Docker.vue'
import Users from './views/Users.vue'
import Plugins from './views/Plugins.vue'
import Logs from './views/Logs.vue'
import Terminal from './views/Terminal.vue'

export const router = createRouter({
  history: createWebHistory('/'),
  routes: [
    { path: '/login', name: 'login', component: Login, meta: { public: true } },
    { path: '/', name: 'dashboard', component: Dashboard },
    { path: '/settings', name: 'settings', component: Settings },
    { path: '/shares', name: 'shares', component: Shares },
    { path: '/docker', name: 'docker', component: Docker },
    { path: '/users', name: 'users', component: Users },
    { path: '/plugins', name: 'plugins', component: Plugins },
    { path: '/logs', name: 'logs', component: Logs },
    { path: '/terminal', name: 'terminal', component: Terminal },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

// Client-side guard: once we know the session is dead, keep the user on /login.
router.beforeEach((to) => {
  if (auth.loggedIn === false && to.name !== 'login') {
    return { path: '/login', query: { next: to.fullPath } }
  }
  return true
})