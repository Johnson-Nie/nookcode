package plugins

import (
	"context"
	"path/filepath"
	"sort"
)

// Check validates and loads a single plugin directory without attaching it to a
// live registry, returning its discovered metadata (tools, commands, hooks).
func Check(ctx context.Context, dir string) (Info, error) {
	cleanDir := filepath.Clean(dir)
	name := filepath.Base(cleanDir)
	res := loadInitial(ctx, cleanDir, false)
	if res.err != nil {
		return res.manifest.info(name, "skipped", res.err.Error()), res.err
	}
	info := res.manifest.info(name, "loaded", "")
	for _, t := range res.plugin.tools {
		info.Tools = append(info.Tools, t.Name)
	}
	for _, c := range res.plugin.commands {
		info.Commands = append(info.Commands, c.Name)
	}
	if len(res.plugin.hookSet) > 0 {
		for ev := range res.plugin.hookSet {
			info.Hooks = append(info.Hooks, ev)
		}
		sort.Strings(info.Hooks)
	}
	return info, nil
}
