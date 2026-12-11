package stack

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/moby/moby/api/types/container"
)

// Where a container can be reached, from what Docker knows: the ports it publishes, and the
// sites a Traefik or caddy-docker-proxy label routes to it. Labels come from images and compose
// files, so only plain host names ever become links.

var (
	traefikRule = regexp.MustCompile(`^traefik\.http\.routers\.([^.]+)\.rule$`)
	traefikHost = regexp.MustCompile(`Host\(([^)]*)\)`)
	quoted      = regexp.MustCompile("[`\"]([^`\"]*)[`\"]")
	caddyKey    = regexp.MustCompile(`^caddy(_\d+)?$`)
	siteName    = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]*(?::\d{1,5})?$`)
)

const maxLinks = 8

// links lists the http(s) addresses the labels route to a container.
func links(labels map[string]string) []string {
	var out []string
	add := func(scheme, host string) {
		if u := scheme + "://" + host; siteName.MatchString(host) && !slices.Contains(out, u) && len(out) < maxLinks {
			out = append(out, u)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		value := labels[key]
		if m := traefikRule.FindStringSubmatch(key); m != nil && labels["traefik.enable"] != "false" {
			router := "traefik.http.routers." + m[1] + "."
			scheme := "http"
			entry := strings.ToLower(labels[router+"entrypoints"])
			if strings.Contains(entry, "websecure") || strings.Contains(entry, "https") {
				scheme = "https"
			}
			for k := range labels {
				if k == router+"tls" && labels[k] != "false" || strings.HasPrefix(k, router+"tls.") {
					scheme = "https"
				}
			}
			for _, h := range traefikHost.FindAllStringSubmatch(value, -1) {
				for _, name := range quoted.FindAllStringSubmatch(h[1], -1) {
					add(scheme, name[1])
				}
			}
		}
		if caddyKey.MatchString(key) {
			for _, site := range strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == ',' }) {
				if host, plain := strings.CutPrefix(site, "http://"); plain {
					add("http", host)
				} else {
					add("https", strings.TrimPrefix(site, "https://"))
				}
			}
		}
	}
	return out
}

// published lists what a container publishes on the host, as "8080→80/tcp", each once.
func published(ps []container.PortSummary) []string {
	var out []string
	for _, p := range ps {
		if p.PublicPort == 0 {
			continue
		}
		s := fmt.Sprintf("%d→%d/%s", p.PublicPort, p.PrivatePort, p.Type)
		if p.IP.IsLoopback() {
			s += " (this host only)"
		}
		if !slices.Contains(out, s) { // IPv4 and IPv6 are listed separately
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}
