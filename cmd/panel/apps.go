package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"

	"github.com/MiguelSamayoa/calisto-panel/internal/hub"
	"github.com/MiguelSamayoa/calisto-panel/internal/winutil"
)

// protectedApps are never listed, so they can never be closed from the phone: the shell,
// the panel itself and its sensor source, and the processes behind a VM or WSL2, where
// killing is a forced power-off.
var protectedApps = map[string]bool{
	"explorer.exe": true, "panel.exe": true, "librehardwaremonitor.exe": true,
	"vmware-vmx.exe": true, "vmmem": true, "vmmemwsl": true,
}

// appID is the stable key of an app (all processes of one executable name).
func appID(name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	return hex.EncodeToString(sum[:6])
}

// openApps keeps, from the per-executable totals, those that own a taskbar window.
// Not responding first, then by memory.
func openApps(totals []hub.ProcessUpdate, samples []winutil.ProcSample, wins []winutil.AppWindow) []hub.OpenApp {
	name := make(map[uint32]string, len(samples))
	for _, s := range samples {
		name[s.PID] = strings.ToLower(s.Name)
	}
	hung := map[string]bool{} // present = has a window
	for _, w := range wins {
		if n, ok := name[w.PID]; ok {
			hung[n] = hung[n] || w.Hung
		}
	}
	var out []hub.OpenApp
	for _, p := range totals {
		h, windowed := hung[p.ID]
		if !windowed || protectedApps[p.ID] {
			continue
		}
		out = append(out, hub.OpenApp{ID: appID(p.ID), Label: p.Label, CPU: p.CPU, Mem: p.Mem, Count: p.Count, Hung: h})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Hung != out[j].Hung {
			return out[i].Hung
		}
		return out[i].Mem > out[j].Mem
	})
	return out
}

// appCloser closes one app from a fresh look at the machine: a responding app is asked
// to close its windows; one that is not responding has its processes terminated.
type appCloser struct {
	filter    procFilter
	processes func() ([]winutil.ProcSample, error)
	windows   func() ([]winutil.AppWindow, error)
	close     func(h uintptr) error
	kill      func(pid uint32, path string) error
}

func (c appCloser) Close(_ context.Context, id string) error {
	samples, err := c.processes()
	if err != nil {
		return err
	}
	targets := map[uint32]string{} // pid -> image path
	for _, s := range samples {
		if c.filter.app(s) && s.Path != "" && !protectedApps[strings.ToLower(s.Name)] && appID(s.Name) == id {
			targets[s.PID] = s.Path
		}
	}
	if len(targets) == 0 {
		return errors.New("the app is no longer running")
	}
	wins, err := c.windows()
	if err != nil {
		return err
	}
	var mine []winutil.AppWindow
	hung := false
	for _, w := range wins {
		if _, ok := targets[w.PID]; ok {
			mine = append(mine, w)
			hung = hung || w.Hung
		}
	}
	var errs []error
	switch {
	case hung:
		for pid, path := range targets {
			errs = append(errs, c.kill(pid, path))
		}
	case len(mine) == 0:
		return errors.New("the app has no window to close")
	default:
		for _, w := range mine {
			errs = append(errs, c.close(w.Handle))
		}
	}
	return errors.Join(errs...)
}
