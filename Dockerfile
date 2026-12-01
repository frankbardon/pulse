# syntax=docker/dockerfile:1
#
# The release container image, ghcr.io/frankbardon/pulse. It builds
# nothing: it repackages the linux release archive that
# scripts/release-dist.sh made for the target platform, so the image runs
# the same binary as pulse_<version>_linux_<arch>.tar.gz. Build it with
# `make image VERSION=<version>` after `make dist` (or the release
# workflow's dist-linux-* artifacts) left the archives in dist/.
# TestRepoImage_* (internal/tools/citest) pin the archive name against
# release-dist.sh, the pinned base and the runtime shape below.
#
# The base is distroless static (Debian 13), pinned by digest: no shell,
# no package manager; CA certificates, /etc/passwd and the IANA zone
# database are included. Bump the digest deliberately.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

ARG VERSION
ARG TARGETARCH

# ADD unpacks a local .tar.gz: the binary, LICENSE,
# THIRD_PARTY_NOTICES.md, README.md and completions/ land in /opt/pulse.
ADD dist/pulse_${VERSION}_linux_${TARGETARCH}.tar.gz /opt/pulse/

# /data is the data directory: an empty directory the non-root user
# owns, so a named volume mounted there starts writable.
COPY --from=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 --chown=65532:65532 /home/nonroot /data

ENV PATH=/opt/pulse:/usr/local/bin:/usr/bin:/bin
ENV PULSE_DATA_DIR=/data
VOLUME /data
WORKDIR /data
USER 65532:65532
ENTRYPOINT ["pulse"]
