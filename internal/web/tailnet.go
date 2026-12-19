package web

import (
	"errors"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TailnetConfig lets the operator in by their tailnet login, with no
// token to type, when the writer sits behind Tailscale Serve. Serve adds
// the visitor's login to every request it hands on
// (Tailscale-User-Login) and drops any copy the visitor sent. But anyone
// who reaches the writer by another path can send the header too, so it
// counts only on a connection Serve made: one that arrived on the
// front network (Network, a network only the writer and the host are
// on) from that network's gateway (Proxy, the host). The stack's shared
// network doesn't do: a container there could pretend to be its
// gateway.
//
// The login opens the pages and their actions, as the session cookie
// does. It doesn't open the API (/api/v1/ takes its own token), and
// cross-site writes stay refused.
type TailnetConfig struct {
	Login   string // the operator's tailnet login; empty turns this off
	Proxy   string // the address Serve's connections arrive from
	Network string // the network they arrive on (CIDR)
}

type tailnetID struct {
	login string
	proxy netip.Addr
	front netip.Prefix
}

// newTailnetID checks the config; nil means off.
func newTailnetID(c TailnetConfig) (*tailnetID, error) {
	if c.Login == "" {
		if c.Proxy != "" || c.Network != "" {
			return nil, errors.New("web: the tailnet proxy and network are set but the tailnet login is empty")
		}
		return nil, nil
	}
	if strings.ContainsAny(c.Login, " \t\r\n") {
		return nil, errors.New("web: the tailnet login must not contain spaces")
	}
	if c.Proxy == "" || c.Network == "" {
		return nil, errors.New("web: the tailnet login needs the proxy address and the front network")
	}
	proxy, err := netip.ParseAddr(c.Proxy)
	if err != nil {
		return nil, errors.New("web: the tailnet proxy must be an IP address")
	}
	front, err := netip.ParsePrefix(c.Network)
	if err != nil {
		return nil, errors.New("web: the tailnet network must be a CIDR, e.g. 172.30.245.0/29")
	}
	front = front.Masked()
	proxy = proxy.Unmap()
	if !front.Contains(proxy) {
		return nil, errors.New("web: the tailnet proxy must be inside the tailnet network")
	}
	return &tailnetID{login: c.Login, proxy: proxy, front: front}, nil
}

// check says whether the request carries the operator's login on a
// connection Serve made, and if not, why (for the sign-in log; it never
// names the login).
func (t *tailnetID) check(r *http.Request) (bool, string) {
	if !t.viaServe(r) {
		return false, "not-via-serve"
	}
	v := r.Header.Get("Tailscale-User-Login")
	if v == "" {
		return false, "no-login"
	}
	// Serve encodes a non-ASCII value as an RFC 2047 word.
	if d, err := new(mime.WordDecoder).DecodeHeader(v); err == nil {
		v = d
	}
	if !strings.EqualFold(v, t.login) {
		return false, "other-login"
	}
	return true, "ok"
}

func (t *tailnetID) viaServe(r *http.Request) bool {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || remote.Addr().Unmap() != t.proxy {
		return false
	}
	la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	local, err := netip.ParseAddrPort(la.String())
	return err == nil && t.front.Contains(local.Addr().Unmap())
}
