//go:build cgo

package main

// boot_cgo.go — the cgo glue: the C handoff struct, the two exported entry
// points and the real napi trampolines.
//
// This file only compiles when cgo is enabled (CGO_ENABLED=1), which is what
// the c-archive build uses. The pure-Go half (napi.go, ipc.go, atoms, boot) is
// shared with the !cgo stub build so `go build ./internal/goq/` still works
// without a C toolchain.
//
// The shell stores resolved napi addresses as plain uintptr_t words (cgo
// forbids converting a C function pointer to uintptr), so the preamble declares
// one static helper per primitive that casts the word back to the pfn_* type
// and calls it. The Go trampolines only ever call those helpers.

/*
#cgo CFLAGS: -O2

#include <stdint.h>
#include <stdlib.h>

// napi C ABI signatures. The shell resolves these at runtime (GetProcAddress on
// wrapper.node / dlsym on Linux) and hands us the pointers as uintptr_t words;
// goq never links against node, so these typedefs are the whole contract.
typedef int32_t  napi_status_t;
typedef void    *napi_env_t;
typedef void    *napi_value_t;

typedef napi_status_t (*pfn_get_global)(napi_env_t, napi_value_t *);
typedef napi_status_t (*pfn_get_named)(napi_env_t, napi_value_t, const char *, napi_value_t *);
typedef napi_status_t (*pfn_set_named)(napi_env_t, napi_value_t, const char *, napi_value_t);
typedef napi_status_t (*pfn_call)(napi_env_t, napi_value_t, napi_value_t, size_t, const napi_value_t *, napi_value_t *);
typedef napi_status_t (*pfn_create_string)(napi_env_t, const char *, size_t, napi_value_t *);
typedef napi_status_t (*pfn_create_array)(napi_env_t, size_t, napi_value_t *);
typedef napi_status_t (*pfn_set_element)(napi_env_t, napi_value_t, uint32_t, napi_value_t);
typedef napi_status_t (*pfn_get_string)(napi_env_t, napi_value_t, char *, size_t, size_t *);
typedef napi_status_t (*pfn_create_object)(napi_env_t, napi_value_t *);
typedef napi_status_t (*pfn_create_int32)(napi_env_t, int32_t, napi_value_t *);
typedef napi_status_t (*pfn_get_undefined)(napi_env_t, napi_value_t *);
typedef napi_status_t (*pfn_get_null)(napi_env_t, napi_value_t *);
typedef napi_status_t (*pfn_create_ref)(napi_env_t, napi_value_t, uint32_t, napi_value_t *);
typedef napi_status_t (*pfn_get_ref)(napi_env_t, napi_value_t, napi_value_t *);
typedef napi_status_t (*pfn_open_scope)(napi_env_t, napi_value_t *);
typedef napi_status_t (*pfn_close_scope)(napi_env_t, napi_value_t);

// One static helper per primitive: cast the uintptr_t word to the pfn_* type
// and call it. cgo cannot call a C function pointer stored in a Go integer
// directly, so this indirection is the single place that cast happens.

static napi_status_t goq_get_global(uintptr_t fn, napi_env_t e, napi_value_t *o) {
    return ((pfn_get_global)fn)(e, o);
}
static napi_status_t goq_get_named(uintptr_t fn, napi_env_t e, napi_value_t obj, const char *n, napi_value_t *o) {
    return ((pfn_get_named)fn)(e, obj, n, o);
}
static napi_status_t goq_set_named(uintptr_t fn, napi_env_t e, napi_value_t obj, const char *n, napi_value_t v) {
    return ((pfn_set_named)fn)(e, obj, n, v);
}
static napi_status_t goq_call_fn(uintptr_t fn, napi_env_t e, napi_value_t recv, napi_value_t func, size_t argc, const napi_value_t *argv, napi_value_t *o) {
    return ((pfn_call)fn)(e, recv, func, argc, argv, o);
}
static napi_status_t goq_create_string(uintptr_t fn, napi_env_t e, const char *s, size_t len, napi_value_t *o) {
    return ((pfn_create_string)fn)(e, s, len, o);
}
static napi_status_t goq_create_array(uintptr_t fn, napi_env_t e, size_t n, napi_value_t *o) {
    return ((pfn_create_array)fn)(e, n, o);
}
static napi_status_t goq_set_element(uintptr_t fn, napi_env_t e, napi_value_t arr, uint32_t idx, napi_value_t v) {
    return ((pfn_set_element)fn)(e, arr, idx, v);
}
static napi_status_t goq_get_string(uintptr_t fn, napi_env_t e, napi_value_t v, char *buf, size_t bufsize, size_t *result) {
    return ((pfn_get_string)fn)(e, v, buf, bufsize, result);
}
static napi_status_t goq_create_object(uintptr_t fn, napi_env_t e, napi_value_t *o) {
    return ((pfn_create_object)fn)(e, o);
}
static napi_status_t goq_create_int32(uintptr_t fn, napi_env_t e, int32_t v, napi_value_t *o) {
    return ((pfn_create_int32)fn)(e, v, o);
}
static napi_status_t goq_get_undefined(uintptr_t fn, napi_env_t e, napi_value_t *o) {
    return ((pfn_get_undefined)fn)(e, o);
}
static napi_status_t goq_get_null(uintptr_t fn, napi_env_t e, napi_value_t *o) {
    return ((pfn_get_null)fn)(e, o);
}
static napi_status_t goq_create_ref(uintptr_t fn, napi_env_t e, napi_value_t v, uint32_t count, napi_value_t *o) {
    return ((pfn_create_ref)fn)(e, v, count, o);
}
static napi_status_t goq_get_ref(uintptr_t fn, napi_env_t e, napi_value_t ref, napi_value_t *o) {
    return ((pfn_get_ref)fn)(e, ref, o);
}
static napi_status_t goq_open_scope(uintptr_t fn, napi_env_t e, napi_value_t *o) {
    return ((pfn_open_scope)fn)(e, o);
}
static napi_status_t goq_close_scope(uintptr_t fn, napi_env_t e, napi_value_t scope) {
    return ((pfn_close_scope)fn)(e, scope);
}

// The function-pointer table the shell resolves and hands over. Every field is
// a raw uintptr_t (not a function-pointer typedef), so the Go side can read the
// words and pass them to the helpers above. Field order must match the C side's
// 20-word layout (env first, then the 19 pointers) and the Go VTable one-for-one.
typedef struct goq_napi_vtable {
    uintptr_t env;
    uintptr_t get_global;
    uintptr_t get_named_property;
    uintptr_t set_named_property;
    uintptr_t call_function;
    uintptr_t create_string_utf8;
    uintptr_t create_array;
    uintptr_t set_element;
    uintptr_t get_value_string_utf8;
    uintptr_t create_object;
    uintptr_t create_int32;
    uintptr_t get_undefined;
    uintptr_t get_null;
    uintptr_t create_reference;
    uintptr_t get_reference_value;
    uintptr_t open_handle_scope;
    uintptr_t close_handle_scope;
    uintptr_t create_function;   // unused in stage 0
    uintptr_t define_class;      // unused in stage 0
    uintptr_t get_cb_info;       // unused in stage 0
} goq_napi_vtable;

// Retained bundle for the C side. goq_recv_napi now takes the vtable and the
// two strings directly, but this struct stays authoritative so the shell can
// keep a single place for the handoff fields.
typedef struct goq_boot_ctx {
    const goq_napi_vtable *napi;
    napi_value_t           session;      // NT wrapper session (nullable)
    const char            *self_uin;     // logged-in uin (nullable)
    const char            *pipe_name;    // IPC pipe/socket name (nullable)
    uintptr_t              pipe_handle;  // already-open IPC handle (0 = none)
} goq_boot_ctx;
*/
import "C"

import "unsafe"

// main blocks forever: c-archive's runtime.main would otherwise run this empty
// main, finish, and walk the runtime shutdown path, which deadlocks at
// _cgo_wait_runtime_init_done when loaded into a non-Go host (QQ). Blocking
// keeps the runtime up; the exported goq_boot/goq_recv_napi do the real work.
func main() { select {} }

//export goq_boot
func goq_boot() {
	diagLog("goq_boot enter")
	runtimeSetup()
	diagLog("goq_boot done")
}

//export goq_recv_napi
func goq_recv_napi(v *C.goq_napi_vtable, selfUin *C.char, pipeName *C.char) {
	diagLog("recv_napi enter")
	if v == nil {
		diagLog("recv_napi v nil")
		return
	}
	vt := vtableFromC(v)
	diagLog("recv_napi vtable done")
	bindPrims(vt)
	diagLog("recv_napi bindPrims done")

	ctx := &BootCtx{
		Env:      NapiEnv(uintptr(v.env)),
		VT:       vt,
		SelfUin:  C.GoString(selfUin),
		PipeName: C.GoString(pipeName),
	}
	// boot() starts the serve loop on a Go goroutine and returns immediately;
	// it must never block this caller (QQ's JS thread).
	_ = boot(ctx)
	diagLog("recv_napi boot done")
}

// vtableFromC copies the shell's function-pointer table into the Go VTable.
func vtableFromC(v *C.goq_napi_vtable) *VTable {
	return &VTable{
		GetGlobal:         uintptr(v.get_global),
		GetNamedProperty:  uintptr(v.get_named_property),
		SetNamedProperty:  uintptr(v.set_named_property),
		CallFunction:      uintptr(v.call_function),
		CreateStringUTF8:  uintptr(v.create_string_utf8),
		CreateArray:       uintptr(v.create_array),
		SetElement:        uintptr(v.set_element),
		GetStringUTF8:     uintptr(v.get_value_string_utf8),
		CreateObject:      uintptr(v.create_object),
		CreateInt32:       uintptr(v.create_int32),
		GetUndefined:      uintptr(v.get_undefined),
		GetNull:           uintptr(v.get_null),
		CreateReference:   uintptr(v.create_reference),
		GetReferenceValue: uintptr(v.get_reference_value),
		OpenHandleScope:   uintptr(v.open_handle_scope),
		CloseHandleScope:  uintptr(v.close_handle_scope),
		CreateFunction:    uintptr(v.create_function),
		DefineClass:       uintptr(v.define_class),
		GetCbInfo:         uintptr(v.get_cb_info),
	}
}

// bindPrims assigns the real trampolines. It captures vt so each primitive
// reads the shell's function pointers at call time (no global state).
func bindPrims(vt *VTable) {
	if vt == nil {
		return
	}

	pGetGlobal = func(env NapiEnv, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_get_global(C.uintptr_t(vt.GetGlobal), C.napi_env_t(unsafe.Pointer(env)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pGetNamedProperty = func(env NapiEnv, obj NapiValue, name string, out *NapiValue) NapiStatus {
		cname := C.CString(name)
		defer C.free(unsafe.Pointer(cname))
		var o C.napi_value_t
		st := C.goq_get_named(C.uintptr_t(vt.GetNamedProperty), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(obj)), cname, &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pSetNamedProperty = func(env NapiEnv, obj NapiValue, name string, val NapiValue) NapiStatus {
		cname := C.CString(name)
		defer C.free(unsafe.Pointer(cname))
		return NapiStatus(C.goq_set_named(C.uintptr_t(vt.SetNamedProperty), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(obj)), cname, C.napi_value_t(unsafe.Pointer(val))))
	}

	pCallFunction = func(env NapiEnv, recv, fnv NapiValue, argv []NapiValue, out *NapiValue) NapiStatus {
		argBuf := make([]C.napi_value_t, len(argv))
		for i, a := range argv {
			argBuf[i] = C.napi_value_t(unsafe.Pointer(a))
		}
		var argvPtr *C.napi_value_t
		if len(argBuf) > 0 {
			argvPtr = &argBuf[0]
		}
		var o C.napi_value_t
		st := C.goq_call_fn(C.uintptr_t(vt.CallFunction), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(recv)), C.napi_value_t(unsafe.Pointer(fnv)),
			C.size_t(len(argv)), argvPtr, &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pCreateStringUTF8 = func(env NapiEnv, s string, out *NapiValue) NapiStatus {
		cs := C.CString(s)
		defer C.free(unsafe.Pointer(cs))
		var o C.napi_value_t
		st := C.goq_create_string(C.uintptr_t(vt.CreateStringUTF8), C.napi_env_t(unsafe.Pointer(env)),
			cs, C.size_t(len(s)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pCreateArray = func(env NapiEnv, n int, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_create_array(C.uintptr_t(vt.CreateArray), C.napi_env_t(unsafe.Pointer(env)), C.size_t(n), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pSetElement = func(env NapiEnv, arr NapiValue, idx uint32, val NapiValue) NapiStatus {
		return NapiStatus(C.goq_set_element(C.uintptr_t(vt.SetElement), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(arr)), C.uint32_t(idx), C.napi_value_t(unsafe.Pointer(val))))
	}

	pGetStringUTF8 = func(env NapiEnv, v NapiValue, out *string) NapiStatus {
		envC := C.napi_env_t(unsafe.Pointer(env))
		valC := C.napi_value_t(unsafe.Pointer(v))
		fnv := C.uintptr_t(vt.GetStringUTF8)
		var need C.size_t
		if st := C.goq_get_string(fnv, envC, valC, nil, 0, &need); st != 0 {
			return NapiStatus(st)
		}
		// node's napi reports the length including the NUL terminator.
		buf := make([]byte, int(need)+1)
		var got C.size_t
		if st := C.goq_get_string(fnv, envC, valC, (*C.char)(unsafe.Pointer(&buf[0])), C.size_t(len(buf)), &got); st != 0 {
			return NapiStatus(st)
		}
		*out = string(buf[:int(got)])
		return NapiOK
	}

	pCreateObject = func(env NapiEnv, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_create_object(C.uintptr_t(vt.CreateObject), C.napi_env_t(unsafe.Pointer(env)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pCreateInt32 = func(env NapiEnv, v int32, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_create_int32(C.uintptr_t(vt.CreateInt32), C.napi_env_t(unsafe.Pointer(env)), C.int32_t(v), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pGetUndefined = func(env NapiEnv, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_get_undefined(C.uintptr_t(vt.GetUndefined), C.napi_env_t(unsafe.Pointer(env)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pGetNull = func(env NapiEnv, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_get_null(C.uintptr_t(vt.GetNull), C.napi_env_t(unsafe.Pointer(env)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pCreateRef = func(env NapiEnv, v NapiValue, count uint32, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_create_ref(C.uintptr_t(vt.CreateReference), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(v)), C.uint32_t(count), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pGetRefValue = func(env NapiEnv, ref NapiValue, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_get_ref(C.uintptr_t(vt.GetReferenceValue), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(ref)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pOpenScope = func(env NapiEnv, out *NapiValue) NapiStatus {
		var o C.napi_value_t
		st := C.goq_open_scope(C.uintptr_t(vt.OpenHandleScope), C.napi_env_t(unsafe.Pointer(env)), &o)
		*out = NapiValue(uintptr(o))
		return NapiStatus(st)
	}

	pCloseScope = func(env NapiEnv, scope NapiValue) NapiStatus {
		return NapiStatus(C.goq_close_scope(C.uintptr_t(vt.CloseHandleScope), C.napi_env_t(unsafe.Pointer(env)),
			C.napi_value_t(unsafe.Pointer(scope))))
	}
}
