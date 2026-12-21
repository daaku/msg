package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"database/sql"
	"github.com/daaku/serr"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// Uploads go from the browser straight to S3 as a multipart upload with
// presigned part URLs. This file is a trust boundary: nothing the client
// says about a file's size or type is believed. The size is checked against
// what S3 actually holds, and the type comes from the first bytes.

const (
	partSize       = 8 << 20 // S3 needs at least 5 MiB for all but the last part
	partURLExpiry  = 6 * time.Hour
	staleUploadAge = 24 * time.Hour
	sniffLength    = 4096
	maxFileName    = 200

	cacheForever = "private, max-age=31536000, immutable"
)

// fileKind is files.kind, fileStatus is files.status and previewStatus is
// previews.status. Distinct types keep a kind from being compared with a
// status, or a file's status with a preview's.
type (
	fileKind      = string
	fileStatus    = string
	previewStatus = string
)

const (
	kindImage   fileKind = "image"
	kindVideo   fileKind = "video"
	kindAudio   fileKind = "audio" // a voice message
	kindOther   fileKind = "other"
	kindPreview fileKind = "preview"

	statusUploading  fileStatus = "uploading"
	statusPending    fileStatus = "pending"
	statusProcessing fileStatus = "processing"
	statusReady      fileStatus = "ready"
	statusFailed     fileStatus = "failed"

	previewPending previewStatus = "pending"
	previewReady   previewStatus = "ready"
	previewFailed  previewStatus = "failed"
)

func fileKey(f File, variant string) string { return f.S3Prefix + "/" + variant }

// sniffMedia decides how a file is treated from its first bytes. It returns
// the kind and the explicit format name the converters are told to use. The
// file name and the browser's content type play no part.
func sniffMedia(head []byte) (kind fileKind, format string) {
	has := func(off int, s string) bool {
		return len(head) >= off+len(s) && string(head[off:off+len(s)]) == s
	}
	switch {
	case has(0, "\xff\xd8\xff"):
		return kindImage, "jpeg"
	case has(0, "\x89PNG\r\n\x1a\n"):
		return kindImage, "png"
	case has(0, "GIF87a"), has(0, "GIF89a"):
		return kindImage, "gif"
	case has(0, "RIFF") && has(8, "WEBP"):
		return kindImage, "webp"
	case has(0, "RIFF") && has(8, "AVI "):
		return kindVideo, "avi"
	case has(0, "\x1a\x45\xdf\xa3"):
		return kindVideo, "matroska"
	case has(4, "ftyp") && len(head) >= 12:
		switch string(head[8:12]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1":
			return kindImage, "heic"
		case "avif", "avis":
			return kindImage, "avif"
		case "M4A ", "M4B ":
			return kindOther, ""
		}
		return kindVideo, "mov"
	}
	return kindOther, ""
}

// audioInputs are the only demuxers ffmpeg is told to use for a voice
// message: what MediaRecorder writes in Chrome (WebM), Firefox (Ogg) and
// Safari (MP4). As with video, ffmpeg never picks one itself.
var audioInputs = map[string]bool{"matroska": true, "ogg": true, "mov": true}

// mediaKind is sniffMedia for an upload that may be a voice message. voice
// is the composer's claim that the file is a recording from its microphone
// button. The claim only chooses the conversion: the bytes must still be a
// container a recording comes in, and the converter keeps nothing but the
// first audio track. Anything else is treated as what its bytes say.
func mediaKind(head []byte, voice bool) (kind fileKind, format string) {
	kind, format = sniffMedia(head)
	if !voice {
		return kind, format
	}
	switch {
	case len(head) >= 4 && string(head[:4]) == "OggS":
		format = "ogg"
	case len(head) >= 8 && string(head[4:8]) == "ftyp":
		format = "mov" // an M4A brand is kindOther to sniffMedia
	}
	if audioInputs[format] {
		return kindAudio, format
	}
	return kind, format
}

// cleanFileName keeps the base name, drops control characters and cuts the
// result to maxFileName bytes on a rune boundary.
func cleanFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	for len(name) > maxFileName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || name == "/" {
		return "file"
	}
	return name
}

// fileSnippet is the one line description of a file message.
func fileSnippet(kind fileKind, name string) string {
	switch kind {
	case kindImage:
		return "📷 Photo"
	case kindVideo:
		return "🎬 Video"
	case kindAudio:
		return "🎤 Voice message"
	}
	return "📎 " + name
}

// JSON endpoints

func apiError(w http.ResponseWriter, r *http.Request, err error) {
	code, msg := http.StatusInternalServerError, "Something went wrong."
	if he, ok := errors.AsType[*httpError](err); ok {
		code, msg = he.code, he.msg
	} else {
		fmt.Fprintf(os.Stderr, "%s: %+v\n", logRoute(r), err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// api adapts a handler that reads a JSON body into in and answers JSON.
func api[In any](f func(r *http.Request, in In) (any, error)) handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in In
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err := dec.Decode(&in); err != nil {
			apiError(w, r, httpErr(http.StatusBadRequest, "The request was not understood."))
			return nil
		}
		out, err := f(r, in)
		if err != nil {
			apiError(w, r, err)
			return nil
		}
		return writeJSON(w, out)
	}
}

func (a *app) wakeMedia() {
	select {
	case a.mediaWake <- struct{}{}:
	default:
	}
}

// lockFile serialises work on one file within this process, so two
// concurrent completes of the same upload cannot both run.
func (a *app) lockFile(id int64) (unlock func()) {
	v, _ := a.fileLocks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

type uploadInitIn struct {
	Chat  int64  `json:"chat"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Voice bool   `json:"voice"` // recorded with the composer's microphone button
}

type uploadInitOut struct {
	File     int64    `json:"file"`
	PartSize int64    `json:"partSize"`
	URLs     []string `json:"urls"`
}

func partCount(size int64) int { return int((size + partSize - 1) / partSize) }

func (a *app) uploadInit(r *http.Request, in uploadInitIn) (any, error) {
	ctx := r.Context()
	user := userFrom(ctx)
	chat, member, _, err := a.chatAccess(ctx, user, in.Chat)
	if err != nil {
		return nil, err
	}
	if !member {
		return nil, errNotFound
	}
	if in.Size < 1 {
		return nil, httpErr(http.StatusBadRequest, "The file is empty.")
	}
	if in.Size > a.cfg.MaxUploadSize {
		return nil, httpErr(http.StatusRequestEntityTooLarge,
			"The file is larger than the "+fmtBytes(a.cfg.MaxUploadSize)+" limit.")
	}
	name := cleanFileName(in.Name)
	prefix := hex.EncodeToString(randBytes(16))
	key := prefix + "/original"
	// Originals are only ever served as opaque downloads, whatever they are.
	uploadID, err := a.s3.createMultipart(ctx, key, http.Header{
		"Content-Type":        {"application/octet-stream"},
		"Content-Disposition": {"attachment; filename*=UTF-8''" + s3Escape(name, false)},
		"Cache-Control":       {cacheForever},
	})
	if err != nil {
		return nil, err
	}
	// Until the upload is complete, kind only remembers the voice claim for
	// mediaKind.
	kind := kindOther
	if in.Voice {
		kind = kindAudio
	}
	file, err := a.q.FileCreate(ctx, FileCreateParams{
		ChatID: chat.ID, UserID: user.ID, Kind: kind, Status: statusUploading,
		Name: name, S3Prefix: prefix, UploadID: uploadID, Size: in.Size,
		CreatedAt: ts(a.now()),
	})
	if err != nil {
		_ = a.s3.abortMultipart(context.WithoutCancel(ctx), key, uploadID)
		return nil, serr.Wrap(err)
	}
	// The uploader's pages show a placeholder while it is in flight.
	a.hub.notifyUsers(user.ID)
	out := uploadInitOut{File: file.ID, PartSize: partSize}
	for n := 1; n <= partCount(in.Size); n++ {
		out.URLs = append(out.URLs, a.s3.presignPart(key, uploadID, n, partURLExpiry))
	}
	return out, nil
}

type uploadFileIn struct {
	File int64 `json:"file"`
}

var okJSON = map[string]bool{"ok": true}

// dropUpload aborts the multipart upload and removes the row.
func (a *app) dropUpload(ctx context.Context, f File) {
	ctx = context.WithoutCancel(ctx)
	if err := a.s3.abortMultipart(ctx, fileKey(f, "original"), f.UploadID); err != nil {
		fmt.Fprintf(os.Stderr, "abort upload %d: %v\n", f.ID, err)
	}
	_, err := a.q.FileDeleteUploading(ctx, f.ID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "delete upload %d: %v\n", f.ID, err)
	}
	a.hub.notifyUsers(f.UserID) // takes its placeholder away
}

// checkParts verifies that S3 holds exactly the parts a file of the declared
// size is made of.
func checkParts(parts []s3Part, size int64) bool {
	n := partCount(size)
	if len(parts) != n {
		return false
	}
	var sum int64
	for i, p := range parts {
		if p.Number != i+1 || p.Size < 1 || (i < n-1 && p.Size != partSize) {
			return false
		}
		sum += p.Size
	}
	return sum == size
}

func (a *app) uploadComplete(r *http.Request, in uploadFileIn) (any, error) {
	ctx := r.Context()
	user := userFrom(ctx)
	defer a.lockFile(in.File)()

	f, err := a.uploading(ctx, in.File)
	if err != nil {
		return nil, err
	}
	file := *f
	// The user must still be a member now, not only when the upload began.
	chat, member, _, err := a.chatAccess(ctx, user, file.ChatID)
	if err != nil {
		if httpStatus(err) == http.StatusNotFound {
			a.dropUpload(ctx, file)
		}
		return nil, err
	}
	if !member {
		a.dropUpload(ctx, file)
		return nil, errNotFound
	}

	key := fileKey(file, "original")
	parts, err := a.s3.listParts(ctx, key, file.UploadID)
	if err != nil {
		return nil, err
	}
	if !checkParts(parts, file.Size) {
		a.dropUpload(ctx, file)
		return nil, httpErr(http.StatusBadRequest, "The upload does not match the file.")
	}
	if err := a.s3.completeMultipart(ctx, key, file.UploadID, parts); err != nil {
		return nil, err
	}

	rc, err := a.s3.get(ctx, key, fmt.Sprintf("bytes=0-%d", sniffLength-1))
	if err != nil {
		return nil, err
	}
	head, err := io.ReadAll(io.LimitReader(rc, sniffLength))
	rc.Close()
	if err != nil {
		return nil, serr.Wrap(err)
	}
	kind, _ := mediaKind(head, file.Kind == kindAudio)
	status := statusReady
	if converts(kind) {
		status = statusPending
	}

	err = a.tx(ctx, func(q *Queries) error {
		n, err := q.FileCompleteUpload(ctx, FileCompleteUploadParams{
			ID: file.ID, Kind: kind, Status: status,
		})
		if err != nil {
			return serr.Wrap(err)
		}
		if n == 0 {
			return errNotFound
		}
		us := UserStat{UserID: file.UserID, BytesUploaded: file.Size}
		chatStats := ChatStat{ChatID: file.ChatID, BytesUploaded: file.Size}
		switch kind {
		case kindImage:
			us.ImagesUploaded, chatStats.ImagesUploaded = 1, 1
		case kindVideo:
			us.VideosUploaded, chatStats.VideosUploaded = 1, 1
		default:
			us.FilesUploaded, chatStats.FilesUploaded = 1, 1
		}
		if err := a.statUser(ctx, q, us); err != nil {
			return err
		}
		return a.statChat(ctx, q, chatStats)
	})
	if err != nil {
		return nil, err
	}
	_, err = a.createMessage(ctx, chat, user.ID, "", &file.ID)
	if err != nil {
		return nil, err
	}
	a.wakeMedia()
	return okJSON, nil
}

func (a *app) uploadAbort(r *http.Request, in uploadFileIn) (any, error) {
	ctx := r.Context()
	defer a.lockFile(in.File)()
	if f, err := a.uploading(ctx, in.File); err == nil {
		a.dropUpload(ctx, *f)
	}
	return okJSON, nil
}

// uploading loads a file the signed in user is still uploading.
func (a *app) uploading(ctx context.Context, id int64) (*File, error) {
	f, err := a.q.FileByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil &&
		(f.UserID != userFrom(ctx).ID || f.Status != statusUploading)) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, serr.Wrap(err)
	}
	return &f, nil
}

// serving

// fileRedirect sends the browser to a signed S3 URL for one variant of a
// file and counts the bytes. The browser caches the redirect, so a device
// asks once per window per file and the count approximates real downloads.
func (a *app) fileRedirect(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	user := userFrom(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return errNotFound
	}
	file, err := a.q.FileByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return serr.Wrap(err)
	}
	if _, _, _, err := a.chatAccess(ctx, user, file.ChatID); err != nil {
		return err
	}
	var size int64
	variant := ""
	switch v := r.PathValue("variant"); {
	case v == "o" && file.Status != statusUploading && file.Size > 0:
		variant, size = "original", file.Size
	case v == "c" && file.Status == statusReady && file.ConvSize > 0:
		variant, size = "converted", file.ConvSize
	case v == "p" && file.Status == statusReady && file.PosterSize > 0:
		variant, size = "poster", file.PosterSize
	default:
		return errNotFound
	}
	u, maxAge := a.s3.presignStable(fileKey(file, variant), a.cfg.S3URLValidity)
	err = a.tx(ctx, func(q *Queries) error {
		if err := a.statUser(ctx, q, UserStat{UserID: user.ID, BytesDownloaded: size}); err != nil {
			return err
		}
		return a.statChat(ctx, q, ChatStat{ChatID: file.ChatID, BytesDownloaded: size})
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", fmt.Sprintf("private, max-age=%d", int64(maxAge.Seconds())))
	http.Redirect(w, r, u, http.StatusFound)
	return nil
}

func filePath(id int64, variant string) string {
	return fmt.Sprintf("%s%d/%s", pFile, id, variant)
}

// messageView is a message with what rendering shows: author, file,
// ready preview and reactions.
type messageView struct {
	Message
	Author    User
	File      *File
	Preview   *previewView
	Reactions []reactionView
}

func (v *messageView) media() bool {
	return v.File != nil && isMedia(*v.File)
}

type previewView struct {
	Preview
	Width, Height int64
}

type reactionView struct {
	Reaction
	Username string
}

// loadLatest loads the newest limit messages of a chat, oldest first.
func (a *app) loadLatest(ctx context.Context, chatID, limit int64) ([]*messageView, error) {
	rows, err := a.q.MessagesLatest(ctx, MessagesLatestParams{ChatID: chatID, Limit: limit})
	if err != nil {
		return nil, serr.Wrap(err)
	}
	loaded := make([]loadedMessage, 0, len(rows))
	for _, r := range rows {
		loaded = append(loaded, loadedMessage{Message: r.Message, Author: User{Username: r.AuthorUsername, Avatar: r.AuthorAvatar}})
	}
	slices.Reverse(loaded)
	return a.assembleMessages(ctx, loaded)
}

// loadRange loads the messages from..to of a chat, oldest first.
func (a *app) loadRange(ctx context.Context, chatID, from, to, limit int64) ([]*messageView, error) {
	rows, err := a.q.MessagesRange(ctx, MessagesRangeParams{
		ChatID: chatID, FromID: from, ToID: to, Limit: limit,
	})
	if err != nil {
		return nil, serr.Wrap(err)
	}
	loaded := make([]loadedMessage, 0, len(rows))
	for _, r := range rows {
		loaded = append(loaded, loadedMessage{Message: r.Message, Author: User{Username: r.AuthorUsername, Avatar: r.AuthorAvatar}})
	}
	return a.assembleMessages(ctx, loaded)
}

// loadedMessage is a message with its author, before files, previews and
// reactions are attached.
type loadedMessage struct {
	Message
	Author User
}

// assembleMessages attaches files, ready previews and reactions to rows.
func (a *app) assembleMessages(ctx context.Context, rows []loadedMessage) ([]*messageView, error) {
	ids := make([]int64, 0, len(rows))
	var fileIDs []int64
	for _, r := range rows {
		ids = append(ids, r.ID)
		if r.FileID != nil {
			fileIDs = append(fileIDs, *r.FileID)
		}
	}
	files := map[int64]File{}
	if len(fileIDs) > 0 {
		fs, err := a.q.FilesByIDs(ctx, fileIDs)
		if err != nil {
			return nil, serr.Wrap(err)
		}
		for _, f := range fs {
			files[f.ID] = f
		}
	}
	previews := map[int64]*previewView{}
	if len(ids) > 0 {
		ps, err := a.q.PreviewsForMessages(ctx, ids)
		if err != nil {
			return nil, serr.Wrap(err)
		}
		for _, pr := range ps {
			previews[pr.Preview.MessageID] = &previewView{Preview: pr.Preview, Width: pr.Width, Height: pr.Height}
		}
	}
	reactions := map[int64][]reactionView{}
	if len(ids) > 0 {
		rs, err := a.q.ReactionsForMessages(ctx, ids)
		if err != nil {
			return nil, serr.Wrap(err)
		}
		for _, r := range rs {
			reactions[r.MessageID] = append(reactions[r.MessageID], reactionView{
				Reaction: Reaction{MessageID: r.MessageID, UserID: r.UserID, Emoji: r.Emoji},
				Username: r.Username,
			})
		}
	}
	out := make([]*messageView, 0, len(rows))
	for _, r := range rows {
		v := &messageView{Message: r.Message, Author: r.Author, Preview: previews[r.ID], Reactions: reactions[r.ID]}
		if r.FileID != nil {
			if f, ok := files[*r.FileID]; ok {
				v.File = &f
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// converts reports whether files of a kind are converted by the worker.
func converts(kind fileKind) bool {
	return kind == kindImage || kind == kindVideo || kind == kindAudio
}

// isMedia reports whether fileNode shows the file itself: a picture or a
// video that has been converted.
func isMedia(f File) bool {
	return (f.Kind == kindImage || f.Kind == kindVideo) && f.Status == statusReady
}

// A picture or a video is shown no larger than this box, in CSS pixels
// (22rem by 26rem).
const (
	mediaMaxWidth  = 352
	mediaMaxHeight = 416
)

// mediaBox is the size a picture or a video of the given size is shown at:
// scaled down to fit the box, never up. The size is given to the browser as
// the width and height attributes, so the bubble around it is laid out from
// plain numbers and fits it exactly. A narrower screen shrinks it further.
func mediaBox(w, h int64) (int64, int64) {
	if w <= 0 || h <= 0 {
		return mediaMaxWidth, mediaMaxHeight
	}
	bw, bh := w, h
	if bw > mediaMaxWidth {
		bw, bh = mediaMaxWidth, max(1, (h*mediaMaxWidth+w/2)/w)
	}
	if bh > mediaMaxHeight {
		bw, bh = max(1, (w*mediaMaxHeight+h/2)/h), mediaMaxHeight
	}
	return bw, bh
}

// albums

const (
	// albumMin is how many pictures and videos in a row make an album.
	albumMin = 4
	// albumGap is the longest pause between two messages of one album.
	albumGap = 30 * time.Minute
	// albumShown is how many of an album's items the chat shows.
	albumShown = 4
)

// mediaFollows reports whether rows[k] continues a run of pictures and
// videos from rows[k-1]: it is a converted picture or video by the same
// person, sent at most albumGap later.
func mediaFollows(rows []*messageView, k int) bool {
	if k < 1 || k >= len(rows) {
		return false
	}
	prev, m := rows[k-1], rows[k]
	return m.media() && m.UserID == prev.UserID &&
		at(m.CreatedAt).Sub(at(prev.CreatedAt)) <= albumGap
}

// mediaPath is the page that shows the pictures and videos of the messages
// from..to of a chat, opened at the message at.
func mediaPath(chatID, from, to, at int64) string {
	return fmt.Sprintf("%s/media/%d/%d?at=%d", chatPath(chatID), from, to, at)
}

// mediaThumb is the small picture of a picture or a video: the converted
// picture itself, or the poster of a video. There is no smaller variant.
func mediaThumb(f File, size int) g.Node {
	variant := "c"
	if f.Kind == kindVideo {
		variant = "p"
	}
	px := strconv.Itoa(size)
	return h.Img(h.Src(filePath(f.ID, variant)), h.Alt(f.Name),
		h.Width(px), h.Height(px), h.Loading("lazy"), g.Attr("decoding", "async"))
}

// albumNode is the content of an album bubble: a grid of the first few
// pictures and videos of the run, each a link to the media page.
func albumNode(v chatView, run []*messageView, loc *time.Location) g.Node {
	first, last := run[0], run[len(run)-1]
	id := fmt.Sprintf("m%d", first.ID)
	// The bubble carries the id of its first message. The others get an
	// anchor, so that #m{id} leads here for every message of the album.
	var anchors, cells g.Group
	for _, m := range run[1:] {
		anchors = append(anchors, h.Span(h.ID(fmt.Sprintf("m%d", m.ID))))
	}
	for k, m := range run[:min(albumShown, len(run))] {
		f := *m.File
		more := k == albumShown-1 && len(run) > albumShown
		cells = append(cells, h.A(h.ID(fmt.Sprintf("%s-c%d", id, m.ID)), h.Class("album-cell"),
			h.Href(mediaPath(v.Chat.ID, first.ID, last.ID, m.ID)),
			mediaThumb(f, 176),
			// the count of the rest covers the last cell, in place of a play badge
			g.If(more, h.Span(h.Class("album-more"), g.Textf("+%d", len(run)-albumShown))),
			g.If(f.Kind == kindVideo && !more, h.Span(h.Class("album-play"), icon("play")))))
	}
	at := at(last.CreatedAt).In(loc)
	return g.Group{anchors,
		h.Div(h.ID(id+"-album"), h.Class("msg-media album"), cells,
			h.Div(h.ID(id+"-meta"), h.Class("msg-meta"),
				h.Time(h.ID(id+"-time"), h.DateTime(at.UTC().Format(time.RFC3339)),
					g.Text(at.Format("15:04")))))}
}

// chatMedia shows the pictures and videos of the messages {from}..{to} of a
// chat, one at a time, with the others in a strip below. The range must be
// a run of pictures and videos as mediaFollows defines it: anything else in
// it, and the page is not found. ?at names the message shown.
func (a *app) chatMedia(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	v, err := a.chatView(r)
	if err != nil {
		return err
	}
	from, err1 := strconv.ParseInt(r.PathValue("from"), 10, 64)
	to, err2 := strconv.ParseInt(r.PathValue("to"), 10, 64)
	if err1 != nil || err2 != nil || from < 1 || to < from {
		return errNotFound
	}
	// one more than a chat page can hold, to notice a longer range
	rows, err := a.loadRange(ctx, v.Chat.ID, from, to, maxPage+1)
	if err != nil {
		return err
	}
	if len(rows) == 0 || len(rows) > maxPage || !rows[0].media() {
		return errNotFound
	}
	for k := 1; k < len(rows); k++ {
		if !mediaFollows(rows, k) {
			return errNotFound
		}
	}

	cur := 0
	if at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64); err == nil {
		for i, m := range rows {
			if m.ID == at {
				cur = i
			}
		}
	}
	m := rows[cur]
	f := *m.File
	loc := viewerLoc(r)
	if v.Snoozes, err = a.snoozesFor(ctx, v.User.ID, rows[cur:cur+1], loc); err != nil {
		return err
	}
	first, last := rows[0].ID, rows[len(rows)-1].ID
	link := func(i int) g.Node { return h.Href(mediaPath(v.Chat.ID, first, last, rows[i].ID)) }

	// The shown item is the only one in the page at full size, and every
	// picture is lazy, so the browser fetches what is on screen and no more.
	var item g.Node
	itemID := h.ID(fmt.Sprintf("media-%d", m.ID))
	if f.Kind == kindVideo {
		item = h.Video(itemID, h.Class("gallery-item"), h.Controls(), h.PlaysInline(), h.Preload("none"),
			h.Poster(filePath(f.ID, "p")), h.Src(filePath(f.ID, "c")))
	} else {
		item = h.Img(itemID, h.Class("gallery-item"), h.Src(filePath(f.ID, "c")), h.Alt(f.Name),
			h.Width(strconv.FormatInt(f.Width, 10)), h.Height(strconv.FormatInt(f.Height, 10)),
			h.Loading("lazy"), g.Attr("decoding", "async"))
	}
	// Always rendered, hidden at either end, so the stage keeps its shape.
	step := func(id, label, iconName string, i int) g.Node {
		if i < 0 || i >= len(rows) {
			return h.A(h.ID(id), h.Class("gallery-step "+iconName), h.Hidden(""))
		}
		return h.A(h.ID(id), h.Class("gallery-step "+iconName), link(i), g.Attr("data-morph"),
			h.Aria("label", label), h.Title(label), icon(iconName))
	}
	var thumbs g.Group
	for i, tm := range rows {
		tf := *tm.File
		thumbs = append(thumbs, h.A(h.ID(fmt.Sprintf("thumb-%d", tm.ID)), h.Class("gallery-thumb"),
			link(i), g.Attr("data-morph"),
			g.If(i == cur, h.Aria("current", "true")),
			mediaThumb(tf, 64),
			g.If(tf.Kind == kindVideo, h.Span(h.Class("album-play"), icon("play")))))
	}
	at := at(m.CreatedAt)
	return a.chatPage(w, r, v.User, &v.Chat, h.Div(h.ID("gallery"), h.Class("gallery"),
		// The chat's own header, with the back link always shown. ?m= shows
		// enough of the chat to hold the album and jumps to it.
		h.Header(h.ID("gallery-head"), h.Class("pane-head gallery-head"),
			h.A(h.Class("back"), h.Href(fmt.Sprintf("%s?m=%d", chatPath(v.Chat.ID), first)),
				h.Aria("label", "Back to "+v.Title), icon("back")),
			h.Span(h.Class("pane-title"), g.Text(v.Title)),
			h.Span(h.ID("gallery-count"), h.Class("muted"), g.Textf("%d of %d", cur+1, len(rows)))),
		h.Div(h.ID("gallery-stage"), h.Class("gallery-stage"),
			item,
			step("gallery-prev", "Previous", "left", cur-1),
			step("gallery-next", "Next", "right", cur+1)),
		h.Div(h.ID("gallery-bar"), h.Class("gallery-bar"),
			h.Span(h.ID("gallery-caption"), h.Class("muted"),
				g.Text(m.Author.Username+" · "), h.Time(h.DateTime(at.UTC().Format(time.RFC3339)), g.Text(fmtTime(at, loc)))),
			a.reactionChips(v, m.Message, reactionGroups(v.User.ID, m.Reactions)),
			a.messageMenu(v, m.Message)),
		h.Nav(h.ID("gallery-strip"), h.Class("gallery-strip"), h.Aria("label", "All pictures and videos"), thumbs)))
}

// fileNode renders the attachment of a message.
func fileNode(f File) g.Node {
	bw, bh := mediaBox(f.Width, f.Height)
	width, height := h.Width(strconv.FormatInt(bw, 10)), h.Height(strconv.FormatInt(bh, 10))
	pending := f.Status == statusPending || f.Status == statusProcessing
	switch {
	case f.Kind == kindAudio && (pending || f.Status == statusReady):
		return voiceNode(f)
	case converts(f.Kind) && pending:
		return h.Div(h.Class("file-processing"),
			h.Span(h.Class("file-name"), g.Text(f.Name)),
			h.Span(h.Class("file-note"), g.Text("Processing…")))
	case f.Kind == kindImage && f.Status == statusReady:
		// width and height reserve the space, so nothing shifts on load
		src := filePath(f.ID, "c")
		return h.A(h.Class("media"), h.Href(src), h.Target("_blank"), h.Rel("noopener"),
			h.Img(h.ID(fmt.Sprintf("f%d", f.ID)), h.Src(src), width, height,
				h.Alt(f.Name), h.Loading("lazy"), g.Attr("decoding", "async")))
	case f.Kind == kindVideo && f.Status == statusReady:
		// preload none: nothing is downloaded until it is played
		return h.Video(h.ID(fmt.Sprintf("f%d", f.ID)), h.Class("media"),
			h.Controls(), h.PlaysInline(), h.Preload("none"),
			h.Poster(filePath(f.ID, "p")), width, height,
			h.Src(filePath(f.ID, "c")))
	}
	return fileDownload(f)
}

// uploadKind guesses what a file still being uploaded will be, from its
// name, so its placeholder can look like it. A voice message says so when it
// starts. The bytes decide the real kind once the upload is complete.
func uploadKind(f File) fileKind {
	if f.Kind == kindAudio {
		return kindAudio
	}
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(f.Name), ".")) {
	case "jpg", "jpeg", "png", "gif", "webp", "avif", "heic", "heif", "bmp", "tif", "tiff":
		return kindImage
	case "mp4", "m4v", "mov", "webm", "mkv", "avi", "3gp":
		return kindVideo
	}
	return kindOther
}

// uploadNodes are the placeholders for the viewer's own uploads into the
// chat that have not finished, after the newest message. Only the uploader
// sees them. first gives the first one the tail of a new run.
func uploadNodes(files []File, first bool) g.Node {
	var nodes g.Group
	for i, f := range files {
		class := "msg mine msg-upload"
		if first && i == 0 {
			class += " first"
		}
		nodes = append(nodes, h.Article(h.ID(fmt.Sprintf("u%d", f.ID)), h.Class(class),
			h.Aria("busy", "true"),
			h.Div(h.Class("msg-file"), uploadingNode(f))))
	}
	return nodes
}

// uploadingNode is the placeholder of one upload, shaped like what the
// message will show: a box for a picture or a video, a row for a voice
// message or any other file. The CSS gives it a shimmer.
func uploadingNode(f File) g.Node {
	note := h.Span(h.Class("file-note"), h.Role("status"), g.Text("Uploading…"))
	switch kind := uploadKind(f); kind {
	case kindImage, kindVideo:
		name := "image"
		if kind == kindVideo {
			name = "film"
		}
		return h.Div(h.Class("file-uploading file-uploading-media"),
			icon(name), h.Span(h.Class("file-name"), g.Text(f.Name)), note)
	case kindAudio:
		return h.Div(h.Class("file-uploading"),
			icon("mic"), h.Span(h.Class("file-name"), g.Text("Voice message")), note)
	}
	return h.Div(h.Class("file-uploading"),
		icon("file"), h.Span(h.Class("file-name"), g.Text(f.Name)),
		h.Span(h.Class("file-note"), g.Text(fmtBytes(f.Size))), note)
}

// voiceNode is the player of a voice message. main.js plays every voice
// message through one audio element of its own, outside #app, so a morph
// never touches what is playing and iOS lets playback move on to the next
// message. This markup only carries what to play and the controls; main.js
// marks the one playing after every refresh. Until the recording is
// converted the controls are disabled.
func voiceNode(f File) g.Node {
	id := fmt.Sprintf("v%d", f.ID)
	ready := f.Status == statusReady
	dur := strconv.FormatInt(f.Duration, 10)
	label := "Processing…"
	if ready {
		label = fmtDuration(f.Duration)
	}
	off := g.If(!ready, h.Disabled())
	return h.Div(h.ID(id), h.Class("voice"),
		g.If(ready, g.Group{h.Data("voice", filePath(f.ID, "c")), h.Data("duration", dur)}),
		h.Button(h.ID(id+"-play"), h.Class("voice-play"), h.Type("button"), h.Aria("label", "Play"),
			off, h.Data("voice-play", ""), icon("play"), icon("pause")),
		h.Input(h.ID(id+"-seek"), h.Class("voice-seek"), h.Type("range"), h.Min("0"), h.Max("1000"),
			h.Value("0"), h.Aria("label", "Position"), off, h.Data("voice-seek", "")),
		h.Span(h.ID(id+"-time"), h.Class("voice-time"), g.Text(label)),
		h.Button(h.ID(id+"-speed"), h.Class("voice-speed"), h.Type("button"),
			h.Aria("label", "Playback speed"), off, h.Data("voice-speed", ""), g.Text("1×")))
}

// fmtDuration formats seconds as m:ss, or h:mm:ss from an hour.
func fmtDuration(s int64) string {
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// fileDownload is a link to the original: for other files, and for media
// whose conversion failed.
func fileDownload(f File) g.Node {
	return h.A(h.Class("file-download"), h.Href(filePath(f.ID, "o")), h.Download(f.Name),
		icon("download"),
		h.Span(h.Class("file-name"), g.Text(f.Name)),
		h.Span(h.Class("file-note"), g.Text(fmtBytes(f.Size))))
}

// deleteFile removes a file row and then its objects. The database is the
// source of truth: an S3 failure is logged and leaves a harmless orphan.
func (a *app) deleteFile(ctx context.Context, q *Queries, f File) (cleanup func(), err error) {
	if err := q.FileDelete(ctx, f.ID); err != nil {
		return nil, serr.Wrap(err)
	}
	return func() {
		ctx := context.WithoutCancel(ctx)
		for _, variant := range []string{"original", "converted", "poster"} {
			if err := a.s3.del(ctx, fileKey(f, variant)); err != nil {
				fmt.Fprintf(os.Stderr, "delete object %s: %v\n", fileKey(f, variant), err)
			}
		}
	}, nil
}

// cleanStaleUploads drops uploads that were started but never finished.
func (a *app) cleanStaleUploads(ctx context.Context) {
	files, err := a.q.FilesStaleUploads(ctx, ts(a.now().Add(-staleUploadAge)))
	if err != nil {
		fmt.Fprintf(os.Stderr, "stale uploads: %+v\n", serr.Wrap(err))
		return
	}
	for _, f := range files {
		unlock := a.lockFile(f.ID)
		a.dropUpload(ctx, f)
		unlock()
	}
}

// startJanitor runs the periodic cleanup until shutdown.
func (a *app) startJanitor() {
	a.bg.Go(func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			a.cleanStaleUploads(a.ctx)
			select {
			case <-tick.C:
			case <-a.ctx.Done():
				return
			}
		}
	})
}

const (
	mediaWorkers     = 2
	mediaMaxAttempts = 3
	magickTimeout    = 2 * time.Minute
	execStderrCap    = 64 << 10
)

// permanentError marks a failure that retrying cannot fix: the converter
// rejected the input, or timed out on it.
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

func permanent(format string, args ...any) error {
	return &permanentError{serr.WrapSkip(fmt.Errorf(format, args...), 1)}
}

func isPermanent(err error) bool {
	_, ok := errors.AsType[*permanentError](err)
	return ok
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = b.buf[len(b.buf)-b.max:]
	}
	return len(p), nil
}

// exec runs an external converter and returns its standard output. It is
// the only way such a program is started: arguments are an argv slice, never
// a shell line, the environment is minimal, the working directory is the
// job's temp directory and there is always a timeout. Any failure is
// permanent for the file being converted.
func (a *app) exec(ctx context.Context, dir string, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"TMPDIR=" + dir,
		"LC_ALL=C",
	}
	cmd.WaitDelay = 5 * time.Second
	var stdout bytes.Buffer
	stderr := &tailBuffer{max: execStderrCap}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(string(stderr.buf))
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, permanent("%s: %w: %s", name, err, tail)
	}
	return stdout.Bytes(), nil
}

// mediaOutput is one converted object to store.
type mediaOutput struct {
	variant     string // "converted" or "poster"
	path        string
	contentType string
}

type mediaResult struct {
	outputs  []mediaOutput
	width    int
	height   int
	duration int // seconds, video and audio only
}

var imageTypes = map[string]string{
	"webp": "image/webp",
	"avif": "image/avif",
	"jpeg": "image/jpeg",
}

// magickInputs are the only formats ImageMagick is ever asked to decode.
var magickInputs = map[string]bool{
	"jpeg": true, "png": true, "gif": true, "webp": true, "heic": true, "avif": true,
}

// magickConvert converts dir/inName, which must be of inFormat, to the
// configured image format at dir/outName, shrinking it to maxEdge on the
// long side. The input format is always given explicitly: letting
// ImageMagick pick a decoder from the file's content is how its dangerous
// coders are reached.
func (a *app) magickConvert(ctx context.Context, dir, inFormat, inName, outName string, maxEdge int, firstFrame bool) (w, h int, err error) {
	if !magickInputs[inFormat] {
		return 0, 0, permanent("unsupported image format %q", inFormat)
	}
	outFormat := a.cfg.ImageFormat
	animated := !firstFrame && outFormat == "webp" && (inFormat == "gif" || inFormat == "webp")
	in := inFormat + ":" + inName
	if !animated {
		in += "[0]" // only webp output can hold more than one frame
	}
	args := []string{
		"-limit", "memory", "512MiB", "-limit", "map", "1GiB",
		"-limit", "disk", "4GiB", "-limit", "time", "120",
		in,
	}
	if animated {
		args = append(args, "-coalesce")
	}
	args = append(args,
		"-auto-orient",
		"-resize", fmt.Sprintf("%dx%d>", maxEdge, maxEdge),
		"+profile", "!icc,*", // drop EXIF, GPS and XMP, keep the colour profile
		"-quality", "82",
		outFormat+":"+outName)
	if _, err := a.exec(ctx, dir, magickTimeout, "magick", args...); err != nil {
		return 0, 0, err
	}
	out, err := a.exec(ctx, dir, magickTimeout, "magick", "identify",
		"-format", "%w %h\n", outFormat+":"+outName+"[0]")
	if err != nil {
		return 0, 0, err
	}
	if _, err := fmt.Sscanf(string(out), "%d %d", &w, &h); err != nil || w < 1 || h < 1 {
		return 0, 0, permanent("unreadable image size %q", out)
	}
	return w, h, nil
}

func (a *app) convertImage(ctx context.Context, dir, inFormat string) (mediaResult, error) {
	w, h, err := a.magickConvert(ctx, dir, inFormat, "in", "out", a.cfg.ImageResolution, false)
	if err != nil {
		return mediaResult{}, err
	}
	return mediaResult{
		outputs: []mediaOutput{{"converted", filepath.Join(dir, "out"), imageTypes[a.cfg.ImageFormat]}},
		width:   w,
		height:  h,
	}, nil
}

// videoInputs are the only demuxers ffmpeg is ever told to use. ffmpeg never
// chooses one itself: playlist formats (HLS, concat) can make it read local
// files or fetch URLs, and forcing the demuxer keeps them out of reach.
var videoInputs = map[string]bool{"mov": true, "matroska": true, "avi": true}

const ffmpegTimeout = 60 * time.Minute

// videoArgs is the ffmpeg command line that converts dir/in to out.mp4.
func (a *app) videoArgs(inFormat string) []string {
	n := a.cfg.VideoResolution
	// Cap the long edge, keep the aspect ratio, never upscale, and keep
	// both dimensions even. Rotation is applied before this filter.
	scale := fmt.Sprintf(
		"scale='if(gt(iw,ih),trunc(min(%d,iw)/2)*2,-2)':'if(gt(iw,ih),-2,trunc(min(%d,ih)/2)*2)'", n, n)
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", inFormat, "-i", "in",
		"-map", "0:v:0", "-map", "0:a:0?", // audio is optional
		"-vf", scale,
	}
	if a.cfg.VideoFormat == "av1" {
		args = append(args, "-c:v", "libsvtav1", "-preset", "8", "-crf", "35", "-pix_fmt", "yuv420p10le")
	} else {
		args = append(args, "-c:v", "libx264", "-preset", "medium", "-crf", "23", "-pix_fmt", "yuv420p")
	}
	return append(args,
		"-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-map_metadata", "-1", // drops container metadata such as the GPS location
		"-movflags", "+faststart", // playback can start before the download ends
		"-f", "mp4", "out.mp4")
}

func (a *app) convertVideo(ctx context.Context, dir, inFormat string) (mediaResult, error) {
	if !videoInputs[inFormat] {
		return mediaResult{}, permanent("unsupported video format %q", inFormat)
	}
	if _, err := a.exec(ctx, dir, ffmpegTimeout, "ffmpeg", a.videoArgs(inFormat)...); err != nil {
		return mediaResult{}, err
	}

	// Probe our own output, not the user's file.
	out, err := a.exec(ctx, dir, time.Minute, "ffprobe", "-v", "error", "-f", "mov",
		"-select_streams", "v:0", "-show_entries", "stream=width,height:format=duration",
		"-of", "json", "out.mp4")
	if err != nil {
		return mediaResult{}, err
	}
	var probe struct {
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &probe); err != nil || len(probe.Streams) != 1 ||
		probe.Streams[0].Width < 1 || probe.Streams[0].Height < 1 {
		return mediaResult{}, permanent("unreadable video details %q", out)
	}
	seconds, _ := strconv.ParseFloat(probe.Format.Duration, 64)
	duration := max(int(seconds+0.5), 1)

	// The poster is a frame of the converted video, in the image format.
	_, err = a.exec(ctx, dir, time.Minute, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error",
		"-y", "-f", "mov", "-i", "out.mp4", "-frames:v", "1", "-c:v", "png", "-f", "image2", "poster.png")
	if err != nil {
		return mediaResult{}, err
	}
	_, _, err = a.magickConvert(ctx, dir, "png", "poster.png", "poster", a.cfg.ImageResolution, true)
	if err != nil {
		return mediaResult{}, err
	}
	return mediaResult{
		outputs: []mediaOutput{
			{"converted", filepath.Join(dir, "out.mp4"), "video/mp4"},
			{"poster", filepath.Join(dir, "poster"), imageTypes[a.cfg.ImageFormat]},
		},
		width:    probe.Streams[0].Width,
		height:   probe.Streams[0].Height,
		duration: duration,
	}, nil
}

// audioArgs is the ffmpeg command line that converts dir/in, a recording,
// to out.m4a: Opus, the most efficient codec for speech, mono at 24 kbps
// tuned for voice, in an MP4 container. Browsers, Android (and so Wear OS)
// and iOS 17 and later all play Opus in MP4; WebM is out because older
// Safari plays it only partly, and Ogg because Safari does not at all.
func audioArgs(inFormat string) []string {
	return []string{
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", inFormat, "-i", "in",
		"-map", "0:a:0", "-vn", "-sn", "-dn", // the first audio track and nothing else
		"-c:a", "libopus", "-b:a", "24k", "-application", "voip",
		"-ac", "1", "-ar", "48000",
		"-map_metadata", "-1",
		"-movflags", "+faststart",
		"-f", "mp4", "out.m4a",
	}
}

func (a *app) convertAudio(ctx context.Context, dir, inFormat string) (mediaResult, error) {
	if !audioInputs[inFormat] {
		return mediaResult{}, permanent("unsupported audio format %q", inFormat)
	}
	if _, err := a.exec(ctx, dir, ffmpegTimeout, "ffmpeg", audioArgs(inFormat)...); err != nil {
		return mediaResult{}, err
	}
	// Probe our own output, not the user's file.
	out, err := a.exec(ctx, dir, time.Minute, "ffprobe", "-v", "error", "-f", "mov",
		"-show_entries", "format=duration", "-of", "json", "out.m4a")
	if err != nil {
		return mediaResult{}, err
	}
	var probe struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		return mediaResult{}, permanent("unreadable audio details %q", out)
	}
	seconds, err := strconv.ParseFloat(probe.Format.Duration, 64)
	if err != nil || seconds <= 0 {
		return mediaResult{}, permanent("unreadable audio duration %q", out)
	}
	return mediaResult{
		outputs:  []mediaOutput{{"converted", filepath.Join(dir, "out.m4a"), "audio/mp4"}},
		duration: max(int(seconds+0.5), 1),
	}, nil
}

func (a *app) tmpDir() string { return filepath.Join(a.cfg.StateDir, "tmp") }

// processFile converts one claimed file and stores the results.
func (a *app) processFile(ctx context.Context, f File) error {
	if err := os.MkdirAll(a.tmpDir(), 0o700); err != nil {
		return serr.Wrap(err)
	}
	dir, err := os.MkdirTemp(a.tmpDir(), fmt.Sprintf("f%d-", f.ID))
	if err != nil {
		return serr.Wrap(err)
	}
	defer os.RemoveAll(dir)

	// download the original
	rc, err := a.s3.get(ctx, fileKey(f, "original"), "")
	if err != nil {
		return err
	}
	in, err := os.OpenFile(filepath.Join(dir, "in"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		rc.Close()
		return serr.Wrap(err)
	}
	_, err = io.Copy(in, rc)
	rc.Close()
	if cerr := in.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return serr.Wrap(err)
	}

	// decide the format from the bytes, never from the name
	head := make([]byte, sniffLength)
	file, err := os.Open(filepath.Join(dir, "in"))
	if err != nil {
		return serr.Wrap(err)
	}
	n, _ := io.ReadFull(file, head)
	file.Close()
	kind, format := mediaKind(head[:n], f.Kind == kindAudio)
	if kind != f.Kind {
		return permanent("file %d is %s, not %s", f.ID, kind, f.Kind)
	}

	if a.beforeConvert != nil {
		a.beforeConvert(f)
	}
	var res mediaResult
	switch kind {
	case kindImage:
		res, err = a.convertImage(ctx, dir, format)
	case kindAudio:
		res, err = a.convertAudio(ctx, dir, format)
	default:
		res, err = a.convertVideo(ctx, dir, format)
	}
	if err != nil {
		return err
	}

	// store the outputs
	var convType, posterType string
	var convSize, posterSize int64
	var stored []string
	removeStored := func() {
		for _, key := range stored {
			if err := a.s3.del(context.WithoutCancel(ctx), key); err != nil {
				fmt.Fprintf(os.Stderr, "delete object %s: %v\n", key, err)
			}
		}
	}
	for _, out := range res.outputs {
		file, err := os.Open(out.path)
		if err != nil {
			removeStored()
			return serr.Wrap(err)
		}
		stat, err := file.Stat()
		if err == nil {
			key := fileKey(f, out.variant)
			stored = append(stored, key)
			err = a.s3.put(ctx, key, file, stat.Size(), http.Header{
				"Content-Type":        {out.contentType},
				"Cache-Control":       {cacheForever},
				"Content-Disposition": {"inline"},
			})
		}
		file.Close()
		if err != nil {
			removeStored()
			return serr.Wrap(err)
		}
		if out.variant == "poster" {
			posterType, posterSize = out.contentType, stat.Size()
		} else {
			convType, convSize = out.contentType, stat.Size()
		}
	}
	changed, err := a.q.FileSetReady(ctx, FileSetReadyParams{
		ID: f.ID, ConvType: convType, ConvSize: convSize,
		PosterType: posterType, PosterSize: posterSize,
		Width: int64(res.width), Height: int64(res.height), Duration: int64(res.duration),
	})
	if err != nil {
		removeStored()
		return serr.Wrap(err)
	}
	if changed == 0 {
		// The message was deleted while we worked. Leave nothing behind.
		removeStored()
		return nil
	}
	a.notifyChat(ctx, f.ChatID)
	return nil
}

// mediaOnce claims and processes one pending file. It reports whether there
// was one.
func (a *app) mediaOnce(ctx context.Context) bool {
	f, err := a.q.FileClaim(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		if ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "media claim: %+v\n", serr.Wrap(err))
		}
		return false
	}
	err = a.processFile(ctx, f)
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		// Shutting down: the file stays processing and is reset at the
		// next start.
		return false
	}
	status := statusFailed
	if !isPermanent(err) && f.Attempts < mediaMaxAttempts {
		status = statusPending
	}
	fmt.Fprintf(os.Stderr, "media file %d (attempt %d, now %s): %v\n", f.ID, f.Attempts, status, err)
	_, err = a.q.FileSetStatus(ctx, FileSetStatusParams{ID: f.ID, Status: status})
	if err != nil {
		fmt.Fprintf(os.Stderr, "media file %d: %+v\n", f.ID, serr.Wrap(err))
	}
	if status == statusFailed {
		a.notifyChat(ctx, f.ChatID) // the placeholder becomes a download
	}
	return true
}

// resetProcessing puts back the files a stopped worker was converting.
func (a *app) resetProcessing(ctx context.Context) error {
	return serr.Wrap(a.q.FilesResetProcessing(ctx))
}

// startMedia recovers from a previous run and starts the workers.
func (a *app) startMedia() error {
	if err := os.RemoveAll(a.tmpDir()); err != nil {
		return serr.Wrap(err)
	}
	if err := a.resetProcessing(a.ctx); err != nil {
		return err
	}
	for _, name := range []string{"magick", "ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			fmt.Printf("warning: %s not found; media that needs it will not be converted\n", name)
		}
	}
	for range mediaWorkers {
		a.bg.Go(func() {
			tick := time.NewTicker(time.Minute)
			defer tick.Stop()
			for {
				for a.mediaOnce(a.ctx) {
				}
				select {
				case <-a.mediaWake:
				case <-tick.C:
				case <-a.ctx.Done():
					return
				}
			}
		})
	}
	return nil
}

// link previews

const (
	previewTimeout    = 15 * time.Second
	previewMaxURL     = 2000
	previewMaxHTML    = 1 << 20
	previewMaxImage   = 10 << 20
	previewImageEdge  = 1200
	previewRedirects  = 5
	previewUserAgent  = "Mozilla/5.0 (compatible; msg-preview/1.0)"
	previewTitleRunes = 200
	previewDescRunes  = 300
	previewSiteRunes  = 60
)

// Addresses the preview fetcher must never connect to, on top of what the
// netip.Addr predicates below cover.
var previewBlocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 reaches IPv4 addresses
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), // 6to4 embeds IPv4 addresses
}

// publicAddr reports whether ip is an ordinary public internet address.
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, p := range previewBlocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// previewAllowStrict is the production rule: public addresses, web ports.
func previewAllowStrict(ap netip.AddrPort) bool {
	return publicAddr(ap.Addr()) && (ap.Port() == 80 || ap.Port() == 443)
}

var errPreviewBlocked = errors.New("preview: address not allowed")

// newPreviewClient builds the only HTTP client that may fetch a URL chosen
// by a user. The check runs in the dialer's Control function, on the address
// actually being connected to, after DNS resolution and for every attempt
// and redirect. That is what defeats DNS rebinding; checking the host name
// before the request would not.
func (a *app) newPreviewClient() *http.Client {
	return &http.Client{
		Timeout:   previewTimeout,
		Transport: a.safeTransport(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= previewRedirects {
				return errors.New("preview: too many redirects")
			}
			_, err := checkPreviewURL(req.URL.String())
			return err
		},
	}
}

// safeTransport is the transport for every request to a URL that a user
// supplied: link previews, and push endpoints. It refuses to connect to
// anything a.previewAllow rejects, whatever the URL or its redirects say.
func (a *app) safeTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !a.previewAllow(ap) {
				return errPreviewBlocked
			}
			return nil
		},
	}
	return &http.Transport{
		Proxy:                  nil, // never through a proxy: it would dial for us
		DialContext:            dialer.DialContext,
		DisableKeepAlives:      true,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// checkPreviewURL accepts only plain http and https URLs.
func checkPreviewURL(raw string) (*url.URL, error) {
	if len(raw) > previewMaxURL {
		return nil, errors.New("preview: URL too long")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("preview: bad URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("preview: URL not allowed")
	}
	return u, nil
}

// previewGet fetches u and returns the response when it is a 2xx.
func (a *app) previewGet(ctx context.Context, u *url.URL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", previewUserAgent)
	req.Header.Set("Accept", accept)
	res, err := a.previewClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		res.Body.Close()
		return nil, fmt.Errorf("preview: status %d", res.StatusCode)
	}
	return res, nil
}

type previewData struct {
	Title       string
	Description string
	SiteName    string
	ImageURL    string
}

// cleanText collapses whitespace and cuts to max runes.
func cleanText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max]))
	}
	return s
}

// parsePreview reads the head of an HTML document.
func parsePreview(r io.Reader, final *url.URL) previewData {
	meta := map[string]string{}
	title := ""
	z := html.NewTokenizer(r)
loop:
	for {
		switch z.Next() {
		case html.ErrorToken:
			break loop
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "head" {
				break loop
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			switch string(name) {
			case "body":
				break loop
			case "title":
				if title == "" && z.Next() == html.TextToken {
					title = string(z.Text())
				}
			case "meta":
				var key, content string
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = z.TagAttr()
					switch string(k) {
					case "property", "name":
						if key == "" {
							key = strings.ToLower(strings.TrimSpace(string(v)))
						}
					case "content":
						content = string(v)
					}
				}
				if _, seen := meta[key]; key != "" && !seen && strings.TrimSpace(content) != "" {
					meta[key] = content
				}
			}
		}
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := meta[k]; v != "" {
				return v
			}
		}
		return ""
	}
	d := previewData{
		Title:       cleanText(first("og:title", "twitter:title"), previewTitleRunes),
		Description: cleanText(first("og:description", "twitter:description", "description"), previewDescRunes),
		SiteName:    cleanText(first("og:site_name"), previewSiteRunes),
	}
	if d.Title == "" {
		d.Title = cleanText(title, previewTitleRunes)
	}
	if d.SiteName == "" {
		d.SiteName = cleanText(strings.TrimPrefix(final.Hostname(), "www."), previewSiteRunes)
	}
	if img := strings.TrimSpace(first("og:image", "twitter:image")); img != "" {
		if ref, err := url.Parse(img); err == nil {
			if u, err := checkPreviewURL(final.ResolveReference(ref).String()); err == nil {
				d.ImageURL = u.String()
			}
		}
	}
	return d
}

// fetchPreview loads the page at rawURL and extracts its preview data.
func (a *app) fetchPreview(ctx context.Context, rawURL string) (previewData, error) {
	u, err := checkPreviewURL(rawURL)
	if err != nil {
		return previewData{}, err
	}
	res, err := a.previewGet(ctx, u, "text/html,application/xhtml+xml")
	if err != nil {
		return previewData{}, err
	}
	defer res.Body.Close()
	contentType := res.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType != "text/html" && mediaType != "application/xhtml+xml" {
		return previewData{}, fmt.Errorf("preview: not HTML: %q", mediaType)
	}
	body, err := charset.NewReader(io.LimitReader(res.Body, previewMaxHTML), contentType)
	if err != nil {
		return previewData{}, err
	}
	return parsePreview(body, res.Request.URL), nil
}

type previewImage struct {
	prefix      string
	contentType string
	size        int64
	width       int
	height      int
}

// fetchPreviewImage downloads, converts and stores a preview image. Any
// problem means the preview is shown without an image.
func (a *app) fetchPreviewImage(ctx context.Context, rawURL string) (*previewImage, error) {
	u, err := checkPreviewURL(rawURL)
	if err != nil {
		return nil, err
	}
	res, err := a.previewGet(ctx, u, "image/*")
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, previewMaxImage+1))
	res.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(data) > previewMaxImage {
		return nil, errors.New("preview: image too large")
	}
	// The bytes decide what it is. The response content type is ignored.
	kind, format := sniffMedia(data)
	switch {
	case kind != kindImage:
		return nil, errors.New("preview: not an image")
	case format != "jpeg" && format != "png" && format != "gif" && format != "webp":
		return nil, fmt.Errorf("preview: image format %s not accepted", format)
	}
	if err := os.MkdirAll(a.tmpDir(), 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(a.tmpDir(), "p-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "in"), data, 0o600); err != nil {
		return nil, err
	}
	w, h, err := a.magickConvert(ctx, dir, format, "in", "out", previewImageEdge, true)
	if err != nil {
		return nil, err
	}
	out, err := os.Open(filepath.Join(dir, "out"))
	if err != nil {
		return nil, err
	}
	defer out.Close()
	stat, err := out.Stat()
	if err != nil {
		return nil, err
	}
	img := &previewImage{
		prefix:      hex.EncodeToString(randBytes(16)),
		contentType: imageTypes[a.cfg.ImageFormat],
		size:        stat.Size(),
		width:       w,
		height:      h,
	}
	err = a.s3.put(ctx, img.prefix+"/converted", out, img.size, http.Header{
		"Content-Type":        {img.contentType},
		"Cache-Control":       {cacheForever},
		"Content-Disposition": {"inline"},
	})
	if err != nil {
		return nil, err
	}
	return img, nil
}

var errPreviewGone = errors.New("preview: no longer wanted")

// processPreview fetches one claimed preview. The row is already marked
// failed, so every early return leaves it that way.
func (a *app) processPreview(ctx context.Context, p Preview) {
	fail := func(err error) {
		if ctx.Err() == nil {
			host := ""
			if u, perr := url.Parse(p.URL); perr == nil {
				host = u.Hostname()
			}
			fmt.Fprintf(os.Stderr, "preview for message %d (%s): %v\n", p.MessageID, host, withoutURL(err))
		}
	}
	msg, err := a.q.MessageByID(ctx, p.MessageID)
	if err != nil {
		return // deleted meanwhile
	}
	data, err := a.fetchPreview(ctx, p.URL)
	if err != nil {
		fail(err)
		return
	}
	var img *previewImage
	if data.ImageURL != "" {
		if img, err = a.fetchPreviewImage(ctx, data.ImageURL); err != nil {
			fail(err)
		}
	}
	removeImage := func() {
		if img != nil {
			_ = a.s3.del(context.WithoutCancel(ctx), img.prefix+"/converted")
		}
	}
	if data.Title == "" && img == nil {
		fail(errors.New("nothing to show"))
		return
	}
	err = a.tx(ctx, func(q *Queries) error {
		var fileID *int64
		if img != nil {
			f, err := q.FileCreatePreview(ctx, FileCreatePreviewParams{
				ChatID: msg.ChatID, UserID: msg.UserID, S3Prefix: img.prefix,
				ConvType: img.contentType, ConvSize: img.size,
				Width: int64(img.width), Height: int64(img.height),
				CreatedAt: ts(a.now()),
			})
			if err != nil {
				return serr.Wrap(err)
			}
			fileID = new(f.ID)
		}
		// A claimed preview is failed until it is ready, see previewOnce.
		n, err := q.PreviewSetReady(ctx, PreviewSetReadyParams{
			MessageID: p.MessageID, URL: p.URL, Title: data.Title,
			Description: data.Description, SiteName: data.SiteName, FileID: fileID,
		})
		if err != nil {
			return serr.Wrap(err)
		}
		if n == 0 {
			// The message was deleted or edited to another URL meanwhile.
			return errPreviewGone
		}
		return nil
	})
	if err != nil {
		removeImage()
		if !errors.Is(err, errPreviewGone) {
			fail(err)
		}
		return
	}
	a.notifyChat(ctx, msg.ChatID)
}

// previewOnce claims and processes one pending preview. It reports whether
// there was one.
func (a *app) previewOnce(ctx context.Context) bool {
	// A preview is tried once: claiming it marks it failed, and success
	// later marks it ready. A crash in between leaves it failed.
	claimed, err := a.q.PreviewClaim(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		if ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "preview claim: %+v\n", serr.Wrap(err))
		}
		return false
	}
	a.processPreview(ctx, claimed)
	return true
}

func (a *app) wakePreviews() {
	select {
	case a.previewWake <- struct{}{}:
	default:
	}
}

// startPreviews runs the preview worker until shutdown.
func (a *app) startPreviews() {
	a.bg.Go(func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			for a.previewOnce(a.ctx) {
			}
			select {
			case <-a.previewWake:
			case <-tick.C:
			case <-a.ctx.Done():
				return
			}
		}
	})
}

// requestPreview queues a preview for the first URL of a text message.
func (a *app) requestPreview(ctx context.Context, msg Message) {
	u := firstURL(msg.Body)
	if u == "" || msg.FileID != nil {
		return
	}
	if _, err := checkPreviewURL(u); err != nil {
		return
	}
	err := a.q.PreviewCreate(ctx, PreviewCreateParams{
		MessageID: msg.ID, URL: u, CreatedAt: ts(a.now()),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "preview create: %+v\n", serr.Wrap(err))
		return
	}
	a.wakePreviews()
}

// dropPreview removes a message's preview and its image, inside tx. The
// returned cleanup deletes the image object and must run after commit.
func (a *app) dropPreview(ctx context.Context, q *Queries, messageID int64) (cleanup func(), err error) {
	cleanup = func() {}
	p, err := q.PreviewByMessage(ctx, messageID)
	if errors.Is(err, sql.ErrNoRows) {
		return cleanup, nil
	}
	if err != nil {
		return cleanup, serr.Wrap(err)
	}
	if err := q.PreviewDelete(ctx, messageID); err != nil {
		return cleanup, serr.Wrap(err)
	}
	if p.FileID == nil {
		return cleanup, nil
	}
	f, err := q.FileByID(ctx, *p.FileID)
	if err != nil {
		return cleanup, serr.Wrap(err)
	}
	return a.deleteFile(ctx, q, f)
}

// refreshPreview brings the preview in line with an edited message.
func (a *app) refreshPreview(ctx context.Context, msg Message) {
	cleanup := func() {}
	changed := false
	err := a.tx(ctx, func(q *Queries) error {
		p, err := q.PreviewByMessage(ctx, msg.ID)
		if err == nil && p.URL == firstURL(msg.Body) {
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return serr.Wrap(err)
		}
		changed = true
		cleanup, err = a.dropPreview(ctx, q, msg.ID)
		return err
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "preview refresh: %+v\n", err)
		return
	}
	cleanup()
	if changed {
		a.requestPreview(ctx, msg)
	}
}

// previewNode renders a ready preview card. The link is the URL from the
// message, never anything taken from the fetched page.
func previewNode(id string, p *previewView) g.Node {
	var img g.Node
	if p.FileID != nil && p.Width > 0 {
		img = h.Img(h.ID(fmt.Sprintf("f%d", *p.FileID)),
			h.Src(filePath(*p.FileID, "c")),
			h.Width(strconv.FormatInt(p.Width, 10)), h.Height(strconv.FormatInt(p.Height, 10)),
			h.Alt(""), h.Loading("lazy"), g.Attr("decoding", "async"))
	}
	return h.A(h.ID(id+"-preview"), h.Class("preview"), h.Href(p.URL),
		h.Target("_blank"), h.Rel("noopener noreferrer nofollow"),
		img,
		h.Span(h.Class("preview-site"), g.Text(p.SiteName)),
		g.If(p.Title != "", h.Strong(h.Class("preview-title"), g.Text(p.Title))),
		g.If(p.Description != "", h.Span(h.Class("preview-desc"), g.Text(p.Description))))
}
