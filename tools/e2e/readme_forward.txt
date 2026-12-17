# The README's port-forwarding shot (assets/readme-forward.png): local rules
# through a saved host, filling the table the same way the host list is filled.
#
#   go build -tags vivahead -o /tmp/motty-head ./cmd/motty
#   MOTTY_LANG=en python3 tools/headless_drive.py "$(mktemp -d)" tools/e2e/readme_forward.txt
#
# The host catalog is the same fixture as readme_hosts.txt, so the rules point at
# services the next picture already lists instead of invented addresses.
#
# Three rules rather than one: a single row leaves most of the window empty and
# the card reads as a screenshot of a dialog rather than of the feature.
#
# The dialog's inputs are clicked by identity: its port rows grow and shrink with
# the rule, so a row's place on screen is not something a script can hold.
#
# Nothing is started: a started rule would bind these loopback ports on the
# machine taking the picture, and the shot only has to describe the rules.
resize 1560 975
appearance dark
settle 600
click id:shell/import-menu
settle 600
openfiles tools/e2e/fixtures/readme_hosts_catalog.json
click "Import Catalog"
settle 1500
click "Port Forwarding"
settle 900
click "New Forward"
settle 800
click id:forwards/forward-dialog-label
type postgres
click id:forwards/forward-port-local/#0
key cmd+a
type 15432
click id:forwards/forward-port-destination/#0
type 10.0.2.21
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 5432
settle 400
click "Add Forward"
settle 1000
click "New Forward"
settle 800
click id:forwards/forward-dialog-label
type redis
click id:forwards/forward-port-local/#0
key cmd+a
type 16379
click id:forwards/forward-port-destination/#0
type 10.0.2.31
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 6379
settle 400
click "Add Forward"
settle 1000
click "New Forward"
settle 800
click id:forwards/forward-dialog-label
type web
click id:forwards/forward-port-local/#0
key cmd+a
type 8081
click id:forwards/forward-port-destination/#0
type 10.0.1.11
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 80
settle 400
click "Add Forward"
settle 1200
shot /tmp/readme-forward.png
layout
