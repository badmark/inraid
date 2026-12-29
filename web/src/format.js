// Formatting helpers shared across views.

const UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']

export function fmtBytes(bytes, decimals = 1) {
  if (bytes == null || isNaN(bytes)) return '—'
  let n = bytes
  let i = 0
  while (Math.abs(n) >= 1024 && i < UNITS.length - 1) {
    n /= 1024
    i++
  }
  return (i === 0 ? Math.round(n) : n.toFixed(decimals)) + ' ' + UNITS[i]
}

export function fmtSpeed(bytesPerSec) {
  if (bytesPerSec == null || isNaN(bytesPerSec)) return '—'
  return fmtBytes(bytesPerSec) + '/s'
}

export function fmtUptime(sec) {
  if (sec == null || isNaN(sec)) return '—'
  sec = Math.floor(sec)
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  const s = sec % 60
  if (d > 0) return `${d}d ${h}h ${m}m`
  if (h > 0) return `${h}h ${m}m ${s}s`
  return `${m}m ${s}s`
}

export function fmtTemp(t) {
  if (t == null || isNaN(t)) return '—'
  return Number(t).toFixed(1) + '°C'
}

// Temperature classes used by the disk table: <35 blue, 35-42 green, >42 orange/red.
export function tempClass(t) {
  if (t == null || isNaN(t)) return 'temp-na'
  if (t < 35) return 'temp-cool'
  if (t <= 42) return 'temp-ok'
  return 'temp-hot'
}

export function fmtPct(p, decimals = 1) {
  if (p == null || isNaN(p)) return '—'
  return Number(p).toFixed(decimals) + '%'
}

export function fmtDateTime(unixSec) {
  if (!unixSec) return '—'
  const d = new Date(unixSec * 1000)
  return d.toLocaleString()
}

export function fmtPorts(ports) {
  if (!ports || !ports.length) return '—'
  return ports.map((p) => `${p.host}→${p.container}/${p.proto || 'tcp'}`).join(', ')
}