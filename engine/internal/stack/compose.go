package stack

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/flags"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/docker/compose/v5/pkg/compose"
	"github.com/docker/compose/v5/pkg/dryrun"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"

	"github.com/BioHazard786/warpdock/engine/internal/policy"
)

// newCompose returns a Compose service that talks to Docker only through c, telling events (if
// any) what it does.
func newCompose(c client.APIClient, events *progress) (api.Compose, *command.DockerCli, error) {
	cli, err := command.NewDockerCli(command.WithCombinedStreams(io.Discard))
	if err != nil {
		return nil, nil, err
	}
	if err := cli.Initialize(flags.NewClientOptions(), command.WithAPIClient(c)); err != nil {
		return nil, nil, err
	}
	opts := []compose.Option{compose.WithPrompt(compose.AlwaysOkPrompt())}
	if events != nil {
		opts = append(opts, compose.WithEventProcessor(events))
	}
	svc, err := compose.NewComposeService(cli, opts...)
	return svc, cli, err
}

// newDryCompose returns a Compose service for planning through c, a planClient.
//
// Compose skips what only makes sense once something exists (inspecting an image it did not pull,
// waiting for a dependency to finish) when its service knows it is a dry run. compose.WithDryRun
// would put its own dry-run client in front of ours, so our policy checks would never see a
// create; the flag is set directly instead. A Compose upgrade that renames it fails every plan
// loudly, and TestDryComposeFlag says so first.
func newDryCompose(c client.APIClient) (api.Compose, error) {
	svc, _, err := newCompose(c, nil)
	if err != nil {
		return nil, err
	}
	v := reflect.ValueOf(svc)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		return nil, errNoDryRunFlag
	}
	f := v.Elem().FieldByName("dryRun")
	if !f.IsValid() || f.Kind() != reflect.Bool {
		return nil, errNoDryRunFlag
	}
	*(*bool)(unsafe.Pointer(f.UnsafeAddr())) = true
	return svc, nil
}

var errNoDryRunFlag = errors.New("this Compose version cannot be told it is planning")

// Violation is a policy violation of one service ("" for a volume or network).
type Violation struct {
	Service string `json:"service,omitempty"`
	policy.Violation
}

// planClient is Compose's dry-run client, plus the guard's own policy checks on everything
// Compose would create, so a plan shows what a deploy would be refused for.
type planClient struct {
	client.APIClient // *dryrun.DryRunClient
	check            policy.Check
	owners           *planOwners

	mu         sync.Mutex
	services   []string // services that would get a new container
	violations []Violation
}

func newPlanClient(c client.APIClient, cli command.Cli, check policy.Check) (*planClient, error) {
	dry, err := dryrun.NewDryRunClient(c, cli)
	if err != nil {
		return nil, err
	}
	o := &planOwners{Owners: check.Owners}
	check.Owners = o
	return &planClient{APIClient: dry, check: check, owners: o}, nil
}

func (p *planClient) record(service string, vs []policy.Violation) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if service != "" && !slices.Contains(p.services, service) {
		p.services = append(p.services, service)
	}
	for _, v := range vs {
		p.violations = append(p.violations, Violation{Service: service, Violation: v})
	}
}

func (p *planClient) ContainerCreate(ctx context.Context, o client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	vs, err := p.check.Container(ctx, o.Config, o.HostConfig, o.NetworkingConfig)
	if err != nil {
		return client.ContainerCreateResult{}, err
	}
	service := ""
	if o.Config != nil {
		service = o.Config.Labels[api.ServiceLabel]
	}
	p.record(service, vs)
	if o.HostConfig != nil { // later containers of the plan must see this one's binds
		for _, b := range o.HostConfig.Binds {
			parts := strings.Split(b, ":")
			if filepath.IsAbs(parts[0]) {
				p.owners.add(policy.Bind{Container: o.Name, Source: parts[0], RW: len(parts) < 3 || !slices.Contains(strings.Split(parts[2], ","), "ro")})
			}
		}
		for _, m := range o.HostConfig.Mounts {
			if m.Type == mount.TypeBind {
				p.owners.add(policy.Bind{Container: o.Name, Source: m.Source, RW: !m.ReadOnly})
			}
		}
	}
	return p.APIClient.ContainerCreate(ctx, o)
}

func (p *planClient) VolumeCreate(ctx context.Context, o client.VolumeCreateOptions) (client.VolumeCreateResult, error) {
	vs, err := p.check.VolumeCreate(ctx, volume.CreateRequest{Name: o.Name, Driver: o.Driver, DriverOpts: o.DriverOpts, Labels: o.Labels})
	if err != nil {
		return client.VolumeCreateResult{}, err
	}
	p.record("", vs)
	return p.APIClient.VolumeCreate(ctx, o)
}

func (p *planClient) NetworkCreate(ctx context.Context, name string, o client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	p.record("", p.check.NetworkCreate(network.CreateRequest{Name: name, Driver: o.Driver, Labels: o.Labels}))
	return p.APIClient.NetworkCreate(ctx, name, o)
}

// planOwners adds the binds of containers the plan has created so far.
type planOwners struct {
	policy.Owners
	mu    sync.Mutex
	extra []policy.Bind
}

func (o *planOwners) add(b policy.Bind) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.extra = append(o.extra, b)
}

func (o *planOwners) Binds(ctx context.Context) ([]policy.Bind, error) {
	b, err := o.Owners.Binds(ctx)
	o.mu.Lock()
	defer o.mu.Unlock()
	return append(b, o.extra...), err
}
