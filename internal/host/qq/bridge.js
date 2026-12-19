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
      var memberCount = Number(g.memberCount || g.memberNum || 0);
      var maxMember = Number(g.maxMember || g.maxMemberCount || g.maxMemberNum || 0);
      out.push({
        groupCode: String(g.groupCode || ''),
        groupName: String(g.groupName || ''),
        memberCount: isFinite(memberCount) && memberCount > 0 ? Math.floor(memberCount) : 0,
        maxMember: isFinite(maxMember) && maxMember > 0 ? Math.floor(maxMember) : 0
      });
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
    qzoneClientKeyDiag: function () {
      var s = sess();
      if (!s) return { session: false };
      var out = { session: true, services: [] };
      var names = [];
      try { names = Object.getOwnPropertyNames(Object.getPrototypeOf(s) || s).filter(function (x) { return /^get.*Service$/i.test(x); }).slice(0, 120); } catch (e) {}
      ['getKernelLoginService', 'getLoginService', 'getCoreService', 'getUserService', 'getUixService', 'getUixServiceV2', 'getKernelTicketService', 'getTicketService', 'getKernelUserService', 'getWiFiPhotoClientService', 'getTipOffService'].forEach(function (x) { if (names.indexOf(x) < 0) names.push(x); });
      for (var i = 0; i < names.length; i++) {
        var item = { name: names[i], present: typeof s[names[i]] === 'function' };
        if (item.present) {
          try {
            var svc = s[names[i]]();
            item.service = !!svc;
            if (svc) {
              item.methods = Object.getOwnPropertyNames(Object.getPrototypeOf(svc) || svc).filter(function (x) { return /key|client|login/i.test(x); }).slice(0, 40);
              item.fields = Object.getOwnPropertyNames(svc).filter(function (x) { return /key|client|login/i.test(x); }).slice(0, 40);
            }
          } catch (e) { item.error = String(e).slice(0, 120); }
        }
        out.services.push(item);
      }
      return out;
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
    profileAvatarMethods: function () {
      var s = sess();
      if (!s) throw new Error('session unavailable');
      var out = { services: {} };
      var getters = [];
      try { getters = Object.getOwnPropertyNames(Object.getPrototypeOf(s) || s).filter(function (x) { return /^get.*Service$/i.test(x); }); } catch (e) {}
      ['getProfileService', 'getAvatarService', 'getKernelAvatarService', 'getFileService', 'getRichMediaService', 'getUploadService', 'getBdhUploadService', 'getBatchUploadService', 'getFileAssistantService', 'getStorageCleanService'].forEach(function (x) { if (getters.indexOf(x) < 0) getters.push(x); });
      getters.forEach(function (g) {
        if (typeof s[g] !== 'function') return;
        try {
          var p = s[g](); if (!p) { out.services[g] = null; return; }
          var names = [];
          for (var k in p) if (typeof p[k] === 'function') names.push(k);
          for (var cur = p, depth = 0; cur && depth < 3; depth++, cur = Object.getPrototypeOf(cur)) Object.getOwnPropertyNames(cur).forEach(function (n) { if (typeof p[n] === 'function' && names.indexOf(n) < 0) names.push(n); });
          out.services[g] = names.filter(function (n) { return /avatar|header|portrait|upload|profile|path/i.test(n); }).slice(0, 100);
        } catch (e) { out.services[g] = 'error:' + String(e).slice(0, 120); }
      });
      var p = typeof s.getProfileService === 'function' ? s.getProfileService() : null;
      if (!p) return out;
      var names = [];
      var cur = p;
      for (var depth = 0; cur && depth < 3; depth++, cur = Object.getPrototypeOf(cur)) {
        Object.getOwnPropertyNames(cur).forEach(function (n) {
          if (/avatar|face|header|portrait|modify|set.*(base|profile|info)|upload/i.test(n) && names.indexOf(n) < 0) names.push(n);
        });
      }
      var info = {};
      names.slice(0, 100).forEach(function (n) { try { info[n] = { arity: typeof p[n] === 'function' ? p[n].length : -1, kind: typeof p[n] }; } catch (e) {} });
      out.profile = info;
      out.functionSources = {};
      ['setHeader', 'modifySelfProfile'].forEach(function (n) { try { if (p && typeof p[n] === 'function') out.functionSources['profile.' + n] = Function.prototype.toString.call(p[n]).slice(0, 1000); } catch (e) {} });
      ['getRichMediaService', 'getBdhUploadService'].forEach(function (g) {
        try {
          var svc = typeof s[g] === 'function' ? s[g]() : null;
          if (!svc) return;
          ['onlyUploadFile', 'uploadRMFileWithoutMsg', 'uploadFile'].forEach(function (n) { try { if (typeof svc[n] === 'function') out.functionSources[g + '.' + n] = Function.prototype.toString.call(svc[n]).slice(0, 1000); } catch (e) {} });
        } catch (e) {}
      });
      return out;
    },
    qzoneCookies: function (domain) {
      var rq = __rq;
      var electron = null;
      try { electron = rq('electron'); } catch (e) {}
      var base = electron && electron.session;
      if (!base || !base.defaultSession) throw new Error('electron cookie store unavailable');
      var urls = ['https://qzone.qq.com', 'https://user.qzone.qq.com', 'https://h5.qzone.qq.com', 'https://ssl.ptlogin2.qq.com'];
      var targetDomain = String(domain || '').trim();
      if (targetDomain && /^[a-zA-Z0-9.-]+$/.test(targetDomain)) {
        var extraUrl = 'https://' + targetDomain;
        if (urls.indexOf(extraUrl) < 0) urls.unshift(extraUrl);
      }
      var stores = [base.defaultSession];
      // QQ NT commonly keeps login cookies in a persistent partition instead
      // of Electron defaultSession. Probe known partition names and merge only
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
    qzonePSkey: function (domain) {
      var targetDomain = String(domain || '').trim() || 'qzone.qq.com';
      var s = sess();
      if (!s || typeof s.getTipOffService !== 'function') throw new Error('tip-off service unavailable');
      var svc = s.getTipOffService();
      if (!svc || typeof svc.getPskey !== 'function') throw new Error('pskey unavailable');
      var r = svc.getPskey([targetDomain], true);
      var pick = function (v) {
        var m = v && (v.domainPskeyMap || v.pskeyMap || v);
        if (!m) return '';
        var x = (typeof m.get === 'function') ? m.get(targetDomain) : m[targetDomain];
        return String(x || '');
      };
      return r && typeof r.then === 'function' ? r.then(pick) : pick(r);
    },
    // --- messages -----------------------------------------------------------
    sendMsg: function (chatType, peerUid, elements) {
      // "0" is required on cold-started clients: an empty msgId answers result=5
      // (verified both ways), while "0" lets QQ assign the id normally.
  return msgs().sendMsg('0', peer(chatType, peerUid), elements || [], new Map());
    },
    // sendMsgById is the same call with an explicit first argument, used to test
    // whether the empty-msgId form is what the server rejects.
    sendMsgById: function (msgId, chatType, peerUid, elements) {
      return msgs().sendMsg(msgId, peer(chatType, peerUid), elements || [], new Map());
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

    sendNudge: function (chatType, peerUid, targetUid) {
      return msgs().sendNudge(peer(chatType, peerUid), targetUid, 1);
    },
    recentMsgs: function (chatType, peerUid, count) {
      var m = msgs();
      var p = peer(chatType, peerUid);
      var n = count || 5;
      // getMsgsIncludeSelf's second argument is a message id, not a seq: passing
      // an empty string makes it answer with a single record. The latest-N read
      // is getAioFirstViewLatestMsgs, which is what a history page wants.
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
    buddyNick: function (uid) {
      return sess().getBuddyService().getBuddyNick(uid);
    },
    buddyRemark: function (uid) {
      return sess().getBuddyService().getBuddyRemark(uid);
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
    selfDiag: function () {
      var out = { ok: false, methods: [], err: '' };
      try {
        var sess = globalThis.__bf_sess;
        if (!sess) { out.err = 'no session'; return out; }
        var svc = null;
        var getters = ['getProfileService', 'getCoreService', 'getBuddyService', 'getAccountService'];
        out.services = [];
        getters.forEach(function (g) {
          if (typeof sess[g] !== 'function') return;
          var v = null;
          try { v = sess[g](); } catch (e) { out.services.push(g + ':err'); return; }
          if (!v) { out.services.push(g + ':null'); return; }
          out.services.push(g + ':obj');
          var names = [];
          for (var k in v) { if (typeof v[k] === 'function') names.push(k); }
          var proto = Object.getPrototypeOf(v);
          if (proto) { Object.getOwnPropertyNames(proto).forEach(function (n) { if (names.indexOf(n) < 0 && typeof v[n] === 'function') names.push(n); }); }
          out.methods.push(g + ' => ' + names.slice(0, 40).join(','));
          if (!svc && v) svc = v;
        });
        out.ok = true;
        // Try the most likely self lookups once, whatever service answered.
        out.tries = [];
        getters.forEach(function (g) {
          if (typeof sess[g] !== 'function') return;
          var v = null;
          try { v = sess[g](); } catch (e) { return; }
          if (!v) return;
          ['getSelfInfo', 'getSelfInfoForUid', 'getSelfProfile', 'getSelfAccount'].forEach(function (m) {
            if (typeof v[m] !== 'function') return;
            try {
              var r = v[m](globalThis.__bf_selfUin ? String(globalThis.__bf_selfUin) : '');
              out.tries.push(g + '.' + m + '=' + ser(r).slice(0, 200));
            } catch (e) {
              out.tries.push(g + '.' + m + '!err=' + String(e).slice(0, 80));
            }
          });
        });
      } catch (e) { out.err = String(e).slice(0, 200); }
      return out;
    },
    loginSessions: function () {
      var out = { ok: false, ids: [], err: '' };
      try {
        var path = globalThis.__bf_wrapper_path || globalThis.__bf_major_path;
        var w = __rq(path);
        if (!w && globalThis.__bf_major_path) w = __rq(globalThis.__bf_major_path);
        if (!w) { out.err = 'no wrapper'; return out; }
        var cls = w.NodeIQQNTWrapperSession;
        if (!cls) { out.err = 'no NodeIQQNTWrapperSession'; return out; }
        out.clsKeys = Object.getOwnPropertyNames(cls).slice(0, 20);
        var f = cls.getSessionIdList;
        if (typeof f === 'function') {
          var r = f();
          if (r && typeof r.then === 'function') {
            r.then(function (v) {
              try { LOGIN.sessionIds = ser(v).slice(0, 400); } catch (e) { }
            }, function (e) {
              LOGIN.sessionIds = 'err:' + String(e).slice(0, 200);
            });
            out.async = true; out.ok = true;
          } else {
            out.ids = ser(r).slice(0, 400); out.ok = true;
          }
        } else {
          out.err = 'getSessionIdList missing';
        }
        try {
          if (typeof cls.getSessionIdList === 'function') {
            var sr = cls.getSessionIdList();
            if (sr && typeof sr.then === 'function') {
              sr.then(function (m) {
                var arr = [];
                try { if (m && typeof m.forEach === 'function') { m.forEach(function (v, k) { arr.push(String(k)); }); } } catch (e) {}
                LOGIN.r.sids = arr.join(',');
              }, function (e) { LOGIN.r.sidsErr = String(e && e.message || e).slice(0, 100); });
            } else { LOGIN.r.sids = ser(sr).slice(0, 200); }
          } else { LOGIN.r.sids = 'missing'; }
        } catch (e) { LOGIN.r.sidsErr = String(e && e.message || e).slice(0, 100); }
        // Probe each plausible id once so the answer is concrete.
        var probes = {};
        ['nt_1', 'nt_2', 'nt_0', '1'].forEach(function (id) {
          try {
            var s = cls.getNTWrapperSession ? cls.getNTWrapperSession(id) : null;
            probes[id] = s ? 'session' : 'null';
          } catch (e) { probes[id] = 'throw:' + String(e).slice(0, 60); }
        });
        out.probes = probes;
        try {
          var eng = w.NodeIQQNTWrapperEngine && w.NodeIQQNTWrapperEngine.get && w.NodeIQQNTWrapperEngine.get();
          if (eng && eng.getSessionIdList) {
            var er = eng.getSessionIdList();
            out.engineIds = er && typeof er.then === 'function' ? 'async' : ser(er).slice(0, 300);
          }
        } catch (e) { out.engineErr = String(e).slice(0, 120); }
      } catch (e) { out.err = String(e).slice(0, 200); }
      return out;
    },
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
    loginDiag: function () {
      var out = { wrapper: '', hasLoginClass: false, loginClassMethods: [], engineMethods: [], tries: LOGIN.tries, status: LOGIN.status };
      try {
        var fw = findWrapper(false);
        out.wrapper = fw.from || 'not.found';
        var wm = fw.mod;
        if (wm) {
          out.hasLoginClass = !!wm.NodeIKernelLoginService;
          out.exports = Object.getOwnPropertyNames(wm).slice(0, 20);
          if (wm.NodeIKernelLoginService) out.loginClassMethods = methodNames(wm.NodeIKernelLoginService.prototype, 40);
          try {
            var eng = wm.NodeIQQNTWrapperEngine && wm.NodeIQQNTWrapperEngine.get && wm.NodeIQQNTWrapperEngine.get();
            if (eng) out.engineMethods = methodNames(eng, 40);
          } catch (e) { }
        }
      } catch (e) { out.err = String(e).slice(0, 200); }
      return out;
    },

    // addRetest re-registers the message listener: after a client restart the
    // object installed at bootstrap can stop receiving callbacks even though
    // addKernelMsgListener still answers 15. Re-adding a fresh object fixes it.
    addRetest: function () {
      var svc = msgs();
      if (!svc || typeof svc.addKernelMsgListener !== 'function') return { re: -2 };
      var L2 = {};
      var names = {{listenerNames}};
      for (var i = 0; i < names.length; i++) {
        (function (nm) {
          L2[nm] = function () {
            try { globalThis.__bf_push(nm, [].slice.call(arguments)); } catch (e) { }
          };
        })(names[i]);
      }
      var r = svc.addKernelMsgListener(L2);
      globalThis.__bf_listener = L2;
      return { re: String(r) };
    }
  };

  globalThis.__bf_call = function (name, args) {
    var fn = API[name];
    if (!fn) throw new Error('unknown api: ' + name);
    return fn.apply(null, args || []);
  };

  // --- event delivery -------------------------------------------------------
  // HTTP push with the file as fallback, so a dead receiver loses nothing.
  var logFd = -1;
  try { logFd = fs.openSync(LOG_PATH, 'a'); } catch (e) { logFd = -1; }

  function appendLine(line) {
    try {
      if (logFd >= 0) fs.writeSync(logFd, line);
      else fs.appendFileSync(LOG_PATH, line);
    } catch (e) { }
  }

  globalThis.__bf_push = function (name, args) {
    var line = name + '\t' + ser(args) + '\n';
    // Always append to the file first: the runtime tails it, so a lost HTTP
    // push still reaches the projector exactly once (ids deduplicate).
    appendLine(line);
    var req = null;
    try {
      req = http.request({
        host: '127.0.0.1', port: EVENT_PORT, path: '/event', method: 'POST',
        headers: { 'content-type': 'text/plain', 'content-length': Buffer.byteLength(line) }
      });
      req.end(line);
    } catch (e) { }
  };

  // --- call server ----------------------------------------------------------
  if (!globalThis.__bf_srv) {
    var srv = http.createServer(function (req, res) {
      if (req.method !== 'POST' || req.url !== '/call') {
        res.statusCode = 404;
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
          if (v && typeof v.then === 'function') {
            v.then(function (r) { out.ok = true; out.json = ser(r); res.end(JSON.stringify(out)); },
              function (e) { out.err = String(e).slice(0, 300); res.end(JSON.stringify(out)); });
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

  return 'bridge ok';
})()
