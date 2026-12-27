package launchplan

// The --environment document's two fields, as they appear in messages.
const (
	EnvironmentPathField   = "path"
	EnvironmentPluginField = "plugin_dirs"
)

// CheckEnvironmentDirs checks every directory against the filesystem, then
// reads each plugin directory's manifest, and returns the plugin names in
// order. Dispatch runs it before anything is created; it takes only paths so
// a later check of a recorded environment can run it again.
func CheckEnvironmentDirs(pathDirs, pluginDirs []string) ([]string, error) {
	for _, list := range []struct {
		field string
		dirs  []string
	}{
		{EnvironmentPathField, pathDirs},
		{EnvironmentPluginField, pluginDirs},
	} {
		for _, dir := range list.dirs {
			if err := CheckEnvironmentDir(dir); err != nil {
				return nil, EnvironmentUnusable("%s directory %s %v", list.field, QuoteEntry(dir), err)
			}
		}
	}
	names := make([]string, 0, len(pluginDirs))
	owner := make(map[string]string, len(pluginDirs))
	for _, dir := range pluginDirs {
		name, err := ReadPluginName(dir)
		if err != nil {
			return nil, EnvironmentUnusable("%s directory %s: %v", EnvironmentPluginField, QuoteEntry(dir), err)
		}
		if prev, dup := owner[name]; dup {
			return nil, EnvironmentUnusable("%s directories %s and %s both name the plugin %s", EnvironmentPluginField, QuoteEntry(prev), QuoteEntry(dir), QuoteEntry(name))
		}
		owner[name] = dir
		names = append(names, name)
	}
	return names, nil
}
