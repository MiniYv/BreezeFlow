// The only JS in the project.
//
// Shape: a table of atomic calls plus a localhost server that Go posts to.
// Every decision -- which call, in what order, how many retries, what the result
// means -- lives in Go. This file never branches on business state; it looks a
// name up and calls it.
//
// The server exists because the file-queue route cost a 150 ms timer scan plus a
// 40 ms poll on every request. A loopback POST is about half a millisecond.

(function () {
  // The hook installs __bf_rq before this script runs (it falls back to
  // process.mainModule on its own). Linux Electron drops mainModule entirely, so
  // reaching for it directly would throw before any of the bridge exists.
  var __rq = globalThis.__bf_rq || function (m) { return process.mainModule.require(m); };
  var fs = __rq('fs');
  var http = __rq('http');
  var https = __rq('https');

  // The hook's bootstrap installs its own grab that calls getNTWrapperSession()
  // with no argument and on the wrong object, so a logged-in client still yields
  // no session. Override it here with the verified shape:
  //   wrapper.NodeIQQNTWrapperSession.getNTWrapperSession('nt_1')
  // The hook re-invokes globalThis.__bf_grab on a timer, so this replacement
  // takes effect without touching the native layer.
  globalThis.__bf_grab = function () {
    try {
      // A later injection can overwrite __bf_wrapper_path with its own empty
      // value, because wrapper.node was already mapped and never dlopen'd again.
      // Fall back to the same lookup the API path uses, which is proven to work.
      var path = globalThis.__bf_wrapper_path;
      var w = null;
      if (path) { try { w = __rq(path); } catch (e) { } }
      if (!w) { try { var fw = findWrapper(false); if (fw && fw.mod) w = fw.mod; } catch (e) { } }
      if (!w) { globalThis.__bf_grabErr = 'wrapper not resolvable'; return; }
      var cls = w.NodeIQQNTWrapperSession;
      // A wrapper session only exists after the startup session is created:
      // Some QQ builds require the startup wrapper before the NT session becomes available.
      if (!globalThis.__bf_startup) {
        try {
          var sw = w.NodeIQQNTStartupSessionWrapper;
          if (sw && typeof sw.create === 'function') {
            globalThis.__bf_startup = sw.create();
          }
        } catch (e) { globalThis.__bf_startupErr = String(e).slice(0, 120); }
      }
      // Two entries exist and they are not interchangeable: one may answer with a
      // session that yields no message service while the other yields the live
      // one. Prefer whichever can hand out a message service, and keep the first
      // usable session as a fallback.
      var sess = null;
      var fallback = null;
      var tries = [];
      var entries = [];
      var makeEntry = function (tag, fn) { entries.push([tag, fn]); };
      if (cls && typeof cls.getNTWrapperSession === 'function') {
        ['nt_1', 'nt_2', 'nt_3', 'nt_4', 'nt_5'].forEach(function (name) {
          makeEntry(name, function () { return cls.getNTWrapperSession(name); });
        });
      }
      if (cls && typeof cls.get === 'function') {
        makeEntry('get', function () { return cls.get(); });
      }
      // Last resort: the live session may only be reachable as a plain object in
      // the process global. Scan a bounded number of keys for something that can
      // hand out a message service.
      makeEntry('global-scan', function () {
        var keys = [];
        try { keys = Object.keys(globalThis); } catch (e) { return null; }
        for (var i = 0; i < keys.length && i < 4000; i++) {
          var o = null;
          try { o = globalThis[keys[i]]; } catch (e) { continue; }
          if (!o || typeof o !== 'object') continue;
          if (typeof o.getMsgService !== 'function') continue;
          try { if (o.getMsgService()) return o; } catch (e) {}
        }
        return null;
      });
      for (var ei = 0; ei < entries.length; ei++) {
        var cand = null;
        try { cand = entries[ei][1](); } catch (e) {
          tries.push(entries[ei][0] + ':err:' + String(e).slice(0, 60));
          continue;
        }
        if (!cand) { tries.push(entries[ei][0] + ':null'); continue; }
        var live = null;
        if (typeof cand.getMsgService === 'function') {
          try { live = cand.getMsgService(); } catch (e) { tries.push(entries[ei][0] + ':msgs-err'); }
        }
        tries.push(entries[ei][0] + (live ? ':live' : ':no-msgs'));
        if (live) { sess = cand; globalThis.__bf_msgs = live; break; }
        if (!fallback) fallback = cand;
      }
      globalThis.__bf_tries = tries;
      if (!sess) sess = fallback;
      if (!sess) return;
      globalThis.__bf_sess = sess;

    } catch (e) {
      globalThis.__bf_grabErr = String(e).slice(0, 200);
    }
  };
  globalThis.__bf_grab();

  var BRIDGE_PORT = {{bridgePort}};
  var EVENT_PORT = {{eventPort}};
  var LOG_PATH = '{{inboxPath}}';
  var BRIDGE_VER = {{bridgeVer}};
  var BRIDGE_TOKEN = '{{bridgeToken}}';

  /* QQ's message objects are cyclic, so plain JSON.stringify throws. Cycles are
   * cut, depth and width capped, throwing getters skipped. */
  // Minimal protobuf writer for the poke OIDB packet; QQ exposes only a raw SSO
// sender for nudges, so the envelope is built here by hand.
function pbVarint(n) {
  var out = []; n = n >>> 0;
  while (n > 127) { out.push((n & 127) | 128); n >>>= 7; }
  out.push(n);
  return out;
}
function pbUint(field, n) {
  return pbVarint((field << 3) | 0).concat(pbVarint(n));
}
function pbBytes(field, bytes) {
  return pbVarint((field << 3) | 2).concat(pbVarint(bytes.length)).concat(bytes);
}
// Reads just enough protobuf to surface the OIDB error code from a response.
function pbDecode(buf) {
  var p = 0, out = {};
  while (p < buf.length) {
    var tag = 0, shift = 0, b;
    do { b = buf[p++]; tag |= (b & 127) << shift; shift += 7; } while (b & 128);
    var field = tag >>> 3, wire = tag & 7, v = 0, sh = 0, len = 0;
    if (wire === 0) {
      do { b = buf[p++]; v |= (b & 127) << sh; sh += 7; } while (b & 128);
      out[field] = v;
    } else if (wire === 2) {
      do { b = buf[p++]; len |= (b & 127) << sh; sh += 7; } while (b & 128);
      out[field] = buf.slice(p, p + len); p += len;
    } else if (wire === 5) { p += 4; } else if (wire === 1) { p += 8; } else { break; }
  }
  return out;
}
// pttTrans (voice-to-text) helpers. Field tags come from the ptt_trans_worker
// encoder: the outer request selects scene by `type` and carries one item, the
// response mirrors it with errCode and text. md5 is a 32-char lowercase hex
// string, not the raw bytes (raw bytes are rejected with errCode -1079).
function pbStr(field, s) {
  var bytes = [];
  for (var i = 0; i < s.length; i++) bytes.push(s.charCodeAt(i) & 0xff);
  return pbBytes(field, bytes);
}
// uint64 varint from a decimal string. Done with base-128 long division on the
// string so it needs no BigInt and stays exact above 2^53 (server msg ids).
function pbUint64(field, v) {
  var s = String(v).replace(/[^0-9]/g, '');
  if (s === '') s = '0';
  var digits = [];
  while (s !== '0') {
    var rem = 0, next = '';
    for (var i = 0; i < s.length; i++) {
      var cur = rem * 10 + (s.charCodeAt(i) - 48);
      var q = Math.floor(cur / 128);
      rem = cur - q * 128;
      if (next !== '' || q !== 0) next += String(q);
    }
    digits.push(rem);
    s = (next === '') ? '0' : next;
  }
  if (digits.length === 0) digits.push(0);
  for (var j = 0; j < digits.length - 1; j++) digits[j] |= 0x80;
  return pbVarint((field << 3) | 0).concat(digits);
}
// decodePttResp reads errCode and text out of a pttTrans response buffer.
function decodePttResp(buf, isGroup) {
  var outer = pbDecode(buf);
  var sub = outer[isGroup ? 2 : 3];
  if (!sub) return { errCode: -1, text: '' };
  var r = pbDecode(sub);
  var errCode = (typeof r[2] === 'number') ? r[2] : -1;
  var text = '';
  var tb = r[isGroup ? 9 : 8];
  if (tb) { try { text = Buffer.from(tb).toString('utf8'); } catch (e) { } }
  return { errCode: errCode, text: text };
}

function ser(v) {
    var seen = [];
    function w(x, d) {
      if (x === null || x === undefined) return null;
      var t = typeof x;
      if (t === 'string' || t === 'number' || t === 'boolean') return x;
      if (t !== 'object') return String(x).slice(0, 64);
      if (d > 6) return '[deep]';
      for (var i = 0; i < seen.length; i++) if (seen[i] === x) return '[cycle]';
      seen.push(x);
      var o;
      if (Object.prototype.toString.call(x) === '[object Array]') {
        o = [];
        for (var j = 0; j < x.length && j < 200; j++) o.push(w(x[j], d + 1));
      } else {
        o = {};
        var ks = [];
        try { ks = Object.getOwnPropertyNames(x); } catch (e) { ks = []; }
        for (var k = 0; k < ks.length && k < 96; k++) {
          var kk = ks[k];
          if (kk === '__proto__' || kk === 'constructor') continue;
          try {
            var vv = x[kk];
            if (typeof vv === 'function') continue;
            o[kk] = w(vv, d + 1);
          } catch (e) { }
        }
      }
      seen.length--;
      return o;
    }
    try { return JSON.stringify(w(v, 0)); } catch (e) { return '"serialize failed"'; }
  }

  function sess() { return globalThis.__bf_sess; }
  // Early injection leaves __bf_msgs pointing at the instance created during
  // startup; the service QQ actually uses later is the one getMsgService()
  // returns (they are different objects, and only the fresh one accepts a
  // listener). The cache stays as a fallback for when session lookup is not
  // available yet.
  function msgs() {
    var s = sess();
    if (s && typeof s.getMsgService === 'function') {
      try {
        var m = s.getMsgService();
        if (m) return m;
      } catch (e) { }
    }
    return globalThis.__bf_msgs || null;
  }
  function peer(chatType, peerUid) {
    return { chatType: chatType, peerUid: String(peerUid), guildId: '' };
  }
  // Group admin calls all live on the same service; a single lookup keeps the
  // failure text in one place.
  function groupService() {
    var s = sess();
    if (!s || typeof s.getGroupService !== 'function') throw new Error('group service not ready');
    var g = s.getGroupService();
    if (!g) throw new Error('group service not ready');
    return g;
  }
  // psKey for qun.qq.com, the domain the bulletin calls need; same tip-off route
  // the qzone key uses, just a different domain.
  function qunPSkey() {
    var s = sess();
    if (!s || typeof s.getTipOffService !== 'function') throw new Error('tip-off service unavailable');
    var svc = s.getTipOffService();
    if (!svc || typeof svc.getPskey !== 'function') throw new Error('pskey unavailable');
    var r = svc.getPskey(['qun.qq.com'], true);
    var pick = function (v) {
      var m = v && (v.domainPskeyMap || v.pskeyMap || v);
      if (!m) return '';
      var x = (typeof m.get === 'function') ? m.get('qun.qq.com') : m['qun.qq.com'];
      return String(x || '');
    };
    return Promise.resolve(r).then(pick);
  }
  // Doubt-friend calls live on the buddy service; a single lookup keeps the
  // failure text in one place.
  function buddyService() {
    var s = sess();
    if (!s || typeof s.getBuddyService !== 'function') throw new Error('buddy service not ready');
    var b = s.getBuddyService();
    if (!b) throw new Error('buddy service not ready');
    return b;
  }

  /* Map replies are JavaScript Maps; JSON.stringify would render them as {}. */
  function mapGet(m, key) {
    if (!m || typeof m.get !== 'function') return null;
    var v = m.get(key);
    return (v === undefined || v === null) ? null : String(v);
  }

  /* Maps serialize as {}; callers that need the entries get an array instead. */
  function mapToArray(m) {
    if (!m) return [];
    var out = [];
    if (typeof m.forEach === 'function') {
      m.forEach(function (v, k) { out.push({ key: String(k), value: v }); });
      return out;
    }
    return out;
  }

  /* The group list callback carries an array of group records. */
  function normalizeGroups(list) {
    var out = [];
    if (!list || typeof list.length !== 'number') return out;
    for (var i = 0; i < list.length; i++) {
      var g = list[i];
      if (!g) continue;
      out.push({ groupCode: String(g.groupCode || ''), groupName: String(g.groupName || '') });
    }
    return out;
  }

  // --- login QR -------------------------------------------------------------
  // QR is read straight from NodeIKernelLoginService as a base64 PNG, so a
  // headless box never needs a screenshot. The wrapper module is already in the
  // require cache: loading a second copy would register twice and kill the
  // process, so the cache is walked instead.

  // Linux Electron has no process.mainModule; report absence instead of throwing.
  function rootModule() { return process.mainModule || null; }
  function mainFilename() { return (process.mainModule && process.mainModule.filename) || ""; }
  // Same process QQ already runs in, so the wrapper module is in the require
  // cache. Walk it instead of loading a second copy: a second wrapper.node would
  // register twice and take the process down.

  function hostRequire() {
    try {
      if (process.mainModule && process.mainModule.require) {
        return process.mainModule.require.bind(process.mainModule);
      }
    } catch (e) { }
    try {
      if (typeof module !== 'undefined' && module.require) return module.require.bind(module);
    } catch (e) { }
    return null;
  }

  function looksLikeWrapper(x) {
    if (!x || typeof x !== 'object') return false;
    return !!(x.NodeIQQNTWrapperEngine || x.NodeIQQNTWrapperSession);
  }

  function scanModules(mod, depth, out) {
    if (!mod || depth > 4 || out.found) return;
    var ex = null;
    try { ex = mod.exports; } catch (e) { ex = null; }
    if (looksLikeWrapper(ex)) { out.found = ex; out.where = mod.filename || mod.id; return; }
    var kids = mod.children || [];
    for (var i = 0; i < kids.length && !out.found; i++) scanModules(kids[i], depth + 1, out);
  }

  var wrapperCache = null;

  function findWrapper(force) {
    if (wrapperCache && !force) return wrapperCache;
    var out = { found: null, where: '' };
    try { scanModules(rootModule(), 0, out); } catch (e) { }
    if (out.found) {
      wrapperCache = { mod: out.found, from: 'require-cache:' + out.where };
      return wrapperCache;
    }
    var req = hostRequire();
    if (req) {
      var cands = [];
      try {
        var p = __rq('path');
        if (process.resourcesPath) {
          cands.push(p.join(process.resourcesPath, 'app', 'wrapper.node'));
          cands.push(p.join(process.resourcesPath, 'app', 'major.node'));
        }
        if (mainFilename()) {
          var dir = p.dirname(mainFilename());
          cands.push(p.join(dir, '..', 'wrapper.node'));
          cands.push(p.join(dir, '..', 'major.node'));
        }
      } catch (e) { }
      for (var i = 0; i < cands.length; i++) {
        try {
          var m = req(cands[i]);
          if (looksLikeWrapper(m)) {
            wrapperCache = { mod: m, from: 'require:' + cands[i] };
            return wrapperCache;
          }
        } catch (e) { }
      }
    }
    return { mod: null, from: '' };
  }

  function pick(obj, names) {
    if (!obj) return null;
    for (var i = 0; i < names.length; i++) {
      try {
        if (typeof obj[names[i]] === 'function') return obj[names[i]].bind(obj);
      } catch (e) { }
    }
    return null;
  }

  function methodNames(obj, cap) {
    var out = [];
    if (!obj) return out;
    try {
      var ks = Object.getOwnPropertyNames(Object.getPrototypeOf(obj) || {});
      for (var i = 0; i < ks.length && out.length < (cap || 60); i++) {
        try { if (typeof obj[ks[i]] === 'function') out.push(ks[i]); } catch (e) { }
      }
      ks = Object.getOwnPropertyNames(obj);
      for (var j = 0; j < ks.length && out.length < (cap || 60); j++) {
        try { if (typeof obj[ks[j]] === 'function' && out.indexOf(ks[j]) < 0) out.push(ks[j]); } catch (e) { }
      }
    } catch (e) { }
    return out;
  }

  var LOGIN = {
    svc: null,
    inited: false,
    listener: null,
    png: null,
    at: 0,
    // expire is the kernel-reported lifetime in seconds; 0 means unknown.
    expire: 0,
    status: 'idle',
    err: '',
    tries: [],
    // r records what each setup call actually answered; without it a silent
    // false is indistinguishable from "already running".
    r: {},
    connected: false,
    done: false
  };

  function loginService() {
    if (LOGIN.svc) return LOGIN.svc;
    var w = findWrapper(false).mod;
    if (!w) throw new Error('wrapper.module.not.found');
    var svc = null;
    var cls = w.NodeIKernelLoginService;
    if (cls) {
      try {
        if (typeof cls.get === 'function') svc = cls.get();
      } catch (e) { LOGIN.tries.push('cls.get: ' + String(e).slice(0, 80)); }
      if (!svc) {
        try { svc = new cls(); } catch (e) { LOGIN.tries.push('new cls: ' + String(e).slice(0, 80)); }
      }
    }
    if (!svc && w.NodeIQQNTWrapperEngine && typeof w.NodeIQQNTWrapperEngine.get === 'function') {
      var eng = w.NodeIQQNTWrapperEngine.get();
      svc = pick(eng, ['getLoginService', 'getLogin', 'loginService']);
      if (svc) svc = svc();
    }
    if (!svc) throw new Error('login.service.not.found');
    LOGIN.svc = svc;
    return svc;
  }

  function loginInit(svc) {
    if (LOGIN.inited) return;
    // Order taken from the reference implementation: register the listener
    // before initConfig/connect. Fetching a picture before onLoginConnected
    // arrives returns a code from a session nobody watches, which is why a scan
    // could be authorised on the phone yet never reach this client.
    loginListener(svc);
    var os = __rq('os') || {};
    var pkg = {};
    try {
      var pkgPath = String(process.resourcesPath || '') + '/app/package.json';
      pkg = JSON.parse(fs.readFileSync(pkgPath, 'utf8'));
    } catch (e) { LOGIN.tries.push('pkg: ' + String(e).slice(0, 80)); }
    var ver = String(pkg.version || '3.2.35-54395');
    var appid = '';
    if (pkg.appid) appid = String(pkg.appid.linux || pkg.appid.win32 || '');
    if (!appid) appid = '537391511';
    var home = String(process.env.HOME || '/root');
    var cfg = {
      machineId: '',
      appid: appid,
      platVer: (os.release ? String(os.release()) : ''),
      commonPath: home + '/.config/QQ',
      clientVer: ver,
      hostName: (os.hostname ? String(os.hostname()) : 'breeze'),
      externalVersion: false
    };
    LOGIN.cfg = cfg;
    var init = pick(svc, ['initConfig']);
    if (init) {
      try { LOGIN.r.init = ser(init(cfg)).slice(0, 60); } catch (e) { LOGIN.r.init = 'err:' + String(e).slice(0, 80); }
    }
    var conn = pick(svc, ['connect', 'start']);
    if (conn) {
      try {
        var cr = conn();
        if (cr && typeof cr.then === 'function') {
          LOGIN.r.connect = 'promise';
          cr.then(function (v) { LOGIN.r.connectDone = ser(v).slice(0, 60); LOGIN.connected = true; },
                  function (e) { LOGIN.r.connectErr = String(e).slice(0, 80); });
        } else {
          LOGIN.r.connect = ser(cr).slice(0, 60);
          if (cr === true) LOGIN.connected = true;
        }
      } catch (e) { LOGIN.r.connect = 'err:' + String(e).slice(0, 80); }
    }
    var lst = pick(svc, ['addKernelLoginListener']);
    LOGIN.r.hasListenerFn = typeof lst === 'function';
    // Start the result watcher exactly once, after the listener exists. Calling it
    // per picture restarted the watch and lost the scan result; not calling it at
    // all left the phone waiting on a confirmation this side never picked up.
    try {
      var sp = pick(svc, ['startPolling']);
      if (sp) {
        var pr = sp();
        if (pr && typeof pr.then === 'function') {
          pr.then(function (v) { LOGIN.polling = true; LOGIN.polled = 'init:' + ser(v).slice(0, 40); },
                  function (e) { LOGIN.polled = 'initerr:' + String(e).slice(0, 60); });
        } else {
          LOGIN.polling = true;
          LOGIN.polled = 'init';
          if (pr === false) LOGIN.polled = 'init:false';
        }
      } else {
        LOGIN.polled = 'init:no-fn';
      }
    } catch (e) { LOGIN.polled = 'init:throw:' + String(e).slice(0, 60); }
    LOGIN.inited = true;
  }

  function loginListener(svc) {
    if (LOGIN.listener) return;
    if (typeof svc.addKernelLoginListener !== 'function') return;
    var L = {
      onQRCodeGetPicture: function (r) {
        try {
          // The verified field is pngBase64QrcodeData; the others are older
          // spellings kept as a cheap fallback.
          var b = r && (r.pngBase64QrcodeData || r.pngBase64 || r.base64);
          if (b) {
            LOGIN.png = String(b); LOGIN.at = Date.now();
            if (!LOGIN.done) { LOGIN.status = 'ready'; }
            LOGIN.err = '';
            // expireTime is the only trustworthy lifetime; a caller uses it to
            // fetch a fresh code before the old one dies.
            try { LOGIN.expire = (r && r.expireTime) ? Number(r.expireTime) : 0; } catch (e) { LOGIN.expire = 0; }
            // The kernel watches the code by itself once it has been fetched; calling
            // startPolling here reset that watch on every refresh, so the scan result
            // never came back. The reference client never calls it either.
            LOGIN.polled = 'kernel';
          }
        } catch (e) { }
      },
      onQRCodeExpired: function () { LOGIN.status = 'expired'; },
      // Ask for a fresh code only when the kernel itself reports expiry. Polling
      // a timer instead revokes the session a scan may still be completing.
        onQRCodeSessionFailed: function () {
          var a = Array.prototype.slice.call(arguments);
          try { LOGIN.err = ser(a); } catch (e) { LOGIN.err = 'failed'; }
          // The kernel repeats this on its own schedule, so the argument pair is the
          // only evidence of why a code is refused; keep the last one for the panel.
          try { LOGIN.failArgs = { type: a[0], code: a[1], raw: ser(a) }; } catch (e) {}
            LOGIN.status = 'expired';
            // The picture is kept on purpose. Clearing it made the read cache miss,
            // each miss fetched another code, and every fetch created a new login
            // session -- a loop that produced failure 1/5 and the risk limit.
        },
      onQRCodeSessionUserScaned: function () { LOGIN.status = 'scanned'; },
      onQRCodeLoginSucceed: function (r) {
        LOGIN.done = true;
        LOGIN.status = 'succeed';
        LOGIN.png = null;
        try { LOGIN.loginResult = ser(r).slice(0, 300); } catch (e) {}
        // Turn on the client's own auto-login and remember-password switches the
        // moment a login lands. The stored credential is only written on a clean
        // exit, so a later start can call quickLogin instead of showing a code.
        try {
          var svc = loginService();
          var auto = pick(svc, ['setAutoLogin']);
          var rem = pick(svc, ['setRemerberPwd']);
          LOGIN.r.autoLogin = auto ? ser(auto(true)).slice(0, 40) : 'missing';
          LOGIN.r.rememberPwd = rem ? ser(rem(true)).slice(0, 40) : 'missing';
        } catch (e) { LOGIN.r.autoLoginErr = String(e).slice(0, 100); }
      },
      onQRCodeLoginPollingStarted: function () { if (LOGIN.status !== 'ready') LOGIN.status = 'polling'; },
      onLoginConnected: function () {
        LOGIN.connected = true;
        if (LOGIN.status === 'idle') LOGIN.status = 'connected';
        // The watcher can only start once the login channel is up; calling it
        // earlier answers false and leaves the client never polling for a result.
        try {
          var svc = loginService();
          var sp = pick(svc, ['startPolling']);
          if (sp) {
            var pr = sp();
            if (pr && typeof pr.then === 'function') {
              pr.then(function (v) { LOGIN.polled = 'connected:' + ser(v).slice(0, 40); LOGIN.polling = true; },
                      function (e) { LOGIN.polled = 'connected-err:' + String(e).slice(0, 60); });
            } else {
              LOGIN.polled = 'connected:' + ser(pr).slice(0, 40);
              LOGIN.polling = pr === true;
            }
          }
        } catch (e) { LOGIN.polled = 'connected-throw:' + String(e).slice(0, 60); }
      },
      onLoginFailed: function (r) {
        LOGIN.status = 'failed';
        try { LOGIN.err = ser(r); } catch (e) { }
      }
    };
    // Record every callback the client actually invokes. Without it the only
    // evidence is "status never changed", which cannot tell a missing push from
    // our own mishandling.
    LOGIN.events = [];
    Object.keys(L).forEach(function (k) {
      var orig = L[k];
      if (typeof orig !== 'function') return;
      L[k] = function () {
        try {
          LOGIN.events.push(k + '@' + Date.now());
          if (LOGIN.events.length > 40) LOGIN.events.shift();
        } catch (e) {}
        return orig.apply(this, arguments);
      };
    });
    // The client calls listener methods this side never defined. Returning
    // undefined for those throws inside the client and cuts the dispatch chain,
    // which is why a scan produced no callback at all. A proxy answers with a
    // no-op instead, and records what was asked for.
    LOGIN.missing = [];
    var proxied = null;
    try {
      if (typeof Proxy === 'function') {
        proxied = new Proxy(L, {
          get: function (t, k) {
            if (typeof t[k] === 'undefined') {
              try { if (LOGIN.missing.length < 40) LOGIN.missing.push(String(k)); } catch (e) {}
              return function () {};
            }
            return t[k];
          }
        });
      }
    } catch (e) {}
    try {
      svc.addKernelLoginListener(proxied || L);
      LOGIN.listener = L;
    } catch (e) { LOGIN.tries.push('addListener: ' + String(e).slice(0, 100)); }
  }

  function qrFetch(force) {
    var svc = loginService();
    loginInit(svc);
    loginListener(svc);
    var age = Date.now() - LOGIN.at;
    if (!force && LOGIN.png && age < 90000) return { png: LOGIN.png, status: LOGIN.status, age: age };
    // getQRCodePicture answers only "request accepted" (a bare bool). The picture
    // arrives asynchronously on the onQRCodeGetPicture callback, so this call
    // triggers a fetch and reports whatever is cached right now. The caller
    // polls; the cadence is Go's decision, not this file's.
    if (!LOGIN.connected && LOGIN.r.connect !== true && LOGIN.r.connect !== 'true') {
      return { png: LOGIN.png, status: LOGIN.status, age: LOGIN.png ? Date.now() - LOGIN.at : 0 };
    }
    var pic = pick(svc, ['getQRCodePicture']);
    if (pic) {
      try { pic(); } catch (e) { LOGIN.tries.push('getQRCodePicture: ' + String(e).slice(0, 100)); }
    }
    return { png: LOGIN.png, status: LOGIN.status, age: LOGIN.png ? Date.now() - LOGIN.at : 0 };
  }

// Normalise whatever shape the profile store answers with into one record.
  function pickSelf(v) {
    var out = { uin: 0, nickname: '', avatar: '', raw: '' };
    if (!v || typeof v !== 'object') { out.raw = ser(v).slice(0, 200); return out; }
    try { out.raw = ser(v).slice(0, 400); } catch (e) { }
    var cands = [v, v.coreInfo, v.coreInfoAndBaseInfo, v.baseInfo, v.userDetailInfo, v.detailInfo];
    for (var i = 0; i < cands.length; i++) {
      var o = cands[i];
      if (!o || typeof o !== 'object') continue;
      if (!out.uin) {
        var u = o.uin || o.Uin || o.uinStr;
        if (u && !isNaN(Number(u))) out.uin = Number(u);
      }
      if (!out.nickname) {
        var n = o.nick || o.nickName || o.nickname;
        if (typeof n === 'string' && n) out.nickname = n;
      }
      if (!out.avatar) {
        var a = o.avatar || o.faceUrl || o.avatarUrl || o.header || o.avater;
        if (typeof a === 'string' && a) out.avatar = a;
      }
    }
    return out;
  }
  // Returns the logged-in account's uin, nickname and avatar URL. Go persists it
  // as the instance identity, which is what makes a self-sent message render as
  // "我" and gives the avatar something to cache.
  function selfInfoCore(uin) {
    var out = { ok: false, uin: 0, nickname: '', avatar: '', raw: '', err: '' };
    // The store answers asynchronously, so a second call is what actually sees
    // the record; return the cached one as soon as it is complete.
    if (LOGIN.self && (LOGIN.self.uin > 0 || LOGIN.self.nickname)) {
      return { ok: true, uin: LOGIN.self.uin, nickname: LOGIN.self.nickname,
               avatar: LOGIN.self.avatar, raw: LOGIN.self.raw, err: '', cached: true };
    }
    try {
      var sess = globalThis.__bf_sess;
      if (!sess) { out.err = 'no session'; return out; }
      var ps = typeof sess.getProfileService === 'function' ? sess.getProfileService() : null;
      if (!ps) { out.err = 'no profile service'; return out; }
      var want = String(uin || globalThis.__bf_selfUin || '');
      var got = null;
      // Promise-only: the synchronous getCoreInfo/getCoreAndBaseInfo getters
      // abort the client when given the wrong argc (observed SIGSEGV), so only
      // the by-uin detail call, which returns a promise, is used here.
      if (want && typeof ps.getUserDetailInfoByUin === 'function') {
        try { got = ps.getUserDetailInfoByUin(want); } catch (e) { out.err = 'byUin: ' + String(e).slice(0, 90); }
      }
      if (got && typeof got.then === 'function') {
        got.then(function (v) { LOGIN.self = pickSelf(v); }, function (e) { LOGIN.selfErr = String(e).slice(0, 100); });
        out.async = true;
        return out;
      }
      var p = pickSelf(got);
      LOGIN.self = p;
      out.uin = p.uin;
      out.nickname = p.nickname;
      out.avatar = p.avatar;
      out.raw = p.raw;
      out.ok = p.uin > 0 || p.nickname !== '';
    } catch (e) { out.err = String(e).slice(0, 200); }
    return out;
  }

  // ---- AV call window helpers (control plane only) -------------------------
  function bfAvWins() {
    var E = __rq('electron');
    var wins = E.BrowserWindow.getAllWindows(), out = [];
    for (var i = 0; i < wins.length; i++) {
      var w = wins[i], url = '';
      try { url = w.webContents.getURL(); } catch (e) { }
      if (/#\/av/.test(String(url || ''))) out.push(w);
    }
    return out;
  }
  function bfAvWin() {
    var all = bfAvWins();
    for (var i = 0; i < all.length; i++) {
      try { if (all[i].isVisible()) return all[i]; } catch (e) { }
    }
    return null;
  }
  function bfAvWinAny() {
    var all = bfAvWins();
    return all.length ? all[all.length - 1] : null;
  }
  function bfAvChatWin() {
    var E = __rq('electron');
    var wins = E.BrowserWindow.getAllWindows();
    var fallback = null;
    for (var i = 0; i < wins.length; i++) {
      var w = wins[i], url = '';
      try { url = w.webContents.getURL(); } catch (e) { }
      if (/#\/main\/message/.test(String(url || ''))) return w;
      if (!fallback && /#\/chat/.test(String(url || ''))) fallback = w;
    }
    return fallback;
  }
  function bfAvDispatch(win, eventName, body) {
    var E = __rq('electron');
    var out = { channel: '', listeners: 0, called: 0, errs: [] };
    if (!win) { out.errs.push('no window'); return out; }
    var wc = win.webContents;
    var ch = 'RM_IPCFROM_RENDERER' + wc.id;
    out.channel = ch;
    var entry = (E.ipcMain._events || {})[ch];
    if (typeof entry === 'function') { entry = [entry]; }
    else if (Array.isArray(entry)) { }
    else if (entry) { entry = [entry]; }
    else { entry = []; }
    out.listeners = entry.length;
    var ev = {
      sender: wc, senderFrame: wc.mainFrame, frameId: 0,
      processId: wc.getOSProcessId(), reply: function () { },
      returnValue: undefined, ports: []
    };
    var meta = { type: 'request', callbackId: 'bf' + Date.now(), eventName: eventName, peerId: wc.id };
    for (var i = 0; i < entry.length; i++) {
      try { entry[i](ev, meta, body); out.called++; }
      catch (e) { out.errs.push(String(e).slice(0, 160)); }
    }
    return out;
  }
  function bfCallStore() {
    if (!globalThis.__bf_calls) globalThis.__bf_calls = {};
    return globalThis.__bf_calls;
  }

  // ---- AVSDK direct control ------------------------------------------------
  // The AVSDK service is looked up on every call: QQ rebuilds it on relogin and
  // a cached object answers on the dead session.
  function avsdkService() {
    var s = sess();
    if (!s) throw new Error('session not ready');
    if (typeof s.getAVSDKService !== 'function') throw new Error('getAVSDKService missing');
    var svc = s.getAVSDKService();
    if (!svc) throw new Error('AVSDK service not ready');
    return svc;
  }
  // Action ids transcribed from the AVSDK command table (start/quit/close).
  var BF_ACTION_START = 4;
  var BF_ACTION_QUIT = 8;
  var BF_ACTION_CLOSE = 10;
  function bfCallBuf(obj) {
    try {
      var B = __rq('buffer').Buffer;
      return B.from(JSON.stringify(obj), 'utf8');
    } catch (e) {
      return null;
    }
  }
  function bfCallView(rec) {
    if (!rec) return { found: false };
    var native = rec.native || {};
    return {
      found: true,
      call_id: rec.call_id,
      user_id: rec.user_id,
      uid: rec.uid || '',
      direction: 'outgoing',
      state: rec.state,
      verified: !!rec.verified,
      raw_code: rec.raw_code | 0,
      message: String(rec.message || '').slice(0, 400),
      native: native
    };
  }
  // bfCallSend performs both native entry points and remembers what each said.
  function bfCallSend(rec, actionID, payload, cmdType) {
    var svc = avsdkService();
    var buf = bfCallBuf(payload);
    var out = { action: null, cmd: null };
    try {
      if (typeof svc.setActionFromAVSDK === 'function') {
        out.action = String(svc.setActionFromAVSDK(actionID | 0, buf));
      } else {
        out.action = 'missing';
      }
    } catch (e) {
      out.action = 'err:' + String(e).slice(0, 160);
    }
    try {
      if (typeof svc.startGroupVideoCmdRequestFromAVSDK === 'function') {
        out.cmd = String(svc.startGroupVideoCmdRequestFromAVSDK({ cmd_type: cmdType | 0, pb_buf: buf }, function (code, msg) {
          try {
            rec.raw_code = Number(code) | 0;
            rec.message = String(msg || '').slice(0, 300);
            rec.state = 'failed';
            globalThis.__bf_push('avsdk:callRsp', [bfCallView(rec)]);
          } catch (e) { }
        }));
      } else {
        out.cmd = 'missing';
      }
    } catch (e) {
      out.cmd = 'err:' + String(e).slice(0, 160);
    }
    rec.native = out;
    return out;
  }

  // Reads the login cookies the qun.qq.com honor endpoint requires. Build the
  // string the same way the qzone path does: a ptlogin2 jump turns the client
  // key into an skey, then the tip-off pskey completes the set.
  function honorCookies(uin) {
    uin = String(uin || globalThis.__bf_selfUin || (LOGIN.self && LOGIN.self.uin) || '');
    if (!uin) { return Promise.resolve(''); }
    return API.qzoneClientKey().then(function (clientKey) {
      if (!clientKey) return '';
      var path = '/jump?ptlang=1033&clientuin=' + encodeURIComponent(uin) + '&clientkey=' + encodeURIComponent(clientKey) + '&u1=' + encodeURIComponent('https://qun.qq.com/' + uin + '/infocenter') + '&keyindex=19';
      return new Promise(function (resolve) {
        var req = https.get({ hostname: 'ssl.ptlogin2.qq.com', path: path, headers: { 'User-Agent': 'Mozilla/5.0' } }, function (res) {
          var skey = '', jumpUin = '';
          var cookies = res.headers && res.headers['set-cookie'] || [];
          for (var i = 0; i < cookies.length; i++) {
            var mu = /^uin=([^;]+)/.exec(String(cookies[i]));
            if (mu) jumpUin = mu[1];
            var m = /^skey=([^;]+)/.exec(String(cookies[i]));
            if (m) skey = m[1];
          }
          res.resume();
          resolve({ jumpUin: jumpUin, skey: skey });
        });
        req.on('error', function () { resolve({}); });
      }).then(function (got) {
        return qunPSkey().then(function (pskey) {
          var u = got.jumpUin || ('o0' + uin);
          var parts = ['uin=' + u, 'p_uin=' + u];
          if (got.skey) parts.push('skey=' + got.skey);
          if (pskey) parts.push('p_skey=' + pskey);
          var sk = got.skey || '';
          var hash = 5381;
          for (var i = 0; i < sk.length; i++) hash = hash + ((hash << 5) + sk.charCodeAt(i));
          return { cookie: parts.join('; '), bkn: (hash & 0x7fffffff).toString() };
        });
      });
    });
  }

  var API = {
    // Qzone credentials stay inside QQ; Go receives only the requested value.
    qzoneClientKey: function () {
      var s = sess();
      if (!s) throw new Error('session not ready');
      var candidates = [
        ['getKernelLoginService', s.getKernelLoginService], ['getLoginService', s.getLoginService],
        ['getCoreService', s.getCoreService], ['getUserService', s.getUserService],
        ['getUixService', s.getUixService], ['getUixServiceV2', s.getUixServiceV2],
        ['getKernelTicketService', s.getKernelTicketService], ['getTicketService', s.getTicketService],
        ['getKernelUserService', s.getKernelUserService], ['getWiFiPhotoClientService', s.getWiFiPhotoClientService]
      ];
      var observed = [];
      try { observed = Object.getOwnPropertyNames(Object.getPrototypeOf(s) || s).filter(function (x) { return /key|client|login/i.test(x); }).slice(0, 40); } catch (e) {}
      for (var i = 0; i < candidates.length; i++) {
        if (typeof candidates[i][1] !== 'function') continue;
        try {
          var svc = candidates[i][1].call(s);
          if (!svc) { observed.push(candidates[i][0] + ':service:null'); continue; }
          var methods = Object.getOwnPropertyNames(Object.getPrototypeOf(svc) || svc).filter(function (x) { return /key|client|login/i.test(x); }).slice(0, 40);
          var fields = Object.getOwnPropertyNames(svc).filter(function (x) { return /key|client|login/i.test(x); }).slice(0, 40);
          observed.push(methods.join(','), fields.join(','));
          var names = ['forceFetchClientKey', 'fetchClientKey', 'getClientKey', 'getClientkey', 'clientKey'];
          for (var j = 0; j < names.length; j++) {
            var fn = svc[names[j]];
            if (typeof fn !== 'function') continue;
            var v;
            if (names[j] === 'forceFetchClientKey') {
              return Promise.resolve(fn.call(svc, '')).then(function (x) {
                if (!x || Number(x.result) !== 0) throw new Error('ticket service result=' + String(x && x.result) + ' ' + String(x && x.errMsg || ''));
                return String(x.clientKey || '');
              });
            }
            v = fn.call(svc);
            var extract = function (x) {
              if (!x) return '';
              if (typeof x === 'string') return x;
              if (typeof x === 'object') {
                var ks = Object.keys(x);
                observed.push(candidates[i][0] + ':result-fields=' + ks.slice(0, 20).join(','));
                return String(x.clientKey || x.clientkey || x.key || x.data || '');
              }
              return String(x);
            };
            if (v && typeof v.then === 'function') return v.then(extract);
            if (v) return extract(v);
          }
          var props = ['clientKey', 'clientkey', 'key'];
          for (var p = 0; p < props.length; p++) if (svc[props[p]]) return String(svc[props[p]]);
        } catch (e) { observed.push(candidates[i][0] + ':error=' + String(e).slice(0, 120)); }
      }
      throw new Error('client key unavailable; capabilities=' + observed.join(';').slice(0, 500));
    },
    setQQAvatar: function (path) {
      var s = sess();
      if (!s || typeof s.getProfileService !== 'function') throw new Error('profile service unavailable');
      var p = s.getProfileService();
      if (!p || typeof p.setHeader !== 'function') throw new Error('profile setHeader unavailable');
      return Promise.resolve(p.setHeader(String(path || ''))).then(function (v) {
        if (v && v.result !== undefined && Number(v.result) !== 0) throw new Error(String(v.errMsg || ('result=' + v.result)));
        return { result: 0, response: v || null };
      });
    },
    qzoneCookies: function () {
      var rq = __rq;
      var electron = null;
      try { electron = rq('electron'); } catch (e) {}
      var base = electron && electron.session;
      if (!base || !base.defaultSession) throw new Error('electron cookie store unavailable');
      var urls = ['https://qzone.qq.com', 'https://user.qzone.qq.com', 'https://h5.qzone.qq.com', 'https://ssl.ptlogin2.qq.com'];
      var stores = [base.defaultSession];
      // QQ NT commonly keeps login cookies in a persistent partition instead
      // of Electron defaultSession. Check known partition names and merge only
      // the small credential allowlist needed by Qzone.
      if (typeof base.fromPartition === 'function') {
        ['persist:qq', 'persist:QQ', 'persist:default', 'persist:main', 'persist:login', 'persist:render'].forEach(function (name) {
          try { var store = base.fromPartition(name); if (store && stores.indexOf(store) < 0) stores.push(store); } catch (e) {}
        });
      }
      var jobs = [];
      stores.forEach(function (ses) { if (ses.cookies && typeof ses.cookies.get === 'function') urls.forEach(function (url) { jobs.push(ses.cookies.get({ url: url })); }); });
      return Promise.all(jobs).then(function (lists) {
        var out = {};
        lists.forEach(function (list) { (list || []).forEach(function (c) {
          if (/^(p_uin|uin|skey|p_skey|pt4_token|pt_local_token)$/.test(c.name) && c.value) out[c.name] = String(c.value);
        }); });
        return out;
      });
    },
    qzoneSKey: function (clientKey, uin) {
      var target = String(uin || globalThis.__bf_selfUin || '');
      var key = String(clientKey || '');
      if (!target || !key) throw new Error('qzone jump requires uin and client key');
      var path = '/jump?ptlang=1033&clientuin=' + encodeURIComponent(target) + '&clientkey=' + encodeURIComponent(key) + '&u1=' + encodeURIComponent('https://qzone.qq.com/' + target + '/infocenter') + '&keyindex=19';
      return new Promise(function (resolve, reject) {
        var req = https.get({ hostname: 'ssl.ptlogin2.qq.com', path: path, headers: { 'User-Agent': 'Mozilla/5.0', 'Referer': 'https://qzone.qq.com/' + target + '/infocenter' } }, function (res) {
          var list = res.headers && res.headers['set-cookie'] || [];
          for (var i = 0; i < list.length; i++) {
            var m = /^skey=([^;]+)/.exec(String(list[i]));
            if (m) { res.resume(); resolve(m[1]); return; }
          }
          res.resume(); reject(new Error('qzone jump response has no skey status=' + res.statusCode + ' headers=' + Object.keys(res.headers || {}).join(',') + ' cookies=' + list.length + ' hasSetCookie=' + String(!!(res.headers && res.headers['set-cookie']))));
        });
        req.on('error', reject);
      });
    },
    qzonePSkey: function () {
      var s = sess();
      if (!s || typeof s.getTipOffService !== 'function') throw new Error('tip-off service unavailable');
      var svc = s.getTipOffService();
      if (!svc || typeof svc.getPskey !== 'function') throw new Error('pskey unavailable');
      var r = svc.getPskey(['qzone.qq.com'], true);
      var pick = function (v) {
        var m = v && (v.domainPskeyMap || v.pskeyMap || v);
        if (!m) return '';
        var x = (typeof m.get === 'function') ? m.get('qzone.qq.com') : m['qzone.qq.com'];
        return String(x || '');
      };
      return r && typeof r.then === 'function' ? r.then(pick) : pick(r);
    },
    // --- messages -----------------------------------------------------------
    sendMsg: function (chatType, peerUid, elements) {
      // "0" is required on cold-started clients: an empty msgId answers result=5
      // (verified both ways), while "0" lets QQ assign the id normally.
      var nativeElements = (elements || []).map(function (element) {
        if (!element.videoElement || !element.videoElement.thumbPath || element.videoElement.thumbPath instanceof Map) return element;
        var video = Object.assign({}, element.videoElement), paths = new Map();
        Object.keys(video.thumbPath).forEach(function (key) { paths.set(key, video.thumbPath[key]); });
        video.thumbPath = paths;
        return Object.assign({}, element, { videoElement: video });
      });
      return msgs().sendMsg('0', peer(chatType, peerUid), nativeElements, new Map());
    },
    mediaPath: function (md5Hex, fileName, elementType, elementSubType) {
      return msgs().getRichMediaFilePathForGuild({
        md5HexStr: md5Hex, fileName: fileName, elementType: elementType,
        elementSubType: elementSubType || 0, thumbSize: 0,
        needCreate: true, downloadType: 1, file_uuid: ''
      });
    },
    recallMsg: function (chatType, peerUid, msgIds) {
      return msgs().recallMsg(peer(chatType, peerUid), msgIds);
    },
    fetchMultiMsgRaw: function (chatType, peerUid, rootMsgId, parentMsgId) {
      var m=msgs(); if(!m||typeof m.getMultiMsg!=='function')throw new Error('getMultiMsg unavailable');
      return m.getMultiMsg(peer(Number(chatType),peerUid),String(rootMsgId),String(parentMsgId||rootMsgId));
    },
    multiForwardMsgWithComment: function (args) {
      var m=msgs();
      if(!m||typeof m.multiForwardMsgWithComment!=='function')throw new Error('multiForwardMsgWithComment unavailable');
      var callArgs = (args || []).slice();
      if (callArgs.length !== 5) throw new Error('multiForwardMsgWithComment requires five native arguments');
      if (!callArgs[4] || typeof callArgs[4] !== 'object') callArgs[4] = {};
      if (!(callArgs[4] instanceof Map)) { var extra = new Map(); Object.keys(callArgs[4]).forEach(function(k){ extra.set(k, callArgs[4][k]); }); callArgs[4] = extra; }
      return m.multiForwardMsgWithComment.apply(m, callArgs);
    },
    multiForwardMsg: function (chatType, peerUid, sourceChatType, sourcePeerUid, msgIds) {
      var m = msgs();
      var dst = peer(chatType, peerUid), src = peer(sourceChatType, sourcePeerUid);
      if (typeof m.multiForwardMsg !== 'function') throw new Error('multiForwardMsg unavailable');
      return m.multiForwardMsg(dst, src, msgIds || []);
    },
    sendPoke: function (chatType, peerUin, targetUin) {
      var isGroup = Number(chatType) === 2;
      var peer = Number(peerUin);
      var target = Number(targetUin || peerUin);
      var body = pbUint(1, target);
      body = isGroup ? body.concat(pbUint(2, peer)) : body.concat(pbUint(5, peer));
      body = body.concat(pbUint(6, 0));
      var m = msgs();
      if (!m || typeof m.sendSsoCmdReqByContend !== 'function') {
        throw new Error('sendSsoCmdReqByContend missing');
      }
      // The API wraps the OIDB envelope itself: the payload is the inner body.
      return Promise.resolve(m.sendSsoCmdReqByContend('OidbSvcTrpcTcp.0xED3_1', Buffer.from(body))).then(function (r) {
        var res = (r && typeof r.result === 'number') ? r.result : null;
        var msg = (r && r.errMsg) ? String(r.errMsg) : '';
        return { ok: res === 0, code: res === null ? -1 : res, msg: msg, ret: ser(r).slice(0, 160) };
      });
    },

    // pttText transcribes one voice message over the pttTrans SSO. args is a
    // resolved record: { isGroup, msgId, senderUin, peerUin, md5Hex, duration,
    // size, format, uuid, fileId }. The reply is { result, errMsg, text }.
    pttText: function (args) {
      var a = args || {};
      var m = msgs();
      if (!m || typeof m.sendSsoCmdReqByContend !== 'function') {
        throw new Error('sendSsoCmdReqByContend missing');
      }
      var isGroup = !!a.isGroup;
      var item = [];
      if (isGroup) {
        item = item.concat(pbUint64(1, a.msgId));
        item = item.concat(pbUint64(2, a.senderUin));
        item = item.concat(pbUint64(3, a.peerUin));
        if (a.fileId) item = item.concat(pbUint(4, a.fileId));
        if (a.md5Hex) item = item.concat(pbStr(5, a.md5Hex));
        if (a.duration) item = item.concat(pbUint(6, a.duration));
        if (a.size) item = item.concat(pbUint(7, a.size));
        if (a.format) item = item.concat(pbUint(8, a.format));
        if (a.uuid) item = item.concat(pbStr(9, a.uuid));
      } else {
        item = item.concat(pbUint64(1, a.msgId));
        item = item.concat(pbUint64(2, a.senderUin));
        item = item.concat(pbUint64(3, a.peerUin));
        if (a.uuid) item = item.concat(pbStr(4, a.uuid));
        if (a.duration) item = item.concat(pbUint(5, a.duration));
        if (a.size) item = item.concat(pbUint(6, a.size));
        if (a.format) item = item.concat(pbUint(7, a.format));
        if (a.md5Hex) item = item.concat(pbStr(9, a.md5Hex));
      }
      var body = pbUint(1, isGroup ? 1 : 2);
      body = body.concat(pbBytes(isGroup ? 2 : 3, item));
      var cmd = isGroup ? 'pttTrans.TransGroupPttReq' : 'pttTrans.TransC2CPttReq';
      return Promise.resolve(m.sendSsoCmdReqByContend(cmd, Buffer.from(body))).then(function (r) {
        var result = (r && typeof r.result === 'number') ? r.result : -1;
        var errMsg = (r && r.errMsg) ? String(r.errMsg) : '';
        var buf = (r && (r.respBuf || r.resp || r.data || r.pbContent || r.responseData)) || null;
        var text = '';
        if (buf) {
          try {
            var u8 = buf;
            if (typeof Buffer !== 'undefined' && !Buffer.isBuffer(buf)) u8 = Buffer.from(buf);
            text = decodePttResp(u8, isGroup).text;
          } catch (e) { text = ''; }
        }
        return { result: result, errMsg: errMsg, text: text };
      });
    },

    sendNudge: function (chatType, peerUid, targetUid) {
      return msgs().sendNudge(peer(chatType, peerUid), targetUid, 1);
    },
    messageById: function (chatType, peerUid, msgId) {
      var m = msgs();
      if (!m || typeof m.getMsgsIncludeSelf !== 'function') throw new Error('getMsgsIncludeSelf unavailable');
      return m.getMsgsIncludeSelf(peer(chatType, peerUid), String(msgId), 1, false);
    },
    recentMsgs: function (chatType, peerUid, count) {
      var m = msgs();
      var p = peer(chatType, peerUid);
      var n = count || 5;
      // getLatestDbMsgs reads the newest records straight from the local message
      // database. getAioFirstViewLatestMsgs only replays the snapshot cached when
      // the chat window was first opened, which goes stale as messages arrive and
      // makes history answer with a few old rows. getMsgsIncludeSelf's second
      // argument is a message id, not a seq, so it is only the last resort.
      if (m && typeof m.getLatestDbMsgs === 'function') {
        return m.getLatestDbMsgs(p, n);
      }
      if (m && typeof m.getAioFirstViewLatestMsgs === 'function') {
        return m.getAioFirstViewLatestMsgs(p, n);
      }
      return m.getMsgsIncludeSelf(p, '', n, false);
    },
    // downloadMedia triggers QQ's own original-media download for one element.
    // targetPath lets us receive it in our own cache instead of waiting for the
    // client to write its copy; an empty path keeps the client's location.
    downloadMedia: function (msgId, chatType, peerUid, elementId, targetPath) {
      var m = msgs();
      if (!m || typeof m.downloadRichMedia !== 'function') {
        return { result: -1, errMsg: 'downloadRichMedia unavailable' };
      }
      return m.downloadRichMedia({
        fileModelId: '0', downSourceType: 0, downloadSourceType: 0,
        triggerType: 1, msgId: String(msgId), chatType: chatType,
        peerUid: String(peerUid), elementId: String(elementId || ''),
        thumbSize: 0, downloadType: 1, filePath: targetPath || ''
      });
    },

    // --- identity -----------------------------------------------------------
    // Four separate calls, not one with fallbacks: the order is Go's decision.
    uidFromConverter: function (uin) {
      var c = sess().getUixConvertService();
      var r = c.getUid([String(uin)]);
      if (r && typeof r.then === 'function') return r.then(function (v) { return mapGet(v && v.uidInfo, String(uin)); });
      return mapGet(r && r.uidInfo, String(uin));
    },
    uidFromFriends: function (uin) {
      var p = sess().getProfileService();
      var f = p.getUidByUin('FriendsServiceImpl', [String(uin)]);
      if (f && typeof f.then === 'function') return f.then(function (v) { return mapGet(v, String(uin)); });
      return mapGet(f, String(uin));
    },
    uidFromGroups: function (uin) {
      var g = sess().getGroupService();
      var t = g.getUidByUins([String(uin)]);
      if (t && typeof t.then === 'function') return t.then(function (v) { return mapGet(v && v.uids, String(uin)); });
      return mapGet(t && t.uids, String(uin));
    },
    uidFromDetail: function (uin) {
      var d = sess().getProfileService().getUserDetailInfoByUin(String(uin));
      if (d && typeof d.then === 'function') return d.then(function (v) { return (v && v.detail && v.detail.uid) || null; });
      return (d && d.detail && d.detail.uid) || null;
    },
    uinFromUid: function (uid) {
      var c = sess().getUixConvertService();
      var r = c.getUin([String(uid)]);
      if (r && typeof r.then === 'function') return r.then(function (v) { return mapGet((v && (v.uinInfo || v.uidInfo)), String(uid)); });
      return mapGet(r && (r.uinInfo || r.uidInfo), String(uid));
    },
    status: function () {
      // Windows has no timer that re-invokes __bf_grab, so the message service
      // captured before login stays null forever and no listener is ever added.
      // This probe runs every few seconds from the runtime; retry here.
      if (!globalThis.__bf_msgs) { try { globalThis.__bf_grab(); } catch (e) {} }
      return {
        bridgeVer: BRIDGE_VER,
        hasSession: !!globalThis.__bf_sess,
        hasMsgs: !!(globalThis.__bf_msgs),
        msgsErr: globalThis.__bf_msgsErr || '',
        addRet: globalThis.__bf_addRet || 0,
        addErr: globalThis.__bf_err || '',
        grabErr: globalThis.__bf_grabErr || '',
        grabTries: globalThis.__bf_tries || []
      };
    },

    // --- contacts -----------------------------------------------------------
    // Raw service replies; shaping them into OneBot fields is Go's job. Maps are
    // unwrapped here because JSON.stringify would render them as {}.
    buddyList: function (pull, reqType) {
      // A pull refresh waits on a server callback and can hang for minutes; the
      // cached list answers immediately and is what a read-only query needs.
      // reqType 0 is the flat list, 1 the letter-grouped one; the flat list
      // truncates at 200 entries on this build, so both are available.
      var r = sess().getBuddyService().getBuddyListV2('0', pull === true, reqType || 0);
      if (r && typeof r.then === 'function') {
        return r.then(function (v) {
          if (!v || !v.data) return { result: -1, buddyUids: [], categories: [] };
          var out = [];
          var cats = [];
          for (var i = 0; i < v.data.length; i++) {
            var c = v.data[i];
            var uids = c.buddyUids || [];
            cats.push({ id: c.categoryId, name: c.categroyName, count: c.categroyMbCount || uids.length });
            for (var j = 0; j < uids.length; j++) out.push(uids[j]);
          }
          return { result: v.result, errMsg: v.errMsg, buddyUids: out, categories: cats };
        });
      }
      return r;
    },
    // Nickname and remark live in the profile store, not the buddy service.
    coreInfo: function (uids) {
      var p = sess().getProfileService();
      var r = p.getCoreAndBaseInfo('nodeStore', uids);
      if (r && typeof r.then === 'function') {
        return r.then(function (v) { return mapToArray(v); });
      }
      return mapToArray(r);
    },
    // One stranger's nick, sex and age. The detail call answers a promise on
    // every build; sex/age are coerced to numbers so Go decodes them cleanly.
    strangerProfile: function (uin) {
      var p = sess().getProfileService();
      var r = p.getUserDetailInfoByUin(String(uin));
      var norm = function (v) {
        var d = (v && v.detail) || v || {};
        var si = (d && d.simpleInfo) || {};
        var core = si.coreInfo || {};
        var base = si.baseInfo || {};
        var info = (v && v.info) || {};
        return {
          nick: core.nick || core.nickName || d.nick || d.nickName || info.nick || '',
          sex: Number(base.sex) || Number(d.sex) || Number(info.sex) || 0,
          age: Number(base.age) || Number(d.age) || Number(info.age) || 0
        };
      };
      if (r && typeof r.then === 'function') return r.then(norm);
      return norm(r);
    },
    // The group list arrives through a listener callback, not the return value,
    // so one temporary listener collects it and is removed right after.
    groupList: function (force) {
      return new Promise(function (resolve) {
        var svc = sess().getGroupService();
        var done = false;
        var listener = {
          onGroupListUpdate: function (updateType, list) {
            if (done) return;
            done = true;
            try { svc.removeKernelGroupListener(lid); } catch (e) { }
            resolve({ groups: normalizeGroups(list) });
          }
        };
        var lid = 0;
        try {
          lid = svc.addKernelGroupListener(listener);
          svc.getGroupList(force === true);
        } catch (e) {
          resolve({ groups: [], err: String(e).slice(0, 160) });
          return;
        }
        setTimeout(function () {
          if (done) return;
          done = true;
          try { svc.removeKernelGroupListener(lid); } catch (e) { }
          resolve({ groups: [], err: 'timeout' });
        }, 4000);
      });
    },
    groupMembers: function (groupCode, force) {
      var r = sess().getGroupService().getAllMemberList(String(groupCode), force === true);
      if (r && typeof r.then === 'function') {
        return r.then(function (v) {
          var res = v && v.result;
          if (!res || !res.infos) return v;
          var out = [];
          if (typeof res.infos.forEach === 'function') {
            res.infos.forEach(function (m) { out.push(m); });
          }
          return { errCode: v.errCode, errMsg: v.errMsg, members: out };
        });
      }
      return r;
    },
    groupMemberInfo: function (groupCode, uids, force) {
      return sess().getGroupService().getMemberInfo(String(groupCode), uids, force === true);
    },
    // Group detail arrives on a listener callback, not the call's return value,
    // so a temporary listener collects it the way groupList does. Source 2 is
    // the data-card source the client itself uses for a group profile.
    groupDetailInfo: function (groupCode) {
      return new Promise(function (resolve) {
        var svc = sess().getGroupService();
        var done = false;
        var listener = {
          onGroupDetailInfoChange: function (info) {
            if (done) return;
            done = true;
            try { svc.removeKernelGroupListener(lid); } catch (e) { }
            resolve({ detail: info });
          }
        };
        var lid = 0;
        try {
          lid = svc.addKernelGroupListener(listener);
          svc.getGroupDetailInfo(String(groupCode), 2);
        } catch (e) {
          resolve({ detail: null, err: String(e).slice(0, 160) });
          return;
        }
        setTimeout(function () {
          if (done) return;
          done = true;
          try { svc.removeKernelGroupListener(lid); } catch (e) { }
          resolve({ detail: null, err: 'timeout' });
        }, 4000);
      });
    },
    // getGroupRemainAtTimes answers the @all budget directly; the native field
    // names are capitalised, so they are normalised here for Go to decode.
    groupRemainAtTimes: function (groupCode) {
      var g = groupService();
      if (typeof g.getGroupRemainAtTimes !== 'function') throw new Error('getGroupRemainAtTimes unavailable');
      var r = g.getGroupRemainAtTimes(String(groupCode));
      var norm = function (v) {
        var ai = (v && v.atInfo) || {};
        return {
          errCode: Number(v && v.errCode) || 0,
          canAtAll: !!ai.canAtAll,
          remainForUin: Number(ai.RemainAtAllCountForUin) || 0,
          remainForGroup: Number(ai.RemainAtAllCountForGroup) || 0
        };
      };
      return r && typeof r.then === 'function' ? r.then(norm) : norm(r);
    },
    // --- group notice --------------------------------------------------------
    // The bulletin list answers on a group listener callback, not the call's
    // return value, so a temporary listener collects it the way groupList does.
    groupBulletinList: function (groupCode) {
      return qunPSkey().then(function (psKey) {
        return new Promise(function (resolve) {
          var g = groupService();
          if (typeof g.getGroupBulletinList !== 'function') {
            resolve({ feeds: [], err: 'getGroupBulletinList unavailable' });
            return;
          }
          var done = false;
          var lid = 0;
          var listener = {
            onGetGroupBulletinListResult: function (groupCode, err, result) {
              if (done) return;
              done = true;
              try { g.removeKernelGroupListener(lid); } catch (e) { }
              var feeds = [];
              if (result && result.feeds) { feeds = result.feeds; }
              resolve({ feeds: feeds });
            }
          };
          try {
            lid = g.addKernelGroupListener(listener);
            g.getGroupBulletinList(String(groupCode), psKey, '', {
              startIndex: -1, num: 20, needInstructionsForJoinGroup: 1, needPublisherInfo: 1
            });
          } catch (e) {
            resolve({ feeds: [], err: String(e).slice(0, 160) });
            return;
          }
          setTimeout(function () {
            if (done) return;
            done = true;
            try { g.removeKernelGroupListener(lid); } catch (e) { }
            resolve({ feeds: [], err: 'timeout' });
          }, 4000);
        });
      });
    },
    // Sends one notice. An image uploads first so the publish can carry its
    // picInfo; the text is URL-encoded like the native client does.
    publishGroupBulletin: function (groupCode, text, imagePath) {
      return qunPSkey().then(function (psKey) {
        var g = groupService();
        var upload = function () {
          if (!imagePath) return Promise.resolve(null);
          if (typeof g.uploadGroupBulletinPic !== 'function') {
            return Promise.reject(new Error('uploadGroupBulletinPic unavailable'));
          }
          return Promise.resolve(g.uploadGroupBulletinPic(String(groupCode), psKey, String(imagePath))).then(function (v) {
            if (v && v.errCode !== 0) throw new Error('upload failed: ' + (v.errMsg || ('code=' + v.errCode)));
            return (v && v.picInfo) || null;
          });
        };
        return upload().then(function (picInfo) {
          if (typeof g.publishGroupBulletin !== 'function') {
            throw new Error('publishGroupBulletin unavailable');
          }
          var data = {
            text: encodeURI(String(text || '')),
            picInfo: picInfo,
            oldFeedsId: '',
            pinned: 0,
            confirmRequired: 0
          };
          return Promise.resolve(g.publishGroupBulletin(String(groupCode), psKey, data)).then(function (v) {
            return { result: Number((v && v.result) || 0), errMsg: String((v && v.errMsg) || '') };
          });
        });
      });
    },
    buddyNick: function (uid) {
      return sess().getBuddyService().getBuddyNick(uid);
    },
    buddyRemark: function (uid) {
      return sess().getBuddyService().getBuddyRemark(uid);
    },
    // Friend request answer takes the requester uid and the request time.
    friendApply: function (friendUid, reqTime, accept) {
      return sess().getBuddyService().approvalFriendRequest({
        friendUid: String(friendUid), reqTime: String(reqTime), accept: !!accept
      });
    },
    friendDelete: function (friendUid) {
      return sess().getBuddyService().delBuddy({
        friendUid: String(friendUid), tempBlock: false, tempBothDel: false
      });
    },
    friendRemark: function (uid, remark) {
      return sess().getBuddyService().setBuddyRemark({
        uid: String(uid), remark: String(remark)
      });
    },
    friendsWithCategory: function (pull) {
      var r = sess().getBuddyService().getBuddyListV2('0', pull === true, 0);
      if (r && typeof r.then === 'function') {
        return r.then(function (v) {
          if (!v || !v.data) return { result: -1, categories: [] };
          var cats = [];
          for (var i = 0; i < v.data.length; i++) {
            var c = v.data[i];
            cats.push({ id: c.categoryId, name: c.categroyName, uids: c.buddyUids || [] });
          }
          return { result: v.result, errMsg: v.errMsg, categories: cats };
        });
      }
      return r;
    },

    // --- profile like -------------------------------------------------------
    buddyLike: function (uid, count) {
      return sess().getProfileLikeService().setBuddyProfileLike({
        friendUid: String(uid), sourceId: 71,
        doLikeCount: count || 1, doLikeTollCount: 0
      });
    },

    // --- group admin --------------------------------------------------------
    // Argument shapes and order are fixed by the native assertion table: the
    // admin layer resolves uins to uids and decides retries.
    kickMember: function (groupCode, uids, refuseForever, kickReason) {
      var list = [];
      if (uids && typeof uids.length === 'number') {
        for (var i = 0; i < uids.length; i++) list.push(String(uids[i]));
      }
      return groupService().kickMember(String(groupCode), list, !!refuseForever,
        String(kickReason === undefined || kickReason === null ? '' : kickReason));
    },
    // timeStamp is a mute deadline in seconds; 0 lifts the mute.
    setMemberShutUp: function (groupCode, items) {
      var list = [];
      if (items && typeof items.length === 'number') {
        for (var i = 0; i < items.length; i++) {
          var it = items[i] || {};
          list.push({ uid: String(it.uid), timeStamp: Number(it.timeStamp) || 0 });
        }
      }
      return groupService().setMemberShutUp(String(groupCode), list);
    },
    setGroupShutUp: function (groupCode, shutUp) {
      return groupService().setGroupShutUp(String(groupCode), !!shutUp);
    },
    // The third flag tells QQ whether the caller is a plain member; an admin
    // path always passes false.
    modifyGroupName: function (groupCode, groupName, isNormalMember) {
      return groupService().modifyGroupName(String(groupCode), String(groupName), !!isNormalMember);
    },
    // role: 2 member, 3 admin, 4 owner.
    modifyMemberCardName: function (groupCode, uid, cardName) {
      return groupService().modifyMemberCardName(String(groupCode), String(uid), String(cardName));
    },
    modifyMemberRole: function (groupCode, uid, role) {
      return groupService().modifyMemberRole(String(groupCode), String(uid), Number(role));
    },
    quitGroup: function (groupCode) {
      return groupService().quitGroup(String(groupCode));
    },
    destroyGroup: function (groupCode) {
      return groupService().destroyGroup(String(groupCode));
    },
    // A system notice (join request) is answered by operateType: 1 agree,
    // 2 refuse, 3 ignore. QQ rejects an empty postscript, so it defaults to one
    // space.
    operateSysNotify: function (doubt, body) {
      var b = body || {};
      var tm = b.targetMsg || {};
      var ps = (tm.postscript === undefined || tm.postscript === null) ? '' : String(tm.postscript);
      if (ps === '') ps = ' ';
      return groupService().operateSysNotify(!!doubt, {
        operateType: Number(b.operateType),
        targetMsg: {
          seq: tm.seq, type: (tm.type === '' || tm.type === null ? 0 : Number(tm.type)),
          groupCode: String(tm.groupCode), postscript: ps
        }
      });
    },
    handleGroupRequest: function (seq, approve, reason) {
      // Resolve the notify from the kernel list: QQ rejects a hand-built
      // targetMsg, so its own type/groupCode must be reused verbatim.
      return new Promise(function (resolve, reject) {
        var d = null;
        try { d = groupService().getSingleScreenNotifies(false, '0', 100); } catch (e) { reject(e); return; }
        Promise.resolve(d).then(function (v) {
          var arr = notifyList(v) || [];
          var found = null;
          for (var i = 0; i < arr.length; i++) {
            if (String(arr[i].seq) === String(seq)) { found = arr[i]; break; }
          }
          if (!found) { reject(new Error('no pending request for seq ' + seq)); return; }
          var ps = String(reason || '');
          if (ps === '') ps = ' ';
          resolve(groupService().operateSysNotify(false, {
            operateType: approve ? 1 : 2,
            targetMsg: {
              seq: found.seq, type: found.type,
              groupCode: String((found.group && found.group.groupCode) || found.groupCode || ''),
              postscript: ps
            }
          }));
        }, reject);
      });
    },
    getSingleScreenNotifies: function (doubt, startSeq, count) {
      return groupService().getSingleScreenNotifies(!!doubt, startSeq, count);
    },
    // Doubt-friend requests arrive through a buddy listener, not the return
    // value, so a temporary listener collects them the way groupList does.
    getDoubtBuddyReq: function (count) {
      return new Promise(function (resolve) {
        var svc = buddyService();
        var reqId = String(Date.now()) + '-' + Math.floor(Math.random() * 1e6);
        var done = false;
        var listener = {
          onDoubtBuddyReqChange: function (data) {
            if (done) return;
            if (data && String(data.reqId) !== reqId) return;
            done = true;
            try { svc.removeKernelBuddyListener(lid); } catch (e) { }
            resolve({ doubtList: (data && data.doubtList) || [] });
          }
        };
        var lid = 0;
        try {
          lid = svc.addKernelBuddyListener(listener);
          svc.getDoubtBuddyReq(reqId, Number(count) || 20, '');
        } catch (e) {
          resolve({ doubtList: [], err: String(e).slice(0, 160) });
          return;
        }
        setTimeout(function () {
          if (done) return;
          done = true;
          try { svc.removeKernelBuddyListener(lid); } catch (e) { }
          resolve({ doubtList: [], err: 'timeout' });
        }, 4000);
      });
    },
    // Approve a doubt-friend request. The native API has no reject path, so the
    // Go side decides how a false approve is handled.
    approvalDoubtBuddyReq: function (uid, str1, str2) {
      return buddyService().approvalDoubtBuddyReq(String(uid), String(str1 || ''), String(str2 || ''));
    },
    // One group honor leaderboard from qun.qq.com. type is the numeric category
    // (1 talkative, 2 performer, 3 legend, 6 emotion); strong_newbie is empty.
    groupHonorList: function (groupCode, type, uin) {
      var numeric = Number(type) || 0;
      var path = '', listKey = '';
      if (numeric === 1) { path = '/cgi-bin/qunapp/honor_talkative?gc=' + encodeURIComponent(String(groupCode)) + '&num=3000'; listKey = 'talkative_list'; }
      else if (numeric === 2 || numeric === 3) { path = '/cgi-bin/qunapp/honor_continuous?gc=' + encodeURIComponent(String(groupCode)) + '&num=3000&continuous_type=' + numeric; listKey = 'continuous_list'; }
      else if (numeric === 6) { path = '/cgi-bin/qunapp/honor_emotion?gc=' + encodeURIComponent(String(groupCode)) + '&num=3000'; listKey = 'emotion_list'; }
      else return { list: [] };
      return honorCookies(uin).then(function (got) {
        if (!got || !got.cookie) return { list: [] };
        return new Promise(function (resolve) {
          var req = https.get({
            hostname: 'qun.qq.com', path: path + '&bkn=' + got.bkn,
            headers: { 'User-Agent': 'Mozilla/5.0', 'Cookie': got.cookie }
          }, function (res) {
            var body = '';
            res.setEncoding('utf8');
            res.on('data', function (c) { if (body.length < (1 << 20)) body += c; });
            res.on('end', function () {
              try {
                var j = JSON.parse(body);
                var list = (j && j.data && j.data[listKey]) || [];
                var out = [];
                for (var i = 0; i < list.length; i++) {
                  var e = list[i] || {};
                  out.push({
                    uin: Number(e.uin) || 0,
                    name: String(e.nick || e.name || ''),
                    avatar: String(e.avatar || ''),
                    desc: String(e.desc || e.day_count || '')
                  });
                }
                resolve({ list: out });
              } catch (e) { resolve({ list: [] }); }
            });
          });
          req.on('error', function () { resolve({ list: [] }); });
          req.setTimeout(5000, function () { req.destroy(); resolve({ list: [] }); });
        });
      });
    },

    // --- login QR ---------------------------------------------------------
    // Data only: a base64 PNG plus the kernel service state. Polling, caching,
    // rendering and refresh timing are Go's decisions, not this file's.
    loginPicture: function (force) {
      var r = qrFetch(!!force);
      if (r && typeof r.then === 'function') {
        return r.then(function (v) {
          return { png: (v && v.png) || null, status: (v && v.status) || LOGIN.status, at: LOGIN.at, err: LOGIN.err };
        });
      }
      return { png: (r && r.png) || null, status: (r && r.status) || LOGIN.status, at: LOGIN.at, expire: LOGIN.expire, err: LOGIN.err };
    },
    loginStatus: function () {
      return { status: LOGIN.status, hasPng: !!LOGIN.png, age: LOGIN.png ? Date.now() - LOGIN.at : 0, expire: LOGIN.expire, err: LOGIN.err, tries: LOGIN.tries, cfg: LOGIN.cfg || null, polling: !!LOGIN.polling, polled: LOGIN.polled, connected: !!LOGIN.connected, events: LOGIN.events || [], failArgs: LOGIN.failArgs || null, missing: LOGIN.missing || [], r: LOGIN.r };
    },
    // startPolling is what makes the kernel actually watch the scan result; the
    // callback install only requests a picture, it does not begin watching.
    loginPoll: function () {
      var svc = loginService();
      loginInit(svc);
      loginListener(svc);
      var out = { ok: false };
      try {
        var sp = pick(svc, ['startPolling']);
        if (!sp) { out.err = 'startPolling missing'; return out; }
        var r = sp();
        if (r && typeof r.then === 'function') {
          r.then(function (v) { LOGIN.polling = true; LOGIN.polled = 'async:' + ser(v).slice(0, 80); }, function (e) { LOGIN.polled = 'asyncerr:' + String(e).slice(0, 80); });
          out.ok = true; out.async = true; return out;
        }
        LOGIN.polling = true;
        LOGIN.polled = 'sync:' + ser(r).slice(0, 80);
        out.ok = true; out.ret = LOGIN.polled;
      } catch (e) {
        LOGIN.polled = 'throw:' + String(e).slice(0, 120);
        out.err = LOGIN.polled;
      }
      return out;
    },
    // The self account is not published anywhere this side can read: the capture
// path that fills it on Windows does not exist here. Ask the session's own
// profile store instead, and report the method names so the shape is provable.
        selfInfo: function (uin) { return selfInfoCore(uin); },
    loginAbort: function () {
      var svc = loginService();
      var out = { ok: false };
      try {
        var ap = pick(svc, ['abortPolling']);
        if (ap) { ap(); LOGIN.polling = false; out.ok = true; }
      } catch (e) { out.err = String(e).slice(0, 120); }
      return out;
    },
    // getLoginList elements were read out of wrapper.node: account, mainAccount,
    // uin, uid, nickName, gender, age, faceUrl. Accept either the bare array or
    // an object wrapping it.
    loginList: function () {
      var svc = loginService();
      loginInit(svc);
      var f = pick(svc, ['getLoginList']);
      if (!f) return [];
      var r = f();
      if (!r) return [];
      if (Object.prototype.toString.call(r) === '[object Array]') return r;
      var k = ['localLoginInfoList', 'loginList', 'list', 'accounts'];
      for (var i = 0; i < k.length; i++) if (r[k[i]]) return r[k[i]];
      return [];
    },
    // quickLoginWithUin takes the plain uin string: the remembered-session path,
    // which is what auto-login uses. No password is ever involved.
    quickLogin: function (uin) {
      var svc = loginService();
      loginInit(svc);
      var f = pick(svc, ['quickLoginWithUin']);
      if (!f) throw new Error('quickLoginWithUin missing');
      return f(String(uin));
    },
    // Turns on the client's own "remember me" so the next start can quick-login.
    loginAuto: function (on) {
      var svc = loginService();
      loginInit(svc);
      var out = { auto: null, remember: null };
      try { var a = pick(svc, ['setAutoLogin']); if (a) out.auto = a(!!on); } catch (e) { out.autoErr = String(e).slice(0, 120); }
      try { var b = pick(svc, ['setRemerberPwd']); if (b) out.remember = b(!!on); } catch (e) { out.rememberErr = String(e).slice(0, 120); }
      return out;
    },
    // bfAvCallState reports whether QQ opened the AV call window for a request.
    bfAvCallState: function () {
      var out = { av_window: false, active: false, windows: 0, id: 0, wcid: 0, url: '', visible: false, text: '', errs: [] };
      try {
        var E = __rq('electron');
        out.windows = E.BrowserWindow.getAllWindows().length;
        var all = bfAvWins();
        var av = null;
        for (var i = 0; i < all.length; i++) { try { if (all[i].isVisible()) av = all[i]; } catch (e) { } }
        if (!av && all.length) av = all[all.length - 1];
        if (!av) return out;
        out.av_window = true;
        out.visible = !!av.isVisible();
        out.active = out.visible;
        out.id = av.id;
        try { out.wcid = av.webContents.id; } catch (e) { }
        try { out.url = String(av.webContents.getURL()).slice(0, 200); } catch (e) { }
        try { out.text = String(globalThis.__bf_avText || ''); } catch (e) { }
        try {
          av.webContents.executeJavaScript(
            "JSON.stringify({t: (document.body.innerText || '').replace(/\\n+/g, ' | ').slice(0, 200)})", true
          ).then(function (v) { try { globalThis.__bf_avText = String(v); } catch (e) { } }, function () { });
        } catch (e) { }
      } catch (e) { out.errs.push(String(e).slice(0, 160)); }
      return out;
    },
    // bfAvCallStart asks QQ's main process for an outgoing private call over the
    // same AVApi channel the chat renderer uses, so the native AV path runs
    // untouched (AV window, plugin, AVSDK invite).
    bfAvCallStart: function (p) {
      p = p || {};
      var uin = Number(p.user_id) || 0;
      var uid = String(p.uid || '').trim();
      var media = String(p.media || 'audio');
      var out = { call_id: String(p.call_id || ''), dispatched: false, errs: [], av_window: false };
      var auth = {};
      try { auth = globalThis.authData || {}; } catch (e) { }
      var selfUid = String(auth.uid || globalThis.__bf_selfUid || '');
      var selfUin = String(auth.uin || globalThis.__bf_selfUin || '');
      var selfName = String(auth.nickName || '\u6211');
      if (!uid) {
        try {
          var s = sess();
          var ps = s && typeof s.getProfileService === 'function' ? s.getProfileService() : null;
          if (ps && typeof ps.getUserDetailInfoByUin === 'function') {
            var det = ps.getUserDetailInfoByUin(Number(uin));
            var info = det && (det.info || det);
            if (info && info.uid) uid = String(info.uid);
          }
          if (!uid && ps && typeof ps.getUserSimpleInfo === 'function') {
            var simp = ps.getUserSimpleInfo(Number(uin));
            var sinfo = simp && (simp.info || simp);
            if (sinfo && sinfo.uid) uid = String(sinfo.uid);
          }
        } catch (e) { out.errs.push('uid lookup: ' + String(e).slice(0, 140)); }
      }
      if (!uid) { out.errs.push('peer uid unknown'); return out; }
      var me = { uid: selfUid, uin: selfUin, name: selfName, isSelf: true, isInviter: true, memberRole: 2 };
      var peer = { uid: uid, uin: String(uin), name: String(p.peer_name || '\u597d\u53cb'), memberRole: 2, isQiDianUser: false, chatType: 1 };
      var payload = {
        checkInCall: true,
        userList: [me, peer],
        type: media === 'video' ? 'video' : 'audio',
        callType: 'calling'
      };
      var body = { cmdName: 'open', cmdType: 'invoke', payload: [payload] };
      var callId = String(p.call_id || '');
      var rec = bfCallStore()[callId] || null;
      // Keep a record so the native AVSDK hangup can resolve the peer it must
      // quit/close: the AVApi start path does not create one by itself.
      if (!rec) {
        rec = { call_id: callId, user_id: uin, uid: uid, state: 'dialing', raw_code: 0, message: '', started: Date.now() };
        bfCallStore()[callId] = rec;
      }
      try {
        var chat = bfAvChatWin();
        if (!chat) { out.errs.push('no chat window'); return out; }
        var d = bfAvDispatch(chat, 'AVApi', body);
        out.dispatched = d.called > 0;
        out.channel = d.channel;
        out.listeners = d.listeners;
        out.called = d.called;
        out.entry = d.entry;
        if (d.errs.length) out.errs = out.errs.concat(d.errs);
        if (rec) {
          rec.state = out.dispatched ? 'requested' : 'failed';
          rec.verified = false;
          rec.dispatch = { channel: d.channel, listeners: d.listeners, called: d.called };
          rec.message = out.dispatched ? 'AVApi/open handed to QQ main; waiting for AV window' : 'no AVApi listener on ' + d.channel;
          rec.raw_code = out.dispatched ? 0 : -1;
        }
      } catch (e) {
        out.errs.push(String(e).slice(0, 200));
        if (rec) { rec.state = 'failed'; rec.raw_code = -1; rec.message = String(e).slice(0, 200); }
      }
      return out;
    },
    // bfAvCallHangup asks the call's own AV window to end the call. 'hide' only
    // collapses the window; the hangup button sends a quit/cancel command, so
    // try those and fall back to hide.
    bfAvCallHangup: function (p) {
      p = p || {};
      var callId = String(p.call_id || '');
      var rec = bfCallStore()[callId] || null;
      var out = { call_id: callId, dispatched: false, av_window: false, visible: false, channel: '', listeners: 0, called: 0, fallback: '', errs: [] };
      try {
        var av = bfAvWinAny();
        if (!av) {
          out.errs.push('no av window');
          if (rec) { rec.message = 'no call window is open'; }
          return out;
        }
        out.av_window = true;
        out.visible = !!av.isVisible();
        out.wcid = av.webContents.id;
        // QQ's own hangup button sends AVApi/hide with an empty payload.
        var d = bfAvDispatch(av, 'AVApi', { cmdName: 'hide', cmdType: 'invoke', payload: [] });
        out.channel = d.channel;
        out.listeners = d.listeners;
        out.called = d.called;
        out.cmdName = d.cmdName || '';
        out.entry = d.entry;
        if (d.errs && d.errs.length) out.errs = out.errs.concat(d.errs);
        if (!out.called) out.errs.push('no listener on ' + out.channel);
        out.dispatched = out.called > 0;
        if (rec) {
          rec.state = 'hangup';
          rec.verified = out.dispatched;
          rec.raw_code = out.dispatched ? 0 : -1;
          rec.message = out.dispatched ? ('AVApi/' + out.cmdName + ' dispatched to the call window') : 'no AVApi listener for the call window';
        }
      } catch (e) {
        out.errs.push(String(e).slice(0, 200));
        if (rec) { rec.message = String(e).slice(0, 200); }
      }
      return out;
    },
    // Registers the AVSDK event listener so call evidence is observable.
    avsdkListen: function () {
      var svc = avsdkService();
      if (typeof svc.addKernelAVSDKListener !== 'function') throw new Error('addKernelAVSDKListener missing');
      var names = [
        'onActionToAVSDK', 'OnInviteActionToAVSDK', 'OnGroupVideoActionToAVSDK',
        'onPushInviteMemberEvent', 'onPushInvitedToSpeak', 'onPushAVRoomOptChange',
        'OnModifyInviteStatus', 'onPushAudioChannelUserEnter', 'onPushAudioChannelUserExit',
        'onPushAudioChannelUserPlatSwitch', 'onPushAVChannelAppMsg', 'OnPushAVChannelConfigUpdate',
        'onPushAVChannelPlayListChange', 'OnPushAVHeartbeatRsp', 'onPushAVUserStateChange',
        'onPushKickOutAudioChannel', 'OnPushLeaveChannel', 'onUserAVStateResetNotifyForAll',
        'onUserLeaveListNotifyForAll', 'onGroupVideoInviteMemberUpdate',
        'OnGroupVideoServerPushToAVSDK', 'enterRoomReply'
      ];
      var L = {};
      for (var i = 0; i < names.length; i++) {
        (function (nm) {
          L[nm] = function () {
            globalThis.__bf_avsdkEvents = (globalThis.__bf_avsdkEvents || 0) + 1;
            globalThis.__bf_avsdkLast = { name: nm, t: Date.now(), argc: arguments.length };
            try { globalThis.__bf_push('avsdk:' + nm, [].slice.call(arguments)); } catch (e) { }
          };
        })(names[i]);
      }
      var r = svc.addKernelAVSDKListener(L);
      globalThis.__bf_avsdkListener = L;
      return { addRet: String(r), registered: names.length };
    },
    avsdkUnlisten: function () {
      var svc = avsdkService();
      var L = globalThis.__bf_avsdkListener;
      if (!L || typeof svc.removeKernelAVSDKListener !== 'function') return { removed: false };
      var r = svc.removeKernelAVSDKListener(L);
      globalThis.__bf_avsdkListener = null;
      return { removed: true, ret: String(r) };
    },
    // bfCallStart invites one private friend to a voice call through the native
    // AVSDK command channel (setActionFromAVSDK).
    bfCallStart: function (p) {
      if (globalThis.__bfCallTrpc) return globalThis.__bfCallTrpc.start(p);
      p = p || {};
      var callId = String(p.call_id || '').trim() || ('bf-' + (Number(p.user_id) || 0) + '-' + Date.now());
      var uin = Number(p.user_id) || 0;
      var rec = {
        call_id: callId, user_id: uin, uid: String(p.uid || '').trim(),
        state: 'calling', raw_code: 0, message: '', started: Date.now()
      };
      bfCallStore()[callId] = rec;
      if (!rec.uid) {
        try {
          var s = sess();
          var bud = s && typeof s.getBuddyService === 'function' ? s.getBuddyService() : null;
          var b = null;
          if (bud && typeof bud.getBuddy === 'function') b = bud.getBuddy(String(uin));
          if (b && b.uid) rec.uid = String(b.uid);
        } catch (e) {
          rec.message = 'uid lookup: ' + String(e).slice(0, 140);
        }
      }
      var selfUid = String(globalThis.__bf_selfUid || '');
      var payload = {
        scene: 1,
        relation_id: String(uin),
        peer_uid: rec.uid,
        business_type: 1,
        invite_count: 1,
        invite_uids: [String(uin)],
        self_uid: selfUid,
        audio_scene: 0,
        use_ntrtc_dsp: 0,
        ntrtc_ai_denoise_update_model: 0,
        invite_reason: 0,
        invite_original: 0,
        sub_business_type: 0,
        c2c_params: {
          chat_type: 1, temp_id: 0, temp_uin: 0, sign: '', sign_length: 0,
          interesting_chat_buf: '', interesting_chat_buf_len: 0,
          bind_id: '', bind_type: 0, dc_report_buf: '', dc_report_buf_len: 0,
          sub_service_type: 0, session_id: '', open_id: '', open_key: ''
        }
      };
      try {
        bfCallSend(rec, BF_ACTION_START, payload, BF_ACTION_START);
        rec.state = 'requested';
        rec.verified = false;
        rec.message = 'native action=' + rec.native.action + ' cmd=' + rec.native.cmd + '; unverified';
      } catch (e) {
        rec.state = 'failed';
        rec.raw_code = -1;
        rec.message = String(e).slice(0, 300);
      }
      return bfCallView(rec);
    },
    // bfCallHangup ends a call through the native AVSDK quit/close commands.
    bfCallHangup: function (p) {
      if (globalThis.__bfCallTrpc) return globalThis.__bfCallTrpc.hangup(p);
      p = p || {};
      var callId = String(p.call_id || '').trim();
      var rec = bfCallStore()[callId];
      if (!rec) return { found: false, call_id: callId };
      if (rec.state === 'hangup' || rec.state === 'ended' || rec.state === 'failed') {
        return bfCallView(rec);
      }
      var payload = {
        scene: 1,
        scene_id: 0,
        relation_id: String(rec.user_id),
        peer_uid: rec.uid,
        reason: 0
      };
      try {
        bfCallSend(rec, BF_ACTION_QUIT, payload, BF_ACTION_QUIT);
        bfCallSend(rec, BF_ACTION_CLOSE, payload, BF_ACTION_CLOSE);
        rec.state = 'hangup';
        rec.verified = false;
        rec.message = 'native action=' + rec.native.action + ' cmd=' + rec.native.cmd + '; unverified';
      } catch (e) {
        rec.message = String(e).slice(0, 300);
      }
      return bfCallView(rec);
    },
    // bfCallEvidence reports every locally observable sign that QQ really put a
    // call on the wire: an AV window, a pepper/ppapi child process, or an AVSDK
    // listener event.
    bfCallEvidence: function () {
      var out = { windows: [], hasAvWindow: false, pepper: 0, avsdkEvents: 0, checkDeps: '', errs: [] };
      try {
        var E = __rq('electron');
        var wins = E.BrowserWindow && E.BrowserWindow.getAllWindows ? E.BrowserWindow.getAllWindows() : [];
        for (var i = 0; i < wins.length && i < 32; i++) {
          var w = wins[i], url = '';
          try { url = w.webContents.getURL(); } catch (e) { }
          var item = { id: w.id, url: String(url || '').slice(0, 200), visible: !!w.isVisible() };
          out.windows.push(item);
          if (/\/av(\?|#|\/)|avWindow|#\/av/.test(item.url)) out.hasAvWindow = true;
        }
      } catch (e) { out.errs.push('win:' + String(e).slice(0, 80)); }
      try {
        var app = __rq('electron').app;
        var metrics = app && app.getAppMetrics ? app.getAppMetrics() : [];
        for (var j = 0; j < metrics.length; j++) {
          var m = metrics[j] || {};
          var kind = String(m.type || m.name || '').toLowerCase();
          if (kind.indexOf('pepper') >= 0 || kind.indexOf('plugin') >= 0 || kind.indexOf('ppapi') >= 0) out.pepper++;
        }
      } catch (e) { out.errs.push('metric:' + String(e).slice(0, 80)); }
      out.avsdkEvents = globalThis.__bf_avsdkEvents || 0;
      try {
        var svc = avsdkService();
        if (svc && typeof svc.checkDependencies === 'function') out.checkDeps = String(svc.checkDependencies());
      } catch (e) { out.errs.push('dep:' + String(e).slice(0, 80)); }
      return out;
    },
    bfCallState: function (p) {
      p = p || {};
      var callId = String(p.call_id || '').trim();
      return bfCallView(bfCallStore()[callId]);
    },

    // --- custom face (saved stickers) -------------------------------------
    // The saved-sticker list lives on the message service, not a profile or
    // emoji service; all four calls ride msgs() like sendMsg does.
    fetchFavEmoji: function (count) {
      var m = msgs();
      if (!m || typeof m.fetchFavEmojiList !== 'function') throw new Error('fetchFavEmojiList unavailable');
      var n = Number(count);
      if (!(n > 0)) n = 100;
      return Promise.resolve(m.fetchFavEmojiList('', n, true, true)).then(function (r) {
        var list = (r && r.emojiInfoList) || [];
        return list.map(function (e) {
          return {
            emoId: Number(e.emoId) || 0,
            resId: String(e.resId || ''),
            md5: String(e.md5 || ''),
            url: String(e.url || ''),
            desc: String(e.desc || ''),
            emoPath: String(e.emoPath || '')
          };
        });
      });
    },
    addFavEmoji: function (arg) {
      var m = msgs();
      if (!m || typeof m.addFavEmoji !== 'function') throw new Error('addFavEmoji unavailable');
      return Promise.resolve(m.addFavEmoji(arg || {})).then(function (v) {
        if (!v || typeof v !== 'object') return { result: 0, errMsg: '' };
        return { result: Number(v.result) || 0, errMsg: String(v.errMsg || '') };
      });
    },
    deleteFavEmoji: function (ids) {
      var m = msgs();
      if (!m || typeof m.deleteFavEmoji !== 'function') throw new Error('deleteFavEmoji unavailable');
      return Promise.resolve(m.deleteFavEmoji(ids || [])).then(function (v) {
        if (!v || typeof v !== 'object') return { result: 0, errMsg: '' };
        return { result: Number(v.result) || 0, errMsg: String(v.errMsg || '') };
      });
    },
    modifyFavEmojiDesc: function (items) {
      var m = msgs();
      if (!m || typeof m.modifyFavEmojiDesc !== 'function') throw new Error('modifyFavEmojiDesc unavailable');
      return Promise.resolve(m.modifyFavEmojiDesc(items || [])).then(function (v) {
        if (!v || typeof v !== 'object') return { result: 0, errMsg: '' };
        return { result: Number(v.result) || 0, errMsg: String(v.errMsg || '') };
      });
    },
    // moveCustomFace reorders the saved-sticker list over OIDB: step 1 is 0x902f
    // (order instruction), step 2 is 0x902e opType=2 (upload the new full order).
    moveCustomFace: function (emojiId) {
      var m = msgs();
      if (!m || typeof m.sendSsoCmdReqByContend !== 'function') throw new Error('sendSsoCmdReqByContend missing');
      var ver = '9.9.26';
      return Promise.resolve(m.fetchFavEmojiList('', 500, true, true)).then(function (r) {
        var list = (r && r.emojiInfoList) || [];
        var entries = [];
        var target = null;
        for (var i = 0; i < list.length; i++) {
          var it = list[i] || {};
          var eid = String(it.emojiId || it.resId || '');
          var md5 = String(it.md5 || '');
          entries.push({ emojiId: eid, md5: md5 });
          if (eid === String(emojiId) || md5.toUpperCase() === String(emojiId).toUpperCase()) {
            target = { emojiId: eid, md5: md5 };
          }
        }
        if (!target) throw new Error('custom face not found: ' + emojiId);
        var ordered = [target];
        for (var j = 0; j < entries.length; j++) {
          if (entries[j].emojiId !== target.emojiId) ordered.push(entries[j]);
        }
        var env = pbBytes(1, pbUint(1, 1024).concat(pbStr(2, ver)).concat(pbStr(3, ver)));
        var orderBody = env.concat(pbStr(2, target.emojiId)).concat(pbUint(3, 1));
        return Promise.resolve(m.sendSsoCmdReqByContend('OidbSvcTrpcTcp.0x902f_1', Buffer.from(orderBody))).then(function () {
          var moveBody = pbUint(1, 1).concat(pbStr(2, ver)).concat(pbUint(3, 2));
          for (var k = 0; k < ordered.length; k++) {
            var e = pbStr(1, ordered[k].emojiId).concat(pbStr(2, ordered[k].md5));
            moveBody = moveBody.concat(pbBytes(4, e));
          }
          return Promise.resolve(m.sendSsoCmdReqByContend('OidbSvcTrpcTcp.0x902e_1', Buffer.from(moveBody))).then(function (r2) {
            var res2 = (r2 && typeof r2.result === 'number') ? r2.result : null;
            if (res2 !== 0 && res2 !== null) throw new Error(String((r2 && r2.errMsg) || ('result=' + res2)));
            return { result: 0, errMsg: '' };
          });
        });
      });
    },

    // --- presence and profile ----------------------------------------------
    // getOnLineDev answers through a listener, not its return value, so a
    // temporary message listener collects the snapshot the way groupList does.
    getOnLineDev: function () {
      var kindOf = function (ct) {
        var t = Number(ct) & 0xff;
        if (t === 1 || t === 5 || t === 15) return 'computer';
        if (t === 2 || t === 3 || t === 4 || t === 6 || t === 7 || t === 12) return 'phone';
        if (t === 8 || t === 9 || t === 10 || t === 11 || t === 13) return 'pad';
        return 'unknown';
      };
      var normalize = function (list) {
        var out = [];
        if (!list || typeof list.length !== 'number') return out;
        var seen = {};
        var kindName = { computer: '电脑', phone: '手机', pad: '平板', unknown: '未知设备' };
        for (var i = 0; i < list.length; i++) {
          var d = list[i] || {};
          var kind = kindOf(d.clientType);
          if (seen[kind]) continue;
          seen[kind] = true;
          out.push({
            app_id: Number(d.appId) || 0,
            device_name: String(d.deviceName || d.appName || kindName[kind] || ''),
            device_kind: kind
          });
        }
        return out;
      };
      return new Promise(function (resolve) {
        var m = null;
        try { m = msgs(); } catch (e) { }
        if (!m || typeof m.getOnLineDev !== 'function') { resolve({ clients: [], err: 'getOnLineDev unavailable' }); return; }
        var done = false;
        var listener = {
          onLineDev: function (list) {
            if (done) return;
            done = true;
            try { m.removeKernelMsgListener(lid); } catch (e) { }
            resolve({ clients: normalize(list) });
          }
        };
        var lid = 0;
        try {
          lid = m.addKernelMsgListener(listener);
          m.getOnLineDev();
        } catch (e) {
          resolve({ clients: [], err: String(e).slice(0, 160) });
          return;
        }
        setTimeout(function () {
          if (done) return;
          done = true;
          try { m.removeKernelMsgListener(lid); } catch (e) { }
          resolve({ clients: [], err: 'timeout' });
        }, 15000);
      });
    },
    // setStatus takes the three presence numbers QQ's own call expects.
    setStatus: function (status, extStatus, batteryStatus) {
      var m = msgs();
      if (!m || typeof m.setStatus !== 'function') throw new Error('setStatus unavailable');
      return Promise.resolve(m.setStatus({
        status: Number(status) || 0,
        extStatus: Number(extStatus) || 0,
        batteryStatus: Number(batteryStatus) || 0
      })).then(function (v) {
        if (v && v.result !== undefined && Number(v.result) !== 0) throw new Error(String(v.errMsg || ('result=' + v.result)));
        return v || null;
      });
    },
    // sendShowInputStatusReq is fire-and-forget; args are chatType, event type
    // and the peer uid (or group code).
    sendShowInputStatusReq: function (chatType, eventType, peerUid) {
      var m = msgs();
      if (!m || typeof m.sendShowInputStatusReq !== 'function') throw new Error('sendShowInputStatusReq unavailable');
      return m.sendShowInputStatusReq(Number(chatType), Number(eventType) || 1, String(peerUid));
    },
    setLongNick: function (longNick) {
      var s = sess();
      if (!s || typeof s.getProfileService !== 'function') throw new Error('profile service unavailable');
      var p = s.getProfileService();
      if (!p || typeof p.setLongNick !== 'function') throw new Error('setLongNick unavailable');
      return Promise.resolve(p.setLongNick(String(longNick || ''))).then(function (v) {
        if (v && v.result !== undefined && Number(v.result) !== 0) throw new Error(String(v.errMsg || ('result=' + v.result)));
        return v || null;
      });
    },
    // modifyProfile forwards the changed fields to modifyDesktopMiniProfile; the
    // birthday sub-message uses QQ's snake_case string keys.
    modifyProfile: function (arg) {
      var s = sess();
      if (!s || typeof s.getProfileService !== 'function') throw new Error('profile service unavailable');
      var p = s.getProfileService();
      if (!p || typeof p.modifyDesktopMiniProfile !== 'function') throw new Error('modifyDesktopMiniProfile unavailable');
      var a = arg || {};
      // Only pass fields that were actually changed: modifyDesktopMiniProfile
      // rejects an empty longNick with "set longnick Fail".
      var param = {};
      if (a.nick) param.nick = String(a.nick);
      if (a.longNick) param.longNick = String(a.longNick);
      if (a.sex) param.sex = Number(a.sex);
      var bd = a.birthday || {};
      if (bd.year || bd.month || bd.day) {
        param.birthday = {
          birthday_year: String(bd.year || ''),
          birthday_month: String(bd.month || ''),
          birthday_day: String(bd.day || '')
        };
      }
      return Promise.resolve(p.modifyDesktopMiniProfile(param)).then(function (v) {
        if (v && v.result !== undefined && Number(v.result) !== 0) throw new Error(String(v.errMsg || ('result=' + v.result)));
        return v || null;
      });
    },
    // --- group files --------------------------------------------------------
    // The list call answers through a listener callback, so a temp listener is
    // registered and removed right after; one page per request, Go loops pages.
    groupFileList: function (groupCode, folderId, startIndex) {
      return new Promise(function (resolve) {
        var s = sess();
        var rm = s && typeof s.getRichMediaService === 'function' ? s.getRichMediaService() : null;
        var m = msgs();
        if (!rm || typeof rm.getGroupFileList !== 'function') { resolve({ err: 'rich media service unavailable' }); return; }
        if (!m || typeof m.addKernelMsgListener !== 'function') { resolve({ err: 'msg service unavailable' }); return; }
        var done = false;
        var listener = {
          onGroupFileInfoUpdate: function (payload) {
            if (done) return;
            var fi = payload;
            if (!fi || !fi.item) return;
            done = true;
            try { m.removeKernelMsgListener(lid); } catch (e) { }
            var files = [], folders = [];
            var items = fi.item;
            for (var i = 0; i < items.length; i++) {
              var it = items[i] || {};
              if (it.fileInfo) {
                var f = it.fileInfo;
                files.push({ file_id: String(f.fileId || ''), file_name: String(f.fileName || ''), busid: Number(f.busId) || 0, file_size: parseInt(String(f.fileSize), 10) || 0, upload_time: Number(f.uploadTime) || 0, dead_time: Number(f.deadTime) || 0, modify_time: Number(f.modifyTime) || 0, download_times: Number(f.downloadTimes) || 0, uploader: parseInt(String(f.uploaderUin), 10) || 0, uploader_name: String(f.uploaderName || '') });
              } else if (it.folderInfo) {
                var d = it.folderInfo;
                folders.push({ folder_id: String(d.folderId || ''), folder_name: String(d.folderName || ''), create_time: Number(d.createTime) || 0, creator: parseInt(String(d.createUin), 10) || 0, create_name: String(d.creatorName || ''), total_file_count: Number(d.totalFileCount) || 0 });
              }
            }
            resolve({ files: files, folders: folders, isEnd: !!fi.isEnd, nextIndex: Number(fi.nextIndex) || 0 });
          }
        };
        var lid = 0;
        try { lid = m.addKernelMsgListener(listener); } catch (e) { resolve({ err: String(e).slice(0, 160) }); return; }
        var params = { sortType: 1, fileCount: 100, startIndex: Number(startIndex) || 0, sortOrder: 2, showOnlinedocFolder: 0 };
        if (folderId && String(folderId) !== '/') params.folderId = String(folderId);
        try {
          var ret = rm.getGroupFileList(String(groupCode), params);
          if (ret && typeof ret.then === 'function') {
            ret.then(function () {}, function (e) { if (!done) { done = true; try { m.removeKernelMsgListener(lid); } catch (e2) { } resolve({ err: String(e).slice(0, 160) }); } });
          }
        } catch (e) {
          if (!done) { done = true; try { m.removeKernelMsgListener(lid); } catch (e2) { } resolve({ err: String(e).slice(0, 160) }); }
        }
        setTimeout(function () {
          if (done) return;
          done = true;
          try { m.removeKernelMsgListener(lid); } catch (e) { }
          resolve({ err: 'timeout' });
        }, 4000);
      });
    },
    // Create and move answer directly (no listener), unlike the list call.
    groupFileCreateFolder: function (groupCode, folderName) {
      var s = sess();
      var rm = s && typeof s.getRichMediaService === 'function' ? s.getRichMediaService() : null;
      if (!rm || typeof rm.createGroupFolder !== 'function') throw new Error('createGroupFolder unavailable');
      return Promise.resolve(rm.createGroupFolder(String(groupCode), String(folderName))).then(function (v) {
        var out = { retCode: 0, retMsg: '', folderId: '', folderName: '' };
        var g = v && (v.resultWithGroupItem || v);
        if (g && g.result) { out.retCode = Number(g.result.retCode) || 0; out.retMsg = String(g.result.retMsg || ''); }
        var items = (g && g.groupItem) || [];
        if (items && typeof items.length === 'number') {
          for (var i = 0; i < items.length; i++) {
            var it = items[i] || {};
            var fi = it.folderInfo || it;
            if (fi && (fi.folderId || fi.folderName)) {
              out.folderId = String(fi.folderId || '');
              out.folderName = String(fi.folderName || '');
              break;
            }
          }
        }
        return out;
      });
    },
    groupFileMove: function (groupCode, busIds, fileIds, currentDir, targetDir) {
      var s = sess();
      var rm = s && typeof s.getRichMediaService === 'function' ? s.getRichMediaService() : null;
      if (!rm || typeof rm.moveGroupFile !== 'function') throw new Error('moveGroupFile unavailable');
      var bus = [];
      if (busIds && typeof busIds.length === 'number') for (var i = 0; i < busIds.length; i++) bus.push(Number(busIds[i]) || 0);
      var files = [];
      if (fileIds && typeof fileIds.length === 'number') for (var j = 0; j < fileIds.length; j++) files.push(String(fileIds[j]));
      return Promise.resolve(rm.moveGroupFile(String(groupCode), bus, files, String(currentDir || '/'), String(targetDir || '/'))).then(function (v) {
        var mr = v && v.moveGroupFileResult;
        var r = (mr && mr.result) || (v && v.result) || {};
        var code = -1;
        try { code = Number(r.retCode); } catch (e) { code = -1; }
        if (r.retCode === undefined || r.retCode === null) code = -1;
        return { retCode: code, retMsg: String(r.retMsg || '') };
      });
    },
  };

  globalThis.__bf_call = function (name, args) {
    var fn = API[name];
    if (!fn) throw new Error('unknown api: ' + name);
    return fn.apply(null, args || []);
  };

  // --- event delivery -------------------------------------------------------
  // HTTP push with the file as fallback, so a dead receiver loses nothing.
  // The file append is async: a sync write on the UI thread is exactly what
  // made the feed lag behind QQ's own render.
  function appendLine(line) {
    try {
      fs.appendFile(LOG_PATH, line, function () { });
    } catch (e) { }
  }

  // Reuse one keep-alive connection instead of opening a fresh TCP socket per
  // event, which is the other half of the push latency.
  var httpAgent = new http.Agent({ keepAlive: true, maxSockets: 4 });

  function pushLine(name, args) {
    var line = name + '\t' + ser(args) + '\n';
    // Always append to the file first: the runtime tails it, so a lost HTTP
    // push still reaches the projector exactly once (ids deduplicate).
    appendLine(line);
    var req = null;
    try {
      req = http.request({
        host: '127.0.0.1', port: EVENT_PORT, path: '/event', method: 'POST',
        agent: httpAgent,
        headers: { 'content-type': 'text/plain', 'content-length': Buffer.byteLength(line) }
      });
      req.end(line);
    } catch (e) { }
  }

  globalThis.__bf_push = function (name, args) {
    // List-update callbacks replay the whole history and would swell the heap,
    // so only the records carrying a revokeElement are forwarded (a recall's
    // gray tip rides them and carries the operator); the rest is dropped.
    if (name === 'onMsgInfoListUpdate' || name === 'onMsgInfoListAdd') {
      // A recall's gray tip rides the list update and carries the operator, but
      // the list is the whole history. Scan only the tail (a recall is fresh),
      // forward the first revokeElement, and drop the rest of the replay.
      var list = args && args[0];
      if (list && Object.prototype.toString.call(list) === '[object Array]') {
        var limit = Math.min(list.length, 50);
        for (var i = list.length - 1; i >= list.length - limit; i--) {
          var rec = list[i];
          var els = rec && rec.elements;
          if (!els || Object.prototype.toString.call(els) !== '[object Array]') continue;
          for (var j = 0; j < els.length; j++) {
            var g = els[j] && els[j].grayTipElement;
            if (g && g.revokeElement) {
              pushLine('onRecvMsg', [rec]);
              return;
            }
          }
        }
      }
      return;
    }
    if (name === 'onMsgBoxChanged' || name === 'onMsgAbstractUpdate') {
      return;
    }
    pushLine(name, args);
  };

  // Set calls whose native promise can stay unsettled: the side effect already
  // ran, so the server answers "accepted" instead of stalling the full 20s.
  var FIRE_AND_FORGET = {
    setGroupShutUp: true, setMemberShutUp: true, kickMember: true,
    modifyGroupName: true, modifyMemberCardName: true, modifyMemberRole: true,
    quitGroup: true, destroyGroup: true, operateSysNotify: true,
    approvalDoubtBuddyReq: true, friendApply: true, friendDelete: true,
    friendRemark: true, buddyLike: true, setStatus: true,
    sendShowInputStatusReq: true, setLongNick: true, modifyProfile: true,
    publishGroupBulletin: true
  };

  // --- call server ----------------------------------------------------------
  // Rebuild on every install: the token gate must update in a live QQ, and a
  // stale srv would keep serving with an old (or absent) check.
  if (globalThis.__bf_srv) {
    try { globalThis.__bf_srv.close(); } catch (e) { }
  }
  {
    var srv = http.createServer(function (req, res) {
      if (req.method !== 'POST' || req.url !== '/call') {
        res.statusCode = 404;
        res.end('{}');
        return;
      }
      // Loopback is reachable by any local process, so gate every call behind
      // the shared token; a foreign caller cannot drive QQ's send path.
      if (req.headers['x-bf-token'] !== BRIDGE_TOKEN) {
        res.statusCode = 401;
        res.end('{}');
        return;
      }
      var body = '';
      req.on('data', function (c) { body += c; });
      req.on('end', function () {
        var out = { ok: false };
        try {
          var j = JSON.parse(body || '{}');
          var v = globalThis.__bf_call(j.name, j.args);
          if (FIRE_AND_FORGET[j.name]) {
            if (v && typeof v.then === 'function') {
              var ffDone = false;
              var ffTimer = setTimeout(function () {
                if (ffDone) return;
                ffDone = true;
                out.ok = true; out.json = ser({ result: 0, accepted: true });
                res.end(JSON.stringify(out));
              }, 3000);
              v.then(function (r) {
                if (ffDone) return;
                ffDone = true; clearTimeout(ffTimer);
                out.ok = true; out.json = ser(r); res.end(JSON.stringify(out));
              }, function (e) {
                if (ffDone) return;
                ffDone = true; clearTimeout(ffTimer);
                out.err = String(e).slice(0, 300); res.end(JSON.stringify(out));
              });
              return;
            }
            out.ok = true; out.json = ser(v === undefined || v === null ? { result: 0, accepted: true } : v);
            res.end(JSON.stringify(out));
            return;
          }
          if (v && typeof v.then === 'function') {
            var settled = false;
            var timer = setTimeout(function () {
              if (settled) return;
              settled = true;
              out.err = 'bridge call timeout';
              res.end(JSON.stringify(out));
            }, 20000);
            v.then(function (r) {
              if (settled) return;
              settled = true;
              clearTimeout(timer);
              out.ok = true; out.json = ser(r); res.end(JSON.stringify(out));
            }, function (e) {
              if (settled) return;
              settled = true;
              clearTimeout(timer);
              out.err = String(e).slice(0, 300); res.end(JSON.stringify(out));
            });
            return;
          }
          out.ok = true;
          out.json = ser(v);
          res.end(JSON.stringify(out));
        } catch (e) {
          out.err = String(e).slice(0, 300);
          res.end(JSON.stringify(out));
        }
      });
    });
    srv.on('error', function () { });
    try { srv.listen(BRIDGE_PORT, '127.0.0.1'); } catch (e) { }
    globalThis.__bf_srv = srv;
  }

  // --- listener -------------------------------------------------------------
  // Registration is attempted immediately and then retried in-process: early
  // injection lands before the client builds its message service, and asking Go
  // to reinstall for that would flood the njs queue (which is what took QQ down).
  function tryListener() {
    if (globalThis.__bf_listener) return true;
    var svc = msgs();
    if (!svc || typeof svc.addKernelMsgListener !== 'function') {
      globalThis.__bf_addRet = -1;
      globalThis.__bf_err = 'msg service not ready';
      return false;
    }
    var L = {};
    var names = {{listenerNames}};
    for (var i = 0; i < names.length; i++) {
      (function (nm) {
        L[nm] = function () {
          try { globalThis.__bf_push(nm, [].slice.call(arguments)); } catch (e) { }
        };
      })(names[i]);
    }
    try {
      globalThis.__bf_addRet = svc.addKernelMsgListener(L);
      globalThis.__bf_err = '';
    } catch (e) {
      globalThis.__bf_addRet = -1;
      globalThis.__bf_err = String(e).slice(0, 200);
      return false;
    }
    if (globalThis.__bf_addRet === -1) return false;
    globalThis.__bf_listener = L;
    return true;
  }

  tryListener();
  if (!globalThis.__bf_listener && !globalThis.__bf_ltimer) {
    var tries = 0;
    globalThis.__bf_ltimer = setInterval(function () {
      tries++;
      if (tryListener() || tries > 120) {
        clearInterval(globalThis.__bf_ltimer);
        globalThis.__bf_ltimer = null;
      }
    }, 1000);
  }

  // --- group notify listener ------------------------------------------------
  // Group callbacks ride a group-service listener, not the message one, so this
  // needs its own registration and retry window; early injection has neither.
  // The reply may be a bare array or an object wrapping one; Go expects the array.
  function notifyList(v) {
    if (!v) return [];
    if (Object.prototype.toString.call(v) === '[object Array]') return v;
    var keys = ['notifies', 'notifyList', 'list', 'infos', 'data'];
    for (var i = 0; i < keys.length; i++) {
      var x = v[keys[i]];
      if (x && Object.prototype.toString.call(x) === '[object Array]') return x;
    }
    return [];
  }
  function pushNotifies(v) {
    try { globalThis.__bf_push('groupNotify', [notifyList(v)]); } catch (e) {}
  }
  // Pending requests that predate the bridge are only visible through this pull,
  // not the listener, so it runs once after the client is logged in.
  function pullNotifiesOnce() {
    if (globalThis.__bf_singlePulled) return;
    if (!globalThis.__bf_msgs) { try { globalThis.__bf_grab(); } catch (e) {} }
    if (!globalThis.__bf_msgs) return;
    var g = null;
    try { g = groupService(); } catch (e) { return; }
    if (typeof g.getSingleScreenNotifies !== 'function') { globalThis.__bf_singlePulled = true; return; }
    var done = function (v) { globalThis.__bf_singlePulled = true; pushNotifies(v); };
    var r = null;
    try { r = g.getSingleScreenNotifies(false, '0', 20); } catch (e) { globalThis.__bf_pullErr = String(e).slice(0, 120); return; }
    if (r && typeof r.then === 'function') {
      r.then(done, function (e) { globalThis.__bf_pullErr = String(e).slice(0, 120); });
    } else {
      done(r);
    }
  }
  function tryGroupListener() {
    if (globalThis.__bf_groupListener) return true;
    if (!globalThis.__bf_msgs) { try { globalThis.__bf_grab(); } catch (e) {} }
    if (!globalThis.__bf_msgs) return false;
    var s = sess();
    if (!s || typeof s.getGroupService !== 'function') return false;
    var g = null;
    try { g = s.getGroupService(); } catch (e) { return false; }
    if (!g || typeof g.addKernelGroupListener !== 'function') return false;
    var L = {
      onGroupNotifiesUpdated: function (doubt, notifies) {
        pushNotifies(notifies);
      }
    };
    // Unknown callbacks answer with a no-op: returning undefined throws inside
    // the client and cuts the dispatch chain.
    var target = L;
    try {
      if (typeof Proxy === 'function') {
        target = new Proxy(L, {
          get: function (t, k) {
            if (typeof t[k] === 'undefined') return function () {};
            return t[k];
          }
        });
      }
    } catch (e) {}
    try {
      var lid = g.addKernelGroupListener(target);
      if (lid === -1) { globalThis.__bf_groupErr = 'add returned -1'; return false; }
      globalThis.__bf_groupLid = lid;
      globalThis.__bf_groupListener = true;
    } catch (e) {
      globalThis.__bf_groupErr = String(e).slice(0, 160);
      return false;
    }
    return true;
  }
  tryGroupListener();
  if (!globalThis.__bf_groupListener && !globalThis.__bf_gtimer) {
    var gtries = 0;
    globalThis.__bf_gtimer = setInterval(function () {
      gtries++;
      if (tryGroupListener() || gtries > 120) {
        clearInterval(globalThis.__bf_gtimer);
        globalThis.__bf_gtimer = null;
      }
    }, 1000);
  }

  // The one-shot pull waits for login, so it retries on its own until either it
  // answers or the window closes; the listener alone would miss earlier requests.
  pullNotifiesOnce();
  if (!globalThis.__bf_singlePulled && !globalThis.__bf_ptimer) {
    var ptries = 0;
    globalThis.__bf_ptimer = setInterval(function () {
      ptries++;
      pullNotifiesOnce();
      if (globalThis.__bf_singlePulled || ptries > 120) {
        clearInterval(globalThis.__bf_ptimer);
        globalThis.__bf_ptimer = null;
      }
    }, 2000);
  }

  // --- buddy listener -------------------------------------------------------
  // Friend requests ride the buddy service, not the message one, so they need
  // their own listener and retry window. Without it a friend_request event never
  // fires.
  function tryBuddyListener() {
    if (globalThis.__bf_buddyListener) return true;
    var s = sess();
    if (!s || typeof s.getBuddyService !== 'function') return false;
    var b = null;
    try { b = s.getBuddyService(); } catch (e) { return false; }
    if (!b || typeof b.addKernelBuddyListener !== 'function') return false;
    var L = {
      onBuddyReqChange: function (req) { try { globalThis.__bf_push('buddyReqChange', [req]); } catch (e) {} }
    };
    var target = L;
    try {
      if (typeof Proxy === 'function') {
        target = new Proxy(L, {
          get: function (t, k) {
            if (typeof t[k] === 'undefined') return function () {};
            return t[k];
          }
        });
      }
    } catch (e) {}
    try {
      var lid = b.addKernelBuddyListener(target);
      if (lid === -1) { globalThis.__bf_buddyErr = 'add returned -1'; return false; }
      globalThis.__bf_buddyLid = lid;
      globalThis.__bf_buddyListener = true;
    } catch (e) {
      globalThis.__bf_buddyErr = String(e).slice(0, 160);
      return false;
    }
    return true;
  }
  tryBuddyListener();
  if (!globalThis.__bf_buddyListener && !globalThis.__bf_btimer) {
    var btries = 0;
    globalThis.__bf_btimer = setInterval(function () {
      btries++;
      if (tryBuddyListener() || btries > 120) {
        clearInterval(globalThis.__bf_btimer);
        globalThis.__bf_btimer = null;
      }
    }, 1000);
  }

  return 'bridge ok';
})()
