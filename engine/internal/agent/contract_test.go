package agent

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/BioHazard786/warpdock/engine/internal/backup"
	"github.com/BioHazard786/warpdock/engine/internal/host"
	"github.com/BioHazard786/warpdock/engine/internal/proto"
	"github.com/BioHazard786/warpdock/engine/internal/stack"
)

var update = flag.Bool("update-contract", false, "rewrite protocol/fixtures/v1/results.txt from the current result types")

const resultsFile = "../../../protocol/fixtures/v1/results.txt"

// results names the Go type each method answers with (protocol/PROTOCOL.md §3). A ".redacted"
// method answers with its plain method's shape. Methods that answer {} are left out.
func results() map[string]any {
	type files struct {
		Files map[string]string `json:"files"`
	}
	return map[string]any{
		"inventory": stack.Inventory{},
		"host": struct {
			host.Info
			*host.Stats
			Docker   string `json:"docker"`
			Version  string `json:"version"`
			ReadOnly bool   `json:"readOnly"`
		}{},
		"files":           files{},
		"files.redacted":  files{},
		"plan":            stack.Plan{},
		"plan.redacted":   stack.Plan{},
		"deploy":          stack.Result{},
		"deploy.redacted": stack.Result{},
		"deploy.status":   deployStatus{},
		"history": struct {
			Deploys []stack.Entry `json:"deploys"`
		}{},
		"history.redacted": struct {
			Deploys []stack.Entry `json:"deploys"`
		}{},
		"proposals": struct {
			Proposals []stack.Proposal `json:"proposals"`
		}{},
		"proposals.redacted": struct {
			Proposals []stack.Proposal `json:"proposals"`
		}{},
		"proposal":          stack.ProposalDetail{},
		"proposal.redacted": stack.ProposalDetail{},
		"proposals.create":  stack.Proposal{},
		"git":               stack.GitState{},
		"git.link":          stack.GitState{},
		"git.check":         stack.GitState{},
		"updates":           stack.Updates{},
		"updates.check":     stack.Updates{},
		"updates.pull":      stack.Updates{},
		"updates.policy":    stack.Updates{},
		"logs.tail": struct {
			Lines []string `json:"lines"`
		}{},
		"backups":          stack.BackupStatus{},
		"backups.redacted": stack.BackupStatus{},
		"backups.run":      stack.BackupStatus{},
		"backups.fetch":    stack.BackupStatus{},
		"drill":            stack.BackupStatus{},
		"backups.copies": struct {
			Copies []backup.Copy `json:"copies"`
		}{},
	}
}

// shape lists every JSON field a result can carry as "method path kind", with "?" after the kind
// for a field that may be absent.
func shape(method string, v any) []string {
	var out []string
	var walk func(path string, t reflect.Type, opt bool, seen []reflect.Type)
	walk = func(path string, t reflect.Type, opt bool, seen []reflect.Type) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		leaf := func(kind string) {
			if opt {
				kind += "?"
			}
			out = append(out, method+" "+path+" "+kind)
		}
		if slices.Contains(seen, t) {
			leaf("recursive")
			return
		}
		switch {
		case t == reflect.TypeOf(time.Time{}):
			leaf("time")
		case t.Kind() == reflect.Struct:
			seen = append(seen, t)
			for i := range t.NumField() {
				f := t.Field(i)
				tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if !f.IsExported() || tag == "-" {
					continue
				}
				fopt := strings.Contains(f.Tag.Get("json"), "omitempty") || f.Type.Kind() == reflect.Pointer && f.Anonymous
				if f.Anonymous && tag == "" { // an embedded struct's fields are the parent's
					walk(path, f.Type, opt || fopt, seen)
					continue
				}
				if tag == "" {
					tag = f.Name
				}
				walk(path+"."+tag, f.Type, opt || fopt, seen)
			}
		case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8:
			leaf("bytes")
		case t.Kind() == reflect.Slice || t.Kind() == reflect.Array:
			walk(path+"[]", t.Elem(), opt, seen)
		case t.Kind() == reflect.Map:
			walk(path+"{}", t.Elem(), opt, seen)
		case t.Kind() == reflect.Interface:
			leaf("any")
		default:
			leaf(t.Kind().String())
		}
	}
	walk("", reflect.TypeOf(v), false, nil)
	return out
}

func currentShape() []string {
	var all []string
	for m, v := range results() {
		all = append(all, shape(m, v)...)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// TestResultContract is what makes protocol v1 frozen: a result field that disappears or changes
// type fails it, and a new one has to be added on purpose, with -update, where a reviewer sees it.
func TestResultContract(t *testing.T) {
	cur := currentShape()
	if *update {
		if err := os.WriteFile(resultsFile, []byte(strings.Join(cur, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(resultsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, l := range want {
		if !slices.Contains(cur, l) {
			t.Errorf("protocol v1 promised %q and the result no longer has it: removed or retyped fields need protocol v2", l)
		}
	}
	for _, l := range cur {
		if !slices.Contains(want, l) {
			t.Errorf("new result field %q: add it with `go test ./internal/agent -run TestResultContract -update-contract` and document it in PROTOCOL.md", l)
		}
	}
}

// Every method handle answers is in proto.Since, and the other way round, so PROTOCOL.md's table
// (which TestSinceMatchesProtocolDoc ties to proto.Since) covers the whole agent.
func TestHandledMethodsAreInSince(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "agent.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	handled := map[string]bool{}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "handle" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if cc, ok := n.(*ast.CaseClause); ok {
				for _, e := range cc.List {
					if lit, ok := e.(*ast.BasicLit); ok {
						s, _ := strconv.Unquote(lit.Value)
						handled[s] = true
					}
				}
			}
			return true
		})
	}
	if len(handled) == 0 {
		t.Fatal("found no method in handle")
	}
	for m := range handled {
		if _, ok := proto.Since[m]; !ok {
			t.Errorf("handle answers %q, which proto.Since does not list", m)
		}
	}
	for m := range proto.Since {
		if !handled[m] {
			t.Errorf("proto.Since lists %q, which handle does not answer", m)
		}
	}
	for m := range results() {
		if _, ok := proto.Since[m]; !ok {
			t.Errorf("results() has %q, which is no method", m)
		}
	}
}
