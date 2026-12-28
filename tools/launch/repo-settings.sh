#!/usr/bin/env bash
# The GitHub repository's settings for launch day (docs/RELEASING.md).
#
#   tools/launch/repo-settings.sh            # prints what it would change, changes nothing
#   tools/launch/repo-settings.sh --apply    # changes it, with your gh sign-in
#
# Sets the description, the homepage and the topics, turns on Discussions and
# private vulnerability reporting (SECURITY.md sends reports there). It uploads
# nothing, changes no visibility and creates no issue. GitHub takes the social
# preview only by hand: the script says where at the end.
#
# Needs the GitHub CLI (gh), signed in as someone who can administer the repo.
# REPO=owner/name picks another repository.
set -euo pipefail

REPO="${REPO:-dalton-hq/semper}"
DESCRIPTION="One place for all your bots: see what they do, answer what they ask, give them work. Runs on your computer. Open source."
HOMEPAGE="" # the website, once Pages is on (site/README.md, Address)
TOPICS=(
  bots ai-bots ai-agents agents local-first
  electron golang react developer-tools inbox
  hermes-agent grok-bot self-hosted open-source agent-ops
  notifications desktop-app sqlite macos control-plane
)

apply=0
case "${1:-}" in
  --apply) apply=1 ;;
  "") ;;
  *) echo "usage: $0 [--apply]" >&2; exit 2 ;;
esac

# GitHub allows 20 topics, each lower case letters, digits and hyphens, up to 50 characters.
if (( ${#TOPICS[@]} > 20 )); then
  echo "too many topics: ${#TOPICS[@]}, GitHub allows 20" >&2; exit 1
fi
for t in "${TOPICS[@]}"; do
  if [[ ! "$t" =~ ^[a-z0-9][a-z0-9-]{0,49}$ ]]; then
    echo "not a valid topic: $t" >&2; exit 1
  fi
done
if (( ${#DESCRIPTION} > 350 )); then
  echo "the description is over GitHub's 350 characters" >&2; exit 1
fi

run() {
  if (( apply )); then
    "$@"
  else
    printf 'would run:'; printf ' %q' "$@"; printf '\n'
  fi
}

if (( apply )); then
  gh auth status >/dev/null
  gh api "repos/$REPO" --jq .full_name >/dev/null || { echo "cannot read $REPO with this gh sign-in" >&2; exit 1; }
fi

# Description, homepage, Discussions on.
run gh api --method PATCH "repos/$REPO" \
  -f description="$DESCRIPTION" \
  -f homepage="$HOMEPAGE" \
  -F has_discussions=true

# Topics: PUT replaces the whole list.
topic_args=()
for t in "${TOPICS[@]}"; do topic_args+=(-f "names[]=$t"); done
run gh api --method PUT "repos/$REPO/topics" "${topic_args[@]}"

# Private vulnerability reporting, where SECURITY.md sends reports.
run gh api --method PUT "repos/$REPO/private-vulnerability-reporting"

if (( apply )); then
  gh api "repos/$REPO" --jq '"description: \(.description)\nhomepage: \(.homepage)\ndiscussions: \(.has_discussions)\nvisibility: \(.visibility)"'
  gh api "repos/$REPO/topics" --jq '"topics: \(.names | join(", "))"'
fi

cat <<NOTE

By hand, in https://github.com/$REPO/settings:
  - Social preview: General, Social preview, Edit, Upload an image: assets/social-preview.png (1280 by 640).
  - Visibility stays as it is: make the repository public on launch day, after the pre-launch checks in docs/RELEASING.md are done.
NOTE
