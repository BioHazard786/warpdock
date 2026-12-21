package stack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
)

// Nothing of a drill may touch what the real stack uses or be reachable like it.
func TestDrillProjectIsIsolated(t *testing.T) {
	real, drill := "/opt/stacks/shop", "/opt/stacks/wddrill_shop"
	p := &types.Project{
		Name: "wddrill_shop",
		Services: types.Services{
			"web": {Name: "web", Image: "nginx", ContainerName: "shop-web",
				Ports:         []types.ServicePortConfig{{Target: 80, Published: "80"}},
				Networks:      map[string]*types.ServiceNetworkConfig{"proxy": nil, "back": nil},
				ExternalLinks: []string{"other:db"},
				VolumesFrom:   []string{"container:someone-else", "db"},
				Labels:        types.Labels{"traefik.enable": "true", "caddy": "shop.example.com", "caddy_0": "x", "team": "a"},
				Volumes: []types.ServiceVolumeConfig{
					{Type: "bind", Source: filepath.Join(drill, "html"), Target: "/html"},
					{Type: "bind", Source: real + "/uploads", Target: "/uploads"},
					{Type: "bind", Source: "/srv/media", Target: "/media"},
					{Type: "bind", Source: "/etc/localtime", Target: "/etc/localtime", ReadOnly: true},
					{Type: "volume", Source: "shared", Target: "/shared"},
				}},
			"db":   {Name: "db", Image: "postgres", NetworkMode: "host"},
			"side": {Name: "side", Image: "busybox", NetworkMode: "service:web"},
		},
		Networks: types.Networks{"proxy": {External: true, Name: "traefik"}, "back": {Name: "shop_back"}},
		Volumes:  types.Volumes{"shared": {Name: "company-files", External: true}, "data": {Name: "shop_data"}},
	}
	moved := drillProject(p, real, drill)

	web := p.Services["web"]
	if len(web.Ports) != 0 || web.ContainerName != "" || len(web.ExternalLinks) != 0 || !slices.Equal(web.VolumesFrom, []string{"db"}) {
		t.Errorf("web: %+v", web)
	}
	if len(web.Labels) != 1 || web.Labels["team"] != "a" {
		t.Errorf("proxy labels survived: %v", web.Labels)
	}
	if len(web.Networks) != 1 || p.Services["db"].NetworkMode != "" || len(p.Services["db"].Networks) != 1 {
		t.Errorf("networks: %v, db %+v", web.Networks, p.Services["db"])
	}
	if p.Services["side"].NetworkMode != "service:web" || len(p.Services["side"].Networks) != 0 {
		t.Errorf("side: %+v", p.Services["side"])
	}
	if len(p.Networks) != 1 || !p.Networks["default"].Internal || bool(p.Networks["default"].External) || !strings.HasPrefix(p.Networks["default"].Name, "wddrill_shop_") {
		t.Errorf("the drill's network: %+v", p.Networks)
	}
	for key, v := range p.Volumes {
		if bool(v.External) || v.Name != "wddrill_shop_"+key {
			t.Errorf("volume %s: %+v", key, v)
		}
	}
	targets := map[string]string{}
	for _, v := range web.Volumes {
		targets[v.Target] = v.Source
		if v.Type == "bind" && !below(drill, v.Source) {
			t.Errorf("%s is mounted from %s, outside the drill", v.Target, v.Source)
		}
	}
	if targets["/uploads"] != drill+"/uploads" || targets["/html"] != drill+"/html" {
		t.Errorf("%v", targets)
	}
	if _, ok := targets["/etc/localtime"]; ok {
		t.Error("a read-only host file was kept")
	}
	if moved["/srv/media"] != targets["/media"] || moved[real+"/uploads"] != drill+"/uploads" || moved["shop_data"] != "wddrill_shop_data" || moved["company-files"] != "wddrill_shop_shared" {
		t.Errorf("moved: %v", moved)
	}
}
