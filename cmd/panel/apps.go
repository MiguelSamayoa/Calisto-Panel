package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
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
	"com.docker.backend.exe": true, // killing it stops the engine abruptly; Docker has its own button
}

// appID is the stable key of an app (all processes of one executable name).
func appID(name string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	return hex.EncodeToString(sum[:6])
}

// userApps keeps the processes that can be offered for closing (apps of this user's
// session, not protected) and renames each helper after the app it belongs to, so one app
// is one entry. A child is folded into the app that started it when it has no window or
// is installed inside that app's folder; a program with its own window elsewhere, such as
// a browser opened from a link or a Steam game, stays separate.
func userApps(samples []winutil.ProcSample, wins []winutil.AppWindow, f procFilter, session uint32) []winutil.ProcSample {
	// exclude hides whole apps, not helpers: it is applied to the app a process belongs to
	member := f
	member.exclude = nil
	self := uint32(os.Getpid()) // its children are the panel's own docker and vmrun polls
	apps := map[uint32]winutil.ProcSample{}
	for _, s := range samples {
		if s.Session == session && s.Parent != self && s.Path != "" && member.app(s) && !protectedApps[strings.ToLower(s.Name)] {
			apps[s.PID] = s
		}
	}
	windowed := map[uint32]bool{}
	for _, w := range wins {
		windowed[w.PID] = true
	}
	out := make([]winutil.ProcSample, 0, len(apps))
	for _, s := range samples {
		cur, ok := apps[s.PID]
		if !ok {
			continue
		}
		for depth := 0; depth < 16; depth++ {
			parent, ok := apps[cur.Parent]
			// a parent younger than its child is a recycled pid
			if !ok || parent.PID == cur.PID || parent.Created > cur.Created || !belongs(cur, parent, windowed[cur.PID]) {
				break
			}
			cur = parent
		}
		if !f.app(cur) {
			continue
		}
		s.Name = cur.Name
		out = append(out, s)
	}
	return out
}

func belongs(child, parent winutil.ProcSample, windowed bool) bool {
	c, p := strings.ToLower(child.Path), strings.ToLower(parent.Path)
	if strings.Contains(c, `\steamapps\`) {
		return false // a game, not part of Steam
	}
	return !windowed || strings.HasPrefix(c, p[:strings.LastIndex(p, `\`)+1])
}

// openApps turns per-app totals into the list: not responding first, then apps with a
// window, then background ones; each group by memory.
func openApps(totals []hub.ProcessUpdate, samples []winutil.ProcSample, wins []winutil.AppWindow) []hub.OpenApp {
	name := make(map[uint32]string, len(samples))
	for _, s := range samples {
		name[s.PID] = strings.ToLower(s.Name)
	}
	windowed, hung := map[string]bool{}, map[string]bool{}
	for _, w := range wins {
		if n, ok := name[w.PID]; ok {
			windowed[n] = true
			hung[n] = hung[n] || w.Hung
		}
	}
	out := make([]hub.OpenApp, 0, len(totals))
	for _, p := range totals {
		out = append(out, hub.OpenApp{ID: appID(p.ID), Label: p.Label, CPU: p.CPU, Mem: p.Mem, Count: p.Count, Window: windowed[p.ID], Hung: hung[p.ID]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Hung != out[j].Hung {
			return out[i].Hung
		}
		if out[i].Window != out[j].Window {
			return out[i].Window
		}
		return out[i].Mem > out[j].Mem
	})
	return out
}

// appCloser closes one app from a fresh look at the machine: a responding app with windows
// is asked to close them; one that is not responding, or only runs in the background, has
// its processes terminated.
type appCloser struct {
	session   uint32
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
	wins, err := c.windows()
	if err != nil {
		return err
	}
	targets := map[uint32]string{} // pid -> image path
	for _, s := range userApps(samples, wins, c.filter, c.session) {
		if appID(s.Name) == id {
			targets[s.PID] = s.Path
		}
	}
	if len(targets) == 0 {
		return errors.New("the app is no longer running")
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
	if hung || len(mine) == 0 {
		for pid, path := range targets {
			errs = append(errs, c.kill(pid, path))
		}
	} else {
		for _, w := range mine {
			errs = append(errs, c.close(w.Handle))
		}
	}
	return errors.Join(errs...)
}
