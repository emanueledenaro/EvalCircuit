package mcpserver

import (
	"encoding/json"
	"errors"
	"evalcircuit/internal/eval"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	maxMCPFileBytes = 64 * 1024 * 1024
	maxListedFiles  = 200
	maxListedDepth  = 4
	maxSniffedBytes = 8 * 1024 * 1024
)

var errNoFolder = errors.New("file names work only when the server is started with a folder: evalcircuit mcp --dir <folder>")

// folder is the only place on disk the server can touch. os.Root keeps every
// name inside it, symbolic links included. A nil folder refuses everything.
type folder struct{ root *os.Root }

func openFolder(dir string) (*folder, error) {
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open --dir: %w", err)
	}
	return &folder{root: root}, nil
}

func (f *folder) checkName(name string) (string, error) {
	if f == nil {
		return "", errNoFolder
	}
	clean := path.Clean(filepath.ToSlash(name))
	if !filepath.IsLocal(filepath.FromSlash(clean)) {
		return "", fmt.Errorf("%q is outside the folder; use a name relative to it, such as suite.json", name)
	}
	for _, part := range strings.Split(clean, "/") {
		if strings.HasPrefix(part, ".") {
			return "", fmt.Errorf("%q is a hidden file", name)
		}
	}
	if path.Ext(clean) != ".json" {
		return "", fmt.Errorf("%q is not a .json file", name)
	}
	return clean, nil
}

func (f *folder) read(name string) ([]byte, error) {
	clean, err := f.checkName(name)
	if err != nil {
		return nil, err
	}
	// Checked before opening: opening a named pipe waits for someone to write in it.
	info, err := f.root.Stat(clean)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", name)
	}
	file, err := f.root.Open(clean)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxMCPFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxMCPFileBytes {
		return nil, fmt.Errorf("%q is larger than %d MB", name, maxMCPFileBytes/1024/1024)
	}
	return b, nil
}

// create writes a new file and never replaces one.
func (f *folder) create(name string, data []byte) (string, error) {
	clean, err := f.checkName(name)
	if err != nil {
		return "", err
	}
	file, err := f.root.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("%q already exists; choose another name", name)
	}
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = f.root.Remove(clean)
		return "", err
	}
	return clean, nil
}

// checkNew fails early, before a long or paid run, when a report could not be saved.
func (f *folder) checkNew(name string) error {
	clean, err := f.checkName(name)
	if err != nil {
		return err
	}
	if _, err := f.root.Lstat(clean); err == nil {
		return fmt.Errorf("%q already exists; choose another name", name)
	}
	if info, err := f.root.Stat(path.Dir(clean)); err != nil || !info.IsDir() {
		return fmt.Errorf("the folder of %q does not exist", name)
	}
	return nil
}

// replaceSuite overwrites a file only when it already holds a suite, so a
// mistaken name cannot destroy a report, the human reviews or another file.
func (f *folder) replaceSuite(name string, data []byte) (string, error) {
	clean, err := f.checkName(name)
	if err != nil {
		return "", err
	}
	old, err := f.read(clean)
	if err != nil {
		return "", err
	}
	if kindOf(old) != "suite" {
		return "", fmt.Errorf("%q is not a suite, so it is not replaced; choose another name", name)
	}
	temp := strings.TrimSuffix(clean, ".json") + ".new.json"
	if _, err := f.create(temp, data); err != nil {
		return "", err
	}
	if err := f.root.Rename(temp, clean); err != nil {
		_ = f.root.Remove(temp)
		return "", err
	}
	return clean, nil
}

type listedFile struct {
	File  string `json:"file"`
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes"`
}

func (f *folder) list() ([]listedFile, bool, error) {
	if f == nil {
		return nil, false, errNoFolder
	}
	files, more := []listedFile{}, false
	err := fs.WalkDir(f.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == "." {
				return err
			}
			return nil // A folder that cannot be read does not hide the others.
		}
		if d.IsDir() {
			if name != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || strings.Count(name, "/") >= maxListedDepth) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || path.Ext(name) != ".json" || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if len(files) == maxListedFiles {
			more = true
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		item := listedFile{File: name, Kind: "too large to check", Bytes: info.Size()}
		if info.Size() <= maxSniffedBytes {
			if b, err := f.read(name); err == nil {
				item.Kind = kindOf(b)
			}
		}
		files = append(files, item)
		return nil
	})
	return files, more, err
}

// kindOf recognises the EvalCircuit files by their fields.
func kindOf(b []byte) string {
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		return "other"
	}
	has := func(name string) bool { _, ok := top[name]; return ok }
	switch {
	case has("trials") && has("stats"):
		return "report"
	case has("trials"):
		return "other"
	case has("cases") || has("graders") || has("objective") && has("name"):
		return "suite"
	}
	for key, value := range top {
		var r eval.Review
		if strings.Count(key, "/") >= 3 && json.Unmarshal(value, &r) == nil && r.Hash != "" {
			return "reviews"
		}
		break
	}
	return "other"
}

// text returns the JSON of a parameter given either inline or as a file name.
func (f *folder) text(name, inline, file string) (string, error) {
	switch {
	case inline != "" && file != "":
		return "", fmt.Errorf("give %s_json or %s_file, not both", name, name)
	case file != "":
		b, err := f.read(file)
		return string(b), err
	case len(inline) > maxMCPJSONBytes:
		return "", fmt.Errorf("%s_json exceeds %d bytes; save it in a file and use %s_file", name, maxMCPJSONBytes, name)
	}
	return inline, nil
}

func (f *folder) required(name, inline, file string) (string, error) {
	text, err := f.text(name, inline, file)
	if err == nil && text == "" {
		err = fmt.Errorf("%s_json or %s_file is required", name, name)
	}
	return text, err
}

func indented(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return append(b, '\n'), err
}
