{ pkgs }:
pkgs.mkShell {
  packages = with pkgs; [ go coreutils lld ];
  NATIVE_CC = "${pkgs.llvmPackages.clang-unwrapped}/bin/clang";
}
