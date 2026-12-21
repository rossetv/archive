package app

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/rossetv/archive/internal/settings"
)

// clientIP gives the caller's address the way the web app reads it: the remote
// address, or, when the peer is a trusted proxy, the nearest address in the
// proxy header that is not itself a trusted proxy.
func (a *App) clientIP(r *http.Request) string {
	remote := r.RemoteAddr
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	tp, err := a.Settings.TrustedProxies(r.Context())
	if err != nil || len(tp.CIDRs) == 0 || tp.Header == "" {
		return remote
	}
	return fromProxy(r, remote, tp)
}

func fromProxy(r *http.Request, remote string, tp settings.TrustedProxies) string {
	var nets []netip.Prefix
	for _, c := range tp.CIDRs {
		if p, err := netip.ParsePrefix(c); err == nil {
			nets = append(nets, p)
		}
	}
	trusted := func(s string) bool {
		a, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil {
			return false
		}
		for _, p := range nets {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	if !trusted(remote) {
		return remote
	}
	var parts []string
	for _, v := range r.Header.Values(tp.Header) {
		parts = append(parts, strings.Split(v, ",")...)
	}
	for i := len(parts) - 1; i >= 0; i-- {
		p := strings.TrimSpace(parts[i])
		if _, err := netip.ParseAddr(p); err != nil {
			return remote
		}
		if !trusted(p) {
			return p
		}
	}
	return remote
}
