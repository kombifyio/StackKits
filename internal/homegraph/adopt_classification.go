package homegraph

import "strings"

// entityDomainClass maps a Home Assistant entity_id domain to a kombify device
// class (HOME-GRAPH-TARGET.md section 6).
func entityDomainClass(entityID string) string {
	domain, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(entityID)), ".")
	if !ok || domain == "" {
		return ClassOther
	}
	switch domain {
	case "camera":
		return ClassCamera
	case "lock":
		return ClassLock
	case "alarm_control_panel":
		return ClassAlarm
	case "media_player":
		return ClassSpeaker
	case "light", "switch", "cover", "climate", "fan":
		return ClassActuator
	case "sensor", "binary_sensor":
		return ClassSensor
	default:
		return ClassOther
	}
}

// isPrivateMirrorClass reports whether class requires explicit opt-in via
// Graph.MirrorClasses before mirroring from Home Assistant.
func isPrivateMirrorClass(class string) bool {
	return class == ClassCamera || class == ClassLock || class == ClassAlarm
}

type deviceClasses struct {
	primary string
	private map[string]bool
}

func indexDeviceClasses(entities []HAEntity) map[string]deviceClasses {
	idx := map[string]deviceClasses{}
	for _, e := range entities {
		if e.DeviceID == nil || *e.DeviceID == "" {
			continue
		}
		cls := entityDomainClass(e.EntityID)
		cur, ok := idx[*e.DeviceID]
		if !ok {
			cur = deviceClasses{primary: ClassOther}
		}
		if deviceClassPriority[cls] > deviceClassPriority[cur.primary] {
			cur.primary = cls
		}
		if isPrivateMirrorClass(cls) {
			if cur.private == nil {
				cur.private = map[string]bool{}
			}
			cur.private[cls] = true
		}
		idx[*e.DeviceID] = cur
	}
	return idx
}

func classifyHADevice(haDeviceID string, idx map[string]deviceClasses) string {
	if c, ok := idx[haDeviceID]; ok && c.primary != "" {
		return c.primary
	}
	return ClassOther
}

func mirrorClassAllowed(haDeviceID string, idx map[string]deviceClasses, mirrorClasses []string) bool {
	c, ok := idx[haDeviceID]
	if !ok || len(c.private) == 0 {
		return true
	}
	allowed := setOf(mirrorClasses...)
	for cls := range c.private {
		if !allowed[cls] {
			return false
		}
	}
	return true
}

func normMAC(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(s, "mac:") {
		s = strings.TrimPrefix(s, "mac:")
	}
	var b strings.Builder
	b.Grow(12)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ':' || c == '-' {
			continue
		}
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			b.WriteByte(c)
			continue
		}
		return ""
	}
	if b.Len() != 12 {
		return ""
	}
	return "mac:" + b.String()
}

func addIdentityKey(m map[string]bool, raw string) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return
	}
	m[v] = true
	if mac := normMAC(v); mac != "" {
		m[mac] = true
	}
}

func deviceIdentityKeys(d Device) map[string]bool {
	m := map[string]bool{}
	addIdentityKey(m, d.ID)
	addIdentityKey(m, "kombify:"+d.ID)
	// A bare registry id (including a value repeated in identifiers or
	// connections) belongs to one HA. Only an independent MAC address or
	// a kombify id is evidence here. A scoped external id is matched below.
	if mac := normMAC(d.Identity.Ref); mac != "" {
		addIdentityKey(m, mac)
	}
	return m
}

func haDeviceIdentityKeys(d HADevice) map[string]bool {
	m := map[string]bool{}
	for _, pair := range d.Identifiers {
		if len(pair) < 2 {
			continue
		}
		a, b := strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
		addIdentityKey(m, b)
		if a != "" && b != "" {
			addIdentityKey(m, a+":"+b)
		}
	}
	for _, pair := range d.Connections {
		if len(pair) < 2 {
			continue
		}
		a, b := strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
		addIdentityKey(m, b)
		if a != "" && b != "" {
			addIdentityKey(m, a+":"+b)
		}
	}
	return m
}
