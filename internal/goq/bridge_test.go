package main

// bridge_test.go — proves the pure-Go bridge methods route the right fn index,
// decode results, and fail fast when the submit primitive is absent, without
// needing cgo or a live QQ. The shared-memory submit itself lives in
// bridge_cgo.go and is exercised end-to-end only inside QQ.

import (
	"errors"
	"testing"
)

func TestBridgeMethodsNeedSubmit(t *testing.T) {
	// A Bridge with no submit (the !cgo shape) must fail fast, not panic.
	b := &Bridge{}
	if _, err := b.getGlobal(); err != ErrNoBridge {
		t.Fatalf("getGlobal: want ErrNoBridge, got %v", err)
	}
	if _, err := b.readString(1); err != ErrNoBridge {
		t.Fatalf("readString: want ErrNoBridge, got %v", err)
	}
	if err := b.setNamedProperty(0, "x", 1); err != ErrNoBridge {
		t.Fatalf("setNamedProperty: want ErrNoBridge, got %v", err)
	}
}

func TestBridgeMethodRoutesFnAndArgs(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			if fn != FNGetNamedProperty {
				t.Fatalf("want FNGetNamedProperty, got %d", fn)
			}
			if a.v0 != 42 || a.str != "k" {
				t.Fatalf("bad args: %+v", a)
			}
			return bridgeRes{status: NapiGenericFailure}, nil
		},
	}
	if _, err := b.getNamedProperty(42, "k"); err == nil {
		t.Fatalf("want status error, got nil")
	}
}

func TestBridgeMethodSurfacesSubmitError(t *testing.T) {
	sentinel := errors.New("boom")
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			return bridgeRes{}, sentinel
		},
	}
	if _, err := b.getGlobal(); err != sentinel {
		t.Fatalf("want sentinel, got %v", err)
	}
}

func TestBridgeSuccessDecodesValue(t *testing.T) {
	b := &Bridge{
		submit: func(fn BridgeFn, a bridgeArgs) (bridgeRes, error) {
			return bridgeRes{status: NapiOK, value: 99, str: "u"}, nil
		},
	}
	v, err := b.getGlobal()
	if err != nil || v != 99 {
		t.Fatalf("getGlobal: v=%d err=%v", v, err)
	}
	s, err := b.readString(1)
	if err != nil || s != "u" {
		t.Fatalf("readString: s=%q err=%v", s, err)
	}
}
