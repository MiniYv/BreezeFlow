package main

// grabsession.go — actively grabs QQ's NT wrapper session
// (NodeIQQNTWrapperSession) and its message service, and stores them as pinned
// napi references for the atoms to read.
//
// The C shell's passive detour captures g_session_ref only when it sees
// getNTWrapperSession run, so an injection that lands after session creation
// misses it and every session-dependent atom (all 83) fails. This file instead
// drives the same lookup goq's __bf_grab used: require wrapper.node, read
// NodeIQQNTWrapperSession.getNTWrapperSession('nt_1'..'nt_5') (falling back to
// .get()), then getMsgService(). Every value the bridge returns is already a
// pinned napi reference (the C side pins get_named_property/call_function
// results), so the session and msgs words stay valid across submits and handle
// scopes once stored.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// grabRetryInterval matches goq's setInterval retry cadence.
	grabRetryInterval = time.Second
	// grabMaxTries matches listenerMaxTries (goq's 120-attempt window).
	grabMaxTries = 120
	// loginGateWait bounds how long the grab waits for a login identity before
	// probing anyway. Probing before login creates/selects a starter shell.
	loginGateWait = 90 * time.Second
)

// errGrabPending marks a grabbedSession() read that raced the background grab.
var errGrabPending = fmt.Errorf("goq: session grab not complete")

// grabState holds the actively-grabbed session and msgs refs. Both are pinned
// napi references handed back by the bridge, so they survive any handle-scope
// close. The mutex guards the store so the grab goroutine and a future reader
// never observe a half-written pair.
var grabState = struct {
	mu   sync.Mutex
	sess NapiValue
	msgs NapiValue
	err  error
	done bool
}{}

// grabbedSession returns the actively-grabbed (session, msgs) pinned refs. It
// reports errGrabPending until the background grab finishes, or the grab's own
// error once it gives up.
func grabbedSession() (NapiValue, NapiValue, error) {
	grabState.mu.Lock()
	defer grabState.mu.Unlock()
	if !grabState.done {
		return 0, 0, errGrabPending
	}
	return grabState.sess, grabState.msgs, grabState.err
}

// setGrabbedSession publishes one grab outcome.
func setGrabbedSession(sess, msgs NapiValue, err error) {
	protectRef(sess)
	protectRef(msgs)
	grabState.mu.Lock()
	grabState.sess = sess
	grabState.msgs = msgs
	grabState.err = err
	grabState.done = true
	grabState.mu.Unlock()
}

// startGrabSession runs the grab on a background goroutine so boot never blocks
// on a service that has not appeared yet. It retries once a second and stops on
// the first success, mirroring goq's timer-driven __bf_grab re-invocation.
func startGrabSession(eng *Engine) {
	go func() {
		diagLog("grabSession start")
		var lastErr error
		start := time.Now()
		lastGateLog := time.Time{}
		published := false
		attempt := 0
		for attempt < grabMaxTries {
			// Wait for a login identity before probing: getNTWrapperSession
			// during kernel startup answers a starter shell whose msg service
			// exists but whose group/buddy services throw.
			if time.Since(start) < loginGateWait && !loggedInGlobal(eng) {
				if time.Since(lastGateLog) >= 10*time.Second {
					diagLog(fmt.Sprintf("grabSession waiting for login elapsed=%s", time.Since(start).Round(time.Second)))
					lastGateLog = time.Now()
				}
				time.Sleep(grabRetryInterval)
				continue
			}
			attempt++
			sess, msgs, full, err := tryGrabSession(eng)
			if err == nil {
				if full {
					setGrabbedSession(sess, msgs, nil)
					eng.ResetSession()
					diagLog(fmt.Sprintf("grabSession ok tries=%d sess=%d msgs=%d tick=%d", attempt, uintptr(sess), uintptr(msgs), tickCount()))
					go monitorGrabbedSession(eng)
					return
				}
				// Basic-only session: publish once so message listeners work,
				// but keep looking for the fully wired session.
				if !published {
					published = true
					setGrabbedSession(sess, msgs, nil)
					eng.ResetSession()
					diagLog(fmt.Sprintf("grabSession provisional tries=%d sess=%d msgs=%d tick=%d", attempt, uintptr(sess), uintptr(msgs), tickCount()))
				} else {
					release(sess)
					release(msgs)
				}
			} else {
				lastErr = err
				if attempt == 1 || attempt%10 == 0 {
					diagLog(fmt.Sprintf("grabSession try=%d err=%v", attempt, err))
				}
			}
			time.Sleep(grabRetryInterval)
		}
		if !published {
			setGrabbedSession(0, 0, lastErr)
		}
		diagLog(fmt.Sprintf("grabSession exhausted after %d tries published=%v err=%v", grabMaxTries, published, lastErr))
	}()
}

// monitorGrabbedSession re-validates the published session while running. A
// session that passed the group probe can go stale when QQ replaces its
// internals after login; on degradation it re-grabs (which runs the discovery
// scan) and republishes the best candidate found.
func monitorGrabbedSession(eng *Engine) {
	for {
		time.Sleep(60 * time.Second)
		sess, _, err := grabbedSession()
		if err == nil && sess != 0 {
			if ok, _ := sessionReady(eng, sess); ok {
				continue
			}
			diagLog("monitor: grabbed session degraded, re-grabbing")
		}
		fresh, msgs, full, ferr := tryGrabSession(eng)
		if ferr != nil {
			diagLog(fmt.Sprintf("monitor: re-grab failed err=%v (backoff 60s)", ferr))
			continue
		}
		setGrabbedSession(fresh, msgs, nil)
		eng.ResetSession()
		diagLog(fmt.Sprintf("monitor: re-grab published sess=%d msgs=%d full=%v", uintptr(fresh), uintptr(msgs), full))
	}
}

// loggedInGlobal reports whether QQ has published a login identity. A session
// wrapper obtained before login is a shell: getMsgService answers, but
// getGroupService/getBuddyService throw "Cannot convert undefined".
func loggedInGlobal(eng *Engine) bool {
	g, err := eng.GetGlobal()
	if err != nil {
		return false
	}
	defer release(g)
	auth, err := eng.GetNamedProperty(g, "authData")
	if err != nil || auth == 0 {
		release(auth)
		return false
	}
	defer release(auth)
	for _, name := range []string{"uin", "Uin", "uinStr"} {
		v, err := eng.GetNamedProperty(auth, name)
		if err != nil || v == 0 {
			release(v)
			continue
		}
		s, rerr := eng.ReadString(v)
		release(v)
		if rerr == nil && s != "" {
			return true
		}
	}
	return false
}

// tryGrabSession runs one full grab chain. It returns the pinned session and
// msgs refs, or a wrapped error naming the stage that failed.
// startupSession is the pinned result of NodeIQQNTStartupSessionWrapper.create.
// bridge.js called create() before getNTWrapperSession on every attach; without
// it getNTWrapperSession answers a starter shell whose services throw.
var (
	startupMu        sync.Mutex
	startupSession   NapiValue
	startupFromFound bool
	lastDiscover     time.Time
)

// ensureStartupSession calls NodeIQQNTStartupSessionWrapper.create() once. The
// result is the startup session wrapper instance (create() is static); its
// getSessionIdList() lists the NT session ids QQ actually created. A short
// settle pause lets the session registry update before the first lookup.
func ensureStartupSession(eng *Engine, wrapper NapiValue, fromFound bool) {
	startupMu.Lock()
	defer startupMu.Unlock()
	if startupSession != 0 {
		if fromFound && !startupFromFound {
			// We were using a wrapper module we loaded ourselves; switch to the
			// copy QQ already loaded and recreate its startup wrapper.
			release(startupSession)
			startupSession = 0
			startupFromFound = true
		} else {
			return
		}
	} else if fromFound {
		startupFromFound = true
	}
	sw, err := eng.GetNamedProperty(wrapper, "NodeIQQNTStartupSessionWrapper")
	if err != nil || sw == 0 {
		release(sw)
		diagLog(fmt.Sprintf("startupSession wrapper missing err=%v", err))
		return
	}
	createFn, err := eng.GetNamedProperty(sw, "create")
	if err != nil || createFn == 0 || !isFunctionValue(eng, createFn) {
		release(createFn)
		diagLog(fmt.Sprintf("startupSession create missing err=%v", err))
		release(sw)
		return
	}
	res, err := eng.CallFunction(sw, createFn, nil)
	release(createFn)
	if err != nil || res == 0 {
		release(res)
		diagLog(fmt.Sprintf("startupSession create failed err=%v", err))
		release(sw)
		return
	}
	startupSession = res
	protectRef(res)
	diagLog(fmt.Sprintf("startupSession create ok ref=%d tag=%s promise=%v", uintptr(res), objectTag(eng, res), isPromiseValue(eng, res)))
	// create() returns the wrapper instance; probe its methods so a missing
	// class-level method is distinguishable from an instance method.
	for _, name := range []string{"start", "stop", "getSessionIdList"} {
		v, perr := eng.GetNamedProperty(startupSession, name)
		tag := ""
		if perr == nil && v != 0 {
			tag = objectTag(eng, v)
		}
		diagLog(fmt.Sprintf("startupSession prop %s err=%v tag=%s", name, perr, tag))
		release(v)
	}
	// QQ's own bridge calls sessionCreator.start() after login; a startup
	// wrapper we created ourselves is not started by QQ, so its NT session
	// answers getMsgService nullish until we start it.
	startStartup(eng, startupSession)
	diagDump(eng, "startupSession", startupSession)
	release(sw)
	time.Sleep(200 * time.Millisecond)
}

// startStartupSession calls startupSession.start() and logs its result value.
// Called once after create and again on every failed grab attempt: a start
// issued before QQ finished logging in leaves the session with no services.
func startStartupSession(eng *Engine) {
	startupMu.Lock()
	ss := startupSession
	startupMu.Unlock()
	startStartup(eng, ss)
}

// startStartup calls start() on the given startup wrapper ref.
func startStartup(eng *Engine, ss NapiValue) {
	if ss == 0 {
		return
	}
	fn, err := eng.GetNamedProperty(ss, "start")
	if err != nil || fn == 0 || !isFunctionValue(eng, fn) {
		release(fn)
		diagLog(fmt.Sprintf("startupSession start unavailable err=%v", err))
		return
	}
	defer release(fn)
	r, rerr := eng.CallFunction(ss, fn, nil)
	val := ""
	if rerr == nil && r != 0 {
		if n, nerr := eng.ReadInt32(r); nerr == nil {
			val = fmt.Sprintf("int=%d", n)
		} else if s, serr := eng.ReadString(r); serr == nil {
			val = fmt.Sprintf("str=%q", truncateRunes(s, 80))
		}
	}
	diagLog(fmt.Sprintf("startupSession start err=%v %s tag=%s", rerr, val, objectTag(eng, r)))
	release(r)
}

// evalJS runs a JS function body via the global Function constructor and returns
// its string result. Used only for bounded, read-only session discovery.
func evalJS(eng *Engine, body string) (string, error) {
	g, err := eng.GetGlobal()
	if err != nil {
		return "", err
	}
	defer release(g)
	ctor, err := eng.GetNamedProperty(g, "Function")
	if err != nil || ctor == 0 {
		release(ctor)
		return "", fmt.Errorf("Function: %v", err)
	}
	defer release(ctor)
	src, err := eng.String(body)
	if err != nil {
		return "", err
	}
	defer release(src)
	fnVal, err := eng.CallFunction(ctor, ctor, []NapiValue{src})
	if err != nil || fnVal == 0 {
		release(fnVal)
		return "", fmt.Errorf("Function body: %v", err)
	}
	defer release(fnVal)
	res, err := eng.CallFunction(g, fnVal, nil)
	if err != nil || res == 0 {
		release(res)
		return "", fmt.Errorf("Function call: %v", err)
	}
	defer release(res)
	return eng.ReadString(res)
}

// discoverJS scans globalThis and the require cache for objects that expose
// getMsgService (the QQ session shape), stashes them on __goqProbe, and returns
// a JSON summary for the log.
const discoverJS = `return (function(){
var out=[]; var objs=[]; var seen=[];
function isSess(o){ try{ return o && (typeof o==='object'||typeof o==='function') && typeof o.getMsgService==='function'; }catch(e){ return false; } }
function add(o,p){ try{
  if(!o||(typeof o!=='object'&&typeof o!=='function')) return;
  if(seen.indexOf(o)>=0) return; seen.push(o);
  if(isSess(o)&&objs.length<12){ objs.push(o); out.push({p:p, group:(function(){try{return typeof o.getGroupService;}catch(e){return 'err';}})(), keys:(function(){try{return Object.keys(o).slice(0,8);}catch(e){return [];}})()}); }
}catch(e){} }
var gk=[]; try{ gk=Object.keys(globalThis); }catch(e){}
for(var i=0;i<gk.length;i++){ var k=gk[i]; var v=null; try{ v=globalThis[k]; }catch(e){ continue; } if(v&&(typeof v==='object'||typeof v==='function')) add(v,'g.'+k); }
try{
  var req=(process.mainModule&&process.mainModule.require)?process.mainModule.require:(typeof require==='function'?require:null);
  var cache=req&&req.cache;
  if(cache){
    var ck=Object.keys(cache); out.push({cacheCount:ck.length});
    for(var ci=0;ci<ck.length&&ci<800;ci++){
      var p=ck[ci];
      if(!/major\.node|wrapper\.node|app\.asar|background|main/i.test(p)) continue;
      var ex=null; try{ ex=cache[p].exports; }catch(e){ continue; }
      if(!ex||(typeof ex!=='object'&&typeof ex!=='function')) continue;
      var ek=[]; try{ ek=Object.keys(ex); }catch(e){}
      out.push({m:p.slice(-80), n:ek.length, keys:ek.slice(0,20)});
      add(ex,'m:'+p);
      for(var j=0;j<ek.length;j++){ var ev=null; try{ ev=ex[ek[j]]; }catch(e){ continue; } if(ev&&(typeof ev==='object'||typeof ev==='function')) add(ev,'m:'+p+'.'+ek[j]); }
    }
  }
}catch(e){ out.push({err:String(e).slice(0,120)}); }
globalThis.__goqProbe=objs;
return JSON.stringify(out);
})()`

// discoverSessionObjects runs discoverJS, logs its summary, and returns the
// objects it stashed on __goqProbe as pinned refs.
func discoverSessionObjects(eng *Engine) []NapiValue {
	summary, err := evalJS(eng, discoverJS)
	if err != nil {
		diagLog(fmt.Sprintf("discoverJS err=%v", err))
		return nil
	}
	diagLog(fmt.Sprintf("discoverJS summary=%s", truncateRunes(summary, 1200)))
	g, err := eng.GetGlobal()
	if err != nil {
		return nil
	}
	defer release(g)
	probe, err := eng.GetNamedProperty(g, "__goqProbe")
	if err != nil || probe == 0 {
		release(probe)
		return nil
	}
	defer release(probe)
	n, nerr := arrayLength(eng, probe)
	if nerr != nil || n <= 0 || n > 12 {
		return nil
	}
	objs := make([]NapiValue, 0, int(n))
	for i := 0; i < int(n); i++ {
		v, verr := eng.GetNamedProperty(probe, strconv.Itoa(i))
		if verr != nil || v == 0 {
			release(v)
			continue
		}
		objs = append(objs, v)
	}
	return objs
}

// findWrapperJS walks QQ's own module tree (process.mainModule children and
// require.cache) for the wrapper.node exports QQ actually loaded. A second
// require() of wrapper.node creates an independent session registry, so the
// live session must come from this same module instance.
const findWrapperJS = `return (function(){
var out=[]; var found=null; var seen=[];
function looks(ex){ try{ return !!(ex&&(ex.NodeIQQNTWrapperEngine||ex.NodeIQQNTWrapperSession)); }catch(e){ return false; } }
try{
  var m=process.mainModule; out.push({main:!!m});
  try{ out.push({rp:String(process.resourcesPath), exe:String(process.execPath), argv0:String(process.argv&&process.argv[0]), xdg:String(process.env&&process.env.XDG_CONFIG_HOME)}); }catch(e){}
  try{ var os=require('os'); out.push({home:os.homedir()}); }catch(e){}
  function walk(mod,d){ try{
    if(!mod||d>5||seen.indexOf(mod)>=0) return; seen.push(mod);
    var ex=null; try{ ex=mod.exports; }catch(e){}
    if(looks(ex)){ var ek=[]; try{ek=Object.keys(ex).slice(0,30);}catch(e){} out.push({f:String(mod.filename||mod.id).slice(-100), keys:ek}); if(!found) found=ex; return; }
    var ch=mod.children||[]; for(var i=0;i<ch.length;i++) walk(ch[i],d+1);
  }catch(e){} }
  walk(m,0);
  try{
    // mainModule.require is absent in some Electron builds; fall back to the
    // global require so the cache scan still runs.
    var rq=(m&&m.require)||(typeof require==='function'?require:null);
    var cache=rq&&rq.cache;
    if(cache){ var ks=Object.keys(cache); out.push({cache:ks.length});
      for(var i=0;i<ks.length&&i<800;i++){ var mm=null; try{ mm=cache[ks[i]]; }catch(e){ continue; } if(!mm) continue;
        var ex2=null; try{ ex2=mm.exports; }catch(e){}
        if(looks(ex2)){ out.push({c:ks[i].slice(-100)}); if(!found) found=ex2; }
      }
    } else { out.push({cache:0}); }
  }catch(e){ out.push({ce:String(e).slice(0,60)}); }
}catch(e){ out.push({err:String(e).slice(0,80)}); }
globalThis.__goqWrapperFound=found;
return JSON.stringify({found:!!found, out:out});
})()`

// findLoadedWrapper runs findWrapperJS and returns QQ's loaded wrapper exports
// as a pinned ref, or 0 when the module tree is not reachable from here.
func findLoadedWrapper(eng *Engine) NapiValue {
	summary, err := evalJS(eng, findWrapperJS)
	if err != nil {
		diagLog(fmt.Sprintf("findWrapper err=%v", err))
		return 0
	}
	diagLog(fmt.Sprintf("findWrapper summary=%s", truncateRunes(summary, 1600)))
	g, err := eng.GetGlobal()
	if err != nil {
		return 0
	}
	defer release(g)
	v, err := eng.GetNamedProperty(g, "__goqWrapperFound")
	if err != nil || v == 0 || isNullishValue(eng, v) {
		release(v)
		return 0
	}
	return v
}

// diagDump logs the enumerable fields of v through the C shell's __bf_ser.
func diagDump(eng *Engine, label string, v NapiValue) {
	g, err := eng.GetGlobal()
	if err != nil {
		return
	}
	defer release(g)
	ser, err := eng.GetNamedProperty(g, "__bf_ser")
	if err != nil || ser == 0 {
		release(ser)
		return
	}
	defer release(ser)
	r, err := eng.CallFunction(ser, ser, []NapiValue{v})
	if err != nil || r == 0 {
		release(r)
		diagLog(fmt.Sprintf("%s dump err=%v", label, err))
		return
	}
	defer release(r)
	s, err := eng.ReadString(r)
	if err != nil {
		return
	}
	diagLog(fmt.Sprintf("%s dump=%s", label, truncateRunes(s, 400)))
}

// jsQueueSetup installs the JS-side listener plumbing: callbacks serialize
// their arguments into globalThis.__goqJSQ instead of entering the C napi
// callback, because QQ's synchronous listener dispatch during getGroupList
// breaks on native napi function objects.
const jsQueueSetup = `return (function(){
 if(!globalThis.__goqJSQ) globalThis.__goqJSQ=[];
 if(!globalThis.__goqJSPush) globalThis.__goqJSPush=function(name,args){
   var out=null;
   try{
     if(name==='onGroupListUpdate'&&args&&args.length>1&&Array.isArray(args[1])){
       var gl=args[1]; var pl=[];
       for(var gi=0;gi<gl.length&&gi<2000;gi++){ try{ pl.push(__goqPickGroupEntry(gl[gi])); }catch(e){} }
       out=JSON.stringify({name:name,args:[args[0],pl]});
       var q0=globalThis.__goqJSQ; q0.push(out); if(q0.length>32) q0.shift();
       return undefined;
     }
     var seen=[];
     out=JSON.stringify({name:name,args:args},function(k,v){
       if(typeof v==='function') return undefined;
       if(k==='__proto__'||k==='constructor') return undefined;
       if(v&&typeof v==='object'){ if(seen.indexOf(v)>=0) return undefined; seen.push(v); if(seen.length>4000) return undefined; }
       return v;
     });
   }catch(e){ out=JSON.stringify({name:name,args:[],err:String(e).slice(0,120)}); }
   var q=globalThis.__goqJSQ; q.push(out); if(q.length>32) q.shift();
 };
 if(!globalThis.__goqJSListener) globalThis.__goqJSListener=function(method){
   return function(){ try{ globalThis.__goqJSPush(method, Array.prototype.slice.call(arguments)); }catch(e){} return undefined; };
 };
 if(!globalThis.__goqJSQueueDrain) globalThis.__goqJSQueueDrain=function(){ try{ return JSON.stringify(globalThis.__goqJSQ?globalThis.__goqJSQ.splice(0):[]); }catch(e){ return "[]"; } };
 if(!globalThis.__goqJSQueueClear) globalThis.__goqJSQueueClear=function(){ try{ if(globalThis.__goqJSQ) globalThis.__goqJSQ.length=0; }catch(e){} return "1"; };
 if(!globalThis.__goqNoop) globalThis.__goqNoop=function(){};
 if(!globalThis.__goqMapToJSON) globalThis.__goqMapToJSON=function(m){
   var o={};
   try{ if(m && typeof m.forEach==='function'){ m.forEach(function(v,k){ o[String(k)]=String(v); }); } }catch(e){ return ''; }
   try{ return JSON.stringify(o); }catch(e){ return ''; }
 };
 if(!globalThis.__goqObjQueue) globalThis.__goqObjQueue=[];
 if(!globalThis.__goqObjListenerFactory) globalThis.__goqObjListenerFactory=function(method){
   var o={};
   o[method]=function(){
     try{
       while(globalThis.__goqObjQueue.length>=8) globalThis.__goqObjQueue.shift();
       globalThis.__goqObjQueue.push({m:method, a:Array.prototype.slice.call(arguments)});
     }catch(e){}
     return undefined;
   };
   return o;
 };
 if(!globalThis.__goqObjQueuePop) globalThis.__goqObjQueuePop=function(){
   try{
     if(globalThis.__goqObjQueue.length===0) return "";
     var e=globalThis.__goqObjQueue.shift();
     globalThis.__goqObjLast=e;
     return e.m+":"+e.a.length;
   }catch(e){ return ""; }
 };
 if(!globalThis.__goqMemberInfoBatch) globalThis.__goqMemberInfoBatch=function(svc, groupCode, uids){
   function s(x){ if(x===undefined||x===null) return ''; return String(x); }
   function n(x){ var v=Number(x); return isFinite(v)?v:0; }
   function b(x){ return x===true||x===1||x==='1'||x==='true'; }
   function qqLv(q){ if(!q) return 0; if(typeof q==='number') return isFinite(q)?q:0; return (n(q.penguinNum)||0)*256+(n(q.crownNum)||0)*64+(n(q.sunNum)||0)*16+(n(q.moonNum)||0)*4+(n(q.starNum)||0); }
   function ageY(rt){ if(!rt) return 0; var d=new Date(rt*1000); var now=new Date(); if(isNaN(d.getTime())||d>now) return 0; var y=now.getUTCFullYear()-d.getUTCFullYear(); var t=new Date(d.getTime()); t.setUTCFullYear(now.getUTCFullYear()); return y-(t>now?1:0); }
   function pick(info, uid){
     info=info||{};
     var o={uid:s(info.uid)||uid, uin:s(info.uin),
       nick:s(info.nick||info.nickName||info.nickname),
       cardName:s(info.cardName), remark:s(info.remark||info.autoRemark),
       qid:s(info.qid), sex:s(info.sex), age:n(info.age),
       memberLevel:n(info.memberLevel!==undefined?info.memberLevel:info.memberRealLevel), joinTime:n(info.joinTime),
       lastSpeakTime:n(info.lastSpeakTime), role:n(info.role),
       shutUpTime:n(info.shutUpTime),
       qqLevel:qqLv(info.qqLevel||info.qqlevel),
       isRobot:b(info.isRobot!==undefined?info.isRobot:info.is_robot),
       qage:info.qage!==undefined?n(info.qage):ageY(info.regTime||info.reg_time),
       specialTitle:s(info.specialTitle||info.memberSpecialTitle),
       specialTitleExpireTime:n(info.specialTitleExpireTime),
       isSpecialShielded:b(info.isSpecialShielded),
       country:s(info.country), province:s(info.province), city:s(info.city)};
     return o;
   }
   function collect(uid, r){
     try{ if(r && typeof r==='object' && r.memberInfo){ return pick(r.memberInfo, uid); } }catch(e){}
     return null;
   }
   var out=[]; var pending=[];
   try{
     for(var i=0;i<uids.length;i++){
       var uid=String(uids[i]); var r=null;
       try{ r=svc.getMemberInfoCache(groupCode, uid); }catch(e){ continue; }
       if(r && typeof r.then==='function'){ pending.push([uid, r]); continue; }
       var p=collect(uid, r); if(p) out.push(p);
     }
   }catch(e){}
   globalThis.__goqMemberBatchMode = (pending.length===0) ? ('sync:'+out.length) : ('async:'+pending.length+'+sync:'+out.length);
   if(pending.length===0){ globalThis.__goqMemberBatchResult=JSON.stringify(out); return "1"; }
   return Promise.all(pending.map(function(x){
     return Promise.resolve(x[1]).then(function(r){ return collect(x[0], r); }).catch(function(){ return null; });
   })).then(function(rest){
     for(var j=0;j<rest.length;j++){ if(rest[j]) out.push(rest[j]); }
     globalThis.__goqMemberBatchResult=JSON.stringify(out);
     return "1";
   });
 };
 if(!globalThis.__goqPickMember) globalThis.__goqPickMember=function(info){
   function s(x){ if(x===undefined||x===null) return ''; return String(x); }
   function n(x){ var v=Number(x); return isFinite(v)?v:0; }
   function b(x){ return x===true||x===1||x==='1'||x==='true'; }
   function qqLv(q){ if(!q) return 0; if(typeof q==='number') return isFinite(q)?q:0; return (n(q.penguinNum)||0)*256+(n(q.crownNum)||0)*64+(n(q.sunNum)||0)*16+(n(q.moonNum)||0)*4+(n(q.starNum)||0); }
   function ageY(rt){ if(!rt) return 0; var d=new Date(rt*1000); var now=new Date(); if(isNaN(d.getTime())||d>now) return 0; var y=now.getUTCFullYear()-d.getUTCFullYear(); var t=new Date(d.getTime()); t.setUTCFullYear(now.getUTCFullYear()); return y-(t>now?1:0); }
   try{
     return JSON.stringify({
       uid:s(info.uid), uin:s(info.uin),
       nick:s(info.nick||info.nickName||info.nickname),
       cardName:s(info.cardName), remark:s(info.remark||info.autoRemark),
       qid:s(info.qid), sex:s(info.sex), age:n(info.age),
       memberLevel:n(info.memberLevel!==undefined?info.memberLevel:info.memberRealLevel), joinTime:n(info.joinTime),
       lastSpeakTime:n(info.lastSpeakTime), role:n(info.role),
       shutUpTime:n(info.shutUpTime),
       qqLevel:qqLv(info.qqLevel||info.qqlevel),
       isRobot:b(info.isRobot!==undefined?info.isRobot:info.is_robot),
       qage:info.qage!==undefined?n(info.qage):ageY(info.regTime||info.reg_time),
       specialTitle:s(info.specialTitle||info.memberSpecialTitle),
       specialTitleExpireTime:n(info.specialTitleExpireTime),
       isSpecialShielded:b(info.isSpecialShielded),
       country:s(info.country), province:s(info.province), city:s(info.city)
     });
   }catch(e){ return ''; }
 };
 if(!globalThis.__goqPickProfile) globalThis.__goqPickProfile=function(v){
   function s(x){ if(x===undefined||x===null) return ''; return String(x); }
   function n(x){ var z=Number(x); return isFinite(z)?z:0; }
   function b(x){ return x===true||x===1||x==='1'||x==='true'; }
   function o(x){ return (x&&typeof x==='object')?x:{}; }
   function ico(x){ x=o(x); return {type:n(x.type),level:n(x.level),flag:n(x.flag),is_big:n(x.isBig),jump_url:s(x.jumpUrl),icon_url:s(x.iconUrl),deluxe_icon_url:s(x.deluxeIconUrl)}; }
   function icons(pi){ pi=o(pi); var op=[],cl=[]; var a=pi.openIconList||pi.open||[], c=pi.closeIconList||pi.closed||[]; for(var i=0;i<a.length&&i<64;i++){ op.push(ico(a[i])); } for(var j=0;j<c.length&&j<64;j++){ cl.push(ico(c[j])); } return {jump_url:s(pi.jumpUrl||pi.jump_url),open:op,closed:cl}; }
   function lv(q){ q=o(q); return {penguinNum:n(q.penguinNum),crownNum:n(q.crownNum),sunNum:n(q.sunNum),moonNum:n(q.moonNum),starNum:n(q.starNum)}; }
   try{
     var src=o(v);
     if(src.detail&&!src.baseInfo&&!src.coreInfo) src=o(src.detail);
     var simple=o(src.simpleInfo);
     if(!simple.coreInfo&&!simple.baseInfo) simple=src;
     var core=o(simple.coreInfo), base=o(simple.baseInfo), vas=o(simple.vasInfo), st=o(simple.status);
     var ce=o(src.commonExt);
     if(!ce.qqLevel&&!ce.regTime&&!ce.country) ce=o(simple.commonExt);
     var ql=o(src.qqLevel&&typeof src.qqLevel==='object'?src.qqLevel:simple.qqLevel);
     if(!ql.crownNum&&!ql.sunNum&&!ql.moonNum&&!ql.starNum&&!ql.penguinNum) ql=o(ce.qqLevel);
     return {
       uid:s(src.uid||core.uid), uin:s(src.uin||core.uin),
       coreInfo:{uid:s(core.uid),uin:s(core.uin),nick:s(core.nick||core.nickName),remark:s(core.remark||core.remarkName)},
       baseInfo:{qid:s(base.qid),longNick:s(base.longNick||base.long_nick),
         birthday_year:n(base.birthday_year||base.birthdayYear),
         birthday_month:n(base.birthday_month||base.birthdayMonth),
         birthday_day:n(base.birthday_day||base.birthdayDay),
         age:n(base.age),sex:n(base.sex),eMail:s(base.eMail||base.email),
         phoneNum:s(base.phoneNum||base.phone),categoryId:n(base.categoryId)},
       vasInfo:{vipFlag:b(vas.vipFlag),yearVipFlag:b(vas.yearVipFlag),svipFlag:b(vas.svipFlag),
         vipLevel:n(vas.vipLevel),privilegeIcon:icons(vas.privilegeIcon)},
       status:{status:n(st.status),extStatus:n(st.extStatus),batteryStatus:n(st.batteryStatus)},
       commonExt:{country:s(ce.country),province:s(ce.province),city:s(ce.city),regTime:n(ce.regTime),qqLevel:lv(ce.qqLevel)},
       qqLevel:lv(ql),
       loginDays:n(src.loginDays||src.login_days||ce.loginDays||ce.login_days)
     };
   }catch(e){ return {}; }
 };
 if(!globalThis.__goqPickProfileList) globalThis.__goqPickProfileList=function(arr){
   var out=[];
   try{ if(arr&&arr.length){ for(var i=0;i<arr.length;i++){ var e=arr[i]; out.push({key:e?String(e[0]):'',value:__goqPickProfile(e?e[1]:null)}); } } }catch(e){}
   return JSON.stringify(out);
 };
 if(!globalThis.__goqPickProfileOne) globalThis.__goqPickProfileOne=function(v){ try{ return JSON.stringify(__goqPickProfile(v)); }catch(e){ return ''; } };
 if(!globalThis.__goqPickBuddyFull) globalThis.__goqPickBuddyFull=function(v){
   function n(x){ var z=Number(x); return isFinite(z)?z:0; }
   var o={result:-1,errMsg:'',categories:[]};
   try{ o.result=v.result; }catch(e){}
   try{ o.errMsg=v.errMsg; }catch(e){}
   try{ var d=v.data||[]; for(var i=0;i<d.length;i++){ var c=d[i]; o.categories.push({id:c.categoryId,name:c.categroyName,count:n(c.categroyMbCount),sortId:c.categorySortId,onlineCount:c.onlineCount,uids:c.buddyUids||[]}); } }catch(e){}
   return JSON.stringify(o);
 };
 if(!globalThis.__goqPickBuddyList) globalThis.__goqPickBuddyList=function(v){
   function n(x){ var z=Number(x); return isFinite(z)?z:0; }
   function s(x){ if(x===undefined||x===null) return ''; return String(x); }
   var o={result:0,errMsg:'',categories:[],buddyUids:[]};
   try{
     var list=(v&&typeof v.length==='number')?v:((v&&v.data)||[]);
     for(var i=0;i<list.length;i++){
       var c=list[i]; if(!c) continue;
       var uids=c.buddyUids||[];
       if((!uids||uids.length===0)&&c.buddyList&&typeof c.buddyList.length==='number'){
         uids=[];
         for(var j=0;j<c.buddyList.length;j++){ var u=c.buddyList[j]; var uid=u?(u.uid||u.uin||String(u)):''; if(uid) uids.push(String(uid)); }
       }
       var arr=[]; for(var k=0;k<uids.length;k++){ var uv=uids[k]; arr.push(String(uv==null?'':uv)); }
       o.categories.push({id:c.categoryId,name:s(c.categroyName||c.categoryName||c.name),count:n(c.categroyMbCount||c.categoryMbCount||c.count)||arr.length,sortId:c.categorySortId,onlineCount:n(c.onlineCount),uids:arr});
       for(var m=0;m<arr.length;m++) o.buddyUids.push(arr[m]);
     }
   }catch(e){}
   return JSON.stringify(o);
 };
 if(!globalThis.__goqPickGroupEntry) globalThis.__goqPickGroupEntry=function(g){
   var o={};
   function cp(k){ try{ var v=g[k]; if(v!==undefined&&v!==null&&typeof v!=='function') o[k]=v; }catch(e){} }
   var ks=['groupCode','groupName','memberCount','maxMember','remarkName','createTime','groupCreateTime','groupShutupExpireTime','shutUpAllTimestamp','groupMemo','richFingerMemo','groupGrade','hasMemo','isTop','isGroupFreeze','ownerUin','ownerUid','memberRole','groupStatus'];
   for(var j=0;j<ks.length;j++) cp(ks[j]);
   return o;
 };
 if(!globalThis.__goqCollectGroupDetails) globalThis.__goqCollectGroupDetails=function(root){
   var out={}; var seen=[];
   function s(x){ if(x===undefined||x===null) return ''; return String(x); }
   function n(x){ var z=Number(x); return isFinite(z)?z:0; }
   function cp(o,k){ try{ var v=o[k]; if(v!==undefined&&v!==null&&typeof v!=='function') return v; }catch(e){} return undefined; }
   function grab(o){
     if(!o||typeof o!=='object') return;
     var code=s(cp(o,'groupCode')||cp(o,'group_code')||cp(o,'groupId'));
     if(!code||!isFinite(Number(code))) return;
     var rec=out[code]||{groupCode:code};
     var ks=['groupName','groupCreateTime','groupGrade','groupMemo','richFingerMemo','shutUpAllTimestamp','activeMemberNum','maxMemberNum','memberNum','remarkName','groupCode','createTime'];
     for(var i=0;i<ks.length;i++){ var v=cp(o,ks[i]); if(v!==undefined&&v!==null) rec[ks[i]]= (typeof v==='number'&&!isFinite(v))?0:v; }
     if(rec.groupCreateTime!==undefined) rec.groupCreateTime=n(rec.groupCreateTime);
     if(rec.groupGrade!==undefined) rec.groupGrade=n(rec.groupGrade);
     if(rec.shutUpAllTimestamp!==undefined) rec.shutUpAllTimestamp=n(rec.shutUpAllTimestamp);
     out[code]=rec;
   }
   function scan(x,d){
     if(d>5||!x||typeof x!=='object') return;
     if(seen.indexOf(x)>=0) return; seen.push(x);
     try{
       if(Object.prototype.toString.call(x)==='[object Map]'){ x.forEach(function(v){ grab(v); scan(v,d+1); }); return; }
     }catch(e){}
     grab(x);
     var keys=[]; try{ keys=Object.getOwnPropertyNames(x); }catch(e){}
     for(var i=0;i<keys.length&&i<160;i++){ try{ scan(x[keys[i]],d+1); }catch(e){} }
     var extra=['groupInfos','groupInfoList','groupDetailInfos','groupDetailInfoList','infos','details','groupList','data','result','list','detailInfos','errInfos','groupDetails'];
     for(var ei=0;ei<extra.length;ei++){ try{ var ev=x[extra[ei]]; if(ev&&typeof ev==='object'){ scan(ev,d+1); } }catch(e){} }
   }
   try{ scan(root,0); }catch(e){}
   return JSON.stringify(out);
 };
 if(!globalThis.__goqProfileWant) globalThis.__goqProfileWant={};
 if(!globalThis.__goqProfileEvents) globalThis.__goqProfileEvents=[];
 if(!globalThis.__goqProfileListener) globalThis.__goqProfileListener={ onUserDetailInfoChanged:function(arg){
   try{
     var info=arg&&(arg.info||arg);
     if(info&&info.uid){
       var ev={uid:String(info.uid), prof:__goqPickProfile(info)};
       globalThis.__goqProfileEvents.push(ev);
       if(globalThis.__goqProfileEvents.length>1024) globalThis.__goqProfileEvents.shift();
     }
   }catch(e){}
 }};
 if(!globalThis.__goqCollectProfileEvents) globalThis.__goqCollectProfileEvents=function(key){
   try{
     var want=globalThis.__goqProfileWant[key]||[];
     var evs=globalThis.__goqProfileEvents||[];
     var out={}; var n=0;
     for(var i=0;i<evs.length;i++){
       var e=evs[i];
       if(e&&e.uid&&want.indexOf(e.uid)>=0){ out[e.uid]=e.prof; n++; }
     }
     return n>0?JSON.stringify(out):'';
   }catch(e){ return ''; }
 };
 if(!globalThis.__goqRequestDetail) globalThis.__goqRequestDetail=function(svc, uids, source, key){
   try{
     globalThis.__goqDetailRes=globalThis.__goqDetailRes||{};
     globalThis.__goqDetailErr=globalThis.__goqDetailErr||{};
     function fail(e){ try{ globalThis.__goqDetailErr[key]=String(e).slice(0,200); }catch(ex){} }
     function done(r){
       try{
         var m=r&&r.detail; var out={};
         if(m&&typeof m.forEach==='function'){ m.forEach(function(v,k){ try{ out[String(k)]=__goqPickProfile(v); }catch(e){} }); }
         globalThis.__goqDetailRes[key]=JSON.stringify(out);
       }catch(e){ fail(e); }
     }
     if(source===1){
       // Server profiles arrive on onUserDetailInfoChanged, not the promise.
       if(!globalThis.__goqProfileListenerRegistered){
         globalThis.__goqProfileListenerRegistered=true;
         try{ globalThis.__goqProfileListenerId=svc.addKernelProfileListener(globalThis.__goqProfileListener); globalThis.__goqProfileListenerReg='ok:'+String(globalThis.__goqProfileListenerId); }catch(e){ globalThis.__goqProfileListenerReg='err:'+String(e).slice(0,80); }
       }
       globalThis.__goqProfileWant[key]=uids;
       globalThis.__goqProfileFired=globalThis.__goqProfileFired||{};
       globalThis.__goqProfileFired[key]='fired';
       var sp=svc.fetchUserDetailInfo('BuddyProfileStore', uids, 1, [0]);
       if(sp&&typeof sp.then==='function'){ sp.then(function(r){ try{ globalThis.__goqProfileFired[key]='ok:'+((r&&r.result!==undefined)?String(r.result):'?'); }catch(e){} }, function(e){ try{ globalThis.__goqProfileFired[key]='err:'+String(e).slice(0,80); }catch(ex){} }); } else { try{ globalThis.__goqProfileFired[key]='sync'; }catch(e){} }
     } else {
       var p=svc.fetchUserDetailInfo('BuddyProfileStore', uids, source, [0]);
       if(p&&typeof p.then==='function'){ p.then(done, fail); } else { done(p); }
     }
   }catch(e){ try{ globalThis.__goqDetailErr=globalThis.__goqDetailErr||{}; globalThis.__goqDetailErr[key]=String(e).slice(0,200); }catch(ex){} }
   return '1';
 };
 if(!globalThis.__goqRequestLoginDays) globalThis.__goqRequestLoginDays=function(m, cmd, buf, key){
   try{
     globalThis.__goqSsoRes=globalThis.__goqSsoRes||{};
     globalThis.__goqSsoErr=globalThis.__goqSsoErr||{};
     function fail(e){ try{ globalThis.__goqSsoErr[key]=String(e).slice(0,200); }catch(ex){} }
     function tob64(x){
       if(!x) return '';
       try{ if(typeof x==='string') return x; }catch(e){}
       try{ if(typeof x.toString==='function'){ var s0=x.toString('base64'); if(s0&&/^[A-Za-z0-9+/=]+$/.test(s0)){ return s0; } } }catch(e){}
       try{
         var B=globalThis.Buffer;
         if(!B){ var req=(process.mainModule&&process.mainModule.require)?process.mainModule.require:null; if(req){ B=req('buffer').Buffer; } }
         if(!B&&typeof Buffer!=='undefined') B=Buffer;
         if(!B) return '';
         return B.from(x).toString('base64');
       }catch(e){ return ''; }
     }
     function done(v){
       try{
         var raw=''; var r0=0; var em='';
         if(v&&typeof v==='object'){ r0=(v.result||0); em=(v.errMsg||v.err||''); }
         if(v&&(typeof v==='string'||v.length!==undefined)&&!(v.result||v.errMsg)){ raw=tob64(v); }
         if(!raw){
           var names=['rspbuffer','rspBuffer','rspBuf','rsp_buffer','rsp_buf','respBuffer','resp_buffer','respBuf','resp_buf','responseBuf','resp','data','pb','payload','body'];
           for(var i=0;i<names.length;i++){ try{ var x=v&&v[names[i]]; if(x){ raw=tob64(x); if(raw) break; } }catch(e){} }
         }
         globalThis.__goqSsoRes[key]=JSON.stringify({result:r0,errMsg:em,b64:raw});
       }catch(e){ fail(e); }
     }
     var p=m.sendSsoCmdReqByContend(cmd, buf);
     if(p&&typeof p.then==='function'){ p.then(done, fail); } else { done(p); }
   }catch(e){ try{ globalThis.__goqSsoErr=globalThis.__goqSsoErr||{}; globalThis.__goqSsoErr[key]=String(e).slice(0,200); }catch(ex){} }
   return '1';
 };
 if(!globalThis.__goqRequestGroupDetails) globalThis.__goqRequestGroupDetails=function(svc, codes, key){
   try{
     globalThis.__goqGroupRes=globalThis.__goqGroupRes||{};
     globalThis.__goqGroupErr=globalThis.__goqGroupErr||{};
     function fail(e){ try{ globalThis.__goqGroupErr[key]=String(e).slice(0,200); }catch(ex){} }
     function usable(s){
       try{
         var o=JSON.parse(s||'{}');
         for(var k in o){ if(Object.prototype.hasOwnProperty.call(o,k)&&o[k]&&Object.keys(o[k]).length>1) return s; }
       }catch(e){}
       return '{}';
     }
     function col(r){ try{ return usable(__goqCollectGroupDetails(r)); }catch(e){ return '{}'; } }
     var settled=false;
     function tryBatch(arg){ return Promise.resolve().then(function(){ if(settled) return null; return svc.batchQueryCachedGroupDetailInfo(arg); }); }
     var nums=[];
     try{ for(var ni=0;ni<codes.length;ni++){ nums.push(Number(codes[ni])); } }catch(e){ nums=codes; }
     var variants=[{groupCodeList:codes},{groupCodes:codes},codes,{groupCodeList:nums},{groupCodes:nums},nums];
     var vi=0;
     function nextVariant(){
       if(settled||vi>=variants.length) return Promise.resolve('{}');
       var arg=variants[vi++];
       return tryBatch(arg).then(function(r){ var s=col(r); if(s&&s!=='{}') return s; return nextVariant(); }, function(){ return nextVariant(); });
     }
     var seq=nextVariant().then(function(s){
       if(settled) return '{}';
       if(s&&s!=='{}') return s;
       return '{}';
     });
     function finish(s){ if(settled) return; settled=true; try{ globalThis.__goqGroupRes[key]=(s&&s!=='{}')?s:'{}'; }catch(e){ fail(e); } }
     try{ setTimeout(function(){ finish('{}'); }, 3000); }catch(e){}
     seq.then(finish, fail);
   }catch(e){ try{ globalThis.__goqGroupErr=globalThis.__goqGroupErr||{}; globalThis.__goqGroupErr[key]=String(e).slice(0,200); }catch(ex){} }
   return '1';
 };
 if(!globalThis.__goqSendMsg) globalThis.__goqSendMsg=function(svc, argsJSON){
   function repair(o){
     if(Array.isArray(o)){ for(var i=0;i<o.length;i++){ o[i]=repair(o[i]); } return o; }
     if(o && typeof o==='object'){
       if(o.__bfMap){ return new Map(o.__bfMap); }
       for(var k in o){ if(Object.prototype.hasOwnProperty.call(o,k)){ o[k]=repair(o[k]); } }
     }
     return o;
   }
   function pack(r){
     var v=(r&&r.result!==undefined&&r.result!==null)?Number(r.result):0;
     return JSON.stringify({result:v, errMsg:(r&&r.errMsg)?String(r.errMsg):'', msgId:(r&&r.msgId)?String(r.msgId):''});
   }
   function fail(e){ return pack({result:-1, errMsg:String((e&&e.message)||e).slice(0,160)}); }
   try{
     var a=JSON.parse(argsJSON);
     var els=a.elements;
     if(Array.isArray(els)){ for(var i=0;i<els.length;i++){ els[i]=repair(els[i]); } }
     var peer={chatType:a.chatType, peerUid:a.peerUid, guildId:''};
     var r=svc.sendMsg(a.msgId, peer, els, new Map());
     if(r && typeof r.then==='function'){ return Promise.resolve(r).then(pack, fail); }
     return Promise.resolve(pack(r));
   }catch(e){ return Promise.resolve(fail(e)); }
 };
 return "1";
})()`

// Cached pinned refs for the JS queue plumbing: compiled once by ensureJSQueue
// and reused so polling never runs the Function constructor on the JS thread.
var (
	jsInfraMu         sync.Mutex
	jsInfraReady      bool
	jsGlobalRef       NapiValue
	jsDrainFn         NapiValue
	jsClearFn         NapiValue
	jsListenerFactory NapiValue
	jsMapJSONFn       NapiValue
	jsPickMemberFn    NapiValue
	jsMemberBatchFn   NapiValue
	jsSendMsgFn       NapiValue
)

type jsQueuedEvent struct {
	Name string            `json:"name"`
	Args []json.RawMessage `json:"args"`
	Err  string            `json:"err,omitempty"`
}

// ensureJSQueue installs the queue and listener factory globals once and
// caches pinned refs to every helper function.
func ensureJSQueue(eng *Engine) error {
	jsInfraMu.Lock()
	defer jsInfraMu.Unlock()
	if jsInfraReady {
		return nil
	}
	if _, err := evalJS(eng, jsQueueSetup); err != nil {
		return err
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return err
	}
	drain, derr := eng.GetNamedProperty(g, "__goqJSQueueDrain")
	if derr != nil || drain == 0 || isNullishValue(eng, drain) {
		release(drain)
		return fmt.Errorf("__goqJSQueueDrain missing")
	}
	clear, cerr := eng.GetNamedProperty(g, "__goqJSQueueClear")
	if cerr != nil || clear == 0 || isNullishValue(eng, clear) {
		release(drain)
		release(clear)
		return fmt.Errorf("__goqJSQueueClear missing")
	}
	factory, ferr := eng.GetNamedProperty(g, "__goqJSListener")
	if ferr != nil || factory == 0 || isNullishValue(eng, factory) {
		release(drain)
		release(clear)
		release(factory)
		return fmt.Errorf("__goqJSListener missing")
	}
	mapFn, merr := eng.GetNamedProperty(g, "__goqMapToJSON")
	if merr != nil || mapFn == 0 || isNullishValue(eng, mapFn) {
		release(drain)
		release(clear)
		release(factory)
		release(mapFn)
		return fmt.Errorf("__goqMapToJSON missing")
	}
	pickFn, perr := eng.GetNamedProperty(g, "__goqPickMember")
	if perr != nil || pickFn == 0 || isNullishValue(eng, pickFn) {
		release(drain)
		release(clear)
		release(factory)
		release(mapFn)
		release(pickFn)
		return fmt.Errorf("__goqPickMember missing")
	}
	batchFn, berr := eng.GetNamedProperty(g, "__goqMemberInfoBatch")
	if berr != nil || batchFn == 0 || isNullishValue(eng, batchFn) {
		release(drain)
		release(clear)
		release(factory)
		release(mapFn)
		release(pickFn)
		release(batchFn)
		return fmt.Errorf("__goqMemberInfoBatch missing")
	}
	sendFn, serr := eng.GetNamedProperty(g, "__goqSendMsg")
	if serr != nil || sendFn == 0 || isNullishValue(eng, sendFn) {
		release(drain)
		release(clear)
		release(factory)
		release(mapFn)
		release(pickFn)
		release(batchFn)
		release(sendFn)
		return fmt.Errorf("__goqSendMsg missing")
	}
	jsGlobalRef = g
	jsDrainFn = drain
	jsClearFn = clear
	jsListenerFactory = factory
	jsMapJSONFn = mapFn
	jsPickMemberFn = pickFn
	jsMemberBatchFn = batchFn
	jsSendMsgFn = sendFn
	protectRef(g)
	protectRef(drain)
	protectRef(clear)
	protectRef(factory)
	protectRef(mapFn)
	protectRef(pickFn)
	protectRef(batchFn)
	protectRef(sendFn)
	jsInfraReady = true
	return nil
}

// callJSString calls a cached JS helper with args and returns its string result.
func callJSString(eng *Engine, fn NapiValue, args ...NapiValue) (string, error) {
	res, err := eng.CallFunction(jsGlobalRef, fn, args)
	if err != nil || res == 0 {
		release(res)
		return "", err
	}
	defer release(res)
	return eng.ReadString(res)
}

// makeJSListener returns a plain JS listener function that enqueues its
// arguments under method in __goqJSQ (no native callback involved).
func makeJSListener(eng *Engine, method string) (NapiValue, error) {
	if err := ensureJSQueue(eng); err != nil {
		return 0, err
	}
	arg, err := eng.String(method)
	if err != nil {
		return 0, err
	}
	defer release(arg)
	fn, err := eng.CallFunction(jsGlobalRef, jsListenerFactory, []NapiValue{arg})
	if err != nil || fn == 0 {
		release(fn)
		return 0, fmt.Errorf("__goqJSListener(%s): %v", method, err)
	}
	return fn, nil
}

// clearJSQueue drops queued JS events before a fresh request.
func clearJSQueue(eng *Engine) {
	if err := ensureJSQueue(eng); err != nil {
		return
	}
	r, err := eng.CallFunction(jsGlobalRef, jsClearFn, nil)
	if err == nil {
		release(r)
	}
}

// groupListenerObjSetup defines a JS-realm factory for the group listener
// object (equivalent to bridge.js's inline object literal) and counts every
// invocation in __goqListenerHits so Go can tell whether QQ dispatched it.
const groupListenerObjSetup = `return (function(){
 if(!globalThis.__goqGroupListenerFactory){
  globalThis.__goqGroupListenerFactory=function(){
   globalThis.__goqListenerHits=0;
   function bstr(x){
    if(typeof x==='string') return x;
    if(x&&typeof x==='object'){
     var keys=Object.keys(x); var arr=[];
     try{ for(var i=0;i<keys.length;i++){ arr.push(Number(x[keys[i]])&255); }
      if(typeof Buffer!=='undefined') return Buffer.from(arr).toString('utf8');
      return decodeURIComponent(escape(String.fromCharCode.apply(null,arr)));
     }catch(e){ return ''; }
    }
    return '';
   }
   return { onGroupListUpdate: function(){
    try{ globalThis.__goqListenerHits=(globalThis.__goqListenerHits||0)+1; }catch(e){}
    var a=Array.prototype.slice.call(arguments);
    var groups=[]; var meta='';
    try{
     var list=a[1];
     meta='argc='+a.length+' t1='+(typeof list)+' isArr='+(Array.isArray(list))+' len='+(list&&list.length);
     if(list && typeof list.length==='number'){
      if(list.length>0 && list[0]){
       try{ globalThis.__goqGroupKeys=Object.keys(list[0]).join(','); meta+=' keys='+globalThis.__goqGroupKeys; }catch(e){}
      }
      for(var i=0;i<list.length && i<2000;i++){
       var g=list[i]; if(!g) continue;
       var name=(typeof g.groupName==='string')?g.groupName:bstr(g.stringGroupName||g.groupName);
       // Keep native count/remark fields so Go's groupMeta can read them.
       var mc=Number(g.memberCount!=null?g.memberCount:(g.memberNum!=null?g.memberNum:g.groupMemberNum))||0;
       var mm=Number(g.maxMember!=null?g.maxMember:(g.maxMemberNum!=null?g.maxMemberNum:g.maxMemberCount))||0;
       var rm=(g.remarkName!=null?g.remarkName:(g.groupRemark!=null?g.groupRemark:g.remark));
       groups.push({groupCode:String(g.groupCode||g.peerUid||''), groupName:String(name||''),
        memberCount:mc, maxMember:mm, remarkName:String(rm==null?'':rm)});
      }
     }
    }catch(e){ meta+=' err='+String(e).slice(0,80); }
    try{ globalThis.__goqListenerMeta=meta; }catch(e){}
    try{
     var out=JSON.stringify({name:'onGroupListUpdate', args:[a[0], groups]});
     globalThis.__goqJSLast='len='+(out?out.length:0);
     var q=globalThis.__goqJSQ; q.push(out); if(q.length>32) q.shift();
    }catch(e){ globalThis.__goqJSLast='err='+String(e).slice(0,80); }
    return undefined;
   }};
  };
 }
 return "1";
})()`

var (
	groupListenerObjMu      sync.Mutex
	groupListenerObjFactory NapiValue
)

func ensureGroupListenerFactory(eng *Engine) (NapiValue, error) {
	if err := ensureJSQueue(eng); err != nil {
		return 0, err
	}
	groupListenerObjMu.Lock()
	defer groupListenerObjMu.Unlock()
	if groupListenerObjFactory != 0 {
		return groupListenerObjFactory, nil
	}
	if _, err := evalJS(eng, groupListenerObjSetup); err != nil {
		return 0, err
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	fn, err := eng.GetNamedProperty(g, "__goqGroupListenerFactory")
	release(g)
	if err != nil || fn == 0 || isNullishValue(eng, fn) {
		release(fn)
		return 0, fmt.Errorf("__goqGroupListenerFactory missing")
	}
	protectRef(fn)
	groupListenerObjFactory = fn
	return fn, nil
}

// makeGroupListenerObj builds a plain JS listener object in the JS realm.
func makeGroupListenerObj(eng *Engine) (NapiValue, error) {
	factory, err := ensureGroupListenerFactory(eng)
	if err != nil {
		return 0, err
	}
	obj, err := eng.CallFunction(jsGlobalRef, factory, nil)
	if err != nil || obj == 0 {
		release(obj)
		return 0, fmt.Errorf("__goqGroupListenerFactory(): %v", err)
	}
	return obj, nil
}

// readGlobalInt reads an integer global (e.g. listener hit counter).
func readGlobalInt(eng *Engine, name string) int32 {
	g, err := eng.GetGlobal()
	if err != nil {
		return -1
	}
	defer release(g)
	v, err := eng.GetNamedProperty(g, name)
	if err != nil || v == 0 {
		release(v)
		return -1
	}
	defer release(v)
	n, rerr := eng.ReadInt32(v)
	if rerr != nil {
		return -1
	}
	return n
}

// makeJSListenerObj builds a JS-realm listener object with a handler named
// method that stores its arguments as live JS objects in __goqObjQueue.
func makeJSListenerObj(eng *Engine, method string) (NapiValue, error) {
	if err := ensureJSQueue(eng); err != nil {
		return 0, err
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	factory, err := eng.GetNamedProperty(g, "__goqObjListenerFactory")
	if err != nil || factory == 0 || isNullishValue(eng, factory) {
		release(factory)
		return 0, fmt.Errorf("__goqObjListenerFactory missing")
	}
	defer release(factory)
	mv, err := eng.String(method)
	if err != nil {
		return 0, err
	}
	defer release(mv)
	obj, err := eng.CallFunction(g, factory, []NapiValue{mv})
	if err != nil || obj == 0 {
		release(obj)
		return 0, fmt.Errorf("__goqObjListenerFactory(%s): %v", method, err)
	}
	return obj, nil
}

// clearJSObjectQueue empties the object-event queue before a fresh request.
func clearJSObjectQueue(eng *Engine) {
	if err := ensureJSQueue(eng); err != nil {
		return
	}
	_, _ = evalJS(eng, `return (function(){ if(globalThis.__goqObjQueue) globalThis.__goqObjQueue.length=0; return "1"; })()`)
}

// popJSObjectEvent pops one queued object event and returns its method name and
// pinned argument values. releaseArgs must be called by the caller.
func popJSObjectEvent(eng *Engine) (string, []NapiValue, func(), bool) {
	if err := ensureJSQueue(eng); err != nil {
		return "", nil, func() {}, false
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return "", nil, func() {}, false
	}
	defer release(g)
	pop, err := eng.GetNamedProperty(g, "__goqObjQueuePop")
	if err != nil || pop == 0 || isNullishValue(eng, pop) {
		release(pop)
		return "", nil, func() {}, false
	}
	defer release(pop)
	r, err := eng.CallFunction(g, pop, nil)
	if err != nil || r == 0 {
		release(r)
		return "", nil, func() {}, false
	}
	s, rerr := eng.ReadString(r)
	release(r)
	if rerr != nil || s == "" {
		return "", nil, func() {}, false
	}
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return "", nil, func() {}, false
	}
	method := parts[0]
	n, _ := strconv.Atoi(parts[1])
	last, err := eng.GetNamedProperty(g, "__goqObjLast")
	if err != nil || last == 0 {
		release(last)
		return "", nil, func() {}, false
	}
	arr, err := eng.GetNamedProperty(last, "a")
	release(last)
	if err != nil || arr == 0 {
		release(arr)
		return "", nil, func() {}, false
	}
	args := make([]NapiValue, 0, n)
	if n > 16 {
		n = 16
	}
	for i := 0; i < n; i++ {
		v, verr := eng.GetNamedProperty(arr, strconv.Itoa(i))
		if verr != nil || v == 0 {
			release(v)
			continue
		}
		args = append(args, v)
	}
	releaseFn := func() {
		for _, v := range args {
			release(v)
		}
		release(arr)
	}
	return method, args, releaseFn, true
}

// readGlobalString reads a string global, returning "" when absent.
func readGlobalString(eng *Engine, name string) string {
	g, err := eng.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	v, err := eng.GetNamedProperty(g, name)
	if err != nil || v == 0 {
		release(v)
		return ""
	}
	defer release(v)
	s, rerr := eng.ReadString(v)
	if rerr != nil {
		return ""
	}
	return s
}

// pollJSQueue drains __goqJSQ and parses the queued events.
func pollJSQueue(eng *Engine) ([]jsQueuedEvent, error) {
	if err := ensureJSQueue(eng); err != nil {
		return nil, err
	}
	res, err := eng.CallFunction(jsGlobalRef, jsDrainFn, nil)
	if err != nil || res == 0 {
		release(res)
		return nil, err
	}
	defer release(res)
	s, err := eng.ReadString(res)
	if err != nil {
		return nil, err
	}
	var raw []string
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, err
	}
	out := make([]jsQueuedEvent, 0, len(raw))
	for _, r := range raw {
		var e jsQueuedEvent
		if err := json.Unmarshal([]byte(r), &e); err == nil {
			out = append(out, e)
		}
	}
	return out, nil
}

// awaitIfNeeded resolves v only when it is a real promise. Some QQ wrappers
// return a thenable that carries the already-computed result field but never
// settles; awaiting it hits the bridge timeout and drops the payload.
func awaitIfNeeded(eng *Engine, ser *msgAtom, v NapiValue) (NapiValue, error) {
	if v == 0 {
		return 0, nil
	}
	if r, err := eng.GetNamedProperty(v, "result"); err == nil && r != 0 && !isNullishValue(eng, r) {
		release(r)
		return v, nil
	} else {
		release(r)
	}
	if ser != nil && ser.isPromise(v) {
		out, err := eng.AwaitPromise(v)
		release(v)
		return out, err
	}
	return v, nil
}

// awaitIfNeededTimeout is awaitIfNeeded with a per-await deadline so one
// unsettled promise cannot overrun the caller's fill budget.
func awaitIfNeededTimeout(eng *Engine, ser *msgAtom, v NapiValue, timeout time.Duration) (NapiValue, error) {
	if v == 0 {
		return 0, nil
	}
	if r, err := eng.GetNamedProperty(v, "result"); err == nil && r != 0 && !isNullishValue(eng, r) {
		release(r)
		return v, nil
	} else {
		release(r)
	}
	if ser != nil && ser.isPromise(v) {
		out, err := eng.AwaitPromiseTimeout(v, timeout)
		release(v)
		return out, err
	}
	return v, nil
}

// isPromiseValue reports whether v has a callable .then.
func isPromiseValue(eng *Engine, v NapiValue) bool {
	then, err := eng.GetNamedProperty(v, "then")
	if err != nil || then == 0 {
		release(then)
		return false
	}
	ok := isFunctionValue(eng, then)
	release(then)
	return ok
}

func tryGrabSession(eng *Engine) (NapiValue, NapiValue, bool, error) {
	global, err := eng.GetGlobal()
	if err != nil {
		return 0, 0, false, fmt.Errorf("global: %w", err)
	}

	base, err := eng.GetWrapperPath()
	diagLog(fmt.Sprintf("grab wrapperPath=%q len=%d err=%v", base, len(base), err))
	if err != nil {
		return 0, 0, false, err
	}

	fn, recv, err := resolveRequire(eng, global)
	if err != nil {
		return 0, 0, false, err
	}

	// Prefer the wrapper module QQ itself loaded: requiring wrapper.node again
	// gives a separate session registry whose sessions are shells.
	wrapper := findLoadedWrapper(eng)
	fromFound := wrapper != 0
	if !fromFound {
		wrapper, err = requireWrapperCandidate(eng, fn, recv, base)
		if err != nil {
			return 0, 0, false, err
		}
	} else {
		diagLog("grab using QQ-loaded wrapper module")
	}

	cls, err := eng.GetNamedProperty(wrapper, "NodeIQQNTWrapperSession")
	if err != nil {
		return 0, 0, false, fmt.Errorf("NodeIQQNTWrapperSession: %w", err)
	}

	ensureStartupSession(eng, wrapper, fromFound)
	// Re-read the session map every attempt: QQ adds the logged-in session
	// after startup, so an id list cached at boot never sees it.
	var ids []string
	var objs []NapiValue
	startupMu.Lock()
	ss := startupSession
	startupMu.Unlock()
	if ss != 0 {
		ids, objs = readSessionMap(eng, ss, "startupInstance")
	}
	sess, msgs, full, gerr := grabSessionAndMsgs(eng, cls, ids, objs)
	if full {
		return sess, msgs, true, nil
	}
	// No fully wired session yet: retry start() (login may have finished since
	// the last attempt) and scan globals / require-cache exports for a session
	// object that QQ itself holds. Throttle the expensive JS scan.
	startupMu.Lock()
	probeNow := time.Since(lastDiscover) >= 3*time.Second
	if probeNow {
		lastDiscover = time.Now()
	}
	startupMu.Unlock()
	if probeNow {
		if ss != 0 {
			startStartupSession(eng)
		}
		if found := discoverSessionObjects(eng); len(found) > 0 {
			s2, m2, f2, e2 := grabSessionAndMsgs(eng, cls, nil, found)
			if e2 == nil && f2 {
				if sess != 0 {
					release(sess)
					release(msgs)
				}
				return s2, m2, true, nil
			}
			if sess == 0 && e2 == nil {
				return s2, m2, false, nil
			}
			if s2 != 0 {
				release(s2)
				release(m2)
			}
		}
	}
	if sess != 0 {
		return sess, msgs, false, nil
	}
	if gerr != nil {
		return 0, 0, false, gerr
	}
	return 0, 0, false, fmt.Errorf("no live session")
}

// reGrabSession re-runs the grab chain to fetch a fresh session whose
// sub-service fields have wired, republishes it, and clears the session cache.
// A session grabbed too early answers getMsgService truthy but getGroupService
// throws (its C++ member is still NULL); only a later grab reaches the wired one.
func reGrabSession(eng *Engine) (NapiValue, error) {
	sess, msgs, full, err := tryGrabSession(eng)
	if err != nil {
		return 0, err
	}
	setGrabbedSession(sess, msgs, nil)
	eng.ResetSession()
	diagLog(fmt.Sprintf("reGrabSession ok sess=%d msgs=%d full=%v", uintptr(sess), uintptr(msgs), full))
	return sess, nil
}

// resourcesPath reads process.resourcesPath, the directory wrapper.node lives
// under as <resourcesPath>/app/wrapper.node (major.node is the fallback name).
func resourcesPath(eng *Engine, global NapiValue) (string, error) {
	proc, err := eng.GetNamedProperty(global, "process")
	diagLog(fmt.Sprintf("resourcesPath proc=%d err=%v", uintptr(proc), err))
	if err != nil {
		return "", fmt.Errorf("process: %w", err)
	}
	defer release(proc)
	v, err := eng.GetNamedProperty(proc, "resourcesPath")
	if err != nil {
		return "", fmt.Errorf("process.resourcesPath: %w", err)
	}
	defer release(v)
	s, err := eng.ReadString(v)
	if err != nil {
		return "", fmt.Errorf("resourcesPath read: %w", err)
	}
	if s == "" {
		return "", fmt.Errorf("resourcesPath empty")
	}
	return s, nil
}

// resolveRequire returns the require function and its receiver (this). It tries
// global.require first, then process.mainModule.require — the proven route
// goq fell back to on Linux Electron, where require is module-scoped and
// not on the global.
func resolveRequire(eng *Engine, global NapiValue) (fn, recv NapiValue, err error) {
	if req, gerr := eng.GetNamedProperty(global, "require"); gerr == nil && isFunctionValue(eng, req) {
		return req, global, nil
	}
	proc, perr := eng.GetNamedProperty(global, "process")
	if perr != nil {
		return 0, 0, fmt.Errorf("require: process unavailable: %w", perr)
	}
	mm, merr := eng.GetNamedProperty(proc, "mainModule")
	if merr != nil {
		return 0, 0, fmt.Errorf("require: mainModule unavailable: %w", merr)
	}
	req, rerr := eng.GetNamedProperty(mm, "require")
	if rerr != nil {
		return 0, 0, fmt.Errorf("require: mainModule.require unavailable: %w", rerr)
	}
	return req, mm, nil
}

// wrapperPathCandidates returns the module paths to require, ordered by
// preference. The C shell's Linux fallback hands goq the low-level major.node
// (derived from /proc/self/exe) instead of its sibling wrapper.node that holds
// the NT session registry, so wrapper.node is tried first whenever the primary
// path names major.node. Windows resolves the real wrapper.node directly, so the
// candidate list is just that one path.
func wrapperPathCandidates(base string) []string {
	var out []string
	if base != "" {
		dir, name := filepath.Split(filepath.Clean(base))
		if name == "major.node" {
			out = append(out, filepath.Join(dir, "wrapper.node"))
		}
		out = append(out, base)
	}
	out = append(out, "wrapper.node")
	seen := map[string]bool{}
	res := out[:0]
	for _, p := range out {
		if !seen[p] {
			seen[p] = true
			res = append(res, p)
		}
	}
	return res
}

// requireWrapperCandidate requires the first wrapper path that loads, logging
// each failure. It is the single choke point both the grab and the login
// listener use so a wrong C-side path (major.node) never silently poisons both.
func requireWrapperCandidate(eng *Engine, fn, recv NapiValue, base string) (NapiValue, error) {
	cands := wrapperPathCandidates(base)
	var lastErr error
	for _, cand := range cands {
		w, werr := requireWrapper(eng, fn, recv, cand)
		if werr != nil {
			diagLog(fmt.Sprintf("wrapper require %q failed: %v", cand, werr))
			lastErr = werr
			continue
		}
		if cand != base {
			diagLog(fmt.Sprintf("wrapper path fallback: using %q (primary %q)", cand, base))
		}
		return w, nil
	}
	return 0, fmt.Errorf("wrapper require failed for %d candidates (primary %q): %v", len(cands), base, lastErr)
}

// requireWrapper loads the wrapper module: require("<path>"), where path is the
// absolute wrapper.node path the C shell resolved from its module handle. node
// caches the module, so a later retry is a cheap cache hit, not a reload.
func requireWrapper(eng *Engine, fn, recv NapiValue, wpath string) (NapiValue, error) {
	arg, err := eng.String(wpath)
	if err != nil {
		return 0, fmt.Errorf("wrapper.node path string: %w", err)
	}
	w, cerr := eng.CallFunction(recv, fn, []NapiValue{arg})
	if cerr != nil || w == 0 {
		return 0, fmt.Errorf("wrapper.node require failed (%q): %v", wpath, cerr)
	}
	return w, nil
}

// grabSessionAndMsgs tries session objects reported by getSessionIdList, then
// the ids it reports, the legacy nt_1..nt_5 names, get() and the global scan.
// A candidate with a working getGroupList is preferred; one whose message and
// group services resolve but whose probe throws is kept as a fallback so a
// flaky probe never discards the only usable session.
func grabSessionAndMsgs(eng *Engine, cls NapiValue, extraIDs []string, extraObjs []NapiValue) (NapiValue, NapiValue, bool, error) {
	var fbSess, fbMsgs NapiValue
	var fbTag string
	defer func() {
		if fbSess != 0 {
			release(fbSess)
			release(fbMsgs)
		}
	}()
	try := func(tag string, sess NapiValue) (bool, NapiValue, NapiValue) {
		if sess == 0 {
			return false, 0, 0
		}
		lvl, msgs, reason := checkSession(eng, sess)
		switch lvl {
		case 2:
			diagLog(fmt.Sprintf("grab candidate %s accepted sess=%d", tag, uintptr(sess)))
			if fbSess != 0 {
				release(fbSess)
				release(fbMsgs)
				fbSess, fbMsgs = 0, 0
			}
			return true, sess, msgs
		case 1:
			if fbSess == 0 {
				fbSess, fbMsgs, fbTag = sess, msgs, tag
				diagLog(fmt.Sprintf("grab candidate %s basic-only (%s), kept as fallback", tag, reason))
				return false, 0, 0
			}
			release(msgs)
		default:
			diagLog(fmt.Sprintf("grab candidate %s rejected: %s tag=%s", tag, reason, objectTag(eng, sess)))
		}
		release(sess)
		return false, 0, 0
	}
	for _, obj := range extraObjs {
		if ok, kept, msgs := try("map-value", obj); ok {
			return kept, msgs, true, nil
		}
	}
	if getter, err := eng.GetNamedProperty(cls, "getNTWrapperSession"); err == nil {
		defer release(getter)
		seen := map[string]bool{}
		tryID := func(name string) (bool, NapiValue, NapiValue) {
			if name == "" || seen[name] {
				return false, 0, 0
			}
			seen[name] = true
			arg, aerr := eng.String(name)
			if aerr != nil {
				return false, 0, 0
			}
			sess, cerr := eng.CallFunction(cls, getter, []NapiValue{arg})
			release(arg)
			if cerr != nil {
				release(sess)
				return false, 0, 0
			}
			return try("id:"+name, sess)
		}
		// Ids reported by the startup session wrapper first, newest last in
		// create order, so try that one first.
		for i := len(extraIDs) - 1; i >= 0; i-- {
			if ok, kept, msgs := tryID(extraIDs[i]); ok {
				return kept, msgs, true, nil
			}
		}
		// Legacy names (proven on Linux and Windows: nt_1 is the startup shell,
		// nt_2 the live login session).
		for _, name := range []string{"nt_1", "nt_2", "nt_3", "nt_4", "nt_5"} {
			if ok, kept, msgs := tryID(name); ok {
				return kept, msgs, true, nil
			}
		}
	}
	if getFn, err := eng.GetNamedProperty(cls, "get"); err == nil {
		defer release(getFn)
		if sess, cerr := eng.CallFunction(cls, getFn, nil); cerr == nil {
			if ok, kept, msgs := try("get", sess); ok {
				return kept, msgs, true, nil
			}
		}
	}
	// global-scan fallback: nt_1..nt_5/get() can hand back a shell session whose
	// sub-service fields aren't wired; scan globalThis for an object whose
	// getMsgService() is truthy (bridge.js's last-resort entry).
	if sess, serr := scanGlobalSession(eng); serr == nil {
		if ok, kept, msgs := try("global-scan", sess); ok {
			return kept, msgs, true, nil
		}
	}
	if fbSess != 0 {
		diagLog(fmt.Sprintf("grab candidate %s accepted as fallback (group probe failed)", fbTag))
		kept, msgs := fbSess, fbMsgs
		fbSess, fbMsgs = 0, 0
		return kept, msgs, false, nil
	}
	return 0, 0, false, fmt.Errorf("no live session (no candidate with a wired group service)")
}

// readSessionMap calls obj.getSessionIdList() and returns string ids plus
// pinned session objects. This build answers with a Map keyed by session kind
// ("nt"), so both the key and the value are logged and the value is used as an
// id when it is a string/number or as a session candidate when it is an object.
func readSessionMap(eng *Engine, obj NapiValue, label string) (ids []string, objs []NapiValue) {
	fn, err := eng.GetNamedProperty(obj, "getSessionIdList")
	if err != nil || fn == 0 || !isFunctionValue(eng, fn) {
		release(fn)
		diagLog(fmt.Sprintf("sessionIdList %s getSessionIdList missing err=%v", label, err))
		return nil, nil
	}
	defer release(fn)
	list, err := eng.CallFunction(obj, fn, nil)
	if err != nil || list == 0 {
		release(list)
		diagLog(fmt.Sprintf("sessionIdList %s call err=%v", label, err))
		return nil, nil
	}
	defer release(list)
	diagLog(fmt.Sprintf("sessionIdList %s raw tag=%s", label, objectTag(eng, list)))
	if isPromiseValue(eng, list) {
		resolved, aerr := eng.AwaitPromise(list)
		if aerr != nil || resolved == 0 {
			release(resolved)
			diagLog(fmt.Sprintf("sessionIdList %s await failed err=%v", label, aerr))
			return nil, nil
		}
		defer release(resolved)
		list = resolved
		diagLog(fmt.Sprintf("sessionIdList %s awaited tag=%s", label, objectTag(eng, list)))
	}
	if isNullishValue(eng, list) {
		diagLog(fmt.Sprintf("sessionIdList %s nullish", label))
		return nil, nil
	}
	tag := objectTag(eng, list)
	if tag == "[object Map]" {
		pairs, perr := mapEntriesArray(eng, list)
		if perr != nil {
			diagLog(fmt.Sprintf("sessionIdList %s map entries failed err=%v", label, perr))
			return nil, nil
		}
		defer release(pairs)
		n, nerr := arrayLength(eng, pairs)
		if nerr != nil || n <= 0 || n > 32 {
			diagLog(fmt.Sprintf("sessionMap %s bad length n=%d err=%v", label, n, nerr))
			return nil, nil
		}
		for i := 0; i < int(n); i++ {
			pair, verr := eng.GetNamedProperty(pairs, strconv.Itoa(i))
			if verr != nil || pair == 0 {
				release(pair)
				continue
			}
			k, kerr := eng.GetNamedProperty(pair, "0")
			ks := ""
			if kerr == nil {
				ks = readIDString(eng, k)
			}
			release(k)
			v, verr := eng.GetNamedProperty(pair, "1")
			release(pair)
			if verr != nil || v == 0 {
				release(v)
				continue
			}
			vt := objectTag(eng, v)
			switch vt {
			case "[object Undefined]", "[object Null]":
				release(v)
				diagLog(fmt.Sprintf("sessionMap %s [%s] -> %s", label, ks, vt))
			case "[object String]", "[object Number]", "[object Boolean]":
				s := readIDString(eng, v)
				release(v)
				diagLog(fmt.Sprintf("sessionMap %s [%s] -> id %q", label, ks, s))
				if s != "" {
					ids = append(ids, s)
				}
				if ks != "" {
					ids = append(ids, ks)
				}
			default:
				diagLog(fmt.Sprintf("sessionMap %s [%s] -> object tag=%s", label, ks, vt))
				objs = append(objs, v)
				if ks != "" {
					ids = append(ids, ks)
				}
			}
		}
		diagLog(fmt.Sprintf("grab sessionIdList %s n=%d ids=%v objs=%d", label, n, ids, len(objs)))
		return ids, objs
	}
	if tag != "[object Array]" {
		diagLog(fmt.Sprintf("sessionIdList %s unexpected tag=%s", label, tag))
		return nil, nil
	}
	n, nerr := arrayLength(eng, list)
	if nerr != nil || n <= 0 || n > 32 {
		diagLog(fmt.Sprintf("sessionIdList %s bad length n=%d err=%v", label, n, nerr))
		return nil, nil
	}
	for i := 0; i < int(n); i++ {
		v, verr := eng.GetNamedProperty(list, strconv.Itoa(i))
		if verr != nil || v == 0 {
			release(v)
			continue
		}
		vt := objectTag(eng, v)
		switch vt {
		case "[object Undefined]", "[object Null]":
			release(v)
		case "[object String]", "[object Number]", "[object Boolean]":
			s := readIDString(eng, v)
			release(v)
			if s != "" {
				ids = append(ids, s)
			}
		default:
			objs = append(objs, v)
		}
	}
	diagLog(fmt.Sprintf("grab sessionIdList %s n=%d ids=%v objs=%d", label, n, ids, len(objs)))
	return ids, objs
}

// arrayLength reads the JS length property of an array-like value.
func arrayLength(eng *Engine, v NapiValue) (int32, error) {
	lenV, err := eng.GetNamedProperty(v, "length")
	if err != nil || lenV == 0 {
		release(lenV)
		return 0, fmt.Errorf("length: %v", err)
	}
	n, nerr := eng.ReadInt32(lenV)
	release(lenV)
	return n, nerr
}

// mapEntriesArray returns Array.from(map.entries()) as [key,value] pairs so a
// JS Map can be walked by index through the bridge.
func mapEntriesArray(eng *Engine, m NapiValue) (NapiValue, error) {
	iter, err := eng.CallMethod(m, "entries")
	if err != nil || iter == 0 {
		release(iter)
		return 0, fmt.Errorf("map.entries: %v", err)
	}
	defer release(iter)
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	arrCtor, err := eng.GetNamedProperty(g, "Array")
	if err != nil || arrCtor == 0 {
		release(arrCtor)
		return 0, fmt.Errorf("Array: %v", err)
	}
	defer release(arrCtor)
	fromFn, err := eng.GetNamedProperty(arrCtor, "from")
	if err != nil || fromFn == 0 {
		release(fromFn)
		return 0, fmt.Errorf("Array.from: %v", err)
	}
	defer release(fromFn)
	res, err := eng.CallFunction(arrCtor, fromFn, []NapiValue{iter})
	if err != nil || res == 0 {
		release(res)
		return 0, fmt.Errorf("Array.from: %v", err)
	}
	return res, nil
}

// readIDString reads a session id that may be a string or a number, coercing
// through the global String() function when the value is not already a string.
func readIDString(eng *Engine, v NapiValue) string {
	if s, err := eng.ReadString(v); err == nil && s != "" {
		return s
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	strFn, err := eng.GetNamedProperty(g, "String")
	if err != nil || strFn == 0 {
		release(strFn)
		return ""
	}
	defer release(strFn)
	r, err := eng.CallFunction(g, strFn, []NapiValue{v})
	if err != nil || r == 0 {
		release(r)
		return ""
	}
	defer release(r)
	s, err := eng.ReadString(r)
	if err != nil {
		return ""
	}
	return s
}

// scanGlobalSession mirrors bridge.js's global-scan: call the C shell's
// __bf_scanSession helper (one JS pass) which returns the first globalThis
// object whose getMsgService() is truthy, or null.
func scanGlobalSession(eng *Engine) (NapiValue, error) {
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	fn, err := eng.GetNamedProperty(g, "__bf_scanSession")
	if err != nil || fn == 0 {
		return 0, fmt.Errorf("__bf_scanSession missing")
	}
	defer release(fn)
	sess, err := eng.CallFunction(g, fn, nil)
	if err != nil {
		return 0, err
	}
	return sess, nil
}

// sessionReady reports whether a session is the fully wired one: its message
// and group services resolve and getGroupList does not throw the "Cannot
// convert undefined" TypeError a starter shell raises. Windows QQ answers
// nt_1 with the startup shell and nt_2 with the live login session, so a
// msg-service-only check selects the shell and the group atoms fail.
func sessionReady(eng *Engine, sess NapiValue) (bool, string) {
	lvl, msgs, reason := checkSession(eng, sess)
	if msgs != 0 {
		release(msgs)
	}
	return lvl == 2, reason
}

// checkSession grades a session: 0 unusable, 1 message+group services resolve
// (getGroupList probe threw), 2 fully wired. The returned msgs ref is owned by
// the caller and is non-zero for levels 1 and 2.
func checkSession(eng *Engine, sess NapiValue) (int, NapiValue, string) {
	if sess == 0 {
		return 0, 0, "null session"
	}
	if isNullishValue(eng, sess) {
		return 0, 0, "nullish session"
	}
	msgs, err := eng.CallMethod(sess, "getMsgService")
	if err != nil {
		release(msgs)
		return 0, 0, fmt.Sprintf("getMsgService err=%v", err)
	}
	if msgs == 0 || isNullishValue(eng, msgs) {
		release(msgs)
		return 0, 0, "getMsgService nullish"
	}
	gs, err := eng.CallMethod(sess, "getGroupService")
	if err != nil {
		release(gs)
		release(msgs)
		return 0, 0, fmt.Sprintf("getGroupService err=%v", err)
	}
	gsOK := gs != 0 && !isNullishValue(eng, gs)
	release(gs)
	if !gsOK {
		release(msgs)
		return 0, 0, "getGroupService nullish"
	}
	// Do not call getGroupList here: on this QQ build it throws TypeError even on
	// a live session, and probing it in the validation loop caused a re-grab
	// storm plus bridge timeouts. Service presence is the health criterion.
	return 2, msgs, "ok"
}

// probeGroupListener mirrors the groupList atom: register a listener and check
// getGroupList still works afterwards. It does this twice, first with a plain
// JS callback (listener shape not ours) and then with the same kind of native
// napi callback CreateFunction produces, so a failure can be attributed to the
// callback object rather than the session.
func probeGroupListener(eng *Engine, sess NapiValue) error {
	return probeGroupWithListener(eng, sess, "queue", true)
}

func probeGroupWithListener(eng *Engine, sess NapiValue, label string, queue bool) error {
	gs, err := eng.CallMethod(sess, "getGroupService")
	if err != nil || gs == 0 {
		release(gs)
		return fmt.Errorf("probe[%s] getGroupService: %v", label, err)
	}
	defer release(gs)
	if isNullishValue(eng, gs) {
		return fmt.Errorf("probe[%s] getGroupService nullish", label)
	}
	var fn NapiValue
	if queue {
		f, ferr := makeJSListener(eng, "onGroupListUpdate")
		if ferr != nil || f == 0 {
			release(f)
			return fmt.Errorf("probe[%s] makeJSListener: %v", label, ferr)
		}
		fn = f
	} else {
		f, ferr := noopFunction(eng)
		if ferr != nil || f == 0 {
			release(f)
			return fmt.Errorf("probe[%s] noop: %v", label, ferr)
		}
		fn = f
	}
	defer release(fn)
	listener, err := eng.Object()
	if err != nil || listener == 0 {
		release(listener)
		return fmt.Errorf("probe[%s] listener: %v", label, err)
	}
	defer release(listener)
	if err := eng.SetNamedProperty(listener, "onGroupListUpdate", fn); err != nil {
		return fmt.Errorf("probe[%s] set listener: %v", label, err)
	}
	lidV, err := eng.CallMethod(gs, "addKernelGroupListener", listener)
	if err != nil {
		release(lidV)
		return fmt.Errorf("probe[%s] addKernelGroupListener: %v", label, err)
	}
	lidTag := objectTag(eng, lidV)
	lid, lidErr := eng.ReadInt32(lidV)
	lidStr := ""
	if lidErr != nil {
		if s, serr := eng.ReadString(lidV); serr == nil {
			lidStr = s
		}
	}
	release(lidV)
	diagLog(fmt.Sprintf("probeGroupListener[%s] add ok lid=%d lidStr=%q lidErr=%v tag=%s", label, lid, lidStr, lidErr, lidTag))
	defer func() {
		var arg NapiValue
		var e error
		if lidStr != "" {
			arg, e = eng.String(lidStr)
		} else {
			arg, e = eng.Int32(lid)
		}
		if e != nil {
			return
		}
		r, _ := eng.CallMethod(gs, "removeKernelGroupListener", arg)
		release(arg)
		release(r)
	}()
	ga := &groupAtom{napi: eng, ser: &msgAtom{napi: eng}}
	if _, err := ga.callGetGroupList(gs, "probe["+label+"]"); err != nil {
		return err
	}
	return nil
}

// Probed group list captured while validating a session; reused by groupListSync
// when the cached session's own getGroupList throws.
var (
	probedGroupMu   sync.Mutex
	probedGroupList any
)

func setProbedGroupList(v any) {
	if v == nil {
		return
	}
	probedGroupMu.Lock()
	probedGroupList = v
	probedGroupMu.Unlock()
}

func takeProbedGroupList() any {
	probedGroupMu.Lock()
	v := probedGroupList
	probedGroupList = nil
	probedGroupMu.Unlock()
	return v
}

// callGetGroupList invokes getGroupList with the legacy bool argument and, if
// that throws, tries object argument shapes ({}, {force:false}); some QQ builds
// changed the native signature. A successful call's return value is inspected:
// it may carry the group list directly or as a Promise.
func (a *groupAtom) callGetGroupList(gs NapiValue, tag string) (any, error) {
	arg, err := a.ser.jsBool(false)
	if err != nil {
		return nil, fmt.Errorf("%s arg: %v", tag, err)
	}
	res, lerr := a.napi.CallMethod(gs, "getGroupList", arg)
	release(arg)
	if lerr == nil {
		diagLog(fmt.Sprintf("%s getGroupList(bool) ok", tag))
		return a.groupListFromReturn(res, tag+" bool"), nil
	}
	release(res)
	diagLog(fmt.Sprintf("%s getGroupList(bool) err=%v", tag, lerr))
	if obj, e := a.napi.Object(); e == nil && obj != 0 {
		r, verr := a.napi.CallMethod(gs, "getGroupList", obj)
		release(obj)
		if verr == nil {
			diagLog(fmt.Sprintf("%s getGroupList({}) ok", tag))
			return a.groupListFromReturn(r, tag+" {}"), nil
		}
		release(r)
		diagLog(fmt.Sprintf("%s getGroupList({}) err=%v", tag, verr))
	}
	if obj2, e := a.napi.Object(); e == nil && obj2 != 0 {
		if b2, e2 := a.ser.jsBool(false); e2 == nil {
			_ = a.napi.SetNamedProperty(obj2, "force", b2)
			release(b2)
		}
		r, verr := a.napi.CallMethod(gs, "getGroupList", obj2)
		release(obj2)
		if verr == nil {
			diagLog(fmt.Sprintf("%s getGroupList({force:false}) ok", tag))
			return a.groupListFromReturn(r, tag+" {force}"), nil
		}
		release(r)
		diagLog(fmt.Sprintf("%s getGroupList({force:false}) err=%v", tag, verr))
	}
	return nil, fmt.Errorf("%s getGroupList err=%v", tag, lerr)
}

// groupListFromReturn logs the getGroupList return value and, when it carries
// group entries (array, wrapper object, or Promise of one), turns it into the
// atom's {groups:[...]} reply.
func (a *groupAtom) groupListFromReturn(res NapiValue, tag string) any {
	if res == 0 {
		return nil
	}
	rtag := objectTag(a.napi, res)
	v, err := awaitIfNeeded(a.napi, a.ser, res)
	if err != nil || v == 0 {
		release(v)
		diagLog(fmt.Sprintf("%s return await err=%v", tag, err))
		return nil
	}
	raw, serr := a.ser.serValue(v, 0, map[uintptr]bool{})
	release(v)
	if serr != nil {
		diagLog(fmt.Sprintf("%s return ser err=%v tag=%s", tag, serr, rtag))
		return nil
	}
	if b, merr := json.Marshal(raw); merr == nil {
		diagLog(fmt.Sprintf("%s return tag=%s json=%s", tag, rtag, truncateRunes(string(b), 300)))
	}
	out := a.parseGroupListValue(raw)
	if out != nil {
		setProbedGroupList(out)
	}
	return out
}

func (a *groupAtom) parseGroupListValue(raw any) any {
	collect := func(arr []any) any {
		groups := make([]map[string]any, 0, len(arr))
		for _, e := range arr {
			em, _ := e.(map[string]any)
			if em == nil {
				continue
			}
			code := a.orStr(em["groupCode"], em["peerUid"], em["groupCodeStr"])
			if code == "" {
				continue
			}
			name := a.fieldStr(em["groupName"])
			if name == "" {
				name = a.fieldStr(em["peerName"])
			}
			if name == "" {
				name = a.fieldStr(em["name"])
			}
			if name == "" {
				name = decodeByteString(em["stringGroupName"])
			}
			if name == "" {
				name = decodeByteString(em["groupName"])
			}
			mc, mm, rm := a.groupMeta(em)
			g := map[string]any{
				"groupCode": code, "groupName": name,
				"memberCount": mc, "maxMember": mm, "remarkName": rm,
			}
			for _, k := range []string{"createTime", "groupCreateTime", "groupShutupExpireTime", "shutUpAllTimestamp", "isGroupFreeze", "groupMemo", "richFingerMemo", "groupGrade", "hasMemo", "isTop"} {
				if v, ok := em[k]; ok && v != nil {
					g[k] = v
				}
			}
			groups = append(groups, g)
		}
		if len(groups) > 0 {
			return map[string]any{"groups": groups}
		}
		return nil
	}
	switch x := raw.(type) {
	case []any:
		return collect(x)
	case map[string]any:
		for _, key := range []string{"groups", "groupList", "list", "data"} {
			if arr, ok := x[key].([]any); ok {
				if out := collect(arr); out != nil {
					return out
				}
			}
		}
		if sub, ok := x["result"].(map[string]any); ok {
			for _, key := range []string{"groups", "groupList", "list", "infos"} {
				if arr, ok := sub[key].([]any); ok {
					if out := collect(arr); out != nil {
						return out
					}
				}
			}
		}
		if arr, ok := x["result"].([]any); ok {
			if out := collect(arr); out != nil {
				return out
			}
		}
		if a.orStr(x["groupCode"], x["peerUid"]) != "" {
			return collect([]any{x})
		}
	}
	return nil
}

// wrapNativeCallback returns a plain JS function that forwards to the native
// napi callback. QQ's listener dispatch chokes on the bare native function
// object ("Cannot convert undefined or null to object" surfacing out of
// getGroupList); a JS wrapper keeps event delivery to Go while presenting an
// ordinary JS function to QQ.
func wrapNativeCallback(eng *Engine, fn NapiValue) (NapiValue, error) {
	if _, err := evalJS(eng, `return (function(){ if(!globalThis.__goqWrapCallback){ globalThis.__goqWrapCallback=function(fn){ return function(){ try { return fn.apply(null, arguments); } catch(e) { return undefined; } }; }; } return "1"; })()`); err != nil {
		return 0, err
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	wrap, err := eng.GetNamedProperty(g, "__goqWrapCallback")
	if err != nil || wrap == 0 || isNullishValue(eng, wrap) {
		release(wrap)
		return 0, fmt.Errorf("__goqWrapCallback missing")
	}
	defer release(wrap)
	res, err := eng.CallFunction(g, wrap, []NapiValue{fn})
	if err != nil || res == 0 {
		release(res)
		return 0, err
	}
	return res, nil
}

// noopFunction returns a plain JS function (cached on globalThis) for listener
// probes.
func noopFunction(eng *Engine) (NapiValue, error) {
	if _, err := evalJS(eng, `return (function(){ if(!globalThis.__goqNoop){ globalThis.__goqNoop=function(){}; } return "1"; })()`); err != nil {
		return 0, err
	}
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	v, err := eng.GetNamedProperty(g, "__goqNoop")
	if err != nil || v == 0 || isNullishValue(eng, v) {
		release(v)
		return 0, fmt.Errorf("__goqNoop missing")
	}
	return v, nil
}

// jsBoolValue builds a real JS boolean through Boolean(0/1); the VTable has no
// napi_get_boolean and QQ's kernel methods check the argument type strictly.
func jsBoolValue(eng *Engine, b bool) (NapiValue, error) {
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	boolCtor, err := eng.GetNamedProperty(g, "Boolean")
	if err != nil || boolCtor == 0 {
		release(boolCtor)
		return 0, err
	}
	defer release(boolCtor)
	n := int32(0)
	if b {
		n = 1
	}
	arg, err := eng.Int32(n)
	if err != nil {
		return 0, err
	}
	defer release(arg)
	return eng.CallFunction(g, boolCtor, []NapiValue{arg})
}

// isFunctionValue reports whether v is a JS function via Object.prototype.toString,
// the cheapest type check reachable through the bridge (no typeof primitive).
func isFunctionValue(eng *Engine, v NapiValue) bool {
	return objectTag(eng, v) == "[object Function]"
}

// isNullishValue reports whether v is null or undefined.
func isNullishValue(eng *Engine, v NapiValue) bool {
	switch objectTag(eng, v) {
	case "[object Null]", "[object Undefined]":
		return true
	}
	return false
}

// objectTag returns Object.prototype.toString.call(v), the shared type
// discriminator for isFunctionValue/isNullishValue.
func objectTag(eng *Engine, v NapiValue) string {
	g, err := eng.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	objCtor, err := eng.GetNamedProperty(g, "Object")
	if err != nil {
		return ""
	}
	defer release(objCtor)
	proto, err := eng.GetNamedProperty(objCtor, "prototype")
	if err != nil {
		return ""
	}
	defer release(proto)
	toStr, err := eng.GetNamedProperty(proto, "toString")
	if err != nil {
		return ""
	}
	defer release(toStr)
	r, err := eng.CallFunction(v, toStr, nil)
	if err != nil {
		return ""
	}
	defer release(r)
	s, err := eng.ReadString(r)
	if err != nil {
		return ""
	}
	return s
}
