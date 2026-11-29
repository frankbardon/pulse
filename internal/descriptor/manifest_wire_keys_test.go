package descriptor

import (
	"reflect"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/internal/overlayhost"
	"github.com/frankbardon/pulse/types"
)

// wireTagSet returns the wire keys (JSON tag names) of struct type t's
// fields.
func wireTagSet(t reflect.Type) map[string]bool {
	out := make(map[string]bool, t.NumField())
	for i := range t.NumField() {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if tag != "" && tag != "-" {
			out[tag] = true
		}
	}
	return out
}

// TestManifestTestRequiresAreWireKeys: every manifest tests[].requires
// and post_tests[].requires value is a types.Test JSON tag, so an agent
// copies it into a request verbatim (#783).
func TestManifestTestRequiresAreWireKeys(t *testing.T) {
	t.Parallel()

	tags := wireTagSet(reflect.TypeOf(types.Test{}))
	m := BuildManifestForInstance(nil)
	entries := append(append([]descriptor.TestMeta{}, m.Tests...), m.PostTests...)
	seen := 0
	for _, x := range entries {
		for _, r := range x.Requires {
			seen++
			if !tags[r] {
				t.Errorf("%s requires %q, which is not a types.Test JSON tag", x.Name, r)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no tests[].requires values in the manifest; the gate checks nothing")
	}
}

// TestManifestRefKindsAreWireKeys: every overlays[].ref_kinds value on
// the manifest (top-level, the ProcessChain capability and
// extensions.overlays) is a types.OverlayRef JSON tag — the arm key a
// request writes under `ref` (#794). The instance registers an
// extension overlay declaring a margin Ref so the extensions surface
// carries a value to check.
func TestManifestRefKindsAreWireKeys(t *testing.T) {
	t.Parallel()

	tags := wireTagSet(reflect.TypeOf(types.OverlayRef{}))
	const extKind = "OVERLAY_ACME_SHARE"
	inst := UnscopedInstanceSnapshot(&ExtensionsSnapshot{
		Overlays: []descriptor.OperatorMeta{{Name: extKind, Namespace: "ACME", Description: "test extension overlay"}},
		OverlayDetails: map[string]overlayhost.ExtensionDecl{
			extKind: {Kind: extKind, HostShapes: []types.OverlayShape{types.OverlayShapeMatrix},
				Shapes: []types.OverlayShape{types.OverlayShapeMatrix}, Scopes: []types.OverlayScope{types.OverlayScopeCell},
				Refs: []string{overlayhost.RefNone, overlayhost.RefMargin}},
		},
	})
	m := BuildManifestForInstance(inst)
	caps := append([]descriptor.OverlayCapability{}, m.Overlays...)
	if m.ProcessChain != nil {
		caps = append(caps, m.ProcessChain.Overlays...)
	}
	caps = append(caps, m.Extensions.Overlays...)
	seen, extSeen := 0, 0
	for _, c := range caps {
		for _, r := range c.RefKinds {
			seen++
			if c.Kind == extKind {
				extSeen++
			}
			if !tags[r] {
				t.Errorf("%s ref_kinds %q is not a types.OverlayRef JSON tag", c.Kind, r)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no overlays[].ref_kinds values in the manifest; the gate checks nothing")
	}
	if extSeen == 0 {
		t.Fatalf("extensions.overlays carries no ref_kinds for %s; the extensions surface is unchecked", extKind)
	}
}
