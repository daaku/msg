package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/daaku/ensure"
)

// pairRequest is the watch waiting for its secret to be approved.
func (ta *testApp) pairRequest(ctx context.Context, secret string) *httptest.ResponseRecorder {
	b, err := json.Marshal(watchPairIn{Secret: secret})
	ensure.Nil(ta.t, err)
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, pWatchPair, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	return ta.do(r)
}

func TestWatchPair(t *testing.T) {
	ta := newTestApp(t)
	alice := ta.newUser("alice", "group")
	bob := ta.newUser("bob")
	chat := ta.newChat(alice, "Team", bob)
	ta.newMessage(chat, bob, "hello watch")
	secret := strings.Repeat("abcd", 10)
	code := watchCode(secret)

	// nothing approved yet: the wait ends empty
	c, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	w := ta.pairRequest(c, secret)
	ensure.DeepEqual(t, w.Code, http.StatusOK)
	ensure.DeepEqual(t, strings.TrimSpace(w.Body.String()), "{}")

	// the phone sees the confirmation page
	w = ta.get(pWatchLink+code, ta.as(alice))
	ensure.DeepEqual(t, w.Code, http.StatusOK)
	ensure.StringContains(t, w.Body.String(), "as alice")
	ensure.DeepEqual(t, ta.get(pWatchLink+"bad", ta.as(alice)).Code, http.StatusNotFound)

	// the watch is waiting when the phone confirms
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- ta.pairRequest(t.Context(), secret) }()
	time.Sleep(20 * time.Millisecond)
	w = ta.post(pWatchLink+code, nil, ta.as(alice))
	ensure.DeepEqual(t, w.Code, http.StatusSeeOther)
	w = <-done
	var out struct{ Token string }
	ensure.Nil(t, json.Unmarshal(w.Body.Bytes(), &out))
	ensure.True(t, out.Token != "")

	// the token is taken once, and only with the secret
	c2, cancel2 := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel2()
	ensure.DeepEqual(t, strings.TrimSpace(ta.pairRequest(c2, secret).Body.String()), "{}")
	ta.post(pWatchLink+code, nil, ta.as(alice))
	c3, cancel3 := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel3()
	ensure.False(t, strings.Contains(ta.pairRequest(c3, code+code).Body.String(), "token"))

	// the token is a session of alice
	watch := withHeader("Cookie", "s="+out.Token)
	w = ta.get(pWatchChats, watch)
	ensure.DeepEqual(t, w.Code, http.StatusOK)
	ensure.StringContains(t, w.Body.String(), `"title":"Team","last":"hello watch"`)

	// an unchanged view is a 304
	w2 := ta.get(pWatchChats, watch, withHeader("If-None-Match", w.Header().Get("ETag")))
	ensure.DeepEqual(t, w2.Code, http.StatusNotModified)
	ensure.DeepEqual(t, w2.Body.Len(), 0)

	// a bad secret is refused
	ensure.DeepEqual(t, ta.pairRequest(t.Context(), "short").Code, http.StatusBadRequest)
}

func TestWatchChatView(t *testing.T) {
	ta := newTestApp(t)
	alice := ta.newUser("alice", "group")
	bob := ta.newUser("bob")
	chat := ta.newChat(alice, "Team", bob)
	ta.newMessage(chat, bob, "first")
	ta.mediaMessage(bob, chat, kindImage)
	ta.upload(bob, chat, "doc.bin", []byte("x"))
	voice := ta.mediaMessage(alice, chat, kindAudio)
	_, err := ta.app.db.ExecContext(t.Context(),
		"UPDATE files SET duration = 7 WHERE id = ?", *voice.FileID)
	ensure.Nil(t, err)
	pending := ta.mediaMessage(bob, chat, kindAudio)
	_, err = ta.app.db.ExecContext(t.Context(),
		"UPDATE files SET status = 'pending' WHERE id = ?", *pending.FileID)
	ensure.Nil(t, err)

	failed := ta.mediaMessage(bob, chat, kindAudio)
	_, err = ta.app.db.ExecContext(t.Context(),
		"UPDATE files SET status = 'failed' WHERE id = ?", *failed.FileID)
	ensure.Nil(t, err)

	w := ta.get(pWatchChat+idStr(chat.ID), ta.as(alice))
	ensure.DeepEqual(t, w.Code, http.StatusOK)
	var out struct {
		Title    string
		Messages []watchMessage
	}
	ensure.Nil(t, json.Unmarshal(w.Body.Bytes(), &out))
	ensure.DeepEqual(t, out.Title, "Team")
	ensure.DeepEqual(t, len(out.Messages), 4) // the picture and the file are left out
	ensure.DeepEqual(t, out.Messages[0].Text, "first")
	ensure.DeepEqual(t, out.Messages[0].From, "bob")
	ensure.DeepEqual(t, out.Messages[1].Voice, filePath(*voice.FileID, "c"))
	ensure.DeepEqual(t, out.Messages[1].Duration, int64(7))
	ensure.True(t, out.Messages[1].Mine)
	ensure.True(t, out.Messages[2].Pending)
	ensure.DeepEqual(t, out.Messages[2].Voice, "")
	ensure.DeepEqual(t, out.Messages[3].Text, "Voice message failed")
	ensure.DeepEqual(t, out.Messages[3].Voice, "")
	ensure.False(t, out.Messages[3].Pending)
}
