package descriptor

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/descriptor"
	"github.com/frankbardon/pulse/encoding"
	"github.com/frankbardon/pulse/types"
)

// suggestionCodeCases drives one request per suggestion kind and names
// the path and code predict must emit there. Every SuggestionCode*
// constant has a row (TestSuggestionCodes_EveryConstantExercised).
func suggestionCodeCases(t *testing.T) []struct {
	name   string
	schema *encoding.Schema
	req    *types.Request
	path   string
	code   string
} {
	t.Helper()
	dict := makeDictionary(t, "A", "B", "C")
	num := &encoding.Schema{Fields: []encoding.Field{
		{Name: "revenue", Type: encoding.FieldTypeF64, Description: "Total revenue in USD per row"},
		{Name: "ts", Type: encoding.FieldTypeDate, Description: "Event timestamp as epoch days"},
	}}
	return []struct {
		name   string
		schema *encoding.Schema
		req    *types.Request
		path   string
		code   string
	}{
		{"typo", num, &types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_AVERAGE, Field: "revenu"}}},
			"aggregations.0.field", descriptor.SuggestionCodeFieldTypo},
		{"categorical", &encoding.Schema{Fields: []encoding.Field{
			{Name: "grade", Type: encoding.FieldTypeCategoricalU8, Description: "Letter grade for the student", Dictionary: dict},
		}}, &types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_SUM, Field: "grade"}}},
			"aggregations.0.type", descriptor.SuggestionCodeCategoricalAggregation},
		{"decimal", &encoding.Schema{Fields: []encoding.Field{
			{Name: "amount", Type: encoding.FieldTypeDecimal128, Description: "Transaction amount in USD"},
		}}, &types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_MEDIAN, Field: "amount"}}},
			"aggregations.0.type", descriptor.SuggestionCodeDecimalAggregation},
		{"date_as_category", num, &types.Request{Groups: []*types.Group{{Type: types.GROUP_CATEGORY, Field: "ts"}}},
			"groups.0.type", descriptor.SuggestionCodeDateAsCategory},
		{"missing_order_by", num, &types.Request{Windows: []*types.Window{{Type: types.WIN_LAG, Field: "revenue"}}},
			"windows.0.order_by", descriptor.SuggestionCodeMissingOrderBy},
		{"missing_percentile", num, &types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_PERCENTILE, Field: "revenue"}}},
			"aggregations.0.params.percentile", descriptor.SuggestionCodeMissingPercentile},
		{"streamable_substitute", num, &types.Request{Aggregations: []*types.Aggregation{{Type: types.AGG_MEDIAN, Field: "revenue"}}},
			"aggregations.0.type", descriptor.SuggestionCodeStreamableSubstitute},
		{"no_streamable_peer", num, &types.Request{
			Aggregations: []*types.Aggregation{{Type: types.AGG_AVERAGE, Field: "revenue"}},
			Attributes:   []*types.Attribute{{Type: types.ATTR_PERCENTILE, Field: "revenue"}},
		}, "attributes.0.type", descriptor.SuggestionCodeNoStreamablePeer},
		{"no_streamable_peer_window", num, &types.Request{Windows: []*types.Window{{
			Type: types.WIN_LAG, Field: "revenue", OrderBy: []types.OrderKey{{Field: "ts"}},
		}}}, "windows.0.type", descriptor.SuggestionCodeNoStreamablePeer},
	}
}

// TestPredict_SuggestionCodes_PerKind: each suggestion kind carries its
// stable code at its path, and the JSON spells it under "code".
func TestPredict_SuggestionCodes_PerKind(t *testing.T) {
	t.Parallel()
	for _, c := range suggestionCodeCases(t) {
		t.Run(c.name, func(t *testing.T) {
			ss := runPredictForSuggestions(t, c.schema, c.req)
			var codes []string
			for _, s := range ss {
				if s.Code == "" {
					t.Errorf("suggestion at %v has no code: %+v", s.Path, s)
				}
				if strings.Join(s.Path, ".") == c.path {
					codes = append(codes, s.Code)
				}
			}
			found := false
			for _, got := range codes {
				found = found || got == c.code
			}
			if !found {
				t.Fatalf("codes at %s = %v, want %q among them (all: %+v)", c.path, codes, c.code, ss)
			}
			raw, err := json.Marshal(ss)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"code":"`+c.code+`"`) {
				t.Errorf("JSON lacks \"code\":%q: %s", c.code, raw)
			}
		})
	}
}

// TestSuggestionCodes_EveryConstantExercised: every SuggestionCode*
// constant in descriptor/predict.go is distinct, snake_case and driven
// by a PerKind row, so a new kind cannot ship untested.
func TestSuggestionCodes_EveryConstantExercised(t *testing.T) {
	t.Parallel()
	consts := suggestionCodeConstants(t)
	if len(consts) == 0 {
		t.Fatal("found no SuggestionCode* constants in descriptor/predict.go")
	}
	covered := map[string]bool{}
	for _, c := range suggestionCodeCases(t) {
		covered[c.code] = true
	}
	seen := map[string]string{}
	for name, val := range consts {
		if prev, dup := seen[val]; dup {
			t.Errorf("%s and %s share value %q", name, prev, val)
		}
		seen[val] = name
		if val == "" || strings.ToLower(val) != val || strings.ContainsAny(val, " -") {
			t.Errorf("%s = %q is not a snake_case identifier", name, val)
		}
		if !covered[val] {
			t.Errorf("%s (%q) has no row in suggestionCodeCases", name, val)
		}
	}
}

// suggestionCodeConstants parses descriptor/predict.go for the
// SuggestionCode* string constants (name → value).
func suggestionCodeConstants(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "descriptor", "predict.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if !strings.HasPrefix(n.Name, "SuggestionCode") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Errorf("%s is not a string literal", n.Name)
					continue
				}
				v, _ := strconv.Unquote(lit.Value)
				out[n.Name] = v
			}
		}
	}
	return out
}

// TestSuggestionLiterals_SetCode is the sweep: every descriptor.Suggestion
// composite literal in a non-test file of the module sets Code to a
// SuggestionCode* constant. A new suggestion site that omits it fails
// here, before any request reaches it.
func TestSuggestionLiterals_SetCode(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	var sites []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "testdata", "node_modules", "docs", ".planning":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(src), "Suggestion{") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return err
		}
		inDescriptor := filepath.Clean(filepath.Dir(path)) == filepath.Join(root, "descriptor")
		ast.Inspect(f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok || !isSuggestionType(cl.Type, inDescriptor) {
				return true
			}
			pos := fset.Position(cl.Pos()).String()
			sites = append(sites, pos)
			if !setsSuggestionCode(cl) {
				t.Errorf("%s: descriptor.Suggestion literal does not set Code to a descriptor.SuggestionCode* constant", pos)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(sites)
	if len(sites) < 8 {
		t.Fatalf("sweep found %d Suggestion literals, want >= 8 (the predict sources); walk broken? %v", len(sites), sites)
	}
}

func isSuggestionType(e ast.Expr, inDescriptor bool) bool {
	switch x := e.(type) {
	case *ast.SelectorExpr:
		pkg, ok := x.X.(*ast.Ident)
		return ok && pkg.Name == "descriptor" && x.Sel.Name == "Suggestion"
	case *ast.Ident:
		return inDescriptor && x.Name == "Suggestion"
	}
	return false
}

func setsSuggestionCode(cl *ast.CompositeLit) bool {
	for _, el := range cl.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if k, ok := kv.Key.(*ast.Ident); !ok || k.Name != "Code" {
			continue
		}
		switch v := kv.Value.(type) {
		case *ast.SelectorExpr:
			return strings.HasPrefix(v.Sel.Name, "SuggestionCode")
		case *ast.Ident:
			return strings.HasPrefix(v.Name, "SuggestionCode")
		}
		return false
	}
	return false
}
