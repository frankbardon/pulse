package pulse

import (
	"testing"

	"github.com/frankbardon/pulse/internal/template"
)

// rootTemplateTargets is every root TemplateTarget constant. A new internal
// target without a root spelling fails TestTemplateConstants_RootSetComplete.
var rootTemplateTargets = map[TemplateTarget]template.Target{
	TemplateTargetRequest:  template.TargetRequest,
	TemplateTargetComposed: template.TargetComposed,
	TemplateTargetChain:    template.TargetChain,
	TemplateTargetFacet:    template.TargetFacet,
	TemplateTargetSample:   template.TargetSample,
}

// rootTemplateVarTypes is every root TemplateVarType constant.
var rootTemplateVarTypes = map[TemplateVarType]template.VarType{
	TemplateVarString:  template.VarString,
	TemplateVarNumber:  template.VarNumber,
	TemplateVarInteger: template.VarInteger,
	TemplateVarBoolean: template.VarBoolean,
	TemplateVarField:   template.VarField,
	TemplateVarEnum:    template.VarEnum,
	TemplateVarList:    template.VarList,
	TemplateVarDate:    template.VarDate,
	TemplateVarPeriod:  template.VarPeriod,
}

// rootTemplateFieldClasses is every root TemplateFieldClass constant.
var rootTemplateFieldClasses = map[TemplateFieldClass]template.FieldClass{
	TemplateFieldClassNumeric:     template.ClassNumeric,
	TemplateFieldClassCategorical: template.ClassCategorical,
	TemplateFieldClassDatetime:    template.ClassDatetime,
	TemplateFieldClassSet:         template.ClassSet,
}

func TestTemplateConstants_EqualInternal(t *testing.T) {
	t.Parallel()

	for root, internal := range rootTemplateTargets {
		if root != internal {
			t.Errorf("root target %q != internal %q", root, internal)
		}
		if !root.Valid() {
			t.Errorf("root target %q is not Valid()", root)
		}
	}
	for root, internal := range rootTemplateVarTypes {
		if root != internal {
			t.Errorf("root var type %q != internal %q", root, internal)
		}
		if !root.Valid() {
			t.Errorf("root var type %q is not Valid()", root)
		}
	}
	for root, internal := range rootTemplateFieldClasses {
		if root != internal || !root.Valid() {
			t.Errorf("root field class %q != internal %q (or not Valid)", root, internal)
		}
	}
}

func TestTemplateConstants_RootSetComplete(t *testing.T) {
	t.Parallel()

	targets := template.AllTargets()
	if len(targets) != len(rootTemplateTargets) {
		t.Errorf("internal has %d targets, root spells %d", len(targets), len(rootTemplateTargets))
	}
	for _, it := range targets {
		if _, ok := rootTemplateTargets[it]; !ok {
			t.Errorf("internal target %q has no root TemplateTarget* constant", it)
		}
	}
	varTypes := template.AllVarTypes()
	if len(varTypes) != len(rootTemplateVarTypes) {
		t.Errorf("internal has %d var types, root spells %d", len(varTypes), len(rootTemplateVarTypes))
	}
	for _, iv := range varTypes {
		if _, ok := rootTemplateVarTypes[iv]; !ok {
			t.Errorf("internal var type %q has no root TemplateVar* constant", iv)
		}
	}
	classes := template.AllFieldClasses()
	if len(classes) != len(rootTemplateFieldClasses) {
		t.Errorf("internal has %d field classes, root spells %d", len(classes), len(rootTemplateFieldClasses))
	}
	for _, c := range classes {
		if _, ok := rootTemplateFieldClasses[c]; !ok {
			t.Errorf("internal field class %q has no root TemplateFieldClass* constant", c)
		}
	}
}
