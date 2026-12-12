package main

// napi_test.go — proves the array, element and Map engine primitives route the
// right fn index and argument layout through the bridge, without cgo or a live
// QQ. The shared-memory submit itself is exercised end-to-end only inside QQ.

import (
	"errors"
	"testing"
)

func TestCreateArrayRoutesFnAndArgs(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			if fn != FNCreateArray {
				t.Fatalf("want FNCreateArray, got %d", fn)
			}
			if a.i32 != 5 {
				t.Fatalf("want length 5, got %d", a.i32)
			}
			return bridgeRes{status: NapiOK, value: 77}, nil
		},
	}
	v, err := b.createArray(5)
	if err != nil || v != 77 {
		t.Fatalf("createArray: v=%d err=%v", v, err)
	}
}

func TestCreateArraySurfacesStatusError(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			return bridgeRes{status: NapiGenericFailure}, nil
		},
	}
	if _, err := b.createArray(0); err == nil {
		t.Fatal("want status error, got nil")
	}
}

func TestSetElementRoutesFnAndArgs(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			if fn != FNSetElement {
				t.Fatalf("want FNSetElement, got %d", fn)
			}
			if a.v0 != 10 || a.v1 != 20 || a.i32 != 3 {
				t.Fatalf("bad args: %+v", a)
			}
			return bridgeRes{status: NapiOK}, nil
		},
	}
	if err := b.setElement(10, 3, 20); err != nil {
		t.Fatalf("setElement: %v", err)
	}
}

func TestArrayAndSetElementNeedBridge(t *testing.T) {
	if _, err := (&Engine{}).Array(1); err != ErrNoBridge {
		t.Fatalf("Array: want ErrNoBridge, got %v", err)
	}
	if err := (&Engine{}).SetElement(1, 0, 2); err != ErrNoBridge {
		t.Fatalf("SetElement: want ErrNoBridge, got %v", err)
	}
	if _, err := (&Engine{}).MakeMap(nil); err != ErrNoBridge {
		t.Fatalf("MakeMap: want ErrNoBridge, got %v", err)
	}
}

func TestMakeMapBuildsRealMapViaReflectConstruct(t *testing.T) {
	const (
		global     NapiValue = 1
		mapCtor    NapiValue = 10
		reflectObj NapiValue = 11
		construct  NapiValue = 12
	)
	var created []int
	var setIdx []uint32
	var lastCall struct {
		recv NapiValue
		fn   NapiValue
		argv []NapiValue
	}
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			switch fn {
			case FNGetGlobal:
				return bridgeRes{status: NapiOK, value: global}, nil
			case FNGetNamedProperty:
				switch a.str {
				case "Map":
					return bridgeRes{status: NapiOK, value: mapCtor}, nil
				case "Reflect":
					return bridgeRes{status: NapiOK, value: reflectObj}, nil
				case "construct":
					return bridgeRes{status: NapiOK, value: construct}, nil
				}
				return bridgeRes{status: NapiGenericFailure}, nil
			case FNCreateArray:
				created = append(created, int(a.i32))
				return bridgeRes{status: NapiOK, value: NapiValue(100 + len(created))}, nil
			case FNSetElement:
				setIdx = append(setIdx, uint32(a.i32))
				return bridgeRes{status: NapiOK}, nil
			case FNCallFunction:
				lastCall.recv = a.v0
				lastCall.fn = a.v1
				lastCall.argv = append([]NapiValue(nil), a.argv...)
				return bridgeRes{status: NapiOK, value: 999}, nil
			}
			return bridgeRes{}, errors.New("unexpected fn")
		},
	}

	entries := [][2]NapiValue{{11, 12}, {21, 22}}
	v, err := (&Engine{}).makeMap(b, entries)
	if err != nil || v != 999 {
		t.Fatalf("makeMap: v=%d err=%v", v, err)
	}

	// createArray sizes: entries array (len 2), two pair arrays (len 2 each),
	// then the Reflect.construct argument list (len 1).
	wantCreated := []int{2, 2, 2, 1}
	if len(created) != len(wantCreated) {
		t.Fatalf("createArray sizes = %v, want %v", created, wantCreated)
	}
	for i := range wantCreated {
		if created[i] != wantCreated[i] {
			t.Fatalf("createArray sizes = %v, want %v", created, wantCreated)
		}
	}

	// setElement writes: 2 keys + 2 values for the pairs, 2 pair writes, then 1
	// argument-list write = 7 total.
	if len(setIdx) != 7 {
		t.Fatalf("setElement count = %d, want 7", len(setIdx))
	}

	// The final Reflect.construct call receives the Map constructor and the
	// single-entry argument list.
	if lastCall.recv != reflectObj {
		t.Fatalf("construct recv = %d, want %d", lastCall.recv, reflectObj)
	}
	if lastCall.fn != construct {
		t.Fatalf("construct fn = %d, want %d", lastCall.fn, construct)
	}
	if len(lastCall.argv) != 2 || lastCall.argv[0] != mapCtor {
		t.Fatalf("construct argv = %v, want [%d argList]", lastCall.argv, mapCtor)
	}
}
