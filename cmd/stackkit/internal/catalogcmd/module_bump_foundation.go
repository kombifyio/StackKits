//go:build publisher

package catalogcmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
	"cuelang.org/go/cue/ast/astutil"
	"cuelang.org/go/cue/build"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/format"
	"cuelang.org/go/cue/literal"
	"cuelang.org/go/cue/load"
	"cuelang.org/go/cue/parser"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	skcue "github.com/kombifyio/stackkits/internal/cue"
	"github.com/spf13/cobra"
)

// An application owner is authored as SingleServiceApplications[component]
// instead of as a runtime component.
type foundationOwnedImage struct {
	module, component string
	singleService     bool
}

var observedImageTag = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
var observedImageDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func validateObservedImage(tag, digest string) error {
	if !observedImageTag.MatchString(tag) || !observedImageDigest.MatchString(digest) {
		return fmt.Errorf("an observed image tag and lowercase sha256 digest are required")
	}
	return nil
}

// Follow the actual module import, not a separate slug-to-owner registry. An
// imported tag that cannot be resolved here must never be replaced by a literal.
func foundationImageOwner(path string, source []byte, service string) (*foundationOwnedImage, error) {
	file, err := parser.ParseFile(path, source, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	if owner, err := singleServiceImageOwner(file, service); owner != nil || err != nil {
		return owner, err
	}
	var tags []ast.Expr
	astutil.Apply(file, func(c astutil.Cursor) bool {
		if value, ok := c.Node().(*ast.StructLit); ok && structHasNameField(value, service) {
			if tag := bumpField(value.Elts, "tag"); tag != nil {
				tags = append(tags, tag.Value)
			}
		}
		return true
	}, nil)
	if len(tags) != 1 {
		return nil, fmt.Errorf("service %q must have one authored image tag", service)
	}
	if _, literalTag := tags[0].(*ast.BasicLit); literalTag {
		return nil, nil
	}
	selected, ok := tags[0].(*ast.SelectorExpr)
	if !ok || bumpLabel(selected.Sel) != "tag" {
		return nil, fmt.Errorf("unsupported imported image authority for %q", service)
	}
	component, ok := selected.X.(*ast.IndexExpr)
	if !ok {
		return nil, fmt.Errorf("unsupported imported component for %q", service)
	}
	variable, ok := component.X.(*ast.Ident)
	if !ok {
		return nil, fmt.Errorf("unsupported imported image binding for %q", service)
	}
	binding := bumpField(file.Decls, variable.Name)
	if binding == nil {
		return nil, fmt.Errorf("missing imported image binding for %q", service)
	}
	module, ok := binding.Value.(*ast.IndexExpr)
	if !ok {
		return nil, fmt.Errorf("unsupported imported module for %q", service)
	}
	projection, ok := module.X.(*ast.SelectorExpr)
	if !ok || bumpLabel(projection.Sel) != "ArchitectureV2ModuleImages" {
		return nil, fmt.Errorf("unsupported image projection for %q", service)
	}
	moduleID, moduleOK := bumpString(module.Index)
	componentID, componentOK := bumpString(component.Index)
	if !canonicalFoundationImport(file, projection.X) || !moduleOK || !componentOK || moduleID == "" || componentID == "" {
		return nil, fmt.Errorf("image binding does not select a concrete canonical Foundation owner")
	}
	return &foundationOwnedImage{module: moduleID, component: componentID}, nil
}

func canonicalFoundationImport(file *ast.File, expression ast.Expr) bool {
	alias, ok := expression.(*ast.Ident)
	if !ok {
		return false
	}
	for _, imported := range file.Imports {
		name := "foundation"
		if imported.Name != nil {
			name = imported.Name.Name
		}
		value, _ := literal.Unquote(imported.Path.Value)
		if name == alias.Name && value == "github.com/kombifyio/stackkits/foundation" {
			return true
		}
	}
	return false
}

// A split CUE field has no single authored value to edit.
func bumpField(declarations []ast.Decl, name string) *ast.Field {
	var match *ast.Field
	for _, declaration := range declarations {
		if field, ok := declaration.(*ast.Field); ok {
			if label, _, err := ast.LabelName(field.Label); err == nil && label == name {
				if match != nil {
					return nil
				}
				match = field
			}
		}
	}
	return match
}

func bumpLabel(label ast.Label) string {
	name, _, _ := ast.LabelName(label)
	return name
}

func bumpString(expression ast.Expr) (string, bool) {
	value, ok := expression.(*ast.BasicLit)
	if !ok {
		return "", false
	}
	text, err := literal.Unquote(value.Value)
	return text, err == nil
}

// Facts-backed modules are generated projections: their literal tag is not the owner.
func factsImageOwner(moduleDirectory, service string) (*foundationOwnedImage, error) {
	path, err := confinedfs.ResolveModuleArtifactPath(moduleDirectory, "module_facts.json")
	if err != nil {
		return nil, err
	}
	// #nosec G304 -- ResolveModuleArtifactPath confines these fixed artifacts to the selected module or Foundation root.
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var facts struct {
		Services []struct {
			Name        string `json:"name"`
			ImageSource *struct {
				ModuleRef    string `json:"moduleRef"`
				ComponentRef string `json:"componentRef"`
			} `json:"imageSource"`
		} `json:"services"`
	}
	if err := json.Unmarshal(data, &facts); err != nil {
		return nil, fmt.Errorf("read module facts: %w", err)
	}
	var owner *foundationOwnedImage
	seen := false
	for _, item := range facts.Services {
		if item.Name != service {
			continue
		}
		if seen {
			return nil, fmt.Errorf("module facts contain duplicate service %q", service)
		}
		seen = true
		if item.ImageSource != nil {
			if item.ImageSource.ModuleRef == "" || item.ImageSource.ComponentRef == "" {
				return nil, fmt.Errorf("module facts have incomplete image source for %q", service)
			}
			owner = &foundationOwnedImage{module: item.ImageSource.ModuleRef, component: item.ImageSource.ComponentRef}
		}
	}
	return owner, nil
}

func loadFoundation(root string, overlay map[string]load.Source) (*build.Instance, error) {
	instances := load.Instances([]string{"./foundation"}, &load.Config{Dir: root, ModuleRoot: root, Overlay: overlay})
	if len(instances) != 1 {
		return nil, fmt.Errorf("could not load Foundation package")
	}
	if err := instances[0].Err; err != nil {
		return nil, fmt.Errorf("load Foundation: %w", err)
	}
	return instances[0], nil
}

func validateFoundationProjection(instance *build.Instance, owner foundationOwnedImage, image, tag string) error {
	value := cuecontext.New().BuildInstance(instance)
	if err := value.Validate(); err != nil {
		return fmt.Errorf("validate Foundation: %w", err)
	}
	if owner.singleService {
		var err error
		if owner, err = singleServiceRuntimeOwner(value, owner.component, image, tag); err != nil {
			return err
		}
	}
	projection := value.LookupPath(cue.MakePath(cue.Str("ArchitectureV2ModuleImages"), cue.Str(owner.module), cue.Str(owner.component)))
	actualImage, err := projection.LookupPath(cue.MakePath(cue.Str("image"))).String()
	if err != nil {
		return fmt.Errorf("read Foundation image: %w", err)
	}
	actualTag, err := projection.LookupPath(cue.MakePath(cue.Str("tag"))).String()
	if err != nil {
		return fmt.Errorf("read Foundation tag: %w", err)
	}
	if actualImage != image || actualTag != tag {
		return fmt.Errorf("Foundation projection differs from expected image %s:%s", image, tag)
	}
	return nil
}

func bumpFoundationImage(cmd *cobra.Command, moduleDirectory string, before skcue.ModuleContract, owner foundationOwnedImage, projected bool) error {
	if err := validateObservedImage(moduleBumpTag, moduleBumpDigest); err != nil {
		return err
	}
	root := moduleDirectory
	for {
		if info, err := os.Stat(filepath.Join(root, "cue.mod", "module.cue")); err == nil && info.Mode().IsRegular() {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			return fmt.Errorf("Foundation image owner has no CUE module root")
		}
		root = parent
	}
	foundation, err := loadFoundation(root, nil)
	if err != nil {
		return err
	}
	selectAuthor := foundationImageComponent
	if owner.singleService {
		selectAuthor = singleServiceApplication
	}
	file, author, err := selectAuthor(foundation.Files, owner)
	if err != nil {
		return err
	}
	path, err := confinedfs.ResolveModuleArtifactPath(filepath.Join(root, "foundation"), filepath.Base(file.Filename))
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("Foundation catalog must be a regular file")
	}
	// #nosec G304 -- Only an authored architecture_v2_*.cue in the selected Foundation root.
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	service := before.Services[moduleBumpService]
	oldTag, oldDigest, bound := strings.Cut(service.Tag, "@")
	if !bound || !observedImageDigest.MatchString(oldDigest) {
		return fmt.Errorf("current Foundation projection has no immutable image digest")
	}
	newTag := moduleBumpTag + "@" + moduleBumpDigest
	if projected || owner.singleService {
		if err := validateFoundationProjection(foundation, owner, service.Image, service.Tag); err != nil {
			return err
		}
	}
	journey, err := prepareJourneyImageUpdate(moduleDirectory, moduleBumpService, service.Image+":"+service.Tag, service.Image+":"+newTag)
	if err != nil {
		return err
	}
	var rewritten []byte
	if owner.singleService {
		rewritten, err = rewriteSingleServiceImage(source, author, service.Image, oldTag, oldDigest, moduleBumpTag, moduleBumpDigest)
	} else {
		rewritten, err = rewriteFoundationImage(foundation.Files, file, source, author, service.Image+":"+oldTag, oldDigest, service.Image+":"+moduleBumpTag, moduleBumpDigest)
	}
	if err != nil {
		return err
	}
	if service.Tag == newTag {
		output.Info("%s/%s already at image %s:%s", before.Metadata.Name, moduleBumpService, service.Image, newTag)
		return nil
	}
	hashBefore, err := skcue.ContractHash(moduleContractToCanonicalMap(before))
	if err != nil {
		return err
	}
	overlay := map[string]load.Source{path: load.FromBytes(rewritten)}
	if projected || owner.singleService {
		candidate, err := loadFoundation(root, overlay)
		if err != nil {
			return err
		}
		if err := validateFoundationProjection(candidate, owner, service.Image, newTag); err != nil {
			return err
		}
	}
	if !projected {
		after, err := skcue.NewModuleReader().ReadModuleWithOverlay(moduleDirectory, overlay)
		if err != nil {
			return err
		}
		hashAfter, err := skcue.ContractHash(moduleContractToCanonicalMap(after))
		if err != nil {
			return err
		}
		if hashBefore != hashAfter || after.Services[moduleBumpService].Image != service.Image || after.Services[moduleBumpService].Tag != newTag {
			return fmt.Errorf("Foundation rewrite changed the module contract or did not propagate the exact image")
		}
	}
	if moduleBumpDryRun {
		if journey != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "custom journey %s: %s:%s -> %s:%s\n", journey.path, service.Image, service.Tag, service.Image, newTag)
		}
		_, err := cmd.OutOrStdout().Write(rewritten)
		return err
	}
	if err := (imageUpdate{path: path, before: source, after: rewritten}).publish(journey); err != nil {
		return err
	}
	output.Success("bumped Foundation %s/%s to %s:%s; regenerate with mise run generate:architecture-v2", owner.module, owner.component, service.Image, newTag)
	return nil
}

// The catalog is split over several files. Select the authored runtime component
// in the active Foundation package before resolving its image in the same file.
func foundationImageComponent(files []*ast.File, owner foundationOwnedImage) (*ast.File, *ast.StructLit, error) {
	var selected *ast.File
	var component *ast.StructLit
	matches := 0
	for _, file := range files {
		if ok, _ := filepath.Match("architecture_v2_*.cue", filepath.Base(file.Filename)); !ok {
			continue
		}
		ast.Walk(file, func(n ast.Node) bool {
			module, ok := n.(*ast.StructLit)
			if !ok {
				return true
			}
			metadata, ok := bumpStructValue(bumpField(module.Elts, "metadata"))
			if !ok {
				return true
			}
			if id, _ := bumpStringValue(bumpField(metadata.Elts, "id")); id != owner.module {
				return true
			}
			runtime, ok := bumpStructValue(bumpField(module.Elts, "runtime"))
			if !ok {
				return false
			}
			components := bumpField(runtime.Elts, "components")
			if components == nil {
				return false
			}
			list, ok := components.Value.(*ast.ListLit)
			if !ok {
				return false
			}
			for _, item := range list.Elts {
				c, ok := item.(*ast.StructLit)
				if !ok {
					continue
				}
				if id, _ := bumpStringValue(bumpField(c.Elts, "id")); id == owner.component {
					selected, component = file, c
					matches++
				}
			}
			return false
		}, nil)
	}
	if matches != 1 {
		return nil, nil, fmt.Errorf("Foundation owner %s/%s must select exactly one component", owner.module, owner.component)
	}
	return selected, component, nil
}

// Follow package-unique hidden fields resolved in the same file by the CUE parser.
// A local shadow, split definition, cycle or computed image is not writable.
func foundationImageLiteral(files []*ast.File, file *ast.File, field *ast.Field) *ast.StructLit {
	seen := map[*ast.Field]bool{}
	for field != nil && !seen[field] {
		seen[field] = true
		if image, ok := bumpStructValue(field); ok {
			return image
		}
		alias, ok := field.Value.(*ast.Ident)
		if !ok || alias.Scope != file || len(alias.Name) < 2 || alias.Name[0] != '_' {
			return nil
		}
		// Hidden fields are package-wide, even when the parser resolved a
		// same-file declaration. Never edit one part of a unification.
		field = nil
		for _, source := range files {
			for _, decl := range source.Decls {
				binding, ok := decl.(*ast.Field)
				if !ok {
					continue
				}
				name, ident, _ := ast.LabelName(binding.Label)
				if !ident || name != alias.Name {
					continue
				}
				if field != nil || source != file || binding.Value != alias.Node {
					return nil
				}
				field = binding
			}
		}
	}
	return nil
}

type foundationEdit struct {
	start, end int
	value      string
}

type foundationLiteral struct{ field, old, next string }

// foundationLiteralEdits replaces authored literals that still hold the consumed value.
func foundationLiteralEdits(author *ast.StructLit, literals ...foundationLiteral) ([]foundationEdit, error) {
	var edits []foundationEdit
	for _, item := range literals {
		field := bumpField(author.Elts, item.field)
		if field == nil {
			return nil, fmt.Errorf("Foundation owner has no concrete %s", item.field)
		}
		if value, ok := bumpString(field.Value); !ok || value != item.old {
			return nil, fmt.Errorf("Foundation %s differs from the consumed module projection", item.field)
		}
		edits = append(edits, foundationEdit{field.Value.Pos().Offset(), field.Value.End().Offset(), strconv.Quote(item.next)})
	}
	return edits, nil
}

func applyFoundationEdits(source []byte, edits []foundationEdit) []byte {
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	rewritten := append([]byte(nil), source...)
	for _, edit := range edits {
		rewritten = append(append(append([]byte(nil), rewritten[:edit.start]...), edit.value...), rewritten[edit.end:]...)
	}
	return rewritten
}

func rewriteFoundationImage(files []*ast.File, file *ast.File, source []byte, component *ast.StructLit, oldRef, oldDigest, newRef, newDigest string) ([]byte, error) {
	image := foundationImageLiteral(files, file, bumpField(component.Elts, "image"))
	if image == nil {
		return nil, fmt.Errorf("Foundation component must select one concrete image")
	}
	changes, err := foundationLiteralEdits(image, foundationLiteral{"ref", oldRef, newRef}, foundationLiteral{"digest", oldDigest, newDigest})
	if err != nil {
		return nil, err
	}
	// A release admitted for the bumped version becomes the default; keep the
	// releases list valid by removing that now-duplicate entry.
	if releases := bumpField(component.Elts, "releases"); releases != nil {
		if list, ok := releases.Value.(*ast.ListLit); ok {
			var kept []ast.Expr
			removed := false
			for _, element := range list.Elts {
				entry, ok := element.(*ast.StructLit)
				if !ok {
					kept = append(kept, element)
					continue
				}
				imageField := bumpField(entry.Elts, "image")
				imageStruct := foundationImageLiteral(files, file, imageField)
				refField := (*ast.Field)(nil)
				digestField := (*ast.Field)(nil)
				if imageStruct != nil {
					refField = bumpField(imageStruct.Elts, "ref")
					digestField = bumpField(imageStruct.Elts, "digest")
				}
				ref, _ := bumpStringValue(refField)
				digest, _ := bumpStringValue(digestField)
				if ref == newRef && (digest == "" || digest == newDigest) {
					removed = true
					continue
				}
				kept = append(kept, element)
			}
			if removed {
				if len(kept) == 0 {
					// Remove the whole releases field; an empty list violates the schema.
					start := releases.Pos().Offset()
					// Also consume leading horizontal whitespace on the field's line.
					for start > 0 && (source[start-1] == ' ' || source[start-1] == '\t') {
						start--
					}
					end := releases.End().Offset()
					// Consume trailing comma/space and the line break so we don't leave a blank line.
					for end < len(source) && (source[end] == ',' || source[end] == ' ' || source[end] == '\t') {
						end++
					}
					if end < len(source) && source[end] == '\r' {
						end++
					}
					if end < len(source) && source[end] == '\n' {
						end++
					}
					changes = append(changes, foundationEdit{start: start, end: end, value: ""})
				} else {
					start := list.Lbrack.Offset()
					end := list.Rbrack.Offset() + 1
					var buf bytes.Buffer
					buf.WriteString("[")
					for i, element := range kept {
						if i > 0 {
							buf.WriteString(", ")
						}
						formatted, err := format.Node(element)
						if err != nil {
							return nil, fmt.Errorf("format release entry: %w", err)
						}
						buf.Write(formatted)
					}
					buf.WriteString("]")
					changes = append(changes, foundationEdit{start: start, end: end, value: buf.String()})
				}
			}
		}
	}
	return applyFoundationEdits(source, changes), nil
}

func bumpStructValue(field *ast.Field) (*ast.StructLit, bool) {
	if field == nil {
		return nil, false
	}
	value, ok := field.Value.(*ast.StructLit)
	return value, ok
}

func bumpStringValue(field *ast.Field) (string, bool) {
	if field == nil {
		return "", false
	}
	return bumpString(field.Value)
}
