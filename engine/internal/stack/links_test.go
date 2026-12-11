package stack

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestLinks(t *testing.T) {
	for name, c := range map[string]struct {
		labels map[string]string
		want   []string
	}{
		"traefik with tls": {
			map[string]string{"traefik.http.routers.web.rule": "Host(`a.example.com`) && PathPrefix(`/x`)", "traefik.http.routers.web.tls.certresolver": "le"},
			[]string{"https://a.example.com"},
		},
		"traefik websecure, two hosts": {
			map[string]string{"traefik.http.routers.w.rule": "Host(`a.example.com`, `b.example.com`) || Host(`a.example.com`)", "traefik.http.routers.w.entrypoints": "websecure"},
			[]string{"https://a.example.com", "https://b.example.com"},
		},
		"traefik plain":    {map[string]string{"traefik.http.routers.w.rule": "Host(`a.example.com`)"}, []string{"http://a.example.com"}},
		"traefik disabled": {map[string]string{"traefik.enable": "false", "traefik.http.routers.w.rule": "Host(`a.example.com`)"}, nil},
		"caddy": {
			map[string]string{"caddy": "a.example.com, http://b.example.com:8080", "caddy_1": "https://c.example.com", "caddy.reverse_proxy": "x.example.com"},
			[]string{"https://a.example.com", "http://b.example.com:8080", "https://c.example.com"},
		},
		"nothing a label can sneak in": {
			map[string]string{
				"traefik.http.routers.w.rule": "Host(`a.example.com/<script>`) || Host(`javascript:alert(1)`) || HostRegexp(`.+`)",
				"caddy":                       "javascript://x.example.com *.example.com :80 {$SITE} user@evil.example.com localhost",
			},
			nil,
		},
	} {
		if got := links(c.labels); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestPublished(t *testing.T) {
	got := published([]container.PortSummary{
		{IP: netip.MustParseAddr("0.0.0.0"), PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
		{IP: netip.MustParseAddr("::"), PrivatePort: 80, PublicPort: 8080, Type: "tcp"},
		{IP: netip.MustParseAddr("127.0.0.1"), PrivatePort: 5432, PublicPort: 5432, Type: "tcp"},
		{PrivatePort: 9000, Type: "tcp"},
	})
	if !slices.Equal(got, []string{"5432→5432/tcp (this host only)", "8080→80/tcp"}) {
		t.Errorf("%q", got)
	}
}
