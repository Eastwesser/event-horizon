package eventuser

import "strings"

// IDFromMap reads a user id from common JSON event field names.
func IDFromMap(raw map[string]any) string {
	if raw == nil {
		return ""
	}
	for _, key := range []string{"user_id", "user_uuid", "userId"} {
		v, ok := raw[key]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if !ok {
			continue
		}
		if id := strings.TrimSpace(s); id != "" {
			return id
		}
	}
	return ""
}