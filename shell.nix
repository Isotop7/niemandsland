# Uses the nixos-25.05 channel. For fully reproducible builds, pin to a
# specific revision with fetchTarball and a sha256.
{ pkgs ? import <nixpkgs> {} }:

pkgs.mkShell {
  packages = with pkgs; [
    nodejs
    playwright-driver.browsers
  ];
  shellHook = ''
    export PLAYWRIGHT_BROWSERS_PATH=${pkgs.playwright-driver.browsers}
    export PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1
    # Point Playwright at the nixpkgs Chromium (version may differ from npm).
    # Find the chromium-* directory dynamically since the revision varies.
    CHROMIUM_DIR=$(ls -d ${pkgs.playwright-driver.browsers}/chromium-*/chrome-linux64/chrome 2>/dev/null | sort -V | tail -1)
    if [ -n "$CHROMIUM_DIR" ]; then
      export PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH="$CHROMIUM_DIR"
      echo "Playwright Chromium: $CHROMIUM_DIR"
    fi
  '';
}
