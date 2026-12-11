package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/daaku/serr"
	g "maragu.dev/gomponents"
	h "maragu.dev/gomponents/html"
)

// shell renders the document around the given body content.
func (a *app) shell(w http.ResponseWriter, r *http.Request, title, bodyClass string, body ...g.Node) g.Node {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return h.Doctype(
		h.HTML(h.Lang("en"),
			h.Head(
				h.Meta(h.Charset("utf-8")),
				h.Meta(h.Name("viewport"),
					h.Content("width=device-width, initial-scale=1, viewport-fit=cover, interactive-widget=resizes-content")),
				h.Meta(h.Name("color-scheme"), h.Content("light dark")),
				h.TitleEl(g.Text(title+" · "+a.cfg.AppName)),
				h.Link(h.Rel("manifest"), h.Href(pAppWebManifest)),
				h.Link(h.Rel("icon"), h.Type("image/png"), h.Href(assetPath("favicon.png"))),
				h.Link(h.Rel("apple-touch-icon"), h.Href(assetPath("apple-touch-icon.png"))),
				h.Meta(h.Name("mobile-web-app-capable"), h.Content("yes")),
				h.Meta(h.Name("apple-mobile-web-app-capable"), h.Content("yes")),
				h.Meta(h.Name("apple-mobile-web-app-title"), h.Content(a.cfg.AppName)),
				h.Meta(h.Name("apple-mobile-web-app-status-bar-style"), h.Content("default")),
				h.Meta(h.Name("theme-color"), h.Content(themeLight), g.Attr("media", "(prefers-color-scheme: light)")),
				h.Meta(h.Name("theme-color"), h.Content(themeDark), g.Attr("media", "(prefers-color-scheme: dark)")),
				h.Link(h.Rel("stylesheet"), h.Href(assetPath("main.css"))),
				h.Script(h.Src(assetPath("paxi.js")), h.Defer()),
				h.Script(h.Src(assetPath("main.js")), h.Defer()),
				g.If(a.cfg.Dev, h.Script(h.Src(pLivereloadJS), h.Defer())),
				// main.js registers the service worker for signed in users.
				g.If(userFrom(r.Context()) != nil, h.Meta(h.Data("sw", pSWJS))),
			),
			h.Body(g.If(bodyClass != "", h.Class(bodyClass)),
				h.Main(h.ID("app"),
					a.renderFlash(w, r),
					g.Group(body)))))
}

// The bar colours match --color-surface in main.css, the colour of the page
// headers, and the background matches --color-bg.
const (
	themeLight      = "#ffffff"
	themeDark       = "#1e1e1c"
	backgroundLight = "#f7f7f5"
)

// manifest is the web app manifest that makes the app installable.
func (a *app) manifest(w http.ResponseWriter, r *http.Request) error {
	type icon struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose,omitempty"`
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	return serr.Wrap(json.NewEncoder(w).Encode(map[string]any{
		"name":             a.cfg.AppName,
		"short_name":       a.cfg.AppName,
		"id":               "/",
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"background_color": backgroundLight,
		"theme_color":      themeLight,
		"icons": []icon{
			{Src: assetPath("icon-192.png"), Sizes: "192x192", Type: "image/png"},
			{Src: assetPath("icon-512.png"), Sizes: "512x512", Type: "image/png"},
			{Src: assetPath("icon-512.png"), Sizes: "512x512", Type: "image/png", Purpose: "maskable"},
		},
	}))
}

// page is the standard application page.
func (a *app) page(w http.ResponseWriter, r *http.Request, title string, body ...g.Node) g.Node {
	return a.shell(w, r, title, "", body...)
}

// pageSimple is a centred single column page with a heading and an optional
// back link, used for sign in, invites and errors.
func (a *app) pageSimple(w http.ResponseWriter, r *http.Request, title string, back g.Node, body ...g.Node) g.Node {
	return a.shell(w, r, title, "simple",
		h.Div(h.Class("simple-col stack"),
			pageHeader(title, back),
			g.Group(body)))
}

// pageHeader is a heading with an optional back link before it.
func pageHeader(title string, back g.Node) g.Node {
	return h.Header(h.Class("page-header"), back, h.H1(g.Text(title)))
}

// backLink is the visible back link every page other than home has.
func backLink(href, label string) g.Node {
	return h.A(h.Class("back"), h.Href(href), icon("back"), h.Span(g.Text(label)))
}

// avatarPath is the URL of a profile picture. The name changes with the
// picture, so the response is cached for good.
func avatarPath(userID int64, name string) string {
	return pAvatar + strconv.FormatInt(userID, 10) + "/" + name
}

// avatar renders a user's profile picture as a circle. A user without one
// gets their initial on a colour of their own. name is users.avatar, and
// size is "" or one of the avatar-* classes in main.css.
func avatar(userID int64, username, name, size string) g.Node {
	return avatarImg(userID, username, name, size, true)
}

// avatarNow is avatar for the chat list and the pane header, which are on
// screen as soon as the page is. Their pictures load right away, so that
// they are already in the first frame the page transition captures. A lazy
// picture is missing there and blinks as the transition fades to it.
func avatarNow(userID int64, username, name, size string) g.Node {
	return avatarImg(userID, username, name, size, false)
}

func avatarImg(userID int64, username, name, size string, lazy bool) g.Node {
	class := "avatar"
	if size != "" {
		class += " " + size
	}
	if name == "" {
		initial := ""
		if username != "" {
			initial = strings.ToUpper(username[:1]) // usernames are ASCII
		}
		return h.Span(h.Class(fmt.Sprintf("%s hue-%d", class, userID%12)),
			g.Attr("aria-hidden", "true"), g.Text(initial))
	}
	return pictureImg(class, avatarPath(userID, name), lazy)
}

// pictureImg is the <img> of a profile picture or a group icon. One that is
// not lazy is also decoded with the frame it is first painted in.
func pictureImg(class, src string, lazy bool) g.Node {
	if !lazy {
		return h.Img(h.Class(class), h.Src(src), h.Alt(""),
			h.Width("64"), h.Height("64"), g.Attr("decoding", "sync"))
	}
	return h.Img(h.Class(class), h.Src(src), h.Alt(""),
		h.Width("64"), h.Height("64"), h.Loading("lazy"), g.Attr("decoding", "async"))
}

// chatIconPath is the URL of a group's icon. Like avatarPath, the name
// changes with the image.
func chatIconPath(c Chat) string {
	return chatPath(c.ID) + "/icon/" + c.Icon
}

// groupIcon renders a group's icon as a circle, or the people mark when the
// group has none. size is "" or one of the avatar-* classes.
func groupIcon(c Chat, size string) g.Node {
	return groupIconImg(c, size, true)
}

// groupIconNow is groupIcon for the chat list and the pane header, as
// avatarNow is for avatar.
func groupIconNow(c Chat, size string) g.Node {
	return groupIconImg(c, size, false)
}

func groupIconImg(c Chat, size string, lazy bool) g.Node {
	class := "avatar"
	if size != "" {
		class += " " + size
	}
	if c.Icon == "" {
		return h.Span(h.Class(class+" group-mark"), g.Attr("aria-hidden", "true"), icon("people"))
	}
	return pictureImg(class, chatIconPath(c), lazy)
}

// picturePicker is the control that chooses, crops and removes a picture:
// the current one, a file input, and the crop dialog that main.js drives.
// The cropped square is posted to action as the form field "image". There
// is at most one on a page.
func picturePicker(current g.Node, has bool, action, removeAction string) g.Node {
	handle := func(corner string) g.Node {
		return h.Span(h.Class("crop-handle "+corner), h.Data("corner", corner))
	}
	return g.Group{
		h.Div(h.Class("card picture"),
			current,
			h.Div(h.Class("stack-tight"),
				h.Div(h.Class("cluster"),
					h.Label(h.Class("btn secondary"), g.Text("Choose a picture"),
						h.Input(h.Class("visually-hidden"), h.Type("file"), h.Accept("image/*"),
							h.Data("avatar", "crop"))),
					g.If(has, h.Form(h.Method("post"), h.Action(removeAction),
						h.Button(h.Class("btn secondary"), g.Text("Remove"))))),
				h.P(h.ID("avatar-error"), h.Class("form-error"), h.Role("alert")))),
		g.El("dialog", h.ID("crop"), h.Class("crop"), h.Aria("labelledby", "crop-title"),
			h.Form(h.Method("post"), h.Action(action), h.Class("stack"),
				h.H2(h.ID("crop-title"), g.Text("Crop the picture")),
				h.Div(h.Class("crop-stage"),
					h.Canvas(h.ID("crop-canvas")),
					h.Div(h.ID("crop-box"), h.Class("crop-box"), h.TabIndex("0"), h.Role("group"),
						h.Aria("label", "Selection. Arrow keys move it, plus and minus resize it."),
						handle("nw"), handle("ne"), handle("sw"), handle("se"))),
				h.P(h.Class("muted"), g.Text("Drag the square to move it and its corners to resize it. "+
					"The circle is what everyone else sees.")),
				h.Input(h.Type("hidden"), h.Name("image")),
				h.Div(h.Class("row"),
					h.Button(h.Class("btn secondary"), h.FormMethod("dialog"), h.FormNoValidate(), g.Text("Cancel")),
					h.Button(h.Class("btn"), g.Text("Save"))))),
	}
}

// fmtBytes formats a byte count with binary units, as in "1.5 MB".
func fmtBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	v := float64(n) / unit
	i := 0
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	s := fmt.Sprintf("%.1f", v)
	if s == "1024.0" && i < len(units)-1 { // rounding up crossed a unit
		s, i = "1.0", i+1
	}
	return strings.TrimSuffix(s, ".0") + " " + units[i]
}

// fmtTime formats a timestamp in the given location (UTC when nil).
func fmtTime(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Format("2 Jan 2006 15:04")
}

// Icon paths from Bootstrap Icons (https://icons.getbootstrap.com/, MIT).
var icons = map[string]string{
	"back":        `<path fill-rule="evenodd" d="M15 8a.5.5 0 0 0-.5-.5H2.707l3.147-3.146a.5.5 0 1 0-.708-.708l-4 4a.5.5 0 0 0 0 .708l4 4a.5.5 0 0 0 .708-.708L2.707 8.5H14.5A.5.5 0 0 0 15 8"/>`,
	"send":        `<path d="M15.854.146a.5.5 0 0 1 .11.54l-5.819 14.547a.75.75 0 0 1-1.329.124l-3.178-4.995L.643 7.184a.75.75 0 0 1 .124-1.33L15.314.037a.5.5 0 0 1 .54.11ZM6.636 10.07l2.761 4.338L14.13 2.576zm6.787-8.201L1.591 6.602l4.339 2.76z"/>`,
	"paperclip":   `<path d="M4.5 3a2.5 2.5 0 0 1 5 0v9a1.5 1.5 0 0 1-3 0V5a.5.5 0 0 1 1 0v7a.5.5 0 0 0 1 0V3a1.5 1.5 0 1 0-3 0v9a2.5 2.5 0 0 0 5 0V5a.5.5 0 0 1 1 0v7a3.5 3.5 0 1 1-7 0z"/>`,
	"plus":        `<path fill-rule="evenodd" d="M8 2a.5.5 0 0 1 .5.5v5h5a.5.5 0 0 1 0 1h-5v5a.5.5 0 0 1-1 0v-5h-5a.5.5 0 0 1 0-1h5v-5A.5.5 0 0 1 8 2"/>`,
	"key":         `<path d="M0 8a4 4 0 0 1 7.465-2H14a.5.5 0 0 1 .354.146l1.5 1.5a.5.5 0 0 1 0 .708l-1.5 1.5a.5.5 0 0 1-.708 0L13 9.207l-.646.647a.5.5 0 0 1-.708 0L11 9.207l-.646.647a.5.5 0 0 1-.708 0L9 9.207l-.646.647A.5.5 0 0 1 8 10h-.535A4 4 0 0 1 0 8m4-3a3 3 0 1 0 2.712 4.285A.5.5 0 0 1 7.163 9h.63l.853-.854a.5.5 0 0 1 .708 0l.646.647.646-.647a.5.5 0 0 1 .708 0l.646.647.646-.647a.5.5 0 0 1 .708 0l.646.647.793-.793-1-1h-6.63a.5.5 0 0 1-.451-.285A3 3 0 0 0 4 5"/><path d="M4 8a1 1 0 1 1-2 0 1 1 0 0 1 2 0"/>`,
	"bell":        `<path d="M8 16a2 2 0 0 0 2-2H6a2 2 0 0 0 2 2M8 1.918l-.797.161A4 4 0 0 0 4 6c0 .628-.134 2.197-.459 3.742-.16.767-.376 1.566-.663 2.258h10.244c-.287-.692-.502-1.49-.663-2.258C12.134 8.197 12 6.628 12 6a4 4 0 0 0-3.203-3.92zM14.22 12c.223.447.481.801.78 1H1c.299-.199.557-.553.78-1C2.68 10.2 3 6.88 3 6c0-2.42 1.72-4.44 4.005-4.901a1 1 0 1 1 1.99 0A5 5 0 0 1 13 6c0 .88.32 4.2 1.22 6"/>`,
	"gear":        `<path d="M8 4.754a3.246 3.246 0 1 0 0 6.492 3.246 3.246 0 0 0 0-6.492M5.754 8a2.246 2.246 0 1 1 4.492 0 2.246 2.246 0 0 1-4.492 0"/><path d="M9.796 1.343c-.527-1.79-3.065-1.79-3.592 0l-.094.319a.873.873 0 0 1-1.255.52l-.292-.16c-1.64-.892-3.433.902-2.54 2.541l.159.292a.873.873 0 0 1-.52 1.255l-.319.094c-1.79.527-1.79 3.065 0 3.592l.319.094a.873.873 0 0 1 .52 1.255l-.16.292c-.892 1.64.901 3.434 2.541 2.54l.292-.159a.873.873 0 0 1 1.255.52l.094.319c.527 1.79 3.065 1.79 3.592 0l.094-.319a.873.873 0 0 1 1.255-.52l.292.16c1.64.893 3.434-.902 2.54-2.541l-.159-.292a.873.873 0 0 1 .52-1.255l.319-.094c1.79-.527 1.79-3.065 0-3.592l-.319-.094a.873.873 0 0 1-.52-1.255l.16-.292c.893-1.64-.902-3.433-2.541-2.54l-.292.159a.873.873 0 0 1-1.255-.52zm-2.633.283c.246-.835 1.428-.835 1.674 0l.094.319a1.873 1.873 0 0 0 2.693 1.115l.291-.16c.764-.415 1.6.42 1.184 1.185l-.159.292a1.873 1.873 0 0 0 1.116 2.692l.318.094c.835.246.835 1.428 0 1.674l-.319.094a1.873 1.873 0 0 0-1.115 2.693l.16.291c.415.764-.42 1.6-1.185 1.184l-.291-.159a1.873 1.873 0 0 0-2.693 1.116l-.094.318c-.246.835-1.428.835-1.674 0l-.094-.319a1.873 1.873 0 0 0-2.692-1.115l-.292.16c-.764.415-1.6-.42-1.184-1.185l.159-.291A1.873 1.873 0 0 0 1.945 8.93l-.319-.094c-.835-.246-.835-1.428 0-1.674l.319-.094A1.873 1.873 0 0 0 3.06 4.377l-.16-.292c-.415-.764.42-1.6 1.185-1.184l.292.159a1.873 1.873 0 0 0 2.692-1.115z"/>`,
	"people":      `<path d="M15 14s1 0 1-1-1-4-5-4-5 3-5 4 1 1 1 1zm-7.978-1L7 12.996c.001-.264.167-1.03.76-1.72C8.312 10.629 9.282 10 11 10c1.717 0 2.687.63 3.24 1.276.593.69.758 1.457.76 1.72l-.008.002-.014.002zM11 7a2 2 0 1 0 0-4 2 2 0 0 0 0 4m3-2a3 3 0 1 1-6 0 3 3 0 0 1 6 0M6.936 9.28a6 6 0 0 0-1.23-.247A7 7 0 0 0 5 9c-4 0-5 3-5 4q0 1 1 1h4.216A2.24 2.24 0 0 1 5 13c0-1.01.377-2.042 1.09-2.904.243-.294.526-.569.846-.816M4.92 10A5.5 5.5 0 0 0 4 13H1c0-.26.164-1.03.76-1.724.545-.636 1.492-1.256 3.16-1.275ZM1.5 5.5a3 3 0 1 1 6 0 3 3 0 0 1-6 0m3-2a2 2 0 1 0 0 4 2 2 0 0 0 0-4"/>`,
	"smile":       `<path d="M8 15A7 7 0 1 1 8 1a7 7 0 0 1 0 14m0 1A8 8 0 1 0 8 0a8 8 0 0 0 0 16"/><path d="M4.285 9.567a.5.5 0 0 1 .683.183A3.5 3.5 0 0 0 8 11.5a3.5 3.5 0 0 0 3.032-1.75.5.5 0 1 1 .866.5A4.5 4.5 0 0 1 8 12.5a4.5 4.5 0 0 1-3.898-2.25.5.5 0 0 1 .183-.683M7 6.5C7 7.328 6.552 8 6 8s-1-.672-1-1.5S5.448 5 6 5s1 .672 1 1.5m4 0c0 .828-.448 1.5-1 1.5s-1-.672-1-1.5S9.448 5 10 5s1 .672 1 1.5"/>`,
	"download":    `<path d="M.5 9.9a.5.5 0 0 1 .5.5v2.5a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-2.5a.5.5 0 0 1 1 0v2.5a2 2 0 0 1-2 2H2a2 2 0 0 1-2-2v-2.5a.5.5 0 0 1 .5-.5"/><path d="M7.646 11.854a.5.5 0 0 0 .708 0l3-3a.5.5 0 0 0-.708-.708L8.5 10.293V1.5a.5.5 0 0 0-1 0v8.793L5.354 8.146a.5.5 0 1 0-.708.708z"/>`,
	"person":      `<path d="M8 8a3 3 0 1 0 0-6 3 3 0 0 0 0 6m2-3a2 2 0 1 1-4 0 2 2 0 0 1 4 0m4 8c0 1-1 1-1 1H3s-1 0-1-1 1-4 6-4 6 3 6 4m-1-.004c-.001-.246-.154-.986-.832-1.664C11.516 10.68 10.289 10 8 10s-3.516.68-4.168 1.332c-.678.678-.83 1.418-.832 1.664z"/>`,
	"pencil":      `<path d="M15.502 1.94a.5.5 0 0 1 0 .706L14.459 3.69l-2-2L13.502.646a.5.5 0 0 1 .707 0l1.293 1.293zm-1.75 2.456-2-2L4.939 9.21a.5.5 0 0 0-.121.196l-.805 2.414a.25.25 0 0 0 .316.316l2.414-.805a.5.5 0 0 0 .196-.12l6.813-6.814z"/><path fill-rule="evenodd" d="M1 13.5A1.5 1.5 0 0 0 2.5 15h11a1.5 1.5 0 0 0 1.5-1.5v-6a.5.5 0 0 0-1 0v6a.5.5 0 0 1-.5.5h-11a.5.5 0 0 1-.5-.5v-11a.5.5 0 0 1 .5-.5H9a.5.5 0 0 0 0-1H2.5A1.5 1.5 0 0 0 1 2.5z"/>`,
	"person-plus": `<path d="M6 8a3 3 0 1 0 0-6 3 3 0 0 0 0 6m2-3a2 2 0 1 1-4 0 2 2 0 0 1 4 0m4 8c0 1-1 1-1 1H1s-1 0-1-1 1-4 6-4 6 3 6 4m-1-.004c-.001-.246-.154-.986-.832-1.664C9.516 10.68 8.289 10 6 10s-3.516.68-4.168 1.332c-.678.678-.83 1.418-.832 1.664z"/><path fill-rule="evenodd" d="M13.5 5a.5.5 0 0 1 .5.5V7h1.5a.5.5 0 0 1 0 1H14v1.5a.5.5 0 0 1-1 0V8h-1.5a.5.5 0 0 1 0-1H13V5.5a.5.5 0 0 1 .5-.5"/>`,
	"shield":      `<path d="M5.338 1.59a61 61 0 0 0-2.837.856.48.48 0 0 0-.328.39c-.554 4.157.726 7.19 2.253 9.188a10.7 10.7 0 0 0 2.287 2.233c.346.244.652.42.893.533q.18.085.293.118a1 1 0 0 0 .101.025 1 1 0 0 0 .1-.025q.114-.034.294-.118c.24-.113.547-.29.893-.533a10.7 10.7 0 0 0 2.287-2.233c1.527-1.997 2.807-5.031 2.253-9.188a.48.48 0 0 0-.328-.39c-.651-.213-1.75-.56-2.837-.855C9.552 1.29 8.531 1.067 8 1.067c-.53 0-1.552.223-2.662.524zM5.072.56C6.157.265 7.31 0 8 0s1.843.265 2.928.56c1.11.3 2.229.655 2.887.87a1.54 1.54 0 0 1 1.044 1.262c.596 4.477-.787 7.795-2.465 9.99a11.8 11.8 0 0 1-2.517 2.453 7 7 0 0 1-1.048.625c-.28.132-.581.24-.829.24s-.548-.108-.829-.24a7 7 0 0 1-1.048-.625 11.8 11.8 0 0 1-2.517-2.453C1.928 10.487.545 7.169 1.141 2.692A1.54 1.54 0 0 1 2.185 1.43 63 63 0 0 1 5.072.56"/><path d="M9.5 6.5a1.5 1.5 0 0 1-1 1.415l.385 1.99a.5.5 0 0 1-.491.595h-.788a.5.5 0 0 1-.49-.595l.384-1.99a1.5 1.5 0 1 1 2-1.415"/>`,
	"clock":       `<path d="M8 3.5a.5.5 0 0 0-1 0V9a.5.5 0 0 0 .252.434l3.5 2a.5.5 0 0 0 .496-.868L8 8.71z"/><path d="M8 16A8 8 0 1 0 8 0a8 8 0 0 0 0 16m7-8A7 7 0 1 1 1 8a7 7 0 0 1 14 0"/>`,
	"play":        `<path d="m11.596 8.697-6.363 3.692c-.54.313-1.233-.066-1.233-.697V4.308c0-.63.692-1.01 1.233-.696l6.363 3.692a.802.802 0 0 1 0 1.393"/>`,
	"left":        `<path fill-rule="evenodd" d="M11.354 1.646a.5.5 0 0 1 0 .708L5.707 8l5.647 5.646a.5.5 0 0 1-.708.708l-6-6a.5.5 0 0 1 0-.708l6-6a.5.5 0 0 1 .708 0"/>`,
	"right":       `<path fill-rule="evenodd" d="M4.646 1.646a.5.5 0 0 1 .708 0l6 6a.5.5 0 0 1 0 .708l-6 6a.5.5 0 0 1-.708-.708L10.293 8 4.646 2.354a.5.5 0 0 1 0-.708"/>`,
	"mic":         `<path d="M5 3a3 3 0 0 1 6 0v5a3 3 0 0 1-6 0z"/><path d="M3.5 6.5A.5.5 0 0 1 4 7v1a4 4 0 0 0 8 0V7a.5.5 0 0 1 1 0v1a5 5 0 0 1-4.5 4.975V15h3a.5.5 0 0 1 0 1h-7a.5.5 0 0 1 0-1h3v-2.025A5 5 0 0 1 3 8V7a.5.5 0 0 1 .5-.5"/>`,
	"pause":       `<path d="M5.5 3.5A1.5 1.5 0 0 1 7 5v6a1.5 1.5 0 0 1-3 0V5a1.5 1.5 0 0 1 1.5-1.5m5 0A1.5 1.5 0 0 1 12 5v6a1.5 1.5 0 0 1-3 0V5a1.5 1.5 0 0 1 1.5-1.5"/>`,
	"trash":       `<path d="M5.5 5.5A.5.5 0 0 1 6 6v6a.5.5 0 0 1-1 0V6a.5.5 0 0 1 .5-.5m2.5 0a.5.5 0 0 1 .5.5v6a.5.5 0 0 1-1 0V6a.5.5 0 0 1 .5-.5m3 .5a.5.5 0 0 0-1 0v6a.5.5 0 0 0 1 0z"/><path d="M14.5 3a1 1 0 0 1-1 1H13v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V4h-.5a1 1 0 0 1-1-1V2a1 1 0 0 1 1-1H6a1 1 0 0 1 1-1h2a1 1 0 0 1 1 1h3.5a1 1 0 0 1 1 1zM4.118 4 4 4.059V13a1 1 0 0 0 1 1h6a1 1 0 0 0 1-1V4.059L11.882 4zM2.5 3h11V2h-11z"/>`,
	"lock":        `<path d="M8 1a2 2 0 0 1 2 2v4H6V3a2 2 0 0 1 2-2m3 6V3a3 3 0 0 0-6 0v4a2 2 0 0 0-2 2v5a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2M5 8h6a1 1 0 0 1 1 1v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1"/>`,
	"up":          `<path fill-rule="evenodd" d="M7.646 4.646a.5.5 0 0 1 .708 0l6 6a.5.5 0 0 1-.708.708L8 5.707l-5.646 5.647a.5.5 0 0 1-.708-.708z"/>`,
	"image":       `<path d="M6.002 5.5a1.5 1.5 0 1 1-3 0 1.5 1.5 0 0 1 3 0"/><path d="M2.002 1a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V3a2 2 0 0 0-2-2zm12 1a1 1 0 0 1 1 1v6.5l-3.777-1.947a.5.5 0 0 0-.577.093l-3.71 3.71-2.66-1.772a.5.5 0 0 0-.63.062L1.002 12V3a1 1 0 0 1 1-1z"/>`,
	"film":        `<path d="M0 1a1 1 0 0 1 1-1h14a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H1a1 1 0 0 1-1-1zm4 0v6h8V1zm8 8H4v6h8zM1 1v2h2V1zm2 3H1v2h2zM1 7v2h2V7zm2 3H1v2h2zm-2 3v2h2v-2zM15 1h-2v2h2zm-2 3v2h2V4zm2 3h-2v2h2zm-2 3v2h2v-2zm2 3h-2v2h2z"/>`,
	"file":        `<path d="M14 4.5V14a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V2a2 2 0 0 1 2-2h5.5zm-3 0A1.5 1.5 0 0 1 9.5 3V1H4a1 1 0 0 0-1 1v12a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1V4.5z"/>`,
	"dots":        `<path d="M3 9.5a1.5 1.5 0 1 1 0-3 1.5 1.5 0 0 1 0 3m5 0a1.5 1.5 0 1 1 0-3 1.5 1.5 0 0 1 0 3m5 0a1.5 1.5 0 1 1 0-3 1.5 1.5 0 0 1 0 3"/>`,
}

// icon renders a named inline SVG icon. It panics on an unknown name, which
// is a programming error.
func icon(name string) g.Node {
	paths, ok := icons[name]
	if !ok {
		panic("unknown icon: " + name)
	}
	return h.SVG(h.Class("icon icon-"+name), g.Attr("viewBox", "0 0 16 16"),
		g.Attr("aria-hidden", "true"), g.Attr("focusable", "false"), g.Raw(paths))
}
