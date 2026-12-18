# Homebrew formula. This repository doubles as its own tap:
#
#   brew tap michaelklapper/hcloud-metrics https://github.com/michaelklapper/hcloud-metrics
#   brew install --HEAD hcloud-metrics
#   hcloud-metrics skill install
#
# Upgrade with: brew upgrade --fetch-HEAD hcloud-metrics
class HcloudMetrics < Formula
  desc "Read-only metrics for Hetzner Cloud projects: status, history, live watch"
  homepage "https://github.com/michaelklapper/hcloud-metrics"
  head "https://github.com/michaelklapper/hcloud-metrics.git", branch: "main"

  depends_on "go" => :build
  depends_on :macos # Keychain and launchd

  def install
    ldflags = "-s -w -X main.version=HEAD-#{Utils.git_short_head}"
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
