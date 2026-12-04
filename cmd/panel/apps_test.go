package main

import (
	"context"
	"slices"
	"testing"

	"github.com/MiguelSamayoa/calisto-panel/internal/config"
	"github.com/MiguelSamayoa/calisto-panel/internal/hub"
	"github.com/MiguelSamayoa/calisto-panel/internal/winutil"
)

func TestOpenAppsOnlyWindowedUnprotected(t *testing.T) {
	samples := []winutil.ProcSample{{PID: 1, Name: "a.exe"}, {PID: 2, Name: "bg.exe"}, {PID: 3, Name: "vmware-vmx.exe"}, {PID: 4, Name: "b.exe"}}
	totals := []hub.ProcessUpdate{{ID: "a.exe", Mem: 9}, {ID: "bg.exe"}, {ID: "vmware-vmx.exe"}, {ID: "b.exe", Mem: 1}}
	got := openApps(totals, samples, []winutil.AppWindow{{PID: 1}, {PID: 3}, {PID: 4, Hung: true}})
	if len(got) != 2 || got[0].ID != appID("b.exe") || !got[0].Hung || got[1].ID != appID("a.exe") {
		t.Fatalf("apps = %+v, want hung b.exe then a.exe", got)
	}
}

func TestCloseAsksFirstAndKillsOnlyWhenHung(t *testing.T) {
	var closed []uintptr
	var killed []uint32
	hung := false
	c := appCloser{
		filter: newProcFilter(`C:\Windows`, config.Processes{}),
		processes: func() ([]winutil.ProcSample, error) {
			return []winutil.ProcSample{
				{PID: 1, Name: "a.exe", Path: `C:\Apps\a.exe`},
				{PID: 2, Name: "a.exe", Path: `C:\Apps\a.exe`},
				{PID: 3, Name: "other.exe", Path: `C:\Apps\other.exe`},
				{PID: 4, Name: "vmware-vmx.exe", Path: `C:\Apps\vmware-vmx.exe`},
			}, nil
		},
		windows: func() ([]winutil.AppWindow, error) {
			return []winutil.AppWindow{{Handle: 10, PID: 1, Hung: hung}, {Handle: 30, PID: 3}, {Handle: 40, PID: 4, Hung: true}}, nil
		},
		close: func(h uintptr) error { closed = append(closed, h); return nil },
		kill:  func(pid uint32, _ string) error { killed = append(killed, pid); return nil },
	}
	if err := c.Close(context.Background(), appID("a.exe")); err != nil || !slices.Equal(closed, []uintptr{10}) || killed != nil {
		t.Fatalf("responding: err=%v closed=%v killed=%v", err, closed, killed)
	}
	hung, closed = true, nil
	err := c.Close(context.Background(), appID("a.exe"))
	slices.Sort(killed)
	if err != nil || closed != nil || !slices.Equal(killed, []uint32{1, 2}) {
		t.Fatalf("hung: err=%v closed=%v killed=%v", err, closed, killed)
	}
	killed = nil
	if err := c.Close(context.Background(), appID("vmware-vmx.exe")); err == nil || killed != nil {
		t.Fatalf("a protected app must not be touched: err=%v killed=%v", err, killed)
	}
}
