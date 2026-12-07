# msg for Wear OS

A small standalone Wear OS app (Wear OS 3+, API 30+) for msg. It shows your
chats with their text and voice messages, plays voice messages, and sends
voice messages. That is all: pictures, videos and files are left out, and
there are no notifications, no new chats and no settings.

Plain Java on the platform SDK: no Gradle, no androidx, no Google Play
Services. The APK is about 40 KB and builds in a few seconds.

## Build and install

Needs a JDK 17+ and the Android SDK (`build-tools`, `platforms`). The script
uses `$ANDROID_HOME` (default `~/Android/Sdk`) and `$JAVA_HOME` (default
`~/Android/jdk` if present), always the newest build-tools and platform.

```sh
./build.sh            # -> build/msg-watch.apk
./build.sh install    # build, then adb install -r
```

It signs with the standard debug key `~/.android/debug.keystore`, creating
it if missing. Keep that file: an APK signed with another key cannot update
an installed one (uninstall first).

On the watch: Settings → System → About → tap *Build number* 7 times, then
Settings → Developer options → enable *ADB debugging* and *Wireless
debugging*.

```sh
adb pair <ip>:<pairing-port>     # once, with the code shown under "Pair new device"
adb connect <ip>:<port>
adb install -r build/msg-watch.apk
```

`MSG_TEST=1 ./build.sh install` makes a test build: plain HTTP is allowed
and the app is debuggable, for a local server reached through
`adb reverse tcp:8080 tcp:8080` as `http://localhost:8080`.

## Sign in

1. Open the app and enter the server, `chat.example.com`.
2. The watch shows a QR code. Scan it with a phone (or any device) already
   signed in to msg. It opens `/w/<code>`; tap *Sign in the watch*.
3. The watch signs in within a second or two.

The watch makes a secret and shows a hash of it. The phone's confirmation
leaves a session token for that hash on the server for 5 minutes, and only
the watch, which sends the secret, can take it. So a photo of the QR code
is not enough to sign in. The session is bound to the phone's passkey, like
the desktop app's token: deleting that passkey signs the watch out. *Sign out*
at the bottom of the chat list forgets the session on the watch.

## Use

- The chat list shows your chats, the latest first, without archived ones.
- In a chat, tap a voice message to play or pause it. The voice messages
  that follow it play one after another. Tap the speed under the title to
  cycle 1×, 1.25×, 1.5×, 2×.
- Tap the microphone to record, ✓ to send, ✕ to throw it away. Leaving the
  app while recording throws the recording away.

## Battery

- While a screen of the app is showing, it keeps the server's event stream
  open (`/events`, a heartbeat every 25s) and fetches the view again on each
  ping. The views carry an ETag, so a refresh with nothing new is a 304
  without a body.
- When the app leaves the screen, the stream closes, playback and recording
  stop, and nothing else runs, with one exception: sending recorded voice
  messages.
- A recording goes to an outbox on the watch first. An expedited JobScheduler
  job that needs a network sends it, retrying with backoff, also after a
  reboot. The upload's progress is kept beside the file, so a retry resumes
  rather than sending it twice.
- Recordings are Ogg Opus, mono, 16 kHz, 24 kbps. The server converts them
  like any other voice message. Played recordings are cached, up to 30.

## Server API

The app uses the session cookie `s`, keeping the one the server renews.

- `POST /watch/pair` `{"secret": "..."}`: waits up to 25s, then answers
  `{"token": "..."}` or `{}`.
- `GET /w/{code}`, `POST /w/{code}`: the confirmation page on the phone.
- `GET /watch/chats`: `{"chats": [{"id", "title", "last", "at"}]}`.
- `GET /watch/c/{id}`: `{"title", "dm", "messages": [{"id", "from", "mine",
  "at", "text", "voice", "duration", "pending"}]}`, the newest 40 text and
  voice messages, oldest first. `voice` is the `/f/{id}/c` path of a
  converted recording; `pending` means it is still converting.
- `GET /events?chat={id}`: the same event stream as the browser's.
- `/upload/init` with `voice: true`, the part URL, `/upload/complete`: as
  the browser sends a voice message.
