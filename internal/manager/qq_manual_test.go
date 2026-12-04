package manager

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"obrt/internal/obs"
)

func TestQQAutoInjectFalseStartsControlPlaneWithoutOpeningQQ(t *testing.T) {
	root := testRoot(t)
	inst, err := newInstance(Config{
		ID: "qq-manual", Enabled: true,
		Source:    SourceConfig{Kind: "qq", AutoInject: false, InjectMode: "auto"},
		HTTP:      HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: freePort(t), Path: "/", MaxBody: 1 << 20},
		StorePath: filepath.Join(root, "qq.db"), DataDir: root, MessageFormat: "array",
	}, obs.New(obs.Warn, 64, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := inst.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer inst.Stop(context.Background())
	if inst.ep != nil || inst.qqlnk.HookedPID() != 0 {
		t.Fatalf("dormant startup touched QQ: ep=%v pid=%d", inst.ep, inst.qqlnk.HookedPID())
	}
	if !inst.running {
		t.Fatal("control-plane instance did not start")
	}
}

func TestQQCaptureStopsWithoutStoppingControlPlane(t *testing.T) {
	root := testRoot(t)
	inst, err := newInstance(Config{
		ID: "qq-detach", Enabled: true,
		Source:    SourceConfig{Kind: "qq", DLLPath: filepath.Join(root, "unused.dll"), AutoInject: false, InjectMode: "auto"},
		HTTP:      HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: freePort(t), Path: "/", MaxBody: 1 << 20},
		StorePath: filepath.Join(root, "qq.db"), DataDir: root, MessageFormat: "array",
	}, obs.New(obs.Warn, 64, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := inst.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer inst.Stop(context.Background())

	if err := inst.startQQCapture(context.Background()); err != nil {
		t.Fatal(err)
	}
	if inst.ep == nil {
		t.Fatal("manual inject did not create QQ endpoint")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := inst.StopQQCapture(ctx); err != nil {
		t.Fatal(err)
	}
	if !inst.running {
		t.Fatal("detach stopped control plane")
	}
	if inst.ep != nil || inst.qqlnk.HookedPID() != 0 {
		t.Fatalf("stale capture remains: ep=%v pid=%d", inst.ep, inst.qqlnk.HookedPID())
	}
}
