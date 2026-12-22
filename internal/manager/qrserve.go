package manager

// qrserve.go serves the login QR over loopback and keeps it fresh.
//
// The bridge only answers "what does the kernel service hold right now" as a
// base64 PNG. Everything else - when to poll, when a code has expired, how to
// get a new one, whether a remembered session can skip the QR entirely - is
// decided here, because that is business logic and this side owns it. Keeping
// it out of goq also means the same JS runs unchanged on Windows, where
// nobody asks for a QR.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// QRPort is where the login QR is published.
const QRPort = 3011

// qrReply mirrors the loginPicture / loginStatus answer from goq.
type qrReply struct {
	Png    string `json:"png"`
	Status string `json:"status"`
	At     int64  `json:"at"`
	// Expire is the kernel-reported lifetime in seconds; 0 means unknown.
	Expire int    `json:"expire"`
	Err    string `json:"err"`
}

// qrCache holds the last picture and the state needed to decide a refresh.
type qrCache struct {
	mu       sync.Mutex
	png      string
	at       time.Time
	last     time.Time
	status   string
	expire   int
	bridgeAt int64 // millisecond stamp from the client: when the code was made
	done     bool  // login succeeded; stop refreshing
}

const (
	// qrMinRefresh bounds how often a forced fetch reaches the client.
	qrMinRefresh = 2 * time.Second
	// qrTTL is the fallback lifetime when the kernel does not report one.
	qrTTL = 90 * time.Second
	// qrRefreshBeat is how often the keeper checks whether a new code is due.
	qrRefreshBeat = 4 * time.Second
	// qrRealLife is what a code actually survives, measured on the live client by the
	// operator: scans fail from about twenty seconds on, so the window is that short;
	// the kernel reports 120s but a scan past ~60s is already rejected, so the
	// replacement happens well before that.
	qrRealLife = 20 * time.Second
)

// fetchQR asks the kernel login service for the current QR. An empty picture
// with a status is a normal answer: the code has not arrived yet.
func (l *qqLink) fetchQR(ctx context.Context, force bool) (string, string, string) {
	if l == nil || l.svc == nil {
		return "", "idle", "no active session"
	}
	if l.qr == nil {
		return "", "idle", "qr cache not ready"
	}
	l.qr.mu.Lock()
	if force && time.Since(l.qr.last) < qrMinRefresh {
		png, status := l.qr.png, l.qr.status
		l.qr.mu.Unlock()
		return png, status, ""
	}
	l.qr.last = time.Now()
	l.qr.mu.Unlock()

	// The bridge owns the only cache. Keeping a second one here let the two drift:
	// this side believed a picture existed while the script held none, so it never
	// fetched again and the login service was never initialised. A read hits the
	// script's own memory unless force is set, so polling costs nothing.

	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out qrReply
	if err := l.svc.Call("loginPicture", force).Do(cctx, &out); err != nil {
		return "", "error", err.Error()
	}
	l.qr.mu.Lock()
	// Only a genuinely new picture refreshes the clock. Re-stamping the same
	// bytes is what made qrDue think an expired code was still fresh.
	if out.Png != "" && out.Png != l.qr.png {
		l.qr.png = out.Png
		l.qr.at = time.Now()
	}
	if out.At > 0 {
		l.qr.bridgeAt = out.At
	}
	if out.Status != "" {
		l.qr.status = out.Status
	}
	if out.Expire > 0 {
		l.qr.expire = out.Expire
	}
	if out.Status == "succeed" {
		l.qr.done = true
	}
	l.qr.mu.Unlock()
	return out.Png, out.Status, out.Err
}

// qrDue reports whether the cached code should be replaced now. It is measured
// from the client's own creation stamp, because only the client knows when the
// code was actually minted.
func (l *qqLink) qrDue() bool {
	l.qr.mu.Lock()
	defer l.qr.mu.Unlock()
	if l.qr.done || l.qr.status == "succeed" || l.qr.status == "scanned" {
		return false
	}
	if l.qr.png == "" {
		return true
	}
	// Only the kernel may retire a code. Replacing it on a timer revokes a
	// session a scan might still be finishing, which is what made an authorised
	// login get rejected. The bridge asks for a new picture from its own expiry
	// callback, so this side only mirrors that state.
	if l.qr.status == "expired" || l.qr.status == "failed" {
		return true
	}
	// A code is retired only when the client says it is spent, or when the page is
	// reloaded by the operator. Any age-based rotation here is this process calling
	// getQRCodePicture, which mints a new code and revokes the old one -- that is
	// what kept killing a scan the phone had just read, and it made the outcome of
	// a login depend on the operator's typing speed.
	return false
}

// InvalidateQR drops every cached picture and phase. A refreshed bridge script
// starts with an empty login state, so keeping this side's picture would leave the
// runtime believing a code exists while the client holds none -- no fetch would be
// issued, the login service would never initialise, and a scan could never be
// confirmed. Called from the installer right after the script is replaced.
func (l *qqLink) InvalidateQR(reason string) {
	if l.qr == nil {
		return
	}
	l.qr.mu.Lock()
	l.qr.png = ""
	l.qr.status = "idle"
	l.qr.at = time.Time{}
	l.qr.done = false
	l.qr.mu.Unlock()
	if l.log != nil {
		l.log.Infof("qr: cache invalidated (%s)", reason)
	}
}

// pageOpen reports whether the login page is still listening.
func (l *qqLink) pageOpen() bool {
	l.qrSrvMu.Lock()
	defer l.qrSrvMu.Unlock()
	return l.qrSrv != nil
}

// adoptQRServe records the live login page so a later success can retire it.
func (l *qqLink) adoptQRServe(srv *http.Server) {
	l.qrSrvMu.Lock()
	l.qrSrv = srv
	l.qrSrvMu.Unlock()
}

// stopQRServe closes the login page once its job is done. Closing is idempotent
// and keeps the port from staying open for the life of the process.
func (l *qqLink) stopQRServe(reason string) {
	l.qrSrvMu.Lock()
	srv := l.qrSrv
	l.qrSrv = nil
	l.qrSrvMu.Unlock()
	if srv == nil {
		return
	}
	_ = srv.Close()
	if l.log != nil {
		l.log.Infof("qr: login page closed (%s)", reason)
	}
}

// LoginDone reports a completed login, which is the signal to retire the page.
func (l *qqLink) LoginDone() bool {
	if l.qr == nil {
		return false
	}
	l.qr.mu.Lock()
	defer l.qr.mu.Unlock()
	return l.qr.done
}

// MarkLoginSucceeded records a login observed outside the QR fetch path, such as
// the hello frame of a client that came back with a remembered session.
func (l *qqLink) MarkLoginSucceeded() {
	if l.qr == nil {
		return
	}
	l.qr.mu.Lock()
	already := l.qr.done
	l.qr.done = true
	l.qr.mu.Unlock()
	if !already {
		l.stopQRServe("login succeeded")
	}
}

// startQRRefresher keeps a valid code published until login succeeds. A code
// that expires while the operator is away would otherwise need a manual nudge,
// which is exactly the "headless box with no window" failure this avoids.
func startQRRefresher(l *qqLink) {
	go func() {
		t := time.NewTicker(qrRefreshBeat)
		defer t.Stop()
		for range t.C {
			l.qr.mu.Lock()
			done := l.qr.done
			l.qr.mu.Unlock()
			if done {
				l.stopQRServe("login succeeded")
				return
			}
			// A client that came back with a remembered session reports no account
			// in its hello frame, so the goq self-identity atom is asked instead.
			if l.svc != nil && l.pageOpen() {
				pctx, pcancel := context.WithTimeout(context.Background(), 3*time.Second)
				var si struct {
					OK  bool   `json:"ok"`
					Uin string `json:"uin"`
				}
				logged := l.svc.Call("getSelfUin").Do(pctx, &si) == nil && si.OK && si.Uin != ""
				pcancel()
				if logged {
					l.MarkLoginSucceeded()
					return
				}
			}
			if !l.qrDue() {
				continue
			}
			_, st, errMsg := l.fetchQR(context.Background(), true)
			if l.log != nil {
				if st == "succeed" {
					l.log.Infof("qr: login succeeded, refreshing stops")
				} else if errMsg != "" {
					l.log.Warnf("qr: refresh failed: %s", errMsg)
				}
			}
			if st == "succeed" {
				// Ask the client to remember this account so the next start can
				// quick-login instead of showing a code again.
				actx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				var out map[string]any
				if err := l.svc.Call("loginAuto", true).Do(actx, &out); err != nil {
					if l.log != nil {
						l.log.Warnf("qr: enabling auto login failed: %v", err)
					}
				} else if l.log != nil {
					l.log.Infof("qr: auto login enabled %v", out)
				}
				cancel()
				l.stopQRServe("login succeeded")
				return
			}
		}
	}()
}

// tryQuickLogin uses a remembered session when the client still has one. The
// password path is deliberately not used: it needs device verification proofs
// and a plaintext secret for no benefit.
func (l *qqLink) tryQuickLogin(ctx context.Context) {
	if l == nil || l.svc == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var list []map[string]any
	if err := l.svc.Call("loginList").Do(cctx, &list); err != nil || len(list) == 0 {
		return
	}
	uin := ""
	for _, it := range list {
		if v, ok := it["uin"]; ok && v != nil {
			uin = fmt.Sprint(v)
			break
		}
	}
	if uin == "" || uin == "0" {
		return
	}
	if l.log != nil {
		l.log.Infof("qr: remembered session for uin=%s, trying quick login", uin)
	}
	if err := l.svc.Call("quickLogin", uin).Do(cctx, nil); err != nil && l.log != nil {
		l.log.Warnf("qr: quick login failed, will fall back to QR: %v", err)
	}
}

// stripDataURL removes a "data:image/png;base64," prefix when present.
func stripDataURL(s string) string {
	for i := 0; i+7 < len(s); i++ {
		if s[i] == 'b' && s[i+1] == 'a' && s[i+2] == 's' && s[i+3] == 'e' && s[i+4] == '6' && s[i+5] == '4' && s[i+6] == ',' {
			return s[i+7:]
		}
	}
	return s
}

// qrPage is the operator's login screen. It never mints a code by itself: it
// shows whatever is cached, counts down from the lifetime the client reported,
// and offers an explicit refresh. Rotating on a timer is what used to revoke a
// code the phone had just read.
const qrPage = `<!doctype html><html lang="zh"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>BreezeFlow 登录</title>
<style>
:root{--bg:#0f1116;--card:#171a21;--ink:#e8ebf2;--mute:#8b93a7;--ok:#57d38c;--warn:#ffb454;--bad:#ff7a7a}
*{box-sizing:border-box}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;
background:radial-gradient(1200px 600px at 50% -10%,#1b2030,var(--bg));color:var(--ink);
font-family:system-ui,-apple-system,"Segoe UI",sans-serif}
.card{width:min(440px,92vw);background:var(--card);border:1px solid rgba(255,255,255,.07);
border-radius:20px;padding:28px;box-shadow:0 24px 60px rgba(0,0,0,.45);text-align:center}
h1{margin:0 0 6px;font-size:19px;font-weight:600;letter-spacing:.3px}
.sub{margin:0 0 22px;font-size:13px;color:var(--mute)}
.frame{display:inline-block;padding:14px;background:#fff;border-radius:16px}
img{display:block;width:260px;height:260px;image-rendering:pixelated}
img.dim{opacity:.18;filter:grayscale(1)}
.status{margin-top:20px;font-size:14px;color:var(--mute);min-height:22px}
.status b{color:var(--ok)}
.status.warn b{color:var(--warn)}
.status.bad b{color:var(--bad)}
.bar{margin-top:14px;height:4px;border-radius:99px;background:rgba(255,255,255,.08);overflow:hidden}
.bar i{display:block;height:100%;width:0;background:var(--ok);transition:width .4s linear}
button{margin-top:18px;padding:9px 18px;border-radius:11px;border:1px solid rgba(255,255,255,.12);
background:rgba(255,255,255,.04);color:var(--ink);font-size:13px;cursor:pointer}
button:hover{background:rgba(255,255,255,.09)}
</style></head><body>
<div class="card">
  <h1>扫码登录 QQ</h1>
  <p class="sub">用手机 QQ 扫描下方二维码，并在手机上点击确认</p>
  <div class="frame"><img id="q" alt="登录二维码"></div>
  <div class="status" id="s">加载中…</div>
  <div class="bar"><i id="bar"></i></div>
  <button id="rf" type="button">刷新二维码</button>
</div>
<script>
var q=document.getElementById('q'),s=document.getElementById('s'),bar=document.getElementById('bar'),
    rf=document.getElementById('rf'),stamp=0,busy=false;
function show(text,tone){s.innerHTML=text;s.className='status'+(tone?' '+tone:'')}
async function tick(){
  try{
    var j=await (await fetch('/qr/status',{cache:'no-store'})).json();
    if(j.loggedIn){show('<b>已登录</b>');bar.style.width='100%';q.className='';return}
    // A new picture is detected by its age going backwards, not by polling the
    // image: fetching the image is a read and must not replace the code.
    if(!stamp||j.age<stamp-1){q.src='/qr.png?_='+Date.now()}
    stamp=j.age||0;
    var life=j.expire||120,left=Math.max(0,life-stamp);
    bar.style.width=(100*left/life).toFixed(0)+'%';
    var st=j.status||'';
    if(st==='scanned'){q.className='dim';show('<b>已扫码，请在手机上确认</b>','warn')}
    else if(st==='expired'||st==='failed'){q.className='dim';show('<b>二维码已过期</b>，请点下方刷新','bad')}
    else if(st==='succeed'){show('<b>已登录</b>')}
    else{q.className='';show('可扫描　剩余 <b>'+left+'s</b>')}
  }catch(e){show('连接中断，重试中…','bad')}
}
rf.onclick=async function(){
  if(busy)return;busy=true;rf.disabled=true;
  try{await fetch('/qr/refresh',{cache:'no-store'});stamp=0}catch(e){}
  busy=false;rf.disabled=false;tick()
};
setInterval(tick,1000);tick();
</script></body></html>`

// writePNG answers with the decoded picture, or a JSON reason when there is none.
func (l *qqLink) writePNG(w http.ResponseWriter, r *http.Request, force bool) {
	png, status, errMsg := l.fetchQR(r.Context(), force)
	if png == "" {
		w.Header().Set("content-type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"ready": false, "status": status, "err": errMsg})
		return
	}
	raw, decErr := base64.StdEncoding.DecodeString(stripDataURL(png))
	if decErr != nil || len(raw) == 0 {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("qr decode failed"))
		return
	}
	w.Header().Set("content-type", "image/png")
	w.Header().Set("cache-control", "no-store")
	_, _ = w.Write(raw)
}

// startQRServe publishes the QR endpoints and starts the keeper.
//
// It binds every interface on purpose: the page must be reachable from a phone
// on the network without an SSH tunnel, and a login code is spent by whoever
// scans it with their own account. The window is short by design -- the page
// closes as soon as a login completes, and it only exists while this run was
// started with the QR switch.
func startQRServe(link *qqLink) (*http.Server, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/qr.png", func(w http.ResponseWriter, r *http.Request) {
		link.writePNG(w, r, r.URL.Query().Get("force") != "")
	})
	mux.HandleFunc("/qr/refresh", func(w http.ResponseWriter, r *http.Request) {
		link.writePNG(w, r, true)
	})
	mux.HandleFunc("/qr/status", func(w http.ResponseWriter, r *http.Request) {
		link.qr.mu.Lock()
		ready := link.qr.png != ""
		status := link.qr.status
		expire := link.qr.expire
		age := int64(0)
		if ready {
			age = int64(time.Since(link.qr.at).Seconds())
		}
		done := link.qr.done
		link.qr.mu.Unlock()
		w.Header().Set("content-type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ready": ready, "status": status, "expire": expire, "age": age,
			"loggedIn": done, "port": QRPort,
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		// Serving an already-old code wastes the operator's first scans, so mint a
		// fresh one before handing out the markup.
		if link.qrDue() {
			_, _, _ = link.fetchQR(r.Context(), true)
		}
		w.Header().Set("content-type", "text/html; charset=utf-8")
		w.Header().Set("cache-control", "no-store")
		_, _ = w.Write([]byte(qrPage))
	})
	srv := &http.Server{
		Addr:              fmt.Sprintf("0.0.0.0:%d", QRPort),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	link.adoptQRServe(srv)
	startQRRefresher(link)
	go link.tryQuickLogin(context.Background())
	go func() { _ = srv.ListenAndServe() }()
	return srv, nil
}
