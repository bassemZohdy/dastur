package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/bassemZohdy/dastur/core/model"
	"github.com/bassemZohdy/dastur/studioclient"
)

// modelsDir is the directory of a sync checkout that holds model
// declarations (FEAT-021.8): DIRECTORY/models/*.yaml.
const modelsDir = "models"

// declared is one model file of a checkout.
type declared struct {
	file string
	decl *model.Declaration
}

// readModelFile reads and validates one declaration file.
func readModelFile(file string) (*model.Declaration, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	d, err := model.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if d.Version == 0 {
		d.Version = 1 // Studio assigns the version
	}
	if issues := d.Validate(); len(issues) > 0 {
		var parts []string
		for _, is := range issues {
			parts = append(parts, is.Code+" "+is.Path+": "+is.Message)
		}
		return nil, fmt.Errorf("%s is not a valid model declaration: %s", file, strings.Join(parts, "; "))
	}
	return d, nil
}

// modelFiles lists the declaration files of a checkout and reads them. A
// name used by two files stops the run.
func modelFiles(dir string) ([]declared, error) {
	var out []declared
	root := filepath.Join(dir, modelsDir)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seen := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".yaml", ".yml", ".json":
		default:
			continue
		}
		file := filepath.Join(root, name)
		d, err := readModelFile(file)
		if err != nil {
			return nil, err
		}
		if other, dup := seen[d.Name]; dup {
			return nil, fmt.Errorf("%s and %s both declare the model %s", other, file, d.Name)
		}
		seen[d.Name] = file
		out = append(out, declared{file, d})
	}
	return out, nil
}

// storedModel returns the latest declaration of a model in Studio, or nil
// when Studio has none.
func storedModel(studio *studioclient.Client, name string) (*model.Declaration, error) {
	var raw json.RawMessage
	status, err := studio.Call(http.MethodGet, "/v1/models/"+url.PathEscape(name), nil, &raw)
	if status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return model.Parse(raw)
}

// sameModel reports whether two declarations say the same, whatever their
// versions: the one in Studio carries the version Studio gave it.
func sameModel(a, b *model.Declaration) bool {
	x, y := *a, *b
	x.Version, y.Version = 0, 0
	jx, _ := json.Marshal(x)
	jy, _ := json.Marshal(y)
	var vx, vy any
	_ = json.Unmarshal(jx, &vx)
	_ = json.Unmarshal(jy, &vy)
	return reflect.DeepEqual(vx, vy)
}

// modelEntry is what sync did, or would do, to one declaration.
type modelEntry struct {
	File    string `json:"file"`
	Name    string `json:"name"`
	Action  string `json:"action"` // create, update, unchanged, refused
	Version int    `json:"version,omitempty"`
	Message string `json:"message,omitempty"`
}

// putModel sends a declaration and returns the version Studio stored.
func putModel(studio *studioclient.Client, d *model.Declaration) (*model.Declaration, error) {
	var stored json.RawMessage
	if _, err := studio.Call(http.MethodPut, "/v1/models/"+url.PathEscape(d.Name), d, &stored); err != nil {
		return nil, err
	}
	return model.Parse(stored)
}

// models is the command: models list | get NAME | put FILE.
func (a *app) models(args []string) error {
	if len(args) == 0 {
		return usageError{"models list | models get NAME | models put FILE"}
	}
	switch args[0] {
	case "list":
		return a.modelsList(args[1:])
	case "get":
		return a.modelsGet(args[1:])
	case "put":
		return a.modelsPut(args[1:])
	}
	return usageError{fmt.Sprintf("unknown subcommand %q: list, get or put", args[0])}
}

func (a *app) modelsList(args []string) error {
	fl := a.flags("models list")
	asJSON := fl.Bool("json", false, "print the declarations as JSON")
	studioURL := fl.String("studio", "", "the Studio `URL` (default: "+EnvStudioURL+")")
	if err := fl.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	var list struct {
		Models []*model.Declaration `json:"models"`
	}
	if _, err := studio.Call(http.MethodGet, "/v1/models", nil, &list); err != nil {
		return err
	}
	if *asJSON {
		a.printJSON(list)
		return nil
	}
	sort.Slice(list.Models, func(i, j int) bool { return list.Models[i].Name < list.Models[j].Name })
	for _, m := range list.Models {
		state := ""
		if m.Disabled {
			state = " (disabled)"
		}
		fmt.Fprintf(a.out, "%s@%d  %s, %s, %s%s\n", m.Name, m.Version, m.Kind, m.Locality, m.PinnedModel, state)
	}
	if len(list.Models) == 0 {
		fmt.Fprintln(a.out, "no models are declared")
	}
	return nil
}

func (a *app) modelsGet(args []string) error {
	fl := a.flags("models get")
	studioURL := fl.String("studio", "", "the Studio `URL` (default: "+EnvStudioURL+")")
	if err := fl.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fl.NArg() != 1 {
		return usageError{"name the model: dastur models get NAME"}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	var d json.RawMessage
	if _, err := studio.Call(http.MethodGet, "/v1/models/"+url.PathEscape(fl.Arg(0)), nil, &d); err != nil {
		return err
	}
	var v any
	_ = json.Unmarshal(d, &v)
	a.printJSON(v)
	return nil
}

func (a *app) modelsPut(args []string) error {
	fl := a.flags("models put")
	studioURL := fl.String("studio", "", "the Studio `URL` (default: "+EnvStudioURL+")")
	if err := fl.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fl.NArg() != 1 {
		return usageError{"name the declaration file: dastur models put FILE"}
	}
	d, err := readModelFile(fl.Arg(0))
	if err != nil {
		return err
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	cur, err := storedModel(studio, d.Name)
	if err != nil {
		return err
	}
	if cur != nil && sameModel(cur, d) {
		fmt.Fprintf(a.out, "%s is unchanged at version %d\n", d.Name, cur.Version)
		return nil
	}
	stored, err := putModel(studio, d)
	if err != nil {
		if se, refused := studioclient.Refused(err); refused {
			fmt.Fprintf(a.err, "Studio refused %s: %s\n", d.Name, se.Message)
			return errFailed
		}
		return err
	}
	fmt.Fprintf(a.out, "%s is stored as version %d\n", d.Name, stored.Version)
	return nil
}

// syncModels brings the declarations of a checkout into Studio before its
// policies, so that the policies are checked against them. With dryRun it
// only says what would happen.
func (a *app) syncModels(studio *studioclient.Client, files []declared, dryRun bool, say func(string, ...any)) ([]modelEntry, int, error) {
	out := []modelEntry{}
	refused := 0
	for _, f := range files {
		e := modelEntry{File: f.file, Name: f.decl.Name}
		cur, err := storedModel(studio, f.decl.Name)
		if err != nil {
			return out, refused, err
		}
		switch {
		case cur != nil && sameModel(cur, f.decl):
			e.Action, e.Version = "unchanged", cur.Version
			say("%s: model %s is unchanged at version %d\n", f.file, e.Name, cur.Version)
		case dryRun:
			e.Action = "create"
			if cur != nil {
				e.Action, e.Version = "update", cur.Version
			}
			say("%s: model %s would be %sd\n", f.file, e.Name, e.Action)
		default:
			e.Action = "create"
			if cur != nil {
				e.Action = "update"
			}
			stored, err := putModel(studio, f.decl)
			if se, bad := studioclient.Refused(err); bad {
				e.Action, e.Message = "refused", se.Message
				refused++
				say("%s: model %s is refused: %s\n", f.file, e.Name, se.Message)
			} else if err != nil {
				return out, refused, err
			} else {
				e.Version = stored.Version
				say("%s: model %s is stored as version %d\n", f.file, e.Name, stored.Version)
			}
		}
		out = append(out, e)
	}
	return out, refused, nil
}
