// SPDX-License-Identifier: GPL-2.0-only
// mpv Bilibili live danmaku adapter. Build inside Revda-Next (module revda).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"revda/internal/engine/danmaku"
)

const height = 1080
const overlayID = 1
const maxQueue = 200

type settings struct {
	enabled                                            bool
	font                                               string
	size, outline, opacity, area, duration, delay, gap float64
	fps                                                int
	browser                                            string
}

func defaults() settings {
	return settings{true, "Noto Sans CJK SC", 32, 1.5, .85, .45, 8, 0, 24, 30, "firefox"}
}
func bounded(s string, fallback, lo, hi float64) float64 {
	n, e := strconv.ParseFloat(s, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < lo || n > hi {
		return fallback
	}
	return n
}
func config() settings {
	c := defaults()
	root := os.Getenv("MPV_HOME")
	if root == "" {
		if d, e := os.UserConfigDir(); e == nil {
			root = filepath.Join(d, "mpv")
		}
	}
	path := filepath.Join(root, "dmlive","config.conf")
	f, e := os.Open(path)
	if e != nil {
		if !os.IsNotExist(e) {
			log.Printf("config: %v", e)
		}
		return c
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "enabled":
			c.enabled = v != "no" && v != "false" && v != "0"
		case "font":
			if v != "" && !strings.ContainsAny(v, "{}\\\r\n") {
				c.font = v
			}
		case "font-size":
			c.size = bounded(v, c.size, 12, 100)
		case "outline":
			c.outline = bounded(v, c.outline, 0, 8)
		case "opacity":
			c.opacity = bounded(v, c.opacity, 0, 1)
		case "display-area":
			c.area = bounded(v, c.area, .1, 1)
		case "duration":
			c.duration = bounded(v, c.duration, 2, 30)
		case "delay":
			c.delay = bounded(v, c.delay, 0, 60)
		case "gap":
			c.gap = bounded(v, c.gap, 0, 200)
		case "fps":
			c.fps = int(bounded(v, float64(c.fps), 10, 60))
		case "browser":
			c.browser = v
		}
	}
	if e := sc.Err(); e != nil {
		log.Printf("config: %v", e)
	}
	return c
}

// Read only Bilibili cookies from the user's local Firefox cookie jar. No
// cookie file is exported; the header is passed only to the upstream client.
// yt-dlp's Python module is available in the Arch package. Guest fallback.
func browserCookie(ctx context.Context, browser string) string {
	if browser == "none" || browser == "" {
		return ""
	}
	const code = `import sys
from yt_dlp import YoutubeDL
with YoutubeDL({'cookiesfrombrowser': (sys.argv[1],), 'quiet': True, 'no_warnings': True}) as ydl:
    cookies = {}
    allowed = {'SESSDATA','DedeUserID','DedeUserID__ckMd5','bili_jct','buvid3','buvid4','b_nut','b_lsid','sid'}
    for c in ydl.cookiejar:
        if c.domain.lstrip('.').lower() in ('bilibili.com','live.bilibili.com','api.bilibili.com','api.live.bilibili.com') and c.name in allowed and not c.is_expired():
            if '\n' not in c.value and '\r' not in c.value and ';' not in c.value:
                cookies[c.name] = c.value
    if 'SESSDATA' in cookies:
        print('; '.join(k+'='+v for k,v in cookies.items()))
`
	timeout, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out, e := exec.CommandContext(timeout, "python3", "-c", code, browser).Output()
	if e != nil {
		log.Print("browser cookies unavailable; using guest mode")
		return ""
	}
	cookie := strings.TrimSpace(string(out))
	if cookie == "" || strings.ContainsAny(cookie, "\r\n") {
		log.Print("no Bilibili login cookie; using guest mode")
		return ""
	}
	log.Print("Bilibili browser cookies loaded")
	return cookie
}

type event struct {
	Event     string          `json:"event"`
	Name      string          `json:"name"`
	Data      json.RawMessage `json:"data"`
	Args      []string        `json:"args"`
	Error     string          `json:"error"`
	RequestID int             `json:"request_id"`
}
type dims struct {
	W      int     `json:"w"`
	H      int     `json:"h"`
	Aspect float64 `json:"aspect"`
}

func send(conn net.Conn, command any, request int) error {
	b, e := json.Marshal(map[string]any{"command": command, "request_id": request})
	if e != nil {
		return e
	}
	b = append(b, '\n')
	conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, e = conn.Write(b)
	return e
}
func overlay(conn net.Conn, width int, text string) error {
	return send(conn, map[string]any{"name": "osd-overlay", "id": overlayID, "format": "ass-events", "data": text, "res_x": width, "res_y": height, "z": 10}, 10)
}
func observe(ctx context.Context, conn net.Conn, events chan<- event, done chan<- struct{}) {
	defer close(done)
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 8192), 4<<20)
	logged := false
	for scanner.Scan() {
		var e event
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			continue
		}
		if e.Event == "" {
			if e.Error != "" && e.Error != "success" && !logged {
				log.Printf("mpv IPC: %s (request %d)", e.Error, e.RequestID)
				logged = true
			}
			continue
		}
		select {
		case events <- e:
		case <-ctx.Done():
			return
		}
	}
}

var roomPattern = regexp.MustCompile(`^[0-9]+$`)
var colorPattern = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)

// Never allow remote messages to inject ASS commands. Fullwidth characters
// preserve readability without ASS tag or escape interpretation.
func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '{':
			return '｛'
		case '}':
			return '｝'
		case '\\':
			return '＼'
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	r := []rune(strings.TrimSpace(s))
	if len(r) > 160 {
		r = r[:160]
	}
	return string(r)
}
func textWidth(s string, size float64) float64 {
	w := 0.0
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if r < 128 {
			w += .8 * size
		} else {
			w += 1.25 * size
		}
	}
	return math.Max(size, w+size*.25)
}
func assColor(s string) string {
	s = strings.TrimPrefix(s, "#")
	if !colorPattern.MatchString(s) {
		return "FFFFFF"
	}
	return strings.ToUpper(s[4:6] + s[2:4] + s[0:2])
}

type message struct {
	text, color string
	due         time.Time
}
type flying struct {
	message
	born  time.Time
	lane  int
	width float64
}
type renderer struct {
	c      settings
	width  int
	queue  []message
	active []flying
	free   []time.Time
}

func (r *renderer) reset(w int) {
	r.width = w
	r.queue = nil
	r.active = nil
	lanes := int(height * r.c.area / (r.c.size * 1.35))
	if lanes < 1 {
		lanes = 1
	}
	r.free = make([]time.Time, lanes)
}
func (r *renderer) enqueue(m message) {
	if m.text == "" {
		return
	}
	if len(r.queue) >= maxQueue {
		r.queue = r.queue[1:]
	}
	r.queue = append(r.queue, m)
}
func (r *renderer) frame(now time.Time) string {
	speed := float64(r.width) / r.c.duration
	live := r.active[:0]
	for _, a := range r.active {
		if float64(r.width)-speed*now.Sub(a.born).Seconds()+a.width > 0 {
			live = append(live, a)
		}
	}
	r.active = live
	for len(r.queue) > 0 {
		m := r.queue[0]
		if now.Before(m.due) {
			break
		}
		if now.Sub(m.due) > 3*time.Second {
			r.queue = r.queue[1:]
			continue
		}
		lane := -1
		for i, t := range r.free {
			if !now.Before(t) {
				lane = i
				break
			}
		}
		if lane < 0 {
			break
		}
		w := textWidth(m.text, r.c.size)
		r.free[lane] = now.Add(time.Duration((w + r.c.gap) / speed * float64(time.Second)))
		r.active = append(r.active, flying{m, now, lane, w})
		r.queue = r.queue[1:]
	}
	var b strings.Builder
	alpha := int(math.Round(255 * (1 - r.c.opacity)))
	for i, a := range r.active {
		if i > 0 {
			b.WriteByte('\n')
		}
		x := float64(r.width) - speed*now.Sub(a.born).Seconds()
		y := float64(a.lane)*r.c.size*1.35 + 8
		fmt.Fprintf(&b, `{\an7\q2\pos(%.1f,%.1f)\fn%s\fs%.1f\b1\bord%.1f\shad0\1c&H%s&\3c&H000000&\alpha&H%02X&}%s`, x, y, r.c.font, r.c.size, r.c.outline, assColor(a.color), alpha, a.text)
	}
	return b.String()
}
func demoFeed(ctx context.Context, out chan<- *danmaku.DanmakuMessage) {
	texts := []string{"弹幕渲染测试 · mpv", "哈哈哈哈哈", "Noto Sans CJK SC", "弹幕跟随窗口缩放", "每个直播间独立运行"}
	t := time.NewTicker(700 * time.Millisecond)
	defer t.Stop()
	i := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			select {
			case out <- &danmaku.DanmakuMessage{Text: texts[i%len(texts)], Color: "ffffff"}:
			case <-ctx.Done():
				return
			}
			i++
		}
	}
}
func run() error {
	room := os.Getenv("BILI_DANMAKU_ROOM")
	demo := os.Getenv("BILI_DANMAKU_DEMO") == "1"
	if !demo && !roomPattern.MatchString(room) {
		return nil
	}
	c := config()
	if !c.enabled {
		return nil
	}
	fd := -1
	for _, arg := range os.Args[1:] {
		if v, ok := strings.CutPrefix(arg, "--mpv-ipc-fd="); ok {
			n, e := strconv.Atoi(v)
			if e == nil {
				fd = n
			}
		}
	}
	if fd < 0 {
		return fmt.Errorf("must be loaded as an mpv .run script")
	}
	f := os.NewFile(uintptr(fd), "mpv-ipc")
	if f == nil {
		return fmt.Errorf("invalid mpv fd")
	}
	conn, e := net.FileConn(f)
	f.Close()
	if e != nil {
		return e
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan event, 128)
	done := make(chan struct{})
	go observe(ctx, conn, events, done)
	if e = send(conn, []any{"observe_property", 1, "osd-dimensions"}, 1); e != nil {
		return e
	}
	if e = send(conn, []any{"observe_property", 2, "idle-active"}, 2); e != nil {
		return e
	}
	var messages <-chan *danmaku.DanmakuMessage
	if demo {
		ch := make(chan *danmaku.DanmakuMessage, 20)
		messages = ch
		go demoFeed(ctx, ch)
	} else {
		client := danmaku.NewBilibiliDanmakuClient(room)
		messages = client.Messages()
		go func() {
			if cookie := browserCookie(ctx, c.browser); cookie != "" {
				client.SetCookie(cookie)
			}
			if ctx.Err() == nil {
				_ = client.Start(ctx)
			}
		}()
	}
	log.Printf("started ROOM=%s", room)
	r := renderer{c: c}
	r.reset(1920)
	visible := true
	idle := true
	validSize := false
	last := ""
	first := true
	tick := time.NewTicker(time.Second / time.Duration(c.fps))
	defer tick.Stop()
	for {
		select {
		case <-done:
			return nil
		case ev := <-events:
			switch ev.Event {
			case "shutdown", "end-file":
				return nil
			case "file-loaded":
				idle = false
			case "property-change":
				switch ev.Name {
				case "idle-active":
					var v bool
					if json.Unmarshal(ev.Data, &v) == nil && string(ev.Data) != "null" {
						idle = v
					}
				case "osd-dimensions":
					var d dims
					if json.Unmarshal(ev.Data, &d) == nil && d.W > 0 && d.H > 0 {
						ratio := d.Aspect
						if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
							ratio = float64(d.W) / float64(d.H)
						}
						w := int(math.Round(height * ratio))
						if w < 100 {
							w = 100
						}
						if w != r.width {
							r.reset(w)
						}
						validSize = true
					} else {
						validSize = false
					}
				}
			case "client-message":
				if len(ev.Args) > 0 && ev.Args[0] == "bili-danmaku-toggle" {
					visible = !visible
					r.reset(r.width)
					if e := overlay(conn, r.width, ""); e != nil {
						return e
					}
					last = ""
					msg := "弹幕已关闭"
					if visible {
						msg = "弹幕已开启"
					}
					_ = send(conn, []any{"show-text", msg, 1000}, 3)
				}
			}
		case m, ok := <-messages:
			if !ok {
				messages = nil
				continue
			}
			if m == nil {
				continue
			}
			if first {
				log.Print("first danmaku received")
				first = false
			}
			if visible && !idle && validSize {
				r.enqueue(message{sanitize(m.Text), m.Color, time.Now().Add(time.Duration(c.delay * float64(time.Second)))})
			}
		case now := <-tick.C:
			frame := ""
			if visible && !idle && validSize {
				frame = r.frame(now)
			} else if len(r.active) > 0 || len(r.queue) > 0 {
				r.reset(r.width)
			}
			if frame != last {
				if e := overlay(conn, r.width, frame); e != nil {
					return e
				}
				last = frame
			}
		}
	}
}
func main() {
	log.SetPrefix("[bili-danmaku] ")
	if e := run(); e != nil {
		log.Print(e)
		os.Exit(1)
	}
}
