{
  description = "A small, read-only web frontend for git repositories";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      # Keep in step with the release tag; see CONTRIBUTING.md.
      version = "0.1.0";
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
      ];
      forEachSystem = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forEachSystem (pkgs: rec {
        gitglass = pkgs.buildGoModule {
          pname = "gitglass";
          inherit version;
          src = self;
          vendorHash = "sha256-aDjTlbrOQPig3Y+/vvetO0zlnx4OU0UHvqaWKJRJuHo=";
          env.CGO_ENABLED = 0;
          ldflags = [
            "-s"
            "-w"
            "-X main.buildVersion=v${version}"
          ];
          nativeBuildInputs = [ pkgs.makeWrapper ];
          # The tests build repositories and clone from the server.
          nativeCheckInputs = [ pkgs.git ];
          # gitglass shells out to git, so the package brings one along.
          postInstall = ''
            wrapProgram $out/bin/gitglass --prefix PATH : ${pkgs.lib.makeBinPath [ pkgs.git ]}
          '';
          meta = {
            description = "Small, read-only web frontend for git repositories";
            homepage = "https://github.com/nagasrinath/gitglass";
            license = pkgs.lib.licenses.mit;
            mainProgram = "gitglass";
            platforms = pkgs.lib.platforms.unix;
          };
        };
        default = gitglass;
      });

      checks = forEachSystem (pkgs: {
        gitglass = self.packages.${pkgs.stdenv.hostPlatform.system}.gitglass;
      });
    };
}
