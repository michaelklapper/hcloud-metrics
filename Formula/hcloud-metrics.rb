# Homebrew formula. This repository doubles as its own tap:
#
#   brew tap michaelklapper/hcloud-metrics https://github.com/michaelklapper/hcloud-metrics
#   brew install hcloud-metrics
#   hcloud-metrics skill install
#
# Upgrade with: brew update && brew upgrade hcloud-metrics
# (--HEAD builds the latest commit on main instead of the latest tag.)
#
# The source is fetched with git, so this also works while the repository is
# private: brew uses your normal git credentials.
#
# A release: tag vX.Y.Z on main, push the tag, then update url's tag and
# revision below and push that commit.
class HcloudMetrics < Formula
  desc "Read-only metrics for Hetzner Cloud projects: status, history, live watch"
  homepage "https://github.com/michaelklapper/hcloud-metrics"
  url "https://github.com/michaelklapper/hcloud-metrics.git",
      tag:      "v0.1.1",
      revision: "96f3d940a9148313a8cb9da04dbea1811630b1e4"
  head "https://github.com/michaelklapper/hcloud-metrics.git", branch: "main"

  depends_on "go" => :build
  depends_on :macos # Keychain and launchd

  def install
    ldflags = "-X main.version=#{version}" # std_go_args adds -s -w
    system "go", "build", *std_go_args(ldflags: ldflags), "./cmd/hcloud-metrics"
    generate_completions_from_executable(bin/"hcloud-metrics", "completion")
  end

  def caveats
    <<~EOS
      Install or refresh the Claude Code skill (after every upgrade):
        hcloud-metrics skill install

      Store a read-only Hetzner API token per project, in your own terminal:
        hcloud-metrics auth set <project>
    EOS
  end

  test do
    assert_match "only reads", shell_output("#{bin}/hcloud-metrics --help")
  end
end
