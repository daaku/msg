package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/daaku/serr"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// The watch app (watch/) signs in by showing a QR code of /w/{code}. The
// code is a hash of a secret only the watch knows. A signed in phone that
// opens the link and confirms leaves a session token for the code, and the
// watch, waiting on POST /watch/pair with the secret, picks it up. Seeing
// the code is not enough to get the token.
//
// Once signed in, the watch sends the session cookie as the desktop app
// does, and reads the two small JSON views below. It sends voice messages
// through the same upload endpoints as the browser.

const (
	pairTTL   = 5 * time.Minute
	pairWait  = 25 * time.Second
	watchPage = 40 // messages in GET /watch/c/{id}
)

var watchCodeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

// watchCode is the code shown in the QR code for the watch's secret.
func watchCode(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

type pairing struct {
	token   string
	expires time.Time
}

// pairs holds approved pairings until the watch picks them up. Only signed
// in users add to it.
type pairs struct {
	mu   sync.Mutex
	m    map[string]pairing
	wake chan struct{} // closed and replaced on every approval
}

func newPairs() *pairs {
	return &pairs{m: map[string]pairing{}, wake: make(chan struct{})}
}

func (p *pairs) approve(code, token string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c, v := range p.m {
		if now.After(v.expires) {
			delete(p.m, c)
		}
	}
	p.m[code] = pairing{token: token, expires: now.Add(pairTTL)}
	close(p.wake)
	p.wake = make(chan struct{})
}

// take returns and forgets the token for code, or returns a channel that is
// closed on the next approval.
func (p *pairs) take(code string, now time.Time) (string, <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := p.m[code]; ok {
		delete(p.m, code)
		if !now.After(v.expires) {
			return v.token, nil
		}
	}
	return "", p.wake
}

func (a *app) watchLink(w http.ResponseWriter, r *http.Request) error {
	code := r.PathValue("code")
	if !watchCodeRe.MatchString(code) {
		return errNotFound
	}
	user := userFrom(r.Context())
	return a.pageSimple(w, r, "Sign in a watch", backLink(pHome, "Home"),
		h.P(g.Textf("This signs in the watch that showed you this code as %s.", user.Username)),
		h.P(h.Class("muted"), g.Text("Only continue if you just scanned it from your own watch. "+
			"The watch signs in with this device's passkey: deleting that passkey signs it out.")),
		h.Form(h.Method("post"), h.Action(pWatchLink+code),
			h.Button(h.Class("btn"), g.Text("Sign in the watch"))),
	).Render(w)
}

func (a *app) watchLinkPost(w http.ResponseWriter, r *http.Request) error {
	code := r.PathValue("code")
	if !watchCodeRe.MatchString(code) {
		return errNotFound
	}
	ctx := r.Context()
	tok, err := a.sessionToken(userFrom(ctx).ID, credentialFrom(ctx))
	if err != nil {
		return err
	}
	a.pairs.approve(code, tok, a.now())
	return a.flash(w, r, pHome, Flash{Kind: flashSuccess, Content: "The watch is signed in."})
}

type watchPairIn struct {
	Secret string `json:"secret"`
}

// watchPair waits up to pairWait for the code of the secret to be
// approved. It answers {"token": "..."} once it is, and {} before.
func (a *app) watchPair(w http.ResponseWriter, r *http.Request) error {
	var in watchPairIn
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil ||
		len(in.Secret) < 32 {
		apiError(w, r, httpErr(http.StatusBadRequest, "The request was not understood."))
		return nil
	}
	code := watchCode(in.Secret)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(r.Context(), pairWait)
	defer cancel()
	for {
		tok, wake := a.pairs.take(code, a.now())
		if tok != "" {
			return writeJSON(w, map[string]string{"token": tok})
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return writeJSON(w, struct{}{})
		case <-a.ctx.Done():
			return writeJSON(w, struct{}{})
		}
	}
}

// writeWatchJSON is writeJSON with an ETag, so that the watch's refresh
// after a ping costs no body when nothing it shows changed.
func writeWatchJSON(w http.ResponseWriter, r *http.Request, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return serr.Wrap(err)
	}
	sum := sha256.Sum256(b)
	etag := `"` + base64.RawURLEncoding.EncodeToString(sum[:12]) + `"`
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(b)
	return serr.Wrap(err)
}

type watchChat struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Last  string `json:"last"`
	At    int64  `json:"at"`
}

// watchChats lists the chats the user is in and has not archived, the
// latest first.
func (a *app) watchChats(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	user := userFrom(ctx)
	chats, err := a.q.ChatsForUser(ctx, ChatsForUserParams{UserID: user.ID, Archived: false})
	if err != nil {
		return serr.Wrap(err)
	}
	out := make([]watchChat, 0, len(chats))
	for _, c := range chats {
		wc := watchChat{ID: c.Chat.ID, Title: a.chatTitle(c.Chat, user, c.Other)}
		if c.LastCreatedAt > 0 {
			wc.Last, wc.At = chatSnippet(c), c.LastCreatedAt
		}
		out = append(out, wc)
	}
	return writeWatchJSON(w, r, map[string]any{"chats": out})
}

type watchMessage struct {
	ID       int64  `json:"id"`
	From     string `json:"from"`
	Mine     bool   `json:"mine"`
	At       int64  `json:"at"`
	Text     string `json:"text,omitempty"`
	Voice    string `json:"voice,omitempty"`    // the converted recording, once ready
	Duration int64  `json:"duration,omitempty"` // seconds
	Pending  bool   `json:"pending,omitempty"`  // a voice message still converting
}

// watchChatView is the newest text and voice messages of a chat the user
// is in, oldest first. Pictures, videos and other files are left out.
func (a *app) watchChatView(w http.ResponseWriter, r *http.Request) error {
	v, err := a.chatMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	rows, err := a.q.WatchMessages(ctx, WatchMessagesParams{ChatID: v.Chat.ID, Limit: watchPage})
	if err != nil {
		return serr.Wrap(err)
	}
	slices.Reverse(rows)
	// Attach the voice files, if any, in one query.
	var fileIDs []int64
	for _, r := range rows {
		if r.Message.FileID != nil {
			fileIDs = append(fileIDs, *r.Message.FileID)
		}
	}
	files := map[int64]File{}
	if len(fileIDs) > 0 {
		fs, err := a.q.FilesByIDs(ctx, fileIDs)
		if err != nil {
			return serr.Wrap(err)
		}
		for _, f := range fs {
			files[f.ID] = f
		}
	}
	out := make([]watchMessage, 0, len(rows))
	for _, r := range rows {
		m := r.Message
		wm := watchMessage{ID: m.ID, From: r.Author, Mine: m.UserID == v.User.ID,
			At: m.CreatedAt, Text: m.Body}
		if m.FileID != nil {
			if f, ok := files[*m.FileID]; ok {
				switch f.Status {
				case statusReady:
					wm.Voice, wm.Duration = filePath(f.ID, "c"), f.Duration
				case statusFailed:
					wm.Text = "Voice message failed"
				default:
					wm.Pending = true
				}
			}
		}
		out = append(out, wm)
	}
	return writeWatchJSON(w, r, map[string]any{"title": v.Title, "dm": v.Chat.IsDM, "messages": out})
}
