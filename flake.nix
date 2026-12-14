{
  description = "Hantek DSO2000 USB screen capture";

  # Add all your dependencies here
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs?ref=nixos-unstable";
    blueprint.url = "github:numtide/blueprint";
    blueprint.inputs.nixpkgs.follows = "nixpkgs";
  };

  # Load the blueprint
  outputs = inputs: inputs.blueprint {
    inherit inputs;
    systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ];
  };
}
