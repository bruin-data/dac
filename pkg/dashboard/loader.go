package dashboard

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	sem "github.com/bruin-data/bruin/semantic-engine"
	"gopkg.in/yaml.v3"

	"github.com/bruin-data/dac/schemas"
)

// LoadDir discovers and loads all dashboard files from the project's dashboards directory.
func LoadDir(dir string, opts ...TSXOption) ([]*Dashboard, error) {
	paths := ResolveProjectPaths(dir)
	semanticModels, err := loadSemanticModels(paths)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(paths.DashboardDir)
	if err != nil {
		return nil, fmt.Errorf("reading dashboard directory: %w", err)
	}

	var dashboards []*Dashboard
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}

		path := filepath.Join(paths.DashboardDir, entry.Name())
		name := entry.Name()

		switch {
		case isYAMLFile(name):
			d, err := loadFileWithContext(path, paths, semanticModels)
			if err != nil {
				return nil, fmt.Errorf("loading %s: %w", name, err)
			}
			dashboards = append(dashboards, d)

		case IsTSXFile(name):
			d, err := loadTSXFileWithContext(path, paths, semanticModels, opts...)
			if err != nil {
				return nil, fmt.Errorf("loading %s: %w", name, err)
			}
			dashboards = append(dashboards, d)
		}
	}

	return dashboards, nil
}

// LoadOneByName finds a dashboard by name using a two-pass approach:
// first a cheap metadata scan (no query execution) to find the file path,
// then a full load of just that one file. Returns nil, nil if not found.
func LoadOneByName(dir, name string, opts ...TSXOption) (*Dashboard, error) {
	// Pass 1: find the file path without executing queries.
	metaDashboards, err := LoadDir(dir) // no opts = no query backend
	if err != nil {
		return nil, err
	}

	var filePath string
	for _, d := range metaDashboards {
		if d.Name == name {
			filePath = d.FilePath
			break
		}
	}
	if filePath == "" {
		return nil, nil
	}

	paths := ResolveProjectPaths(dir)
	semanticModels, err := loadSemanticModels(paths)
	if err != nil {
		return nil, err
	}

	// Pass 2: load just that file with query execution if needed.
	if IsTSXFile(filepath.Base(filePath)) {
		return loadTSXFileWithContext(filePath, paths, semanticModels, opts...)
	}
	return loadFileWithContext(filePath, paths, semanticModels)
}

// LoadFile loads a single dashboard YAML file.
func LoadFile(path string) (*Dashboard, error) {
	paths := ResolveProjectPathsForFile(path)
	semanticModels, err := loadSemanticModels(paths)
	if err != nil {
		return nil, err
	}
	return loadFileWithContext(path, paths, semanticModels)
}

// LoadDefinition loads YAML/JSON with parsed semantic models.
func LoadDefinition(data []byte, models map[string]*sem.Model) (*Dashboard, error) {
	return loadDefinition(data, "", ProjectPaths{}, semanticModelSet{models: models})
}

func loadFileWithContext(path string, paths ProjectPaths, semanticModels semanticModelSet) (*Dashboard, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading file: %w", err)
	}
	return loadDefinition(data, path, paths, semanticModels)
}

func loadDefinition(data []byte, path string, paths ProjectPaths, semanticModels semanticModelSet) (*Dashboard, error) {
	if err := schemas.ValidateYAML(schemas.DashboardV1ID, data); err != nil {
		return nil, err
	}

	var d Dashboard
	if err := yaml.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("parsing YAML: %w", err)
	}
	if d.Schema == "" {
		d.Schema = schemas.DashboardV1ID
	}

	d.FilePath = path
	d.FileType = "yaml"
	d.SetProjectContext(paths.RootDir, semanticModels.models, semanticModels.invalid)

	postProcessDashboard(&d)

	return &d, nil
}

// readQueryFile reads a .sql file relative to the dashboard; used by the TSX include() helper.
func readQueryFile(baseDir, relPath string) (string, error) {
	path := filepath.Join(baseDir, relPath)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading query file %s: %w", relPath, err)
	}
	return string(data), nil
}

func isYAMLFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yml" || ext == ".yaml"
}

func postProcessDashboard(d *Dashboard) {
	for i := range d.Rows {
		for j := range d.Rows[i].Widgets {
			w := &d.Rows[i].Widgets[j]
			// Tabs are complete widgets: derive each tab's encoding on its own.
			for k := range w.Tabs {
				postProcessWidget(d, &w.Tabs[k])
				defaultAnnotations(d, &w.Tabs[k])
			}
			postProcessWidget(d, w)
			defaultAnnotations(d, w)
		}
	}
}

// defaultAnnotations gives a chart that doesn't choose its annotations every dashboard source.
func defaultAnnotations(d *Dashboard, w *Widget) {
	if w.Annotations != nil || len(d.Annotations) == 0 || !w.AcceptsAnnotations() {
		return
	}
	w.Annotations = slices.Sorted(maps.Keys(d.Annotations))
}

// postProcessWidget fills x/y for a semantic widget (or tab) that omits them.
func postProcessWidget(d *Dashboard, w *Widget) {
	defer d.inheritWidgetFormats(w)
	// A named query fills x/y only if the widget came without them.
	hasEncoding := w.XField() != "" || len(w.YFields()) > 0
	if w.Dimension != "" && len(w.MetricRefs) > 0 {
		if x := defaultSemanticDimensionAlias(d, w); x != "" && w.XField() == "" {
			w.X = newAxisField(x)
		}
		if len(w.YFields()) == 0 {
			w.Y = newAxisFields(w.MetricRefs)
		}
	}

	if w.QueryRef == "" || hasEncoding {
		return
	}
	q, ok := d.Queries[w.QueryRef]
	if !ok || !q.IsSemantic() {
		return
	}
	if len(q.Dimensions) == 1 {
		w.X = newAxisField(q.Dimensions[0].Name)
	}
	if len(q.Metrics) > 0 {
		w.Y = newAxisFields(append([]string(nil), q.Metrics...))
	}
}

func defaultSemanticDimensionAlias(d *Dashboard, w *Widget) string {
	if w.Model != "" || d.Model != "" {
		return w.Dimension
	}
	return ""
}
