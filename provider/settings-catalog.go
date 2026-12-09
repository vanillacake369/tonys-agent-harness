package provider

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"tonys-agent-harness/core"
)

type nativeAdapter struct {
	name    string
	targets func(core.NativeContext, nativeDeclaration) ([]core.NativeTarget, error)
}

type nativeDeclaration struct {
	settings map[string]json.RawMessage
	servers  map[string]string
}

func NativeAdapters() []core.NativeAdapter {
	return []core.NativeAdapter{
		nativeAdapter{"claude", claudeTargets},
		nativeAdapter{"codex", codexTargets},
		nativeAdapter{"kiro", kiroTargets},
	}
}

func (a nativeAdapter) Name() string { return a.name }

func (a nativeAdapter) Targets(c core.NativeContext) ([]core.NativeTarget, error) {
	declaration, err := readNativeDeclaration(c.Catalog, a.name)
	if err != nil {
		return nil, err
	}
	return a.targets(c, declaration)
}

func readNativeDeclaration(data []byte, name string) (nativeDeclaration, error) {
	var catalog struct {
		Providers []struct {
			Name     string                     `json:"name"`
			Adapter  string                     `json:"adapter"`
			Fragment string                     `json:"fragment_file"`
			Settings map[string]json.RawMessage `json:"settings"`
		} `json:"providers"`
		Servers []map[string]json.RawMessage `json:"mcp_servers"`
	}
	if json.Unmarshal(data, &catalog) != nil {
		return nativeDeclaration{}, errors.New("invalid provider catalog")
	}
	servers, err := publicMCPServers(catalog.Servers)
	if err != nil {
		return nativeDeclaration{}, err
	}
	for _, entry := range catalog.Providers {
		if entry.Name != name {
			continue
		}
		if !validNativeMetadata(name, entry.Adapter, entry.Fragment, len(entry.Settings)+len(servers)) {
			return nativeDeclaration{}, errors.New("invalid native provider fragment metadata")
		}
		return nativeDeclaration{entry.Settings, servers}, nil
	}
	return nativeDeclaration{}, errors.New("provider missing from catalog")
}

func validNativeMetadata(name, adapter, fragment string, declared int) bool {
	if declared == 0 && adapter == "" && fragment == "" {
		return true
	}
	switch name {
	case "claude":
		return adapter == "claude-http" && fragment == "mcp.json"
	case "codex":
		return adapter == "codex-toml" && fragment == "config.toml"
	case "kiro":
		return adapter == "kiro-json" && fragment == "mcp.json"
	}
	return false
}

var publicMCPName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var publicMCPURL = regexp.MustCompile(
	`^https://([a-z0-9.-]+)(:([1-9][0-9]{0,4}))?(/([A-Za-z0-9._~!$&'()*+,;=:@/-]|%[0-9A-Fa-f]{2})*)?$`)
var publicDNSLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var publicDNSTop = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
var encodedControl = regexp.MustCompile(`%([01][0-9A-Fa-f]|7[fF])`)

func publicMCPServers(rows []map[string]json.RawMessage) (map[string]string, error) {
	servers := make(map[string]string, len(rows))
	for _, row := range rows {
		var name, endpoint string
		if len(row) != 2 || json.Unmarshal(row["name"], &name) != nil || !publicMCPName.MatchString(name) ||
			json.Unmarshal(row["url"], &endpoint) != nil || !validPublicMCPEndpoint(endpoint) || servers[name] != "" {
			return nil, errors.New("invalid public MCP server declaration")
		}
		servers[name] = endpoint
	}
	return servers, nil
}

func validPublicMCPEndpoint(endpoint string) bool {
	parts := publicMCPURL.FindStringSubmatch(endpoint)
	if parts == nil || encodedControl.MatchString(endpoint) {
		return false
	}
	host := parts[1]
	labels := strings.Split(host, ".")
	if len(labels) < 2 || !publicDNSTop.MatchString(labels[len(labels)-1]) ||
		strings.HasSuffix(host, ".home.arpa") || host == "home.arpa" {
		return false
	}
	for _, label := range labels {
		if !publicDNSLabel.MatchString(label) {
			return false
		}
	}
	port, _ := strconv.Atoi(parts[3])
	return port <= 65535 && !slices.Contains([]string{"local", "localhost", "internal"}, labels[len(labels)-1])
}

func nativeHome(variable, fallback string) (string, error) {
	if configured := os.Getenv(variable); configured != "" {
		return filepath.Abs(configured)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, fallback))
}

func claudeTargets(c core.NativeContext, decl nativeDeclaration) ([]core.NativeTarget, error) {
	root, err := nativeHome("CLAUDE_CONFIG_DIR", ".claude")
	if err != nil {
		return nil, err
	}
	if err = validateClaudePreferences(decl.settings); err != nil {
		return nil, err
	}
	settings := claudeDefaultSettings()
	maps.Copy(settings, decl.settings)
	var mcpPath string
	if c.ClaudeProject != "" {
		if !filepath.IsAbs(c.ClaudeProject) || filepath.Clean(c.ClaudeProject) != c.ClaudeProject {
			return nil, errors.New("Claude project must be an absolute clean path")
		}
		mcpPath = filepath.Join(c.ClaudeProject, ".mcp.json")
	}
	return []core.NativeTarget{
		{Kind: "settings", Path: filepath.Join(root, "settings.json"), File: "settings.json",
			Settings: settings, Merge: mergeClaudeSettings, LegacyApproval: claudeLegacyApproval},
		targetMCP(".mcp.json", mcpPath, decl.servers, true),
	}, nil
}

func codexTargets(_ core.NativeContext, decl nativeDeclaration) ([]core.NativeTarget, error) {
	root, err := nativeHome("CODEX_HOME", ".codex")
	if err != nil {
		return nil, err
	}
	if err = validateCodexStatus(decl.settings); err != nil {
		return nil, err
	}
	servers := make(map[string]json.RawMessage, len(decl.servers))
	for name, url := range decl.servers {
		servers["mcp_servers."+name+".url"], _ = json.Marshal(url)
	}
	return []core.NativeTarget{{
		Kind: "config", Path: filepath.Join(root, "config.toml"), File: "config.toml", Settings: decl.settings,
		MCP: servers, PublicEndpoints: mcpEndpoints(decl.servers),
		Merge: func(input core.NativeMerge, desired map[string]json.RawMessage) ([]byte, []string, error) {
			return mergeCodexConfig(input.Before, desired, input.Owned, input.PreviousMCP)
		},
	}}, nil
}

func validateCodexStatus(settings map[string]json.RawMessage) error {
	for key, raw := range settings {
		var items []string
		if key != "tui.status_line" || json.Unmarshal(raw, &items) != nil || len(items) == 0 {
			return errors.New("unsupported Codex settings declaration")
		}
		if !validCodexItems(items) {
			return errors.New("unsupported Codex status line item")
		}
	}
	return nil
}

func validCodexItems(items []string) bool {
	allowed := []string{
		"model-with-reasoning", "current-dir", "context-remaining", "five-hour-limit", "weekly-limit", "task-progress",
	}
	for _, item := range items {
		if !slices.Contains(allowed, item) {
			return false
		}
	}
	return true
}

func kiroTargets(_ core.NativeContext, decl nativeDeclaration) ([]core.NativeTarget, error) {
	root, err := kiroHome()
	if err != nil {
		return nil, err
	}
	if err = validateKiroStatus(decl.settings); err != nil {
		return nil, err
	}
	root = filepath.Join(root, "settings")
	return []core.NativeTarget{
		{Kind: "settings", Path: filepath.Join(root, "cli.json"), File: "cli.json",
			Settings: decl.settings, Merge: mergeKiroSettings},
		targetMCP("mcp.json", filepath.Join(root, "mcp.json"), decl.servers, false),
	}, nil
}

func kiroHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	configured := os.Getenv("KIRO_HOME")
	if filepath.IsAbs(configured) {
		configured = filepath.Clean(configured)
		rel, err := filepath.Rel(configured, home)
		if err == nil && (rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return configured, nil
		}
	}
	return filepath.Join(home, ".kiro"), nil
}

func validateKiroStatus(settings map[string]json.RawMessage) error {
	for key, raw := range settings {
		row, err := parseSettingsObject(raw)
		if err != nil || key != "chat.statusLine.tui" && key != "chat.statusLine.lite" {
			return errors.New("unsupported Kiro settings declaration")
		}
		if err = validateKiroMembers(row); err != nil {
			return err
		}
	}
	return nil
}

func validateKiroMembers(row settingsObject) error {
	for key := range row.fields {
		value := string(row.get(key))
		if !slices.Contains([]string{"date", "time", "usage", "credits", "sessionCredits"}, key) ||
			value != "true" && value != "false" {
			return errors.New("unsupported Kiro status line segment")
		}
	}
	return nil
}
