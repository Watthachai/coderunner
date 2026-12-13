#!/bin/zsh
# launchd (com.fitt.crn-dashboard) runs this: the operator dashboard, the production
# build of frontend/, on :3000. It ran as `next dev` from 22 Oct to 13 Dec 2026, and in
# those 52 days it came to hold about 2,800 Turbopack cache files open and stopped
# answering. A production server watches no files. launchd gives a bare PATH, so the
# tools' directories are named here.
set -eu
cd "${0:A:h:h:h}/frontend"
export PATH="/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
exec ./node_modules/.bin/next start -p "${DASHBOARD_PORT:-3000}" -H 0.0.0.0
