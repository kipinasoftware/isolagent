# Homebrew cask for the kipinasoftware/homebrew-tap repository (Casks/isolagent.rb).
# `make cask` fills in @VERSION@ and @SHA256@ from the release tarball.
#
# A cask, not a formula: it installs the notarized release as it is. Homebrew may
# rewrite a formula's binaries, which would drop the Virtualization entitlement.
cask "isolagent" do
  version "@VERSION@"
  sha256 "@SHA256@"

  url "https://github.com/kipinasoftware/isolagent/releases/download/v#{version}/isolagent-v#{version}-darwin-arm64.tar.gz"
  name "isolagent"
  desc "Runs coding agents in microVMs behind an egress allowlist"
  homepage "https://github.com/kipinasoftware/isolagent"

  depends_on arch: :arm64

  # isolagent finds its kernel and initrd next to the real binary, through the symlink.
  binary "isolagent-v#{version}-darwin-arm64/bin/isolagent"

  zap trash: [
    "~/.config/isolagent",
    "~/Library/Application Support/isolagent",
  ]
end
