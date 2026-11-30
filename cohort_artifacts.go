package pulse

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/frankbardon/pulse/errors"
	encx "github.com/frankbardon/pulse/internal/encoding"
	"github.com/frankbardon/pulse/internal/imports"
	"github.com/frankbardon/pulse/internal/spsssidecar"
	"github.com/spf13/afero"
)

// CohortArtifacts returns every Pulse-owned sidecar that currently
// exists beside the cohort, sorted, excluding the cohort itself:
//
//   - cohort.pulse.<keyhash>.idx — each sidecar point-lookup index
//   - cohort.pulse.<keyhash>.blooms — a shard archive index's Bloom set
//     (every shard's lookup filter, encx.ArchiveBloomSetPath)
//   - cohort.pulse#<shard>.<keyhash>.idx — a shard archive index's
//     per-shard sidecar (encx.ArchiveShardIndexPath), and
//     cohort.pulse#<shard>.<keyhash>.bloom — the per-shard Bloom an
//     index built before the Bloom set carries (encx.ArchiveShardBloomPath)
//   - cohort.pulse.indexes.json  — the index discovery manifest
//   - cohort.pulse.spss.json     — the SPSS metadata sidecar
//   - cohort.pulse.meta.json     — the managed-import handle metadata
//   - cohort.pulse.append        — a shard archive's interrupted-append
//     journal (present only after a crash mid `shard add`; it must
//     travel with the archive, whose every open it makes refuse)
//
// It is the answer to "what must travel with this cohort": moving or
// copying the cohort together with every returned path keeps Lookup
// hitting and SPSS export faithful at the new location. Both sidecars
// fingerprint the cohort's size, mtime and content: a mover that keeps
// the mtime (a rename, `cp -p`) is served hash-free, and one that resets
// it (a plain copy) costs one SHA-256 of the cohort per read, after which
// the unchanged bytes keep both sidecars. Only files that
// exist are returned, each spelled relative to the same root as cohort
// and exactly as its owner spells it — cohort plus the sidecar's suffix
// (spss.SidecarPath, the index path rules), so the caller's separators
// and spelling are kept on every platform; a cohort with none returns
// an empty, non-nil slice.
//
// Nothing is opened or validated — a stale or corrupt sidecar is still
// listed, because it still has to move with (or be deleted beside) its
// cohort. Discovery is by the owners' own naming rules, never a
// "<cohort>.*" glob, so an unrelated file that merely shares the
// cohort's name as a prefix is not swept up. A missing cohort is a
// SERVICE_RESOURCE error.
func (p *Pulse) CohortArtifacts(ctx context.Context, cohort string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := p.fsys.Stat(cohort); err != nil {
		ce := errors.WrapCodedError(err, errors.SERVICE_RESOURCE,
			fmt.Sprintf("cohort artifacts: cohort not found: %s", cohort))
		ce.Details = map[string]any{"path": cohort}
		return nil, ce
	}

	dir := filepath.Dir(cohort)
	base := filepath.Base(cohort)
	exact := map[string]bool{
		filepath.Base(encx.IndexManifestPath(cohort)): true, // .indexes.json
		filepath.Base(spsssidecar.Path(cohort)):       true, // .spss.json
		base + imports.SidecarSuffix:                  true, // .meta.json
		filepath.Base(encx.AppendJournalPath(cohort)): true, // .append
	}
	idxName := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + `\.[0-9a-f]{16}(\.idx|` + regexp.QuoteMeta(encx.ArchiveBloomSetSuffix) + `)$`)
	// A shard archive's per-shard files: "<base>#<shard>.<keyhash>.idx"
	// (or a ".bloom"); the shard name is never empty.
	shardName := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + `#.+\.[0-9a-f]{16}(\.idx|` + regexp.QuoteMeta(encx.ShardBloomSuffix) + `)$`)

	entries, err := afero.ReadDir(p.fsys, dir)
	if err != nil {
		return nil, errors.WrapCodedError(err, errors.SERVICE_RESOURCE,
			fmt.Sprintf("cohort artifacts: listing %s", dir))
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if exact[name] || idxName.MatchString(name) || shardName.MatchString(name) {
			// Every match starts with base: re-spell it as cohort + suffix
			// (filepath.Join would rewrite a caller's a/c.pulse as a\c.pulse…
			// on Windows and clean ./c.pulse to c.pulse…).
			out = append(out, cohort+name[len(base):])
		}
	}
	sort.Strings(out)
	return out, nil
}
