//go:build publisher

package catalogcmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/ast"
)

// A module that projects its whole contract from SingleServiceModules authors no
// tag. Its contract and deployment must select the same Foundation application.
func singleServiceImageOwner(file *ast.File, service string) (*foundationOwnedImage, error) {
	contract, hasContract := singleServiceProjection(bumpField(file.Decls, "Contract"), "contract")
	deployment, hasDeployment := singleServiceProjection(bumpField(file.Decls, "AppModuleV3"), "deployment")
	if !hasContract && !hasDeployment {
		return nil, nil
	}
	if !hasContract || !hasDeployment {
		return nil, fmt.Errorf("single-service module %q must project both its contract and deployment from Foundation", service)
	}
	for _, projection := range []*ast.IndexExpr{contract, deployment} {
		if modules, ok := projection.X.(*ast.SelectorExpr); !ok || !canonicalFoundationImport(file, modules.X) {
			return nil, fmt.Errorf("unsupported Foundation import for %q", service)
		}
		if slug, ok := bumpString(projection.Index); !ok || slug != service {
			return nil, fmt.Errorf("single-service contract and deployment must both select service %q", service)
		}
	}
	return &foundationOwnedImage{module: "SingleServiceApplications", component: service, singleService: true}, nil
}

// singleServiceProjection matches <import>.SingleServiceModules[<slug>].<part>.
func singleServiceProjection(field *ast.Field, part string) (*ast.IndexExpr, bool) {
	if field == nil {
		return nil, false
	}
	selected, ok := field.Value.(*ast.SelectorExpr)
	if !ok || bumpLabel(selected.Sel) != part {
		return nil, false
	}
	entry, ok := selected.X.(*ast.IndexExpr)
	if !ok {
		return nil, false
	}
	modules, ok := entry.X.(*ast.SelectorExpr)
	return entry, ok && bumpLabel(modules.Sel) == "SingleServiceModules"
}

// singleServiceRuntimeOwner checks the public contract and deployment of one
// single-service module and returns the runtime component they are bound to.
func singleServiceRuntimeOwner(foundation cue.Value, slug, image, tag string) (foundationOwnedImage, error) {
	var module struct {
		Contract struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Services map[string]struct {
				Name  string `json:"name"`
				Image string `json:"image"`
				Tag   string `json:"tag"`
			} `json:"services"`
		} `json:"contract"`
		Deployment struct {
			ModuleRef      string `json:"moduleRef"`
			AlternativeRef string `json:"alternativeRef"`
			Release        string `json:"release"`
			EntryComponent string `json:"entryComponent"`
			Components     []struct {
				ID    string `json:"id"`
				Image struct {
					Ref    string `json:"ref"`
					Digest string `json:"digest"`
				} `json:"image"`
			} `json:"components"`
		} `json:"deployment"`
	}
	if err := foundation.LookupPath(cue.MakePath(cue.Str("SingleServiceModules"), cue.Str(slug))).Decode(&module); err != nil {
		return foundationOwnedImage{}, fmt.Errorf("read single-service module %q: %w", slug, err)
	}
	contract, deployment := module.Contract, module.Deployment
	service, ok := contract.Services[slug]
	if !ok || len(contract.Services) != 1 || contract.Metadata.Name != slug || service.Name != slug || service.Image != image || service.Tag != tag {
		return foundationOwnedImage{}, fmt.Errorf("single-service contract %q differs from expected image %s:%s", slug, image, tag)
	}
	release, digest, _ := strings.Cut(tag, "@")
	declared, err := foundation.LookupPath(cue.MakePath(cue.Str("SingleServiceApplications"), cue.Str(slug), cue.Str("moduleID"))).String()
	if err != nil || declared == "" || deployment.ModuleRef != declared || deployment.AlternativeRef != slug || deployment.EntryComponent != slug || deployment.Release != release ||
		len(deployment.Components) != 1 || deployment.Components[0].ID != slug ||
		deployment.Components[0].Image.Ref != image+":"+release || deployment.Components[0].Image.Digest != digest {
		return foundationOwnedImage{}, fmt.Errorf("single-service deployment %q differs from expected image %s:%s", slug, image, tag)
	}
	return foundationOwnedImage{module: deployment.ModuleRef, component: slug}, nil
}

// SingleServiceApplications is split over files, but one application has exactly
// one author. A second or computed definition is not writable.
func singleServiceApplication(files []*ast.File, owner foundationOwnedImage) (*ast.File, *ast.StructLit, error) {
	var selected *ast.File
	var author *ast.Field
	matches := 0
	for _, file := range files {
		for _, declaration := range file.Decls {
			catalog, ok := declaration.(*ast.Field)
			if !ok || bumpLabel(catalog.Label) != owner.module {
				continue
			}
			applications, ok := bumpStructValue(catalog)
			if !ok {
				return nil, nil, fmt.Errorf("Foundation %s must be authored as concrete applications", owner.module)
			}
			for _, element := range applications.Elts {
				field, ok := element.(*ast.Field)
				if !ok {
					return nil, nil, fmt.Errorf("Foundation %s contains a computed application", owner.module)
				}
				// The shared [slug=string] constraints describe all applications.
				if _, pattern := field.Label.(*ast.ListLit); pattern {
					continue
				}
				label, _, err := ast.LabelName(field.Label)
				if err != nil {
					return nil, nil, fmt.Errorf("Foundation %s contains a computed application label", owner.module)
				}
				if label == owner.component {
					selected, author = file, field
					matches++
				}
			}
		}
	}
	application, ok := bumpStructValue(author)
	if matches != 1 || !ok {
		return nil, nil, fmt.Errorf("Foundation owner %s/%s must have exactly one authored application", owner.module, owner.component)
	}
	if ok, _ := filepath.Match("architecture_v2_*.cue", filepath.Base(selected.Filename)); !ok {
		return nil, nil, fmt.Errorf("Foundation owner %s/%s is outside the authored catalog", owner.module, owner.component)
	}
	return selected, application, nil
}

func rewriteSingleServiceImage(source []byte, application *ast.StructLit, repository, oldTag, oldDigest, newTag, newDigest string) ([]byte, error) {
	if value, ok := bumpStringValue(bumpField(application.Elts, "repository")); !ok || value != repository {
		return nil, fmt.Errorf("Foundation repository differs from the consumed module projection")
	}
	edits, err := foundationLiteralEdits(application, foundationLiteral{"tag", oldTag, newTag}, foundationLiteral{"digest", oldDigest, newDigest})
	if err != nil {
		return nil, err
	}
	return applyFoundationEdits(source, edits), nil
}
