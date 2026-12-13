#!/bin/zsh
# Brings the build machine to the latest dev and restarts CRN under launchd.
# Works over ssh once install-agent.sh has run at the screen.
set -eu
repo="${0:A:h:h:h}"
. "$repo/deploy/macmini/lib.sh"
cd "$repo"

if ! launchctl print "$domain/$label" >/dev/null 2>&1; then
	echo "CRN is not run by launchd yet: run 'make agent-install' at the machine's screen first" >&2
	exit 1
fi
refuse_if_busy
before=$(git rev-parse HEAD)
git pull --ff-only
go build -o bin/crn-server ./cmd/server
go build -o bin/crn-push ./cmd/crn-push
launchctl kickstart -k "$domain/$label"
wait_healthy
# The dashboard serves a production build: build it again when frontend/ changed.
if launchctl print "$domain/$dashboard_label" >/dev/null 2>&1 && ! git diff --quiet "$before" HEAD -- frontend; then
	build_dashboard
	launchctl kickstart -k "$domain/$dashboard_label"
	wait_dashboard
	echo "dashboard rebuilt and restarted"
fi
