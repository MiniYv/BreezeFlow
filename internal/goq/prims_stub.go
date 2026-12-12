//go:build !cgo

package main

// prims_stub.go — the napi trampolines when cgo is disabled. Every primitive
// fails with NapiGenericFailure, which the engine surfaces as an error. This
// keeps the pure-Go half compilable and unit-testable outside QQ (no node
// library is linked).

func bindPrims(_ *VTable) {
	// Nothing to bind: the trampolines below always fail, so the engine's error
	// paths can be exercised without a real napi env.
}

func init() {
	fail := func() NapiStatus { return NapiGenericFailure }
	pGetGlobal = func(env NapiEnv, out *NapiValue) NapiStatus { return fail() }
	pGetNamedProperty = func(env NapiEnv, obj NapiValue, name string, out *NapiValue) NapiStatus {
		return fail()
	}
	pSetNamedProperty = func(env NapiEnv, obj NapiValue, name string, val NapiValue) NapiStatus {
		return fail()
	}
	pCallFunction = func(env NapiEnv, recv, fn NapiValue, argv []NapiValue, out *NapiValue) NapiStatus {
		return fail()
	}
	pCreateStringUTF8 = func(env NapiEnv, s string, out *NapiValue) NapiStatus { return fail() }
	pCreateArray = func(env NapiEnv, n int, out *NapiValue) NapiStatus { return fail() }
	pSetElement = func(env NapiEnv, arr NapiValue, idx uint32, val NapiValue) NapiStatus {
		return fail()
	}
	pGetStringUTF8 = func(env NapiEnv, v NapiValue, out *string) NapiStatus { return fail() }
	pCreateObject = func(env NapiEnv, out *NapiValue) NapiStatus { return fail() }
	pCreateInt32 = func(env NapiEnv, v int32, out *NapiValue) NapiStatus { return fail() }
	pGetUndefined = func(env NapiEnv, out *NapiValue) NapiStatus { return fail() }
	pGetNull = func(env NapiEnv, out *NapiValue) NapiStatus { return fail() }
	pCreateRef = func(env NapiEnv, v NapiValue, count uint32, out *NapiValue) NapiStatus {
		return fail()
	}
	pGetRefValue = func(env NapiEnv, ref NapiValue, out *NapiValue) NapiStatus { return fail() }
	pOpenScope = func(env NapiEnv, out *NapiValue) NapiStatus { return fail() }
	pCloseScope = func(env NapiEnv, scope NapiValue) NapiStatus { return fail() }
}
