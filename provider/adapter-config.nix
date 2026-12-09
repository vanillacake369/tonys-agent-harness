let
  catalog = builtins.fromJSON (builtins.readFile ./provider-catalog.json);
  identifier = name: builtins.isString name && builtins.match "[a-z0-9][a-z0-9_-]*" name != null;
  nativePath = path:
    builtins.isString path
    && builtins.match "[.][A-Za-z0-9_][A-Za-z0-9_.-]*(/[.]?[A-Za-z0-9_][A-Za-z0-9_.-]*)+" path != null;
  fragmentNames = {
    claude-http = "mcp.json";
    codex-toml = "config.toml";
    kiro-json = "mcp.json";
  };
  builtInAdapters = {
    claude = "claude-http";
    codex = "codex-toml";
    kiro = "kiro-json";
  };
  validProvider = provider:
    identifier (provider.name or null)
    && nativePath (provider.skills_path or null)
    && (!(provider ? config_path) || nativePath provider.config_path)
    && builtins.isString (provider.adapter or null)
    && builtins.hasAttr provider.adapter fragmentNames
    && provider.adapter == (builtInAdapters.${provider.name} or provider.adapter)
    && (provider.fragment_file or null) == fragmentNames.${provider.adapter};
  providerNames = map (provider: provider.name) catalog.providers;
  uniqueProviderNames = builtins.listToAttrs (map (name: {
    inherit name;
    value = true;
  }) providerNames);
  providers =
    if catalog.providers != [] && builtins.all validProvider catalog.providers
    && builtins.length providerNames == builtins.length (builtins.attrNames uniqueProviderNames)
    then catalog.providers
    else throw "Invalid Provider fragment metadata";
  dnsLabel = "[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?";
  validHost = host:
    builtins.match "${dnsLabel}([.]${dnsLabel})*[.][a-z]([a-z0-9-]{0,61}[a-z0-9])?" host != null
    && builtins.match ".*[.](local|localhost|internal)" host == null
    && builtins.match "(.*[.])?home[.]arpa" host == null;
  validPublicURL = url: let
    pathCharacter = "[A-Za-z0-9._~!$&'()*+,;=:@/-]|%[0-9A-Fa-f]{2}";
    parts = builtins.match "https://([^/:?#@]+)(:([1-9][0-9]{0,4}))?(/(${pathCharacter})*)?" url;
    port = builtins.elemAt parts 2;
  in
    parts != null && validHost (builtins.elemAt parts 0)
    && builtins.match ".*(%[01][0-9A-Fa-f]|%7[fF]).*" url == null
    && (port == null || builtins.fromJSON port <= 65535);
  validServer = server:
    builtins.isAttrs server
    && builtins.attrNames server == ["name" "url"]
    && identifier server.name
    && builtins.isString server.url
    && validPublicURL server.url;
  serverRows = catalog.mcp_servers;
  serverMap = builtins.listToAttrs (map (server: {
    inherit (server) name;
    value = {inherit (server) url;};
  }) serverRows);
  servers =
    if builtins.isList serverRows && builtins.all validServer serverRows
    && builtins.length serverRows == builtins.length (builtins.attrNames serverMap)
    then serverMap
    else throw "Invalid public MCP server declaration";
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
      && builtins.all (pair: pair == "jj" && value.${pair} == "<Esc>")
      (builtins.attrNames value)
    else false;
  providerSettings = name: let
    matches = builtins.filter (provider: provider.name == name) providers;
  in
    if matches == [] then {} else (builtins.head matches).settings or {};
  codexPrefs = providerSettings "codex";
  validCodexItem = item:
    builtins.elem item [
      "model-with-reasoning" "current-dir" "context-remaining" "five-hour-limit" "weekly-limit" "task-progress"
    ];
  codexStatusLine =
    if codexPrefs == {} then []
    else if builtins.attrNames codexPrefs == ["tui.status_line"]
    && builtins.isList codexPrefs."tui.status_line" && codexPrefs."tui.status_line" != []
    && builtins.all validCodexItem codexPrefs."tui.status_line"
    then ["status_line = ${builtins.toJSON codexPrefs."tui.status_line"}"]
    else throw "Invalid Codex status line declaration";
  kiroPrefs = providerSettings "kiro";
  validKiroSegments = segments:
    builtins.isAttrs segments
    && builtins.all (key:
      builtins.elem key ["date" "time" "usage" "credits" "sessionCredits"] && builtins.isBool segments.${key})
    (builtins.attrNames segments);
  codex =
    builtins.concatStringsSep "\n" (
      ["[tui]"]
      ++ codexStatusLine
      ++ builtins.concatLists (
        map (name: [
          "[mcp_servers.${name}]"
          "url = ${builtins.toJSON servers.${name}.url}"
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
    providers
  );
  settings =
    if builtins.all (provider: builtins.isString (provider.name or null) && provider.name != "") catalog.providers
    && builtins.length claude == 1 && builtins.isAttrs settings
    && builtins.all validClaudePreference (builtins.attrNames settings)
    then settings // builtins.fromJSON (builtins.readFile ./claude-settings-defaults.json)
    else throw "Invalid Claude settings declaration";
  kiroSettings =
    if builtins.all (key:
      builtins.elem key ["chat.statusLine.tui" "chat.statusLine.lite"] && validKiroSegments kiroPrefs.${key})
    (builtins.attrNames kiroPrefs)
    then kiroPrefs
    else throw "Invalid Kiro status line declaration";
  plugins = catalog.plugins;
}
