// Command workspace reads the checked-in module graph for CI, candidate
// archives, and releases. Run it with the repoarch module's Go dependencies.
package main

import (
	"bytes"
	"cmp"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"
)

const modulePrefix = "github.com/Tangerg/scope/"

type member struct {
	dir      string
	manifest *modfile.File
	peers    []*member
}

type workspace struct {
	members []*member
	byPath  map[string]*member
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: workspace {affected ROOT BASE HEAD | release-plan ROOT | release-pins ROOT BASE | stage TREE PROXY VERSION}")
	}
	root, err := os.OpenRoot(args[1])
	if err != nil {
		return err
	}
	defer root.Close()
	graph, err := loadWorkspace(root)
	if err != nil {
		return err
	}
	switch {
	case args[0] == "affected" && len(args) == 4:
		return graph.affected(root.Name(), args[2], args[3])
	case args[0] == "release-plan" && len(args) == 2:
		return graph.releasePlan(root.Name())
	case args[0] == "release-pins" && len(args) == 3:
		return graph.releasePins(root, args[2])
	case args[0] == "stage" && len(args) == 4:
		return graph.stage(root, args[2], args[3])
	default:
		return fmt.Errorf("invalid workspace command: %v", args)
	}
}

func loadWorkspace(root *os.Root) (workspace, error) {
	data, err := root.ReadFile("go.work")
	if err != nil {
		return workspace{}, err
	}
	work, err := modfile.ParseWork("go.work", data, nil)
	if err != nil {
		return workspace{}, err
	}
	if len(work.Use) == 0 || len(work.Replace) != 0 {
		return workspace{}, errors.New("go.work must list modules without replacements")
	}
	graph := workspace{byPath: make(map[string]*member, len(work.Use))}
	for _, use := range work.Use {
		dir := filepath.Clean(use.Path)
		if !filepath.IsLocal(use.Path) || dir == "." {
			return workspace{}, fmt.Errorf("go.work member must be a repository subdirectory: %s", use.Path)
		}
		filename := filepath.Join(dir, "go.mod")
		data, err := root.ReadFile(filename)
		if err != nil {
			return workspace{}, err
		}
		manifest, err := modfile.Parse(filename, data, nil)
		if err != nil {
			return workspace{}, err
		}
		want := modulePrefix + filepath.ToSlash(dir)
		if manifest.Module == nil || manifest.Module.Mod.Path != want {
			return workspace{}, fmt.Errorf("%s must declare module %s", filename, want)
		}
		if len(manifest.Replace) != 0 {
			return workspace{}, fmt.Errorf("%s must not replace dependencies", filename)
		}
		if _, duplicate := graph.byPath[want]; duplicate {
			return workspace{}, fmt.Errorf("go.work lists %s more than once", dir)
		}
		m := &member{dir: dir, manifest: manifest}
		graph.members = append(graph.members, m)
		graph.byPath[want] = m
	}
	slices.SortFunc(graph.members, func(left, right *member) int {
		return cmp.Compare(left.dir, right.dir)
	})
	for _, m := range graph.members {
		for _, requirement := range m.manifest.Require {
			if peer := graph.byPath[requirement.Mod.Path]; peer != nil {
				m.peers = append(m.peers, peer)
			}
		}
	}
	return graph, nil
}

func (w workspace) affected(root, base, head string) error {
	// NUL separators preserve unquoted path bytes, and treating a rename as
	// deletion plus addition includes consumers on both sides of the move.
	command := exec.Command("git", "-C", root, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=ACDMTUXB", base+"..."+head, "--")
	command.Stderr = os.Stderr
	changed, err := command.Output()
	if err != nil {
		return fmt.Errorf("list changed files: %w", err)
	}
	selected := make(map[*member]bool)
	var queue []*member
	selectAll := false
	for filename := range strings.SplitSeq(string(changed), "\x00") {
		switch {
		case filename == "go.work", filename == "go.work.sum", filename == ".golangci.yml",
			strings.HasPrefix(filename, ".github/"), strings.HasPrefix(filename, "scripts/"),
			strings.HasPrefix(filename, "dev/repoarch/cmd/"):
			selectAll = true
		default:
			for dir := filename; dir != "."; dir = path.Dir(dir) {
				if owner := w.byPath[modulePrefix+dir]; owner != nil {
					if !selected[owner] {
						selected[owner] = true
						queue = append(queue, owner)
					}
					break
				}
			}
		}
	}
	consumers := make(map[*member][]*member)
	for _, m := range w.members {
		for _, peer := range m.peers {
			consumers[peer] = append(consumers[peer], m)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, consumer := range consumers[queue[i]] {
			if !selected[consumer] {
				selected[consumer] = true
				queue = append(queue, consumer)
			}
		}
	}
	for _, m := range w.members {
		if selectAll || selected[m] {
			if _, err := fmt.Println(m.dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w workspace) releasePlan(root string) error {
	layers := make(map[*member]int, len(w.members))
	visiting := make(map[*member]bool)
	var layerOf func(*member) (int, error)
	layerOf = func(m *member) (int, error) {
		if layer, known := layers[m]; known {
			return layer, nil
		}
		if visiting[m] {
			return 0, fmt.Errorf("internal module dependency cycle at %s", m.dir)
		}
		visiting[m] = true
		var layer int
		for _, peer := range m.peers {
			depth, err := layerOf(peer)
			if err != nil {
				return 0, err
			}
			layer = max(layer, depth+1)
		}
		delete(visiting, m)
		layers[m] = layer
		return layer, nil
	}
	for _, m := range w.members {
		if _, err := layerOf(m); err != nil {
			return err
		}
	}
	ordered := slices.Clone(w.members)
	slices.SortStableFunc(ordered, func(left, right *member) int {
		return cmp.Compare(layers[left], layers[right])
	})
	for _, m := range ordered {
		peers := make([]string, 0, len(m.peers))
		for _, peer := range m.peers {
			peers = append(peers, peer.manifest.Module.Mod.Path)
		}
		if _, err := fmt.Printf("%d\t%s\t%s\t%s\n", layers[m], m.manifest.Module.Mod.Path, filepath.Join(root, m.dir), strings.Join(peers, " ")); err != nil {
			return err
		}
	}
	return nil
}

// A successful candidate run already exercised every peer at the same source
// revision. Only the internal version and its two hashes can be substituted.
// Any other input change needs the normal checks, including changes to go.work.
func (w workspace) releasePins(root *os.Root, base string) error {
	changed, diffErr := exec.Command("git", "-C", root.Name(), "diff", "--no-renames", "--name-only", "-z", base, "HEAD", "--").Output()
	if diffErr != nil {
		return fmt.Errorf("inspect release changes: %w", diffErr)
	}
	var version string
	for _, m := range w.members {
		for _, req := range m.manifest.Require {
			if w.byPath[req.Mod.Path] == nil {
				continue
			}
			if version == "" {
				version = req.Mod.Version
			}
			if req.Mod.Version != version {
				return nil
			}
		}
	}
	if version == "" || len(changed) == 0 {
		return nil
	}
	for filename := range strings.SplitSeq(string(changed[:len(changed)-1]), "\x00") {
		if w.byPath[modulePrefix+path.Dir(filename)] == nil || (path.Base(filename) != "go.mod" && path.Base(filename) != "go.sum") {
			return nil
		}
		previous, err := exec.Command("git", "-C", root.Name(), "show", base+":"+filename).Output()
		if err != nil {
			return fmt.Errorf("read original %s: %w", filename, err)
		}
		current, err := root.ReadFile(filename)
		if err != nil {
			return err
		}
		if path.Base(filename) == "go.sum" {
			if w.externalSums(previous) != w.externalSums(current) {
				return nil
			}
			continue
		}
		manifest, err := modfile.Parse(filename, previous, nil)
		if err != nil {
			return err
		}
		expected, err := w.pin(manifest, version)
		if err != nil {
			return err
		}
		if !bytes.Equal(expected, current) {
			return nil
		}
	}
	_, err := fmt.Println(version)
	return err
}

func (w workspace) externalSums(data []byte) string {
	var external strings.Builder
	for line := range strings.Lines(string(data)) {
		name, _, _ := strings.Cut(line, " ")
		if w.byPath[name] == nil {
			external.WriteString(line)
		}
	}
	return external.String()
}

func (w workspace) pin(manifest *modfile.File, version string) ([]byte, error) {
	for _, req := range manifest.Require {
		if w.byPath[req.Mod.Path] != nil {
			if err := manifest.AddRequire(req.Mod.Path, version); err != nil {
				return nil, err
			}
		}
	}
	return manifest.Format()
}

func (w workspace) stage(root *os.Root, proxy, version string) error {
	for _, m := range w.members {
		if err := module.Check(m.manifest.Module.Mod.Path, version); err != nil {
			return err
		}
	}
	info, err := jsonv2.Marshal(struct {
		Version string
		Time    time.Time
	}{version, time.Unix(0, 0).UTC()})
	if err != nil {
		return err
	}
	for _, m := range w.members {
		data, err := w.pin(m.manifest, version)
		if err != nil {
			return err
		}
		if err := root.WriteFile(filepath.Join(m.dir, "go.mod"), data, 0644); err != nil {
			return err
		}
		if err := archive(root.Name(), proxy, m, version, data, info); err != nil {
			return err
		}
		if _, err := fmt.Println(m.dir); err != nil {
			return err
		}
	}
	return nil
}

func archive(root, proxy string, m *member, version string, manifest, info []byte) error {
	modulePath := m.manifest.Module.Mod.Path
	escaped, err := module.EscapePath(modulePath)
	if err != nil {
		return err
	}
	dir := filepath.Join(proxy, filepath.FromSlash(escaped), "@v")
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	for suffix, body := range map[string][]byte{"list": []byte(version + "\n"), version + ".info": info, version + ".mod": manifest} {
		if err = os.WriteFile(filepath.Join(dir, suffix), body, 0644); err != nil {
			return err
		}
	}
	output, err := os.Create(filepath.Join(dir, version+".zip"))
	if err != nil {
		return err
	}
	err = modzip.CreateFromDir(output, module.Version{Path: modulePath, Version: version}, filepath.Join(root, m.dir))
	closeErr := output.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", modulePath, err)
	}
	return closeErr
}
