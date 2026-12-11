package hub

import "time"

// OpenApp is one application with a window: what the phone can ask to close.
type OpenApp struct {
	ID     string  `json:"id"` // 12 hex digits, the key of app.kill.<id>
	Label  string  `json:"label"`
	CPU    float64 `json:"cpu"`
	Mem    float64 `json:"mem"`
	Count  int     `json:"count"`
	Window bool    `json:"window"` // false: runs only in the background
	Hung   bool    `json:"hung"`   // Windows reports it as not responding
}

// AppsUpdate is one poll of the apps domain.
type AppsUpdate struct {
	Items []OpenApp
	Fault string
}

// UpdateApps replaces the open-app list and emits one apps event. A fault keeps the
// previous list but reports it with that state.
func (h *Hub) UpdateApps(u AppsUpdate) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.appsDom.fault = u.Fault
	if u.Fault == "" {
		h.openApps, h.appsDom.updatedAt = u.Items, h.now()
	}
	h.publishLocked("apps", h.appsPayloadLocked())
}

// HasOpenApp reports whether the last poll listed this app.
func (h *Hub) HasOpenApp(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, a := range h.openApps {
		if a.ID == id {
			return true
		}
	}
	return false
}

func (h *Hub) appsPayloadLocked() []byte {
	now := h.now()
	state, age := health(h.appsDom.updatedAt, h.appsDom.fault, now, h.sensorsStale, h.sensorsDead)
	items := append([]OpenApp{}, h.openApps...) // JSON [] and never null
	return marshal(domainEnvelope[OpenApp]{TS: now.Format(time.RFC3339), State: state, AgeMs: age, Items: items})
}
