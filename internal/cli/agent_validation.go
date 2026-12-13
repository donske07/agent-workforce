package cli

import (
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/assets"
)

// validateAgentFile checks an agent file in the neutral, Forge or Claude Code
// format. Files with an "id" key (neutral and Forge) also need a title.
func validateAgentFile(expectedID, path string) []string {
	var data []byte
	var err error
	if strings.HasPrefix(path, "files/") {
		data, err = fs.ReadFile(assets.Files, path)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", path, err)}
	}
	spec, err := agentruntime.ParseAgent(data)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", path, err)}
	}
	errs := []string{}
	if spec.ID == "" {
		errs = append(errs, path+": missing id")
	} else if spec.ID != expectedID {
		errs = append(errs, path+": frontmatter id does not match expected id")
	}
	if parseFrontmatter(string(data))["id"] != "" && spec.Title == "" {
		errs = append(errs, path+": missing title")
	}
	if spec.Description == "" {
		errs = append(errs, path+": missing description")
	}
	if len(spec.Tools) == 0 {
		errs = append(errs, path+": missing tools")
	}
	for _, tool := range spec.UnknownTools() {
		errs = append(errs, fmt.Sprintf("%s: unsupported tool %q", path, tool))
	}
	return errs
}

func parseFrontmatter(content string) map[string]string {
	fields := map[string]string{}
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return fields
	}
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		if parts := strings.SplitN(line, ":", 2); len(parts) == 2 {
			fields[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	return fields
}
