package cachex

import "strings"

// Namespace isolates keys between different cache use-cases. (e.g. "channel_affinity:v1").
type Namespace string

func (n Namespace) prefix() string {
	ns := strings.TrimSpace(string(n))
	ns = strings.TrimRight(ns, ":")
	if ns == "" {
		return ""
	}
	return ns + ":"
}

func (n Namespace) FullKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	p := n.prefix()
	if p == "" {
		return strings.TrimLeft(key, ":")
	}
	if strings.HasPrefix(key, p) {
		return key
	}
	return p + strings.TrimLeft(key, ":")
}

func escapeRedisGlob(s string) string {
	if !strings.ContainsAny(s, `\*?[]`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '*', '?', '[', ']':
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (n Namespace) matchPattern() string {
	p := n.prefix()
	if p == "" {
		return "*"
	}
	return escapeRedisGlob(p) + "*"
}
