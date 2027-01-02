// Package plugindir provides standalone inspection of destination config.yaml
// plugins.dir settings without pulling in runtime persistence or SQLite.
package plugindir

import (
	"errors"

	"gopkg.in/yaml.v3"
)

const MaxDestinationConfigBytes = 4 << 20

// ErrUnavailable indicates the destination directory or config.yaml could not
// be verified safely.
var ErrUnavailable = errors.New("plugin directory configuration unavailable")

// EffectiveConfigPluginDir decodes raw YAML/JSON into an effective map and
// returns plugins.dir (if present as a string).
func EffectiveConfigPluginDir(raw []byte) (string, bool, error) {
	if len(raw) == 0 || len(raw) > MaxDestinationConfigBytes {
		return "", false, ErrUnavailable
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil || doc == nil {
		return "", false, ErrUnavailable
	}
	pluginsRaw, exists := doc["plugins"]
	if !exists || pluginsRaw == nil {
		return "", false, nil
	}
	pluginsMap, ok := pluginsRaw.(map[string]any)
	if !ok {
		return "", false, ErrUnavailable
	}
	dirRaw, exists := pluginsMap["dir"]
	if !exists || dirRaw == nil {
		return "", false, nil
	}
	dirStr, ok := dirRaw.(string)
	if !ok {
		return "", false, ErrUnavailable
	}
	return dirStr, true, nil
}
