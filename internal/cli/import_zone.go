package cli

import (
	stderrors "errors"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	perr "github.com/frankbardon/pulse/errors"
	iio "github.com/frankbardon/pulse/internal/io"
	pio "github.com/frankbardon/pulse/io"
)

// sourceTZFlagUsage / dstPolicyFlagUsage are the shared help lines for the
// source-zone import flags; --dst-policy's values are pio.DSTPolicies.
const (
	sourceTZFlagUsage      = "Zone naive datetime values were recorded in (IANA name such as America/New_York, UTC, or a fixed +HH:MM / -HH:MM offset); stored values stay UTC instants. Bare Zone applies to every datetime column (date columns are skipped); repeatable col=Zone sets one column and wins over the bare form. A value with its own Z or offset ignores the zone"
	zoneFieldFlagUsage     = "Declare the written cohort's DEFAULT per-row zone field: a column of IANA zone names (UTC or Area/Location) that imports as categorical. Zone-aware requests then read each row in its own zone unless they name a zone. Never implied by --source-tz-field (they may name the same column). A column that is missing or not categorical is SERVICE_VALIDATION; an entry that is not a zone is PULSE_TIMEZONE_UNKNOWN (writes format 0x02)"
	sourceTZFieldFlagUsage = "Column whose cell holds each row's source zone (same spellings as --source-tz); every naive datetime column not named by a col=Zone --source-tz reads in its own row's zone. A bare --source-tz is the fallback for an empty zone cell (else the row is a row error); an unknown zone name is a PULSE_TIMEZONE_UNKNOWN row error. The zone column itself imports as an ordinary column"
)

var dstPolicyFlagUsage = "How a naive datetime that a DST transition makes ambiguous (repeated hour) or nonexistent (skipped hour) resolves under --source-tz, one of " +
	orList(pio.DSTPolicies()) + ": " + string(pio.DSTPolicyError) + " (default) fails the import naming the first such row, " +
	string(pio.DSTPolicyEarlier) + " takes the pre-transition offset, " + string(pio.DSTPolicyLater) +
	" the post-transition one; a resolved value is counted in a PULSE_IMPORT_DST_RESOLVED warning"

// sourceZoneFlags is the parsed --source-tz / --source-tz-field /
// --dst-policy set, in
// the shape every job that reads a source takes (io.ImportJob,
// io.ConvertJob, imports.Spec).
type sourceZoneFlags struct {
	tz     string
	cols   map[string]string
	field  string
	policy pio.DSTPolicy
	// zoneField is --zone-field: the written cohort's declared default
	// zone field (ImportJob / ConvertJob / imports.Spec ZoneField).
	zoneField string
}

// sourceZoneCLIFlags returns fresh --source-tz / --dst-policy flags for
// `import auto`, which builds its flag list outside importFlags. The
// leaf must not split slice values on ','
// (importLeaf).
func sourceZoneCLIFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringSliceFlag{Name: "source-tz", Usage: sourceTZFlagUsage},
		&cli.StringFlag{Name: "source-tz-field", Usage: sourceTZFieldFlagUsage},
		&cli.StringFlag{Name: "dst-policy", Value: "error", Usage: dstPolicyFlagUsage},
		&cli.StringFlag{Name: "zone-field", Usage: zoneFieldFlagUsage},
	}
}

// applySourceZoneFlags parses --source-tz / --dst-policy onto job.
func applySourceZoneFlags(cmd *cli.Command, job *pio.ImportJob) error {
	f, err := parseSourceZoneFlags(cmd)
	if err != nil {
		return err
	}
	job.SourceTZ, job.ColumnSourceTZ, job.SourceTZField, job.DSTPolicy = f.tz, f.cols, f.field, f.policy
	job.ZoneField = f.zoneField
	return nil
}

// applyConvertZoneFlags parses --source-tz / --dst-policy (and the --tz
// render zone) onto a convert job.
func applyConvertZoneFlags(cmd *cli.Command, job *pio.ConvertJob) error {
	f, err := parseSourceZoneFlags(cmd)
	if err != nil {
		return err
	}
	job.SourceTZ, job.ColumnSourceTZ, job.SourceTZField, job.DSTPolicy = f.tz, f.cols, f.field, f.policy
	job.ZoneField = f.zoneField
	// The render zone (convert and convert predict mount --tz): the
	// library judges the name, as on export.
	job.TimeZone = cmd.String("tz")
	return nil
}

// parseSourceZoneFlags parses --source-tz / --dst-policy. Only the flag
// SYNTAX is checked here (CLI_INPUT): at most one bare zone, one
// col=Zone per column, a known policy. Zone names and column existence /
// type are the library's verdict, taken against the resolved schema
// (see cliSourceZoneError).
func parseSourceZoneFlags(cmd *cli.Command) (sourceZoneFlags, error) {
	var out sourceZoneFlags
	for _, v := range cmd.StringSlice("source-tz") {
		// Zone names never contain '=', so the LAST '=' separates the
		// column (which may) from the zone.
		k := strings.LastIndexByte(v, '=')
		if k < 0 {
			if out.tz != "" {
				return sourceZoneFlags{}, perr.NewCodedErrorWithDetails(perr.CLI_INPUT,
					fmt.Sprintf("--source-tz: two bare zones (%q and %q); give one zone for every datetime column and col=Zone for the exceptions", out.tz, v),
					map[string]any{"flag": "source-tz", "value": v})
			}
			if v == "" {
				return sourceZoneFlags{}, perr.NewCodedErrorWithDetails(perr.CLI_INPUT, "--source-tz: empty zone", map[string]any{"flag": "source-tz"})
			}
			out.tz = v
			continue
		}
		col, zone := v[:k], v[k+1:]
		if col == "" || zone == "" {
			return sourceZoneFlags{}, perr.NewCodedErrorWithDetails(perr.CLI_INPUT,
				fmt.Sprintf("--source-tz %q: want Zone or col=Zone", v),
				map[string]any{"flag": "source-tz", "value": v})
		}
		if out.cols == nil {
			out.cols = map[string]string{}
		}
		if prev, dup := out.cols[col]; dup {
			return sourceZoneFlags{}, perr.NewCodedErrorWithDetails(perr.CLI_INPUT,
				fmt.Sprintf("--source-tz: column %q given twice (%q and %q)", col, prev, zone),
				map[string]any{"flag": "source-tz", "column": col})
		}
		out.cols[col] = zone
	}
	out.field = cmd.String("source-tz-field")
	// Empty on a leaf without --zone-field (convert predict): nothing is
	// declared.
	out.zoneField = cmd.String("zone-field")
	// An empty value is a leaf without the flag: the policy stays unset
	// and the library default (error) applies.
	if p := cmd.String("dst-policy"); p != "" {
		policy, err := pio.ParseDSTPolicy(p)
		if err != nil {
			return sourceZoneFlags{}, perr.NewCodedErrorWithDetails(perr.CLI_INPUT,
				fmt.Sprintf("--dst-policy %q: want %s", p, orList(pio.DSTPolicies())),
				map[string]any{"flag": "dst-policy", "value": p})
		}
		out.policy = policy
	}
	return out, nil
}

// cliSourceZoneError re-codes the library's source-zone OPTION refusal (a
// --source-tz column the source does not carry, or one that is not
// datetime) as CLI_INPUT: from the command line it is a flag mistake.
// Every other error passes through unchanged — the --zone-field refusal
// included: it is the cohort default zone's own rule (the one inspect,
// the library and pulse_import report), kept SERVICE_VALIDATION on every
// surface.
func cliSourceZoneError(err error) error {
	var ce *perr.CodedError
	if !stderrors.As(err, &ce) || ce.Code != perr.SERVICE_VALIDATION || ce.Details[iio.DetailOption] == nil || ce.Details[iio.DetailOption] == "zone_field" {
		return err
	}
	details := map[string]any{}
	for k, v := range ce.Details {
		details[k] = v
	}
	return perr.NewCodedErrorWithDetails(perr.CLI_INPUT, "--"+strings.ReplaceAll(fmt.Sprint(ce.Details[iio.DetailOption]), "_", "-")+": "+ce.Message, details)
}
