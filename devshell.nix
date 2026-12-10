{ pkgs }:
pkgs.mkShell {
  packages = with pkgs; [ go coreutils lld sharutils ];
  NATIVE_CC = "${pkgs.llvmPackages.clang-unwrapped}/bin/clang";
}
