package mcp

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"maps"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/frankbardon/pulse"
	perr "github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/internal/pathq"
)

// The two request-template tools serve an agent, not the operator who
// configured the template directories, so neither returns a host path.
// Template roots are host paths outside the data directory
// (Options.TemplateDirs / PULSE_TEMPLATES_DIR); the library and the CLI
// keep them (a deployer needs them to find a bad file), the MCP surface
// rewrites them: a template's file is named directory-relative as
// `<name>.json` — exactly the path relative to its root, because a
// template's name IS that path minus the .json extension — and the
// shadowed copies' paths become a count.

// templateDetailFile is the CodedError.Details key a template document
// fault carries its source file under (internal/template's detailFile);
// templateDetailPath is the key a filesystem fault (DATA_FILE) carries
// it under, and a document fault falls back to when it has no body path.
const (
	templateDetailFile = "file"
	templateDetailPath = "path"
)

// HandleTemplates runs pulse_templates: without a name it lists every
// template (TemplateEntry, paths removed); with one it returns that
// template's variable declarations (TemplateDetail) through
// pulse.DescribeTemplate — bound to in.Cohort's fields when one is
// given (header only), scrubbed for the instance either way. A cohort
// without a name is SERVICE_VALIDATION: a listing binds nothing.
func HandleTemplates(ctx context.Context, p *pulse.Pulse, in TemplatesIn) (TemplatesOut, error) {
	if in.Name == "" {
		if in.Cohort != "" {
			return TemplatesOut{}, errMissingArg("name")
		}
		sums := p.ListTemplates()
		entries := make([]TemplateEntry, 0, len(sums))
		for _, s := range sums {
			entries = append(entries, templateEntry(s))
		}
		return TemplatesOut{Templates: &entries}, nil
	}
	d, err := p.DescribeTemplate(ctx, in.Name, in.Cohort)
	if err != nil {
		return TemplatesOut{}, withoutTemplatePath(in.Name, err)
	}
	return TemplatesOut{Template: &TemplateDetail{
		Name:        in.Name,
		Description: d.Description,
		Target:      d.Target.String(),
		Cohort:      d.Cohort,
		Variables:   d.Variables,
	}}, nil
}

// HandleTemplateRender runs pulse_template_render: the named template
// rendered against vars through pulse.RenderTemplate (the instance's
// hidden slots withheld), returning the rendered JSON verbatim. Nothing
// executes and no cohort is opened.
func HandleTemplateRender(_ context.Context, p *pulse.Pulse, in TemplateRenderIn) (TemplateRenderOut, error) {
	if in.Name == "" {
		return TemplateRenderOut{}, errMissingArg("name")
	}
	vars := make(map[string]any, len(in.Vars))
	for k, v := range in.Vars {
		vars[k] = v
	}
	r, err := p.RenderTemplate(in.Name, vars)
	if err != nil {
		return TemplateRenderOut{}, withoutTemplatePath(in.Name, err)
	}
	return TemplateRenderOut{Name: in.Name, Target: r.Target.String(), Rendered: json.RawMessage(r.JSON)}, nil
}

// templateEntry projects one library listing entry with its host paths
// removed: Path dropped, Shadows counted, the file in Error renamed.
func templateEntry(s pulse.TemplateSummary) TemplateEntry {
	return TemplateEntry{
		Name:        s.Name,
		Description: s.Description,
		Target:      s.Target.String(),
		Variables:   s.Variables,
		ShadowCount: len(s.Shadows),
		Broken:      s.Broken,
		Error:       replaceTemplatePath(s.Error, s.Path, s.Name),
	}
}

// templateFileName is the directory-relative file a template is read
// from: its name plus the one extension the store recognises.
func templateFileName(name string) string { return name + ".json" }

// replaceTemplatePath rewrites every spelling of the host path in text —
// bare and quoted (pathq.Quote, which a filesystem fault uses) — to the
// template's directory-relative file name.
func replaceTemplatePath(text, path, name string) string {
	if text == "" || path == "" {
		return text
	}
	rel := templateFileName(name)
	text = strings.ReplaceAll(text, pathq.Quote(path), strconv.Quote(rel))
	return strings.ReplaceAll(text, path, rel)
}

// isTemplateFile reports whether path is the host file of the template
// named name: it ends with the template's directory-relative file.
func isTemplateFile(path, name string) bool {
	slashed := filepath.ToSlash(path)
	rel := templateFileName(name)
	return slashed == rel || strings.HasSuffix(slashed, "/"+rel)
}

// withoutTemplatePath returns err with the template's host file
// rewritten to its directory-relative name in the message and in the
// details that carry it. A coded error naming no file (every render
// fault, PULSE_TEMPLATE_NOT_FOUND) is returned unchanged. The rewritten
// error drops its cause: the go-sdk adapter serialises {code, message,
// details} only, and the cause's own text names the host path.
func withoutTemplatePath(name string, err error) error {
	var ce *perr.CodedError
	if !stderrors.As(err, &ce) {
		return err
	}
	file, _ := ce.Details[templateDetailFile].(string)
	if file == "" {
		if p, ok := ce.Details[templateDetailPath].(string); ok && isTemplateFile(p, name) {
			file = p
		}
	}
	if file == "" {
		return err
	}
	rel := templateFileName(name)
	details := maps.Clone(ce.Details)
	for _, k := range []string{templateDetailFile, templateDetailPath} {
		if v, ok := details[k].(string); ok && v == file {
			details[k] = rel
		}
	}
	return perr.NewCodedErrorWithDetails(ce.Code, replaceTemplatePath(ce.Message, file, name), details)
}
