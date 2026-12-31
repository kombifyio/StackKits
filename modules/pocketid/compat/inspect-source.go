//go:build ignore

// Reads the patched Pocket ID source and prints what raise-upstream.mjs compares with our records:
// every place that writes group membership and whether the fence covers it, and the settings the
// administration API answers. It type-checks the source and runs none of it.
//
//	cd backend && go run /path/to/inspect-source.go
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const module = "github.com/pocket-id/pocket-id/backend/"

// memberships matches the join table; deleting or saving one of its owners cascades into it.
var memberships = regexp.MustCompile(`\buser_groups_users\b`)

// joinTable matches a type gorm names the join table after by itself.
var joinTable = regexp.MustCompile(`\.UserGroups?Users?$`)
var owners = regexp.MustCompile(`\b(users|user_groups)\b`)
var changesRows = regexp.MustCompile(`(?i)\b(insert|update|delete|replace|truncate|merge)\b`)

type write struct {
	Function string `json:"function"`
	Call     string `json:"call"`
	Fence    string `json:"fence"`
}

type function struct {
	writes       []write
	firstWrite   token.Pos
	lock, change token.Pos
	calls        map[string]token.Pos
}

type goPackage struct {
	ImportPath, Dir, Export string
	GoFiles                 []string
	Error                   *struct{ Err string }
}

func main() {
	packages, exports := list()
	files := token.NewFileSet()
	imported := importer.ForCompiler(files, "gc", func(path string) (io.ReadCloser, error) {
		if exports[path] == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(exports[path])
	})
	functions := map[string]*function{}
	settings := map[string][]string{}
	type source struct {
		path   string
		parsed []*ast.File
		info   *types.Info
	}
	var sources []source
	// A type of one package is written from others, so the names of all tables are known before any function is read.
	tables := map[string]string{module + "internal/model.User": "users", module + "internal/model.UserGroup": "user_groups"}
	for _, p := range packages {
		var parsed []*ast.File
		for _, name := range p.GoFiles {
			file, err := parser.ParseFile(files, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			must(err)
			parsed = append(parsed, file)
		}
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}}
		checked, err := (&types.Config{Importer: imported}).Check(p.ImportPath, files, parsed, info)
		must(err)
		if p.ImportPath == module+"internal/appconfig" {
			readSettings(checked, parsed, info, settings)
		}
		tableNames(parsed, info, tables)
		sources = append(sources, source{p.ImportPath, parsed, info})
	}
	for _, s := range sources {
		info := s.info
		for _, file := range s.parsed {
			for _, declaration := range file.Decls {
				if d, ok := declaration.(*ast.FuncDecl); ok && d.Body != nil {
					functions[info.Defs[d.Name].(*types.Func).FullName()] = inspect(d.Body, info, tables)
				} else if g, ok := declaration.(*ast.GenDecl); ok {
					// A function value of a package variable has no name to attribute a write to.
					found := inspect(g, info, tables)
					if len(found.writes) > 0 {
						functions[s.path+" package variable"] = found
					}
				}
			}
		}
	}
	callers := map[string][]string{}
	for name, f := range functions {
		for callee := range f.calls {
			callers[callee] = append(callers[callee], name)
		}
	}
	writes := []write{}
	for name, f := range functions {
		for _, w := range f.writes {
			w.Function = strings.ReplaceAll(name, module, "")
			w.Fence = fence(name, functions, callers, nil)
			writes = append(writes, w)
		}
	}
	slices.SortFunc(writes, func(a, b write) int {
		return strings.Compare(a.Function+"\x00"+a.Call, b.Function+"\x00"+b.Call)
	})
	must(json.NewEncoder(os.Stdout).Encode(map[string]any{"writes": writes, "settings": settings}))
}

// list names the packages of the program with the export data the compiler wrote for them and their dependencies.
func list() (own []goPackage, exports map[string]string) {
	command := exec.Command("go", "list", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles,Error", "./cmd")
	command.Stderr = os.Stderr
	out, err := command.Output()
	must(err)
	exports = map[string]string{}
	for decoder := json.NewDecoder(strings.NewReader(string(out))); decoder.More(); {
		var p goPackage
		must(decoder.Decode(&p))
		if p.Error != nil {
			must(fmt.Errorf("%s: %s", p.ImportPath, p.Error.Err))
		}
		exports[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, module) {
			own = append(own, p)
		}
	}
	return own, exports
}

// fence says how the fence covers a function: it takes it itself, every caller did before the call, or nobody did.
func fence(name string, functions map[string]*function, callers map[string][]string, seen []string) string {
	f := functions[name]
	switch {
	case f.lock.IsValid() && f.change.IsValid() && f.lock <= f.change && f.change < f.firstWrite:
		return "own"
	case slices.Contains(seen, name) || len(callers[name]) == 0:
		return "none"
	}
	for _, caller := range callers[name] {
		c := functions[caller]
		if c.lock.IsValid() && c.change.IsValid() && c.change < c.calls[name] {
			continue
		}
		if fence(caller, functions, callers, append(seen, name)) == "none" {
			return "none"
		}
	}
	return "callers"
}

// tableNames reads the TableName methods of a package, with which a type names its table to gorm.
func tableNames(parsed []*ast.File, info *types.Info, tables map[string]string) {
	for _, file := range parsed {
		for _, declaration := range file.Decls {
			d, ok := declaration.(*ast.FuncDecl)
			if !ok || d.Recv == nil || d.Name.Name != "TableName" || d.Body == nil {
				continue
			}
			ast.Inspect(d.Body, func(n ast.Node) bool {
				if r, ok := n.(*ast.ReturnStmt); ok && len(r.Results) == 1 {
					tables[named(info.TypeOf(d.Recv.List[0].Type))] = text(r.Results[0], info)
				}
				return true
			})
		}
	}
}

// named is the full name of the type a pointer, slice or value ends in, or "" when it has none.
func named(t types.Type) string {
	for t != nil {
		switch u := types.Unalias(t).(type) {
		case *types.Pointer:
			t = u.Elem()
		case *types.Slice:
			t = u.Elem()
		case *types.Named:
			if u.Obj().Pkg() == nil {
				return u.Obj().Name()
			}
			return u.Obj().Pkg().Path() + "." + u.Obj().Name()
		default:
			return ""
		}
	}
	return ""
}

// text is the value of a constant string, or "?" when it is only known at run time.
func text(e ast.Expr, info *types.Info) string {
	if v := info.Types[e].Value; v != nil && v.Kind() == constant.String {
		return constant.StringVal(v)
	}
	return "?"
}

func inspect(body ast.Node, info *types.Info, tables map[string]string) *function {
	f := &function{calls: map[string]token.Pos{}}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			used, ok := info.Uses[n].(*types.Func)
			if !ok {
				break
			}
			name := used.FullName()
			if f.calls[name] == token.NoPos {
				f.calls[name] = n.Pos()
			}
			// DeleteGroup takes the fence and moves the versions in one call.
			deletes := name == module+"internal/membership.DeleteGroup"
			if (deletes || name == module+"internal/membership.Lock") && f.lock == token.NoPos {
				f.lock = n.Pos()
			}
			if (deletes || name == module+"internal/membership.Change") && f.change == token.NoPos {
				f.change = n.Pos()
			}
		case *ast.CallExpr:
			if call := membershipWrite(n, info, tables); call != "" {
				f.writes = append(f.writes, write{Call: call})
				if f.firstWrite == token.NoPos || n.Pos() < f.firstWrite {
					f.firstWrite = n.Pos()
				}
			}
		}
		return true
	})
	return f
}

// membershipWrite describes a database write that can change the join table, or returns "". A write whose
// table the source does not tell counts too, so a new one of those is looked at as well.
func membershipWrite(call *ast.CallExpr, info *types.Info, tables map[string]string) string {
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	name := method.Sel.Name
	receiver := named(info.TypeOf(method.X))
	// A chain can be kept in a variable and written later, so naming the join table is enough.
	if name == "Table" && receiver == "gorm.io/gorm.DB" && len(call.Args) > 0 && memberships.MatchString(text(call.Args[0], info)) {
		return "Table user_groups_users"
	}
	if strings.HasPrefix(name, "Exec") || name == "Raw" || strings.HasPrefix(name, "Query") || strings.HasPrefix(name, "Prepare") {
		if receiver != "gorm.io/gorm.DB" && !strings.HasPrefix(receiver, "database/sql.") {
			return ""
		}
		for _, argument := range call.Args {
			if basic, ok := info.TypeOf(argument).Underlying().(*types.Basic); !ok || basic.Info()&types.IsString == 0 {
				continue
			}
			sql := text(argument, info)
			if sql == "?" {
				return name + " unknown SQL"
			}
			if changesRows.MatchString(sql) && (memberships.MatchString(sql) || owners.MatchString(sql)) {
				return name + " " + strings.Join(strings.Fields(sql), " ")
			}
			break
		}
		return ""
	}
	switch name {
	case "Create", "CreateInBatches", "Save", "FirstOrCreate", "Updates", "Delete", "Append", "Replace", "Clear", "Update", "UpdateColumn", "UpdateColumns":
	default:
		return ""
	}
	if receiver != "gorm.io/gorm.DB" && receiver != "gorm.io/gorm.Association" {
		return ""
	}
	// The chain names the table: the value written, Model, Table or Association.
	var found, omitted []string
	known := false
	note := func(kind, table string) {
		known = true
		if memberships.MatchString(table) || owners.MatchString(table) || table == "?" {
			found = append(found, kind+" "+table)
		}
	}
	value := func(e ast.Expr) {
		if t := named(info.TypeOf(e)); t != "" {
			if table, ok := tables[t]; ok {
				note("of", table)
			} else if joinTable.MatchString(t) {
				note("of", "user_groups_users")
			}
			known = true
		}
	}
	if receiver == "gorm.io/gorm.DB" && len(call.Args) > 0 && !strings.HasPrefix(name, "Update") || name == "Updates" {
		value(call.Args[0])
	}
	for link := method.X; ; {
		inner, ok := link.(*ast.CallExpr)
		if !ok {
			break
		}
		selector, ok := inner.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		if len(inner.Args) > 0 {
			switch selector.Sel.Name {
			case "Model":
				value(inner.Args[0])
			case "Table":
				note("in", text(inner.Args[0], info))
			case "Omit":
				for _, argument := range inner.Args {
					omitted = append(omitted, text(argument, info))
				}
			case "Association":
				through := text(inner.Args[0], info)
				if through != "Users" && through != "UserGroups" && through != "?" {
					return ""
				}
				found = append(found, "through "+through)
			}
		}
		link = selector.X
	}
	if !known {
		return name + " of an unknown table"
	}
	// Single columns of a user or group carry no membership along.
	if strings.HasPrefix(name, "Update") && name != "Updates" && !slices.ContainsFunc(found, memberships.MatchString) {
		return ""
	}
	if !slices.ContainsFunc(found, func(s string) bool { return !strings.HasPrefix(s, "through ") }) {
		return ""
	}
	slices.Sort(found)
	if len(omitted) > 0 {
		found = append(found, "without "+strings.Join(omitted, ", "))
	}
	return strings.Join(append([]string{name}, slices.Compact(found)...), " ")
}

// readSettings collects the settings of the configuration model and the keys its administration handlers add by hand.
func readSettings(p *types.Package, parsed []*ast.File, info *types.Info, settings map[string][]string) {
	model, ok := p.Scope().Lookup("AppConfigModel").Type().Underlying().(*types.Struct)
	if !ok {
		must(fmt.Errorf("AppConfigModel is no struct"))
	}
	for i := range model.NumFields() {
		tag := reflect.StructTag(model.Tag(i))
		key, _, _ := strings.Cut(tag.Get("json"), ",")
		settings["keys"] = append(settings["keys"], key)
		if tag.Get("sensitive") == "true" {
			settings["sensitive"] = append(settings["sensitive"], key)
		}
	}
	for _, file := range parsed {
		for _, declaration := range file.Decls {
			d, ok := declaration.(*ast.FuncDecl)
			if !ok || d.Body == nil || d.Type.Results == nil || len(d.Type.Results.List) == 0 ||
				named(info.TypeOf(d.Type.Results.List[0].Type)) != module+"internal/appconfig.AppConfigVariableDto" {
				continue
			}
			ast.Inspect(d.Body, func(n ast.Node) bool {
				if pair, ok := n.(*ast.KeyValueExpr); ok {
					if key, ok := pair.Key.(*ast.Ident); ok && key.Name == "Key" {
						settings["added"] = append(settings["added"], text(pair.Value, info))
					}
				}
				return true
			})
		}
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
