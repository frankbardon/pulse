package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The container image (#683): release.yml's GHCR push job, the
// snapshot's no-push build, and the Dockerfile that repackages the
// release archive. Line-shape checks, like the other release gates.

const (
	dockerfilePath   = "Dockerfile"
	dockerignorePath = ".dockerignore"
	makefilePath     = "Makefile"
)

var (
	packagesWriteRe = regexp.MustCompile(`(?m)^      packages:\s*write\s*$`)
	distLinuxNameRe = regexp.MustCompile(`echo "(pulse_\$\{VERSION\}_\$\{1%/\*\}_\$\{1#\*/\}\.tar\.gz)"`)
	imagePlatformRe = regexp.MustCompile(`(?m)^IMAGE_PLATFORMS \?= (\S+)\s*$`)
	fromRe          = regexp.MustCompile(`(?m)^FROM\s+(\S+)`)
	copyFromRe      = regexp.MustCompile(`--from=(\S+)`)
	digestPinRe     = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	addArchiveRe    = regexp.MustCompile(`(?m)^ADD\s+dist/(\S+)\s+\S+\s*$`)
	userRe          = regexp.MustCompile(`(?m)^USER\s+(\S+)\s*$`)
)

// releaseImageProblems: exactly one job can write packages; it waits for
// the published release and a clean vulncheck, logs in to GHCR, pushes
// ghcr.io/frankbardon/pulse:<tag> through `make image`, adds :latest only
// in the non-`-` arm of a `case "$TAG"`, and attests the pushed digest.
func releaseImageProblems(src string) []string {
	var probs []string
	var img []wfJob
	for _, j := range parseJobs(src) {
		if packagesWriteRe.MatchString(j.body()) {
			img = append(img, j)
		}
	}
	if len(img) != 1 {
		return []string{fmt.Sprintf("%s: %d jobs can write packages, want exactly one (the image push)", releaseWorkflow, len(img))}
	}
	j := img[0]
	at := releaseWorkflow + ": " + j.name + ": "
	cond, _ := j.key("if")
	for _, n := range []string{"release", "vulncheck"} {
		if !slices.Contains(j.needs(), n) {
			probs = append(probs, at+"does not need "+n+"; the image must follow the published release and a clean scan")
		} else if !strings.Contains(cond, "needs."+n+".result == 'success'") {
			probs = append(probs, at+"its `if:` does not require `needs."+n+".result == 'success'`")
		}
	}
	if j.anyKey("continue-on-error") {
		probs = append(probs, at+"has `continue-on-error`")
	}
	b := j.body()
	for _, want := range []struct{ s, why string }{
		{"IMAGE: ghcr.io/frankbardon/pulse", "does not name the image ghcr.io/frankbardon/pulse"},
		{"uses: docker/login-action@", "does not log in with docker/login-action"},
		{"registry: ghcr.io", "does not log in to ghcr.io"},
		{`tags="-t $IMAGE:$TAG"`, "does not tag the image with the release tag"},
		{"make image ", "does not build through `make image`"},
		{"--push $tags", "does not push the computed tags"},
		{"uses: actions/attest-build-provenance@", "does not attest the image"},
		{"subject-digest: ${{ steps.push.outputs.digest }}", "does not attest the pushed digest"},
		{"push-to-registry: true", "does not store the attestation in the registry"},
	} {
		if !strings.Contains(b, want.s) {
			probs = append(probs, at+want.why)
		}
	}
	return append(probs, latestRuleProblems(j, at)...)
}

// latestRuleProblems: `:latest` is spelled once, in the catch-all arm of
// a `case "$TAG" in` whose first arm, `*-*)`, adds nothing; so a
// pre-release tag never moves latest.
func latestRuleProblems(j wfJob, at string) []string {
	var arms []string
	in := false
	for _, l := range j.lines {
		t := strings.TrimSpace(l)
		switch {
		case t == `case "$TAG" in`:
			in = true
		case in && t == "esac":
			in = false
		case in:
			arms = append(arms, t)
		}
	}
	want := []string{"*-*) ;;", `*) tags="$tags -t $IMAGE:latest" ;;`}
	if !slices.Equal(arms, want) {
		return []string{fmt.Sprintf("%s`case \"$TAG\" in` arms %q, want %q (latest only for a tag without `-`)", at, arms, want)}
	}
	if n := strings.Count(j.body(), ":latest"); n != 1 {
		return []string{fmt.Sprintf("%s`:latest` appears %d times; only the case arm may add it", at, n)}
	}
	return nil
}

// snapshotImageProblems: the snapshot builds the image from its own
// dist-linux-* archives through `make image` (OCI output, no push: the
// snapshot gate forbids push verbs) and runs `pulse --version` in it.
func snapshotImageProblems(snapshot string) []string {
	code := stripComments(snapshot)
	var probs []string
	for _, want := range []struct{ s, why string }{
		{"pattern: dist-linux-*", "does not build the image from the dist-linux-* archives"},
		{"make image ", "does not build the image through `make image`"},
		{"--load -t pulse-snapshot:$arch", "does not load each platform's image to run it"},
		{"--version)", "does not smoke-run `pulse --version` in the image"},
		{`"pulse version $VERSION"`, "does not check the image's version"},
	} {
		if !strings.Contains(code, want.s) {
			probs = append(probs, releaseSnapshotWorkflow+": "+want.why)
		}
	}
	return probs
}

// dockerfileProblems: every base image is pinned by digest and is
// distroless; the archive the Dockerfile unpacks is the linux name
// release-dist.sh builds (and .dockerignore admits it); every platform
// `make image` builds is a release target; and the runtime is non-root
// `pulse` with /data as the data directory and a volume.
func dockerfileProblems(dockerfile, dockerignore, script, makefile string) []string {
	var probs []string
	froms := fromRe.FindAllStringSubmatch(dockerfile, -1)
	if len(froms) == 0 {
		probs = append(probs, dockerfilePath+": no FROM")
	}
	refs := append(froms, copyFromRe.FindAllStringSubmatch(dockerfile, -1)...)
	for _, m := range refs {
		if !digestPinRe.MatchString(m[1]) {
			probs = append(probs, dockerfilePath+": base "+m[1]+" is not pinned by @sha256 digest")
		}
		if !strings.HasPrefix(m[1], "gcr.io/distroless/static") {
			probs = append(probs, dockerfilePath+": base "+m[1]+" is not gcr.io/distroless/static")
		}
	}

	name := distLinuxNameRe.FindStringSubmatch(script)
	if name == nil {
		probs = append(probs, releaseDistScript+": archive naming scheme changed; update the Dockerfile ADD line and this test")
	} else {
		want := strings.NewReplacer("${1%/*}", "linux", "${1#*/}", "${TARGETARCH}").Replace(name[1])
		add := addArchiveRe.FindStringSubmatch(dockerfile)
		switch {
		case add == nil:
			probs = append(probs, dockerfilePath+": no `ADD dist/<archive> <dir>` line")
		case add[1] != want:
			probs = append(probs, dockerfilePath+": unpacks dist/"+add[1]+", but release-dist.sh names the linux archive "+want)
		}
	}
	if !strings.Contains(dockerignore, "!dist/pulse_*_linux_*.tar.gz") {
		probs = append(probs, dockerignorePath+": does not admit dist/pulse_*_linux_*.tar.gz to the build context")
	}

	targets, _, err := distAssets(script)
	if err != nil {
		probs = append(probs, err.Error())
	}
	plat := imagePlatformRe.FindStringSubmatch(makefile)
	if plat == nil {
		probs = append(probs, makefilePath+": no `IMAGE_PLATFORMS ?=` line")
	} else {
		for _, p := range strings.Split(plat[1], ",") {
			goos, goarch, _ := strings.Cut(p, "/")
			if goos != "linux" || !slices.Contains(targets, "_linux_"+goarch+".tar.gz") {
				probs = append(probs, makefilePath+": IMAGE_PLATFORMS has "+p+", which is not a linux release target of release-dist.sh")
			}
		}
	}

	u := userRe.FindStringSubmatch(dockerfile)
	if u == nil {
		probs = append(probs, dockerfilePath+": no USER; the image must run as non-root")
	} else if uid, _, _ := strings.Cut(u[1], ":"); uid == "0" || uid == "root" {
		probs = append(probs, dockerfilePath+": USER "+u[1]+" is root")
	}
	for _, want := range []string{`ENTRYPOINT ["pulse"]`, "ENV PULSE_DATA_DIR=/data", "VOLUME /data"} {
		if !strings.Contains(dockerfile, "\n"+want+"\n") {
			probs = append(probs, dockerfilePath+": no `"+want+"`")
		}
	}
	return probs
}

const imageJobFixture = `jobs:
  vulncheck:
    steps:
      - run: make vulncheck
  release:
    needs: [vulncheck]
    permissions:
      contents: write
  image:
    needs: [release, vulncheck]
    if: ${{ !cancelled() && needs.release.result == 'success' && needs.vulncheck.result == 'success' }}
    permissions:
      contents: read
      packages: write
      id-token: write
      attestations: write
    env:
      IMAGE: ghcr.io/frankbardon/pulse
      TAG: ${{ github.ref_name }}
    steps:
      - uses: docker/login-action@v4
        with:
          registry: ghcr.io
      - name: Build and push the image
        id: push
        run: |
          tags="-t $IMAGE:$TAG"
          case "$TAG" in
            *-*) ;;
            *) tags="$tags -t $IMAGE:latest" ;;
          esac
          make image VERSION="$TAG" IMAGE_FLAGS="--push $tags --metadata-file m.json"
      - uses: actions/attest-build-provenance@v4
        with:
          subject-name: ${{ env.IMAGE }}
          subject-digest: ${{ steps.push.outputs.digest }}
          push-to-registry: true
`

func TestReleaseImageProblems_Fixture(t *testing.T) {
	t.Parallel()
	if probs := releaseImageProblems(imageJobFixture); len(probs) > 0 {
		t.Fatalf("good fixture: %v", probs)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"no release wait":   {"    needs: [release, vulncheck]\n", "    needs: [vulncheck]\n", "does not need release"},
		"release ignored":   {"needs.release.result == 'success' && ", "", "require `needs.release.result == 'success'`"},
		"two pushers":       {"  release:\n    needs: [vulncheck]\n    permissions:\n", "  release:\n    needs: [vulncheck]\n    permissions:\n      packages: write\n", "2 jobs can write packages"},
		"no pusher":         {"      packages: write\n", "", "0 jobs can write packages"},
		"latest always":     {"            *-*) ;;\n", "            *-*) tags=\"$tags -t $IMAGE:latest\" ;;\n", "latest only for a tag without `-`"},
		"arms swapped":      {"            *-*) ;;\n            *) tags=\"$tags -t $IMAGE:latest\" ;;\n", "            *) tags=\"$tags -t $IMAGE:latest\" ;;\n            *-*) ;;\n", "latest only for a tag without `-`"},
		"latest outside":    {"          make image", "          tags=\"$tags -t $IMAGE:latest\"\n          make image", "`:latest` appears 2 times"},
		"no case":           {"          case \"$TAG\" in\n", "          if true; then\n", "latest only for a tag without `-`"},
		"no version tag":    {`tags="-t $IMAGE:$TAG"`, `tags=""`, "does not tag the image with the release tag"},
		"other registry":    {"IMAGE: ghcr.io/frankbardon/pulse", "IMAGE: docker.io/frankbardon/pulse", "does not name the image"},
		"unattested":        {"push-to-registry: true\n", "push-to-registry: false\n", "does not store the attestation"},
		"tag digest":        {"subject-digest: ${{ steps.push.outputs.digest }}", "subject-digest: sha256:0", "does not attest the pushed digest"},
		"soft push":         {"        id: push\n", "        id: push\n        continue-on-error: true\n", "continue-on-error"},
		"built another way": {"make image VERSION", "docker buildx build", "does not build through `make image`"},
	} {
		src := strings.Replace(imageJobFixture, c.old, c.new, 1)
		if src == imageJobFixture {
			t.Fatalf("%s: mutation did not apply", name)
		}
		probs := releaseImageProblems(src)
		if !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
	// The image job attests after the publish; the attestation gate must
	// not ask the publisher to wait for it.
	if probs := releaseAttestProblems(strings.Replace(attestFixture, "  release:\n", imageJobFixture[strings.Index(imageJobFixture, "  image:\n"):]+"  release:\n", 1), releaseTails, ".spdx.json"); len(probs) > 0 {
		t.Errorf("post-release image attester: %v", probs)
	}
}

const snapshotImageFixture = `jobs:
  image:
    steps:
      - uses: actions/download-artifact@v8
        with:
          pattern: dist-linux-*
      - run: make image VERSION="$VERSION"
      - run: |
          for arch in amd64 arm64; do
            make image VERSION="$VERSION" IMAGE_PLATFORMS="linux/$arch" IMAGE_FLAGS="--load -t pulse-snapshot:$arch"
            out="$(docker run --rm "pulse-snapshot:$arch" --version)"
            [ "$out" = "pulse version $VERSION" ] || exit 1
          done
`

func TestSnapshotImageProblems_Fixture(t *testing.T) {
	t.Parallel()
	if probs := snapshotImageProblems(snapshotImageFixture); len(probs) > 0 {
		t.Fatalf("good fixture: %v", probs)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"other archives": {"pattern: dist-linux-*", "pattern: release-assets", "dist-linux-*"},
		"no smoke":       {`--version)"`, `help)"`, "does not smoke-run"},
		"no check":       {`"pulse version $VERSION"`, `"$out"`, "does not check the image's version"},
		"no load":        {`IMAGE_FLAGS="--load -t pulse-snapshot:$arch"`, `IMAGE_FLAGS=""`, "does not load"},
	} {
		src := strings.Replace(snapshotImageFixture, c.old, c.new, 1)
		if src == snapshotImageFixture {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if probs := snapshotImageProblems(src); !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
}

const (
	pin               = "@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5"
	dockerfileFixture = "FROM gcr.io/distroless/static-debian13:nonroot" + pin + "\n" +
		"ARG VERSION\nARG TARGETARCH\n" +
		"ADD dist/pulse_${VERSION}_linux_${TARGETARCH}.tar.gz /opt/pulse/\n" +
		"COPY --from=gcr.io/distroless/static-debian13:nonroot" + pin + " --chown=65532:65532 /home/nonroot /data\n" +
		"ENV PULSE_DATA_DIR=/data\nVOLUME /data\nUSER 65532:65532\nENTRYPOINT [\"pulse\"]\n"
	dockerignoreFixture = "*\n!dist/pulse_*_linux_*.tar.gz\n"
	distScriptFixture   = `ALL_TARGETS="linux/amd64 linux/arm64 windows/arm64"
SBOM_SUFFIX=".spdx.json"
archive_name() {
	if [ "${1%/*}" = "windows" ]; then
		echo "pulse_${VERSION}_${1%/*}_${1#*/}.zip"
	else
		echo "pulse_${VERSION}_${1%/*}_${1#*/}.tar.gz"
	fi
}
`
	makefileFixture = "IMAGE_PLATFORMS ?= linux/amd64,linux/arm64\n"
)

func TestDockerfileProblems_Fixture(t *testing.T) {
	t.Parallel()
	if probs := dockerfileProblems(dockerfileFixture, dockerignoreFixture, distScriptFixture, makefileFixture); len(probs) > 0 {
		t.Fatalf("good fixture: %v", probs)
	}
	type mut struct{ file, old, new, want string }
	for name, c := range map[string]mut{
		"tag only base":    {"dockerfile", "FROM gcr.io/distroless/static-debian13:nonroot" + pin, "FROM gcr.io/distroless/static-debian13:nonroot", "is not pinned by @sha256 digest"},
		"unpinned copy":    {"dockerfile", "COPY --from=gcr.io/distroless/static-debian13:nonroot" + pin, "COPY --from=gcr.io/distroless/static-debian13:nonroot", "is not pinned"},
		"other base":       {"dockerfile", "FROM gcr.io/distroless/static-debian13", "FROM docker.io/library/alpine", "is not gcr.io/distroless/static"},
		"archive renamed":  {"script", `echo "pulse_${VERSION}_${1%/*}_${1#*/}.tar.gz"`, `echo "pulse-${VERSION}-${1%/*}-${1#*/}.tar.gz"`, "archive naming scheme changed"},
		"stale add":        {"dockerfile", "dist/pulse_${VERSION}_linux_${TARGETARCH}.tar.gz", "dist/pulse_${VERSION}_linux_${TARGETARCH}.tgz", "release-dist.sh names the linux archive pulse_${VERSION}_linux_${TARGETARCH}.tar.gz"},
		"no add":           {"dockerfile", "ADD dist/", "COPY dist/", "no `ADD dist/<archive> <dir>` line"},
		"ignored archives": {"dockerignore", "!dist/pulse_*_linux_*.tar.gz\n", "", "does not admit"},
		"foreign platform": {"makefile", "linux/amd64,linux/arm64", "linux/amd64,linux/riscv64", "linux/riscv64, which is not a linux release target"},
		"target dropped":   {"script", `ALL_TARGETS="linux/amd64 linux/arm64 `, `ALL_TARGETS="linux/amd64 `, "linux/arm64, which is not a linux release target"},
		"root":             {"dockerfile", "USER 65532:65532", "USER 0:0", "USER 0:0 is root"},
		"no user":          {"dockerfile", "USER 65532:65532\n", "", "no USER"},
		"shell entrypoint": {"dockerfile", `ENTRYPOINT ["pulse"]`, `ENTRYPOINT ["/bin/sh", "-c", "pulse"]`, "no `ENTRYPOINT [\"pulse\"]`"},
		"other data dir":   {"dockerfile", "ENV PULSE_DATA_DIR=/data", "ENV PULSE_DATA_DIR=/srv", "no `ENV PULSE_DATA_DIR=/data`"},
		"no volume":        {"dockerfile", "VOLUME /data\n", "", "no `VOLUME /data`"},
	} {
		in := map[string]string{"dockerfile": dockerfileFixture, "dockerignore": dockerignoreFixture, "script": distScriptFixture, "makefile": makefileFixture}
		src := strings.Replace(in[c.file], c.old, c.new, 1)
		if src == in[c.file] {
			t.Fatalf("%s: mutation did not apply", name)
		}
		in[c.file] = src
		probs := dockerfileProblems(in["dockerfile"], in["dockerignore"], in["script"], in["makefile"])
		if !strings.Contains(strings.Join(probs, "\n"), c.want) {
			t.Errorf("%s: problems %q, want one containing %q", name, probs, c.want)
		}
	}
}

// TestRepoReleaseImage_Gated: the committed release.yml pushes the image
// only after the release and a clean scan, moves latest only for a tag
// without `-`, and attests the pushed digest; the snapshot builds and
// smoke-runs the same image without pushing.
func TestRepoReleaseImage_Gated(t *testing.T) {
	t.Parallel()
	probs := releaseImageProblems(readRepo(t, releaseWorkflow))
	probs = append(probs, snapshotImageProblems(readRepo(t, releaseSnapshotWorkflow))...)
	if len(probs) > 0 {
		t.Fatalf("release image gate broken:\n%s", strings.Join(probs, "\n"))
	}
}

// TestRepoImage_DockerfileTracksRelease: the committed Dockerfile unpacks
// the linux archive release-dist.sh names, on a digest-pinned distroless
// base, as non-root `pulse` with the /data volume.
func TestRepoImage_DockerfileTracksRelease(t *testing.T) {
	t.Parallel()
	probs := dockerfileProblems(readRepo(t, dockerfilePath), readRepo(t, dockerignorePath), readRepo(t, releaseDistScript), readRepo(t, makefilePath))
	if len(probs) > 0 {
		t.Fatalf("Dockerfile drifted from the release:\n%s", strings.Join(probs, "\n"))
	}
}
