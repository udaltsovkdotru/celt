{
  perSystem = {
    pkgs,
    toolchain,
    self',
    ...
  }: {
    devShells.default = let
      packages = with pkgs; [
        git
        just # recipe runner for the root justfile

        go
        watchexec
        golangci-lint
        golangci-lint-langserver
        protobuf
      ];

      libraries = with pkgs; [
        pkg-config
        openssl
      ];
    in
      pkgs.mkShell {
        name = "celt";
        buildInputs = packages ++ libraries;
        hardeningDisable = ["fortify"];

        DIRENV_LOG_FORMAT = "";
        LD_LIBRARY_PATH = "${pkgs.lib.makeLibraryPath libraries}:$LD_LIBRARY_PATH";
      };

    # Tooling for the editor extensions (VSCode, Zed) in ./editors.
    devShells.editors = let
      packages = with pkgs; [
        nodejs_22 # vscode: npm install / npx vsce
        vsce # vscode packaging
        just # recipe runner for the root justfile
        git # zed: scripts/build-grammar.sh
        tree-sitter # zed: compile tree-sitter-cel to WASM + query tooling
        toolchain # zed: Rust WASM extension host (fenix, wasm32-wasip2)
      ];
    in
      pkgs.mkShell {
        name = "celt-editors";
        packages = packages;
      };
  };
}
