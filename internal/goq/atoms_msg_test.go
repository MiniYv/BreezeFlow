package main

// atoms_msg_test.go — a minimal fake napi VM for the message atom layer. It
// proves sendElement/goToJS reproduce the element shapes the bridge.js path sent
// to QQ (field names, string/number/bool types, video thumbPath as a Map) and
// that recentMsgs never returns a cached snapshot.

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"
)

type fakeKind int

const (
	fkObject fakeKind = iota
	fkArray
	fkMap
	fkString
	fkNumber
	fkBool
	fkNull
	fkUndefined
	fkFunction
)

type fakeVal struct {
	kind  fakeKind
	role  string
	str   string
	num   int32
	b     bool
	props map[string]NapiValue
	elems []NapiValue
	pairs map[string]NapiValue
}

// fakeMap marks a real JS Map in the assertion tree, so a plain object with the
// same keys cannot pass as the Map QQ requires.
type fakeMap struct {
	pairs map[string]any
}

type fakeVM struct {
	vals           []*fakeVal // ids are 1-based; index 0 unused
	global         NapiValue
	boolFn         NapiValue
	objectCtor     NapiValue
	objectProto    NapiValue
	toStringFn     NapiValue
	reflectObj     NapiValue
	constructFn    NapiValue
	mapCtor        NapiValue
	serFn          NapiValue
	stringCtor     NapiValue
	stringProto    NapiValue
	sliceFn        NapiValue
	charCodeAtFn   NapiValue
	msgs           NapiValue
	getLatestFn    NapiValue
	getLatestCalls int
	sendMsgFn      NapiValue
	sendMsgCalls   int
	sendMsgArgv    []NapiValue
}

func newFakeVM() *fakeVM {
	vm := &fakeVM{vals: []*fakeVal{nil}}
	vm.global = vm.alloc(&fakeVal{kind: fkObject, role: "global"})
	vm.boolFn = vm.alloc(&fakeVal{kind: fkFunction, role: "bool"})
	vm.objectCtor = vm.alloc(&fakeVal{kind: fkFunction, role: "objectCtor"})
	vm.objectProto = vm.alloc(&fakeVal{kind: fkObject, role: "objectProto"})
	vm.toStringFn = vm.alloc(&fakeVal{kind: fkFunction, role: "toString"})
	vm.reflectObj = vm.alloc(&fakeVal{kind: fkObject, role: "reflect"})
	vm.constructFn = vm.alloc(&fakeVal{kind: fkFunction, role: "construct"})
	vm.mapCtor = vm.alloc(&fakeVal{kind: fkFunction, role: "mapCtor"})
	vm.serFn = vm.alloc(&fakeVal{kind: fkFunction, role: "__bf_ser"})
	vm.stringCtor = vm.alloc(&fakeVal{kind: fkFunction, role: "stringCtor"})
	vm.stringProto = vm.alloc(&fakeVal{kind: fkObject, role: "stringProto"})
	vm.sliceFn = vm.alloc(&fakeVal{kind: fkFunction, role: "slice"})
	vm.charCodeAtFn = vm.alloc(&fakeVal{kind: fkFunction, role: "charCodeAt"})
	vm.msgs = vm.alloc(&fakeVal{kind: fkObject, role: "msgs"})
	vm.getLatestFn = vm.alloc(&fakeVal{kind: fkFunction, role: "getLatestDbMsgs"})
	vm.sendMsgFn = vm.alloc(&fakeVal{kind: fkFunction, role: "sendMsg"})
	return vm
}

func (vm *fakeVM) alloc(v *fakeVal) NapiValue {
	vm.vals = append(vm.vals, v)
	return NapiValue(len(vm.vals) - 1)
}

func (vm *fakeVM) get(id NapiValue) *fakeVal {
	if id == 0 || int(id) >= len(vm.vals) {
		return &fakeVal{kind: fkUndefined}
	}
	return vm.vals[id]
}

func (vm *fakeVM) str(s string) NapiValue {
	return vm.alloc(&fakeVal{kind: fkString, str: s})
}

func (vm *fakeVM) num(n int) NapiValue {
	return vm.alloc(&fakeVal{kind: fkNumber, num: int32(n)})
}

func (vm *fakeVM) ok(v NapiValue) (bridgeRes, error) {
	return bridgeRes{status: NapiOK, value: v}, nil
}

func (vm *fakeVM) submit(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
	switch fn {
	case FNGetGlobal:
		return vm.ok(vm.global)
	case FNGetUndefined:
		return vm.ok(vm.alloc(&fakeVal{kind: fkUndefined}))
	case FNGetNull:
		return vm.ok(vm.alloc(&fakeVal{kind: fkNull}))
	case FNGetMsgs:
		return vm.ok(vm.msgs)
	case FNCreateStringUTF8:
		return vm.ok(vm.str(a.str))
	case FNCreateInt32:
		return vm.ok(vm.alloc(&fakeVal{kind: fkNumber, num: a.i32}))
	case FNCreateObject:
		return vm.ok(vm.alloc(&fakeVal{kind: fkObject, props: map[string]NapiValue{}}))
	case FNCreateArray:
		return vm.ok(vm.alloc(&fakeVal{kind: fkArray, elems: make([]NapiValue, a.i32)}))
	case FNSetNamedProperty:
		obj := vm.get(a.v0)
		if obj.props == nil {
			obj.props = map[string]NapiValue{}
		}
		obj.props[a.str] = a.v1
		return bridgeRes{status: NapiOK}, nil
	case FNSetElement:
		arr := vm.get(a.v0)
		if int(a.i32) >= len(arr.elems) {
			arr.elems = append(arr.elems, make([]NapiValue, int(a.i32)-len(arr.elems)+1)...)
		}
		arr.elems[a.i32] = a.v1
		return bridgeRes{status: NapiOK}, nil
	case FNGetNamedProperty:
		return vm.getNamed(a.v0, a.str)
	case FNCallFunction:
		return vm.call(a.v0, a.v1, a.argv)
	case FNGetValueStringUTF8:
		return bridgeRes{status: NapiOK, str: vm.get(a.v0).str}, nil
	case FNDeleteReference:
		return bridgeRes{status: NapiOK}, nil
	}
	return bridgeRes{status: 1}, nil
}

func (vm *fakeVM) getNamed(obj NapiValue, name string) (bridgeRes, error) {
	o := vm.get(obj)
	switch o.role {
	case "global":
		switch name {
		case "Boolean":
			return vm.ok(vm.boolFn)
		case "Object":
			return vm.ok(vm.objectCtor)
		case "Reflect":
			return vm.ok(vm.reflectObj)
		case "Map":
			return vm.ok(vm.mapCtor)
		case "__bf_ser":
			return vm.ok(vm.serFn)
		case "String":
			return vm.ok(vm.stringCtor)
		}
	case "stringCtor":
		if name == "prototype" {
			return vm.ok(vm.stringProto)
		}
	case "stringProto":
		switch name {
		case "slice":
			return vm.ok(vm.sliceFn)
		case "charCodeAt":
			return vm.ok(vm.charCodeAtFn)
		}
	case "objectCtor":
		if name == "prototype" {
			return vm.ok(vm.objectProto)
		}
	case "objectProto":
		if name == "toString" {
			return vm.ok(vm.toStringFn)
		}
	case "reflect":
		if name == "construct" {
			return vm.ok(vm.constructFn)
		}
	case "msgs":
		switch name {
		case "getLatestDbMsgs":
			return vm.ok(vm.getLatestFn)
		case "sendMsg":
			return vm.ok(vm.sendMsgFn)
		}
	}
	if o.kind == fkString && name == "length" {
		return vm.ok(vm.num(len(utf16.Encode([]rune(o.str)))))
	}
	if v, ok := o.props[name]; ok {
		return vm.ok(v)
	}
	return bridgeRes{status: 1}, nil
}

func (vm *fakeVM) call(recv, fn NapiValue, argv []NapiValue) (bridgeRes, error) {
	f := vm.get(fn)
	switch f.role {
	case "bool":
		v := vm.get(argv[0])
		return vm.ok(vm.alloc(&fakeVal{kind: fkBool, b: v.kind == fkNumber && v.num != 0}))
	case "toString":
		names := map[fakeKind]string{
			fkObject: "[object Object]", fkArray: "[object Array]",
			fkString: "[object String]", fkNumber: "[object Number]",
			fkBool: "[object Boolean]", fkNull: "[object Null]",
			fkUndefined: "[object Undefined]", fkFunction: "[object Function]",
			fkMap: "[object Map]",
		}
		return vm.ok(vm.str(names[vm.get(recv).kind]))
	case "construct":
		// Reflect.construct(Map, [entries]) — argv[1] is the argument list whose
		// single entry is the array of [key, value] pairs.
		m := &fakeVal{kind: fkMap, pairs: map[string]NapiValue{}}
		argList := vm.get(argv[1])
		if len(argList.elems) > 0 {
			entries := vm.get(argList.elems[0])
			for _, pairID := range entries.elems {
				pair := vm.get(pairID)
				if len(pair.elems) < 2 {
					continue
				}
				key := vm.get(pair.elems[0]).str
				m.pairs[key] = pair.elems[1]
			}
		}
		return vm.ok(vm.alloc(m))
	case "__bf_ser":
		b, err := json.Marshal(vm.toJSON(argv[0]))
		if err != nil {
			return bridgeRes{status: 1}, err
		}
		return vm.ok(vm.str(string(b)))
	case "slice":
		units := utf16.Encode([]rune(vm.get(recv).str))
		start, end := int(vm.get(argv[0]).num), int(vm.get(argv[1]).num)
		if start < 0 {
			start = 0
		}
		if end > len(units) {
			end = len(units)
		}
		if start > end {
			start = end
		}
		return vm.ok(vm.str(string(utf16.Decode(units[start:end]))))
	case "charCodeAt":
		units := utf16.Encode([]rune(vm.get(recv).str))
		idx := int(vm.get(argv[0]).num)
		if idx < 0 || idx >= len(units) {
			return vm.ok(vm.num(0))
		}
		return vm.ok(vm.num(int(units[idx])))
	case "sendMsg":
		vm.sendMsgCalls++
		vm.sendMsgArgv = append([]NapiValue(nil), argv...)
		return vm.ok(vm.alloc(&fakeVal{kind: fkObject, props: map[string]NapiValue{}}))
	case "getLatestDbMsgs":
		vm.getLatestCalls++
		// Fresh row per call: the id changes so a stale cached answer is visible.
		row := vm.alloc(&fakeVal{kind: fkObject, props: map[string]NapiValue{
			"msgId": vm.str("m" + jsonInt(vm.getLatestCalls)),
		}})
		list := vm.alloc(&fakeVal{kind: fkArray, elems: []NapiValue{row}})
		reply := vm.alloc(&fakeVal{kind: fkObject, props: map[string]NapiValue{
			"result":  vm.num(0),
			"msgList": list,
		}})
		return vm.ok(reply)
	}
	return bridgeRes{status: 1}, nil
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (vm *fakeVM) toJSON(id NapiValue) any {
	v := vm.get(id)
	switch v.kind {
	case fkString:
		return v.str
	case fkNumber:
		return v.num
	case fkBool:
		return v.b
	case fkNull, fkUndefined:
		return nil
	case fkFunction:
		return nil
	case fkArray:
		out := make([]any, len(v.elems))
		for i, e := range v.elems {
			out[i] = vm.toJSON(e)
		}
		return out
	case fkMap:
		out := map[string]any{}
		for k, e := range v.pairs {
			out[k] = vm.toJSON(e)
		}
		return out
	default:
		out := map[string]any{}
		for k, e := range v.props {
			out[k] = vm.toJSON(e)
		}
		return out
	}
}

// toAssert keeps numbers as int32 and Maps as fakeMap so type drift fails.
func (vm *fakeVM) toAssert(id NapiValue) any {
	v := vm.get(id)
	switch v.kind {
	case fkString:
		return v.str
	case fkNumber:
		return v.num
	case fkBool:
		return v.b
	case fkNull, fkUndefined:
		return nil
	case fkFunction:
		return "[function]"
	case fkArray:
		out := make([]any, len(v.elems))
		for i, e := range v.elems {
			out[i] = vm.toAssert(e)
		}
		return out
	case fkMap:
		out := map[string]any{}
		for k, e := range v.pairs {
			out[k] = vm.toAssert(e)
		}
		return fakeMap{pairs: out}
	default:
		out := map[string]any{}
		for k, e := range v.props {
			out[k] = vm.toAssert(e)
		}
		return out
	}
}

// decode pushes a Go element map through JSON like the host->goq frame does:
// every number arrives as float64 and goToJS must turn it back into an int32.
func decode(t *testing.T, el map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(el)
	if err != nil {
		t.Fatalf("marshal element: %v", err)
	}
	var decoded any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal element: %v", err)
	}
	return decoded.(map[string]any)
}

func normalize(v any) any {
	switch x := v.(type) {
	case float64:
		return int32(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = normalize(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalize(e)
		}
		return out
	default:
		return v
	}
}

func fakeBridge(t *testing.T, vm *fakeVM) {
	t.Helper()
	// Test-local caches must not leak ids from one fake VM into another.
	toStringFns = sync.Map{}
	fromJSONFns = sync.Map{}
	stringMethodFns = sync.Map{}
	oldDone, oldErr := grabState.done, grabState.err
	grabState.mu.Lock()
	grabState.done, grabState.err = true, errors.New("test: no grabbed session")
	grabState.mu.Unlock()
	t.Cleanup(func() {
		globalBridge.Store(nil)
		toStringFns = sync.Map{}
		fromJSONFns = sync.Map{}
		stringMethodFns = sync.Map{}
		grabState.mu.Lock()
		grabState.done, grabState.err = oldDone, oldErr
		grabState.mu.Unlock()
	})
	setBridge(&Bridge{submit: vm.submit})
}

func TestSendElementMediaShapes(t *testing.T) {
	vm := newFakeVM()
	fakeBridge(t, vm)
	a := &msgAtom{napi: &Engine{}}

	pic := map[string]any{
		"elementType": 2, "elementId": "",
		"picElement": map[string]any{
			"md5HexStr": "c150c2b368b0540de65e698ea847a97f", "fileSize": "509",
			"picWidth": 96, "picHeight": 96, "fileName": "c150.png",
			"sourcePath": `E:\qq\nt_data\Pic\c150.png`, "original": true,
			"picSubType": 0, "fileUuid": "", "fileSubId": "",
			"thumbFileSize": 0, "summary": "[图片]",
		},
	}
	ptt := map[string]any{
		"elementType": 4, "elementId": "",
		"pttElement": map[string]any{
			"fileName": "voice.slk", "filePath": `E:\qq\nt_data\Ptt\voice.slk`,
			"md5HexStr": "voice-md5", "fileSize": "4096", "duration": 3,
			"formatType": 1, "voiceType": 1, "voiceChangeType": 0,
			"canConvert2Text": true,
			"waveAmplitudes":  []int{0, 18, 9, 23, 16, 17, 16, 15, 44, 17},
			"fileSubId":       "", "playState": 1, "autoConvertText": 0, "storeID": 0,
			"otherBusinessInfo": map[string]any{"aiVoiceType": 0},
		},
	}
	file := map[string]any{
		"elementType": 3, "elementId": "",
		"fileElement": map[string]any{
			"fileName": "文档.pdf", "filePath": `E:\qq\nt_data\File\doc.pdf`,
			"md5HexStr": "file-md5", "fileMd5": "file-md5", "fileSize": "2048",
			"fileUuid": "", "fileSubId": "",
		},
	}
	video := map[string]any{
		"elementType": 5, "elementId": "",
		"videoElement": map[string]any{
			"fileName": "clip.mp4", "filePath": `E:\qq\nt_data\Video\clip.mp4`,
			"videoMd5": "video-md5", "md5HexStr": "video-md5", "fileSize": "8192",
			"fileTime": 7, "duration": 7000, "picWidth": 720, "picHeight": 1280,
			"thumbPath": map[string]any{
				"video-md5_0.png": `E:\qq\nt_data\Video\Thumb\video-md5_0.png`,
			},
			"thumbSize": 512, "thumbMd5": "thumb-md5", "thumbWidth": 360, "thumbHeight": 640,
			"fileFormat": 0, "transStatus": 0, "progress": 0,
			"fileUuid": "", "fileSubId": "",
		},
	}

	for name, el := range map[string]map[string]any{
		"picture": pic, "voice": ptt, "file": file, "video": video,
	} {
		decoded := decode(t, el)
		want := normalize(decoded).(map[string]any)
		if name == "video" {
			ve := want["videoElement"].(map[string]any)
			ve["thumbPath"] = fakeMap{pairs: ve["thumbPath"].(map[string]any)}
		}
		id, err := a.sendElement(decoded)
		if err != nil {
			t.Fatalf("%s: sendElement: %v", name, err)
		}
		got := vm.toAssert(id)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s element shape mismatch:\n got=%#v\nwant=%#v", name, got, want)
		}
	}
}

func TestSendElementNullFieldBecomesNull(t *testing.T) {
	vm := newFakeVM()
	fakeBridge(t, vm)
	a := &msgAtom{napi: &Engine{}}

	el := map[string]any{
		"elementType": 2,
		"picElement":  map[string]any{"summary": nil},
	}
	id, err := a.sendElement(decode(t, el))
	if err != nil {
		t.Fatalf("sendElement: %v", err)
	}
	got := vm.toAssert(id).(map[string]any)
	pic := got["picElement"].(map[string]any)
	v, ok := pic["summary"]
	if !ok || v != nil {
		t.Fatalf("null field = %#v, want present nil", v)
	}
}

func TestSendMsgMediaPassesAlignedElements(t *testing.T) {
	vm := newFakeVM()
	fakeBridge(t, vm)
	a := &msgAtom{napi: &Engine{}}

	pic := map[string]any{
		"elementType": 2, "elementId": "",
		"picElement": map[string]any{
			"md5HexStr": "img-md5", "fileName": "img.png", "fileSize": "509",
			"sourcePath": `E:\qq\nt_data\Pic\img.png`, "picWidth": 96, "picHeight": 96,
			"original": true, "picSubType": 0, "summary": "[图片]",
		},
	}
	video := map[string]any{
		"elementType": 5, "elementId": "",
		"videoElement": map[string]any{
			"videoMd5": "vid-md5", "md5HexStr": "vid-md5", "fileName": "v.mp4",
			"filePath": `E:\qq\nt_data\Video\v.mp4`, "fileSize": "8192",
			"fileTime": 7, "duration": 7000, "picWidth": 720, "picHeight": 1280,
			"thumbPath": map[string]any{"vid-md5_0.png": `E:\qq\nt_data\Video\Thumb\vid-md5_0.png`},
		},
	}

	params, err := json.Marshal([]any{2, "10001", []any{decode(t, pic), decode(t, video)}})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	res, err := a.sendMsg(params)
	if err != nil {
		t.Fatalf("sendMsg: %v", err)
	}
	if vm.sendMsgCalls != 1 {
		t.Fatalf("native sendMsg calls = %d, want 1", vm.sendMsgCalls)
	}
	gotRes, _ := res.(map[string]any)
	if gotRes["result"] != 0 {
		t.Fatalf("sendMsg result = %#v, want result 0", res)
	}
	if len(vm.sendMsgArgv) != 4 {
		t.Fatalf("native sendMsg argc = %d, want 4", len(vm.sendMsgArgv))
	}
	if first := vm.toAssert(vm.sendMsgArgv[0]); first != "0" {
		t.Fatalf("msgId arg = %#v, want \"0\"", first)
	}
	wantPeer := map[string]any{"chatType": int32(2), "peerUid": "10001", "guildId": ""}
	if gotPeer := vm.toAssert(vm.sendMsgArgv[1]); !reflect.DeepEqual(gotPeer, wantPeer) {
		t.Fatalf("peer arg = %#v, want %#v", gotPeer, wantPeer)
	}
	if last := vm.toAssert(vm.sendMsgArgv[3]); !reflect.DeepEqual(last, fakeMap{pairs: map[string]any{}}) {
		t.Fatalf("extra Map arg = %#v, want empty Map", last)
	}

	wantPic := normalize(decode(t, pic))
	wantVideo := normalize(decode(t, video)).(map[string]any)
	ve := wantVideo["videoElement"].(map[string]any)
	ve["thumbPath"] = fakeMap{pairs: ve["thumbPath"].(map[string]any)}
	wantElements := []any{wantPic, wantVideo}
	if gotElements := vm.toAssert(vm.sendMsgArgv[2]); !reflect.DeepEqual(gotElements, wantElements) {
		t.Fatalf("elements arg = %#v\nwant %#v", gotElements, wantElements)
	}
}

func TestRecentMsgsDoesNotServeStaleCache(t *testing.T) {
	vm := newFakeVM()
	fakeBridge(t, vm)
	a := &msgAtom{napi: &Engine{}}
	params := json.RawMessage(`[2,"10001",50]`)

	first, err := a.recentMsgs(params)
	if err != nil {
		t.Fatalf("first recentMsgs: %v", err)
	}
	second, err := a.recentMsgs(params)
	if err != nil {
		t.Fatalf("second recentMsgs: %v", err)
	}
	if vm.getLatestCalls != 2 {
		t.Fatalf("native getLatestDbMsgs calls = %d, want 2", vm.getLatestCalls)
	}
	idOf := func(v any) string {
		rows, _ := v.(map[string]any)["msgList"].([]any)
		if len(rows) != 1 {
			t.Fatalf("msgList = %#v", v)
		}
		return rows[0].(map[string]any)["msgId"].(string)
	}
	if idOf(first) == idOf(second) {
		t.Fatalf("recentMsgs answered the same snapshot twice: %v", first)
	}
}

func TestWrapSendElementsWrapsVideoThumbMap(t *testing.T) {
	text := map[string]any{
		"elementType": 1, "elementId": "",
		"textElement": map[string]any{"content": "hello"},
	}
	video := map[string]any{
		"elementType": 5, "elementId": "",
		"videoElement": map[string]any{
			"videoMd5":  "vid-md5",
			"thumbPath": map[string]any{"vid_0.png": `E:\thumb.png`},
		},
	}
	wrapped := wrapSendElements([]any{text, video})
	js, err := json.Marshal(wrapped)
	if err != nil {
		t.Fatalf("marshal wrapped elements: %v", err)
	}
	var decoded []any
	if err := json.Unmarshal(js, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("elements = %d, want 2", len(decoded))
	}
	// The plain text element must round-trip untouched.
	te, ok := decoded[0].(map[string]any)["textElement"].(map[string]any)
	if !ok || te["content"] != "hello" {
		t.Fatalf("text element mangled: %#v", decoded[0])
	}
	// The video thumbPath must be wrapped in the Map sentinel.
	ve, ok := decoded[1].(map[string]any)["videoElement"].(map[string]any)
	if !ok {
		t.Fatalf("video element missing: %#v", decoded[1])
	}
	tp, ok := ve["thumbPath"].(map[string]any)
	if !ok {
		t.Fatalf("thumbPath not wrapped: %#v", ve)
	}
	entries, ok := tp[mapSentinelKey].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("thumbPath sentinel missing: %#v", tp)
	}
	pair, ok := entries[0].([]any)
	if !ok || len(pair) != 2 || pair[0] != "vid_0.png" || pair[1] != `E:\thumb.png` {
		t.Fatalf("thumbPath entry = %#v", entries)
	}
	// The original maps must not be mutated by the wrapping.
	if _, mutated := video["videoElement"].(map[string]any)["thumbPath"].(map[string]any); !mutated {
		t.Fatalf("original video thumbPath was mutated: %#v", video)
	}
	if _, mutated := text["textElement"].(map[string]any); !mutated {
		t.Fatalf("original text element was mutated: %#v", text)
	}
}

func TestJSStringifyReadsLongStringInChunks(t *testing.T) {
	vm := newFakeVM()
	fakeBridge(t, vm)
	a := &msgAtom{napi: &Engine{}}

	// Place a surrogate pair across the first chunk edge to prove the slice
	// boundary is adjusted instead of splitting the emoji.
	var b strings.Builder
	b.WriteString(strings.Repeat("a", stringChunkUnits-2))
	b.WriteString("😀")
	b.WriteString(strings.Repeat("中", 2*stringChunkUnits))
	orig := b.String()

	got, err := a.jsStringify(vm.str(orig))
	if err != nil {
		t.Fatalf("jsStringify: %v", err)
	}
	want, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got != string(want) {
		t.Fatalf("chunked stringify mismatch: got %d bytes, want %d", len(got), len(want))
	}
}
