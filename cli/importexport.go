package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bassemZohdy/dastur/core"
	"github.com/bassemZohdy/dastur/studioclient"
)

// export writes the export file of some policies, or of all of them.
func (a *app) export(args []string) error {
	fs := a.flags("export")
	out := fs.String("o", "", "write the export file to `FILE` instead of standard output")
	profiles := fs.Bool("profiles", false, "include the custom profiles (always included when no ID is named)")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	raw, err := studio.Export(fs.Args(), *profiles)
	if err != nil {
		return err
	}
	var pretty json.RawMessage
	if b, err := json.MarshalIndent(raw, "", "  "); err == nil {
		pretty = b
	} else {
		pretty = raw
	}
	pretty = append(pretty, '\n')
	if *out == "" {
		_, err = a.out.Write(pretty)
		return err
	}
	if err := os.WriteFile(*out, pretty, 0o644); err != nil {
		return err
	}
	var env struct {
		Policies []json.RawMessage `json:"policies"`
	}
	_ = json.Unmarshal(raw, &env)
	fmt.Fprintf(a.out, "Exported %d policies to %s\n", len(env.Policies), *out)
	return nil
}

// importCmd brings an export file, a policy document, a DMN decision table
// file, a Cedar policy set or a Rego module into Studio as drafts. It never publishes.
func (a *app) importCmd(args []string) error {
	fs := a.flags("import")
	onExisting := fs.String("on-existing", "fail", "what to do with a policy that exists: fail, skip or replace")
	dryRun := fs.Bool("dry-run", false, "report what would happen and change nothing")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	profiles := fs.Bool("profiles", false, "also import the custom profiles of the file (needs the permission configure)")
	from := fs.String("from", "", "the language of FILE: dmn (a DMN decision table file), cedar (a Cedar policy set) or rego (a Rego module); default: a JSON export file, policy or array")
	namespace := fs.String("namespace", "", "with --from dmn, cedar or rego: the namespace of the drafts (the file names none)")
	policyID := fs.String("policy-id", "", "with --from cedar: the id of the draft (a Cedar file names none)")
	mapping := fs.String("mapping", "", "with --from cedar: a JSON or YAML file with the mapping of the request (spec/import-cedar.md); its policyId must agree with --policy-id when both are given")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 1 {
		return usageError{"name the file to import"}
	}
	switch *onExisting {
	case "fail", "skip", "replace":
	default:
		return usageError{"--on-existing is fail, skip or replace"}
	}
	switch *from {
	case "", "dmn", "cedar", "rego":
	default:
		return usageError{"--from is dmn, cedar or rego"}
	}
	if *namespace != "" && *from == "" {
		return usageError{"--namespace needs --from dmn, cedar or rego"}
	}
	if err := checkImportFlags(*from, *policyID, *mapping); err != nil {
		return err
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	rep, err := a.sendImport(studio, importArgs{
		file: fs.Arg(0), from: *from, namespace: *namespace, onExisting: *onExisting, dryRun: *dryRun, profiles: *profiles,
		policyID: *policyID, mapping: *mapping,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		a.printJSON(rep)
	} else {
		for _, l := range rep.Lines() {
			fmt.Fprintln(a.out, l)
		}
	}
	switch {
	case rep.Failed():
		if !*asJSON {
			fmt.Fprintln(a.out, failureNote(rep))
		}
		return errFailed
	case *dryRun:
		if !*asJSON {
			fmt.Fprintln(a.out, "Dry run: nothing was imported.")
		}
	case !*asJSON && !rep.Applied:
		fmt.Fprintln(a.out, "Nothing was imported: every policy was skipped, so there is no draft to review.")
	case !*asJSON:
		fmt.Fprintf(a.out, "Imported %d draft(s). Nothing is published; review and publish them in Studio or with dastur publish.\n", countDrafts(rep))
	}
	return nil
}

// checkImportFlags refuses --policy-id and --mapping where they do not apply:
// a Cedar file needs them, a Rego module names its own policies, and a DMN file
// takes neither.
func checkImportFlags(from, policyID, mapping string) error {
	switch {
	case (policyID != "" || mapping != "") && from == "rego":
		return usageError{"--policy-id and --mapping do not apply to --from rego: a Rego module names each policy by its rule"}
	case (policyID != "" || mapping != "") && from != "cedar":
		return usageError{"--policy-id and --mapping need --from cedar"}
	}
	return nil
}

// importArgs are the arguments of an import, as the command line gives them.
type importArgs struct {
	file, from, namespace, onExisting, policyID, mapping string
	dryRun, profiles                                     bool
}

// sendImport reads the file and sends it: a DMN file with from=dmn, a Cedar
// policy set with from=cedar, a Rego module with from=rego, else a JSON import.
func (a *app) sendImport(studio *studioclient.Client, in importArgs) (*studioclient.ImportReport, error) {
	switch in.from {
	case "dmn":
		body, err := os.ReadFile(in.file)
		if err != nil {
			return nil, err
		}
		return studio.ImportDMN(body, in.namespace, in.onExisting, in.dryRun)
	case "rego":
		body, err := os.ReadFile(in.file)
		if err != nil {
			return nil, err
		}
		return studio.ImportRego(body, in.namespace, in.onExisting, in.dryRun)
	case "cedar":
		source, err := os.ReadFile(in.file)
		if err != nil {
			return nil, err
		}
		body, err := cedarBody(source, in.policyID, in.mapping)
		if err != nil {
			return nil, err
		}
		return studio.ImportCedar(body, in.namespace, in.onExisting, in.dryRun)
	}
	body, err := readImportFile(in.file)
	if err != nil {
		return nil, err
	}
	return studio.Import(body, in.onExisting, in.dryRun, in.profiles)
}

// cedarBody is the body of a Cedar import: the policy set and its mapping,
// with the id of the draft. The id is --policy-id or the mapping's policyId;
// when both are given they must be equal. A Cedar file names no policy, so
// one of the two is required.
func cedarBody(source []byte, policyID, mappingFile string) (json.RawMessage, error) {
	mapping := map[string]any{}
	if mappingFile != "" {
		raw, err := readImportFile(mappingFile)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &mapping); err != nil {
			return nil, fmt.Errorf("%s: the mapping must be an object: %w", mappingFile, err)
		}
	}
	id, _ := mapping["policyId"].(string)
	switch {
	case policyID != "" && id != "" && policyID != id:
		return nil, usageError{fmt.Sprintf("--policy-id is %s but the mapping's policyId is %s: they differ", policyID, id)}
	case policyID != "":
		id = policyID
	case id == "":
		return nil, usageError{"a Cedar file names no policy: give --policy-id, or policyId in --mapping"}
	}
	mapping["policyId"] = id
	return json.Marshal(map[string]any{"source": string(source), "mapping": mapping})
}

// countDrafts counts the policies that were created or replaced.
func countDrafts(rep *studioclient.ImportReport) int {
	n := 0
	for _, p := range rep.Policies {
		if p.Action == "created" || p.Action == "replaced" {
			n++
		}
	}
	return n
}

// failureNote says what a failed import left behind. A refused unit fails
// the command, but the other units of a DMN or Rego file are stored when they
// are applied; a refused Cedar policy set is the whole file.
func failureNote(rep *studioclient.ImportReport) string {
	if !rep.Applied {
		return "Nothing was imported: fix what is reported and import again."
	}
	what := "the refused decisions were not imported"
	if rep.Source != nil {
		switch rep.Source.Language {
		case "cedar":
			what = "the refused policy set was not imported"
		case "rego":
			what = "the refused rules were not imported"
		}
	}
	return fmt.Sprintf("Imported %d draft(s); %s.", countDrafts(rep), what)
}

// readImportFile reads JSON, or a YAML policy document, as a request body.
func readImportFile(file string) (json.RawMessage, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(file)) {
	case ".yaml", ".yml":
		doc, err := core.ParseDocument(file, raw)
		if err != nil {
			return nil, err
		}
		return json.Marshal(doc)
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("%s is not JSON", file)
	}
	return raw, nil
}

// rules exports and imports the rules of a policy's top level rule set.
func (a *app) rules(args []string) error {
	if len(args) == 0 {
		return usageError{"rules export POLICY [-o FILE] | rules import POLICY FILE [--replace]"}
	}
	switch args[0] {
	case "export":
		return a.rulesExport(args[1:])
	case "import":
		return a.rulesImport(args[1:])
	}
	return usageError{fmt.Sprintf("unknown subcommand %q: export or import", args[0])}
}

func (a *app) rulesExport(args []string) error {
	fs := a.flags("rules export")
	out := fs.String("o", "", "write the rules file to `FILE` instead of standard output")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 1 {
		return usageError{"name the policy: dastur rules export POLICY"}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	rf, err := studio.ExportRules(fs.Arg(0))
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rf, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if *out == "" {
		_, err = a.out.Write(raw)
		return err
	}
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Exported %d rules of %s to %s\n", len(rf.Rules), fs.Arg(0), *out)
	return nil
}

func (a *app) rulesImport(args []string) error {
	fs := a.flags("rules import")
	replace := fs.Bool("replace", false, "replace the rules of the policy; by default the rules are added at the end")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 2 {
		return usageError{"name the policy and the file: dastur rules import POLICY FILE"}
	}
	raw, err := os.ReadFile(fs.Arg(1))
	if err != nil {
		return err
	}
	rf, err := studioclient.ParseRulesFile(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", fs.Arg(1), err)
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	res, err := studio.ImportRules(fs.Arg(0), rf, *replace)
	if err != nil {
		return err
	}
	verb := "added to the draft of"
	if *replace {
		verb = "replaced in the draft of"
	}
	fmt.Fprintf(a.out, "%d rules %s %s (revision %d)\n", len(rf.Rules), verb, fs.Arg(0), res.Revision)
	for _, r := range res.Renamed {
		fmt.Fprintf(a.out, "  rule %s was renamed %s: the policy has a rule with that id\n", r.From, r.To)
	}
	for _, e := range res.Errors {
		fmt.Fprintf(a.out, "  draft error: %s\n", e)
	}
	if len(res.Errors) > 0 {
		fmt.Fprintln(a.out, "The draft is saved with these errors; Studio will not publish it until they are fixed.")
	}
	return nil
}

// table exports and imports the rows of a policy's decision table as CSV.
func (a *app) table(args []string) error {
	if len(args) == 0 {
		return usageError{"table export POLICY [-o FILE] | table import POLICY FILE"}
	}
	switch args[0] {
	case "export":
		return a.tableExport(args[1:])
	case "import":
		return a.tableImport(args[1:])
	}
	return usageError{fmt.Sprintf("unknown subcommand %q: export or import", args[0])}
}

func (a *app) tableExport(args []string) error {
	fs := a.flags("table export")
	out := fs.String("o", "", "write the CSV to `FILE` instead of standard output")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 1 {
		return usageError{"name the policy: dastur table export POLICY"}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	raw, rows, err := studio.ExportTable(fs.Arg(0))
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = a.out.Write(raw)
		return err
	}
	if err := os.WriteFile(*out, raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Exported %d rows of %s to %s\n", rows, fs.Arg(0), *out)
	return nil
}

func (a *app) tableImport(args []string) error {
	fs := a.flags("table import")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 2 {
		return usageError{"name the policy and the file: dastur table import POLICY FILE"}
	}
	raw, err := os.ReadFile(fs.Arg(1))
	if err != nil {
		return err
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	res, err := studio.ImportTable(fs.Arg(0), raw)
	if err != nil {
		return fmt.Errorf("%s: %w", fs.Arg(1), err)
	}
	fmt.Fprintf(a.out, "%d rows replaced in the draft of %s (revision %d)\n", res.Rows, fs.Arg(0), res.Revision)
	for _, e := range res.Errors {
		fmt.Fprintf(a.out, "  draft error: %s\n", e)
	}
	if len(res.Errors) > 0 {
		fmt.Fprintln(a.out, "The draft is saved with these errors; Studio will not publish it until they are fixed.")
	}
	return nil
}
