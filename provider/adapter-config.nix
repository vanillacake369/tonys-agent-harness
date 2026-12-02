let
  catalog = builtins.fromJSON (builtins.readFile ./provider-catalog.json);
  servers = catalog.mcp_servers;
  claude = builtins.filter (provider: provider.name == "claude") catalog.providers;
  settings = (builtins.head claude).settings or null;
  validClaudePreference = name: let
    value = settings.${name};
  in
    if name == "editorMode"
    then value == "vim" || value == "normal"
    else if name == "spinnerTipsEnabled"
    then builtins.isBool value
    else if name == "vimInsertModeRemaps"
    then
      builtins.isAttrs value
      && builtins.all (pair: builtins.match "[ -~]{2}" pair != null && value.${pair} == "<Esc>")
      (builtins.attrNames value)
    else false;
  codex =
    builtins.concatStringsSep "\n" (
      ["[tui]"]
      ++ builtins.concatLists (
        map (name: [
          "[mcp_servers.${name}]"
          "url = \"${servers.${name}.url}\""
        ]) (builtins.attrNames servers)
      )
    )
    + "\n";
  render = provider:
    if provider.adapter == "codex-toml"
    then codex
    else if provider.adapter == "kiro-json"
    then {
      mcpServers = builtins.mapAttrs (_: server: server // {autoApprove = [];}) servers;
    }
    else if provider.adapter == "claude-http"
    then {
      mcpServers = builtins.mapAttrs (_: server: server // {type = "http";}) servers;
    }
    else throw "Unknown provider adapter: ${provider.adapter}";
in {
  fragments = builtins.listToAttrs (
    map (provider: {
      name = provider.name;
      value = {
        fileName = provider.fragment_file;
        value = render provider;
      };
    })
    catalog.providers
  );
  settings =
    if builtins.all (provider: builtins.isString (provider.name or null) && provider.name != "") catalog.providers
    && builtins.length claude == 1 && builtins.isAttrs settings
    && builtins.all validClaudePreference (builtins.attrNames settings)
    then settings
    else throw "Invalid Claude settings declaration";
  plugins = catalog.plugins;
}
