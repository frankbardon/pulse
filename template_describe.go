package pulse

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	descx "github.com/frankbardon/pulse/internal/descriptor"
	"github.com/frankbardon/pulse/internal/template"
)

// TemplateDescription is a DescribeTemplate result: one template's
// declaration, scrubbed for the instance's feature profile, with every
// field variable bound to a cohort's fields when a cohort is named.
type TemplateDescription struct {
	// Name is the template's lookup identifier.
	Name string `json:"name"`
	// Description is the template's prose, scrubbed: a sentence naming
	// a feature the instance hides is dropped.
	Description string `json:"description,omitempty"`
	// Target is the request root the template renders into.
	Target TemplateTarget `json:"target"`
	// Cohort echoes the cohort the field variables are bound to; empty
	// for an unbound describe.
	Cohort string `json:"cohort,omitempty"`
	// Variables lists every declared variable in author order.
	Variables []*TemplateVariableDescription `json:"variables"`
}

// TemplateVariableDescription is one variable's declaration (every
// TemplateVariable slot, under the same JSON keys) plus, for a field
// variable described against a cohort, the fields it may name.
type TemplateVariableDescription struct {
	Name        string             `json:"name"`
	Type        TemplateVarType    `json:"type"`
	Description string             `json:"description,omitempty"`
	Required    bool               `json:"required,omitempty"`
	Default     json.RawMessage    `json:"default,omitempty"`
	Values      []string           `json:"values,omitempty"`
	Items       TemplateVarType    `json:"items,omitempty"`
	Class       TemplateFieldClass `json:"class,omitempty"`
	// Fields lists, for a field variable (a `field`, or a `list` of
	// `field` items) described against a cohort, the cohort fields it
	// may name in schema order — every field, or only those of the
	// declared Class. Absent for any other variable, for an unbound
	// describe, and when no cohort field qualifies.
	Fields []TemplateFieldOption `json:"fields,omitempty"`
}

// TemplateFieldOption is one cohort field a field variable may name.
type TemplateFieldOption struct {
	// Name is the field name — the value to supply for the variable.
	Name string `json:"name"`
	// Type is the field's storage type (e.g. "f64", "categorical_u8").
	Type string `json:"type"`
	// Class is the field's type class; absent for a type in none
	// (packed_bool, vec_f32, vec_f64).
	Class TemplateFieldClass `json:"class,omitempty"`
	// Dictionary holds a categorical or set field's dictionary values,
	// in dictionary order, capped at TemplateDictionaryLimit entries:
	// Truncated reports the cut, TotalEntries the full size (pulse
	// cohort inspect --full-dict lists the rest). Read from the cohort
	// header, never from a record.
	Dictionary *descriptor.DictionaryInfo `json:"dictionary,omitempty"`
}

// TemplateDictionaryLimit caps the dictionary values DescribeTemplate
// lists per categorical or set field — Inspect's default dictionary
// limit.
const TemplateDictionaryLimit = descx.DefaultDictionaryLimit

// DescribeTemplate returns the named template's variable declarations,
// scrubbed for the instance, and — when cohort is non-empty — binds
// every field variable to that cohort: the fields it may name (narrowed
// by the variable's `class` when it declares one) and, for a
// categorical or set field, its dictionary values capped at
// TemplateDictionaryLimit with a truncation flag.
//
// It reads the cohort's header and schema only, never a record (a
// shard archive by random access, an `archive.pulse#shard.pulse`
// anchor through its one entry), exactly as Inspect does. An empty
// cohort describes the declarations alone.
//
// It is a convenience for building a form or a prompt, not a check:
// RenderTemplate still never opens a cohort, and Predict stays the
// authority on whether a rendered request runs against a cohort (field
// existence, operator/type compatibility, streamability).
//
// Under a feature profile, the template's and each variable's
// description lose every sentence naming a hidden feature, an enum
// value (or string default) that IS a hidden operator, tool or slot
// token is dropped — a hidden name is described exactly as a
// never-registered one. Cohort fields are listed as Inspect lists them:
// a feature profile hides features, never a cohort's columns.
//
// Errors: PULSE_TEMPLATE_NOT_FOUND / PULSE_TEMPLATE_INVALID as
// GetTemplate; SERVICE_RESOURCE for a cohort that cannot be opened,
// ENCODING_INVALID for a malformed header or schema.
func (p *Pulse) DescribeTemplate(ctx context.Context, name, cohort string) (*TemplateDescription, error) {
	tmpl, err := p.templates.Get(name)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var schema *encoding.Schema
	if cohort != "" {
		src, err := p.openGuideCohort(cohort, "describe template")
		if err != nil {
			return nil, err
		}
		schema = src.schema
		src.close()
		p.touchManaged(ctx, cohort)
	}
	return describeTemplate(name, tmpl, cohort, schema, descx.NewProseScrub(p.svc.InstanceSnapshot())), nil
}

// describeTemplate projects tmpl for the instance scrub, binding field
// variables to schema when it is non-nil. It never mutates tmpl (the
// store's shared copy).
func describeTemplate(name string, tmpl *template.Template, cohort string, schema *encoding.Schema, scrub descx.ProseScrub) *TemplateDescription {
	out := &TemplateDescription{
		Name:        name,
		Description: scrub.Text(tmpl.Description),
		Target:      tmpl.Target,
		Cohort:      cohort,
		Variables:   make([]*TemplateVariableDescription, 0, len(tmpl.Variables)),
	}
	for _, v := range tmpl.Variables {
		if v == nil {
			continue
		}
		d := &TemplateVariableDescription{
			Name:        v.Name,
			Type:        v.Type,
			Description: scrub.Text(v.Description),
			Required:    v.Required,
			Default:     scrubDefault(v.Default, scrub),
			Items:       v.Items,
			Class:       v.Class,
		}
		for _, val := range v.Values {
			if !scrub.Hides(val) {
				d.Values = append(d.Values, val)
			}
		}
		if schema != nil && v.BindsFields() {
			d.Fields = templateFieldOptions(schema, v.Class)
		}
		out.Variables = append(out.Variables, d)
	}
	return out
}

// scrubDefault drops a string default that IS a hidden token (an enum
// default naming a hidden operator); any other default is kept as the
// raw JSON the author wrote.
func scrubDefault(raw json.RawMessage, scrub descx.ProseScrub) json.RawMessage {
	if len(raw) == 0 || !scrub.Active() {
		return raw
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && scrub.Hides(s) {
		return nil
	}
	return raw
}

// templateFieldOptions lists schema's fields of class (every field when
// class is empty) in schema order, each dictionary capped at
// TemplateDictionaryLimit. Header-only: the schema block carries the
// dictionaries.
func templateFieldOptions(schema *encoding.Schema, class template.FieldClass) []TemplateFieldOption {
	var out []TemplateFieldOption
	for _, f := range schema.Fields {
		fc := templateFieldClassOf(f.Type)
		if class != "" && fc != class {
			continue
		}
		o := TemplateFieldOption{Name: f.Name, Type: f.Type.String(), Class: fc}
		if f.Type.HasDictionary() && f.Dictionary != nil {
			o.Dictionary = cappedDictionary(f.Dictionary.Values(), TemplateDictionaryLimit)
		}
		out = append(out, o)
	}
	return out
}

// cappedDictionary is values cut to limit entries, with the full size
// and the cut reported — Inspect's DictionaryInfo shape.
func cappedDictionary(values []string, limit int) *descriptor.DictionaryInfo {
	info := &descriptor.DictionaryInfo{TotalEntries: len(values), Values: slices.Clone(values)}
	if len(values) > limit {
		info.Truncated = true
		info.Values = info.Values[:limit]
	}
	return info
}

// templateFieldClassOf is the type class a field type belongs to, ""
// for a type in none (packed_bool, the vectors).
func templateFieldClassOf(ft encoding.FieldType) template.FieldClass {
	switch {
	case ft.IsNumeric() || ft == encoding.FieldTypeU4:
		return template.ClassNumeric
	case ft.IsCategorical():
		return template.ClassCategorical
	case ft == encoding.FieldTypeDate || ft == encoding.FieldTypeDateTime:
		return template.ClassDatetime
	case ft.IsSet():
		return template.ClassSet
	}
	return ""
}
