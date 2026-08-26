package transport

import (
	"net/http"
	"net/url"
	"strings"
)

type Origins struct {
	allowed []string
	hosts   []string
}

func NewOrigins(list string) Origins {
	policy := Origins{}
	for _, entry := range strings.Split(list, ",") {
		origin := strings.TrimRight(strings.TrimSpace(entry), "/")
		if origin == "" || origin == "*" {
			continue
		}
		policy.allowed = append(policy.allowed, origin)
		policy.hosts = append(policy.hosts, hostOf(origin))
	}
	return policy
}

func hostOf(origin string) string {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return origin
	}
	return parsed.Host
}

func (o Origins) Any() bool {
	return len(o.allowed) == 0
}

func (o Origins) Patterns() []string {
	return o.hosts
}

func (o Origins) allows(origin string) bool {
	for _, candidate := range o.allowed {
		if strings.EqualFold(candidate, origin) {
			return true
		}
	}
	return false
}

func (o Origins) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if allowed := o.headerFor(origin); allowed != "" {
			w.Header().Set("Access-Control-Allow-Origin", allowed)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Access-Control-Max-Age", "86400")
			if allowed != "*" {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !readOnly(r.Method) && !o.trusted(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func readOnly(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func (o Origins) trusted(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || o.Any() || o.allows(origin) {
		return true
	}
	return hostOf(origin) == r.Host
}

func (o Origins) headerFor(origin string) string {
	switch {
	case o.Any():
		return "*"
	case origin != "" && o.allows(origin):
		return origin
	default:
		return ""
	}
}
