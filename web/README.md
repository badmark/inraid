# Inraid Web UI

Vue 3 + Vite single-page app for the Inraid NAS (a clone of Unraid OS).
The built output in `dist/` is served by the Go daemon (`inraidd`) from its
embedded filesystem.

## Development

```sh
npm install
npm run dev      # dev server on :5173, proxies /api to localhost:8082 (incl. WebSockets)
```

## Build

```sh
npm run build    # outputs static site to dist/
```

The Go backend embeds `web/dist`, so run the build before `go build`.

## Stack

- Vue 3 SFCs, hand-written CSS (no component library)
- vue-router 4 (history mode — the server must SPA-fallback all unknown paths to `index.html`)
- Plain `fetch` API client (`src/api.js`) with cookie sessions; 401s redirect to `/login`
- WebSocket event bus (`src/events.js`) on `/api/v1/events` with 3s reconnect backoff;
  views refetch on relevant events
- Raw pty WebSocket terminal (`src/views/Terminal.vue`) — no xterm, plain `<pre>` output

## Pages

| Route       | View                                                              |
| ----------- | ----------------------------------------------------------------- |
| `/login`    | Session login (POST `/api/v1/login`)                               |
| `/`         | Dashboard: array banner, gauges (CPU/mem/net/disk I/O), capacity, disk table, active operation panel |
| `/settings` | Disk Settings / Identification / Flash tabs                        |
| `/shares`   | Share table + add/edit/delete                                      |
| `/docker`   | Containers table with start/stop/restart + add form                |
| `/users`    | User management                                                    |
| `/logs`     | Syslog / Dmesg tabs                                                |
| `/terminal` | Root shell over WebSocket                                         |

## Layout

```
src/
  main.js        app bootstrap
  router.js      routes + auth guard
  api.js         REST client, auth state, login/logout
  events.js      /api/v1/events WebSocket bus
  format.js      bytes/speed/uptime/temp helpers
  style.css      global Unraid-style dark theme
  App.vue        shell: top bar, icon nav rail, auth check
  views/         page components
```