{ pkgs }:

pkgs.buildGoModule {
  pname = "dso-mirror";
  version = "0.1.0";
  src = ./.;
  vendorHash = "sha256-oLOdyfmz57hvXFZZIWYP1alfJ2xDkXNGDtk4CMtmMFU=";
  subPackages = [ "." ];

  nativeBuildInputs = [ pkgs.lld ];
  nativeCheckInputs = [ pkgs.sharutils ];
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
