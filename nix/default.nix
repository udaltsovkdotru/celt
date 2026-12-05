{inputs, ...}: {
  imports = [
    ./shell.nix
  ];

  perSystem = {system, ...}: {
    _module.args = let
      pkgs = import inputs.nixpkgs {
        inherit system;
        # fenix provides pkgs.fenix.fromToolchainFile for the Rust toolchain.
        overlays = [inputs.fenix.overlays.default];
      };

      # Rust toolchain (channel/components/targets from ../rust-toolchain.toml),
      # including the wasm32-wasip2 target used by the Zed WASM extension host.
      toolchain = pkgs.fenix.fromToolchainFile {
        file = ../rust-toolchain.toml;
        sha256 = "sha256-W3A3rtdDaQW5yOvFr5JVTfngRUCKKUqPCPIW/3aH0nM=";
      };
    in {
      inherit pkgs toolchain;
    };
  };
}