package cli

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"strings"

	"github.com/frankbardon/pulse"
	"github.com/spf13/afero"
	cli "github.com/urfave/cli/v3"
)

// TemplatesCommand returns the `pulse templates` group: list, get and
// render the request templates the instance loaded from
// PULSE_TEMPLATES_DIR (the only source the CLI has: there is no flag).
//
// All behaviour is the library's ListTemplates / GetTemplate /
// RenderTemplate; these leaves parse flags, call one method and format
// the result. Unlike the MCP tools, the CLI keeps host paths (a
// listing's path and shadows, a fault's file): the operator running it
// configured the directories.
func TemplatesCommand() *cli.Command {
	return &cli.Command{
		Name:  "templates",
		Usage: "List, show and render the request templates loaded from PULSE_TEMPLATES_DIR (render never runs the request)",
		Commands: []*cli.Command{
			templatesListCmd(),
			templatesGetCmd(),
			templatesRenderCmd(),
		},
	}
}

func templatesListCmd() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "List every request template: name, target, variables, source file, shadowed copies and broken files",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			jsonOut := cmd.Bool("json")
			p, err := newPulse(ctx)
			if err != nil {
				return cliErrorFrom(cmd, jsonOut, "CLI_ERROR", err)
			}
			items := p.ListTemplates()
			if jsonOut {
				return writeEnvelope(cmd.Writer, items)
			}
			writeTemplateList(cmd.Writer, items)
			return nil
		},
	}
}

func templatesGetCmd() *cli.Command {
	return &cli.Command{
		Name:      "get",
		Usage:     "Print one request template's declaration: target, variables (type, required, default, enum values) and body; --cohort binds its field variables to a cohort's fields instead",
		ArgsUsage: "NAME",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "cohort", Usage: "A .pulse cohort to bind the field variables to: each lists the fields it may name (narrowed by its class) and a categorical or set field's dictionary (capped at 100); header only, no body printed"},
			&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			jsonOut := cmd.Bool("json")
			if cmd.Args().Len() != 1 {
				return cliError(cmd, jsonOut, "CLI_INPUT", "usage: pulse templates get NAME [--cohort PATH]")
			}
			p, err := newPulse(ctx)
			if err != nil {
				return cliErrorFrom(cmd, jsonOut, "CLI_ERROR", err)
			}
			if cohort := cmd.String("cohort"); cohort != "" {
				// DescribeTemplate: the declaration bound to the cohort's
				// header (fields, dictionaries); never a record.
				d, err := p.DescribeTemplate(ctx, cmd.Args().First(), cohort)
				if err != nil {
					return cliCodedError(cmd, jsonOut, "CLI_ERROR", err)
				}
				if jsonOut {
					return writeEnvelope(cmd.Writer, d)
				}
				return writeJSON(cmd.Writer, d)
			}
			tmpl, err := p.GetTemplate(cmd.Args().First())
			if err != nil {
				// PULSE_TEMPLATE_NOT_FOUND, PULSE_TEMPLATE_INVALID or
				// DATA_FILE, each with its own code.
				return cliCodedError(cmd, jsonOut, "CLI_ERROR", err)
			}
			if jsonOut {
				return writeEnvelope(cmd.Writer, tmpl)
			}
			return writeJSON(cmd.Writer, tmpl)
		},
	}
}

// templateRendered is the `templates render --json` data: the same
// {name, target, rendered} the MCP pulse_template_render tool returns.
type templateRendered struct {
	Name     string          `json:"name"`
	Target   string          `json:"target"`
	Rendered json.RawMessage `json:"rendered"`
}

func templatesRenderCmd() *cli.Command {
	return &cli.Command{
		Name:      "render",
		Usage:     "Render a request template with --vars into request JSON (never run; no cohort opened); pipe it to the leaf for its target",
		ArgsUsage: "NAME",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "vars", Usage: "Variable values: a JSON object keyed by variable name, or @FILE to read one; omitted variables take their defaults"},
			&cli.BoolFlag{Name: "json", Usage: "Output the result as a JSON envelope"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			jsonOut := cmd.Bool("json")
			if cmd.Args().Len() != 1 {
				return cliError(cmd, jsonOut, "CLI_INPUT", "usage: pulse templates render NAME [--vars JSON|@FILE]")
			}
			vars, err := parseTemplateVars(cmd.String("vars"))
			if err != nil {
				return cliError(cmd, jsonOut, "CLI_INPUT", "--vars: "+err.Error())
			}
			p, err := newPulse(ctx)
			if err != nil {
				return cliErrorFrom(cmd, jsonOut, "CLI_ERROR", err)
			}
			name := cmd.Args().First()
			r, err := p.RenderTemplate(name, vars)
			if err != nil {
				// Every PULSE_TEMPLATE_* refusal keeps its code and
				// details; CLI_ERROR is reached only by an uncoded error.
				return cliCodedError(cmd, jsonOut, "CLI_ERROR", err)
			}
			if jsonOut {
				return writeEnvelope(cmd.Writer, templateRendered{Name: name, Target: r.Target.String(), Rendered: r.JSON})
			}
			// Rendered.JSON verbatim (re-indented, never re-marshaled:
			// a re-marshal would drop explicit zeros), so the output
			// is a request file the target's leaf reads.
			var buf bytes.Buffer
			if err := json.Indent(&buf, r.JSON, "", "  "); err != nil {
				return cliError(cmd, jsonOut, "CLI_ERROR", err.Error())
			}
			buf.WriteByte('\n')
			_, err = cmd.Writer.Write(buf.Bytes())
			return err
		},
	}
}

// parseTemplateVars reads the --vars value: empty is no variables, a
// leading @ names a file holding the object, anything else is the
// object itself. Numbers decode as json.Number, so an integer reaches
// the render as the literal written (no float64 round trip).
func parseTemplateVars(raw string) (map[string]any, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	data := []byte(raw)
	if file, ok := strings.CutPrefix(raw, "@"); ok {
		// A side file resolved against the working directory, read
		// through an explicitly-constructed afero.NewOsFs() — the
		// side-file convention of cohort.go (--include-from) and
		// synth.go — never `os` directly.
		b, err := afero.ReadFile(afero.NewOsFs(), file)
		if err != nil {
			return nil, err
		}
		data = b
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var vars map[string]any
	if err := dec.Decode(&vars); err != nil {
		return nil, errNotVarsObject(err)
	}
	if vars == nil {
		return nil, errNotVarsObject(nil)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errNotVarsObject(nil)
	}
	return vars, nil
}

// errNotVarsObject is the --vars refusal for a value that is not one
// JSON object.
func errNotVarsObject(cause error) error {
	if cause != nil {
		return fmt.Errorf("want one JSON object keyed by variable name: %w", cause)
	}
	return stderrors.New("want one JSON object keyed by variable name")
}

// writeTemplateList is the human-readable listing: one line per
// template, then its shadowed copies and any fault.
func writeTemplateList(w io.Writer, items []pulse.TemplateSummary) {
	if len(items) == 0 {
		writeText(w, "No request templates (set PULSE_TEMPLATES_DIR).\n")
		return
	}
	for _, s := range items {
		target := s.Target.String()
		if target == "" {
			target = "-"
		}
		writeText(w, "%-30s %-9s %s\n", s.Name, target, s.Description)
		if len(s.Variables) > 0 {
			writeText(w, "  variables: %s\n", strings.Join(s.Variables, ", "))
		}
		if s.Path != "" {
			writeText(w, "  file: %s\n", s.Path)
		}
		for _, sh := range s.Shadows {
			writeText(w, "  shadows: %s\n", sh)
		}
		if s.Broken {
			writeText(w, "  broken: %s\n", s.Error)
		}
	}
}
