{ pkgs }:

pkgs.buildGoModule {
  pname = "dso-mirror";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-oLOdyfmz57hvXFZZIWYP1alfJ2xDkXNGDtk4CMtmMFU=";
  subPackages = [ "." ];

  nativeBuildInputs = [ pkgs.lld ];
  nativeCheckInputs = [ pkgs.sharutils ];
  # Release binaries must run without a Nix store on the host.
  env.CGO_ENABLED = 0;
  env.NATIVE_CC = "${pkgs.llvmPackages.clang-unwrapped}/bin/clang";

  # Generate after vendoring, before Go reads the embedded ARM binary.
  postConfigure = ''
    go generate ./...
  '';

  meta = {
    description = "USB screen capture for Hantek DSO2000 oscilloscopes";
    mainProgram = "dso-mirror";
  };
}
