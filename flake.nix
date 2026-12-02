{
  description = "Tony's Agent Harness: public dependencies and Go reconciler";
  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
  };
  outputs = {
    self,
    nixpkgs,
    ...
  }: let
    systems = [
      "aarch64-darwin"
      "aarch64-linux"
      "x86_64-linux"
      "x86_64-darwin"
    ];
    each = nixpkgs.lib.genAttrs systems;
    runtimeTools = pkgs:
      with pkgs; [
        sops
        age
        git
        gh
        bash
        (python3.withPackages (ps: [ps.pyyaml]))
        jq
        coreutils
        findutils
        gnugrep
        gnused
        gawk
        fzf
      ];
    developmentTools = pkgs:
      (runtimeTools pkgs)
      ++ (with pkgs; [
        bats
        gitleaks
        go
        go-task
        hyperfine
        just
      ])
      ++ pkgs.lib.optionals pkgs.stdenv.hostPlatform.isLinux [
        pkgs.bpftrace
        pkgs.linuxPackages.perf
      ];
    package = pkgs:
      pkgs.buildGoModule {
        pname = "tonys-agent-harness";
        version = nixpkgs.lib.removeSuffix "\n" (builtins.readFile ./cli/version.txt);
        # 이 검사는 추가 방어선이다. 플레이크 입력은 이미 공개 스냅샷이어야 한다.
        src = builtins.path {
          path = ./.;
          name = "harness-public-code";
          filter = path: type: let
            rel = nixpkgs.lib.removePrefix (toString ./. + "/") (toString path);
            files = nixpkgs.lib.splitString "\n" (builtins.readFile ./core/environment-public.txt);
          in
            if type == "directory"
            then toString path == toString ./. || builtins.any (name: nixpkgs.lib.hasPrefix (rel + "/") name) files
            else type == "regular" && builtins.elem rel files;
        };
        vendorHash = nixpkgs.lib.removeSuffix "\n" (builtins.readFile ./dev/vendor-hash.txt);
        # 전체 회귀 테스트는 just verify에서 실제 암호화 도구로 한 번 실행한다.
        doCheck = false;
        subPackages = ["claude-statusline"];
        # renderer 바이트를 해시한 뒤 fixup이 그 파일을 다시 strip하지 않게 한다.
        dontStrip = true;
        ldflags = ["-s" "-w"];
        nativeBuildInputs = [pkgs.makeWrapper];
        postInstall = ''
          digest=$(sha256sum "$out/bin/claude-statusline")
          digest=${"$"}{digest%% *}
          assets="$out/bin/.harness-assets/$digest"
          mkdir -p "$assets"
          mv "$out/bin/claude-statusline" "$assets/"
          binding="-X tonys-agent-harness/core.rendererPackageBinding=harness-statusline-sha256=$digest"
          go build -trimpath -ldflags "-s -w $binding" -o "$out/bin/harness" .
          wrapProgram $out/bin/harness --prefix PATH : ${pkgs.lib.makeBinPath (runtimeTools pkgs)}
        '';
      };
    coreScenario = system: let
      pkgs = nixpkgs.legacyPackages.${system};
    in
      pkgs.runCommand "harness-core-scenario" {
        nativeBuildInputs = [pkgs.bash pkgs.gnugrep];
      } ''
        fixture="$TMPDIR/fixture"
        bash ${./dev/core-scenario.sh} setup "$fixture" ${./provider/provider-catalog.json}
        bash ${./dev/core-scenario.sh} run ${self.packages.${system}.default}/bin/harness "$fixture" >status
        grep -F 'provider=codex status=DISABLED' status
        grep -F 'Next: harness setup' status
        test ! -e "$fixture/state"
        test ! -e "$fixture/vault"
        test ! -e "$fixture/config"
        touch "$out"
      '';
    adapters = import ./provider/adapter-config.nix;
  in {
    packages = each (
      system: let
        pkgs = nixpkgs.legacyPackages.${system};
        fragmentPackages =
          nixpkgs.lib.mapAttrs' (
            name: fragment:
              nixpkgs.lib.nameValuePair "${name}-config-fragment" (
                pkgs.writeText fragment.fileName (
                  if builtins.isString fragment.value
                  then fragment.value
                  else builtins.toJSON fragment.value
                )
              )
          )
          adapters.fragments;
      in
        {
          default = package pkgs;
          claude-settings-fragment = pkgs.writeText "settings.json" (builtins.toJSON adapters.settings);
          plugin-plan = pkgs.writeText "plugin-plan.json" (builtins.toJSON adapters.plugins);
        }
        // fragmentPackages
    );
    devShells = each (
      system: let
        pkgs = nixpkgs.legacyPackages.${system};
      in {
        default = pkgs.mkShell {
          packages = developmentTools pkgs;
        };
      }
    );
    checks = each (system: {
      application = self.packages.${system}.default;
      core-scenario = coreScenario system;
    });
    homeManagerModules.default = import ./provider/module-home-manager.nix;
  };
}
