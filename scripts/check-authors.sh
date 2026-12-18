#!/bin/sh
# Fails if any commit on any branch has an author or committer email other
# than a GitHub no-reply address (…@users.noreply.github.com) or
# noreply@anthropic.com. This repository is public: personal addresses must
# never reach its history. Set yours once with:
#   git config user.email "<id>+<login>@users.noreply.github.com"
set -eu
bad=$(git log --all --format='%h %ae %ce' | awk '{
  for (i = 2; i <= 3; i++)
    if ($i !~ /@users\.noreply\.github\.com$/ && $i != "noreply@anthropic.com") { print $1; break }
}')
if [ -n "$bad" ]; then
  echo "commits with a non-noreply author or committer email:" >&2
  echo "$bad" >&2
  echo "fix: git config user.email <id>+<login>@users.noreply.github.com, then rewrite those commits" >&2
  exit 1
fi
echo "authors: every commit uses a no-reply address"
