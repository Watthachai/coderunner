#!/bin/zsh
# Builds the operator dashboard (frontend/) and hands it to launchd, which serves it on
# :3000 at every login and again after a crash (crn-dashboard.sh). Run it again after a
# change to how it is installed; deploy.sh rebuilds and restarts it when frontend/ changes.
set -eu
repo="${0:A:h:h:h}"
. "$repo/deploy/macmini/lib.sh"
plist="$HOME/Library/LaunchAgents/$dashboard_label.plist"

build_dashboard
mkdir -p "$HOME/Library/LaunchAgents"
sed -e "s#__REPO__#$repo#g" -e "s#__HOME__#$HOME#g" "$repo/deploy/macmini/$dashboard_label.plist" > "$plist"
plutil -lint "$plist"
launchctl bootout "$domain/$dashboard_label" 2>/dev/null || true
# A dashboard started by hand (make frontend-dev) still holds the port.
pid=$(lsof -nP -tiTCP:"$dashboard_port" -sTCP:LISTEN 2>/dev/null || true)
if [ -n "$pid" ]; then kill $pid; sleep 2; fi
launchctl bootstrap "$domain" "$plist"
wait_dashboard
echo "The dashboard now runs under launchd ($dashboard_label) on :$dashboard_port."
