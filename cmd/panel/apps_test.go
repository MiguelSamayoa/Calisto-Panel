package main

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/MiguelSamayoa/calisto-panel/internal/config"
	"github.com/MiguelSamayoa/calisto-panel/internal/hub"
	"github.com/MiguelSamayoa/calisto-panel/internal/winutil"
)

func TestUserAppsFoldsHelpers(t *testing.T) {
	p := func(pid, parent uint32, name, path string) winutil.ProcSample {
		return winutil.ProcSample{PID: pid, Parent: parent, Name: name, Path: path, Session: 1, Created: uint64(pid)}
	}
	samples := []winutil.ProcSample{
		p(1, 0, "explorer.exe", `C:\Windows\explorer.exe`),
		p(2, 1, "steam.exe", `C:\Steam\steam.exe`),
		p(3, 2, "steamwebhelper.exe", `C:\Steam\bin\steamwebhelper.exe`),
		p(4, 2, "game.exe", `C:\Steam\steamapps\common\g\game.exe`),
		p(5, 2, "browser.exe", `C:\Browser\browser.exe`),  // own window, opened from Steam
		p(6, 2, "webview.exe", `C:\Edge\webview.exe`),     // windowless helper installed elsewhere
		{PID: 7, Name: "svc.exe", Path: `C:\Svc\svc.exe`}, // session 0
		p(8, 1, "vmware-vmx.exe", `C:\VM\vmware-vmx.exe`),
	}
	got := map[uint32]string{}
	for _, s := range userApps(samples, []winutil.AppWindow{{PID: 3}, {PID: 4}, {PID: 5}}, newProcFilter(`C:\Windows`, config.Processes{}), 1) {
		got[s.PID] = s.Name
	}
	want := map[uint32]string{2: "steam.exe", 3: "steam.exe", 4: "game.exe", 5: "browser.exe", 6: "steam.exe"}
	if !maps.Equal(got, want) {
		t.Fatalf("apps = %v, want %v", got, want)
	}
}

func TestExcludeHidesAppsNotHelpers(t *testing.T) {
	samples := []winutil.ProcSample{
		{PID: 1, Name: "chat.exe", Path: `C:\Chat\chat.exe`, Created: 1},
		{PID: 2, Parent: 1, Name: "webview.exe", Path: `C:\Edge\webview.exe`, Created: 2},
		{PID: 3, Name: "webview.exe", Path: `C:\Edge\webview.exe`, Created: 3}, // orphan
	}
	got := userApps(samples, nil, newProcFilter(`C:\Windows`, config.Processes{Exclude: []string{"webview"}}), 0)
	if len(got) != 2 || got[0].Name != "chat.exe" || got[1].Name != "chat.exe" {
		t.Fatalf("apps = %+v, want chat.exe with its helper and no orphan", got)
	}
}

func TestOpenAppsOrder(t *testing.T) {
	samples := []winutil.ProcSample{{PID: 1, Name: "a.exe"}, {PID: 2, Name: "bg.exe"}, {PID: 4, Name: "b.exe"}}
	totals := []hub.ProcessUpdate{{ID: "bg.exe", Mem: 99}, {ID: "a.exe", Mem: 9}, {ID: "b.exe", Mem: 1}}
	got := openApps(totals, samples, []winutil.AppWindow{{PID: 1}, {PID: 4, Hung: true}})
	if len(got) != 3 || got[0].ID != appID("b.exe") || got[1].ID != appID("a.exe") || got[2].Window {
		t.Fatalf("apps = %+v, want hung b.exe, windowed a.exe, background bg.exe", got)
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
				{PID: 5, Name: "tray.exe", Path: `C:\Apps\tray.exe`},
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
	if err := c.Close(context.Background(), appID("tray.exe")); err != nil || !slices.Equal(killed, []uint32{5}) {
		t.Fatalf("background: err=%v killed=%v", err, killed)
	}
	killed = nil
	if err := c.Close(context.Background(), appID("vmware-vmx.exe")); err == nil || killed != nil {
		t.Fatalf("a protected app must not be touched: err=%v killed=%v", err, killed)
	}
}
