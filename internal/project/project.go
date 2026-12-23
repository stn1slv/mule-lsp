// Package project finds a Mule application on disk and indexes the names that
// its configuration files define and use.
package project

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stn1slv/mule-lsp/internal/mulexml"
)

const (
	mainFolder      = "src/main/mule"
	resourcesFolder = "src/main/resources"
	testFolder      = "src/test/munit"
)

// File is one configuration file. Doc is nil when Err is set.
type File struct {
	Path string // absolute
	Rel  string // from the project root, with forward slashes
	Doc  *mulexml.Document
	Err  error
	Test bool // an MUnit suite
}

// Project is a Mule application as it was when Load read it.
type Project struct {
	Root       string
	Files      []*File  // the files of src/main/mule, the files they import, then the MUnit suites
	Unreadable []string // imports that name no file of the project, each once
	Symbols    []Symbol
}

// Reader returns the text of a file. The language server reads open documents
// from the editor, and all other files from disk.
type Reader func(path string) (string, error)

// ReadDisk is the Reader for files on disk.
func ReadDisk(path string) (string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a file of the application
	if err != nil {
		return "", errors.Join(mulexml.ErrNotAnalysed, err)
	}
	return mulexml.Decode(data)
}

// FindRoot returns the nearest folder above path that holds src/main/mule. An
// application can be several folders below the workspace folder, so every file
// is looked up on its own.
func FindRoot(path string) (string, bool) {
	for folder := filepath.Dir(path); ; folder = filepath.Dir(folder) {
		if info, err := os.Stat(filepath.Join(folder, filepath.FromSlash(mainFolder))); err == nil && info.IsDir() {
			return folder, true
		}
		if folder == filepath.Dir(folder) {
			return "", false
		}
	}
}

// FindApplications returns the applications in folder and up to three folders
// below it, sorted by path.
func FindApplications(folder string) []string {
	var found []string
	root := filepath.Clean(folder)
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error { // the callback returns no error
		if err != nil || !entry.IsDir() {
			return nil //nolint:nilerr // a folder that cannot be read holds no application for us
		}
		rel, _ := filepath.Rel(root, path) // path is below root
		name := entry.Name()
		if path != root && (strings.HasPrefix(name, ".") || name == "target" || name == "node_modules" ||
			strings.Count(rel, string(filepath.Separator)) > 2) {
			return filepath.SkipDir
		}
		if info, err := os.Stat(filepath.Join(path, filepath.FromSlash(mainFolder))); err == nil && info.IsDir() {
			found = append(found, path)
			return filepath.SkipDir
		}
		return nil
	})
	return found
}

// Load reads the application in root. The open files can be new, so that they
// are not on disk yet.
func Load(root string, read Reader, open ...string) (*Project, error) {
	if read == nil {
		read = ReadDisk
	}
	p := &Project{Root: root}
	paths, err := xmlFiles(filepath.Join(root, filepath.FromSlash(mainFolder)))
	if err != nil {
		return nil, err
	}
	for _, path := range withOpen(paths, root, mainFolder, open) {
		p.add(path, read, false)
	}
	p.followImports(read)
	suites, err := xmlFiles(filepath.Join(root, filepath.FromSlash(testFolder)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, path := range withOpen(suites, root, testFolder, open) {
		p.add(path, read, true)
	}
	for _, file := range p.Files {
		if file.Doc != nil {
			p.Symbols = append(p.Symbols, symbols(file)...)
		}
	}
	return p, nil
}

func (p *Project) add(path string, read Reader, test bool) {
	rel, err := filepath.Rel(p.Root, path)
	if err != nil {
		rel = path
	}
	file := &File{Path: path, Rel: filepath.ToSlash(rel), Test: test}
	p.Files = append(p.Files, file)
	text, err := read(path)
	if err != nil {
		file.Err = err
		return
	}
	file.Doc, file.Err = mulexml.Parse(text)
}

// withOpen adds the open .xml files of a folder that are not in paths.
func withOpen(paths []string, root, folder string, open []string) []string {
	prefix := filepath.Join(root, filepath.FromSlash(folder)) + string(filepath.Separator)
	for _, path := range open {
		if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, ".xml") && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// File returns the file with this absolute path.
func (p *Project) File(path string) *File {
	for _, file := range p.Files {
		if file.Path == path {
			return file
		}
	}
	return nil
}

// followImports adds the project files that <import> elements name. An import
// that names no file of the project, such as one from a dependency jar, goes to
// Unreadable: jars are not read yet.
func (p *Project) followImports(read Reader) {
	for index := 0; index < len(p.Files); index++ { // imported files can import other files
		if p.Files[index].Doc == nil {
			continue
		}
		for _, name := range imports(p.Files[index].Doc) {
			path, ok := p.importedFile(name)
			switch {
			case !ok && !slices.Contains(p.Unreadable, name):
				p.Unreadable = append(p.Unreadable, name)
			case ok && !p.loaded(path):
				p.add(path, read, false)
			}
		}
	}
}

// loaded also finds a file under another spelling: a file system that ignores
// case opens common.xml for an import of Common.xml.
func (p *Project) loaded(path string) bool {
	info, err := os.Stat(path)
	return err == nil && slices.ContainsFunc(p.Files, func(file *File) bool {
		other, err := os.Stat(file.Path)
		return err == nil && os.SameFile(info, other)
	})
}

func imports(doc *mulexml.Document) []string {
	var names []string
	doc.Root.Walk(func(element *mulexml.Element) {
		if element.Space == core && element.Local == "import" {
			if file, ok := element.Attr("file"); ok {
				names = append(names, file.Value)
			}
		}
	})
	return names
}

func (p *Project) importedFile(name string) (string, bool) {
	// mule_lint.py also looks for a name that starts with "/" only in dependency jars.
	if strings.Contains(name, "${") || strings.HasPrefix(name, "/") {
		return "", false
	}
	for _, base := range []string{resourcesFolder, mainFolder} {
		path := filepath.Join(p.Root, filepath.FromSlash(base), filepath.FromSlash(name))
		rel, err := filepath.Rel(p.Root, path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, true
		}
	}
	return "", false
}

// xmlFiles lists the .xml files below a folder, sorted by path components, so
// that "a/b.xml" comes before "a-b.xml".
func xmlFiles(folder string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".xml") {
			paths = append(paths, path)
		}
		return nil
	})
	slices.SortFunc(paths, func(a, b string) int {
		separator := string(filepath.Separator)
		return slices.Compare(strings.Split(a, separator), strings.Split(b, separator))
	})
	return paths, err
}
