package template

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/frankbardon/pulse/errors"
)

// The `$each` block: a render-time repeat of one array element per item
// of a list variable.
//
//	{"$each": "segments", "as": "seg", "body": {"type": "FILTER_INCLUDE", "field": {"$var": "seg"}}}
//
// sitting in an ARRAY-ELEMENT position expands, in the rendered array, to
// one rendered copy of `body` per item of the list variable `segments`, in
// list order. Inside `body` the binding `seg` is the current item: a
// whole-value {"$var": "seg"} marker splices it type-preserving and a
// `{{seg}}` token interpolates its text, exactly like a scalar variable.
// An empty list yields zero elements. An optional `$when` on the block
// drops the whole expansion when its variable is unresolved, as on any
// other object; without one, an unresolved list is
// PULSE_TEMPLATE_UNRESOLVED (optionality is spelled `$when`, always).
//
// The rules below are shared by the declaration scan (bodyScan) and the
// render walk, so the two can never disagree about what a block is:
//
//   - `$each` is reserved: any object carrying the key IS a block, and a
//     block anywhere but an array element — an object value, the root
//     body, a block's own `body` — is PULSE_TEMPLATE_INVALID (an object
//     position cannot take N values).
//   - The block holds exactly `$each`, `as`, `body` and optionally `$when`;
//     any other key is PULSE_TEMPLATE_INVALID.
//   - `$each` names a DECLARED variable of type `list`; `as` is a
//     non-empty literal name (never template syntax); `body` is any JSON
//     value but null (a null would decode to a nil operator slot).
//   - `as` sharing a name with a declared variable, an enclosing
//     for_each / sweep axis or an enclosing `$each` binding — or a
//     for_each / sweep axis inside the body sharing the binding's name —
//     is PULSE_TEMPLATE_AXIS_COLLISION: the placeholder would be ambiguous.
//   - A `{{binding}}` token in an expression slot is
//     PULSE_TEMPLATE_EXPR_SPLICE, like a variable's or an axis's.
//   - One render expands at most MaxEachElements elements across every
//     block, nested ones included; past it, PULSE_TEMPLATE_EACH_LIMIT.
const (
	eachKey     = "$each"
	eachAsKey   = "as"
	eachBodyKey = "body"
)

// MaxEachElements caps the elements one render may produce across every
// `$each` block, nested expansions counted per outer item (a 100-item
// list inside a 100-item list is 10,100 elements). It is a fixed package
// constant, not an instance limit: the package imports no limits (its
// import ceiling), and the cap exists to stop a runaway cross product
// from building an unbounded request before any request limit can see
// it. The request's own limits still apply to what the render produces.
const MaxEachElements = 10_000

// eachAllowedKeys is the closed key set of a `$each` block.
var eachAllowedKeys = map[string]struct{}{eachKey: {}, eachAsKey: {}, eachBodyKey: {}, guardKey: {}}

// eachBlock is a parsed `$each` block.
type eachBlock struct {
	// list is the list variable the block repeats over.
	list string
	// as is the binding name, and asPath the body path of its key.
	as, asPath string
	// body is the element template, and bodyPath its body path.
	body     any
	bodyPath string
}

// isEach reports whether obj is a `$each` block — any object carrying
// the reserved key.
func isEach(obj map[string]any) bool {
	_, ok := obj[eachKey]
	return ok
}

// parseEach reads and checks the `$each` block obj at path against the
// template's declarations: its shape, its list variable, and its binding
// name. Scope collisions are checkScope's job.
func parseEach(t *Template, obj map[string]any, path string) (eachBlock, error) {
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if _, ok := eachAllowedKeys[key]; !ok {
			return eachBlock{}, invalidAt(t, childPath(path, key), "", "template body at "+path+
				" carries a "+strconv.Quote(eachKey)+" block with the unrecognised key "+strconv.Quote(key)+
				"; a block holds only "+strconv.Quote(eachKey)+", "+strconv.Quote(eachAsKey)+", "+
				strconv.Quote(eachBodyKey)+" and an optional "+strconv.Quote(guardKey))
		}
	}
	list, ok := obj[eachKey].(string)
	if list = strings.TrimSpace(list); !ok || list == "" {
		return eachBlock{}, invalidAt(t, path, "", "template body at "+path+" carries a "+
			strconv.Quote(eachKey)+" whose value is "+observedKind(obj[eachKey])+
			"; it must be a non-empty JSON string naming a declared list variable")
	}
	v, declared := t.Variable(list)
	if !declared {
		return eachBlock{}, undeclaredRef(t, list, path, subjectEach)
	}
	if v.Type != VarList {
		return eachBlock{}, invalidAt(t, path, list, "template body at "+path+": "+string(subjectEach)+
			" names variable "+strconv.Quote(list)+", which is declared "+strconv.Quote(v.Type.String())+
			"; a block repeats over a variable declared \"list\"")
	}
	asPath := childPath(path, eachAsKey)
	as, ok := obj[eachAsKey].(string)
	as = strings.TrimSpace(as)
	switch {
	case !ok || as == "":
		return eachBlock{}, invalidAt(t, asPath, "", "template body at "+path+" carries a "+
			strconv.Quote(eachKey)+" block whose "+strconv.Quote(eachAsKey)+" is "+observedKindOrAbsent(obj, eachAsKey)+
			"; it must be a non-empty JSON string naming the item binding")
	case strings.Contains(as, interpOpen):
		return eachBlock{}, invalidAt(t, asPath, "", "template body at "+path+" spells a "+
			strconv.Quote(eachKey)+" binding name with template syntax; the binding name must be literal, "+
			"because it decides which placeholders in the body name the item")
	}
	body, present := obj[eachBodyKey]
	if !present || body == nil {
		return eachBlock{}, invalidAt(t, childPath(path, eachBodyKey), "", "template body at "+path+
			" carries a "+strconv.Quote(eachKey)+" block whose "+strconv.Quote(eachBodyKey)+
			" is "+observedKindOrAbsent(obj, eachBodyKey)+"; it must be the JSON value each item renders to — "+
			"a null element would decode to a nil slot")
	}
	return eachBlock{list: list, as: as, asPath: asPath, body: body, bodyPath: childPath(path, eachBodyKey)}, nil
}

// observedKindOrAbsent names obj[key]'s JSON kind, or "absent".
func observedKindOrAbsent(obj map[string]any, key string) string {
	v, ok := obj[key]
	switch {
	case !ok:
		return "absent"
	case v == nil:
		return "null"
	}
	return observedKind(v)
}

// eachOutsideArray is the fault for a `$each` block in any position but
// an array element.
func eachOutsideArray(t *Template, path string) error {
	return invalidAt(t, path, "", "template body at "+path+" carries a "+strconv.Quote(eachKey)+
		" block outside an array; a block expands to one element per list item, so it may only "+
		"stand as an element of a JSON array (to repeat a whole array, write the block as its only element)")
}

// bindings is the `$each` binding scope in force at a body node: binding
// name to the current item. The declaration scan binds names to nil (it
// resolves nothing). The zero value (nil) is the empty scope.
type bindings map[string]any

// has reports whether name is an enclosing `$each` binding.
func (b bindings) has(name string) bool {
	_, ok := b[name]
	return ok
}

// with returns the scope extended by one binding; b is never mutated.
func (b bindings) with(name string, item any) bindings {
	out := make(bindings, len(b)+1)
	maps.Copy(out, b)
	out[name] = item
	return out
}

// checkScope is the collision rule both walks apply to a new scope name —
// a `$each` binding, or a for_each / sweep axis — before descending: the
// name may not be a declared variable, nor (for a binding) an enclosing
// axis, nor an enclosing binding.
func checkScope(t *Template, a itemAxis, declared func(string) bool, axes axisScope, binds bindings) error {
	switch {
	case declared(a.name):
		return axisCollision(t, a)
	case binds.has(a.name):
		return scopeShadow(t, a, "an enclosing "+strconv.Quote(eachKey)+" binding")
	case a.owner == eachKey && axes.has(a.name):
		return scopeShadow(t, a, "an enclosing for_each or sweep axis")
	}
	return nil
}

// scopeShadow is the collision fault for a scope name sharing its name
// with another scope name in force: inside the inner scope a placeholder
// would be ambiguous.
func scopeShadow(t *Template, a itemAxis, other string) error {
	return errors.NewCodedErrorWithDetails(errors.PULSE_TEMPLATE_AXIS_COLLISION,
		"template body at "+a.path+" declares the "+a.owner+" name "+strconv.Quote(a.name)+
			", which is also "+other+"; inside its scope `{{"+a.name+"}}` and {\""+markerKey+
			"\": \""+a.name+"\"} would be ambiguous — rename one of them",
		renderDetails(t, a.name, a.path))
}

// eachLimit is the fault for a render whose `$each` expansions would pass
// MaxEachElements.
func eachLimit(t *Template, list, path string, elements int) error {
	details := renderDetails(t, list, path)
	details["limit"] = MaxEachElements
	details["elements"] = elements
	return errors.NewCodedErrorWithDetails(errors.PULSE_TEMPLATE_EACH_LIMIT,
		"template body at "+path+": expanding "+string(subjectEach)+" over variable "+strconv.Quote(list)+
			" would bring this render's `$each` elements to "+strconv.Itoa(elements)+
			", past the cap of "+strconv.Itoa(MaxEachElements)+"; supply a shorter list, or avoid nesting "+
			"blocks into a cross product (a list variable spliced whole with a $var marker is not capped)",
		details)
}
