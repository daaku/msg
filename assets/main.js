window.onerror = (message, source, lineno, colno, error) => {
  if (message === 'Script error.' && !source && !lineno) return true // iOS share sheet noise
  console.error(
    `Error: ${message}\n\n${error?.stack ?? `${source}:${lineno}:${colno}`}`,
  )
}

window.onunhandledrejection = ({ reason }) =>
  console.error(
    `Unhandled Promise Rejection: ${reason?.message ?? reason}\n\n${
      reason?.stack ?? '(no stack)'
    }`,
  )

// Passkeys: fetch options, run the browser ceremony, submit the result.
document.addEventListener('click', async ev => {
  const el = ev.target.closest?.('[data-pk-create],[data-pk-get]')
  if (!el) return
  ev.preventDefault()
  const form = el.closest('form')
  const alertEl = form.querySelector('[role=alert]')
  if (alertEl) alertEl.textContent = ''
  const create = 'pkCreate' in el.dataset
  try {
    const res = await fetch(create ? el.dataset.pkCreate : el.dataset.pkGet)
    if (!res.ok) throw new Error(`The request failed (${res.status}).`)
    const { publicKey } = await res.json()
    const credential = create
      ? await navigator.credentials.create({
        publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(publicKey),
      })
      : await navigator.credentials.get({
        publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(publicKey),
      })
    form.json.value = JSON.stringify(credential)
    form.submit()
  } catch (err) {
    if (err.name === 'NotAllowedError' || err.name === 'AbortError') return
    console.error(err)
    if (alertEl) alertEl.textContent = err.message || 'Something went wrong.'
  }
})

// Push: register the service worker for signed in users, mark <body> with
// the notification permission (push-granted, push-denied, push-prompt or
// push-unavailable), and subscribe this device when asked.
{
  const sw = document.querySelector('meta[data-sw]')?.dataset.sw
  const mark = state => {
    document.body.classList.remove('push-granted', 'push-denied', 'push-prompt', 'push-unavailable')
    document.body.classList.add(`push-${state}`)
  }
  // Close the notifications this device is still showing for the chat that
  // is open in front of the reader. Snooze reminders are left alone.
  const clearNotifications = async registration => {
    const chat = document.getElementById('app')?.dataset.chat
    if (!chat) return
    try {
      for (const n of await registration.getNotifications({ tag: `chat-${chat}` })) n.close()
    } catch (err) {
      console.error(err)
    }
  }
  if (sw) {
    ;(async () => {
      try {
        const registration = await navigator.serviceWorker.register(sw, { updateViaCache: 'none' })
        mark(await registration.pushManager?.permissionState({ userVisibleOnly: true }) ?? 'unavailable')
        if (!document.hidden) clearNotifications(registration)
      } catch (err) {
        console.error(err)
        mark('unavailable')
      }
    })()
    document.addEventListener('visibilitychange', async () => {
      if (!document.hidden) clearNotifications(await navigator.serviceWorker.ready)
    })
  }

  document.addEventListener('click', async ev => {
    const el = ev.target.closest?.('[data-push-subscribe]')
    if (!el) return
    ev.preventDefault()
    const form = el.closest('form')
    const alertEl = form.querySelector('[role=alert]')
    if (alertEl) alertEl.textContent = ''
    try {
      const registration = await navigator.serviceWorker.ready
      const options = {
        userVisibleOnly: true,
        applicationServerKey: Uint8Array.fromBase64(el.dataset.pushSubscribe, { alphabet: 'base64url' }),
      }
      let subscription
      try {
        subscription = await registration.pushManager.subscribe(options)
      } catch (err) {
        if (err.name !== 'InvalidStateError' && !err.message?.includes('application server key')) throw err
        // A subscription made with a different key is in the way: drop it
        // and try again.
        await (await registration.pushManager.getSubscription())?.unsubscribe()
        subscription = await registration.pushManager.subscribe(options)
      }
      form.json.value = JSON.stringify(subscription)
      form.submit()
    } catch (err) {
      if (err.name === 'NotAllowedError') {
        mark('denied')
        return
      }
      console.error(err)
      if (alertEl) alertEl.textContent = err.message || 'Something went wrong.'
    }
  })
}

// Copyable link fields: select the whole value on focus or click.
for (const type of ['focusin', 'click']) {
  document.addEventListener(type, ev => {
    const el = ev.target.closest?.('input[data-copy]')
    if (el) el.select()
  })
}

// Time zone: keep the tz cookie in step with the browser, so the server
// renders days and times in the viewer's zone. Reload once when it changed.
{
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone
  const has = () => document.cookie.split('; ').includes(`tz=${tz}`)
  if (tz && !has()) {
    document.cookie = `tz=${tz}; path=/; max-age=31536000; samesite=lax`
    if (has()) location.reload()
  }
}

// Composer: Enter sends on devices with a fine pointer, Shift+Enter is a
// new line.
document.addEventListener('keydown', ev => {
  if (ev.target.id !== 'composer-body') return
  if (ev.key !== 'Enter' || ev.shiftKey || ev.isComposing) return
  if (!matchMedia('(pointer: fine)').matches) return
  ev.preventDefault()
  ev.target.form.requestSubmit()
})

// Live updates. refresh() fetches the current URL as a full page and morphs
// #app towards it. Only one runs at a time, and a request that arrives while
// one is running is never dropped.
let refreshing = false
let refreshAgain = false
let refreshHeld = false
async function refresh() {
  // The crop dialog holds state the morph would wipe (the canvas, the place
  // of the selection, the dialog being open), so wait until it has closed.
  if (document.querySelector('dialog.crop[open]')) {
    refreshHeld = true
    return
  }
  if (refreshing) {
    refreshAgain = true
    return
  }
  refreshing = true
  try {
    const res = await fetch(location.href, { headers: { 'X-Refresh': '1' } })
    if (res.redirected && new URL(res.url).pathname !== location.pathname) {
      location.href = res.url // signed out, or moved
      return
    }
    if (res.status === 404) {
      location.href = '/' // lost access
      return
    }
    if (!res.ok) return
    const doc = new DOMParser().parseFromString(await res.text(), 'text/html')
    const next = doc.getElementById('app')
    if (!next) return
    morph(document.getElementById('app'), next.outerHTML)
    document.title = doc.title
    showUploadError()
    showCurrentThumb()
    syncVoice()
    syncRecorder()
  } catch (err) {
    console.error(err) // offline: the next ping retries
  } finally {
    refreshing = false
    if (refreshAgain) {
      refreshAgain = false
      refresh()
    }
  }
}

// The media page: bring the thumbnail of the shown item into the middle of
// the strip, once each time another item is shown.
let shownThumb = ''
function showCurrentThumb() {
  const thumb = document.querySelector('.gallery-thumb[aria-current]')
  if (!thumb || thumb.id === shownThumb) return
  shownThumb = thumb.id
  const strip = thumb.parentElement
  strip.scrollLeft = thumb.offsetLeft - (strip.clientWidth - thumb.offsetWidth) / 2
}
showCurrentThumb()

// A chat opened at a message (#m123) forgets that once the reader scrolls
// away or sends something: the fragment is dropped from the URL in place,
// with no history entry and no reload, so a later reload does not jump back.
{
  const dropHash = () => {
    if (location.hash) history.replaceState(history.state, '', location.pathname + location.search)
  }
  let base = null // where the browser's own jump to the fragment left #scroll
  addEventListener('load', () =>
    requestAnimationFrame(() => {
      base = document.getElementById('scroll')?.scrollTop ?? null
    }),
  )
  // scroll does not bubble, so it is caught on the way down
  document.addEventListener(
    'scroll',
    ev => {
      if (ev.target.id !== 'scroll' || base === null || !location.hash) return
      if (Math.abs(ev.target.scrollTop - base) > 32) dropHash()
    },
    { capture: true, passive: true },
  )
  document.addEventListener('submit', ev => {
    if (ev.target.id === 'composer') dropHash()
  })
}

// The event stream only says "something changed". It is closed while the
// tab is hidden, so an open stream means someone is looking.
if (document.getElementById('app')?.hasAttribute('data-live')) {
  let es = null
  let opened = false
  const connect = () => {
    if (es) return
    const chat = document.getElementById('app').dataset.chat
    es = new EventSource('/events' + (chat ? `?chat=${chat}` : ''))
    es.onmessage = refresh
    es.onopen = () => {
      if (opened) refresh() // catch up after a reconnect
      opened = true
    }
  }
  const disconnect = () => {
    es?.close()
    es = null
  }
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      disconnect()
    } else {
      refresh()
      connect()
    }
  })
  addEventListener('pagehide', disconnect)
  addEventListener('pageshow', ev => {
    if (ev.persisted && !document.hidden) {
      refresh()
      connect()
    }
  })
  if (!document.hidden) connect()
}

// data-morph forms post in the background and then refresh in place.
document.addEventListener('submit', async ev => {
  const form = ev.target
  if (!form.matches?.('form[data-morph]') || !window.morph) return
  ev.preventDefault()
  const button = ev.submitter
  const body = new URLSearchParams(new FormData(form, button))
  if (button) button.disabled = true
  try {
    const res = await fetch(form.action, { method: 'POST', body, redirect: 'manual' })
    if (res.type !== 'opaqueredirect' && !res.ok) throw new Error(`status ${res.status}`)
    form.reset()
    const pop = form.closest('[popover]')
    if (pop?.matches(':popover-open')) pop.hidePopover()
    await refresh()
  } catch (err) {
    console.error(err)
    HTMLFormElement.prototype.submit.call(form) // let the server show its error page
    return
  } finally {
    if (button) button.disabled = false
  }
  if (form.id === 'composer') form.querySelector('textarea')?.focus()
})

// Uploads: chosen files go straight to S3, one at a time, one part at a
// time, in the background. The ring is drawn by CSS from --upload and the
// uploading class on <html>, which the morph never touches. The error text
// lives inside #app, so it is kept here and put back after every refresh.
let uploadError = ''
function showUploadError() {
  const el = document.getElementById('upload-error')
  if (el && el.textContent !== uploadError) el.textContent = uploadError
}
function addUploadError(msg) {
  uploadError = uploadError ? `${uploadError}\n${msg}` : msg
  showUploadError()
}
// enqueueUpload(file, chat, voice) adds a file to the queue. voice marks a
// recording from the microphone button. Set by the block below.
let enqueueUpload
{
  const root = document.documentElement
  const queue = []
  let total = 0 // bytes queued since the queue was last empty
  let sent = 0 // bytes of finished parts and finished or failed files
  const progress = loaded => {
    const pct = total ? Math.min(100, (100 * (sent + loaded)) / total) : 0
    root.style.setProperty('--upload', pct)
    document.getElementById('upload-ring')?.setAttribute('aria-valuenow', Math.round(pct))
  }
  const addError = addUploadError
  const confirmLeave = ev => {
    ev.preventDefault()
    ev.returnValue = ''
  }
  const fmtBytes = n => {
    const units = ['B', 'KB', 'MB', 'GB', 'TB']
    let i = 0
    while (n >= 1024 && i < units.length - 1) {
      n /= 1024
      i++
    }
    return `${+n.toFixed(1)} ${units[i]}`
  }
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))
  const online = () => new Promise(resolve => addEventListener('online', resolve, { once: true }))

  const api = async (path, body) => {
    const res = await fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    const out = await res.json().catch(() => ({}))
    if (!res.ok) throw new Error(out.error || `status ${res.status}`)
    return out
  }

  // XMLHttpRequest, because fetch cannot report upload progress.
  const put = (url, blob) =>
    new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      xhr.open('PUT', url)
      xhr.upload.onprogress = ev => progress(ev.loaded)
      xhr.onload = () =>
        xhr.status >= 200 && xhr.status < 300
          ? resolve()
          : reject(new Error(`PUT status ${xhr.status}`))
      xhr.onerror = xhr.onabort = xhr.ontimeout = () => reject(new Error('PUT failed'))
      xhr.send(blob)
    })

  const putRetry = async (url, blob) => {
    for (let attempt = 0; ; attempt++) {
      try {
        return await put(url, blob)
      } catch (err) {
        if (attempt === 5) throw err
        progress(0)
        await sleep(1000 << attempt) // 1, 2, 4, 8, 16 seconds
        while (!navigator.onLine) await online()
      }
    }
  }

  const upload = async ({ file, chat, voice }) => {
    const start = sent
    let id = 0
    try {
      const init = await api('/upload/init', { chat, name: file.name, size: file.size, voice })
      id = init.file
      for (const [i, url] of init.urls.entries()) {
        const part = file.slice(i * init.partSize, (i + 1) * init.partSize)
        await putRetry(url, part)
        sent += part.size
        progress(0)
      }
      await api('/upload/complete', { file: id })
    } catch (err) {
      console.error(err)
      if (id) api('/upload/abort', { file: id }).catch(console.error)
      addError(`${file.name} could not be uploaded`)
    }
    sent = start + file.size
    progress(0)
  }

  let running = false
  const work = async () => {
    running = true
    root.classList.add('uploading')
    addEventListener('beforeunload', confirmLeave)
    while (queue.length) {
      await upload(queue[0])
      queue.shift() // only now, so the queue is not empty while a file is in flight
    }
    removeEventListener('beforeunload', confirmLeave)
    root.classList.remove('uploading')
    total = sent = 0
    progress(0)
    running = false
  }

  const add = (file, chat, voice, max) => {
    if (file.size > max) {
      addError(`${file.name} is larger than the ${fmtBytes(max)} limit`)
      return
    }
    queue.push({ file, chat, voice })
    total += file.size
  }
  const go = () => {
    progress(0)
    if (queue.length && !running) work()
  }

  enqueueUpload = (file, chat, voice) => {
    add(file, chat, voice, Number(document.querySelector('input[data-upload]')?.dataset.max ?? Infinity))
    go()
  }

  const addFiles = (input, files) => {
    const chat = Number(input.dataset.upload)
    const max = Number(input.dataset.max)
    uploadError = ''
    showUploadError()
    for (const file of files) add(file, chat, false, max)
    go()
  }

  document.addEventListener('change', ev => {
    const input = ev.target.closest?.('input[data-upload]')
    if (!input) return
    const files = [...input.files]
    input.value = '' // so the same file can be chosen again
    addFiles(input, files)
  })

  // Pasting a picture (or any file) into the composer uploads it as if it
  // had been chosen with the attach button. Text being pasted, and the text
  // already typed, are left alone.
  document.addEventListener('paste', ev => {
    if (ev.target.id !== 'composer-body') return
    const files = [...(ev.clipboardData?.files ?? [])]
    const input = ev.target.form?.querySelector('input[data-upload]')
    if (!files.length || !input) return
    ev.preventDefault()
    addFiles(input, files)
  })
}

// Message menus: one sheet for every message, outside #app so a refresh
// leaves it alone while it is open. A click on a menu button fills it from
// #menu-tpl before the button opens it: {id} becomes the message id, an
// entry stays only when the button's data-can names its data-need, and the
// current reminder only when the button has data-due.
const menu = document.createElement('div')
menu.id = 'menu'
menu.popover = 'auto'
menu.className = 'sheet'
document.body.append(menu)
document.addEventListener('click', ev => {
  const button = ev.target.closest?.('[data-menu]')
  const tpl = document.getElementById('menu-tpl')
  if (!button || !tpl) return
  const { menu: id, can, due } = button.dataset
  const sheet = tpl.cloneNode(true)
  for (const el of sheet.querySelectorAll('[data-need]')) {
    const need = el.dataset.need
    if (need === 'due' ? due === undefined : !can.split(' ').includes(need)) el.remove()
  }
  for (const el of sheet.querySelectorAll('[data-fill="due"]')) el.textContent = due
  for (const el of sheet.querySelectorAll('[action], [href], [value]')) {
    for (const name of ['action', 'href', 'value']) {
      const v = el.getAttribute(name)
      if (v?.includes('{id}')) el.setAttribute(name, v.replaceAll('{id}', id))
    }
  }
  menu.replaceChildren(...sheet.childNodes)
})

// data-morph links change the URL and refresh in place.
document.addEventListener('click', ev => {
  const link = ev.target.closest?.('a[data-morph]')
  if (!link || !window.morph) return
  if (ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return
  ev.preventDefault()
  const url = new URL(link.href)
  history.replaceState(null, '', url.pathname + url.search)
  // Hold the reading position: #scroll is column-reverse, so its scrollTop
  // is the (negative) distance from the newest message. Browsers do not
  // keep it by themselves when the view is at the very top.
  const scroll = document.getElementById('scroll')
  const top = scroll?.scrollTop
  refresh().then(() => {
    if (scroll) scroll.scrollTop = top
  })
})

// Profile picture and group icon: a chosen image opens in the crop dialog, where a square
// selection is moved and resized over it. Saving posts only that square,
// scaled down, as a JPEG data URL in an ordinary form. The image is drawn on
// a canvas, which the CSP allows where it would refuse a blob: <img>.
{
  const OUT = 512 // largest edge posted; avatarSize in auth.go
  const SOURCE = 2048 // long edge of the working canvas
  const SMALLEST = 56 // smallest selection, in CSS pixels
  const $ = id => document.getElementById(id)
  const clamp = (v, lo, hi) => Math.min(Math.max(v, lo), hi)
  let sel = null // { x, y, size } in canvas pixels, while the dialog is open
  let drag = null

  // The box is placed in percent of the stage, so it follows a resize.
  const place = () => {
    const { width, height } = $('crop-canvas')
    const s = $('crop-box').style
    s.left = `${(100 * sel.x) / width}%`
    s.top = `${(100 * sel.y) / height}%`
    s.width = `${(100 * sel.size) / width}%`
    s.height = `${(100 * sel.size) / height}%`
  }
  // geometry gives the canvas size, its place on screen, and how many canvas
  // pixels one CSS pixel covers.
  const geometry = () => {
    const canvas = $('crop-canvas')
    const rect = canvas.getBoundingClientRect()
    const density = canvas.width / rect.width
    return {
      width: canvas.width,
      height: canvas.height,
      rect,
      density,
      smallest: Math.min(canvas.width, canvas.height, SMALLEST * density),
    }
  }
  const moveTo = (x, y) => {
    const { width, height } = $('crop-canvas')
    sel = { size: sel.size, x: clamp(x, 0, width - sel.size), y: clamp(y, 0, height - sel.size) }
  }

  document.addEventListener('change', async ev => {
    const input = ev.target.closest?.('input[data-avatar]')
    if (!input) return
    const file = input.files[0]
    input.value = '' // so the same file can be chosen again
    if (!file) return
    const error = $('avatar-error')
    error.textContent = ''
    let bitmap
    try {
      bitmap = await createImageBitmap(file)
    } catch (err) {
      console.error(err)
      error.textContent = 'That file could not be opened as a picture.'
      return
    }
    const canvas = $('crop-canvas')
    const scale = Math.min(1, SOURCE / Math.max(bitmap.width, bitmap.height))
    const width = (canvas.width = Math.max(1, Math.round(bitmap.width * scale)))
    const height = (canvas.height = Math.max(1, Math.round(bitmap.height * scale)))
    const ctx = canvas.getContext('2d')
    ctx.fillStyle = '#fff' // behind a transparent image: JPEG has no alpha
    ctx.fillRect(0, 0, width, height)
    ctx.imageSmoothingQuality = 'high'
    ctx.drawImage(bitmap, 0, 0, width, height)
    bitmap.close()
    canvas.parentElement.style.setProperty('--ratio', width / height)
    const size = Math.min(width, height) // the largest square, centred
    sel = { size, x: (width - size) / 2, y: (height - size) / 2 }
    place()
    $(input.dataset.avatar).showModal()
    $('crop-box').focus()
  })

  document.addEventListener('pointerdown', ev => {
    const box = ev.target.closest?.('#crop-box')
    if (!box || !sel || ev.button !== 0) return
    ev.preventDefault()
    box.setPointerCapture(ev.pointerId)
    box.focus({ preventScroll: true })
    const { rect, density } = geometry()
    const px = (ev.clientX - rect.left) * density
    const py = (ev.clientY - rect.top) * density
    drag = { id: ev.pointerId, from: sel, dx: sel.x - px, dy: sel.y - py }
    const corner = ev.target.dataset.corner // nw, ne, sw or se
    if (corner) {
      // The corner opposite to the one held stays where it is. grab is how
      // far the pointer is from the corner it holds.
      const sx = corner[1] === 'e' ? 1 : -1
      const sy = corner[0] === 's' ? 1 : -1
      const ax = sx > 0 ? sel.x : sel.x + sel.size
      const ay = sy > 0 ? sel.y : sel.y + sel.size
      drag.corner = { sx, sy, ax, ay, gx: ax + sx * sel.size - px, gy: ay + sy * sel.size - py }
    }
  })

  document.addEventListener('pointermove', ev => {
    if (!drag || ev.pointerId !== drag.id) return
    const { width, height, rect, density, smallest } = geometry()
    const px = (ev.clientX - rect.left) * density
    const py = (ev.clientY - rect.top) * density
    if (drag.corner) {
      const { sx, sy, ax, ay, gx, gy } = drag.corner
      const room = Math.min(sx > 0 ? width - ax : ax, sy > 0 ? height - ay : ay)
      const want = Math.max((px + gx - ax) * sx, (py + gy - ay) * sy)
      const size = clamp(want, Math.min(smallest, room), room)
      sel = { size, x: sx > 0 ? ax : ax - size, y: sy > 0 ? ay : ay - size }
    } else {
      moveTo(px + drag.dx, py + drag.dy)
    }
    place()
  })

  for (const type of ['pointerup', 'pointercancel']) {
    document.addEventListener(type, ev => {
      if (drag?.id === ev.pointerId) drag = null
    })
  }

  // Arrow keys move the selection, plus and minus resize it about its centre.
  document.addEventListener('keydown', ev => {
    if (ev.target.id !== 'crop-box' || !sel) return
    const { width, height, smallest } = geometry()
    const step = Math.max(1, Math.round(Math.min(width, height) / (ev.shiftKey ? 10 : 50)))
    const move = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[ev.key]
    const grow = { '+': 1, '=': 1, '-': -1, _: -1 }[ev.key]
    if (move) {
      moveTo(sel.x + move[0] * step, sel.y + move[1] * step)
    } else if (grow) {
      const size = clamp(sel.size + 2 * grow * step, smallest, Math.min(width, height))
      const shift = (sel.size - size) / 2
      sel.size = size
      moveTo(sel.x + shift, sel.y + shift)
    } else {
      return
    }
    ev.preventDefault()
    place()
  })

  document.addEventListener('submit', ev => {
    const form = ev.target
    if (!form.closest?.('#crop') || !sel || ev.submitter?.formMethod === 'dialog') return
    const side = Math.min(OUT, Math.round(sel.size))
    const out = document.createElement('canvas')
    out.width = out.height = side
    const ctx = out.getContext('2d')
    ctx.imageSmoothingQuality = 'high'
    ctx.drawImage($('crop-canvas'), sel.x, sel.y, sel.size, sel.size, 0, 0, side, side)
    form.image.value = out.toDataURL('image/jpeg', 0.9)
  })

  // close does not bubble, so it is caught on the way down.
  document.addEventListener(
    'close',
    ev => {
      if (ev.target.id !== 'crop') return
      sel = drag = null
      const canvas = $('crop-canvas')
      canvas.width = canvas.height = 0 // free the pixels
      if (refreshHeld) {
        refreshHeld = false
        refresh()
      }
    },
    true,
  )
}

// m:ss, or h:mm:ss from an hour, as fmtDuration in media.go.
function fmtClock(seconds) {
  const s = Math.floor(seconds || 0)
  const ss = String(s % 60).padStart(2, '0')
  if (s >= 3600) return `${Math.floor(s / 3600)}:${String(Math.floor(s / 60) % 60).padStart(2, '0')}:${ss}`
  return `${Math.floor(s / 60)}:${ss}`
}

// Sets an element's text only when it differs, so nothing mutates for no
// reason.
function setText(el, text) {
  if (el && el.textContent !== text) el.textContent = text
}

// Voice messages all play through this one audio element. It is not in the
// page, so a morph never touches it, and iOS, which wants a tap before an
// element may play, lets it go on to the next message by itself. A player
// in a message (.voice, data-voice is what to play) only shows the state of
// this element; syncVoice puts that back after every refresh. The speed is
// one for all of them and is remembered.
const VOICE_RATES = [1, 1.25, 1.5, 2]
const voice = new Audio()
let voiceID = '' // the id of the .voice element loaded into voice
let voiceRate = 1
try {
  voiceRate = VOICE_RATES.find(r => r === Number(localStorage.voiceRate)) ?? 1
} catch {} // storage can be off
voice.defaultPlaybackRate = voice.playbackRate = voiceRate

// The length of a voice message: what the element knows once it has loaded
// it, or else what the server measured.
const voiceLength = el =>
  el.id === voiceID && Number.isFinite(voice.duration) && voice.duration > 0
    ? voice.duration
    : Number(el.dataset.duration)

function syncVoice() {
  if (voiceID && !document.getElementById(voiceID)) {
    // the message went away, or the page shows something else
    voice.pause()
    voiceID = ''
  }
  for (const el of document.querySelectorAll('.voice[data-voice]')) {
    const current = el.id === voiceID
    const playing = current && !voice.paused
    const at = current ? voice.currentTime : 0
    const length = voiceLength(el)
    el.classList.toggle('playing', playing)
    const play = el.querySelector('[data-voice-play]')
    const label = playing ? 'Pause' : 'Play'
    if (play.getAttribute('aria-label') !== label) play.setAttribute('aria-label', label)
    const seek = el.querySelector('[data-voice-seek]')
    const pos = length ? Math.min(1000, Math.round((1000 * at) / length)) : 0
    if (!seek.matches(':active')) seek.value = pos // not while it is dragged
    seek.style.setProperty('--played', `${pos / 10}%`)
    // the position while one is under way, its length otherwise
    setText(el.querySelector('.voice-time'), fmtClock(current && (playing || at > 0) ? at : length))
    setText(el.querySelector('[data-voice-speed]'), `${voiceRate}×`)
  }
}

{
  const load = el => {
    if (el.id === voiceID) return
    voiceID = el.id
    voice.src = el.dataset.voice
    voice.defaultPlaybackRate = voice.playbackRate = voiceRate
  }
  const play = el => {
    load(el)
    voice.play().catch(err => {
      if (err.name !== 'AbortError') console.error(err)
      syncVoice()
    })
  }
  for (const type of ['play', 'pause', 'timeupdate', 'durationchange', 'seeked', 'emptied']) {
    voice.addEventListener(type, syncVoice)
  }

  // At the end, go on to the next message if it is a voice message too, and
  // stop at the first that is not. Day separators are not messages.
  voice.addEventListener('ended', () => {
    let next = document.getElementById(voiceID)?.closest('.msg')?.nextElementSibling
    while (next && !next.matches('.msg')) next = next.nextElementSibling
    const el = next?.querySelector('.voice[data-voice]')
    if (el) {
      play(el)
    } else {
      voiceID = ''
      syncVoice()
    }
  })

  document.addEventListener('click', ev => {
    const button = ev.target.closest?.('[data-voice-play],[data-voice-speed]')
    const el = button?.closest('.voice[data-voice]')
    if (!el) return
    if ('voicePlay' in button.dataset) {
      if (el.id === voiceID && !voice.paused) voice.pause()
      else play(el)
      return
    }
    voiceRate = VOICE_RATES[(VOICE_RATES.indexOf(voiceRate) + 1) % VOICE_RATES.length]
    try {
      localStorage.voiceRate = voiceRate
    } catch {}
    voice.defaultPlaybackRate = voice.playbackRate = voiceRate
    syncVoice()
  })

  // Moving the slider of another message loads that one, paused there.
  document.addEventListener('input', ev => {
    const seek = ev.target.closest?.('[data-voice-seek]')
    const el = seek?.closest('.voice[data-voice]')
    if (!el) return
    load(el)
    voice.currentTime = (Number(seek.value) / 1000) * voiceLength(el)
    syncVoice()
  })

  syncVoice()
}

// Recording a voice message. Holding the microphone button records and
// letting go sends. Sliding up locks the recording, which then goes on
// without a finger and is sent or deleted with buttons. Sliding towards the
// start of the line, or Escape, deletes it. A tap too short to be a hold
// shows how it works instead. From the keyboard the button starts a locked
// recording. The recording is uploaded like any chosen file, marked as a
// voice message; the server converts it.
let recording = null

function syncRecorder() {
  const started = recording?.started
  setText(document.getElementById('recorder-time'), fmtClock(started ? (Date.now() - started) / 1000 : 0))
}

{
  const root = document.documentElement
  const LOCK = 72 // CSS pixels up to lock
  const CANCEL = 120 // CSS pixels sideways to delete
  const SHORT = 500 // milliseconds: a shorter hold is a tap
  // Chrome records WebM, Firefox Ogg, Safari MP4; all with Opus where they can.
  const TYPES = ['audio/webm;codecs=opus', 'audio/ogg;codecs=opus', 'audio/mp4;codecs=opus', 'audio/mp4']
  if (window.MediaRecorder && navigator.mediaDevices?.getUserMedia) root.classList.add('can-record')

  let timer = 0
  let hintTimer = 0
  const hint = () => {
    root.classList.add('record-hint')
    clearTimeout(hintTimer)
    hintTimer = setTimeout(() => root.classList.remove('record-hint'), 2500)
  }
  const drag = (x, y) => {
    root.style.setProperty('--record-x', `${x}px`)
    root.style.setProperty('--record-y', `${y}px`)
  }

  const lock = () => {
    recording.locked = true
    root.classList.add('recording-locked')
    drag(0, 0)
  }

  // finish ends the recording, and sends it when send is true.
  const finish = send => {
    const r = recording
    if (!r) return
    recording = null
    clearInterval(timer)
    root.classList.remove('recording', 'recording-locked')
    drag(0, 0)
    syncRecorder()
    if (!r.recorder) return // still waiting for the microphone: start drops it
    const long = Date.now() - r.started >= SHORT
    if (send && !long) hint()
    r.recorder.onstop = () => {
      for (const track of r.stream.getTracks()) track.stop()
      if (!send || !long) return
      const type = r.recorder.mimeType || r.chunks[0]?.type || ''
      const blob = new Blob(r.chunks, { type })
      if (!blob.size) return
      const ext = type.includes('ogg') ? 'ogg' : type.includes('mp4') ? 'm4a' : 'webm'
      enqueueUpload(new File([blob], `Voice message.${ext}`, { type }), r.chat, true)
    }
    r.recorder.stop()
  }

  const start = async (chat, ev) => {
    const r = (recording = { chat, chunks: [], pointer: ev?.pointerId, x: ev?.clientX, y: ev?.clientY })
    root.classList.remove('record-hint')
    root.classList.add('recording')
    if (!ev) lock()
    let stream
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true })
    } catch (err) {
      if (recording === r) finish(false)
      if (err.name !== 'NotAllowedError') console.error(err)
      addUploadError('The microphone could not be used.')
      return
    }
    if (recording !== r) {
      // let go, or deleted, while the browser asked for the microphone
      for (const track of stream.getTracks()) track.stop()
      return
    }
    const mimeType = TYPES.find(t => MediaRecorder.isTypeSupported(t))
    r.stream = stream
    r.recorder = new MediaRecorder(stream, { mimeType, audioBitsPerSecond: 64000 })
    r.recorder.ondataavailable = e => {
      if (e.data.size) r.chunks.push(e.data)
    }
    r.recorder.start()
    r.started = Date.now()
    timer = setInterval(syncRecorder, 250)
    syncRecorder()
  }

  document.addEventListener('pointerdown', ev => {
    const mic = ev.target.closest?.('[data-record]')
    if (!mic || ev.button !== 0 || recording) return
    ev.preventDefault() // no focus, no text selection, no long press menu
    mic.setPointerCapture(ev.pointerId)
    start(Number(mic.dataset.record), ev)
  })

  document.addEventListener('pointermove', ev => {
    const r = recording
    if (!r || r.locked || ev.pointerId !== r.pointer) return
    const rtl = getComputedStyle(root).direction === 'rtl'
    const x = Math.min(0, (ev.clientX - r.x) * (rtl ? -1 : 1))
    const y = Math.min(0, ev.clientY - r.y)
    if (-y > LOCK) {
      lock()
    } else if (-x > CANCEL) {
      finish(false)
    } else {
      drag(rtl ? -x : x, y)
    }
  })

  for (const type of ['pointerup', 'pointercancel']) {
    document.addEventListener(type, ev => {
      const r = recording
      if (!r || r.locked || ev.pointerId !== r.pointer) return
      if (!r.recorder && type === 'pointerup') hint()
      finish(type === 'pointerup')
    })
  }

  document.addEventListener('click', ev => {
    if (ev.target.closest?.('[data-record-cancel]')) return finish(false)
    if (ev.target.closest?.('[data-record-send]')) return finish(true)
    // detail is 0 for a click from the keyboard
    const mic = ev.target.closest?.('[data-record]')
    if (mic && ev.detail === 0 && !recording) {
      start(Number(mic.dataset.record))
      document.getElementById('recorder-send')?.focus()
    }
  })

  document.addEventListener('keydown', ev => {
    if (ev.key === 'Escape' && recording) {
      ev.preventDefault()
      finish(false)
    }
  })
}
