// Package cli is the warpdock command: a client of the panel's REST API (protocol/PROTOCOL.md §8).
package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/BioHazard786/warpdock/engine/internal/proto"
)

// The agent's stack.Hidden, not imported: that package brings all of Compose with it.
const hidden = "__warpdock_hidden__"

const usage = `warpdock works with a Warpdock panel through an API key.

  export WARPDOCK_URL=https://dock.example.com
  export WARPDOCK_API_KEY=wdk_...   # Settings > API keys in the panel

  warpdock stacks                            list hosts and their stacks
  warpdock pull    HOST/STACK [DIR]          download the stack's files into a new folder
  warpdock plan    HOST/STACK [DIR]          what a deploy of DIR (or of the files on the host) would do
  warpdock propose HOST/STACK DIR            send DIR for someone to review and deploy in the panel
  warpdock deploy  HOST/STACK [DIR]          plan, then deploy exactly that plan
  warpdock history HOST/STACK                past deploys
  warpdock backups HOST/STACK                when the stack was last backed up
  warpdock logs    HOST/STACK CONTAINER [N]  the last N lines of a container's log (default 100)
  warpdock mcp                               MCP server on stdio, for AI assistants (it cannot deploy)

Files are sent as text and nothing is deleted on the host. Env files stay out of proposals.
`

var errUsage = errors.New("usage")

// Run is the whole command; it returns the exit code.
func Run(ctx context.Context, args []string, getenv func(string) string, out, errw io.Writer) int {
	err := run(ctx, args, getenv, out, errw)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprint(errw, usage)
		return 2
	}
	fmt.Fprintln(errw, "warpdock:", err)
	return 1
}

func run(ctx context.Context, args []string, getenv func(string) string, out, errw io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	command, args := args[0], args[1:]
	arity := map[string][2]int{
		"stacks": {0, 0}, "mcp": {0, 0}, "history": {1, 1}, "backups": {1, 1}, "propose": {2, 2},
		"pull": {1, 2}, "plan": {1, 2}, "deploy": {1, 2}, "logs": {2, 3},
	}
	if n, ok := arity[command]; !ok || len(args) < n[0] || len(args) > n[1] {
		return errUsage
	}
	c, err := newClient(getenv)
	if err != nil {
		return err
	}
	if command != "mcp" { // the MCP server's stderr is its host's log, not a person's
		c.warn = errw
	}
	switch command {
	case "mcp":
		return serveMCP(ctx, c)
	case "stacks":
		return c.printStacks(ctx, out)
	}

	// Read before the panel is asked anything: a folder that cannot be sent fails here.
	var files map[string]string
	if len(args) == 2 && slices.Contains([]string{"plan", "propose", "deploy"}, command) {
		if files, err = readDir(args[1], command == "propose", errw); err != nil {
			return err
		}
	}
	at, err := c.stackPath(ctx, args[0])
	if err != nil {
		return err
	}
	switch command {
	case "pull":
		_, dir, _ := cutLast(args[0])
		if len(args) == 2 {
			dir = args[1]
		}
		return c.pull(ctx, at, dir, out)
	case "plan":
		_, err := c.plan(ctx, at, files, out)
		return err
	case "propose":
		var p struct{ ID string }
		if err := c.call(ctx, "POST", at+"/proposals", body{Files: files}, &p); err != nil {
			return err
		}
		fmt.Fprintf(out, "Proposal %s is waiting for someone to review it in the panel.\n", p.ID)
		return nil
	case "deploy":
		return c.deploy(ctx, at, files, out)
	case "history":
		return c.history(ctx, at, out)
	case "backups":
		return c.backups(ctx, at, out)
	default: // logs
		tail := 100
		if len(args) == 3 {
			if tail, err = strconv.Atoi(args[2]); err != nil {
				return errUsage
			}
		}
		var res struct{ Lines []string }
		if err := c.call(ctx, "GET", at+"/logs?"+logQuery(args[1], tail), nil, &res); err != nil {
			return err
		}
		for _, line := range res.Lines {
			fmt.Fprintln(out, line)
		}
		return nil
	}
}

type client struct {
	base, key string
	http      *http.Client
	warn      io.Writer // where the version notice goes; nil: nowhere
	noted     bool
}

// noteVersion says once, on stderr, when this CLI is newer than the panel or more than a minor
// release older. It only informs: the API is the same protocol v1 either way.
func (c *client) noteVersion(panel string) {
	if c.noted || c.warn == nil || panel == "" {
		return
	}
	c.noted = true
	switch proto.Compat(proto.Version, panel) {
	case proto.CompatBehind:
		fmt.Fprintf(c.warn, "warpdock %s is older than the panel (%s): update the CLI.\n", proto.Version, panel)
	case proto.CompatAhead:
		fmt.Fprintf(c.warn, "warpdock %s is newer than the panel (%s): update the panel first.\n", proto.Version, panel)
	}
}

func newClient(getenv func(string) string) (*client, error) {
	address, key := getenv("WARPDOCK_URL"), getenv("WARPDOCK_API_KEY")
	if address == "" || key == "" {
		return nil, errors.New("set WARPDOCK_URL to the panel's address and WARPDOCK_API_KEY to a key from its Settings page")
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return nil, errors.New("WARPDOCK_URL must be an address like https://dock.example.com")
	}
	local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("WARPDOCK_URL must start with https://, or the API key would cross the network unencrypted")
	}
	return &client{
		base: strings.TrimRight(u.String(), "/") + "/api/v1/",
		key:  key,
		http: &http.Client{
			// The hub gives a deploy 30 minutes.
			Timeout:       35 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type body struct {
	Files    map[string]string `json:"files,omitempty"`
	PlanHash string            `json:"planHash,omitempty"`
}

// call sends in as JSON (nil: no body) and decodes the answer into out.
func (c *client) call(ctx context.Context, method, at string, in, out any) error {
	var r io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+at, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	c.noteVersion(res.Header.Get("X-Warpdock-Version"))
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	switch {
	case res.StatusCode == http.StatusOK:
		if err := json.Unmarshal(b, out); err != nil {
			return errors.New("the answer is not the panel's API: check WARPDOCK_URL")
		}
		return nil
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return fmt.Errorf("the panel answered with a redirect to %s; set WARPDOCK_URL to its final address", res.Header.Get("Location"))
	}
	var e struct{ Error string }
	if json.Unmarshal(b, &e) != nil || e.Error == "" {
		e.Error = res.Status
	}
	return apiError{res.StatusCode, e.Error}
}

type apiError struct {
	status  int
	message string
}

func (e apiError) Error() string { return e.message }

type host struct {
	ID, Name string
	Error    *string
	Stacks   []struct {
		Name       string
		Containers []struct{ State string }
	}
}

func (c *client) hosts(ctx context.Context) ([]host, error) {
	var res struct{ Hosts []host }
	err := c.call(ctx, "GET", "stacks", nil, &res)
	return res.Hosts, err
}

func cutLast(ref string) (host, stack string, ok bool) {
	i := strings.LastIndexByte(ref, '/')
	if i < 1 || i == len(ref)-1 {
		return "", "", false
	}
	return ref[:i], ref[i+1:], true
}

// stackPath is the API path of "host/stack", the host given by its name or its ID.
func (c *client) stackPath(ctx context.Context, ref string) (string, error) {
	want, stack, ok := cutLast(ref)
	if !ok {
		return "", fmt.Errorf("%q: name the stack as HOST/STACK, like prod/web", ref)
	}
	hosts, err := c.hosts(ctx)
	if err != nil {
		return "", err
	}
	var ids []string
	for _, h := range hosts {
		if h.ID == want {
			ids = []string{h.ID}
			break
		}
		if h.Name == want {
			ids = append(ids, h.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", fmt.Errorf("this key sees no host called %s; `warpdock stacks` lists them", want)
	case 1:
		return "stacks/" + url.PathEscape(ids[0]) + "/" + url.PathEscape(stack), nil
	}
	return "", fmt.Errorf("several hosts are called %s; use one of the IDs %s", want, strings.Join(ids, ", "))
}

func logQuery(container string, tail int) string {
	return url.Values{"container": {container}, "tail": {strconv.Itoa(tail)}}.Encode()
}

func (c *client) printStacks(ctx context.Context, out io.Writer) error {
	hosts, err := c.hosts(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, h := range hosts {
		if h.Error != nil {
			fmt.Fprintf(w, "%s\t%s\n", h.Name, *h.Error)
		}
		for _, s := range h.Stacks {
			running := 0
			for _, ct := range s.Containers {
				if ct.State == "running" {
					running++
				}
			}
			fmt.Fprintf(w, "%s/%s\t%d/%d running\n", h.Name, s.Name, running, len(s.Containers))
		}
	}
	return w.Flush()
}

func (c *client) pull(ctx context.Context, at, dir string, out io.Writer) error {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty; pull into a new folder, so nothing of yours is overwritten", dir)
	}
	var res struct{ Files map[string]string }
	if err := c.call(ctx, "GET", at+"/files", nil, &res); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// The names come from the network: os.Root keeps them inside dir.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, content := range res.Files {
		if strings.Contains(content, hidden) {
			fmt.Fprintf(out, "left out %s: it holds hidden values, and the host keeps its own\n", name)
			continue
		}
		if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
			return err
		}
		if err := root.WriteFile(name, []byte(content), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(out, name)
	}
	return nil
}

const maxFile, maxFiles = 1 << 20, 4 << 20 // the agent's limits

func isEnv(name string) bool {
	base := path.Base(name)
	return strings.HasSuffix(base, ".env") || strings.HasPrefix(base, ".env.")
}

// readDir is what a folder sends: its regular text files. Symlinks are not followed, so a
// repository cannot have a CI run upload a file from outside it.
func readDir(dir string, proposing bool, errw io.Writer) (map[string]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, total := map[string]string{}, 0
	err = fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		skip := func(why string) error {
			fmt.Fprintf(errw, "left out %s: %s\n", name, why)
			return nil
		}
		switch {
		case err != nil:
			return err
		case e.IsDir() && e.Name() == ".git":
			return fs.SkipDir
		case e.IsDir():
			return nil
		case !e.Type().IsRegular():
			return skip("not a regular file")
		case proposing && isEnv(name):
			return skip("env files are changed in the panel")
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxFile {
			return skip("larger than 1 MiB")
		}
		b, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return skip("not a text file")
		}
		if total += len(b); total > maxFiles {
			return fmt.Errorf("%s holds more than 4 MiB of files; point it at the stack's folder", dir)
		}
		files[name] = string(b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s has no files to send", dir)
	}
	return files, unmarked(files)
}

func unmarked(files map[string]string) error {
	for name, content := range files {
		if strings.Contains(content, hidden) {
			return fmt.Errorf("%s holds %s, which stands for a hidden value; leave the file out to keep it as it is", name, hidden)
		}
	}
	return nil
}

// plan prints what a deploy would do and returns its hash; a plan the host refuses is an error.
func (c *client) plan(ctx context.Context, at string, files map[string]string, out io.Writer) (string, error) {
	var p struct {
		Hash    string
		Changes []struct {
			Kind, Service string
			Details       []string
		}
		Violations []struct{ Rule, Service, Detail, Allow string }
	}
	if err := c.call(ctx, "POST", at+"/plan", body{Files: files}, &p); err != nil {
		return "", err
	}
	if len(p.Changes) == 0 {
		fmt.Fprintln(out, "No service changes.")
	}
	for _, ch := range p.Changes {
		fmt.Fprintf(out, "%s: %s\n", ch.Service, ch.Kind)
		for _, d := range ch.Details {
			fmt.Fprintf(out, "  %s\n", d)
		}
	}
	for _, v := range p.Violations {
		fmt.Fprintf(out, "refused (%s) %s: %s\n", v.Rule, v.Service, v.Detail)
		if v.Allow != "" {
			fmt.Fprintf(out, "  to allow it, in the host's policy.yaml: %s\n", v.Allow)
		}
	}
	if len(p.Violations) > 0 {
		return "", errors.New("the host's policy refuses this")
	}
	return p.Hash, nil
}

func (c *client) deploy(ctx context.Context, at string, files map[string]string, out io.Writer) error {
	hash, err := c.plan(ctx, at, files, out)
	if err != nil {
		return err
	}
	var res struct{ ID, Outcome, Reason string }
	if err := c.call(ctx, "POST", at+"/deploy", body{Files: files, PlanHash: hash}, &res); err != nil {
		var refused apiError
		if errors.As(err, &refused) && refused.status < 500 {
			return err
		}
		return fmt.Errorf("%w\nIf the deploy had started, it goes on without this command; see `warpdock history`", err)
	}
	if res.Outcome != "deployed" {
		if res.Reason != "" {
			return fmt.Errorf("deploy %s %s: %s", res.ID, res.Outcome, res.Reason)
		}
		return fmt.Errorf("deploy %s %s", res.ID, res.Outcome)
	}
	fmt.Fprintf(out, "Deploy %s deployed.\n", res.ID)
	return nil
}

func (c *client) history(ctx context.Context, at string, out io.Writer) error {
	var res struct {
		Deploys []struct{ ID, Started, Outcome, Trigger, By, Reason string }
	}
	if err := c.call(ctx, "GET", at+"/history", nil, &res); err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, d := range res.Deploys {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Started, d.Outcome, d.Trigger, d.By, d.Reason)
	}
	return w.Flush()
}

func (c *client) backups(ctx context.Context, at string, out io.Writer) error {
	var st struct {
		Configured                                bool
		Health, Destination, LastBackup, LastCopy string
		LockDays                                  int
		Error, CopyError                          string
		Drill                                     *struct {
			At string
			OK bool
		}
	}
	if err := c.call(ctx, "GET", at+"/backups", nil, &st); err != nil {
		return err
	}
	if !st.Configured {
		fmt.Fprintln(out, "Backups are off: they are set up in /etc/warpdock/backup.yaml on the host.")
		return nil
	}
	copies := "kept on the host only"
	if st.Destination != "" {
		copies = st.Destination + ", not locked"
		if st.LockDays > 0 {
			copies = fmt.Sprintf("%s, locked for %d days", st.Destination, st.LockDays)
		}
	}
	drill := "never"
	if st.Drill != nil {
		drill = "failed " + st.Drill.At
		if st.Drill.OK {
			drill = "passed " + st.Drill.At
		}
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "health\t%s\nlast backup\t%s\nlast copy\t%s\ncopies\t%s\ndrill\t%s\n",
		st.Health, cmp.Or(st.LastBackup, "never"), cmp.Or(st.LastCopy, "never"), copies, drill)
	for _, e := range []string{st.Error, st.CopyError} {
		if e != "" {
			fmt.Fprintf(w, "error\t%s\n", e)
		}
	}
	return w.Flush()
}
