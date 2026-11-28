package apigolden

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// stabilityPath is the repo-root stability policy, relative to this
// package directory.
var stabilityPath = filepath.Join("..", "..", "STABILITY.md")

// stabilityRow returns the cells of the STABILITY.md "Covered" table row
// whose first cell is name.
func stabilityRow(t *testing.T, doc []byte, name string) string {
	t.Helper()
	prefix := "| " + name + " |"
	sc := bufio.NewScanner(bytes.NewReader(doc))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("STABILITY.md has no %q row in its Covered table", name)
	return ""
}

var backticked = regexp.MustCompile("`([^`]+)`")

// stabilityPackages parses the package list of the STABILITY.md "Go API"
// row: the backticked names between "these packages:" and the sentence's
// end, each spelled as the golden spells a package ("pulse" for the root,
// "pulse/<path>" for the rest).
func stabilityPackages(t *testing.T, doc []byte) []string {
	t.Helper()
	row := stabilityRow(t, doc, "Go API")
	const lead = "these packages:"
	i := strings.Index(row, lead)
	if i < 0 {
		t.Fatalf("STABILITY.md Go API row lost its %q lead: %s", lead, row)
	}
	list := row[i+len(lead):]
	if j := strings.Index(list, ". "); j >= 0 {
		list = list[:j]
	}
	var out []string
	for _, m := range backticked.FindAllStringSubmatch(list, -1) {
		name := m[1]
		if name == modulePath {
			out = append(out, "pulse")
			continue
		}
		out = append(out, "pulse/"+name)
	}
	sort.Strings(out)
	return out
}

// goldenPackages lists the packages the public-API golden renders, from
// its "<path>: package <name>" lines.
func goldenPackages(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", goldenName))
	if err != nil {
		t.Fatalf("reading golden: %v", err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		path, rest, ok := strings.Cut(line, ": package ")
		if ok && !strings.Contains(rest, " ") {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// TestStabilityPackageListMatchesGolden holds the STABILITY.md "Go API"
// row to the public-API golden: every package the golden freezes is
// promised, and nothing else is. A new public package (or one moved under
// internal/) regenerates the golden and must edit the policy in the same
// change.
func TestStabilityPackageListMatchesGolden(t *testing.T) {
	t.Parallel()

	doc, err := os.ReadFile(stabilityPath)
	if err != nil {
		t.Fatalf("reading STABILITY.md: %v", err)
	}
	got := stabilityPackages(t, doc)
	want := goldenPackages(t)
	if len(want) < 10 {
		t.Fatalf("golden lists only %d packages; its parse is broken", len(want))
	}
	inGot := map[string]bool{}
	for _, p := range got {
		if inGot[p] {
			t.Errorf("STABILITY.md lists %s twice", p)
		}
		inGot[p] = true
	}
	inWant := map[string]bool{}
	for _, p := range want {
		inWant[p] = true
		if !inGot[p] {
			t.Errorf("public package %s (in %s) is missing from the STABILITY.md Go API row", p, goldenName)
		}
	}
	for _, p := range got {
		if !inWant[p] {
			t.Errorf("STABILITY.md promises %s, which the public-API golden does not render", p)
		}
	}
}

// TestStabilityGoVersionMatchesGoMod holds the "Supported Go versions"
// row to the version go.mod names on its go line.
func TestStabilityGoVersionMatchesGoMod(t *testing.T) {
	t.Parallel()

	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("reading go.mod: %v", err)
	}
	var goLine string
	for _, line := range strings.Split(string(mod), "\n") {
		if strings.HasPrefix(line, "go ") {
			goLine = strings.TrimSpace(line)
			break
		}
	}
	if goLine == "" {
		t.Fatal("go.mod has no go line")
	}
	doc, err := os.ReadFile(stabilityPath)
	if err != nil {
		t.Fatalf("reading STABILITY.md: %v", err)
	}
	row := stabilityRow(t, doc, "Supported Go versions")
	if !strings.Contains(row, "`"+goLine+"`") {
		t.Errorf("STABILITY.md Supported Go versions row does not name go.mod's %q: %s", goLine, row)
	}
}

// TestReadmeLinksStability holds the README's link to the policy.
func TestReadmeLinksStability(t *testing.T) {
	t.Parallel()

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("reading README.md: %v", err)
	}
	if !bytes.Contains(readme, []byte("](STABILITY.md)")) {
		t.Error("README.md does not link to STABILITY.md")
	}
}
