// Package docsconsolidate embeds the tusker-docs-consolidate skill so the
// binary ships it and `tusker install` places it next to the tusker skill.
package docsconsolidate

import (
	"embed"
	"io/fs"
	"sort"
)

// Name is the skill's install folder and front matter name.
const Name = "tusker-docs-consolidate"

//go:embed SKILL.md references
var embedded embed.FS

// File is one payload file, its path relative to the skill folder.
type File struct {
	Relative string
	Content  string
}

// Files returns the skill payload in path order.
func Files() ([]File, error) {
	var files []File
	err := fs.WalkDir(embedded, ".", func(current string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(embedded, current)
		if err != nil {
			return err
		}
		files = append(files, File{Relative: current, Content: string(raw)})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Relative < files[j].Relative })
	return files, err
}
