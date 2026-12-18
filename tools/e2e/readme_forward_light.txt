# The README's light port-forwarding shot (assets/readme-forward-light.png):
# local and proxy rules through saved hosts, in the light appearance.
#
#   go build -tags vivahead -o /tmp/motty-head ./cmd/motty
#   MOTTY_LANG=en python3 tools/headless_drive.py "$(mktemp -d)" tools/e2e/readme_forward_light.txt
#
# The host catalog is the same fixture as readme_hosts.txt, so the rules point at
# services that picture already lists instead of invented addresses. Each rule
# names a service on the host it travels through: databases and caches on
# db-primary and cache-01, dashboards on edge-proxy, the registry and CI on
# build-runner, the site itself on the staging-web loopback.
#
# The table is filled to the foot of the card: a handful of rows leaves most of
# the page empty and the picture reads as a screenshot of a dialog rather than of
# the feature. Sixteen rules is what a machine lending out its services
# accumulates; the list has to look worked in, not staged.
#
# Two rule kinds besides local: a SOCKS5 and an HTTP CONNECT rule, whose
# destination cell names the kind instead of an address. No remote forward: its
# listener cell carries the "Remote · " prefix and is cut off at this width, and
# a clipped address in the README reads as a defect rather than as the feature.
#
# Light is chosen in Settings rather than with the appearance line: Motty opens
# pinned to dark and ignores the system appearance until the reader asks.
#
# Where a rule travels is chosen in the host picker, not left on the default:
# every rule in the picture names the host whose service it actually reaches.
# The picker's rows are clicked by identity because their order is the catalog's.
#
# The dialog's fields are clicked by identity, and a rule's kind by its name: the
# port rows grow and shrink with the rule, and the remote form is shorter than the
# local one, so no row keeps one place on screen across the kinds.
#
# Nothing is started: a started rule would bind these loopback ports on the
# machine taking the picture.
resize 1560 975
settle 600
click "Settings"
settle 900
click "Appearance"
settle 600
click "Light"
settle 900
click "Hosts"
settle 900
click id:shell/import-menu
settle 600
openfiles tools/e2e/fixtures/readme_hosts_catalog.json
click "Import Catalog"
settle 1500
click "Port Forwarding"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:db-primary"
settle 400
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
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:db-primary"
settle 400
click id:forwards/forward-dialog-label
type mysql
click id:forwards/forward-port-local/#0
key cmd+a
type 13306
click id:forwards/forward-port-destination/#0
type 10.0.2.21
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 3306
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:cache-01"
settle 400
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
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:cache-01"
settle 400
click id:forwards/forward-dialog-label
type minio
click id:forwards/forward-port-local/#0
key cmd+a
type 19000
click id:forwards/forward-port-destination/#0
type 10.0.2.31
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 9000
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:web-01"
settle 400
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
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:web-02"
settle 400
click id:forwards/forward-dialog-label
type mail
click id:forwards/forward-port-local/#0
key cmd+a
type 12525
click id:forwards/forward-port-destination/#0
type 10.0.1.12
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 25
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:web-02"
settle 400
click id:forwards/forward-dialog-label
type metrics
click id:forwards/forward-port-local/#0
key cmd+a
type 19100
click id:forwards/forward-port-destination/#0
type 10.0.1.12
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 9100
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:edge-proxy"
settle 400
click id:forwards/forward-dialog-label
type grafana
click id:forwards/forward-port-local/#0
key cmd+a
type 13000
click id:forwards/forward-port-destination/#0
type 10.0.0.5
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 3000
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:edge-proxy"
settle 400
click id:forwards/forward-dialog-label
type kibana
click id:forwards/forward-port-local/#0
key cmd+a
type 15601
click id:forwards/forward-port-destination/#0
type 10.0.0.5
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 5601
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:build-runner"
settle 400
click id:forwards/forward-dialog-label
type registry
click id:forwards/forward-port-local/#0
key cmd+a
type 15000
click id:forwards/forward-port-destination/#0
type 10.0.3.41
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 5000
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:build-runner"
settle 400
click id:forwards/forward-dialog-label
type jenkins
click id:forwards/forward-port-local/#0
key cmd+a
type 18080
click id:forwards/forward-port-destination/#0
type 10.0.3.41
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 8080
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:build-runner"
settle 400
click id:forwards/forward-dialog-label
type loki
click id:forwards/forward-port-local/#0
key cmd+a
type 13100
click id:forwards/forward-port-destination/#0
type 10.0.3.41
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 3100
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:edge-proxy"
settle 400
click "SOCKS5"
settle 400
click id:forwards/forward-dialog-label
type browser
click id:forwards/forward-port-local/#0
key cmd+a
type 1080
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:edge-proxy"
settle 400
click "HTTP CONNECT"
settle 400
click id:forwards/forward-dialog-label
type https-proxy
click id:forwards/forward-port-local/#0
key cmd+a
type 8888
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:staging-web"
settle 400
click id:forwards/forward-dialog-label
type docs
click id:forwards/forward-port-local/#0
key cmd+a
type 14000
click id:forwards/forward-port-destination/#0
type 127.0.0.1
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 8080
settle 300
click "Add Forward"
settle 900
click "New Forward"
settle 800
click "combobox:SSH host"
settle 400
click "option:staging-web"
settle 400
click id:forwards/forward-dialog-label
type api
click id:forwards/forward-port-local/#0
key cmd+a
type 18000
click id:forwards/forward-port-destination/#0
type 127.0.0.1
click id:forwards/forward-port-destination-port/#0
key cmd+a
type 8081
settle 300
click "Add Forward"
settle 1200
shot /tmp/readme-forward-light.png
layout
