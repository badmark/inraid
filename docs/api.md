# Inraid API Contract (v1)

Base URL: `http://<host>:8082` (daemon `inraidd`). All REST responses are JSON.
WebSocket event stream: `ws://<host>:8082/api/v1/events`. Terminal: `ws://<host>:8082/api/v1/terminal`.

Auth: cookie session via `POST /api/v1/login` {username,password} -> Set-Cookie `inraid_session`. All endpoints below require the session cookie except login and `/api/v1/system/ping`.

## System

- `GET /api/v1/system/ping` -> `{"pong":true}` (no auth)
- `GET /api/v1/system/info` -> `{"name":"Inraid","version":"7.0.0","hostname":"...","model":"...","uptime":<sec>,"kernel":"...","cpu":{"model":"...","cores":N,"threads":N,"loadPct":x},"memory":{"total":bytes,"used":bytes,"free":bytes},"license":"..."}`
- `GET /api/v1/system/stats` -> `{"cpu":<pct>,"mem":<pct>,"netRx":bytes/sec,"netTx":bytes/sec,"diskRead":bytes/sec,"diskWrite":bytes/sec,"uptime":sec}` (polled every 5s by dashboard)

## Array

- `GET /api/v1/array` -> `{"state":"STARTED|STOPPED|STARTING|STOPPING","parity":{"slot":0,"device":"/dev/sdX","serial":"...","size":bytes,"used":bytes,"fsType":"xfs","status":"MOUNTED","temp":C},"disks":[<Disk>],"totals":{"used":bytes,"free":bytes,"size":bytes},"parityHistory":[{"date":"2025-01-01","mismatches":0,"runtime":sec}],"operation":<Operation>|null,"lastSync":<unix>}`
- `POST /api/v1/array/start` -> `{"ok":true}`
- `POST /api/v1/array/stop` -> `{"ok":true}`
- `POST /api/v1/array/format` body `{"slot":3,"fsType":"xfs"}` -> `{"ok":true}`
- `POST /api/v1/array/assign` body `{"slot":5,"device":"/dev/sdc"}` -> `{"ok":true}`
- `POST /api/v1/array/spindown` body `{"slot":2}` -> `{"ok":true}`
- `POST /api/v1/array/identify` body `{"slot":2}` -> `{"ok":true}`
- `POST /api/v1/array/operation` body `{"type":"check|sync|rebuild|clear","slot":<int for rebuild/clear>}` -> `{"ok":true}`
- `GET /api/v1/array/operation` -> `<Operation>|null`
- `POST /api/v1/array/operation/cancel` -> `{"ok":true}`

Disk object: `{"slot":1,"device":"/dev/sdb","name":"sdb","serial":"...","model":"...","size":bytes,"used":bytes,"free":bytes,"fsType":"xfs","uuid":"...","status":"MOUNTED|UNMOUNTED|NEW|SPINDOWN|FORMATTING|REBUILDING|EMULATED|INVALID FILESYSTEM","temp":41.0,"comment":"","export":false,"spunDown":false,"parity":false,"cache":false}`

Operation object: `{"type":"check","state":"RUNNING|DONE|FAILED|CANCELED|PAUSED","slot":0,"progress":42.5,"speedMBs":210.3,"mismatches":0,"started":unix,"elapsed":sec,"error":""}`

## Shares

- `GET /api/v1/shares` -> `[{"name":"data","disk":"auto","smb":true,"nfs":true,"export":"*","comment":"","cache":true,"used":bytes,"free":bytes,"size":bytes,"includes":[],"excludes":[]}]`
- `POST /api/v1/shares` body = share object (name required) -> `{"ok":true}`
- `PUT /api/v1/shares/{name}` body = share object -> `{"ok":true}`
- `DELETE /api/v1/shares/{name}` -> `{"ok":true}`

## Docker

- `GET /api/v1/docker/containers` -> `[{"id":"abc","name":"jellyfin","image":"linuxserver/jellyfin:latest","state":"running","status":"Up 3 days","created":unix,"ports":[{"host":8096,"container":8096,"proto":"tcp"}],"stats":{"cpuPct":x,"memUsed":bytes,"memPct":x,"netRx":bytes,"netTx":bytes}}]`
- `POST /api/v1/docker/containers/{id}/start|stop|restart` -> `{"ok":true}`
- `POST /api/v1/docker/containers` body `{"name":"x","image":"y","cmd":"", "env":{"K":"V"},"ports":[{"host":80,"container":80}],"volumes":[{"host":"/mnt/user/appdata/x","container":"/config"}],"network":"bridge","privileged":false,"restartPolicy":"always"}` -> `{"id":"..."}`
- `DELETE /api/v1/docker/containers/{id}` -> `{"ok":true}`
- `GET /api/v1/docker/images` -> `[{"id":"...","repoTags":["..."],"size":bytes,"created":unix}]`
- `GET /api/v1/docker/networks` -> `[{"name":"bridge","id":"...","driver":"bridge"}]`

## Users

- `GET /api/v1/users` -> `[{"username":"mark","uid":1000,"gid":100,"groups":["users"],"smb":true,"home":"/mnt/user0","shell":"/bin/bash","comment":""}]`
- `POST /api/v1/users` body `{"username","password","uid"?,"groups"?,"smb"?,"shell"?,"comment"?}` -> `{"ok":true}`
- `PUT /api/v1/users/{name}` body same -> `{"ok":true}`
- `DELETE /api/v1/users/{name}` -> `{"ok":true}`

## Flash / Settings / Logs

- `GET /api/v1/flash/info` -> `{"device":"/dev/sdb1","size":bytes,"used":bytes,"free":bytes,"label":"INRAID","version":"7.0.0","serial":""}`
- `GET /api/v1/flash/backup` -> tar.gz stream of /boot/config (download)
- `POST /api/v1/flash/restore` multipart file -> `{"ok":true}`
- `GET /api/v1/settings` -> flat map of all cfg settings (identification.cfg, network.cfg, etc.)
- `PUT /api/v1/settings` body = map -> `{"ok":true}`
- `GET /api/v1/logs/syslog?lines=200` -> `{"lines":["..."]}`
- `GET /api/v1/logs/dmesg?lines=200` -> `{"lines":["..."]}`

## Events (WebSocket /api/v1/events)

JSON messages: `{"event":"<name>","data":{...}}`. Events emitted:
- `array.state` `{state}`
- `array.disk` `{slot,status,temp,used,free}`
- `operation.progress` `{type,progress,speedMBs,mismatches,state}`
- `docker.container` `{id,state}`
- `shares.changed` `{}`
- `system.stats` `{cpu,mem,netRx,netTx,diskRead,diskWrite}` (every 5s)

## Terminal (WebSocket /api/v1/terminal)

Raw binary frames = pty I/O. Send raw bytes to write; receive raw output. A root bash shell on the host.