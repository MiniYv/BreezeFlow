package main

// atoms_misc.go — the saved-sticker (emoji), online-device and QZone atom
// family, migrated one-for-one from goq.
//
// The emoji atoms ride the message service (fetchFavEmojiList/addFavEmoji/
// deleteFavEmoji/modifyFavEmojiDesc plus the OIDB sendSsoCmdReqByContend used by
// moveCustomFace); the device snapshot arrives on a temporary kernel listener;
// the QZone atoms mix napi ticket/profile/cookie access with one raw HTTPS jump
// (qzoneSKey) which goq re-implements with net/http because it runs as a
// c-archive inside QQ and cannot reach goq's https closure.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// favEmojiOut is one saved sticker as goq fetchFavEmoji mapped it; the
// field names match the JSON the OneBot layer already decodes (CustomFace).
type favEmojiOut struct {
	EmoID   int64  `json:"emoId"`
	ResID   string `json:"resId"`
	MD5     string `json:"md5"`
	URL     string `json:"url"`
	Desc    string `json:"desc"`
	EmoPath string `json:"emoPath"`
}

// moveEntry is one {emojiId, md5} pair moveCustomFace orders over.
type moveEntry struct {
	EmojiID string
	ResID   string
	MD5     string
}

// miscAtom carries the deps the misc atoms share.
type miscAtom struct {
	napi *Engine
	// mcache holds slow read replies (qzone cookies/keys, fav emoji) keyed by
	// their params, filled in the background so the getter walk never blocks.
	mcache sync.Map
	// fillInFlight dedups concurrent background fills for the same key.
	fillInFlight sync.Map
}

// registerMisc wires the family into the action table. boot.go calls it once;
// the summary wiring keeps this file free of boot.go edits.
func registerMisc(actions map[string]Action, eng *Engine, ctx *BootCtx) {
	a := &miscAtom{napi: eng}
	actions["fetchFavEmoji"] = a.fetchFavEmoji
	actions["addFavEmoji"] = a.addFavEmoji
	actions["deleteFavEmoji"] = a.deleteFavEmoji
	actions["modifyFavEmojiDesc"] = a.modifyFavEmojiDesc
	actions["moveCustomFace"] = a.moveCustomFace
	actions["getOnLineDev"] = a.getOnLineDev
	actions["qzoneClientKey"] = a.qzoneClientKey
	actions["qzoneClientKeyForce"] = a.qzoneClientKeyForce
	actions["setQQAvatar"] = a.setQQAvatar
	actions["qzoneCookies"] = a.qzoneCookies
	actions["qzoneSKey"] = a.qzoneSKey
	actions["qzonePSkey"] = a.qzonePSkey
}

// --- service objects (the same chains goq used) ----------------------

func (a *miscAtom) sess() (NapiValue, error) {
	return a.napi.LiveSession()
}

// msgs prefers the live getMsgService() instance with __bf_msgs as fallback,
// mirroring goq's msgs() chain (only the fresh service accepts listeners).
func (a *miscAtom) msgs() (NapiValue, error) {
	if s, err := a.sess(); err == nil {
		if m, merr := a.napi.CallMethod(s, "getMsgService"); merr == nil && m != 0 {
			switch a.jsTag(m) {
			case "[object Null]", "[object Undefined]":
				release(m)
			default:
				return m, nil
			}
		}
	}
	return a.napi.LiveMsgs()
}

func (a *miscAtom) profileService() (NapiValue, error) {
	s, err := a.sess()
	if err != nil {
		return 0, err
	}
	svc, err := a.napi.CallMethod(s, "getProfileService")
	if err != nil || svc == 0 {
		return 0, err
	}
	switch a.jsTag(svc) {
	case "[object Null]", "[object Undefined]":
		release(svc)
		return 0, fmt.Errorf("profile service not ready")
	}
	return svc, nil
}

func (a *miscAtom) selfUinGlobal() string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	v, err := a.napi.GetNamedProperty(g, "__bf_selfUin")
	if err != nil {
		return ""
	}
	defer release(v)
	s, err := a.napi.ReadString(v)
	if err != nil {
		return ""
	}
	return s
}

// --- type probes ------------------------------------------------------------

// jsTag returns Object.prototype.toString.call(v), the cheapest type
// discriminator reachable through the bridge (no typeof/instanceof primitive).
func (a *miscAtom) jsTag(v NapiValue) string {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	objCtor, err := a.napi.GetNamedProperty(g, "Object")
	if err != nil {
		return ""
	}
	defer release(objCtor)
	proto, err := a.napi.GetNamedProperty(objCtor, "prototype")
	if err != nil {
		return ""
	}
	defer release(proto)
	toStr, err := a.napi.GetNamedProperty(proto, "toString")
	if err != nil {
		return ""
	}
	defer release(toStr)
	r, err := a.napi.CallFunction(v, toStr, nil)
	if err != nil {
		return ""
	}
	defer release(r)
	s, err := a.napi.ReadString(r)
	if err != nil {
		return ""
	}
	return s
}

func (a *miscAtom) isFunction(v NapiValue) bool { return a.jsTag(v) == "[object Function]" }

func (a *miscAtom) isPromise(v NapiValue) bool {
	then, err := a.napi.GetNamedProperty(v, "then")
	if err != nil {
		return false
	}
	ok := a.isFunction(then)
	release(then)
	return ok
}

func (a *miscAtom) hasMethod(obj NapiValue, name string) error {
	fn, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return fmt.Errorf("%s unavailable", name)
	}
	ok := a.isFunction(fn)
	release(fn)
	if !ok {
		return fmt.Errorf("%s unavailable", name)
	}
	return nil
}

// --- value construction -----------------------------------------------------

// jsBool builds a real boolean through Boolean(0/1); the VTable has no
// napi_get_boolean, and the kernel methods read true/false strictly.
func (a *miscAtom) jsBool(b bool) (NapiValue, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	boolCtor, err := a.napi.GetNamedProperty(g, "Boolean")
	if err != nil {
		return 0, err
	}
	defer release(boolCtor)
	var arg NapiValue
	if b {
		arg, err = a.napi.Int32(1)
	} else {
		arg, err = a.napi.Int32(0)
	}
	if err != nil {
		return 0, err
	}
	defer release(arg)
	return a.napi.CallFunction(g, boolCtor, []NapiValue{arg})
}

// goToJS converts a decoded JSON value back into a native value. Numbers use
// int32 (the only number primitive in the VTable); the emoji payload fields are
// all small ints or strings.
func (a *miscAtom) goToJS(v any) (NapiValue, error) {
	switch x := v.(type) {
	case nil:
		return a.napi.Null()
	case string:
		return a.napi.String(x)
	case bool:
		return a.jsBool(x)
	case float64:
		return a.napi.Int32(int32(x))
	case int:
		return a.napi.Int32(int32(x))
	case int64:
		return a.napi.Int32(int32(x))
	case json.Number:
		n, err := strconv.ParseInt(x.String(), 10, 64)
		if err != nil {
			return 0, err
		}
		return a.napi.Int32(int32(n))
	case []any:
		arr, err := a.napi.Array(len(x))
		if err != nil {
			return 0, err
		}
		for i, el := range x {
			jv, err := a.goToJS(el)
			if err != nil {
				return 0, err
			}
			if err := a.napi.SetElement(arr, uint32(i), jv); err != nil {
				return 0, err
			}
		}
		return arr, nil
	case []string:
		arr, err := a.napi.Array(len(x))
		if err != nil {
			return 0, err
		}
		for i, s := range x {
			jv, err := a.napi.String(s)
			if err != nil {
				return 0, err
			}
			if err := a.napi.SetElement(arr, uint32(i), jv); err != nil {
				return 0, err
			}
		}
		return arr, nil
	case map[string]any:
		obj, err := a.napi.Object()
		if err != nil {
			return 0, err
		}
		for k, val := range x {
			jv, err := a.goToJS(val)
			if err != nil {
				return 0, err
			}
			if err := a.napi.SetNamedProperty(obj, k, jv); err != nil {
				return 0, err
			}
		}
		return obj, nil
	default:
		return 0, fmt.Errorf("goToJS: unsupported type %T", v)
	}
}

// bufferFromBytes builds a Node Buffer from base64 text in 32KB chunks. A
// per-byte array took tens of thousands of bridge calls for a 30KB payload and
// held the serial goq dispatch for minutes.
func bufferFromBytes(eng *Engine, bytes []byte) (NapiValue, error) {
	g, err := eng.GetGlobal()
	if err != nil {
		return 0, err
	}
	defer release(g)
	bufCtor, err := eng.GetNamedProperty(g, "Buffer")
	if err != nil || bufCtor == 0 {
		release(bufCtor)
		return 0, fmt.Errorf("Buffer unavailable: %v", err)
	}
	defer release(bufCtor)
	enc, err := eng.String("base64")
	if err != nil {
		return 0, err
	}
	defer release(enc)
	const chunk = 32 * 1024
	var result NapiValue
	for start := 0; start < len(bytes) || start == 0; start += chunk {
		end := start + chunk
		if end > len(bytes) {
			end = len(bytes)
		}
		sv, err := eng.String(base64.StdEncoding.EncodeToString(bytes[start:end]))
		if err != nil {
			release(result)
			return 0, err
		}
		part, err := eng.CallMethod(bufCtor, "from", sv, enc)
		release(sv)
		if err != nil {
			release(result)
			return 0, err
		}
		if result == 0 {
			result = part
			continue
		}
		pair, err := eng.Array(2)
		if err != nil {
			release(part)
			release(result)
			return 0, err
		}
		if err := eng.SetElement(pair, 0, result); err != nil {
			release(pair)
			release(part)
			release(result)
			return 0, err
		}
		if err := eng.SetElement(pair, 1, part); err != nil {
			release(pair)
			release(part)
			release(result)
			return 0, err
		}
		merged, err := eng.CallMethod(bufCtor, "concat", pair)
		release(pair)
		release(part)
		release(result)
		if err != nil {
			return 0, err
		}
		result = merged
	}
	return result, nil
}

// bufferFrom builds a Node Buffer from raw bytes; sendSsoCmdReqByContend needs a
// Buffer, not a plain array.
func (a *miscAtom) bufferFrom(bytes []byte) (NapiValue, error) {
	return bufferFromBytes(a.napi, bytes)
}

// --- reply helpers ----------------------------------------------------------

// awaitReply awaits a promise-or-value result. A bare (non-thenable) value makes
// AwaitPromise's then-lookup fail with a status error, which this returns as-is
// (v, still owned by the caller); a genuine rejected promise surfaces as
// errBridgeTimeout. On a resolved promise the promise ref is released here and
// the resolve value is returned (owned by the caller, release it after reading).
func (a *miscAtom) awaitReply(v NapiValue) (NapiValue, error) {
	if !a.isPromise(v) {
		return v, nil
	}
	r, err := a.napi.AwaitPromise(v)
	if err != nil {
		if errors.Is(err, ErrNoBridge) || errors.Is(err, errBridgeTimeout) || errors.Is(err, errPromiseRejected) {
			return 0, err
		}
		return v, nil
	}
	release(v)
	return r, nil
}

// jsonOf serializes a napi value through JSON.stringify. undefined/void answer
// nil, matching goq's acceptance of void success replies.
func (a *miscAtom) jsonOf(v NapiValue) (json.RawMessage, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, err
	}
	defer release(g)
	jsonObj, err := a.napi.GetNamedProperty(g, "JSON")
	if err != nil {
		return nil, err
	}
	defer release(jsonObj)
	s, err := a.napi.CallMethod(jsonObj, "stringify", v)
	if err != nil {
		return nil, err
	}
	defer release(s)
	out, err := a.napi.ReadString(s)
	if err != nil {
		return nil, err
	}
	out = strings.TrimSpace(out)
	if out == "" || out == "undefined" {
		return nil, nil
	}
	return json.RawMessage(out), nil
}

func (a *miscAtom) readStrField(obj NapiValue, name string) string {
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return ""
	}
	defer release(pv)
	s, err := a.napi.ReadString(pv)
	if err != nil {
		return ""
	}
	return s
}

func (a *miscAtom) readIntField(obj NapiValue, name string) (int, bool) {
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil {
		return 0, false
	}
	defer release(pv)
	n, err := a.napi.ReadInt32(pv)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

// toStr reproduces String(x || empty) for the reply fields: null/undefined/
// empty answer "", a string passes through, everything else renders verbatim.
func (a *miscAtom) toStr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// toInt64 reproduces Number(x) || 0 for the numeric reply fields, accepting the
// string form QQ sometimes returns for ids.
func (a *miscAtom) toInt64(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

// resultErrMsg normalises a native {result, errMsg} reply the way the three
// set-call atoms did: a null/void reply answers all-zero.
func (a *miscAtom) resultErrMsg(v NapiValue) map[string]any {
	if v == 0 {
		return map[string]any{"result": 0, "errMsg": ""}
	}
	switch a.jsTag(v) {
	case "[object Null]", "[object Undefined]":
		return map[string]any{"result": 0, "errMsg": ""}
	}
	result := 0
	if rv, err := a.napi.GetNamedProperty(v, "result"); err == nil && rv != 0 {
		result = int(a.toInt64(a.scalarString(rv)))
		release(rv)
	}
	return map[string]any{"result": result, "errMsg": a.fieldString(v, "errMsg")}
}

// scalarString converts any JS scalar to text the way String(x) does; ReadString
// alone fails on numbers and BigInt, which the emoji reply carries.
func (a *miscAtom) scalarString(v NapiValue) string {
	if v == 0 {
		return ""
	}
	switch a.jsTag(v) {
	case "[object Null]", "[object Undefined]":
		return ""
	}
	if s, err := a.napi.ReadString(v); err == nil {
		return s
	}
	g, err := a.napi.GetGlobal()
	if err != nil {
		return ""
	}
	defer release(g)
	ctor, err := a.napi.GetNamedProperty(g, "String")
	if err != nil || ctor == 0 {
		return ""
	}
	defer release(ctor)
	r, err := a.napi.CallFunction(g, ctor, []NapiValue{v})
	if err != nil || r == 0 {
		return ""
	}
	defer release(r)
	s, _ := a.napi.ReadString(r)
	return s
}

// fieldString reads one property as String(x || ”) without JSON.stringify.
func (a *miscAtom) fieldString(obj NapiValue, name string) string {
	if obj == 0 {
		return ""
	}
	pv, err := a.napi.GetNamedProperty(obj, name)
	if err != nil || pv == 0 {
		return ""
	}
	defer release(pv)
	return a.scalarString(pv)
}

// pickFavEmojiPageFn builds the JS page picker once. One JS call per page
// replaces hundreds of per-field bridge round trips that held the serial goq
// dispatch for tens of seconds on a 100-row sticker list.
var favEmojiPage struct {
	once   sync.Once
	fn     NapiValue
	moveFn NapiValue
	err    error
}

func (a *miscAtom) pickFavEmojiPageFn() (NapiValue, error) {
	favEmojiPage.once.Do(func() {
		_, err := evalJS(a.napi, `return (function(){
  function s(x){ if(x===undefined||x===null) return ''; try{ return String(x); }catch(e){ return ''; } }
  function n(x){ var v=Number(x); return isFinite(v)?v:0; }
  if(!globalThis.__goqPickFavEmojiPage) globalThis.__goqPickFavEmojiPage=function(r,start,limit){
    var total=0, rows=[];
    try{
      var list=(r && r.emojiInfoList) || [];
      total=n(list.length); if(total<0) total=0; if(total>2000) total=2000;
      var a=n(start); if(a<0) a=0;
      var lim=n(limit); if(lim<=0) lim=60; if(lim>100) lim=100;
      var end=Math.min(total, a+lim);
      var bytes=32;
      for(var i=a;i<end;i++){
        var e=list[i]||{};
        var emo=s(e.emoId), eid=s(e.emojiId);
        var row={emoId:emo.slice(0,64), emojiId:eid.slice(0,64), resId:s(e.resId).slice(0,256), md5:s(e.md5).slice(0,128), url:s(e.url).slice(0,1024), desc:s(e.desc).slice(0,256), emoPath:s(e.emoPath).slice(0,512)};
        var js=JSON.stringify(row), bw=0;
        try{ bw=encodeURIComponent(js).length; }catch(err){ bw=js.length*3; }
        if(rows.length>0 && bytes+bw+1>50000) break;
        rows.push(row); bytes+=bw+1;
      }
      return JSON.stringify({total:total, next:a+rows.length, rows:rows});
    }catch(e){ return JSON.stringify({total:total, next:0, rows:[], err:String(e).slice(0,160)}); }
  };
  if(!globalThis.__goqPickFavEmojiMovePage) globalThis.__goqPickFavEmojiMovePage=function(r,start,limit){
    var total=0, rows=[];
    try{
      var list=(r && r.emojiInfoList) || [];
      total=n(list.length); if(total<0) total=0; if(total>2000) total=2000;
      var a=n(start); if(a<0) a=0;
      var lim=n(limit); if(lim<=0) lim=200; if(lim>300) lim=300;
      var end=Math.min(total, a+lim);
      var bytes=32;
      for(var i=a;i<end;i++){
        var e=list[i]||{};
        var row={emoId:s(e.emoId).slice(0,32), emojiId:s(e.emojiId).slice(0,128), resId:s(e.resId).slice(0,128), md5:s(e.md5).slice(0,64)};
        var js=JSON.stringify(row), bw=0;
        try{ bw=encodeURIComponent(js).length; }catch(err){ bw=js.length*3; }
        if(rows.length>0 && bytes+bw+1>50000) break;
        rows.push(row); bytes+=bw+1;
      }
      return JSON.stringify({total:total, next:a+rows.length, rows:rows});
    }catch(e){ return JSON.stringify({total:total, next:0, rows:[], err:String(e).slice(0,160)}); }
  };
  return "1";
})()`)
		if err != nil {
			favEmojiPage.err = err
			return
		}
		g, gerr := a.napi.GetGlobal()
		if gerr != nil {
			favEmojiPage.err = gerr
			return
		}
		defer release(g)
		fn, ferr := a.napi.GetNamedProperty(g, "__goqPickFavEmojiPage")
		if ferr != nil || fn == 0 {
			release(fn)
			favEmojiPage.err = fmt.Errorf("__goqPickFavEmojiPage missing: %v", ferr)
			return
		}
		protectRef(fn)
		favEmojiPage.fn = fn
		mfn, merr := a.napi.GetNamedProperty(g, "__goqPickFavEmojiMovePage")
		if merr != nil || mfn == 0 {
			release(mfn)
			favEmojiPage.err = fmt.Errorf("__goqPickFavEmojiMovePage missing: %v", merr)
			return
		}
		protectRef(mfn)
		favEmojiPage.moveFn = mfn
	})
	return favEmojiPage.fn, favEmojiPage.err
}

// moveFaceJS holds the one-time inline JS helper that chains the two move
// OIDB calls with Promise.then and leaves the result in __goqMoveResult.
var moveFaceJS struct {
	once sync.Once
	fn   NapiValue
	err  error
}

func (a *miscAtom) moveFaceStartFn() (NapiValue, error) {
	moveFaceJS.once.Do(func() {
		_, err := evalJS(a.napi, `return (function(){
  if(!globalThis.__goqMoveFaceStart) globalThis.__goqMoveFaceStart=function(m,cmd1,buf1,cmd2,buf2){
    function put(o){ try{ globalThis.__goqMoveResult=JSON.stringify(o); }catch(e){} }
    put({status:'wait1', result:0, errMsg:'', stage1:''});
    try{
      var p1=m.sendSsoCmdReqByContend(cmd1,buf1);
      Promise.resolve(p1).then(function(r1){
        put({status:'wait2', result:0, errMsg:'', stage1:(r1 && r1.result!==undefined && r1.result!==null)?String(r1.result):''});
        return m.sendSsoCmdReqByContend(cmd2,buf2);
      }).then(function(r2){
        var res=(r2 && typeof r2.result==='number')?r2.result:0;
        var em=(r2 && r2.errMsg)?String(r2.errMsg):'';
        put({status:'done', result:res, errMsg:em, stage1:''});
      }).catch(function(e){
        put({status:'error', result:-1, errMsg:String(e&&e.message?e.message:e).slice(0,300), stage1:''});
      });
      return "1";
    }catch(e){
      put({status:'error', result:-1, errMsg:String(e&&e.message?e.message:e).slice(0,300), stage1:''});
      return "1";
    }
  };
  return "1";
})()`)
		if err != nil {
			moveFaceJS.err = err
			return
		}
		g, gerr := a.napi.GetGlobal()
		if gerr != nil {
			moveFaceJS.err = gerr
			return
		}
		defer release(g)
		fn, ferr := a.napi.GetNamedProperty(g, "__goqMoveFaceStart")
		if ferr != nil || fn == 0 {
			release(fn)
			moveFaceJS.err = fmt.Errorf("__goqMoveFaceStart missing: %v", ferr)
			return
		}
		protectRef(fn)
		moveFaceJS.fn = fn
	})
	return moveFaceJS.fn, moveFaceJS.err
}

// orderEmojiJS holds the inline JS helper that calls the native orderEmoji
// method and records its Promise result in __goqMoveResult.
var orderEmojiJS struct {
	once sync.Once
	fn   NapiValue
	err  error
}

func (a *miscAtom) orderEmojiStartFn() (NapiValue, error) {
	orderEmojiJS.once.Do(func() {
		_, err := evalJS(a.napi, `return (function(){
  if(!globalThis.__goqMoveFaceOrder) globalThis.__goqMoveFaceOrder=function(m,kind,payload){
    function put(o){ try{ globalThis.__goqMoveResult=JSON.stringify(o); }catch(e){} }
    put({status:'running', result:0, errMsg:'', raw:''});
    try{
      var arg;
      if(kind==='single'){ arg=payload; }
      else if(kind==='object'){
        arg=(payload==='')?[]:payload.split('\n').map(function(line){
          var p=line.split('\t'); return {emojiId:p[0]||'', md5:p[1]||''};
        });
      } else {
        arg=(payload==='')?[]:payload.split('\n');
      }
      var p=m.orderEmoji(arg);
      function finish(r){
        var res=0, em='', raw='';
        try{ raw=JSON.stringify(r); }catch(e){ raw=String(r); }
        if(raw && raw.length>400) raw=raw.slice(0,400);
        if(r && typeof r==='object'){
          if(typeof r.result==='number') res=r.result;
          else if(typeof r.errCode==='number') res=r.errCode;
          if(r.errMsg!==undefined && r.errMsg!==null) em=String(r.errMsg);
          else if(r.err!==undefined && r.err!==null) em=String(r.err);
        }
        put({status:'done', result:res, errMsg:em, raw:raw});
      }
      if(p && typeof p.then==='function'){
        Promise.resolve(p).then(finish).catch(function(e){
          put({status:'error', result:-1, errMsg:String(e&&e.message?e.message:e).slice(0,300), raw:''});
        });
      } else {
        finish(p);
      }
      return "1";
    }catch(e){
      put({status:'error', result:-1, errMsg:String(e&&e.message?e.message:e).slice(0,300), raw:''});
      return "1";
    }
  };
  return "1";
})()`)
		if err != nil {
			orderEmojiJS.err = err
			return
		}
		g, gerr := a.napi.GetGlobal()
		if gerr != nil {
			orderEmojiJS.err = gerr
			return
		}
		defer release(g)
		fn, ferr := a.napi.GetNamedProperty(g, "__goqMoveFaceOrder")
		if ferr != nil || fn == 0 {
			release(fn)
			orderEmojiJS.err = fmt.Errorf("__goqMoveFaceOrder missing: %v", ferr)
			return
		}
		protectRef(fn)
		orderEmojiJS.fn = fn
	})
	return orderEmojiJS.fn, orderEmojiJS.err
}

// orderEmojiPayload encodes one probe shape into a single bridge string; the JS
// helper splits it into the array argument there, so 500 items cost 2 calls.
func (a *miscAtom) orderEmojiPayload(ordered []moveEntry, shape string) (string, string, error) {
	if shape == "single" {
		s := ordered[0].ResID
		if s == "" {
			s = ordered[0].EmojiID
		}
		return s, fmt.Sprintf("single=%q", s), nil
	}
	ids := make([]string, 0, len(ordered))
	var payload string
	if shape == "md5" {
		for _, e := range ordered {
			ids = append(ids, e.MD5)
		}
		payload = strings.Join(ids, "\n")
	} else if shape == "object" {
		lines := make([]string, 0, len(ordered))
		for _, e := range ordered {
			ids = append(ids, e.EmojiID)
			lines = append(lines, e.EmojiID+"\t"+e.MD5)
		}
		payload = strings.Join(lines, "\n")
	} else {
		for _, e := range ordered {
			s := e.ResID
			if s == "" {
				s = e.EmojiID
			}
			ids = append(ids, s)
		}
		payload = strings.Join(ids, "\n")
	}
	if len(payload) >= 60000 {
		return "", "", fmt.Errorf("%s payload too big (%d bytes)", shape, len(payload))
	}
	first := ids
	if len(first) > 2 {
		first = first[:2]
	}
	summary := fmt.Sprintf("%s n=%d first=[%s] bytes=%d", shape, len(ordered), truncateRunes(strings.Join(first, ","), 160), len(payload))
	return payload, summary, nil
}

// runOrderEmoji invokes the JS orderEmoji helper and polls its bounded result.
func (a *miscAtom) runOrderEmoji(m, kind, payload NapiValue, shape string) (int, string, string, error) {
	fn, err := a.orderEmojiStartFn()
	if err != nil {
		return 0, "", "", err
	}
	r, err := a.napi.CallFunction(fn, fn, []NapiValue{m, kind, payload})
	if err != nil {
		return 0, "", "", err
	}
	release(r)
	deadline := time.Now().Add(8 * time.Second)
	last := ""
	for {
		raw := readGlobalString(a.napi, "__goqMoveResult")
		if raw != "" {
			var st struct {
				Status string `json:"status"`
				Result int    `json:"result"`
				ErrMsg string `json:"errMsg"`
				Raw    string `json:"raw"`
			}
			if json.Unmarshal([]byte(raw), &st) == nil {
				if st.Status != last {
					last = st.Status
				}
				if st.Status == "done" || st.Status == "error" {
					return st.Result, st.ErrMsg, st.Raw, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return 0, "", "", fmt.Errorf("orderEmoji %s timeout at status=%s", shape, last)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// readEmojiMaps reads emojiInfoList in small bounded JS pages; each page is
// capped under the bridge string limit so one bridge call returns it.
func (a *miscAtom) readEmojiMaps(r NapiValue, maxCount int) ([]map[string]any, error) {
	fn, err := a.pickFavEmojiPageFn()
	if err != nil {
		return nil, err
	}
	return a.readEmojiPages(r, maxCount, fn, 60, 8*time.Second)
}

// readEmojiMoveMaps is the compact-field variant for moveCustomFace (200 rows
// per page, no url/desc/emoPath) so a 500-row scan needs only ~3 pages.
func (a *miscAtom) readEmojiMoveMaps(r NapiValue, maxCount int) ([]map[string]any, error) {
	if _, err := a.pickFavEmojiPageFn(); err != nil {
		return nil, err
	}
	return a.readEmojiPages(r, maxCount, favEmojiPage.moveFn, 200, 15*time.Second)
}

func (a *miscAtom) readEmojiPages(r NapiValue, maxCount int, fn NapiValue, pageSize int, scanBudget time.Duration) ([]map[string]any, error) {
	if r == 0 {
		return []map[string]any{}, nil
	}
	if maxCount <= 0 {
		maxCount = 100
	}
	if maxCount > 2000 {
		maxCount = 2000
	}
	out := make([]map[string]any, 0)
	start := 0
	total := -1
	deadline := time.Now().Add(scanBudget)
	for len(out) < maxCount {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("fav emoji scan timeout after %d rows", len(out))
		}
		sv, err := a.napi.Int32(int32(start))
		if err != nil {
			return nil, err
		}
		lv, err := a.napi.Int32(int32(pageSize))
		if err != nil {
			release(sv)
			return nil, err
		}
		res, err := a.napi.CallFunction(fn, fn, []NapiValue{r, sv, lv})
		release(sv)
		release(lv)
		if err != nil || res == 0 {
			release(res)
			return nil, fmt.Errorf("fav emoji page call: %v", err)
		}
		s, rerr := a.napi.ReadString(res)
		release(res)
		if rerr != nil {
			return nil, rerr
		}
		if len(s) >= bridgeStringCap {
			return nil, fmt.Errorf("fav emoji page exceeded bridge cap")
		}
		var page struct {
			Total int              `json:"total"`
			Next  int              `json:"next"`
			Err   string           `json:"err"`
			Rows  []map[string]any `json:"rows"`
		}
		if jerr := json.Unmarshal([]byte(s), &page); jerr != nil {
			return nil, fmt.Errorf("fav emoji page parse: %w", jerr)
		}
		if page.Err != "" {
			return nil, fmt.Errorf("fav emoji pick: %s", page.Err)
		}
		if page.Total >= 0 {
			total = page.Total
		}
		for _, row := range page.Rows {
			out = append(out, row)
			if len(out) >= maxCount {
				break
			}
		}
		if len(page.Rows) == 0 || page.Next <= start {
			break
		}
		start = page.Next
		if total >= 0 && (start >= total || len(out) >= total) {
			break
		}
	}
	return out, nil
}

// fetchEmojiRaw runs fetchFavEmojiList(empty, count, true, true) and returns
// the raw descriptor rows; fetchFavEmoji and moveCustomFace both use it.
func (a *miscAtom) fetchEmojiRaw(m NapiValue, count int) ([]map[string]any, error) {
	return a.fetchEmojiRawMode(m, count, false)
}

func (a *miscAtom) fetchEmojiMoveRaw(m NapiValue, count int) ([]map[string]any, error) {
	return a.fetchEmojiRawMode(m, count, true)
}

func (a *miscAtom) fetchEmojiRawMode(m NapiValue, count int, lean bool) ([]map[string]any, error) {
	empty, err := a.napi.String("")
	if err != nil {
		return nil, err
	}
	nv, err := a.napi.Int32(int32(count))
	if err != nil {
		return nil, err
	}
	t1, err := a.jsBool(true)
	if err != nil {
		return nil, err
	}
	t2, err := a.jsBool(true)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "fetchFavEmojiList", empty, nv, t1, t2)
	if err != nil {
		return nil, err
	}
	// awaitIfNeeded skips non-settling thenables that already carry .result.
	v, err := awaitIfNeeded(a.napi, &msgAtom{napi: a.napi}, r)
	if err != nil {
		diagLog(fmt.Sprintf("fetchFavEmojiList await err=%v", err))
		return nil, err
	}
	diagLog(fmt.Sprintf("fetchFavEmojiList reply ready count=%d lean=%v", count, lean))
	var out []map[string]any
	if lean {
		out, err = a.readEmojiMoveMaps(v, count)
	} else {
		out, err = a.readEmojiMaps(v, count)
	}
	if err == nil && len(out) > 0 && !lean {
		row := out[0]
		diagLog(fmt.Sprintf("favEmoji first emoId=%v emojiId=%v resId=%v md5=%v emoPath=%v", row["emoId"], row["emojiId"], row["resId"], row["md5"], row["emoPath"]))
	}
	if err == nil && len(out) == 0 {
		if raw, serr := (&msgAtom{napi: a.napi}).serValue(v, 0, map[uintptr]bool{}); serr == nil {
			if b, jerr := json.Marshal(raw); jerr == nil {
				diagLog(fmt.Sprintf("fetchFavEmojiList empty raw=%s", truncateRunes(string(b), 500)))
			}
		}
	}
	release(v)
	return out, err
}

// encodeURIComponent reproduces JS encodeURIComponent (escape all but the
// RFC3986 unreserved set plus !*'()), which the ptlogin2 jump path expects.
func (a *miscAtom) encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '!' || c == '~' || c == '*' || c == '\'' || c == '(' || c == ')' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}

// --- emoji atoms ------------------------------------------------------------

// fetchFavEmoji lists the saved stickers with the exact field mapping goq
// applied (Number(emoId) || 0, String(x || empty) for the rest). The slow
// fetchFavEmojiList walk runs in the background and the reply is cached by count,
// so a repeated command never blocks on QQ's getter walk.
func (a *miscAtom) fetchFavEmoji(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	count := argInt(args, 0)
	if count <= 0 {
		count = 100
	}
	key := fmt.Sprintf("favEmoji:%d", count)
	if v, ok := a.mcache.Load(key); ok {
		if out, ok := v.([]favEmojiOut); ok {
			return out, nil
		}
	}
	out, err := a.favEmojiSync(count)
	if err != nil {
		return nil, err
	}
	a.mcache.Store(key, out)
	return out, nil
}

// favEmojiSync runs the slow fetchFavEmojiList walk and returns the mapped list.
func (a *miscAtom) favEmojiSync(count int) ([]favEmojiOut, error) {
	diagLog(fmt.Sprintf("favEmojiSync start count=%d", count))
	m, err := a.msgs()
	if err != nil {
		diagLog(fmt.Sprintf("favEmojiSync msgs err=%v", err))
		return nil, err
	}
	if err := a.hasMethod(m, "fetchFavEmojiList"); err != nil {
		diagLog(fmt.Sprintf("favEmojiSync hasMethod err=%v", err))
		return nil, err
	}
	list, err := a.fetchEmojiRaw(m, count)
	if err != nil {
		diagLog(fmt.Sprintf("favEmojiSync fetchEmojiRaw err=%v", err))
		return nil, err
	}
	out := make([]favEmojiOut, 0, len(list))
	for _, e := range list {
		out = append(out, favEmojiOut{
			EmoID:   a.toInt64(e["emoId"]),
			ResID:   a.toStr(e["resId"]),
			MD5:     a.toStr(e["md5"]),
			URL:     a.toStr(e["url"]),
			Desc:    a.toStr(e["desc"]),
			EmoPath: a.toStr(e["emoPath"]),
		})
	}
	diagLog(fmt.Sprintf("favEmojiSync done n=%d", len(out)))
	return out, nil
}

// invalidateFavEmojiCache drops cached sticker lists after any mutation.
func (a *miscAtom) invalidateFavEmojiCache() {
	a.mcache.Range(func(k, _ any) bool {
		if s, ok := k.(string); ok && strings.HasPrefix(s, "favEmoji:") {
			a.mcache.Delete(k)
		}
		return true
	})
}

// addFavEmoji uploads one image into the saved stickers.
func (a *miscAtom) addFavEmoji(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "addFavEmoji"); err != nil {
		return nil, err
	}
	arg := argMap(args, 0)
	jv, err := a.goToJS(arg)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "addFavEmoji", jv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.resultErrMsg(v)
	// Log one compact line so live tests can see the real native reply.
	if raw, serr := (&msgAtom{napi: a.napi}).serValue(v, 0, map[uintptr]bool{}); serr == nil {
		if b, jerr := json.Marshal(raw); jerr == nil {
			diagLog(fmt.Sprintf("addFavEmoji raw=%s", truncateRunes(string(b), 400)))
		}
	}
	release(v)
	if a.toInt64(out["result"]) == 0 {
		a.invalidateFavEmojiCache()
	}
	return out, nil
}

// deleteFavEmoji removes saved stickers by resId.
func (a *miscAtom) deleteFavEmoji(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "deleteFavEmoji"); err != nil {
		return nil, err
	}
	ids := argStrings(args, 0)
	if ids == nil {
		ids = []string{}
	}
	jv, err := a.goToJS(ids)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "deleteFavEmoji", jv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.resultErrMsg(v)
	if raw, serr := (&msgAtom{napi: a.napi}).serValue(v, 0, map[uintptr]bool{}); serr == nil {
		if b, jerr := json.Marshal(raw); jerr == nil {
			diagLog(fmt.Sprintf("deleteFavEmoji raw=%s", truncateRunes(string(b), 400)))
		}
	}
	release(v)
	if a.toInt64(out["result"]) == 0 {
		a.invalidateFavEmojiCache()
	}
	return out, nil
}

// modifyFavEmojiDesc rewrites one sticker's remark.
func (a *miscAtom) modifyFavEmojiDesc(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "modifyFavEmojiDesc"); err != nil {
		return nil, err
	}
	items := argArray(args, 0)
	if items == nil {
		items = []any{}
	}
	jv, err := a.goToJS(items)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(m, "modifyFavEmojiDesc", jv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.resultErrMsg(v)
	if raw, serr := (&msgAtom{napi: a.napi}).serValue(v, 0, map[uintptr]bool{}); serr == nil {
		if b, jerr := json.Marshal(raw); jerr == nil {
			diagLog(fmt.Sprintf("modifyFavEmojiDesc raw=%s", truncateRunes(string(b), 400)))
		}
	}
	release(v)
	if a.toInt64(out["result"]) == 0 {
		a.invalidateFavEmojiCache()
	}
	return out, nil
}

// moveCustomFace reorders the saved-sticker list over OIDB: 0x902f (order
// instruction) then 0x902e opType=2 (upload the new full order). The target is
// matched by emojiId or md5 (case-insensitive) and moved to the front.
func (a *miscAtom) moveCustomFace(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	emojiID := argString(args, 0)
	m, err := a.msgs()
	if err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "sendSsoCmdReqByContend"); err != nil {
		return nil, err
	}
	if err := a.hasMethod(m, "fetchFavEmojiList"); err != nil {
		return nil, err
	}
	const ver = "9.9.26"
	t0 := time.Now()
	const moveBudget = 25 * time.Second
	const fetchBudget = 20 * time.Second
	type emojiFetch struct {
		list []map[string]any
		err  error
	}
	fch := make(chan emojiFetch, 1)
	go func() {
		l, ferr := a.fetchEmojiMoveRaw(m, 500)
		fch <- emojiFetch{list: l, err: ferr}
	}()
	var list []map[string]any
	select {
	case fr := <-fch:
		if fr.err != nil {
			return nil, fr.err
		}
		list = fr.list
	case <-time.After(fetchBudget):
		diagLog("moveCustomFace fetchFavEmojiList timeout; giving up")
		return nil, fmt.Errorf("moveCustomFace fetch timeout")
	}
	want := strings.TrimSpace(emojiID)
	entries := make([]moveEntry, 0, len(list))
	targetIdx := -1
	for i, it := range list {
		eid := a.toStr(it["emojiId"])
		if eid == "" {
			eid = a.toStr(it["resId"])
		}
		resID := a.toStr(it["resId"])
		emoID := a.toStr(it["emoId"])
		md5 := a.toStr(it["md5"])
		entries = append(entries, moveEntry{EmojiID: eid, ResID: resID, MD5: md5})
		if i < 3 {
			diagLog(fmt.Sprintf("moveCustomFace row[%d] emoId=%q emojiId=%q resId=%q md5=%q", i, emoID, eid, resID, md5))
		}
		if targetIdx < 0 && (eid == want || resID == want || emoID == want || strings.EqualFold(md5, want)) {
			targetIdx = i
		}
	}
	if targetIdx < 0 {
		return nil, fmt.Errorf("custom face not found: %s (rows=%d)", emojiID, len(list))
	}
	target := entries[targetIdx]
	diagLog(fmt.Sprintf("moveCustomFace face=%s rows=%d target=%q md5=%q", emojiID, len(list), target.EmojiID, target.MD5))
	ordered := []moveEntry{target}
	for i, e := range entries {
		if i != targetIdx {
			ordered = append(ordered, e)
		}
	}

	if a.hasMethod(m, "orderEmoji") == nil {
		lastErr := ""
		for _, shape := range []string{"resId", "md5", "object", "single"} {
			payload, summary, aerr := a.orderEmojiPayload(ordered, shape)
			if aerr != nil {
				diagLog(fmt.Sprintf("moveCustomFace orderEmoji shape=%s build err=%v", shape, aerr))
				lastErr = aerr.Error()
				continue
			}
			kindV, kerr := a.napi.String(shape)
			if kerr != nil {
				return nil, kerr
			}
			payloadV, perr := a.napi.String(payload)
			if perr != nil {
				release(kindV)
				return nil, perr
			}
			res, emsg, raw, rerr := a.runOrderEmoji(m, kindV, payloadV, shape)
			release(kindV)
			release(payloadV)
			elapsed := time.Since(t0)
			if rerr != nil {
				diagLog(fmt.Sprintf("moveCustomFace orderEmoji shape=%s summary=%s err=%v cost=%v", shape, summary, rerr, elapsed))
				return nil, fmt.Errorf("moveCustomFace orderEmoji %s: %w", shape, rerr)
			}
			diagLog(fmt.Sprintf("moveCustomFace orderEmoji shape=%s summary=%s result=%d errMsg=%q raw=%q cost=%v", shape, summary, res, emsg, raw, elapsed))
			if res == 0 {
				a.invalidateFavEmojiCache()
				diagLog(fmt.Sprintf("moveCustomFace done face=%s orderEmoji shape=%s cost=%v", emojiID, shape, time.Since(t0)))
				return map[string]any{"result": 0, "errMsg": ""}, nil
			}
			lastErr = emsg
			if lastErr == "" {
				lastErr = fmt.Sprintf("result=%d", res)
			}
		}
		if lastErr == "" {
			lastErr = "all orderEmoji shapes failed"
		}
		return nil, fmt.Errorf("moveCustomFace orderEmoji failed: %s", lastErr)
	}

	// 0x902f: env = pbBytes(1, pbUint(1,1024)+pbStr(2,ver)+pbStr(3,ver)), then
	// order body appends pbStr(2, emojiId)+pbUint(3,1).
	envInner := append(pbUint(1, 1024), pbStr(2, ver)...)
	envInner = append(envInner, pbStr(3, ver)...)
	orderBody := pbBytes(1, envInner)
	orderBody = append(orderBody, pbStr(2, target.EmojiID)...)
	orderBody = append(orderBody, pbUint(3, 1)...)

	// 0x902e: moveBody = pbUint(1,1)+pbStr(2,ver)+pbUint(3,2), then one
	// pbBytes(4, pbStr(1,emojiId)+pbStr(2,md5)) per ordered entry.
	moveBody := append(pbUint(1, 1), pbStr(2, ver)...)
	moveBody = append(moveBody, pbUint(3, 2)...)
	for _, e := range ordered {
		ee := append(pbStr(1, e.EmojiID), pbStr(2, e.MD5)...)
		moveBody = append(moveBody, pbBytes(4, ee)...)
	}
	buf1, err := a.bufferFrom(orderBody)
	if err != nil {
		return nil, err
	}
	buf2, err := a.bufferFrom(moveBody)
	if err != nil {
		return nil, err
	}
	cmd1, err := a.napi.String("OidbSvcTrpcTcp.0x902f_1")
	if err != nil {
		return nil, err
	}
	cmd2, err := a.napi.String("OidbSvcTrpcTcp.0x902e_1")
	if err != nil {
		return nil, err
	}
	defer release(cmd1)
	defer release(cmd2)
	defer release(buf1)
	defer release(buf2)
	if elapsed := time.Since(t0); elapsed > moveBudget {
		diagLog(fmt.Sprintf("moveCustomFace past budget (%v); still starting chain", elapsed))
	}
	fn, err := a.moveFaceStartFn()
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallFunction(fn, fn, []NapiValue{m, cmd1, buf1, cmd2, buf2})
	if err != nil {
		return nil, err
	}
	release(r)
	// Poll JS global for the chained result; bounded and never awaits the
	// native Promise through the bridge.
	const chainBudget = 15 * time.Second
	deadline := time.Now().Add(chainBudget)
	last := ""
	for {
		raw := readGlobalString(a.napi, "__goqMoveResult")
		if raw != "" {
			var st struct {
				Status string `json:"status"`
				Result int    `json:"result"`
				ErrMsg string `json:"errMsg"`
				Stage1 string `json:"stage1"`
			}
			if json.Unmarshal([]byte(raw), &st) == nil {
				if st.Status != last {
					last = st.Status
					diagLog(fmt.Sprintf("moveCustomFace chain status=%s stage1=%q result=%d errMsg=%q cost=%v", st.Status, st.Stage1, st.Result, st.ErrMsg, time.Since(t0)))
				}
				switch st.Status {
				case "done":
					if st.Result != 0 {
						msg := st.ErrMsg
						if msg == "" {
							msg = fmt.Sprintf("result=%d", st.Result)
						}
						return nil, fmt.Errorf("moveCustomFace: %s", msg)
					}
					a.invalidateFavEmojiCache()
					diagLog(fmt.Sprintf("moveCustomFace done face=%s cost=%v", emojiID, time.Since(t0)))
					return map[string]any{"result": 0, "errMsg": ""}, nil
				case "error":
					msg := st.ErrMsg
					if msg == "" {
						msg = "helper error"
					}
					return nil, fmt.Errorf("moveCustomFace: %s", msg)
				}
			}
		}
		if time.Now().After(deadline) {
			diagLog(fmt.Sprintf("moveCustomFace chain timeout stage=%s cost=%v", last, time.Since(t0)))
			return nil, fmt.Errorf("moveCustomFace chain timeout at stage=%s", last)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// --- online device atom -----------------------------------------------------

// getOnLineDev answers through a temporary kernel listener, not its return
// value; a 15s deadline mirrors goq's setTimeout.
func (a *miscAtom) getOnLineDev(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	const key = "onLineDev"
	if argBool(args, 0) {
		// no_cache must not serve or wait on a stale in-flight fill.
		a.mcache.Delete(key)
		a.fillInFlight.Delete(key)
		if v := a.onLineDevSync(); v != nil {
			a.mcache.Store(key, v)
			return v, nil
		}
		return map[string]any{"clients": []any{}, "err": "timeout"}, nil
	}
	if v := asyncCache(&a.mcache, &a.fillInFlight, key, func() any { return a.onLineDevSync() }); v != nil {
		return v, nil
	}
	return map[string]any{"clients": []any{}, "err": "pending"}, nil
}

func (a *miscAtom) onLineDevSync() any {
	m, err := a.msgs()
	if err != nil {
		return nil
	}
	if err := a.hasMethod(m, "getOnLineDev"); err != nil {
		return nil
	}
	br := currentBridge()
	if br == nil || br.submit == nil || br.readEvent == nil || br.hub == nil {
		return nil
	}
	cbID, ch := br.hub.register()
	defer br.hub.unregister(cbID)

	cb, err := a.napi.CreateFunction("onLineDev", int32(cbID))
	if err != nil {
		return nil
	}
	defer release(cb)
	listener, err := a.napi.Object()
	if err != nil {
		return nil
	}
	defer release(listener)
	if err := a.napi.SetNamedProperty(listener, "onLineDev", cb); err != nil {
		return nil
	}
	lidV, err := a.napi.CallMethod(m, "addKernelMsgListener", listener)
	if err != nil {
		return nil
	}
	defer release(lidV)
	lid, _ := a.napi.ReadInt32(lidV)
	defer func() {
		lidArg, e := a.napi.Int32(lid)
		if e != nil {
			return
		}
		defer release(lidArg)
		_, _ = a.napi.CallMethod(m, "removeKernelMsgListener", lidArg)
	}()

	if rr, err := a.napi.CallMethod(m, "getOnLineDev"); err != nil {
		return nil
	} else {
		release(rr)
	}

	select {
	case ev := <-ch:
		r, _ := a.onLineDevReply(ev)
		return r
	case <-time.After(15 * time.Second):
		return nil
	}
}

// onLineDevReply decodes the listener payload and folds the device list into the
// deduped {app_id, device_name, device_kind} shape goq normalize() built.
func (a *miscAtom) onLineDevReply(ev *CallbackEvent) (any, error) {
	if ev == nil || len(ev.Args) == 0 {
		return map[string]any{"clients": []any{}, "err": "no data"}, nil
	}
	data, err := a.napi.argToValue(ev.Args[0])
	if err != nil {
		return map[string]any{"clients": []any{}, "err": err.Error()}, nil
	}
	defer release(data)
	raw, err := a.jsonOf(data)
	if err != nil || len(raw) == 0 {
		return map[string]any{"clients": []any{}, "err": "no data"}, nil
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return map[string]any{"clients": []any{}, "err": err.Error()}, nil
	}
	kindName := map[string]string{"computer": "电脑", "phone": "手机", "pad": "平板", "unknown": "未知设备"}
	seen := map[string]bool{}
	clients := make([]map[string]any, 0, len(list))
	for _, d := range list {
		kind := a.onLineDevKind(a.toInt64(d["clientType"]))
		if seen[kind] {
			continue
		}
		seen[kind] = true
		name := a.toStr(d["deviceName"])
		if name == "" {
			name = a.toStr(d["appName"])
		}
		if name == "" {
			name = kindName[kind]
		}
		clients = append(clients, map[string]any{
			"app_id":      a.toInt64(d["appId"]),
			"device_name": name,
			"device_kind": kind,
		})
	}
	return map[string]any{"clients": clients}, nil
}

// onLineDevKind maps a client-type byte to goq's kindOf bucket.
func (a *miscAtom) onLineDevKind(ct int64) string {
	switch int(ct) & 0xff {
	case 1, 5, 15:
		return "computer"
	case 2, 3, 4, 6, 7, 12:
		return "phone"
	case 8, 9, 10, 11, 13:
		return "pad"
	}
	return "unknown"
}

// --- QZone atoms ------------------------------------------------------------

// qzoneClientKeyTTL bounds how long the cached client key is trusted. The key
// expires on the server side; once it does, ssl.ptlogin2.qq.com/jump answers
// 404 until a fresh key is fetched.
const qzoneClientKeyTTL = 10 * time.Minute

// qzoneClientKey answers the login client key through a cached fill, re-walking
// the service/method chain only after the cached key has passed its TTL.
func (a *miscAtom) qzoneClientKey(params json.RawMessage) (any, error) {
	const key = "clientKey"
	const expKey = "clientKeyExp"
	if v, ok := a.mcache.Load(key); ok {
		exp, _ := a.mcache.Load(expKey)
		if e, ok := exp.(int64); ok && time.Now().Unix() < e {
			return v, nil
		}
	}
	out, err := a.qzoneClientKeySync()
	if err == nil {
		a.mcache.Store(key, out)
		a.mcache.Store(expKey, time.Now().Add(qzoneClientKeyTTL).Unix())
	}
	return out, err
}

// qzoneClientKeyForce re-fetches the client key, bypassing the cache, and
// refreshes the cached copy so the next qzoneClientKey call returns the fresh
// key. It is used when the jump endpoint rejects a stale key with 404.
func (a *miscAtom) qzoneClientKeyForce(params json.RawMessage) (any, error) {
	var old string
	if v, ok := a.mcache.Load("clientKey"); ok {
		old, _ = v.(string)
	}
	out, err := a.qzoneClientKeyForceSync()
	if err != nil {
		return nil, err
	}
	fresh, _ := out.(string)
	diagLog(fmt.Sprintf("qzoneClientKeyForce changed=%v oldLen=%d freshLen=%d forceOnlyKey=%v",
		fresh != old, len(old), len(fresh), fresh != ""))
	a.mcache.Store("clientKey", out)
	a.mcache.Store("clientKeyExp", time.Now().Add(qzoneClientKeyTTL).Unix())
	return out, nil
}

// qzoneClientKeyForceSync asks the ticket service's forceFetchClientKey first.
// The cached-getter walk in qzoneClientKeySync can stop at an earlier service
// that hands back the stale key, which made the "force" retry a no-op.
func (a *miscAtom) qzoneClientKeyForceSync() (any, error) {
	s, err := a.sess()
	if err != nil {
		return nil, fmt.Errorf("session not ready")
	}
	getters := []string{
		"getKernelTicketService", "getTicketService", "getKernelLoginService", "getLoginService",
		"getCoreService", "getUserService", "getUixService", "getUixServiceV2",
		"getKernelUserService", "getWiFiPhotoClientService",
	}
	for _, getter := range getters {
		fn, err := a.napi.GetNamedProperty(s, getter)
		if err != nil || !a.isFunction(fn) {
			release(fn)
			continue
		}
		svc, err := a.napi.CallFunction(s, fn, nil)
		release(fn)
		if err != nil || svc == 0 {
			continue
		}
		mfn, err := a.napi.GetNamedProperty(svc, "forceFetchClientKey")
		if err != nil || !a.isFunction(mfn) {
			release(mfn)
			release(svc)
			continue
		}
		empty, err := a.napi.String("")
		if err != nil {
			release(mfn)
			release(svc)
			continue
		}
		r, err := a.napi.CallFunction(svc, mfn, []NapiValue{empty})
		release(empty)
		release(mfn)
		release(svc)
		if err != nil {
			continue
		}
		v, err := a.awaitReply(r)
		if err != nil {
			continue
		}
		if n, ok := a.readIntField(v, "result"); ok && n != 0 {
			msg := a.readStrField(v, "errMsg")
			release(v)
			return nil, fmt.Errorf("ticket service result=%d %s", n, msg)
		}
		ck := a.readStrField(v, "clientKey")
		release(v)
		if ck != "" {
			diagLog(fmt.Sprintf("qzoneClientKeyForceSync service=%s forceCall=ok", getter))
			return ck, nil
		}
	}
	// No ticket service exposed forceFetchClientKey; fall back to the full walk.
	diagLog("qzoneClientKeyForceSync no forceFetchClientKey; falling back to cached walk")
	return a.qzoneClientKeySync()
}

// qzoneClientKeySync walks goq's candidate service/method chain until one
// yields a client key; the forceFetchClientKey route is checked for result==0.
// Internal callers that need a fresh key call this directly (no cache).
func (a *miscAtom) qzoneClientKeySync() (any, error) {
	s, err := a.sess()
	if err != nil {
		return nil, fmt.Errorf("session not ready")
	}
	getters := []string{
		"getKernelLoginService", "getLoginService", "getCoreService", "getUserService",
		"getUixService", "getUixServiceV2", "getKernelTicketService", "getTicketService",
		"getKernelUserService", "getWiFiPhotoClientService",
	}
	for _, getter := range getters {
		fn, err := a.napi.GetNamedProperty(s, getter)
		if err != nil || !a.isFunction(fn) {
			release(fn)
			continue
		}
		svc, err := a.napi.CallFunction(s, fn, nil)
		release(fn)
		if err != nil || svc == 0 {
			continue
		}
		for _, name := range []string{"forceFetchClientKey", "fetchClientKey", "getClientKey", "getClientkey", "clientKey"} {
			mfn, err := a.napi.GetNamedProperty(svc, name)
			if err != nil || !a.isFunction(mfn) {
				release(mfn)
				continue
			}
			if name == "forceFetchClientKey" {
				empty, err := a.napi.String("")
				if err != nil {
					release(mfn)
					continue
				}
				r, err := a.napi.CallFunction(svc, mfn, []NapiValue{empty})
				release(empty)
				release(mfn)
				if err != nil {
					continue
				}
				v, err := a.awaitReply(r)
				if err != nil {
					continue
				}
				if n, ok := a.readIntField(v, "result"); ok && n != 0 {
					return nil, fmt.Errorf("ticket service result=%d %s", n, a.readStrField(v, "errMsg"))
				}
				return a.readStrField(v, "clientKey"), nil
			}
			v, err := a.napi.CallFunction(svc, mfn, nil)
			release(mfn)
			if err != nil {
				continue
			}
			if a.isPromise(v) {
				rv, err := a.awaitReply(v)
				// awaitReply returns v itself on a non-fatal status error (bare
				// value), so only release the promise when it is not the same
				// word as the awaited result.
				if rv != v {
					release(v)
				}
				if err != nil {
					continue
				}
				if ck := a.extractClientKey(rv); ck != "" {
					return ck, nil
				}
			} else if ck := a.extractClientKey(v); ck != "" {
				release(v)
				return ck, nil
			} else {
				release(v)
			}
		}
		for _, p := range []string{"clientKey", "clientkey", "key"} {
			if ck := a.readStrField(svc, p); ck != "" {
				return ck, nil
			}
		}
		release(svc)
	}
	return nil, fmt.Errorf("client key unavailable")
}

// extractClientKey mirrors goq's extract: a string returns as-is, an
// object answers its clientKey/clientkey/key/data field.
func (a *miscAtom) extractClientKey(x NapiValue) string {
	if x == 0 {
		return ""
	}
	if a.jsTag(x) == "[object String]" {
		s, err := a.napi.ReadString(x)
		if err != nil {
			return ""
		}
		return s
	}
	for _, k := range []string{"clientKey", "clientkey", "key", "data"} {
		if s := a.readStrField(x, k); s != "" {
			return s
		}
	}
	return ""
}

// setQQAvatar changes the current account avatar via the profile service.
func (a *miscAtom) setQQAvatar(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	path := argString(args, 0)
	p, err := a.profileService()
	if err != nil {
		return nil, fmt.Errorf("profile service unavailable")
	}
	if err := a.hasMethod(p, "setHeader"); err != nil {
		return nil, fmt.Errorf("profile setHeader unavailable")
	}
	pv, err := a.napi.String(path)
	if err != nil {
		return nil, err
	}
	r, err := a.napi.CallMethod(p, "setHeader", pv)
	if err != nil {
		return nil, err
	}
	// setHeader's Promise never settles on this build although the avatar change
	// applies; do not await it, only surface synchronous errors/results.
	if a.isPromise(r) {
		diagLog("setQQAvatar setHeader returned Promise; not awaiting")
		release(r)
		return map[string]any{"result": 0, "response": nil}, nil
	}
	defer release(r)
	out := a.resultErrMsg(r)
	if n := a.toInt64(out["result"]); n != 0 {
		msg := a.toStr(out["errMsg"])
		if msg == "" {
			msg = fmt.Sprintf("result=%d", n)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	var response any
	if raw, e := a.jsonOf(r); e == nil && len(raw) > 0 {
		response = raw
	}
	return map[string]any{"result": 0, "response": response}, nil
}

// qzoneCookies reads the filtered Electron cookie store. The require('electron')
// route is the injected __bf_rq function; partitions are probed the same names
// goq tried, and every session's cookies.get is run for each QZone url.
func (a *miscAtom) qzoneCookies(params json.RawMessage) (any, error) {
	const key = "qzoneCookies"
	const expKey = "qzoneCookiesExp"
	const ttl = 20 * time.Minute
	if v, ok := a.mcache.Load(key); ok {
		exp, _ := a.mcache.Load(expKey)
		if e, ok := exp.(int64); ok && time.Now().Unix() < e {
			return v, nil
		}
	}
	// The cookie walk is a synchronous Electron IPC; keep it off the request
	// path but wait up to 6s for the first fill (the reduced 3-store/1-url walk
	// usually finishes in a few seconds) so the first Qzone action is not sent
	// down the slow client-key fallback.
	if _, loaded := a.fillInFlight.LoadOrStore("qzcFill", true); !loaded {
		go func() {
			defer a.fillInFlight.Delete("qzcFill")
			out, err := a.qzoneCookiesSync()
			if err != nil {
				return
			}
			if m, ok := out.(map[string]any); ok && len(m) > 0 {
				a.mcache.Store(key, out)
				a.mcache.Store(expKey, time.Now().Add(ttl).Unix())
			}
		}()
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if v, ok := a.mcache.Load(key); ok {
			exp, _ := a.mcache.Load(expKey)
			if e, ok := exp.(int64); ok && time.Now().Unix() < e {
				return v, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if v, ok := a.mcache.Load(key); ok {
		return v, nil
	}
	return nil, fmt.Errorf("qzone cookies warming up")
}

func (a *miscAtom) qzoneCookiesSync() (any, error) {
	g, err := a.napi.GetGlobal()
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(g)
	rq, err := a.napi.GetNamedProperty(g, "__bf_rq")
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(rq)
	mod, err := a.napi.String("electron")
	if err != nil {
		return nil, err
	}
	defer release(mod)
	electronMod, err := a.napi.CallFunction(g, rq, []NapiValue{mod})
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(electronMod)
	base, err := a.napi.GetNamedProperty(electronMod, "session")
	if err != nil {
		diagLog("qzoneCookies: electron.session missing")
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(base)
	diagLog("qzoneCookies: electron.session present")
	defaultSession, err := a.napi.GetNamedProperty(base, "defaultSession")
	if err != nil {
		return nil, fmt.Errorf("electron cookie store unavailable")
	}
	defer release(defaultSession)
	preferred := []struct {
		name string
		ses  NapiValue
	}{}
	if fp, err := a.napi.GetNamedProperty(base, "fromPartition"); err == nil && a.isFunction(fp) {
		defer release(fp)
		for _, name := range []string{"persist:qq", "persist:QQ"} {
			nv, err := a.napi.String(name)
			if err != nil {
				continue
			}
			store, err := a.napi.CallFunction(base, fp, []NapiValue{nv})
			release(nv)
			if err != nil {
				continue
			}
			preferred = append(preferred, struct {
				name string
				ses  NapiValue
			}{name, store})
		}
	}
	preferred = append(preferred, struct {
		name string
		ses  NapiValue
	}{"defaultSession", defaultSession})
	// QQ's Electron cookies.get blocks the JS thread for seconds per call, so
	// probe one store at a time and stop at the first store holding the auth
	// cookies; the old 3-store Promise.all paid 3 blocking IPCs per walk.
	deadline := time.Now().Add(8 * time.Second)
	for _, st := range preferred {
		if time.Now().After(deadline) {
			break
		}
		t0 := time.Now()
		p, perr := a.cookieGetPromise(st.ses, "https://qzone.qq.com")
		if perr != nil {
			continue
		}
		lists, aerr := a.awaitReply(p)
		if aerr != nil || lists == 0 {
			release(lists)
			diagLog(fmt.Sprintf("qzoneCookies store=%s await err=%v cost=%dms", st.name, aerr, time.Since(t0).Milliseconds()))
			continue
		}
		raw, jerr := a.jsonOf(lists)
		release(lists)
		if jerr != nil || len(raw) == 0 {
			continue
		}
		out := a.filterCookies(raw)
		names := make([]string, 0, len(out))
		for k := range out {
			names = append(names, k)
		}
		diagLog(fmt.Sprintf("qzoneCookies store=%s cost=%dms names=%v", st.name, time.Since(t0).Milliseconds(), names))
		if out["skey"] != "" || out["p_skey"] != "" || len(out) >= 2 {
			return out, nil
		}
	}
	diagLog("qzoneCookies: no auth cookies found in any store")
	return map[string]any{}, nil
} // cookieGetPromise runs one session.cookies.get({url}) and returns the promise.
func (a *miscAtom) cookieGetPromise(ses NapiValue, url string) (NapiValue, error) {
	cookies, err := a.napi.GetNamedProperty(ses, "cookies")
	if err != nil {
		return 0, err
	}
	defer release(cookies)
	getFn, err := a.napi.GetNamedProperty(cookies, "get")
	if err != nil || !a.isFunction(getFn) {
		return 0, fmt.Errorf("cookies.get unavailable")
	}
	defer release(getFn)
	urlObj, err := a.napi.Object()
	if err != nil {
		return 0, err
	}
	defer release(urlObj)
	uv, err := a.napi.String(url)
	if err != nil {
		return 0, err
	}
	defer release(uv)
	if err := a.napi.SetNamedProperty(urlObj, "url", uv); err != nil {
		return 0, err
	}
	return a.napi.CallFunction(cookies, getFn, []NapiValue{urlObj})
}

// filterCookies keeps only the credential allowlist and merges them into one map.
func (a *miscAtom) filterCookies(raw json.RawMessage) map[string]any {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return map[string]any{}
	}
	allowed := map[string]bool{
		"p_uin": true, "uin": true, "skey": true,
		"p_skey": true, "pt4_token": true, "pt_local_token": true,
	}
	out := map[string]any{}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			if name, ok := t["name"].(string); ok {
				if allowed[name] {
					if val := a.toStr(t["value"]); val != "" {
						out[name] = val
					}
				}
				return
			}
			for _, vv := range t {
				walk(vv)
			}
		}
	}
	walk(root)
	return out
}

// qzoneSKey runs the ptlogin2 jump over Go's net/http (the only non-napi atom:
// goq is a c-archive in QQ and cannot reach goq's https closure) and pulls
// the skey out of the Set-Cookie header. The jump is slow, so it runs in the
// background and the skey is cached by (clientKey, uin).
func (a *miscAtom) qzoneSKey(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	clientKey := argString(args, 0)
	uin := argString(args, 1)
	if uin == "" {
		uin = a.selfUinGlobal()
	}
	if uin == "" || clientKey == "" {
		return nil, fmt.Errorf("qzone jump requires uin and client key")
	}
	key := "skey:" + clientKey + ":" + uin
	if v, ok := a.mcache.Load(key); ok {
		return v, nil
	}
	out, err := a.qzoneSKeySync(clientKey, uin)
	if err == nil {
		a.mcache.Store(key, out)
	}
	return out, err
}

// qzoneSKeySync performs the ptlogin2 jump and returns the skey (no cache).
func (a *miscAtom) qzoneSKeySync(clientKey, uin string) (any, error) {
	path := "/jump?ptlang=1033&clientuin=" + a.encodeURIComponent(uin) +
		"&clientkey=" + a.encodeURIComponent(clientKey) +
		"&u1=" + a.encodeURIComponent("https://qzone.qq.com/"+uin+"/infocenter") +
		"&keyindex=19"
	req, err := http.NewRequest("GET", "https://ssl.ptlogin2.qq.com"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://qzone.qq.com/"+uin+"/infocenter")
	t0 := time.Now()
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	diagLog(fmt.Sprintf("qzoneSKeySync http cost=%dms err=%v", time.Since(t0).Milliseconds(), err))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	for _, c := range resp.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "skey=") {
			v := c[len("skey="):]
			if idx := strings.IndexByte(v, ';'); idx >= 0 {
				v = v[:idx]
			}
			return v, nil
		}
	}
	return nil, fmt.Errorf("qzone jump response has no skey status=%d", resp.StatusCode)
}

// qzonePSkey reads the domain-scoped pskey from the tip-off service. goq
// hardcoded qzone.qq.com; the optional domain argument honours the Go caller's
// QzonePSKey(domain), defaulting to qzone.qq.com when absent. The getter walk is
// slow, so it runs in the background and the pskey is cached by domain.
func (a *miscAtom) qzonePSkey(params json.RawMessage) (any, error) {
	args, err := parseArgs(params)
	if err != nil {
		return nil, err
	}
	domain := argString(args, 0)
	if domain == "" {
		domain = "qzone.qq.com"
	}
	key := "pskey:" + domain
	if v, ok := a.mcache.Load(key); ok {
		return v, nil
	}
	out, err := a.qzonePSkeySync(domain)
	if err == nil {
		a.mcache.Store(key, out)
	}
	return out, err
}

// qzonePSkeySync reads the domain-scoped pskey from the tip-off service (no cache).
func (a *miscAtom) qzonePSkeySync(domain string) (any, error) {
	s, err := a.sess()
	if err != nil {
		return nil, fmt.Errorf("tip-off service unavailable")
	}
	if err := a.hasMethod(s, "getTipOffService"); err != nil {
		return nil, fmt.Errorf("tip-off service unavailable")
	}
	svc, err := a.napi.CallMethod(s, "getTipOffService")
	if err != nil {
		return nil, fmt.Errorf("tip-off service unavailable")
	}
	defer release(svc)
	if err := a.hasMethod(svc, "getPskey"); err != nil {
		return nil, fmt.Errorf("pskey unavailable")
	}
	arr, err := a.napi.Array(1)
	if err != nil {
		return nil, err
	}
	defer release(arr)
	dom, err := a.napi.String(domain)
	if err != nil {
		return nil, err
	}
	defer release(dom)
	if err := a.napi.SetElement(arr, 0, dom); err != nil {
		return nil, err
	}
	tv, err := a.jsBool(true)
	if err != nil {
		return nil, err
	}
	defer release(tv)
	r, err := a.napi.CallMethod(svc, "getPskey", arr, tv)
	if err != nil {
		return nil, err
	}
	v, err := a.awaitReply(r)
	if err != nil {
		release(r)
		return nil, err
	}
	out := a.pickPskey(v, domain)
	release(v)
	return out, nil
}

// pickPskey follows goq's v.domainPskeyMap || v.pskeyMap || v selection,
// then reads the domain either through a Map.get or a plain property.
func (a *miscAtom) pickPskey(v NapiValue, domain string) string {
	if v == 0 {
		return ""
	}
	for _, name := range []string{"domainPskeyMap", "pskeyMap"} {
		m, err := a.napi.GetNamedProperty(v, name)
		if err != nil {
			continue
		}
		switch a.jsTag(m) {
		case "[object Null]", "[object Undefined]":
			release(m)
			continue
		}
		s := a.mapGetString(m, domain)
		release(m)
		return s
	}
	return a.mapGetString(v, domain)
}

// mapGetString reads one domain from a Map (via get) or a plain object (via
// property), matching goq's typeof m.get === 'function' branch.
func (a *miscAtom) mapGetString(m NapiValue, key string) string {
	if m == 0 {
		return ""
	}
	if getFn, err := a.napi.GetNamedProperty(m, "get"); err == nil && a.isFunction(getFn) {
		defer release(getFn)
		kv, err := a.napi.String(key)
		if err != nil {
			return ""
		}
		defer release(kv)
		r, err := a.napi.CallFunction(m, getFn, []NapiValue{kv})
		if err != nil {
			return ""
		}
		defer release(r)
		return a.scalarString(r)
	}
	return a.fieldString(m, key)
}
