#!/usr/bin/env bash
# mpv-bili-danmaku installer v0.2: compile the current local adapter with
# the v0.1 authentication/diagnostic patch applied to a temporary upstream copy.
# Replaces both the old install.sh and fix-auth.sh workflow.
set -euo pipefail
here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
helpers=$(dirname -- "$here")
cache=${XDG_CACHE_HOME:-$HOME/.cache}/mpv-bili-danmaku
revda=${REVDA_SRC:-$cache/Revda-Next}
target="$helpers/danmaku.run"

for cmd in go gofmt python3; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
        printf 'Missing dependency: %s\n' "$cmd" >&2
        exit 1
    fi
done
[[ -f "$here/main.go" ]] || { echo "Missing $here/main.go" >&2; exit 1; }
mkdir -p "$cache" "$helpers"
if [[ ! -e "$revda" ]]; then
    if [[ -n "${REVDA_SRC:-}" ]]; then
        echo "REVDA_SRC does not exist: $revda" >&2
        exit 1
    fi
    echo '[1/4] Cloning Revda-Next (go-mygo)...'
    git clone --branch go-mygo --single-branch --depth 1 https://github.com/xmengnet/Revda-Next.git "$revda"
else
    echo "[1/4] Reusing local source: $revda"
fi
revda=$(cd -- "$revda" && pwd)
[[ -f "$revda/go.mod" && -f "$revda/internal/engine/danmaku/bilibili.go" ]] || {
    echo "Invalid Revda-Next source directory: $revda" >&2; exit 1;
}
# Keep the cached checkout pristine. Do not update or pull it on rebuilds.
work=$(mktemp -d)
out=''
cleanup() {
    rm -rf -- "$work"
    if [[ -n "$out" ]]; then rm -f -- "$out"; fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir -p "$work/revda"
cp -a "$revda/." "$work/revda/"
# Keep the previous binary until the replacement is built successfully.
out=$(mktemp "$helpers/.bili_danmaku.run.XXXXXX")
echo '[2/4] Applying authentication and diagnostic patch...'
python3 - "$work/revda/internal/engine/danmaku/bilibili.go" <<'PY'
import pathlib, re, sys
p = pathlib.Path(sys.argv[1]); s = p.read_text()
def replace(old, new):
    global s
    if s.count(old) != 1:
        raise SystemExit('Unsupported upstream source; expected exactly one occurrence of: '+old[:85])
    s = s.replace(old, new, 1)
def regex(pattern, new):
    global s
    s, n = re.subn(pattern, lambda _: new, s, count=1, flags=re.S)
    if n != 1:
        raise SystemExit('Unsupported upstream source; missing expected auth block')
if '"log"' not in s:
    replace('"io"', '"io"\n\t"log"')
replace('c.runOnce(ctx)', '''if err := c.runOnce(ctx); err != nil && ctx.Err() == nil {
            log.Printf("[bili-auth] connection ended: %v", err)
        }''')
replace('cfg.Header.Set("User-Agent", userAgent)', '''cfg.Header.Set("User-Agent", userAgent)
    cfg.Dialer = &net.Dialer{Timeout: 10 * time.Second}''')
if '"net"' not in s:
    replace('"net/http"', '"net"\n\t"net/http"')
replace('ws.PayloadType = websocket.BinaryFrame', 'log.Print("[bili-auth] WebSocket connected; sending auth")\n\tws.PayloadType = websocket.BinaryFrame')
# Never emit response bodies or cookies in diagnostic logs.
replace('defer resp.Body.Close()\n\t\tb, err := io.ReadAll(resp.Body)', '''defer resp.Body.Close()
        if resp.StatusCode != http.StatusOK {
            return nil, fmt.Errorf("%s: HTTP %d", req.URL.Path, resp.StatusCode)
        }
        b, err := io.ReadAll(resp.Body)''')
regex(r'return nil, fmt\.Errorf\("bilibili api %s: bad json: %\.120s", u, b\)', 'return nil, fmt.Errorf("%s: invalid JSON response", req.URL.Path)')
# Keep browser device identifiers when present, and generate a fingerprint only
# if the browser did not supply one. UID must match the logged-in cookie.
regex(r'\t// 1\. buvid fingerprint[^\n]*\n.*?\n\t// 2\. short id', '''    cookie := strings.TrimSpace(c.cookie)
    cookieValue := func(name string) string {
        for _, item := range strings.Split(cookie, ";") {
            k, v, ok := strings.Cut(strings.TrimSpace(item), "=")
            if ok && k == name { return v }
        }
        return ""
    }
    addCookie := func(k, v string) {
        if v != "" && cookieValue(k) == "" {
            if cookie != "" { cookie += "; " }
            cookie += k + "=" + v
        }
    }
    buvid3 := cookieValue("buvid3")
    if buvid3 == "" {
        spi, err := get(apiBuvid, "", "")
        if err != nil { return nil, fmt.Errorf("finger/spi: %w", err) }
        spiData, _ := spi["data"].(map[string]any)
        buvid3, _ = spiData["b_3"].(string)
        buvid4, _ := spiData["b_4"].(string)
        if buvid3 == "" { return nil, errors.New("finger/spi: missing buvid3") }
        addCookie("buvid3", buvid3)
        addCookie("buvid4", buvid4)
    }
    addCookie("b_nut", strconv.FormatInt(time.Now().Unix(), 10))
    uid, _ := strconv.ParseInt(cookieValue("DedeUserID"), 10, 64)
    if uid < 0 || cookieValue("SESSDATA") == "" { uid = 0 }
    log.Printf("[bili-auth] fingerprint ready; login UID present=%t", uid > 0)

    // 2. short id''')
replace('imgKey, subKey, err := fetchWBIKeys(ctx, cookie)', '''log.Printf("[bili-auth] real room resolved: %d", int(realID))
    imgKey, subKey, err := fetchWBIKeys(ctx, cookie)''')
replace('signed := encodeWBI(', '''if len(imgKey) != 32 || len(subKey) != 32 {
        return nil, errors.New("nav: missing or invalid WBI keys")
    }
    log.Print("[bili-auth] WBI keys ready")
    signed := encodeWBI(''')
replace('token, _ := dmData["token"].(string)', '''token, _ := dmData["token"].(string)
    if token == "" { return nil, errors.New("getDanmuInfo: empty token") }
    log.Print("[bili-auth] danmu token received")''')
regex(r'"uid":\s*0,', '"uid": uid,')
regex(r'case 8: // auth reply[^\n]*', '''case 8:
            var reply struct { Code *int `json:"code"` }
            if json.Unmarshal(body, &reply) == nil && reply.Code != nil {
                log.Printf("[bili-auth] WebSocket auth reply: code=%d", *reply.Code)
            } else {
                log.Print("[bili-auth] WebSocket auth reply: unknown format")
            }''')
# Prevent indefinite waits in the nav stage.
replace('resp, err := http.DefaultClient.Do(req)', 'resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)')
p.write_text(s)
PY
gofmt -w "$work/revda/internal/engine/danmaku/bilibili.go"

# Build inside the copied module to satisfy Go's internal-package rule.
# The adapter and tests are always read from the current local directory.
mkdir -p "$work/revda/cmd"
pkg=$(mktemp -d "$work/revda/cmd/mpv-bili-danmaku.XXXXXX")
cp -- "$here/main.go" "$pkg/"
if [[ -f "$here/main_test.go" ]]; then
    cp -- "$here/main_test.go" "$pkg/"
fi
rel="./cmd/$(basename -- "$pkg")"
echo '[3/4] Testing and building...'
(
    cd "$work/revda"
    go test "$rel"
    go build -trimpath -o "$out" "$rel"
)
chmod 755 "$out"
mv -f -- "$out" "$target"
out=''
printf '[4/4] Installed %s\n' "$target"
if command -v git >/dev/null 2>&1; then
    git -C "$revda" rev-parse HEAD 2>/dev/null || true
fi
echo 'Restart the mpv live window to use the new binary.'
