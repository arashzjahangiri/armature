// Package index finds the workspace and decides which files are worth
// parsing. It is the only place that touches the filesystem.
package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arashzjahangiri/armature/internal/core"
	"github.com/arashzjahangiri/armature/internal/parser"
)

// MaxFilesCeiling caps an automatic file budget. A workspace larger than this
// is almost certainly a monorepo the caller meant to narrow down.
const MaxFilesCeiling = 50000

// maxFileBytes skips minified bundles and vendored blobs, which cost tokens
// and teach the graph nothing.
const maxFileBytes = 1 << 20

// rootMarkers identify the top of a project, in no particular priority: the
// nearest one wins.
var rootMarkers = []string{".git", "go.mod", "package.json", "Cargo.toml", "composer.json", "pom.xml", "build.gradle", "pyproject.toml"}

var skipDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".idea": true, ".vs": true, ".vscode": true,
	"node_modules": true, "bower_components": true, "vendor": true, "target": true,
	"bin": true, "obj": true, "dist": true, "build": true, "out": true,
	"__pycache__": true, ".venv": true, "venv": true, ".tox": true, ".mypy_cache": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".gradle": true,
	"coverage": true, ".pytest_cache": true, ".armature": true, "packages": true,
}

// File is one indexable source file.
type File struct {
	Abs      string
	Rel      string
	Language string
	Size     int64
	IsTest   bool
}

// ErrUnsafeRoot is returned when the resolved root would sweep in a home
// directory or a whole drive.
var ErrUnsafeRoot = errors.New("refusing to index a home directory or filesystem root")

// FindRoot walks up from a starting path to the nearest project marker. It
// refuses a root that is the user's home directory or a filesystem root,
// because indexing either is never what the caller meant.
func FindRoot(start string) (string, error) {
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		abs = filepath.Dir(abs)
	}

	for dir := abs; ; {
		if isUnsafeRoot(dir) {
			break
		}
		if hasMarker(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	// No marker anywhere up the tree: the starting directory itself is the
	// workspace, provided it is not somewhere catastrophic.
	if isUnsafeRoot(abs) {
		return "", fmt.Errorf("%w: %s", ErrUnsafeRoot, abs)
	}
	return abs, nil
}

func hasMarker(dir string) bool {
	for _, marker := range rootMarkers {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.sln"))
	return err == nil && len(matches) > 0
}

func isUnsafeRoot(dir string) bool {
	clean := filepath.Clean(dir)
	if parent := filepath.Dir(clean); parent == clean {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	return strings.EqualFold(filepath.Clean(home), clean)
}

// Walk collects indexable files under root. When maxFiles is zero the budget
// is automatic; either way production sources are taken before tests, so a
// truncated index still contains the code the caller is most likely asking
// about.
func Walk(root string, maxFiles int) ([]File, error) {
	if maxFiles <= 0 || maxFiles > MaxFilesCeiling {
		maxFiles = MaxFilesCeiling
	}

	var files []File
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			// An unreadable subtree is not a reason to abandon the index.
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != root && shouldSkipDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}

		language := parser.LanguageOf(path)
		if language == "" {
			return nil
		}
		info, statErr := entry.Info()
		if statErr != nil || info.Size() > maxFileBytes || info.Size() == 0 {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		normalized := core.NormalizePath(rel)
		files = append(files, File{
			Abs:      path,
			Rel:      normalized,
			Language: language,
			Size:     info.Size(),
			IsTest:   IsTestPath(normalized),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sortForBudget(files)
	if len(files) > maxFiles {
		files = files[:maxFiles]
	}
	return files, nil
}

func shouldSkipDir(name string) bool {
	return skipDirs[name] || (strings.HasPrefix(name, ".") && name != ".")
}

// sortForBudget puts production sources first and tests last, then orders by
// path so a truncated index is deterministic.
func sortForBudget(files []File) {
	sort.Slice(files, func(i, j int) bool {
		if files[i].IsTest != files[j].IsTest {
			return !files[i].IsTest
		}
		return files[i].Rel < files[j].Rel
	})
}

var testMarkers = []string{"_test.", ".test.", ".spec.", "test_"}

// IsTestPath recognises test files by the conventions of the languages we
// index.
func IsTestPath(rel string) bool {
	lower := strings.ToLower(rel)
	base := filepath.Base(lower)
	for _, marker := range testMarkers {
		if strings.Contains(base, marker) {
			return true
		}
	}
	for _, segment := range strings.Split(lower, "/") {
		if segment == "test" || segment == "tests" || segment == "__tests__" || segment == "spec" {
			return true
		}
	}
	return strings.HasSuffix(base, "tests.cs") || strings.HasSuffix(base, "test.cs")
}
