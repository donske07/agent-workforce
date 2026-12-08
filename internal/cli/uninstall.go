package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func removeManifestFiles(manifest *Manifest, t installTarget) ([]string, []string) {
	removed := []string{}
	errs := []string{}
	for _, record := range manifest.Agents {
		paths, err := uninstallAgentPaths(record, t)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		removePaths(paths, &removed, &errs)
	}
	for _, record := range manifest.Skills {
		if record.Path == "" {
			continue
		}
		if !pathWithin(t.skillsDir(), record.Path) {
			errs = append(errs, fmt.Sprintf("refusing to remove skill path outside %s skills directory: %s", t.rt.Product(), record.Path))
			continue
		}
		removePaths([]string{record.Path}, &removed, &errs)
	}
	return removed, errs
}

func uninstallAgentPaths(record ManifestRecord, t installTarget) ([]string, error) {
	if !agentIDPattern.MatchString(record.ID) {
		return nil, fmt.Errorf("refusing to remove invalid agent id: %s", record.ID)
	}
	if record.Source == "custom" {
		return []string{t.activeAgentPath(record.ID), t.disabledAgentPath(record.ID)}, nil
	}
	if record.Source != "" && record.Source != "bundled" {
		return nil, fmt.Errorf("refusing to remove agent with unknown source %q", record.Source)
	}
	if record.Path == "" {
		return nil, nil
	}
	if !pathWithin(t.agentsDir(), record.Path) && !pathWithin(t.disabledDir(), record.Path) {
		return nil, fmt.Errorf("refusing to remove agent path outside %s agents directory: %s", t.rt.Product(), record.Path)
	}
	return []string{record.Path}, nil
}

func removePaths(paths []string, removed, errs *[]string) {
	for _, candidate := range paths {
		if err := os.Remove(candidate); err == nil {
			*removed = append(*removed, candidate)
		} else if !os.IsNotExist(err) {
			*errs = append(*errs, err.Error())
		}
	}
}

func pathWithin(root, candidate string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	candidateAbs, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(rootAbs, candidateAbs)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
