# msg

Self-hosted, web-based group chat in Go, single binary, server-rendered
HTML/CSS, passkeys only. `todo.md` holds product requirements; `todo/NNN-*.md`
holds tasks. Read this file before starting a task.

## Working on a task

- Tasks in numeric order, one at a time, each assuming lower ones are done.
  If a lower task file still exists, stop and say so.
- A task whose second paragraph is `Use fable.` is security-critical or
  subtle: hand it to the most capable model available.
- Read the task file, then the code it touches. Stay in scope: no
  unspecified features. If something seems missing, note it under
  `## Follow-ups` in the next fitting task file and do not build it.
- Done when every "Done when" item holds and `./.hooks/pre-push` passes.
  Then delete the task file and commit as `NNN: short lowercase summary`.
  Do not push. Report honestly what could not be verified (no real S3
  bucket, no iPhone, ...).
- Conflicts: this file first, then the task file; mention it in the report.
- Audit style: prefer deletion. Panic on programmer error (unknown icon,
  bad hkdf length) instead of guarding; do not add defensive checks the
  type system or a test already covers. Remove task/transient comments.

## Hard rules

- Go, one binary, CGO-free. SQLite via `modernc.org/sqlite` only.
- Passkeys are the only authentication. No passwords, email, phone numbers,
  or any contact information in schema or UI.
- Minimal JavaScript: server-rendered HTML/CSS only. JS is allowed only
  for the inventory below; adding to it needs user approval.
- No read receipts, presence, typing indicators, status. No encryption at
  rest or end to end.
- Prefer few, large files in `package main` at the repo root. No new Go
  packages, no splitting a file because it is long.
- Out of scope, do not build: replies/threads, mentions, markdown/rich
  text, search, display names, unread counters, mute, edit/delete history
  (editing and deleting exist; history is never kept), user deletion,
  rate limiting, drag-and-drop upload. Voice messages are in scope; other
  audio files are plain files.
- All personal state (profile picture, passkeys, add-passkey links,
  notifications, stats, sign out) lives on the single `/settings` page.

## Terminology

A `chat` (table `chats`, `/c/{id}`) is either a group (named, any number
of members, created by someone with the group permission) or a direct
message (`is_dm`, exactly two members, no name, anyone may start one). UI
says "group"/"direct message"; code says `chat` for both. Admins can view
and manage every group, but a DM is visible only to its two participants.

## Stack

HTTP `net/http` ServeMux + method patterns, `lands`. HTML
`maragu.dev/gomponents` (`g`/`h`). DB `modernc.org/sqlite` +
`github.com/daaku/sqlmig` migrations + `sqlc-dev/sqlc` queries.
`github.com/daaku/serr`, cookies `github.com/daaku/sookie`, passkeys
`github.com/go-webauthn/webauthn`, push `github.com/daaku/webpush`,
assets `embed` + `github.com/daaku/hashfs`, morphing vendored
`assets/paxi.js`. Tests: stdlib `testing`, `github.com/daaku/ensure`,
`github.com/descope/virtualwebauthn`. Media `magick` (7), `ffmpeg`/
`ffprobe`. Storage: S3-compatible via our own SigV4 client in `s3.go`.
`~/workspace/bento` is the style reference; differences are deliberate:
single package, no email, no mocks, sessions bound to a passkey, CSP.

## File layout

`main.go` config/app/routing/middleware/`run()`; generated `sqlc_db.go`,
`sqlc_models.go`, `query.sql.go` from `db/query.sql`; `ui.go`
shell/components/icons/formatting; `auth.go` sessions/passkeys/invites/
bootstrap/settings/admin; `chat.go` groups/DMs/members/archive/messages/
edit-delete/reactions/SSE hub/events; `s3.go` SigV4 client + built-in
fake S3; `media.go` uploads, `/f/`, conversion worker, previews;
`push.go` subscriptions/sending/opened/snoozes; `stats.go` stats;
`*_test.go` one per source file + `main_test.go` harness. `cmd/msgd/`
desktop notifier (separate module); `watch.go` watch QR sign-in + JSON
views; `watch/` Wear OS Java app (`watch/README.md`); `db/NNN_*.sql`
migrations; `assets/` CSS/JS/SW/icons; `.hooks/` pre-commit + pre-push.

## Commands

`go build ./...`, `go test ./...`, `./.hooks/pre-push` (tidy, generate, modernize, gofmt, clean tree,
build, test - must pass; `gofmt -l .` must be empty), `S3_ENDPOINT=fake DEV=1 go run .` for a
local run. First start with an empty DB prints `Bootstrap admin: <url>`.
Format SQL files with `dprint fmt -c ~/.dprint.json db/*.sql` before committing; dprint is not
in pre-push or CI yet.

## Configuration

Env vars only, loaded from `.env` in dev (`godotenv/autoload`), parsed
once into `config` in `main.go`. Never read `os.Getenv` elsewhere.

| Variable | Default | Meaning |
| --- | --- | --- |
| `PUBLIC_URL` | `http://localhost:8080` | External origin; also WebAuthn RP ID/origin |
| `APP_NAME` | `msg` | Titles, manifest, RP name |
| `STATE_DIRECTORY` | `data` | Holds `msg.db`, temp files, fake S3 objects |
| `ADMIN_USERNAME` | `admin` | Bootstrap admin username |
| `DEV` | unset | `1`: livereload, verbose error pages |
| `S3_ENDPOINT` | required | `https://host` or literal `fake` |
| `S3_REGION` | `us-east-1` | |
| `S3_BUCKET` | required unless fake | |
| `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` | required unless fake | |
| `S3_PATH_STYLE` | `true` | `false`: virtual-hosted URLs |
| `S3_URL_VALIDITY` | `7d` | Signed-URL validity; 7d is most providers' max |
| `MAX_UPLOAD_SIZE` | `100MB` | Largest accepted upload (binary units) |
| `IMAGE_FORMAT` | `webp` | `webp`, `avif`, `jpeg` |
| `IMAGE_RESOLUTION` | `4k` | Long-edge cap |
| `VIDEO_FORMAT` | `h264` | `h264` or `av1`, MP4 + AAC always |
| `VIDEO_RESOLUTION` | `1080p` | Long-edge cap |
| `ADDR`, `PORT`, `LISTEN_FDS`, `TLS_*` | | Handled by `lands` |

Resolution long edges (px): `4k` 3840, `1440p` 2560, `1080p` 1920,
`720p` 1280, `480p` 854. Never upscale. Master secret and VAPID key are
generated on first start and stored in `config`.

## Architecture

### Request handling

- Handlers are `func (a *app) name(w http.ResponseWriter, r *http.Request) error`.
  Routes registered in `run()` via `a.wrap(access, handler)`; path strings
  are `p...` constants at the top of `main.go`. Access: `accPublic`,
  `accUser`, `accInvite`, `accGroup`, `accAdmin`. Admin passes every check.
- `wrap` loads the session (`*User` via `userFrom(ctx)`), enforces access,
  turns errors into responses. Return `httpErr(code, "msg")` for expected
  failures; anything else is logged `%+v`, shown as generic 500 (stack
  only when `DEV=1`).
- Invisible resources get 404, not 403.
- State changes are POST forms + 303 redirect (post/redirect/get), except
  `POST /settings/desktop`, which answers the settings page with its token.
  Feedback via the flash cookie (see bento).
- CSRF: `http.NewCrossOriginProtection()` around the whole mux. No
  state-changing GETs. Wrap cross-boundary errors with `serr.Wrap`.

### Database

- Timestamps are `INTEGER` unix seconds, always passed from Go via
  `a.now()` (`ts()`); never SQL time functions or column defaults. Tests
  replace `a.now`. `at(i)` converts a column back to a `time.Time`.
- Queries are SQL in `db/query.sql`; `sqlc generate` (via `go generate
  ./...`, enforced by pre-push) produces the models and `*Queries`
  methods. Nullable columns are `*T` (`emit_pointers_for_null_types`).
  No ORM, no `Include`: a query returns a flat row and callers assemble
  relations in Go (`loadLatest`, `assembleMessages`). A query used in more
  than one place gets a helper, not
  a copy. Missing rows are `sql.ErrNoRows`; constraint failures are
  `isUniqueErr`.
- `a.db` is a shared `*sql.DB`, `a.q` its `*Queries`. Multi-statement
  writes: `a.tx(ctx, func(q *Queries) error {...})`, using `q` inside.
  DSN sets `_txlock=immediate`.
- A schema change is a new `db/NNN_name.sql` migration plus matching
  queries; never edit a committed migration.
- Status text: `files.status` uploading/pending/processing/ready/failed;
  `files.kind` image/video/audio/other/preview (`audio` = voice only);
  `previews.status` pending/ready/failed.

### Auth and permissions

- User: `username` (`^[a-z0-9][a-z0-9_.-]{1,31}$`) + random 16-byte
  `handle` (WebAuthn user handle). Sign-in is discoverable credentials.
- Session cookie: `{UserID, CredentialID, IssuedAt}`, bound to a passkey:
  each request joins on `credentials`, so deleting a passkey ends its
  sessions. Renewed after 24h, expires after 90h.
- `invites` rows are single-use sign-up URLs. `user_id` set = "add
  passkey" link for an existing user. Deleted when used or revoked.
- Permissions are booleans on `users`: `perm_admin`, `perm_invite`,
  `perm_group`. Check via `a.wrap` or helpers in `auth.go`, never by
  reading columns in a handler.
- Group access via `a.chatAccess(ctx, user, chatID)`: returns chat,
  membership, manage rights. Groups: view = member or admin; post/react/
  upload/archive/snooze = member only; manage (rename, add/remove) =
  admin, or creator while holding `perm_group`. DMs: the two members
  only, for everything; nothing to manage.
- Messages: edited by author only; deleted by author or an admin who can
  view the chat. Archive state and snoozes are private; never render or
  reveal them to anyone else.

### Live updates and the morph contract

- `GET /events` is an SSE stream carrying no data, only pings meaning
  "something you can see changed". On a ping the browser re-fetches the
  current URL as a full page, extracts `#app`, and morphs it with paxi.
  No partial renders and no JSON views, except the watch's.
- `data-morph` forms/links submit via `fetch` + refresh; they must still
  work as ordinary forms. After any visible change, call
  `a.notifyChat(ctx, chatID)`.
- paxi matches by `id` among siblings: every repeated element or
  state-holding element (inputs, `details`, video) needs a stable, unique
  `id` from its DB id (`m123`, `m123-reactions`, `chat-5`). Never derive
  ids from list position. Elements that come and go (e.g. `#earlier`)
  are always rendered, `hidden` when unneeded, or paxi reorders siblings.
- Markup is a pure function of DB state + URL. No random values, current
  time, or per-request nonces inside `#app`. Media URLs are always
  `/f/{fileID}/{variant}`, never signed S3 URLs.

### Desktop app (`cmd/msgd`)

Own `go.mod`; `./...`, hooks and CI do not see it. Built with MyGo.
Opens `GET /events?messages=1`: no pings; each new message in the user's
chats (own too, with `mine`) is an `eventMessage` JSON with the message
id as SSE event id. Reconnect with `Last-Event-ID` replays what was
missed, at most `maxReplay`. `eventMessage` fields are msgd's API: add,
never change. Members only; an admin viewing a group is not sent its
messages. msgd signs in with a token from the Desktop app section of
`/settings`: `a.sessionToken`, a session cookie value bound to the
browser's passkey, stored nowhere server-side. It sends it as cookie `s`
and keeps the renewed one.

### Watch app (`watch/`, `watch.go`)

Wear OS, plain Java, built by `watch/build.sh` with no Gradle; hooks/CI
do not see it. Shows chats, text and voice messages; sends voice only.
Sign-in: QR code of `/w/{code}`, code = hash of a watch-only secret. A
signed-in user confirms; the watch picks up the token by waiting on
`POST /watch/pair` with the secret. Approved tokens live in memory
(`a.pairs`) for `pairTTL`. `GET /watch/chats` and `GET /watch/c/{id}`
are the only JSON views, with ETag for cheap refreshes; their fields are
the watch's API: add, never change. Voice goes through `/upload/init`
(`voice: true`), part URL, `/upload/complete`, recorded as Ogg Opus.

### Media

Browser <-> S3 directly: uploads are multipart with presigned part URLs;
downloads are a 302 from `/f/{id}/{variant}` to a presigned GET.
Variants: `o` original, `c` converted, `p` poster. Object keys
`<files.s3_prefix>/original|/converted|/poster`; content type, one-year
`Cache-Control`, `Content-Disposition` are object metadata at creation.
Presigned GETs are time-quantised so the same object yields the same URL
for a long window. Originals are kept; images, videos and voice messages
are converted by a background worker. A voice message is an upload with
`voice: true` at `/upload/init`; while uploading, `files.kind` is `audio`
only to carry the claim, and `mediaKind` accepts it only for recording
containers (WebM, Ogg, MP4), else treats bytes as they say. Converter
keeps the first audio track only, writes Opus mono 24 kbps in MP4
(`audio/mp4`) - efficient for speech, played by browsers, Android/Wear
OS, iOS 17+. Never part of an album. While `uploading`, the chat page
shows only the uploader a placeholder `#u{fileID}` after the newest
message, shaped by a filename guess (`uploadKind`); `/upload/init` and
dropping an upload ping only the uploader. "Bytes downloaded" is counted
in `/f/` (variant size per redirect) - an estimate.

### Pictures and group icons

Profile pictures and group icons share one flow. Chosen/cropped in the
browser (`#crop` on settings / group info, `main.js`, no library); only
the chosen square is posted as a JPEG data URL <=512px in a normal form
field. `decodeAvatar` in `auth.go` re-decodes and re-encodes, so stored
bytes are always written by this server (no ImageMagick). Stored in
SQLite (`avatars` / `chat_icons`), `users.avatar` / `chats.icon` are
content-derived names (`''` = none). Served to signed-in users from
`/avatar/{userID}/{name}` and `/c/{id}/icon/{name}` (viewers only) with
immutable cache; a change means a new URL. Always render via `avatar(...)`
/ `groupIcon(...)` in `ui.go` (initial fallback for avatars); user-list
queries select `users.avatar` next to the username. `picturePicker(...)`
in `ui.go` is the only such control; at most one per page; while its
dialog is open, `refresh()` waits, or a morph wipes the canvas.

### Hooks other features extend

- `a.afterMessage(ctx, chat, msg)` runs after a message commits - the only
  place for its side effects (ping, link preview, push). Add there.
- Editing a message calls `a.refreshPreview` then `a.notifyChat` in
  `messageEditPost`.
- `a.deleteMessage(ctx, chat, msg)`: the only place a message is removed;
  also removes its file, preview image and S3 objects. Deletes are hard.
- `a.messageMenu(...)` builds the per-message popover (`m{id}-menu`).
  New per-message actions go there.
- `a.pushTo(userID, payload)` is the only way a push is sent.
- `a.bg` (`sync.WaitGroup`) + `a.ctx` (cancelled on shutdown): every
  background goroutine starts via `a.bg.Go` and returns when `a.ctx` is
  done; long-lived handlers (SSE) watch `a.ctx` too.
- Stats change only through `a.statUser` and `a.statChat`.

## JavaScript inventory

`assets/main.js` may contain only these, each a small block driven by a
`data-*` attribute. No frameworks, no build step, no inline scripts or
inline handlers (CSP forbids them):

1. Passkey create/get (`navigator.credentials`).
2. Service worker registration, push subscribe/unsubscribe, closing this
   device's notifications for the open chat while visible.
3. `refresh()`: fetch current URL, morph `#app`.
4. `EventSource` for `/events`, closed while the tab is hidden.
5. `data-morph` form/link enhancement (including closing the popover a
   submitted form sits in).
6. Chunked upload to S3 with progress ring, from attach button or paste.
7. Enter to send in composer on fine-pointer devices.
8. Set the `tz` cookie from the browser time zone.
9. Select all on focus for copyable link fields.
10. Crop dialog for pictures/icons: draw chosen image on canvas, move/
    resize square selection, post cropped JPEG.
11. Drop a `#m{id}` fragment from the URL with `history.replaceState`
    once the reader scrolls away or sends.
12. On the media page, scroll the thumbnail strip to the shown item.
13. Voice recording (`MediaRecorder`) from the mic button: hold to
    record, slide up to lock, sideways/Escape to delete, then upload via
    the queue of item 6.
14. Voice playback through one `Audio` element outside `#app`, speed
    (1, 1.25, 1.5, 2) in `localStorage`, auto-advance while the next
    message is also voice. `syncVoice()` marks players after refresh.
15. Message menu: one popover sheet outside `#app`, filled on click from
    the hidden `#menu-tpl` for the button's message (`data-menu`,
    `data-can`, `data-due`).

`assets/sw.js` handles `push` and `notificationclick` only. No caching,
no `fetch` handler. On activate it deletes caches left by the reverted
PWA worker and, if any, reloads open pages.

## HTML and CSS

Build markup with gomponents; never pass user text to `g.Raw`. CSP is
`default-src 'self'` plus the S3 origin for images/media/connect. No
inline `style` or scripts; use classes. One stylesheet `assets/main.css`,
design tokens as custom properties on `:root`, light/dark via
`prefers-color-scheme`, mobile-first, one breakpoint at 48rem. Every
`<img>` in a chat has `loading="lazy"`, `decoding="async"`, `width` and
`height` - except chat-list/pane-header pictures (`avatarNow`,
`groupIconNow`), which load at once for the first frame of transitions.
Chat names always go through `a.chatTitle`. Every page except home has a
visible back link (installed iOS apps have no browser back). Use real
controls: `<button>` in `<form>`, `<a>` for navigation, `popover` for
pickers, `<details>` for disclosure.

## Security

- Authorise every handler via the helpers. New-route tests must include
  signed-out, non-member, and member requests.
- Requests to user-supplied URLs (link previews, push endpoints) go
  through `a.safeTransport()` in `media.go` (public addresses only).
  Never `http.DefaultClient` or a plain `http.Client` for such URLs.
- Log requests by route pattern (`logRoute`), never path (paths hold
  invite tokens). Strip URLs from client errors with `withoutURL`.
- Never let ImageMagick/ffmpeg pick the input format: sniff bytes in Go,
  pass an explicit format (`jpeg:path`, `-f mov`), argv slice only
  (never a shell), always a timeout.
- Uploaded originals are served only as `application/octet-stream` +
  `Content-Disposition: attachment`. Verify client-claimed sizes against
  S3 before trusting them. Never log invite tokens (except the bootstrap
  URL), cookies, or push keys.

## Testing

- No DB mocks. `newTestApp(t)` in `main_test.go` builds a real `*app` on
  a temp SQLite file, fake S3, fake push sender, fixed clock. Helpers
  there create users, sessions, groups, messages.
- `newTestApp` calls `t.Parallel()`; every app test runs in parallel on
  its own DB. `newTestAppIn(t, dir)` does not: a test making several
  apps calls `t.Parallel()` itself and uses it for each; a sequential
  test (calls `t.Setenv`, or loads one DB hard) uses it and says why.
- Test through HTTP: build a request, call the handler, assert status,
  redirect, and DB. Assert HTML by substring checks on ids/text, not
  whole documents. Passkey flows via `virtualwebauthn` (see bento).
- Tests needing `magick`/`ffmpeg` skip when the binary is missing, and
  must run when present. Every bug fix gets a test that fails without it.
