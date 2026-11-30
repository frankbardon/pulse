package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The release's provenance (release.yml `attest`), its one build path
// (release-build.yml, shared by the tag and the snapshot) and the
// snapshot that can never publish (release-snapshot.yml). Line-shape
// checks, like the vulncheck gate in release_test.go.

const (
	releaseBuildWorkflow    = ".github/workflows/release-build.yml"
	releaseSnapshotWorkflow = ".github/workflows/release-snapshot.yml"
	releaseDistScript       = "scripts/release-dist.sh"
)

var (
	distTargetsRe    = regexp.MustCompile(`(?m)^ALL_TARGETS="([^"]+)"`)
	distSBOMSuffixRe = regexp.MustCompile(`(?m)^SBOM_SUFFIX="([^"]+)"`)
	oidcScopeRe      = regexp.MustCompile(`(?m)^      (id-token|attestations):\s*write\s*$`)
	anyWriteRe       = regexp.MustCompile(`(?m)^\s+[a-z-]+:\s*write\s*$|write-all`)
	syftPinRe        = regexp.MustCompile(`(?m)^\s+syft-version:\s*v[0-9]+\.[0-9]+\.[0-9]+\s*$`)
)

// distAssets reads the release targets and the SBOM suffix from
// release-dist.sh and returns each target's archive-name tail
// (`_linux_amd64.tar.gz`, `_windows_arm64.zip`).
func distAssets(script string) (tails []string, sbomSuffix string, err error) {
	m := distTargetsRe.FindStringSubmatch(script)
	if m == nil {
		return nil, "", fmt.Errorf("%s: no ALL_TARGETS line", releaseDistScript)
	}
	s := distSBOMSuffixRe.FindStringSubmatch(script)
	if s == nil {
		return nil, "", fmt.Errorf("%s: no SBOM_SUFFIX line", releaseDistScript)
	}
	for _, t := range strings.Fields(m[1]) {
		goos, goarch, _ := strings.Cut(t, "/")
		ext := "tar.gz"
		if goos == "windows" {
			ext = "zip"
		}
		tails = append(tails, "_"+goos+"_"+goarch+"."+ext)
	}
	return tails, s[1], nil
}

// withValue returns the value of a step's `with:` key k on line l, if l
// is that key.
func withValue(l, k string) (string, bool) {
	v, ok := strings.CutPrefix(strings.TrimSpace(l), k+":")
	return strings.TrimSpace(v), ok
}

// releaseAttestProblems: the jobs that attest are exactly the jobs with
// an OIDC scope (id-token, attestations), and none of them can write
// contents; one signs build provenance over every archive and
// checksums.txt; every archive gets an SBOM attestation whose predicate
// is that archive's SBOM; nothing softens an attestation step; and every
// publishing (`contents: write`) job needs every attesting job to have
// succeeded, so a failed attestation blocks the release. An attesting job
// that itself needs the publisher (the image, pushed after the release)
// is exempt from that last rule.
func releaseAttestProblems(src string, tails []string, sbomSuffix string) []string {
	jobs := parseJobs(src)
	var probs []string
	var attesters []wfJob
	for _, j := range jobs {
		attests := strings.Contains(j.body(), "uses: actions/attest")
		oidc := oidcScopeRe.FindAllStringSubmatch(j.body(), -1)
		switch {
		case attests:
			attesters = append(attesters, j)
			if len(oidc) != 2 {
				probs = append(probs, releaseWorkflow+": "+j.name+" attests but does not grant both `id-token: write` and `attestations: write`")
			}
			if writeContentsRe.MatchString(j.body()) {
				probs = append(probs, releaseWorkflow+": "+j.name+" attests and can write contents; keep the OIDC token out of the publishing job")
			}
			if j.anyKey("continue-on-error") {
				probs = append(probs, releaseWorkflow+": "+j.name+" has `continue-on-error`; a failed attestation must block the release")
			}
		case len(oidc) > 0:
			probs = append(probs, releaseWorkflow+": "+j.name+" grants "+oidc[0][1]+": write but attests nothing (least privilege)")
		}
	}
	if len(attesters) == 0 {
		return append(probs, releaseWorkflow+": no job uses actions/attest; the release assets carry no provenance")
	}

	provenance := false
	sboms := map[string]bool{}
	for _, j := range attesters {
		b := j.body()
		if strings.Contains(b, "uses: actions/attest-build-provenance@") &&
			strings.Contains(b, "dist/pulse_*.tar.gz") && strings.Contains(b, "dist/pulse_*.zip") &&
			strings.Contains(b, "dist/checksums.txt") {
			provenance = true
		}
		subject := ""
		for _, l := range j.lines {
			if v, ok := withValue(l, "subject-path"); ok {
				subject = v
				continue
			}
			if v, ok := withValue(l, "sbom-path"); ok {
				if subject == "" || v != subject+sbomSuffix {
					probs = append(probs, releaseWorkflow+": "+j.name+": sbom-path "+v+" is not the SBOM of its step's subject-path "+subject)
				}
				sboms[subject] = true
			}
			if strings.HasPrefix(strings.TrimSpace(l), "- ") {
				subject = ""
			}
		}
	}
	if !provenance {
		probs = append(probs, releaseWorkflow+": no actions/attest-build-provenance step over dist/pulse_*.tar.gz, dist/pulse_*.zip and dist/checksums.txt")
	}
	for _, tail := range tails {
		found := false
		for s := range sboms {
			if strings.HasSuffix(s, tail) {
				found = true
			}
		}
		if !found {
			probs = append(probs, releaseWorkflow+": no SBOM attestation for the "+tail+" archive")
		}
	}

	for _, j := range jobs {
		if !writeContentsRe.MatchString(j.body()) {
			continue
		}
		cond, _ := j.key("if")
		for _, a := range attesters {
			if slices.Contains(a.needs(), j.name) {
				continue // attests what this job published (the image)
			}
			if !slices.Contains(j.needs(), a.name) {
				probs = append(probs, releaseWorkflow+": "+j.name+" publishes but does not need "+a.name+"; a failed attestation would not block it")
			} else if !strings.Contains(cond, "needs."+a.name+".result == 'success'") {
				probs = append(probs, releaseWorkflow+": "+j.name+" needs "+a.name+" but its `if:` does not require `needs."+a.name+".result == 'success'`")
			}
		}
	}
	return probs
}

// onTriggers lists the keys of a workflow's top-level `on:` block.
func onTriggers(src string) []string {
	var out []string
	in := false
	for _, raw := range strings.Split(src, "\n") {
		line := stripComment(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			in = strings.TrimSpace(line) == "on:"
			if v, ok := strings.CutPrefix(line, "on:"); ok && strings.TrimSpace(v) != "" {
				out = append(out, strings.Trim(strings.TrimSpace(v), "[]"))
			}
			continue
		}
		if in && strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
			out = append(out, strings.TrimSuffix(strings.TrimSpace(line), ":"))
		}
	}
	return out
}

// stripComments drops every `#` comment, so prose may name what the
// code must not do.
func stripComments(src string) string {
	var b strings.Builder
	for _, l := range strings.Split(src, "\n") {
		b.WriteString(stripComment(l))
		b.WriteByte('\n')
	}
	return b.String()
}

// publishVerbs are the spellings of a publish, an attestation, a
// registry login or push, or a secret: none may appear in the snapshot
// or the shared build workflow.
var publishVerbs = []string{
	"gh release", "actions/attest", "docker/login-action", "--push", "push=true", "push: true",
	"secrets.", "secrets:", "id-token", "packages:",
}

// releaseSnapshotProblems: the snapshot runs only on a dispatch, refuses
// a tag ref, and builds through release-build.yml, the build path
// release.yml calls too; neither it nor that workflow grants any write
// scope or carries a publish verb, so neither can create a release,
// upload an asset, attest or push.
func releaseSnapshotProblems(snapshot, build, release string) []string {
	var probs []string
	if got := onTriggers(snapshot); !slices.Equal(got, []string{"workflow_dispatch"}) {
		probs = append(probs, fmt.Sprintf("%s: triggers %q, want only workflow_dispatch", releaseSnapshotWorkflow, got))
	}
	if got := onTriggers(build); !slices.Equal(got, []string{"workflow_call"}) {
		probs = append(probs, fmt.Sprintf("%s: triggers %q, want only workflow_call", releaseBuildWorkflow, got))
	}
	for _, f := range []struct{ name, src string }{{releaseSnapshotWorkflow, snapshot}, {releaseBuildWorkflow, build}} {
		code := stripComments(f.src)
		if m := anyWriteRe.FindString(code); m != "" {
			probs = append(probs, f.name+": grants a write scope ("+strings.TrimSpace(m)+"); a snapshot must not be able to publish")
		}
		for _, v := range publishVerbs {
			if strings.Contains(code, v) {
				probs = append(probs, f.name+": carries `"+v+"`; a snapshot must not publish, attest or push")
			}
		}
	}
	const uses = "uses: ./.github/workflows/release-build.yml"
	if !strings.Contains(stripComments(snapshot), uses) {
		probs = append(probs, releaseSnapshotWorkflow+": does not build through release-build.yml")
	}
	if !strings.Contains(stripComments(release), uses) {
		probs = append(probs, releaseWorkflow+": does not build through release-build.yml, so the snapshot does not prove the tag's build")
	}
	if !strings.Contains(stripComments(snapshot), `"$GITHUB_REF_TYPE" = tag`) {
		probs = append(probs, releaseSnapshotWorkflow+": no guard refusing a tag ref")
	}
	code := stripComments(build)
	for _, want := range []string{"--checksums-only", "--sbom-only"} {
		if !strings.Contains(code, "release-dist.sh "+want) {
			probs = append(probs, releaseBuildWorkflow+": does not run release-dist.sh "+want)
		}
	}
	return probs
}

// releaseSBOMPinProblems: the SBOM tool is installed at one exact
// version, never latest.
func releaseSBOMPinProblems(build string) []string {
	code := stripComments(build)
	var probs []string
	if !strings.Contains(code, "uses: anchore/sbom-action/download-syft@v") {
		probs = append(probs, releaseBuildWorkflow+": does not install syft with anchore/sbom-action/download-syft")
	}
	if !syftPinRe.MatchString(code) {
		probs = append(probs, releaseBuildWorkflow+": syft-version is not pinned to an exact vX.Y.Z")
	}
	return probs
}

var releaseTails = []string{"_linux_amd64.tar.gz", "_windows_arm64.zip"}

const attestFixture = `name: Release
jobs:
  vulncheck:
    steps:
      - run: make vulncheck
  dist:
    needs: [vulncheck]
    uses: ./.github/workflows/release-build.yml
  attest:
    needs: [dist, vulncheck]
    if: ${{ needs.dist.result == 'success' && needs.vulncheck.result == 'success' }}
    permissions:
      contents: read
      id-token: write
      attestations: write
    steps:
      - uses: actions/attest-build-provenance@v4
        with:
          subject-path: |
            dist/pulse_*.tar.gz
            dist/pulse_*.zip
            dist/checksums.txt
      - name: SBOM linux
        uses: actions/attest@v4
        with:
          subject-path: dist/pulse_v_linux_amd64.tar.gz
          sbom-path: dist/pulse_v_linux_amd64.tar.gz.spdx.json
      - name: SBOM windows
        uses: actions/attest@v4
        with:
          subject-path: dist/pulse_v_windows_arm64.zip
          sbom-path: dist/pulse_v_windows_arm64.zip.spdx.json
  release:
    needs: [attest, vulncheck]
    if: ${{ needs.attest.result == 'success' && needs.vulncheck.result == 'success' }}
    permissions:
      contents: write
    steps:
      - run: gh release create
`

func TestReleaseAttestProblems_Fixture(t *testing.T) {
	t.Parallel()
	if probs := releaseAttestProblems(attestFixture, releaseTails, ".spdx.json"); len(probs) > 0 {
		t.Fatalf("good fixture: %v", probs)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"no id-token":       {"      id-token: write\n", "", "does not grant both"},
		"oidc elsewhere":    {"      contents: write\n", "      contents: write\n      id-token: write\n", "release grants id-token: write but attests nothing"},
		"attest publishes":  {"      contents: read\n      id-token: write\n", "      contents: write\n      id-token: write\n", "attest attests and can write contents"},
		"soft attest":       {"      - name: SBOM linux\n", "      - name: SBOM linux\n        continue-on-error: true\n", "continue-on-error"},
		"no checksums":      {"            dist/checksums.txt\n", "", "no actions/attest-build-provenance step"},
		"sbom missing":      {"          sbom-path: dist/pulse_v_windows_arm64.zip.spdx.json\n", "", "no SBOM attestation for the _windows_arm64.zip archive"},
		"sbom mismatched":   {"sbom-path: dist/pulse_v_linux_amd64.tar.gz.spdx.json", "sbom-path: dist/pulse_v_windows_arm64.zip.spdx.json", "is not the SBOM of its step's subject-path dist/pulse_v_linux_amd64.tar.gz"},
		"publish unblocked": {"    needs: [attest, vulncheck]\n", "    needs: [vulncheck]\n", "release publishes but does not need attest"},
		"publish ignores":   {"if: ${{ needs.attest.result == 'success' && ", "if: ${{ ", "release needs attest but its `if:`"},
		"no attest":         {"uses: actions/attest", "uses: actions/sign", "no job uses actions/attest"},
	} {
		src := strings.ReplaceAll(attestFixture, c.old, c.new)
		if src == attestFixture {
			t.Fatalf("%s: mutation did not apply", name)
		}
		probs := releaseAttestProblems(src, releaseTails, ".spdx.json")
		if !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
}

const snapshotFixture = `name: Release snapshot
# a comment may say gh release or --push
on:
  workflow_dispatch:
permissions:
  contents: read
jobs:
  version:
    steps:
      - run: |
          if [ "$GITHUB_REF_TYPE" = tag ]; then exit 1; fi
  build:
    permissions:
      contents: read
    uses: ./.github/workflows/release-build.yml
`

const buildFixture = `name: Release build
on:
  workflow_call:
    inputs:
      version:
        type: string
permissions:
  contents: read
jobs:
  assemble:
    permissions:
      contents: read
    steps:
      - run: ./scripts/release-dist.sh --checksums-only "$VERSION" dist
      - uses: anchore/sbom-action/download-syft@v0
        with:
          syft-version: v1.57.2
      - run: ./scripts/release-dist.sh --sbom-only "$VERSION" dist
`

const releaseUsesFixture = "jobs:\n  dist:\n    uses: ./.github/workflows/release-build.yml\n"

func TestReleaseSnapshotProblems_Fixture(t *testing.T) {
	t.Parallel()
	if probs := releaseSnapshotProblems(snapshotFixture, buildFixture, releaseUsesFixture); len(probs) > 0 {
		t.Fatalf("good fixture: %v", probs)
	}
	type mut struct{ old, new, want string }
	snap := map[string]mut{
		"tag trigger":   {"on:\n  workflow_dispatch:\n", "on:\n  workflow_dispatch:\n  push:\n    tags: ['v*']\n", "want only workflow_dispatch"},
		"write scope":   {"      contents: read\n", "      contents: write\n", "grants a write scope (contents: write)"},
		"write-all":     {"permissions:\n  contents: read\n", "permissions: write-all\n", "grants a write scope (write-all)"},
		"releases":      {"      - run: |\n", "      - run: gh release upload v dist/*\n      - run: |\n", "carries `gh release`"},
		"attests":       {"  build:\n", "  sign:\n    steps:\n      - uses: actions/attest@v4\n  build:\n", "carries `actions/attest`"},
		"pushes":        {"  build:\n", "  image:\n    steps:\n      - run: docker buildx build --push .\n  build:\n", "carries `--push`"},
		"own build":     {"    uses: ./.github/workflows/release-build.yml\n", "    steps:\n      - run: make dist\n", "does not build through release-build.yml"},
		"no tag guard":  {`"$GITHUB_REF_TYPE" = tag`, `"$GITHUB_REF_TYPE" = branch`, "no guard refusing a tag ref"},
		"id-token read": {"      contents: read\n    uses:", "      contents: read\n      id-token: read\n    uses:", "carries `id-token`"},
	}
	for name, c := range snap {
		src := strings.ReplaceAll(snapshotFixture, c.old, c.new)
		if src == snapshotFixture {
			t.Fatalf("%s: mutation did not apply", name)
		}
		probs := releaseSnapshotProblems(src, buildFixture, releaseUsesFixture)
		if !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("snapshot %s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
	build := map[string]mut{
		"dispatchable": {"on:\n  workflow_call:\n", "on:\n  workflow_dispatch:\n  workflow_call:\n", "want only workflow_call"},
		"write scope":  {"      contents: read\n", "      contents: write\n", "release-build.yml: grants a write scope"},
		"no sboms":     {"--sbom-only", "--no-checksums", "does not run release-dist.sh --sbom-only"},
	}
	for name, c := range build {
		src := strings.ReplaceAll(buildFixture, c.old, c.new)
		if src == buildFixture {
			t.Fatalf("%s: mutation did not apply", name)
		}
		probs := releaseSnapshotProblems(snapshotFixture, src, releaseUsesFixture)
		if !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("build %s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
	if probs := releaseSnapshotProblems(snapshotFixture, buildFixture, "jobs:\n  dist:\n    steps:\n      - run: make dist\n"); !strings.Contains(strings.Join(probs, "\n"), "the snapshot does not prove the tag's build") {
		t.Errorf("release builds apart: problems %q", probs)
	}
}

func TestReleaseSBOMPinProblems_Fixture(t *testing.T) {
	t.Parallel()
	if probs := releaseSBOMPinProblems(buildFixture); len(probs) > 0 {
		t.Fatalf("good fixture: %v", probs)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"latest":    {"syft-version: v1.57.2", "syft-version: latest", "not pinned"},
		"unpinned":  {"        with:\n          syft-version: v1.57.2\n", "", "not pinned"},
		"other way": {"anchore/sbom-action/download-syft@v0", "some/installer@v1", "does not install syft"},
	} {
		src := strings.ReplaceAll(buildFixture, c.old, c.new)
		if src == buildFixture {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if probs := releaseSBOMPinProblems(src); !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
}

// readRepo reads a repository file from this package's directory.
func readRepo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRepoReleaseAttest_Gated: the committed release.yml attests build
// provenance over every archive and checksums.txt, attests each
// archive's SBOM, keeps the OIDC scopes on the attesting job alone, and
// publishes only after the attestations succeed.
func TestRepoReleaseAttest_Gated(t *testing.T) {
	t.Parallel()
	tails, suffix, err := distAssets(readRepo(t, releaseDistScript))
	if err != nil {
		t.Fatal(err)
	}
	if probs := releaseAttestProblems(readRepo(t, releaseWorkflow), tails, suffix); len(probs) > 0 {
		t.Fatalf("release attestation gate broken:\n%s", strings.Join(probs, "\n"))
	}
}

// TestRepoReleaseSnapshot_CannotPublish: the committed snapshot and the
// shared build workflow are dispatch / call only, read-only, carry no
// publish verb, and the tag builds through the same workflow.
func TestRepoReleaseSnapshot_CannotPublish(t *testing.T) {
	t.Parallel()
	probs := releaseSnapshotProblems(readRepo(t, releaseSnapshotWorkflow), readRepo(t, releaseBuildWorkflow), readRepo(t, releaseWorkflow))
	if len(probs) > 0 {
		t.Fatalf("release snapshot gate broken:\n%s", strings.Join(probs, "\n"))
	}
}

// TestRepoReleaseSBOM_Pinned: the committed build workflow installs syft
// at one exact version.
func TestRepoReleaseSBOM_Pinned(t *testing.T) {
	t.Parallel()
	if probs := releaseSBOMPinProblems(readRepo(t, releaseBuildWorkflow)); len(probs) > 0 {
		t.Fatalf("SBOM tool pin broken:\n%s", strings.Join(probs, "\n"))
	}
}
