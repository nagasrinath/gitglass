#!/bin/sh
# Prints the Homebrew formula for a release.
#
#   formula.sh <version> <source tarball URL> <sha256 of the tarball>
#
# The formula builds from source. Homebrew taps that ship prebuilt macOS
# binaries have to sign and notarise them or switch off Gatekeeper's check;
# compiling on the user's machine needs neither.
set -eu

version=${1:?version}
url=${2:?source tarball URL}
sha256=${3:?sha256}

cat <<EOF2
class Gitglass < Formula
  desc "Small, read-only web frontend for git repositories"
  homepage "https://github.com/nagasrinath/gitglass"
  url "$url"
  version "$version"
  sha256 "$sha256"
  license "MIT"

  depends_on "go" => :build
  depends_on "git"

  def install
    system "go", "build", *std_go_args(ldflags: "-X main.buildVersion=v#{version}")
    doc.install "THIRD_PARTY_LICENSES.md"
  end

  test do
    assert_match "gitglass v#{version}", shell_output("#{bin}/gitglass -version")
  end
end
EOF2
